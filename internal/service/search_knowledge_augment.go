package service

import (
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"
	"time"

	execsearch "github.com/a508729728-maker/trace-local-ai/internal/execution/search"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
)

// 普通搜索的知识库补充检索（f5）：智能工坊 RAG 命中以异步事件回填到搜索结果，
// 与文件搜索解耦——插件未运行、索引为空、超时均静默降级，绝不拖慢主搜索链路。
const (
	// knowledgeAugmentBudget 单次知识库检索预算（异步执行，超时直接放弃）
	knowledgeAugmentBudget = 1500 * time.Millisecond
	// knowledgeAugmentTopK 向量召回量：按文档聚合后仍需保证足够候选
	knowledgeAugmentTopK = 12
	// knowledgeAugmentLimit 普通搜索最多补充的知识库文档数
	knowledgeAugmentLimit = 3
	// knowledgeAugmentCooldown 同一查询的补充检索冷却（翻页/连续搜索复用，避免重复打插件）
	knowledgeAugmentCooldown = 60 * time.Second
	// knowledgeAugmentMinRunes 最短查询长度：单字噪声过大，不触发语义检索
	knowledgeAugmentMinRunes = 2
	// knowledgeSnippetRunes 副标题摘要最大字符数
	knowledgeSnippetRunes = 100
	// knowledgePayloadSep 结果 Payload 编码分隔符：知识库 ID | 文档 ID
	knowledgePayloadSep = "|"
	// knowledgeAugmentMinScore 知识库回填相关性下限（病灶A）：迟到增补不参与主结果
	// 融合、直接追加前端，弱相关条目是纯废料——对齐语义回填 backfillMinScore=0.7。
	// 插件侧 min_score（SemanticMinScoreFloor=0.42）只是召回放宽，此处是展示前最后一道闸。
	knowledgeAugmentMinScore = 0.7
)

// SetKnowledgeAugmentHook 注入知识库结果异步回填钩子（f5）。
// 仅在有命中时回调，由组合根（main）接线 Wails 事件推送前端增量合并。
func (s *SearchService) SetKnowledgeAugmentHook(hook func(query string, items []model.SearchItem)) {
	if s == nil {
		return
	}
	s.knowledgeMu.Lock()
	s.knowledgeAugmentHook = hook
	s.knowledgeMu.Unlock()
}

// scheduleKnowledgeAugment 异步安排一次知识库补充检索（不阻塞搜索主链路）。
// 过滤条件：未接线 hook、智能工坊未运行、空/单字查询、URL/路径意图、冷却中、同一查询在途。
func (s *SearchService) scheduleKnowledgeAugment(rawQuery string) {
	query := strings.TrimSpace(rawQuery)
	if s == nil || s.pluginManager == nil || len([]rune(query)) < knowledgeAugmentMinRunes {
		return
	}
	// URL/路径意图不检索知识库（与语义搜索跳过规则保持一致）
	if s.classifyIntent(query).SkipSemantic {
		return
	}

	s.knowledgeMu.Lock()
	if s.knowledgeAugmentHook == nil {
		s.knowledgeMu.Unlock()
		return
	}
	if query == s.knowledgeLastQuery && time.Since(s.knowledgeLastAt) < knowledgeAugmentCooldown {
		s.knowledgeMu.Unlock()
		return
	}
	if s.knowledgeInFlight == nil {
		s.knowledgeInFlight = make(map[string]struct{})
	}
	if _, busy := s.knowledgeInFlight[query]; busy {
		s.knowledgeMu.Unlock()
		return
	}
	s.knowledgeInFlight[query] = struct{}{}
	hook := s.knowledgeAugmentHook
	s.knowledgeMu.Unlock()

	go func() {
		items := s.searchKnowledgeItems(query)

		s.knowledgeMu.Lock()
		delete(s.knowledgeInFlight, query)
		if len(items) > 0 {
			// 仅成功命中才进入冷却，索引刚重建后可立即重试
			s.knowledgeLastQuery = query
			s.knowledgeLastAt = time.Now()
		}
		s.knowledgeMu.Unlock()

		if len(items) > 0 {
			hook(query, items)
		}
	}()
}

// searchKnowledgeItems 通过智能工坊 rag.search_all 检索所有知识库，转换为搜索结果条目。
// 同一文档的多个分块按最高分聚合去重，最终按分数取前 knowledgeAugmentLimit 条。
func (s *SearchService) searchKnowledgeItems(query string) []model.SearchItem {
	if s.pluginManager == nil || !s.pluginManager.HasHooks(plugin.HookRAGSearchAll) {
		return nil
	}
	params, err := json.Marshal(map[string]interface{}{
		"query":     query,
		"top_k":     knowledgeAugmentTopK,
		"min_score": execsearch.SemanticMinScoreFloor,
	})
	if err != nil {
		return nil
	}

	// TriggerHook 是同步 RPC：放独立 goroutine + 预算超时，插件卡死不影响后台任务退出
	rawC := make(chan []byte, 1)
	go func() { rawC <- s.pluginManager.TriggerHook(plugin.HookRAGSearchAll, params) }()

	var raw []byte
	select {
	case raw = <-rawC:
	case <-time.After(knowledgeAugmentBudget):
		s.logger.Debugf("[Search] Knowledge augment timeout: query=%q, budget=%s", query, knowledgeAugmentBudget)
		return nil
	}

	var resp struct {
		Chunks     []model.Chunk     `json:"chunks"`
		References []model.Reference `json:"references"`
		Error      string            `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || len(resp.Chunks) == 0 {
		return nil
	}

	scores := make(map[string]float64, len(resp.References))
	for _, ref := range resp.References {
		scores[ref.ChunkID] = ref.Score
	}

	// 按文档聚合：同一知识库文档的多个分块只展示一条，取最高相似度
	docIndex := make(map[string]int, len(resp.Chunks))
	items := make([]model.SearchItem, 0, knowledgeAugmentLimit)
	for _, chunk := range resp.Chunks {
		// 只保留知识库文档：主程序文件索引命中的 chunk 没有 KBID，文件结果已由 Files 提供
		if chunk.KBID == "" || chunk.DocID == "" {
			continue
		}
		payload := chunk.KBID + knowledgePayloadSep + chunk.DocID
		score := scores[chunk.ID]
		if idx, ok := docIndex[payload]; ok {
			if score > items[idx].Score {
				items[idx].Score = score
			}
			continue
		}
		docIndex[payload] = len(items)
		items = append(items, buildKnowledgeItem(chunk, score))
	}

	sort.SliceStable(items, func(i, j int) bool { return items[i].Score > items[j].Score })
	// 病灶A：低于相关性下限的条目不回填前端（references 缺失时 Score 为 0，同样被滤）
	filtered := items[:0]
	for _, it := range items {
		if it.Score >= knowledgeAugmentMinScore {
			filtered = append(filtered, it)
		}
	}
	items = filtered
	if len(items) > knowledgeAugmentLimit {
		items = items[:knowledgeAugmentLimit]
	}
	return items
}

// buildKnowledgeItem 把 RAG 分块转换为知识库搜索结果条目。
// PreviewPath 取分块来源路径：文件导入型文档指向原件（预览原件），
// 手写/推送型文档指向知识库内部正文 txt（预览正文），即"优先原件、否则正文"的落点。
func buildKnowledgeItem(chunk model.Chunk, score float64) model.SearchItem {
	return model.SearchItem{
		Type:        model.ItemTypeKnowledge,
		Provider:    plugin.PluginIDVector,
		Title:       knowledgeItemTitle(chunk),
		Subtitle:    knowledgeSnippet(chunk.Content),
		Action:      model.ItemActionOpenKnowledge,
		Payload:     chunk.KBID + knowledgePayloadSep + chunk.DocID,
		PreviewPath: strings.TrimSpace(chunk.Metadata.SourceFile),
		Score:       score,
	}
}

// knowledgeItemTitle 结果标题：文档展示标题（推送方原标题） > 分块章节标题 > 来源文件名（去扩展名） > 兜底文案
func knowledgeItemTitle(chunk model.Chunk) string {
	if docTitle := strings.TrimSpace(chunk.Metadata.DocTitle); docTitle != "" {
		return docTitle
	}
	if title := strings.TrimSpace(chunk.Metadata.Title); title != "" {
		return title
	}
	if src := strings.TrimSpace(chunk.Metadata.SourceFile); src != "" {
		base := filepath.Base(src)
		if base != "" && base != "." && base != string(filepath.Separator) {
			return strings.TrimSuffix(base, filepath.Ext(base))
		}
	}
	return "知识库文档"
}

// knowledgeSnippet 分块内容压缩为单行摘要（截断到 knowledgeSnippetRunes）
func knowledgeSnippet(content string) string {
	text := strings.Join(strings.Fields(content), " ")
	runes := []rune(text)
	if len(runes) > knowledgeSnippetRunes {
		return string(runes[:knowledgeSnippetRunes]) + "…"
	}
	return text
}
