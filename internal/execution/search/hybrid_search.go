package search

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/execution"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/repository"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ConfigProvider 混合搜索配置提供者接口（避免循环依赖 service.ConfigService）
type ConfigProvider interface {
	// GetHybridConfig 获取混合搜索配置
	GetHybridConfig() model.HybridConfig
}

// HybridSearcher 混合搜索编排器
// 并行执行关键词+语义搜索，默认按 RRF 倒数排名融合（可切传统加权融合，见 FusionMode）。
// 关键词结果先返回，语义搜索异步等待。
// repo: 用于语义结果批量回查 Pebble（幽灵向量 ID 过滤），见 mergeResults。
// 缓存层级（M3 收敛）：本结构维护「语义结果复用缓存」semCache（TTL 内按查询复用，
// 命中率见 SemanticCacheStats）；上层 SearchService 另有 PerfV2 搜索结果缓存
// （searchCache，GetSearchCacheStats）。
type HybridSearcher struct {
	keyword  *KeywordSearcher
	semantic *SemanticSearcher
	ranker   *execution.Ranker
	config   ConfigProvider
	repo     *repository.SearchRepo
	logger   *utils.Logger

	// backfillHook 语义后台回填钩子（依赖倒置）：语义超过宽限期后在后台完成时，
	// 把语义命中的 FileInfo 通过该回调交给上层（app 层转 Wails 事件推前端刷新列表）。
	// execution 包不依赖 Wails，由 app/kernel 层注入实现；nil 表示未启用。
	backfillHook func(query string, files []model.FileInfo)

	// 语义结果缓存：语义搜索比关键词慢（常见 40~200ms），宽限期后仍返回关键词结果时，
	// 后台完成的语义结果写入缓存；相同查询在 TTL 内再次搜索时直接合并，杜绝"语义结果被丢弃"。
	cacheMu     sync.Mutex
	semCache    map[string]*semanticCacheEntry
	cacheHits   atomic.Int64 // M3：语义缓存命中次数（命中率可观测）
	cacheMisses atomic.Int64 // M3：语义缓存未命中次数

	// queryWeightBias 阶段四行为画像：按查询返回语义通道权重倍率（1=不调）。
	// 由上层组合根注入，execution 包不依赖具体存储实现；nil 表示未启用。
	queryWeightBias func(query string) float64

	// resultBias 一期文件级隐式反馈重排：按 queryKind + 文件摘要返回倍率（1=不调）。
	// 由上层组合根注入（总开关关闭时 provider 恒返回 1.0），execution 包不依赖存储实现。
	resultBias func(queryKind, query, fileKey string) float64
}

// SetResultBiasProvider 注入「文件级重排倍率」提供者（一期隐式反馈）。
// provider 返回 1.0 表示不调；传 nil 关闭文件级重排。重排只会在 RRF 同分簇内生效。
func (hs *HybridSearcher) SetResultBiasProvider(provider func(queryKind, query, fileKey string) float64) {
	if hs == nil {
		return
	}
	hs.resultBias = provider
}

// SetQueryWeightBiasProvider 注入「语义通道权重倍率」提供者（阶段四动作2 动态调权）。
// provider 需返回 1 附近的倍率（建议限定 ±15%）；传 nil 关闭动态调权。
func (hs *HybridSearcher) SetQueryWeightBiasProvider(provider func(query string) float64) {
	if hs == nil {
		return
	}
	hs.queryWeightBias = provider
}

// semanticCacheEntry 语义搜索缓存条目（TTL 内按查询复用）
type semanticCacheEntry struct {
	hits    map[string]float64
	chunks  map[string]model.MediaChunkRange // 音视频切片时间区间（与 hits 同生命周期）
	success bool
	info    string
	ts      time.Time
}

// semanticCacheTTL 语义结果缓存有效期（动态数据更新频率按 5~30 分钟推荐，取中间值 5 分钟）
const semanticCacheTTL = 5 * time.Minute

// semanticCacheKey 语义结果缓存键（P2-7 / G10）：查询文本 + TopK + Filters 共同参与。
// TopK 决定语义召回数量；Filters 决定命中集（语义结果在写缓存前已按过滤条件裁剪），
// 任一变化都必须另起缓存，否则会串用不同召回量/不同过滤条件的结果。
func semanticCacheKey(query string, topK int, filtersKey string) string {
	return fmt.Sprintf("%s|topk=%d|filters=%s", query, topK, filtersKey)
}

// semanticFiltersKey 过滤条件的稳定序列化（结构体无 map，json 输出确定）。
func semanticFiltersKey(f model.SearchFilters) string {
	raw, err := json.Marshal(f)
	if err != nil {
		return ""
	}
	return string(raw)
}

// semanticFiltersEmpty 判断过滤条件是否为空：空条件跳过逐条回表，语义通道零额外开销。
func semanticFiltersEmpty(f model.SearchFilters) bool {
	return len(f.FileTypes) == 0 && f.MinSize == 0 && f.MaxSize == 0 &&
		f.DateFrom == 0 && f.DateTo == 0 && len(f.Drives) == 0
}

// ===== G2：融合候选深度 =====
// 旧实现关键词通道直接按 req.Limit/req.Offset 取数、语义通道只取 TopK（默认 10），
// 导致每翻一页关键词候选集整体换一批，RRF 排名不再全局可比（分页穿墙 / 榜单重排）。
// 现改为：两路各取固定深候选窗口 → 融合 → 再按请求窗口统一分页。
const (
	// hybridKeywordCandidates 关键词通道深候选窗口（RRF 排名输入上限）
	hybridKeywordCandidates = 200
	// hybridSemanticCandidates 语义通道最小召回深度（用户 TopK 更大时以用户配置为准）
	hybridSemanticCandidates = 50
)

// semanticCacheMax 缓存最大条目数，超出后淘汰最旧条目（防止无界增长）
const semanticCacheMax = 200

// semanticMergeGraceDefault 语义合并默认宽限期：关键词完成后等待该时长让语义结果到达。
// 实测语义搜索（插件 ONNX 嵌入 + 向量检索）耗时 1.3~4s 很常见：1200ms 会让大量请求
// 退化为纯关键词结果，模型误以为「没搜到」而反复换同义词重试，单次回答被拖到 20s。
// 现在放宽到 3000ms：宁可多等 2 秒拿高质量语义结果，也不要频繁降级。
// 仍可用配置 hybrid_search.semantic_wait_ms 覆盖。
const semanticMergeGraceDefault = 3000 * time.Millisecond

// semanticRPCBudget 语义 RPC 硬超时（C7）：宽限期到达后不再放任语义挂到 5s，
// 到点即取消，避免慢查询长期占用插件 CPU。超时按"取消/瞬态"处理，不触发熔断。
// 必须明显大于 semanticMergeGraceDefault，否则宽限期形同虚设（语义会在合并前被取消）。
const semanticRPCBudget = 4000 * time.Millisecond

// semanticRPCWatchdogMargin 硬超时看门狗余量：ctx 到点后语义 goroutine 可能仍需少量时间
// 收尾并关闭 semanticDone，这里留出余量后再强制取消并记录日志。
const semanticRPCWatchdogMargin = 500 * time.Millisecond

// exactHitFastReturnTopN 精确文件名命中秒回的检查窗口（Top N 内出现 tier=2 即返回）
const exactHitFastReturnTopN = 5

// ===== 混合融合算法（P3-9：RRF 融合主链默认） =====

// HybridConfig.FusionMode 取值（空值由 ConfigService.GetHybridConfig 归一为 rrf）
const (
	FusionModeRRF      = "rrf"      // 倒数排名融合（Reciprocal Rank Fusion，主链默认）
	FusionModeWeighted = "weighted" // 传统加权线性融合（分数×权重 + max 去重）
)

// rrfK RRF 平滑常数。业界常用 60，但本项目候选池只有几十条（关键词 200 / 语义 50），
// k=60 会把 rank1 与 rank5 的贡献压到几乎相同（1/61 vs 1/65），无法体现"精确命中优先"；
// 降为 20 后 rank1（1/21）明显高于 rank5（1/25），更符合本地文件名/型号精确检索的诉求。
const rrfK = 20.0

// rrfRefDepth 参考深度（C1）：两路名次都映射到 1..rrfRefDepth，
// 消除"关键词 200 条 vs 语义 50 条"导致的尾部偏置——否则语义第 50 名会被当成
// 第 50 名等权，系统性压过关键词第 51~200 名。
const rrfRefDepth = 100.0

// rrfNormalizedRank 把通道内原始名次映射到统一参考深度；浅榜单（深度<=100）原样返回。
func rrfNormalizedRank(rank, channelDepth int) float64 {
	if channelDepth <= int(rrfRefDepth) {
		return float64(rank)
	}
	return 1 + float64(rank-1)*rrfRefDepth/float64(channelDepth)
}

// exactFilenameHit 检查关键词榜 Top N 内是否存在文件名精确命中（tier=2）。
// 用于 C7 精确命中秒回：用户输入的就是文件名时，语义通道补不上信息，没必要等它。
func exactFilenameHit(files []model.FileInfo, query string, topN int) bool {
	if query == "" || topN <= 0 || len(files) == 0 {
		return false
	}
	if len(files) < topN {
		topN = len(files)
	}
	for i := 0; i < topN; i++ {
		if execution.FilenameTier(query, files[i].Path) == 2 {
			return true
		}
	}
	return false
}

// topSemanticScore 返回语义命中集的榜首相似度（0 表示无命中）。
// 该值随 SearchResult.TopScore 透传给上层 AI：Top1 低于相关性熔断阈值时，
// 上层判定「本地知识库未命中」，不再把低分素材塞进模型上下文。
func topSemanticScore(hits map[string]float64) float64 {
	top := 0.0
	for _, score := range hits {
		if score > top {
			top = score
		}
	}
	return top
}

// ===== 语义压扁自适应（FTS 保底） =====
//
// 背景：bge-small-zh 等中文模型对纯英文文档区分度极低，多篇英文文档的余弦相似度
// 可同时落在 0.93~0.96（差值 < 0.02），语义通道的「名次」已失去信息量。
// 此时若仍按 alpha/beta 均权融合，语义榜的随机名次会挤占真实关键词命中的位置。
// 策略：检测到语义分数「高且压扁」时，自动提升关键词权重、压低语义权重，
// 让 FTS5 的关键词通道接管排序；检测不到时完全保持原有融合行为。
const (
	// semanticSaturationMinScore 判定「高相似度」的起步分（BGE 中文正常召回约 0.50~0.68）。
	semanticSaturationMinScore = 0.90
	// semanticSaturationMaxSpread Top1 与 Top3 的分数差上限，低于此值视为「拉不开差距」。
	semanticSaturationMaxSpread = 0.02
	// semanticSaturationAlphaBoost 语义压扁时的关键词权重放大倍数。
	semanticSaturationAlphaBoost = 2.0

	// semanticLongQueryRunes 长文本阈值：≥20 字进入"文本搜文本"场景，专有名词占比低、
	// 语义泛化噪声显著（文学描写误命中后端代码文档即发生在此区间）。
	semanticLongQueryRunes = 20
	// semanticLongQueryFloor 长文本语义绝对地板：低于此分视为跨领域假阳性直接剔除，
	// 宁可返回空也不把无关文档喂给大模型。
	semanticLongQueryFloor = 0.55
	// semanticSaturationBetaFactor 语义压扁时的语义权重折减系数。
	semanticSaturationBetaFactor = 0.5
)

// semanticScoresSaturated 判断语义命中集是否「高相似度且名次无区分度」。
// 至少需要 3 条命中才有 Top3 可比；纯语义模式（beta<=0）由调用方跳过。
func semanticScoresSaturated(scores map[string]float64) bool {
	if len(scores) < 3 {
		return false
	}
	var top1, top2, top3 float64
	for _, v := range scores {
		switch {
		case v > top1:
			top3, top2, top1 = top2, top1, v
		case v > top2:
			top3, top2 = top2, v
		case v > top3:
			top3 = v
		}
	}
	// 浮点差值留 1e-9 容差：0.96-0.94 的二进制表示会略大于 0.02。
	return top1 >= semanticSaturationMinScore && top1-top3 <= semanticSaturationMaxSpread+1e-9
}

// adjustFusionWeightsForSemanticSaturation 在语义分数压扁时向关键词通道倾斜权重。
// 返回的权重继续参与既有的 RRF / 加权融合，不改变两条融合路径本身。
func (hs *HybridSearcher) adjustFusionWeightsForSemanticSaturation(alpha, beta float64, scores map[string]float64) (float64, float64) {
	if alpha <= 0 || beta <= 0 || !semanticScoresSaturated(scores) {
		return alpha, beta
	}
	newAlpha := alpha * semanticSaturationAlphaBoost
	newBeta := beta * semanticSaturationBetaFactor
	if hs.logger != nil {
		hs.logger.Infof("[Hybrid] semantic scores saturated (n=%d, top>=%.2f, spread<=%.2f): keyword weight %.2f->%.2f, semantic weight %.2f->%.2f",
			len(scores), semanticSaturationMinScore, semanticSaturationMaxSpread, alpha, newAlpha, beta, newBeta)
	}
	return newAlpha, newBeta
}

// pruneSemanticHits 语义相对质量闸（C2）：保留 score >= max(地板值, relRatio × 榜首分) 的命中，
// 返回剪掉的条数。relRatio<=0 时只保留地板值语义（等价于不剪枝）。
// 顶部邻居与尾部噪声在余弦分布上差异很小，绝对地板（0.3）挡不住尾部；相对闸按榜首比例收敛。
func pruneSemanticHits(hits map[string]float64, relRatio, floor float64) int {
	if len(hits) == 0 {
		return 0
	}
	if floor <= 0 {
		floor = SemanticMinScoreFloor
	}
	top := 0.0
	for _, score := range hits {
		if score > top {
			top = score
		}
	}
	cutoff := floor
	if relRatio > 0 && top*relRatio > cutoff {
		cutoff = top * relRatio
	}
	pruned := 0
	for fileID, score := range hits {
		if score < cutoff {
			delete(hits, fileID)
			pruned++
		}
	}
	return pruned
}

// semanticFloorForQuery 按查询长度选择语义绝对地板。
// 长文本（≥ semanticLongQueryRunes 字）里专有名词占比低，向量分布容易被"接口/错误/模型"
// 这类泛词拉到跨领域文档上（0.4x 分档），此时把地板抬到 0.55，宁可返回空也不喂噪声；
// 短查询仍用默认地板，避免正常召回被误杀。
func semanticFloorForQuery(query string) float64 {
	if len([]rune(strings.TrimSpace(query))) >= semanticLongQueryRunes {
		return semanticLongQueryFloor
	}
	return SemanticMinScoreFloor
}

// NewHybridSearcher 创建混合搜索编排器实例
func NewHybridSearcher(keyword *KeywordSearcher, semantic *SemanticSearcher, ranker *execution.Ranker, config ConfigProvider, repo *repository.SearchRepo, logger *utils.Logger) *HybridSearcher {
	return &HybridSearcher{
		keyword:  keyword,
		semantic: semantic,
		ranker:   ranker,
		config:   config,
		repo:     repo,
		logger:   logger,
		semCache: make(map[string]*semanticCacheEntry),
	}
}

// getSemanticCache 读取指定查询的语义结果缓存（TTL 内返回副本，nil 表示未命中）
func (hs *HybridSearcher) getSemanticCache(query string) *semanticCacheEntry {
	hs.cacheMu.Lock()
	defer hs.cacheMu.Unlock()
	entry, ok := hs.semCache[query]
	if !ok || time.Since(entry.ts) > semanticCacheTTL {
		delete(hs.semCache, query)
		hs.cacheMisses.Add(1) // M3：未命中计数
		return nil
	}
	hs.cacheHits.Add(1) // M3：命中计数
	// 返回副本，防止调用方（mergeResults 幽灵过滤会 delete）污染缓存
	copied := &semanticCacheEntry{
		hits:    make(map[string]float64, len(entry.hits)),
		chunks:  make(map[string]model.MediaChunkRange, len(entry.chunks)),
		success: entry.success,
		info:    entry.info,
		ts:      entry.ts,
	}
	for k, v := range entry.hits {
		copied.hits[k] = v
	}
	for k, v := range entry.chunks {
		copied.chunks[k] = v
	}
	return copied
}

// putSemanticCache 写入语义结果缓存（容量超限时淘汰最旧条目）。
// 拷贝 hits/chunks 副本存储：调用方 mergeResults 的幽灵过滤会 delete 原 map，避免污染缓存。
func (hs *HybridSearcher) putSemanticCache(query string, hits map[string]float64, chunks map[string]model.MediaChunkRange, success bool, info string) {
	copied := make(map[string]float64, len(hits))
	for k, v := range hits {
		copied[k] = v
	}
	copiedChunks := make(map[string]model.MediaChunkRange, len(chunks))
	for k, v := range chunks {
		copiedChunks[k] = v
	}
	hs.cacheMu.Lock()
	defer hs.cacheMu.Unlock()
	if len(hs.semCache) >= semanticCacheMax {
		var oldestKey string
		var oldest time.Time
		for k, e := range hs.semCache {
			if oldestKey == "" || e.ts.Before(oldest) {
				oldestKey, oldest = k, e.ts
			}
		}
		delete(hs.semCache, oldestKey)
	}
	hs.semCache[query] = &semanticCacheEntry{
		hits:    copied,
		chunks:  copiedChunks,
		success: success,
		info:    info,
		ts:      time.Now(),
	}
}

// SemanticCacheStats M3：返回语义缓存命中/未命中计数（命中率可观测，
// 供 SearchService 汇总日志或后续 Prometheus metrics 采集）
func (hs *HybridSearcher) SemanticCacheStats() (hits, misses int64) {
	return hs.cacheHits.Load(), hs.cacheMisses.Load()
}

// filterSemanticHits 按与关键词通道一致的过滤条件裁剪语义命中（G4）。
// 语义通道原先只做幽灵/墓碑过滤，req.Filters（类型/大小/日期/盘符）只作用于 FTS，
// 导致"语义独有"结果穿透过滤器。过滤在写入命中集与语义缓存之前完成，
// 缓存键已含 Filters（G10），因此不同过滤条件不会串用同一批命中。
// 空过滤条件直接跳过，避免逐条 Pebble 回表。
func (hs *HybridSearcher) filterSemanticHits(hits map[string]float64, filters model.SearchFilters) int {
	if hs.repo == nil || len(hits) == 0 || semanticFiltersEmpty(filters) {
		return 0
	}
	removed := 0
	for path := range hits {
		if !hs.repo.FilterFile(path, filters) {
			delete(hits, path)
			removed++
		}
	}
	return removed
}

// SetBackfillHook 注入语义后台回填钩子（f3）：语义超过宽限期后在后台完成时回调，
// 参数为查询词与按语义分数降序的命中文件列表（幽灵/墓碑已过滤）。
// 由上层（kernel/app）注入 Wails 事件推送实现，execution 包保持与 UI 解耦。
func (hs *HybridSearcher) SetBackfillHook(hook func(query string, files []model.FileInfo)) {
	hs.backfillHook = hook
}

// backfillMinScore 迟到语义回填的相关性下限：迟到增补未参与 RRF 融合、只追加到
// 前端列表尾部，低于该阈值的命中与查询弱相关，纯属废料——宁可少不可滥。
// 比语义主通道召回下限（SemanticMinScoreFloor）严格：迟到补入展示优先级最低，质量要求最高。
const backfillMinScore = 0.7

// backfillEligibleHits 从语义命中集中剔除低于回填相关性下限的条目。
func backfillEligibleHits(hits map[string]float64) map[string]float64 {
	eligible := make(map[string]float64, len(hits))
	for id, score := range hits {
		if score >= backfillMinScore {
			eligible[id] = score
		}
	}
	return eligible
}

// resolveSemanticFiles 语义命中 ID 批量回查 Pebble 组装 FileInfo（幽灵/墓碑过滤），
// 按语义分数降序返回。语义命中来自向量索引（fileID=Pebble 路径键）。
func (hs *HybridSearcher) resolveSemanticFiles(hits map[string]float64) []model.FileInfo {
	if hs.repo == nil || len(hits) == 0 {
		return nil
	}
	paths := make([]string, 0, len(hits))
	for fileID := range hits {
		paths = append(paths, fileID)
	}
	records := hs.repo.GetMany(paths)
	type scored struct {
		file  model.FileInfo
		score float64
	}
	files := make([]scored, 0, len(records))
	for fileID, score := range hits {
		rec, ok := records[fileID]
		if !ok {
			continue // 幽灵或墓碑，剔除
		}
		files = append(files, scored{
			score: score,
			file: model.FileInfo{
				Path:         rec.Path,
				Name:         rec.Name,
				Size:         rec.Size,
				ModifiedTime: rec.ModifiedTime,
				CreatedTime:  rec.CreatedTime,
				Extension:    rec.Extension,
				IsDirectory:  rec.FileType == "directory",
				VolumeSerial: rec.VolumeSerial,
				From:         "semantic",
			},
		})
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].score != files[j].score {
			return files[i].score > files[j].score
		}
		return files[i].file.Path < files[j].file.Path
	})
	result := make([]model.FileInfo, len(files))
	for i, f := range files {
		result[i] = f.file
		// 通道归因：后台回填条目只来自语义通道，名次为本回填批内顺序。
		attachChannelSource(&result[i], model.SourceChannelSemantic, i+1, f.score)
	}
	return result
}

// Search 执行混合搜索（关键词+语义并行，关键词先返回）。
//
// 关键优化：非阻塞语义搜索 -- 关键词搜索完成后，宽限期内等待语义结果合并；
// 语义超过宽限期仍未完成时立即返回关键词结果，后台完成的语义结果写入缓存，
// 相同查询在 TTL 内再次搜索直接合并。这确保了即使语义搜索卡死或 embedder 不可用，
// 关键词搜索始终毫秒级可用，同时语义结果不再被"静默丢弃"。
func (hs *HybridSearcher) Search(ctx context.Context, req *model.SearchRequest) *model.SearchResult {
	hc := hs.config.GetHybridConfig()

	// 1-8: 直接采用用户配置的 Alpha（关键词权重）与 Beta（语义权重），
	// 不再根据查询长度自动覆盖 50% 默认值，保证滑块语义所见即所得
	effectiveAlpha := hc.Alpha
	effectiveBeta := hc.Beta
	// 1-8b: 型号/编号查询（FBVi、RTK、72V、PDF 等）关键词通道天然更可靠，
	// 只对这一类查询做关键词加权；纯中文查询完全尊重用户滑块，不做自动覆盖。
	if a, b, ok := modelQueryWeights(req.Query, effectiveAlpha, effectiveBeta); ok {
		effectiveAlpha, effectiveBeta = a, b
	}

	// 阶段四动作2：按本地行为反馈动态微调语义通道权重。
	// 倍率由上层根据 👍/👎 统计给出并已限定在 ±15%；样本不足时恒为 1，不影响既有行为。
	if hs.queryWeightBias != nil {
		if bias := hs.queryWeightBias(req.Query); bias > 0 && (bias < 0.999 || bias > 1.001) {
			if sum := effectiveAlpha + effectiveBeta; sum > 0 {
				newBeta := effectiveBeta * bias
				if newBeta < 0 {
					newBeta = 0
				}
				if newBeta > sum {
					newBeta = sum
				}
				effectiveAlpha = sum - newBeta
				effectiveBeta = newBeta
				if hs.logger != nil {
					hs.logger.Debugf("[Search] feedback bias applied: query=%q semantic_bias=%.2f alpha=%.3f beta=%.3f",
						req.Query, bias, effectiveAlpha, effectiveBeta)
				}
			}
		}
	}

	// 1-10: 短查询优化 —— 查询字符数 < MinSemanticQueryLen（默认 2）时一律纯 FTS5，
	// 不发起语义搜索。P5 起阈值降为 2：「架构」「支付」「登录」这类 2 字专业名词是核心查询，
	// 必须允许走混合检索；仅 1 字符（含纯标点）才退化为纯 FTS5。
	runes := len([]rune(strings.TrimSpace(req.Query)))
	shortQuery := hc.MinSemanticQueryLen > 0 && runes < hc.MinSemanticQueryLen
	// 1-10b: 料号/型号精确查询（14-007-00387、AB-12 等）同样跳过语义：
	// 向量模型会把编号拆成碎片算相似度，召回以邻域噪声为主，FTS5 精确命中更可靠。
	// 含中文的混合查询（「14-007-00387 电池均衡仪」）不在此列，仍走混合检索。
	exactCode := isExactCodeQuery(req.Query)
	skipSemantic := shortQuery || exactCode

	keywordRes := &model.SearchResult{}
	semanticHits := make(map[string]float64)
	// 音视频切片命中时间区间：文件路径 → 最高分切片区间，供结果卡片展示「命中时间段」
	semanticChunks := make(map[string]model.MediaChunkRange)
	semanticSuccess := false
	semanticInfo := ""

	// G2：融合场景取深候选——关键词通道从 0 起取固定窗口，语义通道加深召回；
	// 融合完成后再按 req.Limit/req.Offset 统一分页。短查询跳过语义时保持原分页语义。
	deepCandidates := !skipSemantic
	keywordReq := *req
	if deepCandidates {
		keywordReq.Limit = hybridKeywordCandidates
		keywordReq.Offset = 0
	}
	// 语义召回深度：不低于融合所需窗口；用户把 TopK 调得更大时尊重用户配置。
	semTopK := hc.TopK
	if semTopK < hybridSemanticCandidates {
		semTopK = hybridSemanticCandidates
	}
	// G10：Filters 参与缓存键，避免不同过滤条件串用同一批语义命中。
	semCacheKey := semanticCacheKey(req.Query, semTopK, semanticFiltersKey(req.Filters))

	// 语义结果缓存复用：相同查询在 TTL 内已有后台完成的语义结果，直接合并，不再重复嵌入。
	// 短查询（skipSemantic）从不缓存/命中。P2-7：缓存键含 TopK；G10：缓存键含 Filters。
	cached := hs.getSemanticCache(semCacheKey)
	useCache := cached != nil && !skipSemantic
	if useCache {
		semanticHits = cached.hits
		semanticChunks = cached.chunks
		semanticSuccess = cached.success
		semanticInfo = cached.info
		// C2：旧缓存可能写入于剪枝逻辑上线前，命中后补一次相对质量闸。
		if hc.Beta > 0 {
			if pruned := pruneSemanticHits(semanticHits, hc.SemanticRelativeRatio, semanticFloorForQuery(req.Query)); pruned > 0 {
				hs.logger.Infof("[Search] semantic pruned=%d/%d (cache hit)", pruned, pruned+len(semanticHits))
			}
		}
		hs.logger.Infof("[Search] Semantic cache hit for query=%q (%d hits, %.0fs ago)", req.Query, len(semanticHits), time.Since(cached.ts).Seconds())
	}

	// 语义宽限期：语义超过该时长未完成则先返回关键词结果（grace 提前计算，供语义 goroutine 耗时日志使用）
	grace := hc.SemanticWaitMs
	if grace <= 0 {
		grace = int(semanticMergeGraceDefault / time.Millisecond)
	}

	// 关键词搜索 goroutine（快速路径，毫秒级，三层降级）
	keywordDone := make(chan struct{})
	go func() {
		defer close(keywordDone)
		files, total, err := hs.keyword.SearchWithFallback(ctx, &keywordReq)
		if err != nil {
			hs.logger.Warnf("[Search] Keyword search failed: %v", err)
			return
		}
		for i := range files {
			files[i].From = "keyword"
		}
		keywordRes.Files = files
		keywordRes.Total = total
	}()

	// 语义搜索 goroutine（独立运行，不阻塞关键词搜索）
	// 短查询优化：skipSemantic 时直接关闭语义通道，不启动语义 goroutine
	semanticDone := make(chan struct{})
	var semanticCancel context.CancelFunc
	if skipSemantic || useCache {
		close(semanticDone)
		if shortQuery {
			hs.logger.Infof("[Search] Short query optimization: query=%q (%d chars), skipping semantic search, FTS5 only", req.Query, runes)
		} else if exactCode {
			hs.logger.Infof("[Search] Exact code query: query=%q, skipping semantic search, FTS5 only", req.Query)
		}
	} else {
		var semanticCtx context.Context
		// C7：语义通道独立预算——即使宽限期后先返回关键词结果，后台语义也不会挂到 5s。
		// context.WithoutCancel 剥离父 ctx 的取消信号：上层搜索返回时执行的 defer cancel()
		// 不会中断「后台语义完成 → 写缓存 → 回填」链路；取消能力改由独立的
		// semanticRPCBudget 超时与下方看门狗 semanticCancel() 提供，后台任务仍严格有界。
		semanticCtx, semanticCancel = context.WithTimeout(context.WithoutCancel(ctx), semanticRPCBudget)
		semanticStart := time.Now()
		go func() {
			defer close(semanticDone)
			defer semanticCancel()
			defer func() {
				if r := recover(); r != nil {
					hs.logger.Errorf("[Search] Semantic search panicked: %v", r)
					hs.semantic.RecordFailure(fmt.Sprintf("panic: %v", r))
				}
			}()

			out, err := hs.semantic.SearchWithChunks(semanticCtx, req.Query, semTopK, nil)
			elapsed := time.Since(semanticStart)
			if err != nil {
				// P0-3：取消（context 取消/超时）不计数失败；
				// N-1：真实失败的熔断计数已收口到 SemanticSearcher.Search 内部
				// （空结果/解析错误/插件错误响应），此处不再重复计数，仅记录日志。
				if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
					hs.logger.Warnf("[Search] Semantic search failed after %dms for query=%q: %v", elapsed.Milliseconds(), req.Query, err)
				}
				return
			}
			hits := out.Hits
			if out.Info != "" {
				semanticInfo = out.Info
			}
			// G4：融合前按搜索过滤条件裁剪语义命中（与关键词通道同口径），
			// 避免"语义独有"结果绕过类型/大小/日期/盘符过滤。
			if removed := hs.filterSemanticHits(hits, req.Filters); removed > 0 {
				hs.logger.Infof("[Search] Semantic hits filtered by search filters: %d removed, %d left", removed, len(hits))
			}
			// C2：相对质量闸——按榜首比例剪掉尾部邻居（剪枝后写入缓存，缓存里就是干净命中）。
			if hc.Beta > 0 {
				total := len(hits)
				if pruned := pruneSemanticHits(hits, hc.SemanticRelativeRatio, semanticFloorForQuery(req.Query)); pruned > 0 {
					hs.logger.Infof("[Search] semantic pruned=%d/%d for query=%q", pruned, total, req.Query)
				}
			}
			for fileID, score := range hits {
				semanticHits[fileID] = score
			}
			// 时间区间只保留仍留在命中集里的文件（被过滤/剪枝的切片不再展示）
			for fileID, chunk := range out.Chunks {
				if _, ok := hits[fileID]; ok {
					semanticChunks[fileID] = chunk
				}
			}
			semanticSuccess = len(hits) > 0
			// f2 语义耗时观测：宽限期外完成的慢查询靠此日志定位（默认 >3000ms 即超宽限期被丢弃）
			topScore := 0.0
			for _, score := range hits {
				if score > topScore {
					topScore = score
				}
			}
			graceNote := " (within grace window)"
			if elapsed > time.Duration(grace)*time.Millisecond {
				graceNote = " (SLOW, exceeded grace window)"
			}
			hs.logger.Infof("[Search] Semantic search completed in %dms for query=%q: %d hits, topScore=%.3f%s",
				elapsed.Milliseconds(), req.Query, len(hits), topScore, graceNote)
			if semanticSuccess {
				hs.semantic.RecordSuccess()
			}
			// 无论是否被本次宽限期合并，都写入缓存供相同查询复用（杜绝结果被丢弃）
			hs.putSemanticCache(semCacheKey, semanticHits, semanticChunks, semanticSuccess, semanticInfo)
		}()
	}

	// 等待关键词搜索完成（毫秒级）
	<-keywordDone

	// 语义后台回填：宽限期到达/精确命中秒回时，主路径先返回，这里等语义完成再补齐。
	// semanticDone 关闭提供写读同步，semanticHits/semanticSuccess 在完成分支读取安全。
	watchSemanticBackfill := func() {
		go func() {
			select {
			case <-semanticDone:
				if semanticSuccess {
					hs.logger.Infof("[Search] Background semantic search completed for query=%q: %d hits (cached for reuse)", req.Query, len(semanticHits))
					if hs.backfillHook != nil {
						// 病灶A：迟到回填必须过相关性下限，低分命中不推送前端
						if hits := backfillEligibleHits(semanticHits); len(hits) > 0 {
							if files := hs.resolveSemanticFiles(hits); len(files) > 0 {
								// 回填条目同样带上切片时间区间，保持与首屏展示一致
								attachMediaChunks(files, semanticChunks)
								hs.backfillHook(req.Query, files)
							}
						}
					}
				}
			case <-time.After(semanticRPCBudget + semanticRPCWatchdogMargin):
				// C7：硬超时看门狗——语义未在预算内收尾则强制取消，绝不挂到 5s 占用 CPU。
				semanticCancel()
				hs.logger.Warnf("[Search] Semantic search exceeded hard budget (%dms) for query=%q, canceled",
					(semanticRPCBudget + semanticRPCWatchdogMargin).Milliseconds(), req.Query)
			}
		}()
	}

	// G2：FTS 层会返回全量匹配（最多 MaxSearchResults），截到深候选窗口，
	// 保证 RRF 的排名输入有界、可解释；截断发生在融合前，分页在融合后统一执行。
	if deepCandidates && len(keywordRes.Files) > hybridKeywordCandidates {
		keywordRes.Files = keywordRes.Files[:hybridKeywordCandidates]
	}

	// 短查询/编号查询：跳过语义，直接返回纯关键词结果（分页由关键词通道按请求窗口完成）
	if skipSemantic {
		info := "关键词搜索（短查询优化）"
		if exactCode && !shortQuery {
			info = "关键词精确匹配（编号/型号查询）"
		}
		return hs.buildKeywordOnlyResult(keywordRes, info, req.Query)
	}

	// 缓存命中：语义结果即时可用，直接融合后统一分页
	if useCache {
		return hs.paginateResult(hs.mergeResults(keywordRes, semanticHits, effectiveAlpha, effectiveBeta, semanticSuccess, semanticInfo, req.Query, hc, semanticChunks), req)
	}

	// C7：精确文件名命中秒回——Top N 内出现 tier=2 时无需等待语义，
	// 先返回关键词精确结果，语义后台完成后经 backfill 尾部追加（不插队）。
	if hc.ExactHitFastReturn && exactFilenameHit(keywordRes.Files, req.Query, exactHitFastReturnTopN) {
		hs.logger.Infof("[Search] exact hit fast return=true, query=%q", req.Query)
		watchSemanticBackfill()
		return hs.paginateResult(hs.buildKeywordOnlyResult(keywordRes, "关键词精确命中（语义补充中）", req.Query), req)
	}

	// 语义搜索宽限期等待：
	// - 语义在宽限期内完成 -> 合并关键词+语义结果（正常情况语义 40~200ms 完成）
	// - 语义超过宽限期 -> 立即返回关键词结果，后台语义结果写入缓存供下次复用
	select {
	case <-semanticDone:
		// 语义搜索已完成，合并结果
		hs.logger.Debugf("[Search] Semantic search completed within grace window, merging with keyword results")
	case <-time.After(time.Duration(grace) * time.Millisecond):
		// 语义搜索未在宽限期内完成，立即返回关键词结果
		// 启动后台 goroutine 管理语义搜索生命周期（完成后结果已写入缓存，下次相同查询直接合并）
		watchSemanticBackfill()

		// 立即返回关键词结果（深候选已取，统一按请求窗口分页）
		hs.logger.Infof("[Search] Semantic search not completed within grace window (%dms), returning keyword results for query=%q", grace, req.Query)
		return hs.paginateResult(hs.buildKeywordOnlyResult(keywordRes, "关键词搜索（语义搜索进行中）", req.Query), req)
	}

	// --- 语义搜索已完成，合并结果 ---
	if len(keywordRes.Files) == 0 && len(semanticHits) == 0 {
		hs.logger.Warnf("[Search] Hybrid search: both keyword and semantic returned no results")
		return &model.SearchResult{
			Files:      []model.FileInfo{},
			Total:      0,
			HybridInfo: "无搜索结果",
		}
	}

	return hs.paginateResult(hs.mergeResults(keywordRes, semanticHits, effectiveAlpha, effectiveBeta, semanticSuccess, semanticInfo, req.Query, hc, semanticChunks), req)
}

// buildKeywordOnlyResult 构建纯关键词搜索结果（不等待语义搜索）。
// query 必须传入：档位/权重排序依赖查询词，传空会让文件名信号整体失效（P1 旧缺陷）。
func (hs *HybridSearcher) buildKeywordOnlyResult(keywordRes *model.SearchResult, hybridInfo, query string) *model.SearchResult {
	if len(keywordRes.Files) == 0 {
		return &model.SearchResult{
			Files:      []model.FileInfo{},
			Total:      0,
			HybridInfo: hybridInfo,
		}
	}

	hs.ranker.SortByWeight(keywordRes.Files, query)
	start := 0
	end := len(keywordRes.Files)
	if end > execution.MaxSearchResults {
		end = execution.MaxSearchResults
	}

	files := keywordRes.Files[start:end]
	for i := range files {
		if files[i].From == "" {
			files[i].From = "keyword"
		}
		// 通道归因：纯关键词路径只有关键词通道，名次取候选池内位置（1 起）。
		attachChannelSource(&files[i], model.SourceChannelKeyword, start+i+1, normalizeKeywordScore(len(keywordRes.Files), start+i))
	}

	return &model.SearchResult{
		Files:      files,
		Total:      keywordRes.Total,
		HybridInfo: hybridInfo,
		// 纯关键词路径：Total 来自 FTS5 真实计数，TotalIsEstimate 保持 false
	}
}

// paginateResult 对融合/深候选结果做最终分页（G2）。
// Total 取"候选池大小"（= 本次可完整展示的集合），页码与列表严格对应：
// 不会再出现"第 2 页重新召回一批关键词候选 → 榜单重排 / 翻页穿墙"。
// 注意：仅用于深候选（offset 从 0 取数）的结果；短查询路径由关键词通道自行分页。
func (hs *HybridSearcher) paginateResult(res *model.SearchResult, req *model.SearchRequest) *model.SearchResult {
	if res == nil {
		return nil
	}
	total := len(res.Files)
	res.Total = total
	// 融合结果只持有受限候选池（关键词 ≤200 + 语义 ≥50），无法全库精确计数：
	// 显式标记为估算值，前端渲染「约 N 条」，避免深翻页体验失真。
	res.TotalIsEstimate = true
	offset := req.Offset
	if offset < 0 {
		offset = 0
	}
	if offset >= total {
		res.Files = []model.FileInfo{}
		return res
	}
	end := total
	if req.Limit > 0 && offset+req.Limit < end {
		end = offset + req.Limit
	}
	res.Files = res.Files[offset:end]
	return res
}

// mergeResults 合并关键词和语义搜索结果（融合算法分派入口，P3-9：RRF 主链默认）。
// FusionMode 为 "weighted" 时走传统加权线性融合；其余（含空值，已由 ConfigService
// 归一为 rrf）一律走 RRF 倒数排名融合。
func (hs *HybridSearcher) mergeResults(
	keywordRes *model.SearchResult,
	semanticHits map[string]float64,
	alpha, beta float64,
	semanticSuccess bool,
	semanticInfo string,
	query string,
	hc model.HybridConfig,
	mediaChunks map[string]model.MediaChunkRange,
) *model.SearchResult {
	var res *model.SearchResult
	// 语义压扁（多语言文档在中文模型上分数挤在一起）时，把权重倾向 FTS5 关键词通道。
	alpha, beta = hs.adjustFusionWeightsForSemanticSaturation(alpha, beta, semanticHits)
	if hc.FusionMode == FusionModeWeighted {
		res = hs.mergeWeightedResults(keywordRes, semanticHits, alpha, beta, semanticSuccess, semanticInfo, query)
	} else {
		res = hs.mergeRRFResults(keywordRes, semanticHits, alpha, beta, semanticSuccess, semanticInfo, query, hc.FilenameTierGamma)
	}
	attachMediaChunks(res.Files, mediaChunks)
	return res
}

// attachMediaChunks 把音视频切片的命中时间区间挂到结果条目上。
// 融合/去重后同一文件可能来自关键词或语义通道，只在该文件确有切片命中时携带，
// 前端据此渲染「命中时间段 00:35 - 01:05」。
func attachMediaChunks(files []model.FileInfo, mediaChunks map[string]model.MediaChunkRange) {
	if len(files) == 0 || len(mediaChunks) == 0 {
		return
	}
	for i := range files {
		if chunk, ok := mediaChunks[files[i].Path]; ok {
			c := chunk
			files[i].MediaChunk = &c
		}
	}
}

// mergeWeightedResults 合并关键词和语义搜索结果（传统加权线性融合，1-8 语义权重滑块语义）。
// 关键词分数按列表位置归一 × alpha，语义分数 × beta，同路径取 max 去重，再按合并分数排序。
func (hs *HybridSearcher) mergeWeightedResults(
	keywordRes *model.SearchResult,
	semanticHits map[string]float64,
	alpha, beta float64,
	semanticSuccess bool,
	semanticInfo string,
	query string,
) *model.SearchResult {
	scoreMap := make(map[string]float64)
	fileMap := make(map[string]model.FileInfo)

	// 1. 关键词搜索结果：按位置归一化分数，乘以关键词权重 alpha
	//    1-8: alpha<=0（纯语义模式）时不混入关键词结果
	kwIndex := make(map[string]int, len(keywordRes.Files))
	for i, f := range keywordRes.Files {
		if alpha <= 0 {
			break
		}
		// P1-6：按下标位置衰减归一化，消除同 query 全同质化分数（此前全部 = min(10/total, 1)）
		keywordScore := normalizeKeywordScore(len(keywordRes.Files), i)
		scoreMap[f.Path] = keywordScore * alpha
		fileMap[f.Path] = f
		kwIndex[f.Path] = i
	}

	// 2. 语义搜索结果：乘以语义权重 beta，用 max(score) 去重
	//    1-8: beta<=0（纯关键词模式）时不混入语义结果
	//    方案要求：语义索引只存 ID，命中后必须批量回查 Pebble 主存储——
	//    幽灵向量 ID（Pebble 无记录）与墓碑记录（删除中）一律过滤，防止脏数据进结果。
	semanticRecords := make(map[string]*model.FileIndexRecord)
	if beta > 0 && len(semanticHits) > 0 && hs.repo != nil {
		paths := make([]string, 0, len(semanticHits))
		for fileID := range semanticHits {
			paths = append(paths, fileID)
		}
		semanticRecords = hs.repo.GetMany(paths)
		for fileID := range semanticHits {
			if _, ok := semanticRecords[fileID]; !ok {
				delete(semanticHits, fileID) // 幽灵或墓碑，剔除
			}
		}
	}
	// 语义名次（仅用于通道归因；加权融合本身按分数计算，不依赖名次）。
	// 同分仍按路径字典序兜底，保证归因结果可复现。
	semRank := make(map[string]int, len(semanticHits))
	if beta > 0 && len(semanticHits) > 0 {
		ordered := make([]string, 0, len(semanticHits))
		for fileID := range semanticHits {
			ordered = append(ordered, fileID)
		}
		sort.Slice(ordered, func(i, j int) bool {
			if semanticHits[ordered[i]] != semanticHits[ordered[j]] {
				return semanticHits[ordered[i]] > semanticHits[ordered[j]]
			}
			return ordered[i] < ordered[j]
		})
		for i, fileID := range ordered {
			semRank[fileID] = i + 1
		}
	}

	for fileID, semScore := range semanticHits {
		if beta <= 0 {
			break
		}
		semFinal := semScore * beta
		if existing, ok := fileMap[fileID]; ok {
			existing.From = "hybrid"
			fileMap[fileID] = existing
			if semFinal > scoreMap[fileID] {
				scoreMap[fileID] = semFinal
			}
		} else {
			scoreMap[fileID] = semFinal
			if rec, ok := semanticRecords[fileID]; ok {
				// 回查成功：用 Pebble 完整元数据构造结果
				fileMap[fileID] = model.FileInfo{
					Path:         rec.Path,
					Name:         rec.Name,
					Size:         rec.Size,
					ModifiedTime: rec.ModifiedTime,
					CreatedTime:  rec.CreatedTime,
					Extension:    rec.Extension,
					IsDirectory:  rec.FileType == "directory",
					VolumeSerial: rec.VolumeSerial,
					From:         "semantic",
				}
			} else {
				// 防御兜底：无回查结果仍不构造空记录（避免幽灵 ID 直接进结果）
				fileMap[fileID] = model.FileInfo{
					Path: fileID,
					Name: filepath.Base(fileID),
					From: "semantic",
				}
			}
		}
	}

	// 3. 按合并分数降序排序
	type scored struct {
		path  string
		score float64
	}
	ranked := make([]scored, 0, len(scoreMap))
	for path, score := range scoreMap {
		ranked = append(ranked, scored{path: path, score: score})
	}
	sort.Slice(ranked, func(i, j int) bool {
		return ranked[i].score > ranked[j].score
	})

	merged := make([]model.FileInfo, 0, len(ranked))
	for _, r := range ranked {
		if f, ok := fileMap[r.path]; ok {
			if idx, okKw := kwIndex[r.path]; okKw {
				attachChannelSource(&f, model.SourceChannelKeyword, idx+1, normalizeKeywordScore(len(keywordRes.Files), idx))
			}
			if rank, okSem := semRank[r.path]; okSem {
				attachChannelSource(&f, model.SourceChannelSemantic, rank, semanticHits[r.path])
			}
			merged = append(merged, f)
		}
	}

	// 4. 构建混合搜索信息描述
	hybridInfo := "关键词搜索（语义搜索不可用）"
	if semanticSuccess && len(semanticHits) > 0 {
		hybridInfo = "混合搜索（关键词 + 语义）"
	} else if !semanticSuccess && semanticInfo != "" {
		hybridInfo = fmt.Sprintf("关键词搜索（语义降级: %s）", semanticInfo)
	}

	// P1-6：合并排序后补 SortByWeight 稳定排序（与纯关键词路径 buildKeywordOnlyResult 一致）。
	// scoreMap 遍历顺序无序，直接按 score 排序在并列时会抖动；SortByWeight 稳定且带路径字典序
	// 决胜，保证「同 query 多次结果顺序稳定」。
	if len(merged) > 0 {
		hs.ranker.SortByWeight(merged, query)
	}

	return &model.SearchResult{
		Files:           merged,
		Total:           len(merged),
		TotalIsEstimate: true, // 加权融合：候选池大小，非全库命中数
		HybridInfo:      hybridInfo,
		TopScore:        topSemanticScore(semanticHits),
	}
}

// attachChannelSource 为结果条目补充通道归因（Sources/SourceRanks/SourceScores）。
// 幂等：同一通道重复写入只更新名次与分数，不重复追加来源。
// 关键词通道的 score 用位置归一化分（FTS5 BM25 不随结果 DTO 外传），仅供可观测与
// 二期调权参考，不参与任何排序计算。
func attachChannelSource(f *model.FileInfo, channel string, rank int, score float64) {
	if f == nil || channel == "" {
		return
	}
	found := false
	for _, s := range f.Sources {
		if s == channel {
			found = true
			break
		}
	}
	if !found {
		f.Sources = append(f.Sources, channel)
	}
	if f.SourceRanks == nil {
		f.SourceRanks = make(map[string]int, 2)
	}
	if f.SourceScores == nil {
		f.SourceScores = make(map[string]float64, 2)
	}
	f.SourceRanks[channel] = rank
	f.SourceScores[channel] = score
}

// mergeRRFResults RRF 倒数排名融合（P3-9 主链默认融合算法）。
//
// 原理：不直接比较 BM25 与余弦相似度两个异构分数域（量纲不同、无法公平相乘），
// 而是按各自榜单内的相对排名融合：
//   - 关键词通道：按 keywordRes.Files 列表顺序（FTS5 路径为 BM25 序）取排名；
//   - 语义通道：命中先按语义分数降序排成榜单，序号即排名；
//   - 文档得分 = Σ w_channel · 1/(k + rank)，k=60；双路命中的文档获得双重贡献，天然优于单路命中；
//   - alpha/beta 继续作为关键词/语义两路的贡献权重（语义权重滑块语义与加权模式一致：
//     0% 纯关键词 = 只保留关键词路，100% 纯语义 = 只保留语义路，两端结果与加权模式等价）。
//
// 幽灵向量 ID（Pebble 无记录）与墓碑记录在融合前剔除（与 mergeWeightedResults 一致），
// 防止脏数据进结果。
//
// C1：两路名次先归一到统一参考深度（rrfNormalizedRank），消除 200 vs 50 的尾部偏置；
// C3：文件名档位作为第三路榜单加成（gamma），不再融合后整体重排——
// 事后重排会用档位覆盖 RRF 单调序，让"档位高的低分项"跃过"档位低的高分项"。
func (hs *HybridSearcher) mergeRRFResults(
	keywordRes *model.SearchResult,
	semanticHits map[string]float64,
	alpha, beta float64,
	semanticSuccess bool,
	semanticInfo string,
	query string,
	gamma float64,
) *model.SearchResult {
	// 1. 关键词榜单：按列表位置（0=最相关）取排名 1..N；alpha<=0（纯语义）时不混入
	kwFiles := make(map[string]model.FileInfo, len(keywordRes.Files))
	kwRank := make(map[string]int, len(keywordRes.Files))
	if alpha > 0 {
		for i, f := range keywordRes.Files {
			if f.Path == "" {
				continue
			}
			kwFiles[f.Path] = f
			kwRank[f.Path] = i + 1
		}
	}

	// 2. 语义榜单：先剔除幽灵/墓碑 ID，再按分数降序取排名
	semRank := make(map[string]int, len(semanticHits))
	semMeta := make(map[string]model.FileInfo, len(semanticHits))
	if beta > 0 && len(semanticHits) > 0 {
		semRecords := make(map[string]*model.FileIndexRecord)
		if hs.repo != nil {
			paths := make([]string, 0, len(semanticHits))
			for fileID := range semanticHits {
				paths = append(paths, fileID)
			}
			semRecords = hs.repo.GetMany(paths)
			for fileID := range semanticHits {
				if _, ok := semRecords[fileID]; !ok {
					delete(semanticHits, fileID) // 幽灵或墓碑，剔除
				}
			}
		}
		// 分数降序排列，序号即语义排名。
		// C4：同分时按路径字典序兜底——否则名次由 map 遍历顺序决定，语义缓存失效后重排会抖动。
		ordered := make([]string, 0, len(semanticHits))
		for p := range semanticHits {
			ordered = append(ordered, p)
		}
		sort.Slice(ordered, func(i, j int) bool {
			if semanticHits[ordered[i]] != semanticHits[ordered[j]] {
				return semanticHits[ordered[i]] > semanticHits[ordered[j]]
			}
			return ordered[i] < ordered[j]
		})
		for i, p := range ordered {
			semRank[p] = i + 1
			if rec, ok := semRecords[p]; ok && rec != nil {
				semMeta[p] = model.FileInfo{
					Path:         rec.Path,
					Name:         rec.Name,
					Size:         rec.Size,
					ModifiedTime: rec.ModifiedTime,
					CreatedTime:  rec.CreatedTime,
					Extension:    rec.Extension,
					IsDirectory:  rec.FileType == "directory",
					VolumeSerial: rec.VolumeSerial,
					From:         "semantic",
				}
			} else {
				// 防御兜底：无回查记录时仍构造最小元数据（正常路径已被幽灵过滤剔除）
				semMeta[p] = model.FileInfo{Path: p, Name: filepath.Base(p), From: "semantic"}
			}
		}
	}

	// 3. RRF 综合分：双路命中叠加贡献。C1：名次先归一到统一参考深度再计分。
	kwDepth, semDepth := len(kwRank), len(semRank)
	fused := make(map[string]float64, len(kwFiles)+len(semRank))
	for p, r := range kwRank {
		fused[p] += alpha / (rrfK + rrfNormalizedRank(r, kwDepth))
	}
	for p, r := range semRank {
		fused[p] += beta / (rrfK + rrfNormalizedRank(r, semDepth))
	}

	// 3.5 C3：文件名档位第三路榜单（tier=2/1 依次成榜，tier=0 不参与），只做加成。
	// 这样文件名信号仍能加分，却不会覆盖 RRF 单调序，语义独有项同样受益。
	if gamma > 0 && query != "" {
		tierCache := make(map[string]int, len(fused))
		tierOf := func(p string) int {
			if t, ok := tierCache[p]; ok {
				return t
			}
			t := execution.FilenameTier(query, p)
			tierCache[p] = t
			return t
		}
		union := make([]string, 0, len(fused))
		for p := range fused {
			union = append(union, p)
		}
		sort.SliceStable(union, func(i, j int) bool {
			ti, tj := tierOf(union[i]), tierOf(union[j])
			if ti != tj {
				return ti > tj
			}
			return fused[union[i]] > fused[union[j]]
		})
		tierRank := 0
		for _, p := range union {
			if tierOf(p) == 0 {
				break
			}
			tierRank++
			fused[p] += gamma / (rrfK + rrfNormalizedRank(tierRank, len(union)))
		}
	}

	// 4. 按综合分降序排序；同分时：关键词榜存在者优先 → 关键词排名靠前者优先 → 路径字典序，
	//    保证「同 query 多次结果顺序稳定」（替代加权路径里 SortByWeight 的稳定职责）。
	ranked := make([]string, 0, len(fused))
	for p := range fused {
		ranked = append(ranked, p)
	}
	sort.Slice(ranked, func(i, j int) bool {
		pi, pj := ranked[i], ranked[j]
		if fused[pi] != fused[pj] {
			return fused[pi] > fused[pj]
		}
		ri, okI := kwRank[pi]
		rj, okJ := kwRank[pj]
		if okI != okJ {
			return okI
		}
		if okI && ri != rj {
			return ri < rj
		}
		return pi < pj
	})

	// 5. 组装结果（双路命中标注 hybrid，语义独有走 semMeta），并补齐通道归因。
	merged := make([]model.FileInfo, 0, len(ranked))
	for _, p := range ranked {
		if f, ok := kwFiles[p]; ok {
			attachChannelSource(&f, model.SourceChannelKeyword, kwRank[p], normalizeKeywordScore(kwDepth, kwRank[p]-1))
			if _, inSem := semRank[p]; inSem {
				f.From = "hybrid"
				attachChannelSource(&f, model.SourceChannelSemantic, semRank[p], semanticHits[p])
			}
			merged = append(merged, f)
			continue
		}
		if f, ok := semMeta[p]; ok {
			attachChannelSource(&f, model.SourceChannelSemantic, semRank[p], semanticHits[p])
			merged = append(merged, f)
		}
	}

	// C3：此处不再做 SortByFilenameTier 事后重排——档位已在第 3.5 步作为第三路榜单加分，
	// 融合分序即最终序（避免档位整体重排打断 RRF 单调性）。

	// 6. 文件级隐式反馈重排：只在同档（RRF 同分簇）内微调，不跨档、不改融合主序。
	//    与 heat 分工：heat 负责全局冷热与同覆盖度破平手，这里只做 queryKind + 文件 的个性化微调。
	hs.applyResultBias(merged, fused, query)

	// 7. 混合搜索信息描述（与加权路径一致，标注算法便于可观测）
	hybridInfo := "关键词搜索（语义搜索不可用）"
	if semanticSuccess && len(semanticHits) > 0 {
		hybridInfo = "混合搜索（关键词 + 语义 · RRF 融合）"
	} else if !semanticSuccess && semanticInfo != "" {
		hybridInfo = fmt.Sprintf("关键词搜索（语义降级: %s）", semanticInfo)
	}

	return &model.SearchResult{
		Files:           merged,
		Total:           len(merged),
		TotalIsEstimate: true, // RRF 融合：候选池大小，非全库命中数
		HybridInfo:      hybridInfo,
		TopScore:        topSemanticScore(semanticHits),
	}
}

// applyResultBias 一期文件级重排：只在 RRF 同分簇内调整顺序，绝不跨档。
//   - 同分簇 = 融合分完全相同的连续区间（浮动尾差容忍 1e-9）；
//   - 倍率由上层按 queryKind + fileKey 给出（一期限幅 ±3%），nil 或恒 1.0 时顺序不变；
//   - 无画像 / 样本不足时倍率恒为 1.0，稳定排序保持原有顺序，结果与接入前完全一致。
func (hs *HybridSearcher) applyResultBias(files []model.FileInfo, scores map[string]float64, query string) {
	if hs == nil || hs.resultBias == nil || len(files) < 2 {
		return
	}
	kind := string(ClassifyQueryKind(query))
	// 先补齐 FileKey（与 SearchService 同一摘要口径），供前端画像/会话负信号做键。
	for i := range files {
		if files[i].FileKey == "" {
			files[i].FileKey = repository.CanonicalKey(files[i].Path)
		}
	}
	for start := 0; start < len(files); {
		end := start + 1
		for end < len(files) && sameRRFScore(scores[files[end].Path], scores[files[start].Path]) {
			end++
		}
		if end-start > 1 {
			hs.reorderCluster(files[start:end], kind, query)
		}
		start = end
	}
}

// sameRRFScore 判断两个融合分是否属于同一档（浮点加法尾差容忍 1e-9）。
func sameRRFScore(a, b float64) bool {
	d := a - b
	if d < 0 {
		d = -d
	}
	return d < 1e-9
}

// reorderCluster 簇内按倍率降序稳定排序；倍率全为 1.0 时保持原顺序，不做任何写入。
// 顺带补齐 FileKey（与 SearchService 使用同一摘要口径），供前端画像/会话负信号做键。
func (hs *HybridSearcher) reorderCluster(cluster []model.FileInfo, queryKind, query string) {
	type biasedFile struct {
		file model.FileInfo
		bias float64
	}
	items := make([]biasedFile, len(cluster))
	changed := false
	for i := range cluster {
		key := cluster[i].FileKey
		if key == "" {
			key = repository.CanonicalKey(cluster[i].Path)
			cluster[i].FileKey = key
		}
		bias := hs.resultBias(queryKind, query, key)
		if bias <= 0 {
			bias = 1.0 // 防御非法倍率：不允许归零或翻转方向
		}
		if bias != 1.0 {
			changed = true
		}
		items[i] = biasedFile{file: cluster[i], bias: bias}
	}
	if !changed {
		return
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].bias > items[j].bias })
	for i := range items {
		cluster[i] = items[i].file
	}
}

// normalizeKeywordScore 归一化关键词搜索分数（P1-6）。
// 基于结果下标位置线性衰减：首位 1.0、末位 0.5。
// 此前实现忽略位置（全部 = min(10/total, 1)），同 query 全同质化，
// 导致合并排序中关键词贡献相同、仅由语义分数决定次序，且并列时依赖 map 遍历顺序而抖动。
func normalizeKeywordScore(total, index int) float64 {
	if total <= 0 {
		return 0.5
	}
	if total == 1 {
		return 1.0
	}
	pos := float64(index) / float64(total-1)
	return 1.0 - 0.5*pos
}

// isCodeSeparator 型号/料号中常见的分隔符：14-007-00387、AB/12.3、FBVi-72V、A#1。
// 这些字符不应把编码 token 判成"非拉丁"。
func isCodeSeparator(r rune) bool {
	switch r {
	case '-', '_', '/', '.', ':', '#':
		return true
	}
	return false
}

// isExactCodeQuery 判断整个查询是否为纯编号/型号（含数字，且不含中文等编码外字符）。
// 这类查询应直接走 FTS5 精确匹配：向量模型会把编号拆成碎片算相似度，召回多为邻域噪声。
// 只要出现中文/日文等其他字符即返回 false，保留混合检索（如「14-007-00387 电池均衡仪」）。
func isExactCodeQuery(query string) bool {
	q := strings.TrimSpace(query)
	if q == "" {
		return false
	}
	hasDigit := false
	for _, r := range q {
		switch {
		case r >= '0' && r <= '9':
			hasDigit = true
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case isCodeSeparator(r), r == ' ', r == '\t', r == '　':
		default:
			return false
		}
	}
	return hasDigit
}

// modelQueryWeights 型号/编号类查询的通道权重：关键词 0.75 / 语义 0.25。
// 判定：查询中存在 ≥2 字符的纯拉丁/编码单元，且含数字或大写字母
// （FBVi、RTK、72V、PDF、14-007-00387、AB/12.3）。
// 背景：型号类查询依赖精确字符串命中，语义通道会把"电压平台/同类设备"等泛化文档排上来；
// 只对这一类查询加权，纯中文查询仍完全尊重用户配置的 Alpha/Beta。
func modelQueryWeights(query string, alpha, beta float64) (float64, float64, bool) {
	total := alpha + beta
	if total <= 0 {
		return alpha, beta, false
	}
	for _, tok := range strings.Fields(query) {
		core := strings.Trim(tok, "，。,.;；:：!！?？()（）[]【】<>《》\"'`")
		if len([]rune(core)) < 2 {
			continue
		}
		latin, hasDigit, hasUpper := true, false, false
		for _, r := range core {
			switch {
			case r >= 'a' && r <= 'z':
			case r >= 'A' && r <= 'Z':
				hasUpper = true
			case r >= '0' && r <= '9':
				hasDigit = true
			case isCodeSeparator(r):
				// 编码分隔符不影响判定（14-007-00387 是完整型号单元）
			default:
				latin = false
			}
		}
		if !latin || !(hasDigit || hasUpper) {
			continue
		}
		return 0.75 * total, 0.25 * total, true
	}
	return alpha, beta, false
}
