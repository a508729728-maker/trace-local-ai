package service

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	execsearch "github.com/a508729728-maker/trace-local-ai/internal/execution/search"
	"github.com/a508729728-maker/trace-local-ai/internal/media"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ragCacheValue RAG 检索缓存条目（文本 + 引用）。
// §4.4 d-edge：检索结果（含超时后已完成的部分）写入 rag_cache 复用，
// 命中时同时恢复引用列表，保证前端引用展示与回答文本一致。
// Async=true 表示该条是「硬截止后迟到」的异步补入结果（P6）：只能用于下一轮上下文，
// 命中时需带上 [RETRIEVAL_ASYNC] 标记，且不覆盖本轮已返回结果。
type ragCacheValue struct {
	Text  string            `json:"text"`
	Refs  []model.Reference `json:"refs"`
	Async bool              `json:"async,omitempty"`
}

// 检索截止（P6 软/硬分离）：软截止只推状态提示，硬截止才放弃语义通道。
const (
	retrievalSoftDeadline = 15 * time.Second
	retrievalHardDeadline = 30 * time.Second
	// retrievalSoftStatusText 软截止提示文案（前端以 onStatus 展示，继续 loading）
	retrievalSoftStatusText = "⏳ 本地资料较多，正在深度检索中..."
)

// semanticState 语义通道本轮的结果状态，决定降级档位（P6 三档状态机）：
//
//	语义正常        → semanticOK          → 混合结果（A）
//	语义超时/不可用  → semanticTimeout/Unavailable → FTS5 + [RETRIEVAL_FALLBACK]（B）
//	语义+关键词均挂  → 由调用方判 [RETRIEVAL_UNAVAILABLE]（C）
type semanticState int

const (
	semanticOK            semanticState = iota
	semanticEmpty                       // 通道正常，但确实没有命中
	semanticTimeout                     // 硬截止放弃等待
	semanticUnavailable                 // 插件不可用/未初始化
	semanticFloorFiltered               // P3：有召回但全部低于引用相似度下限（0.6）——应拒答
)

// vectorHealthProbeTimeout 向量插件健康探测超时。
// 2s → 5s：索引构建期插件进程忙于 ONNX 推理/写库，2s 内经常来不及回包，
// 会被误判为"语义检索不可用"并降级到关键词（日志中的 health check timeout）。
// 5s 仍远小于 30s 硬截止，不会拖垮 AI 首字延迟。
const vectorHealthProbeTimeout = 5 * time.Second

// isVectorPluginQuickAvailable 快速检查向量插件语义通道是否就绪（5s 超时健康探测）。
// health = 存活（k8s liveness 语义，进程活着即 true），业务就绪另看 busy/embedder_ready：
// 插件忙（建索引/初始化/合并，ONNX 推理占满 CPU，插件侧 rpcHealth 既有契约：
// 「索引构建中一律标记 busy，让搜索侧降级为纯关键词搜索」）或嵌入模型未加载时返回 false，
// 调用方据此立即放弃语义通道降级 FTS5，而不是挂到 30s 硬截止干等（P3 AI 首问优化）。
func (s *AIService) isVectorPluginQuickAvailable() bool {
	s.lastHealthReason = ""
	if s.pluginManager == nil {
		s.lastHealthReason = "插件管理器未初始化"
		return false
	}
	// P3-1：走 Manager 薄转发（HasHooks，nil 安全），不直连 hookManager
	if !s.pluginManager.HasHooks(plugin.HookVectorHealth) {
		s.lastHealthReason = "vector 插件未注册 vector.health Hook"
		return false
	}

	healthCh := make(chan []byte, 1)
	go func() {
		healthCh <- s.pluginManager.TriggerHook(plugin.HookVectorHealth, []byte("{}"))
	}()

	select {
	case result := <-healthCh:
		var healthCheckError struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(result, &healthCheckError); err == nil && healthCheckError.Error != "" {
			s.lastHealthReason = "健康检查返回错误: " + healthCheckError.Error
			if execsearch.IsTransientError(healthCheckError.Error) {
				if s.logger != nil {
					s.logger.Debugf("[AI] Health check transient error, skipping: %s", healthCheckError.Error)
				}
				return false
			}
			if s.logger != nil {
				s.logger.Debugf("[AI] Health check error: %s", healthCheckError.Error)
			}
			return false
		}
		var health struct {
			Healthy       bool   `json:"healthy"`
			Busy          bool   `json:"busy"`
			EmbedderReady bool   `json:"embedder_ready"`
			Status        string `json:"status"`
		}
		if err := json.Unmarshal(result, &health); err != nil {
			s.lastHealthReason = "健康检查响应解析失败: " + err.Error()
			return false
		}
		if !health.Healthy {
			s.lastHealthReason = "插件未就绪（healthy=false，可能正在初始化或索引构建中）"
			return false
		}
		// P3 AI 首问优化：健康 ≠ 就绪。busy（建索引/初始化/合并中）或 embedder 未加载时
		// 语义通道立即放弃（state=semanticUnavailable → searchForTool 秒降级 FTS5），
		// 不再发起 HookRAGSearchAll 挂到 30s 硬截止干等。
		if health.Busy {
			s.lastHealthReason = "插件忙（status=" + health.Status + "），语义通道跳过，走关键词检索"
			if s.logger != nil {
				s.logger.Debugf("[AI] Vector plugin busy (%s), skipping semantic channel", health.Status)
			}
			return false
		}
		if !health.EmbedderReady {
			s.lastHealthReason = "嵌入模型未就绪（embedder_ready=false）"
			return false
		}
		return true
	case <-time.After(vectorHealthProbeTimeout):
		s.lastHealthReason = "健康检查超时（" + vectorHealthProbeTimeout.String() + " 无响应）"
		if s.logger != nil {
			s.logger.Warn("[AI] Vector plugin health check timeout (5s), skipping plugin search")
		}
		return false
	}
}

// searchKnowledgeBaseWithTimeout 语义通道检索（P6 软/硬截止分离）。
//
//   - 软截止 15s：仅通过 onStatus 提示「本地资料较多，正在深度检索中...」，继续等待；
//   - 硬截止 30s：立即返回（state=semanticTimeout），调用方改用 FTS5 结果兜底；
//   - 迟到的语义结果：写入 rag_cache 并标记 Async（异步补入），供下一轮上下文复用，
//     **不覆盖**本轮已返回结果（引用与置信度只在未截止时提交）。
func (s *AIService) searchKnowledgeBaseWithTimeout(ctx context.Context, query string, onStatus func(string)) (string, semanticState) {
	// 缓存命中：相同 query 直接复用（RAGCache TTL 5 分钟，天然覆盖重复提问场景）
	if s.ragCache != nil {
		if cached, ok := s.ragCache.Get(CacheKey(query)); ok {
			if v, isOK := cached.(ragCacheValue); isOK && v.Text != "" {
				conf := 0.0
				if len(v.Refs) > 0 {
					total := 0.0
					for _, ref := range v.Refs {
						total += ref.Score
					}
					conf = total / float64(len(v.Refs))
					if conf > 1.0 {
						conf = 1.0
					}
				}
				mapping := s.submitTurnRefs(ctx, v.Refs, conf)
				text := v.Text
				if v.Async {
					s.logD(ctx, "RAG 缓存命中（异步补入）：query=%q，引用 %d 条", query, len(v.Refs))
					text = retrievalAsyncNote + "\n" + text
				} else {
					s.logD(ctx, "RAG 缓存命中：query=%q，引用 %d 条", query, len(v.Refs))
				}
				return remapSourceLabels(text, mapping), semanticOK
			}
		}
	}

	// 检索协程用独立 ctx：硬截止取消的是「等待」，不是「检索本身」，
	// 这样迟到的结果才能作为异步补入写回缓存。
	bgCtx := context.WithoutCancel(ctx)

	type kbResult struct {
		text          string
		refs          []model.Reference
		conf          float64
		unavailable   bool
		floorFiltered bool // P3：有召回但全部低于引用相似度下限
	}
	resultCh := make(chan kbResult, 1)
	// abandoned 由主流程在每次返回前写入一次：true 表示本轮已放弃，结果只能异步补入
	abandoned := make(chan bool, 1)
	go func() {
		text, refs, conf, unavailable, floorFiltered := s.retrieveKnowledgeBase(bgCtx, query, onStatus)
		resultCh <- kbResult{text: text, refs: refs, conf: conf, unavailable: unavailable, floorFiltered: floorFiltered}

		late := <-abandoned
		if text == "" {
			return
		}
		s.cacheKBResult(query, text, refs, late)
		if late {
			s.logW(ctx, "语义检索迟到（超过硬截止 %v），已标记异步补入：query=%q", retrievalHardDeadline, query)
		}
	}()

	hardCtx, cancel := context.WithTimeout(ctx, retrievalHardDeadline)
	defer cancel()

	softTimer := time.NewTimer(retrievalSoftDeadline)
	defer softTimer.Stop()

	for {
		select {
		case res := <-resultCh:
			abandoned <- false
			if res.text == "" {
				if res.unavailable {
					return "", semanticUnavailable
				}
				if res.floorFiltered {
					return "", semanticFloorFiltered
				}
				return "", semanticEmpty
			}
			mapping := s.submitTurnRefs(ctx, res.refs, res.conf)
			return remapSourceLabels(res.text, mapping), semanticOK
		case <-softTimer.C:
			if onStatus != nil {
				onStatus(retrievalSoftStatusText)
			}
			s.logW(ctx, "语义检索超过软截止（%v），已提示用户继续等待", retrievalSoftDeadline)
			softTimer.Stop() // 只提示一次（Stop 后该 channel 不再触发）
		case <-hardCtx.Done():
			abandoned <- true
			s.logW(ctx, "语义检索达到硬截止（%v），放弃等待并降级为关键词检索", retrievalHardDeadline)
			return "", semanticTimeout
		}
	}
}

// cacheKBResult 写入 RAG 缓存（async=true 表示硬截止后迟到的异步补入结果）。
func (s *AIService) cacheKBResult(query, text string, refs []model.Reference, async bool) {
	if s.ragCache == nil || text == "" {
		return
	}
	copied := make([]model.Reference, len(refs))
	copy(copied, refs)
	s.ragCache.Set(CacheKey(query), ragCacheValue{Text: text, Refs: copied, Async: async})
}

// searchForTool search_files 工具的检索状态机（P6 三档降级）：
//
//	A 语义通道正常        → 混合素材（不打招呼，直接给）
//	B 语义超时/不可用      → FTS5 关键词素材 + [RETRIEVAL_FALLBACK]
//	C 语义 + 关键词均不可用 → [RETRIEVAL_UNAVAILABLE]
//	D 通道正常但无命中      → [NO_LOCAL_MATCH]
//
// onStatus 用于软截止提示（15s「本地资料较多，正在深度检索中...」）。
func (s *AIService) searchForTool(ctx context.Context, query string, onStatus func(string)) string {
	s.lastFloorFiltered = false // P3：每轮独立判定拒答依据，防跨轮残留
	s.lastRelevanceGate = false // 相关性熔断同样每轮独立判定
	kbText, state := s.searchKnowledgeBaseWithTimeout(ctx, query, onStatus)
	if kbText != "" {
		return kbText // A
	}
	// KB 弱命中（有召回但全部低于引用下限）：从「一票否决」降级为「弱信号」（病灶B）——
	// 仍走关键词兜底，污染防线交给 searchLocalFiles 内部三道闸
	//（非文档过滤 / 素材过滤 / 相关性熔断）；FTS 也无果时在下方统一回落
	// belowFloorSignal，「全空拒答」语义不丢失，AI 不会无依据硬编。
	if state == semanticFloorFiltered {
		s.logW(ctx, "KB 弱命中：最高相似度不足引用下限，降级继续尝试关键词兜底（query=%q）", query)
		s.lastFloorFiltered = true
	}

	// B/D：语义不可用或未命中时立刻用关键词通道兜底（FTS5 毫秒级，不干等）
	localText, localRes := s.searchLocalFiles(ctx, query, onStatus)
	if localText != "" {
		localText = remapSourceLabels(localText, s.rebuildReferencesFromSearchResultFromCache(ctx, localRes))
		// 两条降级来源都要标注：① RAG 通道超时/不可用；② 混合检索宽限期超时，
		// 本轮实际只用了关键词粗排（HybridInfo 会写明「语义搜索进行中/降级/不可用」）。
		if state == semanticTimeout || state == semanticUnavailable || isDegradedSearchResult(localRes) {
			s.logW(ctx, "检索降级为关键词粗排：query=%q state=%d hybrid=%q", query, state, hybridInfoOf(localRes))
			reason := s.degradedRetrievalReason(state, localRes)
			return retrievalDegradedRetryHint + "\n" + retrievalFallbackSignalFor(reason) + "\n" + localText
		}
		return localText
	}

	// 关键词无结果但插件仍可用：再试纯向量（无 SearchService 或 FTS 异常的场景）
	if s.isVectorPluginQuickAvailable() {
		if vecText := s.searchFiles(ctx, query, onStatus); vecText != "" {
			return retrievalDegradedRetryHint + "\n" + retrievalFallbackSignalFor(s.lastHealthReason) + "\n" + vecText
		}
	}

	// C 只用来表达「检索服务报错」，无命中仍走 NO_LOCAL_MATCH（不提检索失败）
	if localRes != nil && localRes.ErrorMessage != "" {
		s.logW(ctx, "本地检索服务异常：%s", localRes.ErrorMessage)
		return retrievalUnavailableSignal
	}
	// P3：所有通道均无可用素材，但向量召回曾因"低于引用下限"被整体过滤 → 走弱素材信号
	// （AI 忽略素材、按通用知识作答，不硬答也不编造来源）。
	if state == semanticFloorFiltered || s.lastFloorFiltered {
		return belowFloorSignal
	}
	// 相关性熔断：Top1 相似度低于阈值，判定本地知识库未命中，明确要求改用通用知识。
	if s.lastRelevanceGate {
		return weakLocalMatchSignal
	}
	return noLocalMatchSignal
}

// searchLocalFiles 降级方案：使用主程序搜索服务进行本地文件检索
// 当向量插件不可用或超时时，绕过插件直接调用搜索服务
// 返回 (格式化文本, 缓存的搜索结果) 以便 rebuildReferencesFromSearchResult 复用，避免双重搜索
func (s *AIService) searchLocalFiles(ctx context.Context, query string, onStatus func(string)) (string, *model.SearchResult) {
	if s.searchService == nil {
		s.logW(ctx, "搜索服务未初始化，无法降级到本地检索")
		return "", nil
	}

	s.logD(ctx, "降级路径：通过主搜索服务检索本地文件：%s", query)

	// 使用搜索服务进行本地检索（绕过向量插件），限制3条减少对普通搜索的干扰
	req := &model.SearchRequest{
		Query:     query,
		Limit:     3,
		Offset:    0,
		SortBy:    "relevance",
		SortOrder: "desc",
		Timeout:   5, // 5秒超时，避免长时间阻塞搜索服务
		TraceID:   utils.TraceIDFromContext(ctx),
	}
	result := s.searchService.Search(req)
	if result.ErrorMessage != "" {
		s.logW(ctx, "本地检索失败：%s", result.ErrorMessage)
		return "", result
	}

	// 检索侧相关性熔断（Relevance Gate）：Top1 语义相似度低于阈值时，
	// 本轮本地知识库视为「未命中」——绝不把低分垃圾文档塞进模型上下文。
	// TopScore=0（纯关键词路径/语义不可用）不做余弦熔断，避免误杀文件名精确命中。
	if threshold := effectiveRelevanceGate(s.relevanceGateThreshold(), query); belowRelevanceGate(result.TopScore, threshold) {
		s.lastRelevanceGate = true
		s.logW(ctx, "相关性熔断：Top1 相似度 %.3f < 阈值 %.2f，判定本地未命中（query=%q）", result.TopScore, threshold, query)
		return "", result
	}

	// 格式闸：压缩包/图片/音视频/源码等非文本文件不得作为 RAG 素材。
	// FTS 按文件名索引全部文件（文件管理器需要能搜到 .rar），但 AI 读不了二进制内容，
	// 塞进上下文只会让模型拿文件名硬编故事。
	files := make([]model.FileInfo, 0, len(result.Files))
	for _, f := range result.Files {
		if isNonDocFile(f.Path) {
			s.logD(ctx, "过滤非文本素材：%s", f.Path)
			continue
		}
		files = append(files, f)
	}
	files = s.filterFallbackMaterialFiles(ctx, files, query)
	if len(files) == 0 {
		s.logD(ctx, "本地检索无可用文本素材")
		return "", result
	}
	// 返回裁剪后的结果：调用方据此重建 references，避免被过滤文件仍出现在引用列表
	filteredResult := *result
	filteredResult.Files = files
	filteredResult.Total = len(files)

	var sb strings.Builder
	sb.WriteString(contextBlockHeader + "\n")
	for i, f := range files {
		content, location, err := s.materialContentWithLocation(ctx, f.Path, query, onStatus)
		if err != nil || strings.TrimSpace(content) == "" {
			s.logD(ctx, "素材正文不可得：%s（%v）", f.Path, err)
			appendMaterialEntry(&sb, i+1, "", f.Path, "", "（未能提取正文，仅提供路径；请勿再调用 read_file 读取该文件）")
			continue
		}
		appendMaterialEntry(&sb, i+1, "", f.Path, location, materialSnippetHeader+"\n"+content)
	}
	return sb.String(), &filteredResult
}

// isDegradedSearchResult 判断主搜索服务的混合检索本轮是否降级（语义结果未参与合并）。
// HybridInfo 的取值见 execution/search/hybrid_search.go 的 mergeResults / buildKeywordOnlyResult。
func isDegradedSearchResult(res *model.SearchResult) bool {
	if res == nil {
		return false
	}
	if res.Timeout {
		return true
	}
	info := res.HybridInfo
	return strings.Contains(info, "语义搜索进行中") ||
		strings.Contains(info, "语义降级") ||
		strings.Contains(info, "语义搜索不可用")
}

// degradedRetrievalReason 把本轮降级来源翻译成可展示的具体原因，
// 供 [RETRIEVAL_FALLBACK] 透出（例如"健康检查超时（5s 无响应）"），
// 避免用户只看到笼统的"语义检索暂不可用"而无法判断是插件未就绪还是检索超时。
func (s *AIService) degradedRetrievalReason(state semanticState, res *model.SearchResult) string {
	switch state {
	case semanticTimeout:
		return "语义检索超时（" + retrievalHardDeadline.String() + " 内未返回）"
	case semanticUnavailable:
		if s.lastHealthReason != "" {
			return s.lastHealthReason
		}
		return "向量插件未就绪"
	}
	if res != nil && isDegradedSearchResult(res) && res.HybridInfo != "" {
		return res.HybridInfo
	}
	return ""
}

// hybridInfoOf 取 HybridInfo（nil 安全），仅用于日志
func hybridInfoOf(res *model.SearchResult) string {
	if res == nil {
		return ""
	}
	return res.HybridInfo
}

// searchFiles 通过向量搜索查找相关文件
func (s *AIService) searchFiles(ctx context.Context, query string, onStatus func(string)) string {
	if s.pluginManager == nil {
		return ""
	}

	// 每次工具检索独立判定引用：先清空上一轮残留，
	// 避免「本次无命中」却仍带着上次的引用文件下发给前端。
	// 有 per-turn 收集器时引用按轮累计（只增不覆盖），不再清空。
	if _, ok := turnCitationsFrom(ctx); !ok {
		s.lastKbReferences = nil
		s.lastKbConfidence = 0
	}
	s.lastFloorFiltered = false

	s.logD(ctx, "文件搜索开始：query=%s", query)

	// ====== 优先路径：混合搜索（FTS5 + 向量），对齐主搜索服务 ======
	// searchLocalFiles 内部调用 SearchService.Search()，已包含：
	// - FTS5 关键词搜索（中文分词 + BM25 排序）
	// - 向量语义搜索（阈值 0.70，1-9 统一）
	// - 双路结果合并（RRF 融合）
	// - 自动降级：向量不可用时回退到纯关键词搜索
	hybridResult, cachedResult := s.searchLocalFiles(ctx, query, onStatus)
	if hybridResult != "" {
		// 复用同一搜索结果重建 references，避免双重搜索
		mapping := s.rebuildReferencesFromSearchResultFromCache(ctx, cachedResult)
		return remapSourceLabels(hybridResult, mapping)
	}
	// ====== 切片库关键词兜底（P0 §3.5）：文件级检索无命中时直接召回切片正文 ======
	// 文件级混合检索只看「文件名 + 文件级向量」，大文档正文/音视频转写稿在切片库里，
	// 这里用 BM25 精确命中把它们捞回来，模型才拿得到真正文。
	if chunkText, chunkRefs := s.searchChunksAsMaterials(ctx, query); chunkText != "" {
		mapping := s.submitTurnRefs(ctx, chunkRefs, 0)
		// 切片 BM25 精确命中属于强证据，覆盖文件级语义熔断结论。
		s.lastRelevanceGate = false
		return remapSourceLabels(chunkText, mapping)
	}
	// 相关性熔断已触发：不得再用纯向量通道「绕过」熔断把同一批低分素材捞回来。
	if s.lastRelevanceGate {
		s.logD(ctx, "相关性熔断已触发，跳过纯向量兜底")
		return ""
	}

	// ====== 降级路径：纯向量搜索（searchLocalFiles 已有 SearchService 降级，这里处理无 SearchService 场景） ======
	if !s.isVectorPluginQuickAvailable() {
		s.logW(ctx, "向量插件不可用，跳过向量搜索")
		return ""
	}
	s.logD(ctx, "降级到纯向量搜索：query=%s", query)

	// P3-1：走 Manager 薄转发（HasHooks，nil 安全），不直连 hookManager
	if !s.pluginManager.HasHooks(plugin.HookVectorSearch) {
		return ""
	}

	// 地板阈值（execsearch.SemanticMinScoreFloor=0.3）：绝对阈值 0.7 会把 bge-small-zh-v1.5
	// 的正常召回（短查询 vs 长文档天花板 0.50~0.68）全砍成 0 hits，AI 检索永远引用不到文件
	searchParams, _ := json.Marshal(map[string]interface{}{
		"query":     query,
		"top_k":     5,
		"min_score": execsearch.SemanticMinScoreFloor,
	})

	result := s.pluginManager.TriggerHook(plugin.HookVectorSearch, searchParams)

	var searchResp struct {
		Hits []struct {
			FileID string  `json:"file_id"`
			Score  float64 `json:"score"`
		} `json:"hits"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(result, &searchResp); err != nil || searchResp.Error != "" || len(searchResp.Hits) == 0 {
		return ""
	}

	// 相关性熔断（纯向量通道）：文档类命中的 Top1 相似度仍低于阈值时，
	// 说明本地索引里没有强相关内容，整轮作废而不是挑几条弱相关硬凑。
	topDocScore := 0.0
	for _, hit := range searchResp.Hits {
		if isNonDocFile(media.CanonicalFileID(hit.FileID)) {
			continue
		}
		if hit.Score > topDocScore {
			topDocScore = hit.Score
		}
	}
	if threshold := effectiveRelevanceGate(s.relevanceGateThreshold(), query); belowRelevanceGate(topDocScore, threshold) {
		s.lastRelevanceGate = true
		s.logW(ctx, "相关性熔断（纯向量）：Top1 相似度 %.3f < 阈值 %.2f，判定本地未命中（query=%q）", topDocScore, threshold, query)
		return ""
	}

	// 使用统一的非文档过滤（文件名 + 扩展名）+ 相关性门
	filteredHits := make([]struct {
		FileID string  `json:"file_id"`
		Score  float64 `json:"score"`
	}, 0, len(searchResp.Hits))
	for _, hit := range searchResp.Hits {
		// 音视频切片命中为复合 ID，先还原真实路径再做文档过滤/引用
		canon := media.CanonicalFileID(hit.FileID)
		if isNonDocFile(canon) {
			s.logD(ctx, "过滤非文档文件：%s（相关度 %.4f）", canon, hit.Score)
			continue
		}
		if belowCitationFloor(hit.Score) {
			s.logD(ctx, "引用下限过滤：%s（相关度 %.4f < %.1f）", canon, hit.Score, ragCitationMinScore)
			continue
		}
		if !keepRelevantHit(hit.Score, canon, "", query) {
			s.logD(ctx, "相关性门过滤：%s（相关度 %.4f）", canon, hit.Score)
			continue
		}
		hit.FileID = canon
		filteredHits = append(filteredHits, hit)
	}
	if len(filteredHits) == 0 {
		// P3：有召回但全部低于引用下限/相关性门 → 记录拒答依据（供 searchForTool 判定）
		s.lastFloorFiltered = true
		return ""
	}
	searchResp.Hits = filteredHits

	// 断崖裁剪（任务二）：Top1 极高命中时只保留 1-2 条素材，
	// 避免熔断边缘的弱相关文档（如无关 .md）混进模型上下文。
	scores := make([]float64, 0, len(searchResp.Hits))
	for _, hit := range searchResp.Hits {
		scores = append(scores, hit.Score)
	}
	if keep := cliffKeepCount(scores); keep < len(searchResp.Hits) {
		s.logD(ctx, "相关性断崖裁剪：保留 %d/%d 条素材（query=%q）", keep, len(searchResp.Hits), query)
		searchResp.Hits = searchResp.Hits[:keep]
	}

	references := make([]model.Reference, 0, len(searchResp.Hits))
	totalScore := 0.0
	for i, hit := range searchResp.Hits {
		if i >= 5 {
			break
		}
		totalScore += hit.Score
		references = append(references, model.Reference{
			Index:      i,
			SourceFile: hit.FileID,
			Score:      hit.Score,
		})
	}
	conf := 0.0
	if len(references) > 0 {
		conf = totalScore / float64(len(references))
		if conf > 1.0 {
			conf = 1.0
		}
	}
	mapping := s.submitTurnRefs(ctx, references, conf)

	var sb strings.Builder
	sb.WriteString(contextBlockHeader + "\n")
	for i, hit := range searchResp.Hits {
		if i >= 5 {
			break
		}
		// 向量命中契约只回 (file_id, score)，文档分段序号未下发；切片库按「文件内 BM25」
		// 回填等价正文，媒体复合 ID 已在上方还原为真实路径。
		content, location, err := s.materialContentWithLocation(ctx, hit.FileID, query, onStatus)
		if err != nil || strings.TrimSpace(content) == "" {
			s.logD(ctx, "素材正文不可得：%s（%v）", hit.FileID, err)
			appendMaterialEntry(&sb, i+1, "", hit.FileID, "", "（未能提取正文，仅提供路径；请勿再调用 read_file 读取该文件）")
			continue
		}
		appendMaterialEntry(&sb, i+1, "", hit.FileID, location, materialSnippetHeader+"\n"+content)
	}
	return remapSourceLabels(sb.String(), mapping)
}

// 切片库兜底通道的召回上限：命中切片数 / 返回文件数 / 单文件取材切片数。
const (
	chunkFallbackHitLimit = 20
	chunkFallbackMaxFiles = 3
	chunkFallbackPerFile  = 2
)

// searchChunksAsMaterials 切片库关键词兜底（P0 §3.5）：把命中的切片按文件聚合成素材条目。
//
// 有意不做 isNonDocFile 过滤：音视频切片正文是字幕/ASR 转写稿，是可读素材；
// 但画面切片正文只是时间轴占位（「画面 00:35:00」），无对白可合并时不算素材。
func (s *AIService) searchChunksAsMaterials(ctx context.Context, query string) (string, []model.Reference) {
	if s.chunkReader == nil || strings.TrimSpace(query) == "" {
		return "", nil
	}
	hits, err := s.chunkReader.SearchChunks(query, chunkFallbackHitLimit)
	if err != nil {
		s.logW(ctx, "切片库检索失败：%v", err)
		return "", nil
	}
	if len(hits) == 0 {
		return "", nil
	}

	type fileEntry struct {
		fileID   string
		snippets []materialSnippet
	}
	entries := make([]fileEntry, 0, chunkFallbackMaxFiles)
	position := make(map[string]int, chunkFallbackMaxFiles)
	for _, hit := range hits {
		snippet := materialSnippet{
			text:    strings.TrimSpace(hit.Text),
			pageNum: hit.PageNum,
			startMs: hit.TSStartMs,
			endMs:   hit.TSEndMs,
			source:  hit.Source,
		}
		if snippet.text == "" {
			continue
		}
		if idx, ok := position[hit.FileID]; ok {
			if len(entries[idx].snippets) < chunkFallbackPerFile {
				entries[idx].snippets = append(entries[idx].snippets, snippet)
			}
			continue
		}
		if len(entries) >= chunkFallbackMaxFiles {
			continue
		}
		position[hit.FileID] = len(entries)
		entries = append(entries, fileEntry{fileID: hit.FileID, snippets: []materialSnippet{snippet}})
	}

	var sb strings.Builder
	sb.WriteString(contextBlockHeader + "\n")
	refs := make([]model.Reference, 0, len(entries))
	for _, entry := range entries {
		snippets := mergeMediaSnippets(entry.snippets)
		if onlyFrameSnippets(snippets) {
			continue
		}
		content, location := renderMaterialSnippets(snippets)
		if strings.TrimSpace(content) == "" {
			continue
		}
		index := len(refs) + 1
		appendMaterialEntry(&sb, index, "", entry.fileID, location, materialSnippetHeader+"\n"+content)
		refs = append(refs, model.Reference{Index: index, SourceFile: entry.fileID})
	}
	if len(refs) == 0 {
		return "", nil
	}
	return sb.String(), refs
}

// rebuildReferencesFromSearchResultFromCache 从已缓存的搜索结果重建引用信息
// 避免 searchFiles 和 rebuildReferences 各调用一次 SearchService.Search() 导致双重搜索
// 返回本轮 refs 的局部→全局编号映射，供调用方用 remapSourceLabels 对齐素材编号。
func (s *AIService) rebuildReferencesFromSearchResultFromCache(ctx context.Context, result *model.SearchResult) []int {
	if result == nil || len(result.Files) == 0 {
		return nil
	}
	references := make([]model.Reference, 0, len(result.Files))
	for i, f := range result.Files {
		if i >= 3 {
			break
		}
		// 不使用伪造的排序分数：SearchResult 未携带相关度，
		// 是否向前端展示最终由正文是否引用决定（见 filterCitedReferences）。
		references = append(references, model.Reference{
			Index:      i,
			SourceFile: f.Path,
		})
	}
	return s.submitTurnRefs(ctx, references, 0)
}

// searchKnowledgeBase 通过RAG检索所有知识库获取相关内容（旧签名包装，供 buildSystemPrompt 使用）
func (s *AIService) searchKnowledgeBase(ctx context.Context, query string) string {
	text, refs, conf, _, _ := s.retrieveKnowledgeBase(ctx, query, nil)
	if text == "" {
		return ""
	}
	base := s.submitTurnRefs(ctx, refs, conf)
	return remapSourceLabels(text, base)
}

// retrieveKnowledgeBase 语义通道检索的纯函数版本：只返回结果，不写共享状态。
// P6 异步补入依赖这一点——迟到的检索结果绝不回写 lastKbReferences，
// 避免覆盖本轮已经返回给模型的引用与置信度。
// unavailable=true 表示插件不可用/未初始化（区别于「通道可用但无命中」）。
// floorFiltered=true 表示有召回但全部被引用相似度下限（P3，与熔断阈值同口径 0.45）过滤——调用方应拒答。
func (s *AIService) retrieveKnowledgeBase(ctx context.Context, query string, onStatus func(string)) (string, []model.Reference, float64, bool, bool) {
	if s.pluginManager == nil {
		return "", nil, 0, true, false
	}

	if !s.isVectorPluginQuickAvailable() {
		s.logW(ctx, "向量插件不可用，跳过知识库检索")
		return "", nil, 0, true, false
	}
	s.logD(ctx, "RAG 检索开始：query=%s", query)

	// P3-1：走 Manager 薄转发（HasHooks，nil 安全），不直连 hookManager
	if !s.pluginManager.HasHooks(plugin.HookRAGSearchAll) {
		return "", nil, 0, true, false
	}

	searchParams, _ := json.Marshal(map[string]interface{}{
		"query":     query,
		"top_k":     5,
		"min_score": execsearch.SemanticMinScoreFloor, // 地板阈值，与全链路统一
	})

	result := s.pluginManager.TriggerHook(plugin.HookRAGSearchAll, searchParams)

	var searchResp struct {
		Chunks     []model.Chunk     `json:"chunks"`
		References []model.Reference `json:"references"`
		Error      string            `json:"error"`
	}
	if err := json.Unmarshal(result, &searchResp); err != nil {
		return "", nil, 0, false, false
	}
	if len(searchResp.Chunks) == 0 {
		return "", nil, 0, false, false
	}

	// 检索侧相关性熔断（Relevance Gate）：Top1 相似度低于阈值时判定本地知识库未命中，
	// 整轮素材作废（floorFiltered=true → searchForTool 输出弱素材信号，改用通用知识作答）。
	topScore := 0.0
	for _, ref := range searchResp.References {
		if ref.Score > topScore {
			topScore = ref.Score
		}
	}
	if threshold := effectiveRelevanceGate(s.relevanceGateThreshold(), query); belowRelevanceGate(topScore, threshold) {
		s.logW(ctx, "相关性熔断（知识库）：Top1 相似度 %.3f < 阈值 %.2f，判定本地未命中（query=%q）", topScore, threshold, query)
		return "", nil, 0, false, true
	}

	// 相关性门：chunks 与 references 按序对齐（插件侧 BuildReferences 依 merged 顺序生成）。
	// 有向量分（>0）的条目按规则过滤；关键词命中条目无分，直接保留。
	keptChunks := make([]model.Chunk, 0, len(searchResp.Chunks))
	keptRefs := make([]model.Reference, 0, len(searchResp.Chunks))
	keptScoreTotal := 0.0
	for i, chunk := range searchResp.Chunks {
		var ref model.Reference
		hasRef := i < len(searchResp.References)
		if hasRef {
			ref = searchResp.References[i]
		}
		if hasRef && belowCitationFloor(ref.Score) {
			s.logD(ctx, "引用下限过滤：%s（相关度 %.4f < %.1f）", chunk.Metadata.SourceFile, ref.Score, ragCitationMinScore)
			continue
		}
		if hasRef && ref.Score > 0 &&
			!keepRelevantHit(ref.Score, chunk.Metadata.SourceFile, chunk.Metadata.DocTitle, query) {
			s.logD(ctx, "相关性门过滤：%s（相关度 %.4f）", chunk.Metadata.SourceFile, ref.Score)
			continue
		}
		keptChunks = append(keptChunks, chunk)
		if hasRef {
			ref.Index = len(keptChunks)
			keptRefs = append(keptRefs, ref)
			if ref.Score > 0 {
				keptScoreTotal += ref.Score
			}
		}
	}
	if len(keptChunks) == 0 {
		// P3：chunks 非空但全被过滤（引用下限/相关性门）→ floorFiltered 拒答信号
		return "", nil, 0, false, true
	}

	// 断崖裁剪（任务二）：Top1 极高且后续断崖下跌时只保留 1-2 条，
	// 避免「书名精确命中 + 一堆边缘弱相关 .md」同时进入上下文。
	chunkScores := make([]float64, 0, len(keptChunks))
	for i := range keptChunks {
		if i < len(keptRefs) {
			chunkScores = append(chunkScores, keptRefs[i].Score)
			continue
		}
		chunkScores = append(chunkScores, 0)
	}
	if keep := cliffKeepCount(chunkScores); keep < len(keptChunks) {
		s.logD(ctx, "相关性断崖裁剪：保留 %d/%d 条素材（query=%q）", keep, len(keptChunks), query)
		keptChunks = keptChunks[:keep]
		if len(keptRefs) > keep {
			keptRefs = keptRefs[:keep]
		}
	}

	// 置信度仅保留供内部日志/审计，不进入正文
	conf := 0.0
	if len(keptRefs) > 0 {
		conf = keptScoreTotal / float64(len(keptRefs))
		if conf > 1.0 {
			conf = 1.0
		}
	}

	var sb strings.Builder
	// P0-3 稀疏命中信号：素材稀少且相似度不高时，先声明"本地证据不足"，
	// 迫使模型把本地事实与通用知识分开表述，避免把通用 RTK 原理缝进本地文档摘要。
	if sig := sparseLocalMatchSignalFor(keptRefs); sig != "" {
		sb.WriteString(sig + "\n")
	}
	sb.WriteString(contextBlockHeader + "\n")

	for i, chunk := range keptChunks {
		// 展示名优先取推送方原标题，其余用文件路径的展示名（由 appendMaterialEntry 归一）
		displayName := chunk.Metadata.DocTitle
		content := chunk.Content
		location := ""
		// 主索引分块只带文件名（插件侧 searchMainIndex 的既有行为）：大文件正文
		// 必须由主程序自己回填。优先查切片库（P0 §3.5），未建切片才解析原文件。
		if chunk.KBID == "" && isMainIndexPlaceholderChunk(chunk) {
			if extracted, loc, err := s.materialContentWithLocation(ctx, chunk.Metadata.SourceFile, query, onStatus); err == nil && strings.TrimSpace(extracted) != "" {
				content = materialSnippetHeader + "\n" + extracted
				location = loc
			}
		}
		// 行号不进模型可见文本（模型只会把它复述给用户，见 P3）；字段仍保留在 Reference 中供前端定位
		appendMaterialEntry(&sb, i+1, displayName, chunk.Metadata.SourceFile, location, content)
	}

	return sb.String(), keptRefs, conf, false, false
}

// isMainIndexPlaceholderChunk 判断主索引分块是否只有文件名占位内容。
func isMainIndexPlaceholderChunk(chunk model.Chunk) bool {
	content := strings.TrimSpace(chunk.Content)
	if content == "" {
		return true
	}
	source := strings.TrimSpace(chunk.Metadata.SourceFile)
	if source == "" {
		return false
	}
	return content == filepath.Base(source)
}
