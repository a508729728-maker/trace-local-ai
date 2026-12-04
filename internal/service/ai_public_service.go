package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/pickup"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// aiPublicOCRImageMax OCR 输入图片大小保护（10MB）：超限直接拒绝，避免 base64 膨胀打爆上游请求。
const aiPublicOCRImageMax = 10 << 20

// aiPublicOCRTimeout 云端 vision 调用超时。
const aiPublicOCRTimeout = 80 * time.Second

// AIPublicService 阶段三·阶梯二：主进程公共 AI 服务。
//
// 子进程插件经 ParentRPC 的 ai.* 命名空间调用到这里，所有能力统一复用主进程既有
// 通道，插件不再各自实现上游客户端：
//   - 摘要/标签/分类 → vector 插件 vector.chat 单轮通道（{message,system} → {reply}）
//   - 图片 OCR       → pickup.cloudOCRRecognize（OpenAI 兼容 vision）
//   - 文本向量化     → vector 插件 vector.generate_embeddings 钩子
//
// 输入预算（默认前 500 字）已在 plugin 层 RPC 入口完成截断；本层只负责能力编排与
// 输出解析。任何失败都返回普通 error，由调用插件自行降级，绝不影响核心搜索。
type AIPublicService struct {
	logger        *utils.Logger
	pluginManager *plugin.Manager
	localOCR      LocalOCRHandler
}

// LocalOCRHandler 本地 OCR 处理器（主程序注入：项目内置 PaddleOCR 服务）。
type LocalOCRHandler interface {
	RecognizeImageLocal(imagePath string) (string, error)
}

// SetLocalOCR 注入本地 OCR 处理器；未注入时 prefer_local 请求由插件侧自然回退云端。
func (s *AIPublicService) SetLocalOCR(h LocalOCRHandler) {
	s.localOCR = h
}

// NewAIPublicService 创建公共 AI 服务（pluginManager 经 SetPluginManager 注入）。
func NewAIPublicService(logger *utils.Logger) *AIPublicService {
	return &AIPublicService{logger: logger}
}

// SetPluginManager 注入插件管理器（Kernel 接线时调用）。
func (s *AIPublicService) SetPluginManager(pm *plugin.Manager) {
	s.pluginManager = pm
}

// complete 经 vector.chat 钩子执行一次「自定义 system + 单条 user」纯补全。
// 不走 FC 工具通道：公共服务只需要确定性的短输出，避免工具轮次带来的延迟与不确定性。
func (s *AIPublicService) complete(ctx context.Context, systemPrompt, userContent string) (string, error) {
	if s.pluginManager == nil || !s.pluginManager.HasHooks(plugin.HookVectorChat) {
		return "", fmt.Errorf("llm channel unavailable: vector plugin not ready")
	}
	params, _ := json.Marshal(map[string]string{
		"message": userContent,
		"system":  systemPrompt,
	})
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	default:
	}
	result := s.pluginManager.TriggerHook(plugin.HookVectorChat, params)
	var resp struct {
		Reply  string `json:"reply"`
		Error  string `json:"error"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(result, &resp); err != nil {
		return "", fmt.Errorf("parse llm response: %w", err)
	}
	if resp.Error != "" {
		return "", fmt.Errorf("llm error: %s", resp.Error)
	}
	if strings.TrimSpace(resp.Reply) == "" {
		return "", fmt.Errorf("llm returned empty reply")
	}
	return strings.TrimSpace(resp.Reply), nil
}

// Summarize 生成不超过 maxChars 字的中文摘要。
func (s *AIPublicService) Summarize(ctx context.Context, text string, maxChars int) (string, error) {
	if maxChars <= 0 {
		maxChars = plugin.AIDefaultSummarySize
	}
	system := fmt.Sprintf(
		"你是一个精准的文本摘要助手。请把用户给出的文本概括为不超过 %d 个汉字的摘要，"+
			"保留关键信息、直接输出摘要正文，不要输出标题、引号、项目符号或任何解释。", maxChars)
	return s.complete(ctx, system, text)
}

// ExtractTags 抽取不超过 maxTags 个关键词标签。
func (s *AIPublicService) ExtractTags(ctx context.Context, text string, maxTags int) ([]string, error) {
	if maxTags <= 0 {
		maxTags = plugin.AIDefaultMaxTags
	}
	system := fmt.Sprintf(
		"你是一个关键词抽取助手。请从用户给出的文本中抽取至多 %d 个最具代表性的关键词或标签，"+
			"用 JSON 字符串数组输出，例如 [\"标签1\",\"标签2\"]；不要输出除 JSON 以外的任何内容。", maxTags)
	raw, err := s.complete(ctx, system, text)
	if err != nil {
		return nil, err
	}
	tags := parseTagList(raw, maxTags)
	if len(tags) == 0 {
		return nil, fmt.Errorf("llm returned no valid tags")
	}
	return tags, nil
}

// Classify 在候选类别中归类文本；返回值必须是 candidates 之一（经归一化匹配）。
func (s *AIPublicService) Classify(ctx context.Context, text string, candidates []string) (string, error) {
	system := "你是一个文本分类器。请把用户给出的文本归入指定候选类别中的恰好一个，" +
		"只输出该候选类别的原文，不要输出解释、标点或任何多余内容。候选类别：\n" +
		strings.Join(candidates, "\n")
	raw, err := s.complete(ctx, system, text)
	if err != nil {
		return "", err
	}
	return matchCategory(raw, candidates)
}

// OCRImage 调用云端 vision 模型识别本机图片文字。
func (s *AIPublicService) OCRImage(ctx context.Context, imagePath string) (string, error) {
	if s.pluginManager == nil {
		return "", fmt.Errorf("plugin manager unavailable")
	}
	info, err := os.Stat(imagePath)
	if err != nil {
		return "", fmt.Errorf("stat image: %w", err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("image path is a directory: %s", imagePath)
	}
	if info.Size() > aiPublicOCRImageMax {
		return "", fmt.Errorf("image too large: %d bytes > %d limit", info.Size(), aiPublicOCRImageMax)
	}
	cm := s.pluginManager.GetConfigManager()
	if cm == nil {
		return "", fmt.Errorf("config manager unavailable")
	}
	settings := cm.GetAppConfigManager().GetOCRModel()
	if settings == nil || strings.TrimSpace(settings.APIKey) == "" ||
		strings.TrimSpace(settings.BaseURL) == "" || strings.TrimSpace(settings.Model) == "" {
		return "", fmt.Errorf("cloud OCR not configured")
	}
	cfg := &plugin.OCRModelConfig{
		Provider: settings.Provider,
		APIKey:   settings.APIKey,
		BaseURL:  settings.BaseURL,
		Model:    settings.Model,
	}
	// 云端调用在独立 HTTP client 内部超时；ctx 取消（RPC 超时返回后）由 GC 回收连接。
	return pickup.RecognizeCloudImage(cfg, imagePath, aiPublicOCRTimeout)
}

// OCRImageLocal 仅用本地 OCR 模型识别（离线）；插件 prefer_local 请求落在这里，
// 本地未装模型/失败时由 ParentRPC 层回退云端 vision。
func (s *AIPublicService) OCRImageLocal(ctx context.Context, imagePath string) (string, error) {
	if s.localOCR == nil {
		return "", fmt.Errorf("local ocr unavailable")
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	default:
	}
	info, err := os.Stat(imagePath)
	if err != nil {
		return "", fmt.Errorf("stat image: %w", err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("image path is a directory: %s", imagePath)
	}
	if info.Size() > aiPublicOCRImageMax {
		return "", fmt.Errorf("image too large: %d bytes > %d limit", info.Size(), aiPublicOCRImageMax)
	}
	return s.localOCR.RecognizeImageLocal(imagePath)
}

// Embed 经 vector.generate_embeddings 钩子批量生成文本向量。
func (s *AIPublicService) Embed(ctx context.Context, texts []string) ([][]float32, int, error) {
	if s.pluginManager == nil || !s.pluginManager.HasHooks(plugin.HookVectorGenerateEmbeddings) {
		return nil, 0, fmt.Errorf("embed channel unavailable: vector plugin not ready")
	}
	params, _ := json.Marshal(map[string][]string{"texts": texts})
	select {
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	default:
	}
	raw := s.pluginManager.TriggerHook(plugin.HookVectorGenerateEmbeddings, params)
	return parseEmbeddingsReply(raw, len(texts))
}

// ============================================================================
// 输出解析纯函数（独立于网络通道，可直接单测）
// ============================================================================

// parseTagList 从 LLM 原始输出中容错解析标签列表：
// 优先按 JSON 数组解析；失败时按换行/逗号/顿号/分号切分，剥离序号、引号与项目符号，
// 去空、去重并截断到 maxTags。
func parseTagList(raw string, maxTags int) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var jsonTags []string
	if err := json.Unmarshal([]byte(raw), &jsonTags); err == nil {
		return normalizeTags(jsonTags, maxTags)
	}
	// 兼容模型把数组包在代码块或解释文字里：截取首个 [ 与末个 ] 之间再试一次
	if start, end := strings.Index(raw, "["), strings.LastIndex(raw, "]"); start >= 0 && end > start {
		var inner []string
		if err := json.Unmarshal([]byte(raw[start:end+1]), &inner); err == nil {
			return normalizeTags(inner, maxTags)
		}
	}
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		switch r {
		case '\n', '\r', ',', '，', '、', ';', '；', '\t':
			return true
		}
		return false
	})
	return normalizeTags(fields, maxTags)
}

// normalizeTags 清洗标签：去空白/引号/书名号/前导序号与项目符号，去空去重，截断到上限。
func normalizeTags(in []string, maxTags int) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, t := range in {
		t = strings.TrimSpace(t)
		t = strings.Trim(t, "\"'`“”‘’《》[]()（）")
		t = strings.TrimSpace(t)
		// 剥离「1.」「2、」「- 」「* 」等前导
		t = trimLeadingMarker(t)
		// 分隔符同时也是序号符（如「2、」被顿号切开后残留的纯数字 "2"），丢弃
		if t == "" || isAllDigits(t) || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
		if len(out) >= maxTags {
			break
		}
	}
	return out
}

// trimLeadingMarker 去掉前导序号（如 "1. "、"2、"、"- "、"* "）。
func trimLeadingMarker(s string) string {
	// 项目符号
	if strings.HasPrefix(s, "-") || strings.HasPrefix(s, "*") || strings.HasPrefix(s, "·") {
		s = strings.TrimSpace(s[1:])
	}
	// 数字序号：找到第一个 ".、)．" 分隔符
	for i, r := range s {
		if r >= '0' && r <= '9' {
			continue
		}
		if i > 0 && (r == '.' || r == '、' || r == ')' || r == '．') {
			s = strings.TrimSpace(s[i+1:])
		}
		break
	}
	return strings.TrimSpace(s)
}

// isAllDigits 判断字符串是否全部由 ASCII 数字组成（序号残片过滤）。
func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// matchCategory 把 LLM 输出匹配回候选类别：
// 归一化（去空白与标点、小写）后依次尝试精确相等、候选包含输出、输出包含候选。
func matchCategory(raw string, candidates []string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("llm returned empty category")
	}
	norm := normalizeCategory(raw)
	for _, c := range candidates {
		if normalizeCategory(c) == norm {
			return c, nil
		}
	}
	for _, c := range candidates {
		nc := normalizeCategory(c)
		if strings.Contains(nc, norm) || strings.Contains(norm, nc) {
			return c, nil
		}
	}
	return "", fmt.Errorf("llm category %q is not among candidates", raw)
}

// normalizeCategory 类别归一化：去全部空白与常见标点，转小写。
func normalizeCategory(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			continue
		}
		switch r {
		case '.', ',', '，', '。', '、', ':', '：', '!', '！', '?', '？', '*', '`', '"', '\'':
			continue
		}
		b.WriteRune(r)
	}
	return strings.ToLower(b.String())
}

// parseEmbeddingsReply 解析 vector.generate_embeddings 钩子响应：
// {"code":0,"vectors":[[...]],"dimension":N}；code!=0 时取 message/detail 报错。
func parseEmbeddingsReply(raw []byte, wantCount int) ([][]float32, int, error) {
	var resp struct {
		Code      int         `json:"code"`
		Message   string      `json:"message"`
		Detail    string      `json:"detail"`
		Vectors   [][]float32 `json:"vectors"`
		Dimension int         `json:"dimension"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, 0, fmt.Errorf("parse embeddings response: %w", err)
	}
	if resp.Code != 0 {
		msg := resp.Message
		if resp.Detail != "" {
			msg = resp.Detail
		}
		return nil, 0, fmt.Errorf("embedding failed: %s", msg)
	}
	if len(resp.Vectors) == 0 {
		return nil, 0, fmt.Errorf("embedding returned no vectors")
	}
	if wantCount > 0 && len(resp.Vectors) != wantCount {
		return nil, 0, fmt.Errorf("embedding count mismatch: got %d want %d", len(resp.Vectors), wantCount)
	}
	dim := resp.Dimension
	if dim == 0 {
		dim = len(resp.Vectors[0])
	}
	return resp.Vectors, dim, nil
}
