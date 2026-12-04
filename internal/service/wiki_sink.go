package service

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// 「沉淀为 Wiki」：把一段 AI 回复写入知识库文档。
//
// 判重与写入都通过智能工坊（vector 插件）的 RAG 钩子完成：
//   - rag.search_all        Top1 召回，相似度 > wikiSinkDuplicateThreshold 时回 conflict 让前端三选一
//   - rag.get_document_content  追加模式先读回原文
//   - rag.create_document   新建 / 覆盖 / 追加统一走 upsert；doc_id 为空即新建
//
// 写入走 rag.create_document 而不是 vector.sync：vector.sync 落的是主文件索引
// （hechugui_files，按磁盘路径建条目），知识库文档没有用户可见的真实文件路径，
// 走它只会在文件搜索里多出幽灵条目；rag.create_document 的 upsert 路径会对这篇文档
// 重新分块 + 向量化，本身就是"立刻增量索引这篇新文章"。
const (
	// wikiSinkDuplicateThreshold 判重阈值：高于此相似度视为同一篇笔记
	wikiSinkDuplicateThreshold = 0.85
	// wikiSinkSearchBudget 判重检索预算（插件卡死不阻塞按钮）
	wikiSinkSearchBudget = 3 * time.Second
	// wikiSinkWriteBudget 写入预算（含分块 + 向量化，给足时间）
	wikiSinkWriteBudget = 60 * time.Second
	// wikiSinkQueryRunes 判重 query 只取正文前若干字符，避免超长输入拖慢 embedding
	wikiSinkQueryRunes = 600
	// wikiSinkTitleRunes 自动推导标题的最大字符数（超出截断并加省略号）
	wikiSinkTitleRunes = 30
	// wikiSinkSearchTopK 判重只取 Top1
	wikiSinkSearchTopK = 1
	// wikiSinkAppendSeparator 追加模式下新旧正文的分隔
	wikiSinkAppendSeparator = "\n\n---\n\n"
)

// WikiSinkService 「沉淀为 Wiki」领域服务。
// 插件管理器通过 provider 惰性获取：kernel 初始化时插件管理器晚于服务层构建。
type WikiSinkService struct {
	pmProvider func() plugin.AppPluginPort
	logger     *utils.Logger
}

// NewWikiSinkService 创建沉淀服务。
func NewWikiSinkService(pmProvider func() plugin.AppPluginPort, logger *utils.Logger) *WikiSinkService {
	return &WikiSinkService{pmProvider: pmProvider, logger: logger}
}

// Sink 沉淀一段 AI 回复。首次调用（Mode 为空）先做 Top1 判重，
// 命中阈值返回 conflict（不写库）；用户选定后带 Mode/DocID 再次调用完成写入。
func (s *WikiSinkService) Sink(req model.WikiSinkRequest) (*model.WikiSinkResult, error) {
	content := strings.TrimSpace(req.Content)
	if content == "" {
		return nil, fmt.Errorf("AI 回复内容为空，无法沉淀")
	}

	pm := s.manager()
	if pm == nil || !pm.HasHooks(plugin.HookRAGSearchAll) {
		return nil, fmt.Errorf("智能工坊未运行，暂时无法写入知识库")
	}

	title := deriveWikiTitle(req.Title, content)
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	targetKB, kbName := s.pickKnowledgeBase(pm, strings.TrimSpace(req.KBID))
	if targetKB == "" {
		// 没有任何可用知识库：回 need_kb 而不是 error，前端据此给出"请先选择一个知识库"
		return &model.WikiSinkResult{Status: model.WikiSinkStatusNeedKB}, nil
	}

	// 首次探测：Top1 相似度超阈值直接回 conflict，不落库
	if mode == "" {
		if dup := s.findDuplicate(pm, title, content); dup != nil {
			if name := s.kbNameOf(pm, dup.KBID); name != "" {
				kbName = name
			}
			return &model.WikiSinkResult{
				Status:   model.WikiSinkStatusConflict,
				KBID:     dup.KBID,
				KBName:   kbName,
				DocID:    dup.DocID,
				Title:    dup.Title,
				Score:    dup.Score,
				Existing: dup,
			}, nil
		}
	}

	docID := ""
	finalContent := content
	switch mode {
	case model.WikiSinkModeOverwrite, model.WikiSinkModeAppend:
		docID = strings.TrimSpace(req.DocID)
		if docID == "" {
			return nil, fmt.Errorf("缺少目标文档 ID，无法覆盖或追加")
		}
		if mode == model.WikiSinkModeAppend {
			old, err := s.readDocument(pm, targetKB, docID)
			if err != nil {
				return nil, err
			}
			if old = strings.TrimSpace(old); old != "" {
				finalContent = old + wikiSinkAppendSeparator + content
			}
		}
	default: // "" / "new"：新建
		docID = ""
	}

	newDocID, err := s.writeDocument(pm, targetKB, docID, title, finalContent)
	if err != nil {
		return nil, err
	}
	status := model.WikiSinkStatusCreated
	if docID != "" {
		status = model.WikiSinkStatusUpdated
	}
	return &model.WikiSinkResult{
		Status: status,
		KBID:   targetKB,
		KBName: kbName,
		DocID:  newDocID,
		Title:  title,
	}, nil
}

// findDuplicate 用正文前若干字符做 Top1 召回，返回相似度超阈值的已有文档（无命中返回 nil）。
func (s *WikiSinkService) findDuplicate(pm plugin.AppPluginPort, title, content string) *model.WikiSinkDuplicate {
	raw, err := s.callHook(pm, plugin.HookRAGSearchAll, map[string]interface{}{
		"query":     wikiQuery(title, content),
		"top_k":     wikiSinkSearchTopK,
		"min_score": 0,
	}, wikiSinkSearchBudget)
	if err != nil {
		// 判重是"锦上添花"：检索失败不应阻断沉淀，按无重复继续新建
		s.logDebug("[WikiSink] duplicate check skipped: %v", err)
		return nil
	}

	var resp struct {
		Chunks     []model.Chunk     `json:"chunks"`
		References []model.Reference `json:"references"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		s.logDebug("[WikiSink] duplicate check unmarshal failed: %v", err)
		return nil
	}
	if len(resp.Chunks) == 0 {
		return nil
	}

	scores := make(map[string]float64, len(resp.References))
	for _, ref := range resp.References {
		scores[ref.ChunkID] = ref.Score
	}

	var best *model.WikiSinkDuplicate
	for _, chunk := range resp.Chunks {
		// 只认知识库文档（主文件索引的 chunk 没有 KBID/DocID）
		if chunk.KBID == "" || chunk.DocID == "" {
			continue
		}
		score := scores[chunk.ID]
		if score <= wikiSinkDuplicateThreshold {
			continue
		}
		if best == nil || score > best.Score {
			best = &model.WikiSinkDuplicate{
				KBID:  chunk.KBID,
				DocID: chunk.DocID,
				Title: wikiChunkTitle(chunk),
				Score: score,
			}
		}
	}
	return best
}

// readDocument 读回已有文档正文（追加模式用）。
func (s *WikiSinkService) readDocument(pm plugin.AppPluginPort, kbID, docID string) (string, error) {
	raw, err := s.callHook(pm, plugin.HookRAGGetDocumentContent, map[string]interface{}{
		"kb_id":  kbID,
		"doc_id": docID,
	}, wikiSinkSearchBudget)
	if err != nil {
		return "", err
	}
	var resp struct {
		Content string `json:"content"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", fmt.Errorf("解析原文档内容失败: %w", err)
	}
	if resp.Error != "" {
		return "", fmt.Errorf("%s", resp.Error)
	}
	return resp.Content, nil
}

// writeDocument 新建（docID 为空）或覆盖（docID 非空，upsert）文档，返回最终文档 ID。
func (s *WikiSinkService) writeDocument(pm plugin.AppPluginPort, kbID, docID, title, content string) (string, error) {
	payload := map[string]interface{}{
		"kb_id":   kbID,
		"title":   title,
		"content": content,
	}
	if docID != "" {
		payload["doc_id"] = docID
	}

	raw, err := s.callHook(pm, plugin.HookRAGCreateDocument, payload, wikiSinkWriteBudget)
	if err != nil {
		return "", err
	}

	var resp struct {
		Status  string `json:"status"`
		Message string `json:"message"`
		Error   string `json:"error"`
		Doc     *struct {
			ID string `json:"id"`
		} `json:"doc"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", fmt.Errorf("解析知识库写入结果失败: %w", err)
	}
	if resp.Error != "" {
		return "", fmt.Errorf("%s", resp.Error)
	}
	if resp.Doc != nil && resp.Doc.ID != "" {
		return resp.Doc.ID, nil
	}
	return docID, nil
}

// callHook 同步触发插件钩子并加预算：插件卡死时按钮不会一直转圈。
func (s *WikiSinkService) callHook(pm plugin.AppPluginPort, event string, payload map[string]interface{}, budget time.Duration) ([]byte, error) {
	if !pm.HasHooks(event) {
		return nil, fmt.Errorf("智能工坊未注册 %s 能力", event)
	}
	params, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	done := make(chan []byte, 1)
	go func() { done <- pm.TriggerHook(event, params) }()

	select {
	case raw := <-done:
		if len(raw) == 0 {
			return nil, fmt.Errorf("知识库返回空响应")
		}
		return raw, nil
	case <-time.After(budget):
		return nil, fmt.Errorf("知识库响应超时（%s）", budget)
	}
}

// pickKnowledgeBase 解析目标知识库：优先用调用方指定的 ID，否则取第一个。
func (s *WikiSinkService) pickKnowledgeBase(pm plugin.AppPluginPort, want string) (string, string) {
	kbs := s.listKnowledgeBases(pm)
	if want != "" {
		for _, kb := range kbs {
			if kb.ID == want {
				return kb.ID, kb.Name
			}
		}
		return want, ""
	}
	if len(kbs) == 0 {
		return "", ""
	}
	return kbs[0].ID, kbs[0].Name
}

// kbNameOf 按 ID 查知识库名称（查不到返回空串）。
func (s *WikiSinkService) kbNameOf(pm plugin.AppPluginPort, kbID string) string {
	for _, kb := range s.listKnowledgeBases(pm) {
		if kb.ID == kbID {
			return kb.Name
		}
	}
	return ""
}

// listKnowledgeBases 拉取知识库列表（失败按空列表处理）。
func (s *WikiSinkService) listKnowledgeBases(pm plugin.AppPluginPort) []wikiKB {
	raw, err := s.callHook(pm, plugin.HookRAGListKB, map[string]interface{}{}, wikiSinkSearchBudget)
	if err != nil {
		s.logDebug("[WikiSink] list kb failed: %v", err)
		return nil
	}
	var resp struct {
		KBs []wikiKB `json:"kbs"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		s.logDebug("[WikiSink] list kb unmarshal failed: %v", err)
		return nil
	}
	return resp.KBs
}

type wikiKB struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (s *WikiSinkService) manager() plugin.AppPluginPort {
	if s == nil || s.pmProvider == nil {
		return nil
	}
	return s.pmProvider()
}

func (s *WikiSinkService) logDebug(format string, args ...interface{}) {
	if s != nil && s.logger != nil {
		s.logger.Debugf(format, args...)
	}
}

// wikiQuery 判重检索的 query：标题 + 正文前 wikiSinkQueryRunes 字符。
func wikiQuery(title, content string) string {
	runes := []rune(strings.TrimSpace(content))
	if len(runes) > wikiSinkQueryRunes {
		runes = runes[:wikiSinkQueryRunes]
	}
	q := strings.TrimSpace(title + "\n" + string(runes))
	if q == "" {
		return strings.TrimSpace(title)
	}
	return q
}

// wikiTitleFillerPrefixes AI 回复常见的无意义开场白：命中即剥离，剥离后为空则该行作废。
// 按长度降序排列，保证"当然可以"先于"当然"命中。
var wikiTitleFillerPrefixes = []string{
	"当然可以", "当然没问题", "没问题", "好的", "当然", "以下是", "下面是", "以下",
}

// deriveWikiTitle 从显式标题或正文推导文档标题。
//
// AI 回复的开头往往是"好的""以下是"、代码块或分隔线，直接取首行会很难看，因此：
//   - 跳过整段 Markdown 代码块（含围栏之间的内容）；
//   - 剥离 Markdown 标记与无意义开场白，剥离后为空或纯符号的行跳过；
//   - 首个有效行超过 wikiSinkTitleRunes 字符时截断并加省略号；
//   - 全篇都提取不到时用 Wiki_<时间戳> 兜底。
func deriveWikiTitle(explicit, content string) string {
	if t := strings.TrimSpace(explicit); t != "" {
		return truncateRunes(t, wikiSinkTitleRunes)
	}

	inCodeBlock := false
	for _, line := range strings.Split(content, "\n") {
		candidate := strings.TrimSpace(line)
		if strings.HasPrefix(candidate, "```") {
			inCodeBlock = !inCodeBlock
			continue
		}
		if inCodeBlock {
			continue
		}
		candidate = stripWikiTitleFiller(stripWikiTitleMarkers(candidate))
		if !hasWikiTitleText(candidate) {
			continue
		}
		return truncateRunes(candidate, wikiSinkTitleRunes)
	}
	return "Wiki_" + time.Now().Format("20060102_1504")
}

// stripWikiTitleMarkers 去掉行首的 Markdown 标记与加粗符号，并清掉行尾标点。
func stripWikiTitleMarkers(line string) string {
	s := strings.TrimSpace(line)
	s = strings.TrimLeft(s, "#>*-+ \t")
	s = strings.ReplaceAll(s, "**", "")
	s = strings.TrimSpace(s)
	return strings.TrimRight(s, "：:。.，,、；;！!？?")
}

// stripWikiTitleFiller 反复剥离无意义开场白（"好的，以下是……"这类嵌套前缀）。
func stripWikiTitleFiller(line string) string {
	s := line
	for {
		trimmed := s
		for _, prefix := range wikiTitleFillerPrefixes {
			if !strings.HasPrefix(trimmed, prefix) {
				continue
			}
			trimmed = strings.TrimSpace(strings.TrimLeft(trimmed[len(prefix):], "，,、；;：:！!？?。. \t"))
			break
		}
		if trimmed == s {
			return s
		}
		s = trimmed
	}
}

// hasWikiTitleText 标题必须至少含一个文字或数字，纯符号行（分隔线、表格线）作废。
func hasWikiTitleText(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// wikiChunkTitle 已有文档标题：文档展示标题 > 分块章节标题 > 来源文件名 > 兜底。
func wikiChunkTitle(chunk model.Chunk) string {
	if t := strings.TrimSpace(chunk.Metadata.DocTitle); t != "" {
		return t
	}
	if t := strings.TrimSpace(chunk.Metadata.Title); t != "" {
		return t
	}
	if src := strings.TrimSpace(chunk.Metadata.SourceFile); src != "" {
		base := filepath.Base(src)
		if base != "" && base != "." && base != string(filepath.Separator) {
			return strings.TrimSuffix(base, filepath.Ext(base))
		}
	}
	return "已有笔记"
}

// truncateRunes 按字符（非字节）截断，避免中文被切坏。
func truncateRunes(s string, max int) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= max {
		return string(runes)
	}
	return strings.TrimSpace(string(runes[:max])) + "…"
}
