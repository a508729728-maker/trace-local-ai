package plugin

import (
	"context"
	"fmt"
	"time"
	"unicode/utf8"
)

// ============================================================================
// ai.* 公共 AI 服务命名空间（阶段三·智能化阶梯二）
//
// 子进程插件（拾趣套件/第三方插件）需要摘要、标签、分类、OCR、向量化等通用 AI
// 能力时，统一经 ParentRPC 调用主进程，由主进程收口三件事：
//  1. Token 预算：文本类输入默认只处理前 500 字（rune 安全），防止插件误传整份
//     文档导致账单爆炸；是否发生截断通过 reply.Truncated 透明告知调用方；
//  2. 配置权威源：LLM/OCR Key 与 BaseURL 只认主进程 app_config.json，插件不各自
//     持钥、不重复实现上游客户端；
//  3. 失败降级：所有 ai.* 方法失败仅返回普通 error，调用方必须按「无 AI 增强」
//     降级继续核心功能（搜索/剪贴板/导航等不得被 AI 故障拖死）。
//
// 通道取舍：按《通道收敛路由规则》ai.* 理想态走 HTTP 数据面（G-1），但 500 字
// 小 payload 在现有 ParentRPC（控制面）即可承载，故阶梯二沿用 ParentRPC 新增方法，
// 与 GetLLMConfigs/GetOCRModelSettings 同模式；后续大 payload 化时再迁 HTTP。
// ============================================================================

const (
	// AIDefaultTextBudget 文本类请求的输入预算（rune 数）。默认只处理前 500 字。
	AIDefaultTextBudget = 500
	// AIDefaultSummarySize 摘要输出字数上限缺省值（仅作为 prompt 约束）。
	AIDefaultSummarySize = 200
	// AIDefaultMaxTags 标签抽取数量上限缺省值。
	AIDefaultMaxTags = 10
	// AIMaxCandidates 单次分类候选类别数上限（防 prompt 膨胀）。
	AIMaxCandidates = 20
	// AIMaxEmbedTexts 单次批量向量化条数上限（本地 ONNX 批量保护）。
	AIMaxEmbedTexts = 16
	// AIEmbedTextBudget 单条向量化文本长度上限（rune）。
	AIEmbedTextBudget = 2000

	aiTextCallTimeout  = 60 * time.Second // LLM 文本类调用（摘要/标签/分类）
	aiOCRCallTimeout   = 90 * time.Second // 云端 vision OCR 可能较慢
	aiEmbedCallTimeout = 60 * time.Second // 批量向量化
)

// AIPublicHandler ai.* 公共服务处理器（由主程序 Kernel 注入实现）。
// plugin 包处于依赖底层，不能 import service 包，故以接口倒置依赖，
// 与 mainUIAction/fileIterator 等注入点同模式。handler 为 nil 时
// ParentRPC 的 ai.* 方法统一返回 "ai public service unavailable"。
type AIPublicHandler interface {
	// Summarize 对文本生成摘要；maxChars 为期望输出字数上限（<=0 用缺省）。
	Summarize(ctx context.Context, text string, maxChars int) (string, error)
	// ExtractTags 从文本抽取关键词/标签；maxTags 为数量上限（<=0 用缺省）。
	ExtractTags(ctx context.Context, text string, maxTags int) ([]string, error)
	// Classify 在给定候选类别中为文本归类，返回值必须是 candidates 之一。
	Classify(ctx context.Context, text string, candidates []string) (string, error)
	// OCRImage 对本机图片文件做文字识别（云端 vision；配置缺失时返回错误）。
	OCRImage(ctx context.Context, imagePath string) (string, error)
	// OCRImageLocal 仅用本地 OCR 模型识别图片文字（离线；模型未就绪返回错误）。
	OCRImageLocal(ctx context.Context, imagePath string) (string, error)
	// Embed 批量生成文本向量，返回向量切片与维度。
	Embed(ctx context.Context, texts []string) ([][]float32, int, error)
}

// TruncateTextBudget 按 rune 把文本截断到预算以内；超长时第二个返回值为 true。
// maxRunes<=0 时使用 AIDefaultTextBudget。按 rune 而非字节截断，避免切断中文多字节字符。
func TruncateTextBudget(text string, maxRunes int) (string, bool) {
	if maxRunes <= 0 {
		maxRunes = AIDefaultTextBudget
	}
	if utf8.RuneCountInString(text) <= maxRunes {
		return text, false
	}
	return string([]rune(text)[:maxRunes]), true
}

// runAIWithTimeout 在独立 goroutine 中执行 handler 调用并施加超时，
// 避免上游 LLM/vision 长时间阻塞占用 RPC 协程。
func runAIWithTimeout(timeout time.Duration, fn func(ctx context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- fn(ctx)
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return fmt.Errorf("ai public call timeout after %v", timeout)
	}
}

// aiHandlerOrErr 取出主程序注入的公共 AI 处理器；未注入时返回错误（调用方降级）。
func (s *ParentRPCService) aiHandlerOrErr() (AIPublicHandler, error) {
	h := s.manager.aiPublicHandler()
	if h == nil {
		return nil, fmt.Errorf("ai public service unavailable")
	}
	return h, nil
}

// ——— ai.summarize ———

// AISummarizeArgs 摘要请求参数
type AISummarizeArgs struct {
	Token    string `json:"token"`
	Text     string `json:"text"`
	MaxChars int    `json:"max_chars"` // 期望输出字数上限，<=0 使用缺省 200
}

// AISummarizeReply 摘要响应；Truncated=true 表示输入超出 500 字预算已被主进程截断
type AISummarizeReply struct {
	Summary   string `json:"summary"`
	Truncated bool   `json:"truncated"`
}

// AISummarize 子进程请求主进程生成文本摘要（ai.summarize）
func (s *ParentRPCService) AISummarize(args *AISummarizeArgs, reply *AISummarizeReply) error {
	s.mu.RLock()
	valid := s.tokens[args.Token]
	s.mu.RUnlock()
	if !valid {
		return fmt.Errorf("unauthorized: invalid session token")
	}
	handler, err := s.aiHandlerOrErr()
	if err != nil {
		return err
	}
	// Token 预算收口在主进程：插件传超长文本一律截断后再送上游
	text, truncated := TruncateTextBudget(args.Text, AIDefaultTextBudget)
	maxChars := args.MaxChars
	if maxChars <= 0 {
		maxChars = AIDefaultSummarySize
	}
	if err := runAIWithTimeout(aiTextCallTimeout, func(ctx context.Context) error {
		out, err := handler.Summarize(ctx, text, maxChars)
		if err != nil {
			return err
		}
		reply.Summary = out
		return nil
	}); err != nil {
		return err
	}
	reply.Truncated = truncated
	return nil
}

// ——— ai.extract_tags ———

// AIExtractTagsArgs 标签抽取请求参数
type AIExtractTagsArgs struct {
	Token   string `json:"token"`
	Text    string `json:"text"`
	MaxTags int    `json:"max_tags"` // 标签数量上限，<=0 使用缺省 10
}

// AIExtractTagsReply 标签抽取响应
type AIExtractTagsReply struct {
	Tags      []string `json:"tags"`
	Truncated bool     `json:"truncated"`
}

// AIExtractTags 子进程请求主进程抽取文本标签（ai.extract_tags）
func (s *ParentRPCService) AIExtractTags(args *AIExtractTagsArgs, reply *AIExtractTagsReply) error {
	s.mu.RLock()
	valid := s.tokens[args.Token]
	s.mu.RUnlock()
	if !valid {
		return fmt.Errorf("unauthorized: invalid session token")
	}
	handler, err := s.aiHandlerOrErr()
	if err != nil {
		return err
	}
	text, truncated := TruncateTextBudget(args.Text, AIDefaultTextBudget)
	maxTags := args.MaxTags
	if maxTags <= 0 {
		maxTags = AIDefaultMaxTags
	}
	if err := runAIWithTimeout(aiTextCallTimeout, func(ctx context.Context) error {
		tags, err := handler.ExtractTags(ctx, text, maxTags)
		if err != nil {
			return err
		}
		reply.Tags = tags
		return nil
	}); err != nil {
		return err
	}
	reply.Truncated = truncated
	return nil
}

// ——— ai.classify ———

// AIClassifyArgs 文本分类请求参数；候选类别必填且不超过 AIMaxCandidates 个
type AIClassifyArgs struct {
	Token      string   `json:"token"`
	Text       string   `json:"text"`
	Candidates []string `json:"candidates"`
}

// AIClassifyReply 文本分类响应；Category 为命中的候选类别原文
type AIClassifyReply struct {
	Category  string `json:"category"`
	Truncated bool   `json:"truncated"`
}

// AIClassify 子进程请求主进程在候选类别中归类文本（ai.classify）
func (s *ParentRPCService) AIClassify(args *AIClassifyArgs, reply *AIClassifyReply) error {
	s.mu.RLock()
	valid := s.tokens[args.Token]
	s.mu.RUnlock()
	if !valid {
		return fmt.Errorf("unauthorized: invalid session token")
	}
	handler, err := s.aiHandlerOrErr()
	if err != nil {
		return err
	}
	if len(args.Candidates) == 0 {
		return fmt.Errorf("candidates must not be empty")
	}
	if len(args.Candidates) > AIMaxCandidates {
		return fmt.Errorf("too many candidates: %d > %d", len(args.Candidates), AIMaxCandidates)
	}
	text, truncated := TruncateTextBudget(args.Text, AIDefaultTextBudget)
	if err := runAIWithTimeout(aiTextCallTimeout, func(ctx context.Context) error {
		category, err := handler.Classify(ctx, text, args.Candidates)
		if err != nil {
			return err
		}
		reply.Category = category
		return nil
	}); err != nil {
		return err
	}
	reply.Truncated = truncated
	return nil
}

// ——— ai.ocr_image ———

// AIOCRImageArgs 图片 OCR 请求参数；只传本机图片路径，不传 base64（与
// GetVectorData 传路径同哲学，主进程同用户权限可读子进程插件目录下的文件）。
type AIOCRImageArgs struct {
	Token     string `json:"token"`
	ImagePath string `json:"image_path"`
	// PreferLocal 本地模型优先（扫描版文档批量 OCR 用：离线、免费、隐私不出本机），
	// 本地未就绪或识别为空时主进程自动回退云端 vision。
	PreferLocal bool `json:"prefer_local,omitempty"`
}

// AIOCRImageReply 图片 OCR 响应
type AIOCRImageReply struct {
	Text string `json:"text"`
}

// AIOCRImage 子进程请求主进程识别图片文字（ai.ocr_image）
func (s *ParentRPCService) AIOCRImage(args *AIOCRImageArgs, reply *AIOCRImageReply) error {
	s.mu.RLock()
	valid := s.tokens[args.Token]
	s.mu.RUnlock()
	if !valid {
		return fmt.Errorf("unauthorized: invalid session token")
	}
	handler, err := s.aiHandlerOrErr()
	if err != nil {
		return err
	}
	if args.ImagePath == "" {
		return fmt.Errorf("image_path must not be empty")
	}
	// 本地优先：扫描版文档 OCR 走本机 PaddleOCR（离线免费）；未装模型/识别失败再回退云端
	if args.PreferLocal {
		localErr := runAIWithTimeout(aiOCRCallTimeout, func(ctx context.Context) error {
			text, err := handler.OCRImageLocal(ctx, args.ImagePath)
			if err != nil {
				return err
			}
			reply.Text = text
			return nil
		})
		if localErr == nil {
			return nil
		}
	}
	return runAIWithTimeout(aiOCRCallTimeout, func(ctx context.Context) error {
		text, err := handler.OCRImage(ctx, args.ImagePath)
		if err != nil {
			return err
		}
		reply.Text = text
		return nil
	})
}

// ——— ai.embed ———

// AIEmbedArgs 批量文本向量化请求参数；条数 ≤ AIMaxEmbedTexts、单条 ≤ AIEmbedTextBudget rune
type AIEmbedArgs struct {
	Token string   `json:"token"`
	Texts []string `json:"texts"`
}

// AIEmbedReply 批量文本向量化响应
type AIEmbedReply struct {
	Vectors [][]float32 `json:"vectors"`
	Dim     int         `json:"dim"`
}

// AIEmbed 子进程请求主进程生成文本向量（ai.embed）。
// 向量化走本地/轻量模型，不吃 LLM Token，预算约束体现为条数与单条长度硬上限。
func (s *ParentRPCService) AIEmbed(args *AIEmbedArgs, reply *AIEmbedReply) error {
	s.mu.RLock()
	valid := s.tokens[args.Token]
	s.mu.RUnlock()
	if !valid {
		return fmt.Errorf("unauthorized: invalid session token")
	}
	handler, err := s.aiHandlerOrErr()
	if err != nil {
		return err
	}
	if len(args.Texts) == 0 {
		return fmt.Errorf("texts must not be empty")
	}
	if len(args.Texts) > AIMaxEmbedTexts {
		return fmt.Errorf("too many texts: %d > %d", len(args.Texts), AIMaxEmbedTexts)
	}
	for i, t := range args.Texts {
		if utf8.RuneCountInString(t) > AIEmbedTextBudget {
			return fmt.Errorf("texts[%d] exceeds %d runes", i, AIEmbedTextBudget)
		}
	}
	return runAIWithTimeout(aiEmbedCallTimeout, func(ctx context.Context) error {
		vecs, dim, err := handler.Embed(ctx, args.Texts)
		if err != nil {
			return err
		}
		reply.Vectors = vecs
		reply.Dim = dim
		return nil
	})
}

// ============================================================================
// 子进程侧客户端方法（ParentRPCClient）
// ============================================================================

// AISummarize 请求主进程生成摘要（60s 超时）。失败时调用方必须降级为无摘要流程。
func (c *ParentRPCClient) AISummarize(text string, maxChars int) (summary string, truncated bool, err error) {
	args := &AISummarizeArgs{Token: c.token, Text: text, MaxChars: maxChars}
	var reply AISummarizeReply
	if err = c.callWithTimeout(aiTextCallTimeout, "ParentRPC.AISummarize", args, &reply); err != nil {
		return "", false, err
	}
	return reply.Summary, reply.Truncated, nil
}

// AIExtractTags 请求主进程抽取标签（60s 超时）。
func (c *ParentRPCClient) AIExtractTags(text string, maxTags int) (tags []string, truncated bool, err error) {
	args := &AIExtractTagsArgs{Token: c.token, Text: text, MaxTags: maxTags}
	var reply AIExtractTagsReply
	if err = c.callWithTimeout(aiTextCallTimeout, "ParentRPC.AIExtractTags", args, &reply); err != nil {
		return nil, false, err
	}
	return reply.Tags, reply.Truncated, nil
}

// AIClassify 请求主进程在候选类别中归类文本（60s 超时）。
func (c *ParentRPCClient) AIClassify(text string, candidates []string) (category string, truncated bool, err error) {
	args := &AIClassifyArgs{Token: c.token, Text: text, Candidates: candidates}
	var reply AIClassifyReply
	if err = c.callWithTimeout(aiTextCallTimeout, "ParentRPC.AIClassify", args, &reply); err != nil {
		return "", false, err
	}
	return reply.Category, reply.Truncated, nil
}

// AIOCRImage 请求主进程识别本机图片文字（90s 超时）。
func (c *ParentRPCClient) AIOCRImage(imagePath string) (string, error) {
	args := &AIOCRImageArgs{Token: c.token, ImagePath: imagePath}
	var reply AIOCRImageReply
	if err := c.callWithTimeout(aiOCRCallTimeout, "ParentRPC.AIOCRImage", args, &reply); err != nil {
		return "", err
	}
	return reply.Text, nil
}

// AIOCRImageLocal 请求主进程识别图片文字，本地模型优先（未就绪回退云端）。
// 扫描版文档批量 OCR 走此入口：避免每页都走云端产生费用与联网依赖。
func (c *ParentRPCClient) AIOCRImageLocal(imagePath string) (string, error) {
	args := &AIOCRImageArgs{Token: c.token, ImagePath: imagePath, PreferLocal: true}
	var reply AIOCRImageReply
	// 本地 + 云端可能串行各跑一次，超时给到 2 倍
	if err := c.callWithTimeout(2*aiOCRCallTimeout, "ParentRPC.AIOCRImage", args, &reply); err != nil {
		return "", err
	}
	return reply.Text, nil
}

// AIEmbed 请求主进程批量生成文本向量（60s 超时）。
func (c *ParentRPCClient) AIEmbed(texts []string) (vectors [][]float32, dim int, err error) {
	args := &AIEmbedArgs{Token: c.token, Texts: texts}
	var reply AIEmbedReply
	if err = c.callWithTimeout(aiEmbedCallTimeout, "ParentRPC.AIEmbed", args, &reply); err != nil {
		return nil, 0, err
	}
	return reply.Vectors, reply.Dim, nil
}
