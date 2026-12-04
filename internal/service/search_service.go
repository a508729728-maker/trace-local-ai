package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/sirupsen/logrus"

	"github.com/a508729728-maker/trace-local-ai/internal/contentcheck"
	"github.com/a508729728-maker/trace-local-ai/internal/errors"
	"github.com/a508729728-maker/trace-local-ai/internal/execution"
	execindex "github.com/a508729728-maker/trace-local-ai/internal/execution/index"
	execsearch "github.com/a508729728-maker/trace-local-ai/internal/execution/search"
	"github.com/a508729728-maker/trace-local-ai/internal/feedback"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/repository"
	"github.com/a508729728-maker/trace-local-ai/internal/search"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// 搜索常量
const (
	MaxSearchResults         = 10000
	SearchTimeout            = 60 * time.Second
	SemanticFailureThreshold = 3                // 连续失败 3 次触发熔断（容忍偶发超时，避免1次抖动就30s不可用）
	SemanticCooldownDuration = 30 * time.Second // 熔断冷却时间（30秒快速自愈，半开状态1次成功即恢复）
	HealthCheckTimeout       = 5 * time.Second  // 健康检查超时（给负载中的插件充分响应时间）

	// PluginSearchBudget 插件聚合搜索总预算：与本地搜索并发执行，
	// 本地 FTS 通常 10ms 级返回，插件结果到点未齐直接丢弃，绝不把插件抖动传导到主搜索。
	PluginSearchBudget = 500 * time.Millisecond
	// PluginSearchPerProviderLimit 单个插件召回条数上限
	PluginSearchPerProviderLimit = 8
)

// SearchService 搜索服务 - 搜索编排门面，委托给执行系统（execution/search）处理搜索算法。
// 职责：Wails前端入口、配置管理、缓存、插件注入，实际的搜索算法由 execution/search 包负责。
type SearchService struct {
	repo     *repository.SearchRepo
	ftsIndex *search.FTSIndex
	config   *ConfigService
	logger   *utils.Logger
	ranker   *execution.Ranker

	// V2 性能优化：搜索结果缓存（LRU + TTL，ENABLE_PERF_V2 控制）
	searchCache *SearchCache

	pluginManager *plugin.Manager
	hybridConfig  model.HybridConfig

	// ===== 执行系统组件 =====
	keywordSearcher  *execsearch.KeywordSearcher
	semanticSearcher *execsearch.SemanticSearcher
	hybridSearcher   *execsearch.HybridSearcher
	ftsBuilder       *execindex.FTSBuilder

	// 智能化阶梯一：纯本地搜索意图路由器（URL/路径跳过语义；动作/未识别回落融合）。
	// 构造时初始化，零值兜底见 Search 内 nil 判断；规则引擎单次判定约 1µs，0 堆分配。
	intentRouter *execsearch.IntentRouter

	// 网址导航手动推送快照（用户主动导出的只读副本）。
	// 独立于插件进程：插件未启用/未运行/独立裸跑时仍能命中站点，不破坏进程隔离。
	navSites *NavSiteStore

	// P3 统一存储：插件搜索投影读写端（app.db 内的 plugin_items_fts）。
	// 由 Kernel 注入 data.Service.SearchPluginItems；nil 时回落旧 fts_index.db 索引。
	pluginItemsSearcher func(query string, limit int) ([]model.SearchItem, error)

	// 阶段四：行为反馈（👍/👎/点击）本地聚合，供动态调权使用。
	// 路径固定在程序数据目录；读取失败按空数据继续，写失败静默，均不影响搜索。
	feedbackStore *feedback.Store

	// f3 语义后台回填钩子（先存后挂）：app 层接线可能早于 SetPluginManager 构造
	// hybridSearcher，故此处仅暂存，SetPluginManager 构造完成后统一挂载。
	semanticBackfillHook func(query string, files []model.FileInfo)

	// f5 知识库结果异步回填钩子：普通搜索不阻塞文件结果，智能工坊 RAG 命中在后台
	// 完成后经 kernel 组合根推送前端，与当前 query 匹配时增量合并到"知识库"分类。
	knowledgeAugmentHook func(query string, items []model.SearchItem)
	knowledgeMu          sync.Mutex
	knowledgeInFlight    map[string]struct{}
	knowledgeLastQuery   string
	knowledgeLastAt      time.Time

	driveMonitor *DriveMonitor

	// staleResultHook 陈旧索引记录清理回调（见 SetStaleResultHook）。
	// 初始化期注入一次，之后只读，无需加锁。
	staleResultHook func(path string)

	// 冷热分离阶段一：热度信号记录器（nil = 未启用，行为与历史一致）
	heat HeatRecorder

	// 阶段三：向量索引覆盖率诊断日志节流状态（本地读取，零 RPC 开销）
	coverageMu    sync.Mutex
	coveragePct   int       // 上次记录时的覆盖率百分比
	coverageLogAt time.Time // 上次记录时间
}

// NewSearchService 创建搜索服务实例
func NewSearchService(repo *repository.SearchRepo, config *ConfigService, logger *utils.Logger) *SearchService {
	if repo == nil {
		panic("NewSearchService: repo is nil")
	}
	if config == nil {
		panic("NewSearchService: config is nil")
	}
	if logger == nil {
		panic("NewSearchService: logger is nil")
	}

	ranker := execution.NewRanker(logger)

	s := &SearchService{
		repo:         repo,
		config:       config,
		logger:       logger,
		ranker:       ranker,
		hybridConfig: config.GetHybridConfig(),
		// 阶段四：反馈存储与数据目录同址（os 层零依赖，测试环境读不到文件即空数据）
		feedbackStore: feedback.NewStore(filepath.Join(utils.GetDataDirectory(), "search_feedback.json")),
		// 关键词搜索引擎立即创建（不依赖 PluginManager）
		keywordSearcher: execsearch.NewKeywordSearcher(repo, nil, ranker, logger),
		// 智能化阶梯一：纯本地意图路由器（无外部依赖，构造即可用）
		intentRouter: execsearch.NewIntentRouter(),
	}

	s.logger.Info("Search service initialized (database query mode)")
	return s
}

// RecordSearchFeedback 记录搜索结果反馈（阶段四动作1）。
// 只落「查询类型 × 结果模态 × 动作」聚合计数，不存查询原文与文件路径；
// 非法输入返回错误，存储写失败静默（反馈不能影响搜索主链路）。
func (s *SearchService) RecordSearchFeedback(req model.SearchFeedbackRequest) error {
	if s == nil || s.feedbackStore == nil {
		return nil
	}
	modality := normalizeFeedbackModality(req.Modality)
	if modality == "" {
		return fmt.Errorf("无效的结果模态: %q", req.Modality)
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action != feedback.ActionClick && action != feedback.ActionLike && action != feedback.ActionDislike {
		return fmt.Errorf("无效的反馈动作: %q", req.Action)
	}
	s.feedbackStore.Record(string(execsearch.ClassifyQueryKind(req.Query)), modality, action)
	return nil
}

// SearchEventFileKeyLen 文件摘要长度（repository.CanonicalKey = 16 字节 SHA-256 → 32 位十六进制）。
const SearchEventFileKeyLen = 32

// RecordSearchEvent 记录普通/语义搜索的隐式行为事件（一期）。
// 与 RecordSearchFeedback（AI 赞踩/历史点击）分开：本接口只落文件摘要级画像与会话内负信号，
// 不写查询原文与明文路径。总开关关闭时直接丢弃，保证「关闭即回到接入前行为」。
func (s *SearchService) RecordSearchEvent(req model.SearchEventRequest) error {
	if s == nil || s.feedbackStore == nil {
		return nil
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if !isImplicitSearchAction(action) {
		return fmt.Errorf("无效的搜索事件动作: %q", req.Action)
	}
	fileKey := strings.TrimSpace(req.FileKey)
	if fileKey != "" && len(fileKey) != SearchEventFileKeyLen {
		return fmt.Errorf("无效的文件标识: %q", req.FileKey)
	}
	if !s.resultBiasEnabled() {
		return nil
	}
	s.feedbackStore.RecordEvent(feedback.Event{
		QueryKind: string(execsearch.ClassifyQueryKind(req.Query)),
		Query:     req.Query,
		Action:    action,
		FileKey:   fileKey,
		Rank:      req.Rank,
		PrevQuery: req.PrevQuery,
	})
	return nil
}

// isImplicitSearchAction 校验隐式事件动作（与前端契约一致）。
func isImplicitSearchAction(action string) bool {
	switch action {
	case feedback.EventExposure, feedback.EventClick, feedback.EventOpen, feedback.EventDwell,
		feedback.EventCopy, feedback.EventPreview, feedback.EventOpenDir, feedback.EventRewrite,
		feedback.EventQuickClose:
		return true
	}
	return false
}

// resultBiasEnabled 文件级重排总开关（关闭时不采集事件、不参与排序）。
// 未注入配置时按默认配置（开启）处理：一期默认开启，无反馈时排序与接入前一致。
func (s *SearchService) resultBiasEnabled() bool {
	if s.config == nil {
		return model.DefaultResultBiasConfig().Enabled
	}
	return s.config.GetResultBiasConfig().Enabled
}

// normalizeFeedbackModality 结果模态归一（未知值返回空串，由调用方报错）：
// semantic/hybrid/keyword 对应文件结果的 from 字段，media 对应图片/音视频卡片。
func normalizeFeedbackModality(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "semantic":
		return "semantic"
	case "hybrid":
		return "hybrid"
	case "", "keyword":
		return "keyword"
	case "media":
		return "media"
	default:
		return ""
	}
}

// InvalidateSearchCache 清空全部搜索缓存（索引数据变化后由 IndexService 触发，2-9）
func (s *SearchService) InvalidateSearchCache() {
	if s.searchCache != nil {
		s.searchCache.Clear()
	}
	s.logger.Infof("[Search] Search cache invalidated (index data changed)")
}

// InvalidateSearchCacheByPath 按路径定向失效搜索缓存（P1-5）。
// watcher 增量路径使用：单文件变更只清受影响查询的缓存，保留其他查询命中。
// 由 MetadataWriter 缓存失效回调触发（见 file_source.MetadataWriter.SetCacheInvalidateHook）。
func (s *SearchService) InvalidateSearchCacheByPath(path string) {
	if s.searchCache != nil {
		s.searchCache.InvalidateByPath(path)
	}
}

// GetSearchCacheStats 返回搜索缓存统计信息
func (s *SearchService) GetSearchCacheStats() (hits int64, misses int64, size int) {
	if s.searchCache == nil {
		return 0, 0, 0
	}
	return s.searchCache.Stats()
}

// SemanticCacheStats 返回语义结果复用缓存命中/未命中计数（混合搜索组件未就绪时返回 0）
// Phase 5：与 GetSearchCacheStats 一起供指标采集计算缓存命中率
func (s *SearchService) SemanticCacheStats() (hits, misses int64) {
	if s.hybridSearcher == nil {
		return 0, 0
	}
	return s.hybridSearcher.SemanticCacheStats()
}

// SetPluginManager 设置插件管理器（用于混合搜索）
func (s *SearchService) SetPluginManager(pm *plugin.Manager) {
	s.pluginManager = pm
	// 创建依赖 PluginManager 的执行系统组件
	s.semanticSearcher = execsearch.NewSemanticSearcher(pm, s.logger)
	s.hybridSearcher = execsearch.NewHybridSearcher(s.keywordSearcher, s.semanticSearcher, s.ranker, s.config, s.repo, s.logger)
	// 阶段四动作2：把本地反馈统计接入混合检索，按查询类型微调语义通道权重。
	s.hybridSearcher.SetQueryWeightBiasProvider(func(query string) float64 {
		return s.feedbackStore.ModalityBias(string(execsearch.ClassifyQueryKind(query)))
	})
	// 一期：文件级隐式反馈重排（RRF 同分簇内 ±3%）。总开关关闭时恒返回 1.0，排序回到接入前。
	s.hybridSearcher.SetResultBiasProvider(func(queryKind, query, fileKey string) float64 {
		if !s.resultBiasEnabled() {
			return 1.0
		}
		return s.feedbackStore.ResultBias(queryKind, query, fileKey)
	})
	// f3 先存后挂：app 层若已提前注入回填钩子，此处补挂载
	if s.semanticBackfillHook != nil {
		s.hybridSearcher.SetBackfillHook(s.semanticBackfillHook)
	}
	s.logger.Info("[Search] Plugin manager connected for hybrid search")
}

// SetSemanticBackfillHook 注入语义后台回填钩子（f3）：混合搜索的语义结果超过宽限期
// 在后台完成时回调（query + 按分数降序的 FileInfo），供上层推 Wails 事件刷新前端列表。
// 调用时机无关：hybridSearcher 尚未构造时先暂存，SetPluginManager 构造完成后统一挂载。
func (s *SearchService) SetSemanticBackfillHook(hook func(query string, files []model.FileInfo)) {
	s.semanticBackfillHook = hook
	if s.hybridSearcher == nil {
		s.logger.Info("[Search] Semantic backfill hook deferred (hybridSearcher not built yet)")
		return
	}
	s.hybridSearcher.SetBackfillHook(hook)
	s.logger.Info("[Search] Semantic backfill hook connected")
}

// SetFTSIndex 设置 FTS5 全文搜索索引（用于三层降级搜索）
func (s *SearchService) SetFTSIndex(idx *search.FTSIndex) {
	s.ftsIndex = idx
	if idx != nil {
		// 更新关键词搜索引擎的 FTSIndex 引用
		s.keywordSearcher.SetFTSIndex(idx)
		// 创建 FTS5 索引构建器
		s.ftsBuilder = execindex.NewFTSBuilder(s.repo, idx, s.logger)
		s.logger.Info("[Search] FTS5 full-text search index connected")
	}
}

// SetPluginItemsSearcher 注入 app.db 的插件搜索投影查询（P3 统一存储）。
// 注入后优先于旧 fts_index.db 的 plugin_items_fts，避免两份索引口径分叉。
func (s *SearchService) SetPluginItemsSearcher(fn func(query string, limit int) ([]model.SearchItem, error)) {
	s.pluginItemsSearcher = fn
	if fn != nil {
		s.logger.Info("[Search] Plugin items search switched to app.db projection")
	}
}

// SetDriveMonitor 设置磁盘监控器（用于搜索结果文件存在性验证和盘符映射）
func (s *SearchService) SetDriveMonitor(dm *DriveMonitor) {
	s.driveMonitor = dm
}

// SetStaleResultHook 设置"搜索结果指向陈旧索引记录"的清理回调。
// 搜索时发现磁盘上已不存在的文件，说明索引记录已过期（缓存目录被清理、文件被外部
// 删除且未触发 watcher）。回调由上层异步走正常删除链路（墓碑 + 向量删除 + 缓存失效），
// 让索引随日常搜索逐步自愈，无需全库扫描。
func (s *SearchService) SetStaleResultHook(fn func(path string)) {
	s.staleResultHook = fn
}

// HeatRecorder 热度信号接收端（由 HeatService 实现，nil 时不记录）。
// 只做内存累加，调用方无需异步；关闭热度开关时实现内部直接返回。
type HeatRecorder interface {
	RecordExposure(paths []string)
	RecordOpen(path, volumeSerial string)
}

// SetHeatRecorder 注入热度记录器（冷热分离阶段一）
func (s *SearchService) SetHeatRecorder(r HeatRecorder) {
	s.heat = r
}

// SetHeatProvider 注入热度排序提供者（阶段三 §2.6：同覆盖度内的平手裁决）。
// 与 SetHeatRecorder 分开：埋点只写、排序只读，任一未接都不影响搜索可用性。
func (s *SearchService) SetHeatProvider(p execution.HeatProvider) {
	s.keywordSearcher.SetHeatProvider(p)
}

// SetNavSiteStore 接入网址导航手动推送快照（用户主动导出，插件不运行也可搜）
func (s *SearchService) SetNavSiteStore(store *NavSiteStore) {
	s.navSites = store
	if store != nil {
		s.logger.Infof("[Search] Nav site snapshot connected: %d sites", store.Count())
	}
}

// IsReady 检查搜索服务是否就绪（数据库中是否有可搜索的数据）
func (s *SearchService) IsReady() bool {
	count, err := s.repo.GetFileCount()
	if err != nil {
		s.logger.Warnf("IsReady check failed: %v", err)
		return false
	}
	return count > 0
}

// Search 执行搜索操作
// 搜索编排：检查向量可用性 → 混合搜索或纯关键词搜索 → 超时保护
// 实际的搜索算法由 execution/search 包负责
func (s *SearchService) Search(req *model.SearchRequest) *model.SearchResult {
	startTime := time.Now()
	// 普通搜索异步补充知识库命中：后台检索、不阻塞文件结果（知识库未运行/无命中自动静默）。
	// TraceID 非空表示 AI 内部降级检索，其 RAG 链路自行处理，避免重复触发。
	if req.TraceID == "" {
		s.scheduleKnowledgeAugment(req.Query)
	}
	// AI 降级检索会携带 trace_id 串接全链路；用户侧搜索无 trace_id，只显示中文简洁日志
	if req.TraceID != "" {
		s.logger.EntryAt(logrus.InfoLevel, logrus.Fields{"trace_id": req.TraceID}, "正在搜索：%s", req.Query)
	} else {
		s.logger.Infof("正在搜索：%s", req.Query)
	}

	// 混合搜索配置：缓存键需包含权重等影响结果的参数（2-9）
	hc := s.config.GetHybridConfig()

	// V2 性能优化：搜索缓存检查（ENABLE_PERF_V2 控制）
	if s.searchCache != nil {
		// P2-8：Filters（文件类型/大小/日期/盘符过滤）参与缓存键，过滤条件变化不得命中旧结果
		// P3-9：TopK（语义召回量）与 FusionMode（融合算法开关）参与缓存键，
		// 切换召回数量或 RRF/加权融合后不得命中旧榜单
		filtersRaw, _ := json.Marshal(req.Filters)
		cacheKey := s.searchCache.CacheKey(req.Query, req.SortBy, req.SortOrder, req.Limit, req.Offset, hc.Alpha, hc.Beta, hc.TopK, hc.FusionMode,
			hc.FilenameTierGamma, hc.SemanticRelativeRatio, hc.ExactHitFastReturn, string(filtersRaw))
		if cached, ok := s.searchCache.Get(cacheKey); ok {
			cached.Took = time.Since(startTime).Milliseconds()
			if cached.FileCount == 0 {
				cached.FileCount = cached.Total
			}
			// 缓存命中的结果同样被用户看到，必须计入曝光，否则热度长期偏低
			s.recordExposure(cached.Files)
			s.logger.Debugf("[Search] Cache hit: query=%q, results=%d, took=%dms", req.Query, len(cached.Files), cached.Took)
			return cached
		}
	}

	// 短词前置短路：短词（< MinSemanticQueryLen，默认 2 即仅 1 字符/纯标点）无需语义搜索，
	// 完全不与智能工坊交互（不 SetSearching、不检查可用性、不自动开启混合搜索、不发覆盖率诊断 RPC）。
	// 工程方案：短查询语义跳过；此处前置到主流程，让短词路径保持纯 FTS5、零插件耦合。
	runes := len([]rune(strings.TrimSpace(req.Query)))
	shortQuery := hc.MinSemanticQueryLen > 0 && runes < hc.MinSemanticQueryLen

	// 智能化阶梯一：纯本地意图路由（零大模型/零 IO，约 1µs）。
	// URL/路径意图语义向量无意义 → 与短词同路径跳过智能工坊交互（不打断向量索引，复用 P2-11）；
	// 动作动词/未识别/识别失败 → skipSemantic=false，回落现状两路融合搜索（默认行为不变）。
	intent := s.classifyIntent(req.Query)

	// AI 意图直通（v2.0）：用户侧搜索（无 trace_id，非 AI 内部降级检索）命中
	// IntentAI/IntentQuestion 时，绝不再跑本地 FTS/插件聚合——问答类查询在
	// 文件索引里必然零命中，只会拖出"下面空状态、上面转圈圈"的尴尬。
	// 直接返回空文件结果并携带 intent 标记，前端据此直接拉起 AI 面板。
	// 注意：AI 助手内部降级检索（TraceID != ""）不走此分支，RAG 检索能力不受影响。
	if req.TraceID == "" && (intent.Intent == execsearch.IntentAI || intent.Intent == execsearch.IntentQuestion) {
		s.logger.Infof("[Search] AI intent passthrough: query=%q, intent=%s (%s), skip local FTS", req.Query, intent.Intent, intent.Reason)
		return &model.SearchResult{
			Files:  []model.FileInfo{},
			Items:  []model.SearchItem{},
			Total:  0,
			Took:   time.Since(startTime).Milliseconds(),
			Intent: intent.Intent.String(),
		}
	}

	skipSemantic := shortQuery || intent.SkipSemantic

	availDur := time.Duration(0)
	available := false
	switch {
	case shortQuery:
		s.logger.Debugf("[Search] Short query optimization: query=%q (%d chars), skipping plugin interaction, FTS5 only", req.Query, runes)
	case intent.SkipSemantic:
		s.logger.Debugf("[Search] Intent route skip semantic: query=%q, intent=%s (%s), FTS5 + plugin aggregate only", req.Query, intent.Intent, intent.Reason)
	default:
		// 系统自动决定：向量可用时自动开启混合搜索，无需用户手动设置。
		tAvail := time.Now()
		available, _ = s.checkVectorAvailable()
		availDur = time.Since(tAvail)
		// P2-11：先确认向量可用再暂停索引（SetSearching）——向量不可用时纯 FTS5 搜索
		// 无需与索引互斥，避免「搜索与索引互斥」逻辑打断进行中的向量索引任务。
		if available {
			// 搜索与索引互斥：通知向量索引暂停，确保搜索获得 100% CPU/IO 资源
			if s.pluginManager != nil {
				s.pluginManager.SetSearching(true)
			}
			defer func() {
				if s.pluginManager != nil {
					s.pluginManager.SetSearching(false)
				}
			}()
		}
		// 阶段三：向量索引覆盖率诊断日志（仅向量可用时；异步执行避免 RPC 拖慢搜索主链路）
		if available {
			go s.logVectorCoverageIfNeeded()
		}
		if available && !hc.Enabled {
			hc.Enabled = true
			if err := s.config.SetHybridConfig(hc); err != nil {
				s.logger.Warnf("[Search] 自动开启混合搜索失败: %v", err)
			} else {
				s.logger.Infof("[Search] 智能工坊可用，已自动开启混合搜索")
			}
		}
	}

	if req.Timeout <= 0 {
		req.Timeout = 30
	}

	// d-edge：注入可取消 ctx，超时后向搜索链下发取消信号释放资源。
	// defer cancel() 保证所有返回路径（含正常返回）都释放 ctx 计时器与关联资源（go vet lostcancel 全绿）。
	// 语义搜索「宽限期后后台完成写缓存/回填」不会被这里打断：HybridSearcher 内部用
	// context.WithoutCancel 剥离父取消信号，并保留独立的 semanticRPCBudget 与看门狗约束。
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(req.Timeout)*time.Second)
	defer cancel()

	resultC := make(chan *model.SearchResult, 1)

	// 插件聚合搜索（SearchProvider 广播）：与本地搜索同时启动，独立 500ms 预算。
	// 任何插件超时/失败/未运行都只丢这一路结果，不影响本地文件搜索；
	// 短词（如"淘宝"2字）同样参与聚合——网址/笔记匹配本就以短词为主，不受短词语义跳过影响。
	pluginQuery := strings.TrimSpace(req.Query)
	// 动作意图（如“打开淘宝”）：插件按 LIKE 匹配，必须剥离动词后才可能命中站点/笔记
	if intent.Intent == execsearch.IntentAction {
		if stripped := execsearch.StripActionPrefix(pluginQuery); stripped != "" {
			pluginQuery = stripped
		}
	}
	pluginCtx, pluginCancel := context.WithTimeout(context.Background(), PluginSearchBudget)
	pluginItemsC := make(chan []model.SearchItem, 1)
	if s.pluginManager != nil && pluginQuery != "" {
		go func() {
			// 先查本地插件数据索引（plugin_items_fts，亚毫秒级）：
			//   - 与 AggregateSearch 共享 500ms 预算但先执行，绝不被插件超时丢弃；
			//   - 插件未运行/超时/崩溃时，已授权推送的数据（书签等）仍可命中。
			// 再广播插件聚合（实时数据，预算内超时熔断）。
			// 双表策略：文件走 files_fts 主链路（15ms 极速），插件数据走独立表，
			// 各自查询后在内存统一转 model.SearchItem 合并，绝不做 SQL UNION 拖慢文件搜索。
			ftsItems := s.searchPluginItems(pluginQuery)
			agg := s.pluginManager.AggregateSearch(pluginCtx, pluginQuery, PluginSearchPerProviderLimit)
			// 插件实时结果排前（数据更新鲜），本地推送索引只补充未命中条目（幂等去重）
			pluginItemsC <- mergeSearchItems(agg, ftsItems)
		}()
	} else {
		pluginCancel()
		close(pluginItemsC)
	}
	// 无论正常/超时返回都释放 pluginCtx（buffered channel 保证聚合 goroutine 不泄漏）
	defer pluginCancel()

	go func() {
		var combined *model.SearchResult

		if hc.Enabled && !skipSemantic && s.hybridSearcher != nil {
			combined = s.hybridSearcher.Search(ctx, req)
		} else if s.keywordSearcher != nil {
			result, err := s.keywordSearcher.Search(ctx, req)
			if err != nil {
				combined = &model.SearchResult{
					Files:        []model.FileInfo{},
					Total:        0,
					ErrorMessage: err.Error(),
				}
			} else {
				combined = &model.SearchResult{
					Files: result.Files,
					Total: result.Total,
				}
				// 向量可用但本次未走混合搜索时给出中性提示（系统已自动开启，无需用户设置）
				if available && !hc.Enabled {
					combined.HybridInfo = "关键词搜索（智能工坊向量索引完成后将自动启用语义搜索）"
				}
			}
		} else {
			combined = &model.SearchResult{
				Files:        []model.FileInfo{},
				Total:        0,
				ErrorMessage: "search engine not initialized",
			}
		}

		resultC <- combined
	}()

	select {
	case result := <-resultC:
		// 合并插件聚合结果：聚合与本地搜索同时起跑，这里最多等到 500ms 预算截止。
		// 本地搜索耗时 ≥500ms 时结果早已在 channel，立即返回零额外等待；
		// 插件全部超时时 Items 为空，前端只展示文件结果，用户无感。
		select {
		case items := <-pluginItemsC:
			result.Items = items
		case <-pluginCtx.Done():
			s.logger.Debugf("[Search] Plugin aggregate timed out or canceled, files-only result: query=%q", req.Query)
		}
		// 用户手动推送的网址导航快照：与插件聚合结果合并（插件未运行时快照仍可命中）。
		// 只读内存视图，不触碰插件目录/插件数据库，进程隔离与真相源边界不变。
		if s.navSites != nil && pluginQuery != "" {
			if snapshot := s.navSites.Search(pluginQuery, PluginSearchPerProviderLimit); len(snapshot) > 0 {
				result.Items = mergeSearchItems(result.Items, snapshot)
			}
		}
		result.Took = time.Since(startTime).Milliseconds()
		tFilter := time.Now()
		before := len(result.Files)
		result.Files = s.filterAndRemapWithBudget(result.Files)
		// 结果增强字段：文件级稳定键 + 通道归因兜底（纯关键词/降级路径没有融合层归因）。
		attachResultMeta(result.Files, req.Offset)
		// C5：过滤丢弃后保守收敛 Total（只降不升），避免"有页码、点进去是空"。
		dropped := before - len(result.Files)
		if adjusted := adjustTotalAfterFilter(result.Total, req.Offset, len(result.Files), dropped); adjusted != result.Total {
			result.Total = adjusted
			s.logger.Debugf("[Search] Total adjusted after filter: dropped=%d, total=%d", dropped, result.Total)
		}
		// 分类 Tab 与媒体/笔记计数口径对齐：显式下发文件命中总数。
		result.FileCount = result.Total
		filterDur := time.Since(tFilter)
		// 冷热分离阶段一：曝光埋点（关键词/混合/语义融合结果统一在返回前计入）
		s.recordExposure(result.Files)
		s.logger.Infof("[Search] Search completed: query=%q, intent=%s, results=%d, pluginItems=%d, total=%d, took=%dms (vectorCheck=%dms, searchExec=%dms, filterAndRemap=%dms)",
			req.Query, intent.Intent, len(result.Files), len(result.Items), result.Total, result.Took, availDur.Milliseconds(), (result.Took - availDur.Milliseconds() - filterDur.Milliseconds()), filterDur.Milliseconds())
		// V2 性能优化：存入缓存（key 与 Get 保持一致——权重参数 + TopK/FusionMode（P3-9）+ Filters（P2-8），query 供失效清理，2-9）
		if s.searchCache != nil {
			filtersRaw, _ := json.Marshal(req.Filters)
			cacheKey := s.searchCache.CacheKey(req.Query, req.SortBy, req.SortOrder, req.Limit, req.Offset, hc.Alpha, hc.Beta, hc.TopK, hc.FusionMode,
				hc.FilenameTierGamma, hc.SemanticRelativeRatio, hc.ExactHitFastReturn, string(filtersRaw))
			s.searchCache.Set(cacheKey, req.Query, result)
		}
		return result
	case <-time.After(time.Duration(req.Timeout) * time.Second):
		// d-edge：超时返回。ctx 取消与 pluginCtx 释放统一由上方的 defer cancel() / defer pluginCancel()
		// 在返回时执行；语义后台缓存写入已剥离父取消信号，不受此处影响。
		s.logger.Warnf("[Search] Search timeout: query=%q, timeout=%ds, took=%dms", req.Query, req.Timeout, time.Since(startTime).Milliseconds())
		return &model.SearchResult{
			Files:   []model.FileInfo{},
			Total:   0,
			Took:    time.Since(startTime).Milliseconds(),
			Timeout: true,
		}
	}
}

// searchPluginItems 搜索插件推送到主程序的搜索数据。
// P3 起数据由 data.push 同步维护在 app.db 的 plugin_items_fts（与业务数据同库、同事务），
// 仅在未注入时回落旧 fts_index.db 索引；两者失败都只丢这一路结果，不影响文件搜索。
func (s *SearchService) searchPluginItems(query string) []model.SearchItem {
	var (
		items []model.SearchItem
		err   error
	)
	if s.pluginItemsSearcher != nil {
		items, err = s.pluginItemsSearcher(query, PluginSearchPerProviderLimit)
	} else if s.ftsIndex != nil {
		items, err = s.ftsIndex.SearchPluginItems(query, PluginSearchPerProviderLimit)
	} else {
		return nil
	}
	if err != nil {
		s.logger.Debugf("[Search] Plugin items search failed: query=%q, err=%v", query, err)
		return nil
	}
	return items
}

// mergeSearchItems 合并插件条目与快照条目，按 (Type, Payload) 去重，primary 优先。
// 插件实时结果排在前面；快照只补充插件未返回的站点（典型场景：插件未运行）。
func mergeSearchItems(primary, extra []model.SearchItem) []model.SearchItem {
	if len(extra) == 0 {
		return primary
	}
	seen := make(map[string]struct{}, len(primary)+len(extra))
	out := make([]model.SearchItem, 0, len(primary)+len(extra))
	add := func(it model.SearchItem) {
		key := string(it.Type) + "|" + strings.ToLower(strings.TrimSpace(it.Payload))
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, it)
	}
	for _, it := range primary {
		add(it)
	}
	for _, it := range extra {
		add(it)
	}
	// 统一按 Score 降序（稳定排序，同分保持原有先后：实时 → 快照）；
	// 三路来源（nav 实时 HTTP / plugin_items_fts / 网址快照）的分数量纲已统一为 0~1，
	// 之前"实时在前、快照仅补充"的顺序会让描述碰词的低分站点排在标题命中之前。
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}

// classifyIntent 意图判定的 nil 安全包装（智能化阶梯一）。
// intentRouter 在构造时必然初始化；此兜底保证零值实例 / 旧测试构造路径下
// 返回零值 IntentResult（IntentUnknown + SkipSemantic=false），即回落现状两路融合。
func (s *SearchService) classifyIntent(query string) execsearch.IntentResult {
	if s.intentRouter == nil {
		return execsearch.IntentResult{}
	}
	return s.intentRouter.Classify(query)
}

// ClassifyIntent 对外暴露纯本地意图判定结果（统一搜索框路由消费）。
// 返回 url / path / action / question / unknown；调用失败或未初始化时返回 unknown（回落到普通搜索）。
func (s *SearchService) ClassifyIntent(query string) string {
	return s.classifyIntent(query).Intent.String()
}

// logVectorCoverageIfNeeded 向量索引覆盖率诊断日志（阶段三）
//
// 目的：量化"语义结果不完整/0 命中"是否源于向量索引未覆盖全量文件
// （已知隐患：索引构建可能卡在最后 ~20 个文件）。通过插件实例的
// GetVectorStatus 本地读取（零 RPC 开销），仅在覆盖率变化或超过 60s
// 间隔时输出一次，避免搜索高频路径刷屏。
func (s *SearchService) logVectorCoverageIfNeeded() {
	if s.pluginManager == nil {
		return
	}
	entry, err := s.pluginManager.GetPlugin(plugin.PluginIDVector)
	if err != nil || entry == nil {
		return
	}
	vp, ok := entry.Plugin.(interface {
		GetVectorStatus() (string, int, int, string, string)
	})
	if !ok {
		return
	}
	status, count, total, phase, statusErr := vp.GetVectorStatus()
	if total <= 0 {
		return
	}

	pct := count * 100 / total
	now := time.Now()
	s.coverageMu.Lock()
	changed := pct != s.coveragePct
	expired := now.Sub(s.coverageLogAt) >= 60*time.Second
	if !changed && !expired {
		s.coverageMu.Unlock()
		return
	}
	s.coveragePct = pct
	s.coverageLogAt = now
	s.coverageMu.Unlock()

	if count < total {
		errDetail := ""
		if statusErr != "" {
			errDetail = ", err=" + statusErr
		}
		s.logger.Warnf("[VectorCoverage] 向量索引覆盖率: %d/%d (%d%%), 缺失 %d 个文件 (status=%s, phase=%s%s), 语义搜索召回不完整",
			count, total, pct, total-count, status, phase, errDetail)
	} else {
		s.logger.Infof("[VectorCoverage] 向量索引覆盖率: %d/%d (100%%), 语义搜索完整可用 (status=%s)",
			count, total, status)
	}
}

// searchFilterStatBudget 结果校验阶段的时间预算（v2.0）。
// filterAndRemapSearchResults 会对结果逐文件 os.Stat 校验；断开的 SMB 网络盘 /
// 半失效 U 盘单次 Stat 可阻塞数秒到数十秒，串行累加会把整个搜索拖到分钟级挂死。
// 预算耗尽后剩余文件跳过校验原样返回——宁可少一次过滤标注，绝不挂死搜索。
const searchFilterStatBudget = 800 * time.Millisecond

// adjustTotalAfterFilter C5：过滤丢弃后保守收敛 Total（只降不升，绝不制造新空页）。
// upper = 本页起点 + 本页实际保留条数：本页被丢掉多少，总数最多收敛到"这一页还能覆盖到的位置"。
// dropped<=0 时原样返回（没有丢弃就不动 Total）。
func adjustTotalAfterFilter(total, offset, kept, dropped int) int {
	if dropped <= 0 {
		return total
	}
	if upper := offset + kept; total > upper {
		return upper
	}
	return total
}

// attachResultMeta 补齐结果条目的文件级稳定键与通道归因兜底。
// FileKey 取路径规范化摘要（与热度层同源），供前端画像/会话负信号做键，
// 避免明文完整路径与大小写/斜杠差异导致同一文件多个键；
// 未经融合层的路径（纯关键词、降级、缓存旧数据）统一标记为关键词通道，
// 名次按结果窗口内的全局位置（offset+i+1），与前端展示顺序一致。
func attachResultMeta(files []model.FileInfo, offset int) {
	if len(files) == 0 {
		return
	}
	if offset < 0 {
		offset = 0
	}
	for i := range files {
		if files[i].FileKey == "" {
			files[i].FileKey = repository.CanonicalKey(files[i].Path)
		}
		if len(files[i].Sources) == 0 {
			files[i].Sources = []string{model.SourceChannelKeyword}
			files[i].SourceRanks = map[string]int{model.SourceChannelKeyword: offset + i + 1}
		}
	}
}

// filterAndRemapWithBudget 带硬上限的结果校验包装（v2.0 双层预算之外层）。
// 内层（环内软预算）控制循环粒度，外层兜底整个函数：即使闭包内部出现
// 未预料的阻塞（如 GetVolumeMap 卡在失效盘枚举），也最多损失 800ms 后原样返回。
func (s *SearchService) filterAndRemapWithBudget(files []model.FileInfo) []model.FileInfo {
	done := make(chan []model.FileInfo, 1)
	go func() { done <- s.filterAndRemapSearchResults(files) }()
	select {
	case filtered := <-done:
		return filtered
	case <-time.After(searchFilterStatBudget):
		s.logger.Warnf("[Search] filterAndRemap 超过 %dms 预算（疑似失效网络盘/移动盘），跳过校验原样返回 %d 个结果",
			searchFilterStatBudget.Milliseconds(), len(files))
		return files
	}
}

// filterAndRemapSearchResults 过滤搜索结果、重映射盘符并标注移动盘状态
//  1. 过滤掉空路径与 0B 文件（无实际内容，不应出现在搜索结果中）
//  2. 过滤掉内容与扩展名不符的伪装文档（企业微信等缓存目录里的加密块/半截缓存）
//  3. 过滤掉"索引里有、磁盘上确实已不存在"的陈旧记录，并异步清理该索引记录；
//     **暂时不可读**（权限不足/网络盘抖动）不算陈旧，保留并标记 is_offline
//  4. 移动盘盘符变化时，按卷序列号把路径重映射到当前盘符（依赖 FileInfo.VolumeSerial）
//  5. 标注 is_removable（文件位于移动盘）/ is_offline（移动盘未连接或暂时不可读），供前端展示标签
func (s *SearchService) filterAndRemapSearchResults(files []model.FileInfo) []model.FileInfo {
	result := make([]model.FileInfo, 0, len(files))

	if s.driveMonitor == nil {
		// 无盘符监控：无法重映射，仅做基础过滤（保持既有降级行为）
		for _, f := range files {
			if f.Path == "" || f.Size == 0 {
				continue
			}
			result = append(result, f)
		}
		return result
	}

	driveMap := s.driveMonitor.GetVolumeMap()

	// 盘符 → 是否移动盘（每次搜索每个盘符最多探测一次，避免逐文件探测）
	removableByDrive := make(map[string]bool)
	isRemovableVolume := func(path string) bool {
		drive := utils.GetDriveLetter(path)
		if drive == "" {
			return false
		}
		removable, ok := removableByDrive[drive]
		if !ok {
			removable = utils.IsRemovableDrive(path)
			removableByDrive[drive] = removable
		}
		return removable
	}

	statStart := time.Now()
	for i, f := range files {
		// 时间预算耗尽（撞上失效网络盘/半失效 U 盘的慢 Stat）：剩余文件跳过
		// os.Stat 校验原样保留，降级为不过滤/不重映射/不标注，绝不让搜索挂死
		if time.Since(statStart) > searchFilterStatBudget {
			result = append(result, files[i:]...)
			break
		}
		if f.Path == "" || f.Size == 0 {
			continue
		}

		// 无卷序列号（历史数据）无法重映射，原样返回
		if f.VolumeSerial == "" {
			result = append(result, f)
			continue
		}

		// 原路径有效：盘符未变化，仅标注是否移动盘
		_, statErr := os.Stat(f.Path)
		if statErr == nil {
			// 内容校验：缓存目录里"扩展名像文档、内容却是加密块/半截缓存"的文件
			// 点开必然失败，不进结果。只隐藏不删库——内容判定存在误伤可能，留给人工复核。
			if res := contentcheck.CheckFile(f.Path); !res.OK {
				s.logger.Debugf("[Search] Drop fake document result (%s): %s", res.Reason, f.Path)
				continue
			}
			f.IsRemovable = isRemovableVolume(f.Path)
			result = append(result, f)
			continue
		}
		// 暂时不可读（权限不足/网络盘抖动/设备忙）：不得当作脏数据，保留并标记离线
		if !os.IsNotExist(statErr) {
			s.logger.Debugf("[Search] Keep result with unreadable path (transient): %s (%v)", f.Path, statErr)
			f.IsRemovable = true
			f.IsOffline = true
			result = append(result, f)
			continue
		}

		// 原路径失效：按卷序列号重映射到该卷当前盘符
		if currentDrive, ok := driveMap[f.VolumeSerial]; ok {
			newPath := utils.RemapPath(f.Path, f.VolumeSerial, currentDrive)
			if _, err := os.Stat(newPath); err == nil {
				if res := contentcheck.CheckFile(newPath); !res.OK {
					s.logger.Debugf("[Search] Drop fake document result (%s): %s", res.Reason, newPath)
					continue
				}
				f.Path = newPath
				f.IsRemovable = isRemovableVolume(newPath)
				result = append(result, f)
				continue
			} else if !os.IsNotExist(err) {
				s.logger.Debugf("[Search] Keep remapped result with unreadable path (transient): %s (%v)", newPath, err)
				f.Path = newPath
				f.IsRemovable = true
				f.IsOffline = true
				result = append(result, f)
				continue
			}
			// 卷在线但文件确实不存在：缓存目录被清理/外部删除留下的陈旧记录。
			// 剔出本次结果，并异步清理索引（墓碑 + 向量删除），让索引随搜索逐步自愈。
			s.logger.Debugf("[Search] Drop stale result (file missing on connected volume): %s", f.Path)
			s.reportStaleResult(f.Path)
			continue
		}

		// 卷未连接：保留结果并标记离线（不静默丢弃，由前端以「离线」标签提示）
		f.IsRemovable = true
		f.IsOffline = true
		result = append(result, f)
	}

	return result
}

// reportStaleResult 上报陈旧索引记录（异步，不阻塞搜索链路）。
// 回调由 kernel 注入：走 MetadataWriter.DeleteFile —— 墓碑落盘 + 向量删除 + 搜索缓存失效。
// 同一条记录首次上报即被置墓碑，后续搜索不会再命中它，不会无限重复清理。
func (s *SearchService) reportStaleResult(path string) {
	hook := s.staleResultHook
	if hook == nil || path == "" {
		return
	}
	go hook(path)
}

// checkVectorAvailable 检查向量搜索可用性并记录日志（仅状态变化时）
func (s *SearchService) checkVectorAvailable() (bool, string) {
	if s.semanticSearcher == nil {
		return false, "semantic searcher not initialized"
	}
	available, reason := s.semanticSearcher.IsAvailable()
	// 状态变化时记录日志
	if s.semanticSearcher.UpdateStateCache(available, reason) {
		hc := s.config.GetHybridConfig()
		if available {
			if hc.Enabled {
				s.logger.Infof("[Search] 智能工坊可用，混合搜索已启用 (reason: %s)", reason)
			} else {
				s.logger.Infof("[Search] 智能工坊可用，但混合搜索未启用，当前为关键词搜索 (reason: %s)", reason)
			}
		} else {
			s.logger.Warnf("[Search] 智能工坊不可用，已切换至关键词搜索模式 (reason: %s)", reason)
		}
	}
	return available, reason
}

// GetHistory 获取搜索历史
func (s *SearchService) GetHistory(limit int) ([]string, error) {
	return s.repo.GetHistory(limit)
}

// ClearHistory 清除搜索历史
func (s *SearchService) ClearHistory() error {
	return s.repo.ClearHistory()
}

// RemoveHistory 移除单条搜索历史
func (s *SearchService) RemoveHistory(query string) error {
	return s.repo.RemoveHistory(query)
}

// OpenFile 打开文件
func (s *SearchService) OpenFile(path string) error {
	volumeSerial := s.lookupVolumeSerial(path)
	err := openFile(path, volumeSerial)
	// 只有成功打开才是热度强信号；volumeSerial 复用上面的查询结果，不额外读库
	if err == nil && s.heat != nil {
		s.heat.RecordOpen(path, volumeSerial)
	}
	return err
}

// recordExposure 记录搜索结果曝光（仅内存累加；未启用热度时零开销）
func (s *SearchService) recordExposure(files []model.FileInfo) {
	if s.heat == nil || len(files) == 0 {
		return
	}
	topN := s.config.GetHeatConfig().ExposureTopN
	if topN <= 0 {
		topN = 5
	}
	if topN > len(files) {
		topN = len(files)
	}
	paths := make([]string, 0, topN)
	for _, f := range files[:topN] {
		if f.Path != "" {
			paths = append(paths, f.Path)
		}
	}
	if len(paths) > 0 {
		s.heat.RecordExposure(paths)
	}
}

// OpenFolder 打开文件夹
func (s *SearchService) OpenFolder(path string) error {
	return openFolder(path, s.lookupVolumeSerial(path))
}

// OpenURL 用系统默认浏览器打开网址（聚合搜索中 url 类型结果的统一激活动作）。
// 走 ShellExecuteW（与打开文件同链路），不弹 CMD 黑框；裸域名自动补 https://，
// 避免 ShellExecute 把 "taobao.com" 误判为本地文件路径。
func (s *SearchService) OpenURL(rawURL string) error {
	target, err := utils.NormalizeHTTPURL(rawURL)
	if err != nil {
		return err
	}
	return ShellExecute(0, "open", target, "", "", 1)
}

// ActivateSearchItem 聚合搜索结果的统一激活动作（前端点击任一条目均走此入口）：
//   - open_url：系统默认浏览器打开（主程序内完成，无需插件运行）
//   - open_file：系统默认程序打开本地文件
//   - open_note：唤起对应应用型插件并定位条目（插件未运行则冷启动，人工操作永远可重试）
func (s *SearchService) ActivateSearchItem(item model.SearchItem) error {
	payload := strings.TrimSpace(item.Payload)
	if payload == "" {
		return fmt.Errorf("条目标识为空")
	}
	switch item.Action {
	case model.ItemActionOpenURL:
		return s.OpenURL(payload)
	case model.ItemActionOpenFile:
		return s.OpenFile(payload)
	case model.ItemActionOpenNote:
		if s.pluginManager == nil {
			return fmt.Errorf("插件管理器未就绪，无法打开笔记")
		}
		provider := strings.TrimSpace(item.Provider)
		if provider == "" {
			provider = "notes"
		}
		return s.pluginManager.ActivateAppItem(provider, string(model.ItemTypeNote), payload)
	default:
		return fmt.Errorf("不支持的结果动作: %s", item.Action)
	}
}

// lookupVolumeSerial 查文件的原始卷序列号（来自索引记录）。
// 前端/AI 传入的路径可能是索引时的旧盘符，只有拿到记录里的原始卷序列号，
// 才能在盘符变化后定位到该卷的当前盘符、把路径重映射正确。
func (s *SearchService) lookupVolumeSerial(path string) string {
	if s.repo == nil || path == "" {
		return ""
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = path
	}

	paths := []string{absPath}
	if absPath != path {
		paths = append(paths, path)
	}
	records := s.repo.GetMany(paths)
	for _, p := range paths {
		if rec, ok := records[p]; ok && rec != nil && rec.VolumeSerial != "" {
			return rec.VolumeSerial
		}
	}
	return ""
}

// CopyPath 返回路径字符串供前端复制
func (s *SearchService) CopyPath(path string) (string, error) {
	return path, nil
}

// GetFileName 返回文件名供前端复制
func (s *SearchService) CopyFileName(path string) (string, error) {
	fileName := utils.GetFileName(path)
	return fileName, nil
}

// GetFileCount 获取已索引的文件总数
func (s *SearchService) GetFileCount() (int, error) {
	return s.repo.GetFileCount()
}

// InvalidateFileCount 标记文件计数缓存失效
func (s *SearchService) InvalidateFileCount() {
	s.repo.InvalidateFileCount()
}

// IterateAllFiles 遍历所有已索引文件
func (s *SearchService) IterateAllFiles(callback func(path string, name string) error) error {
	// N-5：遍历必须有界——无界 ctx 下应用退出时遍历仍跑、关闭卡滞。
	// 取 5min 宽松上限而非 30s：86 万+ 索引的全量遍历正常耗时可超 30s，误杀会中断合法批量流程
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	return s.repo.IterateAll(ctx, func(fi model.FileInfo) error {
		return callback(fi.Path, fi.Name)
	})
}

// IterateAllFileInfo 遍历所有已索引文件（携带完整 FileInfo，含 Size/IsDirectory）。
// 供插件管理器注入 SetFileInfoIterator：ParentRPC.GetVectorData 主进程侧
// 免 Stat 可索引前置过滤依赖 Size 字段，避免向子进程全量传输 86 万+ 路径。
func (s *SearchService) IterateAllFileInfo(callback func(fi model.FileInfo) error) error {
	// N-5：同 IterateAllFiles——有界遍历（5min 宽松上限），防退出卡滞且不误杀大批量拉取
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	return s.repo.IterateAll(ctx, callback)
}

// IsIndexedFile 判断路径是否被主程序索引收录（底层 GetMany 过滤幽灵与墓碑记录）。
// 供 AI read_file 授权通道使用：用户将文件/目录加入主程序索引即视为授权检索，
// 与搜索链路 readFileContent 预览的既有放行语义对齐（能被搜到的文件 AI 可读全文）。
func (s *SearchService) IsIndexedFile(path string) bool {
	if s == nil || s.repo == nil || path == "" {
		return false
	}
	records := s.repo.GetMany([]string{path})
	_, ok := records[path]
	return ok
}

// GetFilesByPaths 按路径批量回查已索引文件信息（f4 AI 参考文件反向注入使用）。
// 幽灵/墓碑路径自动跳过；保持输入顺序（refs 的相关性顺序）。
func (s *SearchService) GetFilesByPaths(paths []string) []model.FileInfo {
	if s == nil || s.repo == nil || len(paths) == 0 {
		return nil
	}
	files, err := s.repo.GetFilesByPaths(context.Background(), paths)
	if err != nil {
		s.logger.Warnf("[Search] GetFilesByPaths failed: %v", err)
		return nil
	}
	return files
}

// ShellExecute 调用 Windows ShellExecuteW 打开文件或文件夹
func ShellExecute(hwnd uintptr, operation, file, parameters, directory string, showCmd int) error {
	shell32 := syscall.NewLazyDLL("shell32.dll")
	procShellExecute := shell32.NewProc("ShellExecuteW")

	ret, _, _ := procShellExecute.Call(
		uintptr(hwnd),
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(operation))),
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(file))),
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(parameters))),
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(directory))),
		uintptr(showCmd),
	)

	if ret <= 32 {
		return errors.NewFileAccessError(nil)
	}
	return nil
}

// openFile 打开文件
// volumeSerial 为该文件原始的卷序列号（来自索引记录），用于盘符变化时重映射；
// 直接对旧路径取当前卷序列号是错的（拿到的是旧盘符现在的卷，而非文件所在卷）。
func openFile(path string, volumeSerial string) error {
	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = path
	}

	if _, statErr := os.Stat(absPath); statErr != nil {
		if volumeSerial == "" {
			return fmt.Errorf("文件不存在: %s", absPath)
		}
		newPath := utils.FindCurrentPath(absPath, volumeSerial, utils.GetVolumeToDriveMap())
		if newPath == absPath {
			return fmt.Errorf("文件不存在或所在磁盘未连接: %s", absPath)
		}
		absPath = newPath
	}

	return ShellExecute(0, "open", absPath, "", "", 1)
}

// openFolder 打开文件夹并选中文件
func openFolder(path string, volumeSerial string) error {
	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = path
	}

	if _, statErr := os.Stat(absPath); statErr != nil {
		if volumeSerial == "" {
			return fmt.Errorf("文件不存在: %s", absPath)
		}
		newPath := utils.FindCurrentPath(absPath, volumeSerial, utils.GetVolumeToDriveMap())
		if newPath == absPath {
			return fmt.Errorf("文件不存在或所在磁盘未连接: %s", absPath)
		}
		absPath = newPath
	}

	parentDir := filepath.Dir(absPath)
	explorerPath := "explorer.exe"
	selectArg := "/select," + absPath

	return ShellExecute(0, "open", explorerPath, selectArg, parentDir, 1)
}

// IsIndexBuilding 返回搜索前缀索引是否正在构建中
func (s *SearchService) IsIndexBuilding() bool {
	if s.ftsBuilder == nil {
		return false
	}
	return s.ftsBuilder.IsBuilding()
}

// CancelBuildIndex 取消搜索前缀索引构建
func (s *SearchService) CancelBuildIndex() {
	if s.ftsBuilder != nil {
		s.ftsBuilder.Cancel()
	}
}

// BuildIndexAsync 异步构建搜索前缀索引（仅用于加速关键词搜索，不阻塞普通搜索）
func (s *SearchService) BuildIndexAsync() {
	if s.ftsBuilder != nil {
		// 向量优先：向量插件重建中时 FTS 构建每批让路（详见 isVectorRebuilding）
		s.ftsBuilder.SetVectorBusyCheck(s.isVectorRebuilding)
		s.ftsBuilder.BuildAsync()
	}
}

// BuildIndexIncremental 全量索引完成后补建 FTS（修复"索引有、FTS 无"的会话内缺口）。
// FTSBuilder 一次性构建语义导致同会话内新索引的文件进不了 FTS5，只能等下次启动
// 30s 后的 Reconcile 巡检 backfill；这里重置完成标记再按状态位增量补写（通常秒级）。
func (s *SearchService) BuildIndexIncremental() {
	if s.ftsBuilder == nil {
		return
	}
	s.ftsBuilder.ResetBuilt()
	s.BuildIndexAsync()
}

// isVectorRebuilding 向量插件是否处于重算力阶段（引擎初始化/重建/合并）。
// 判定口径与 health_server.go / hook_embedding.go 的 busy 一致；
// FTS 构建检测到后周期性让出 CPU，避免挤占 ONNX 推理。
func (s *SearchService) isVectorRebuilding() bool {
	if s.pluginManager == nil {
		return false
	}
	entry, err := s.pluginManager.GetPlugin(plugin.PluginIDVector)
	if err != nil || entry == nil {
		return false
	}
	vp, ok := entry.Plugin.(interface {
		GetVectorStatusDetail() plugin.VectorStatusDetail
	})
	if !ok {
		return false
	}
	switch vp.GetVectorStatusDetail().Status {
	case "initializing", "building", "merging":
		return true
	}
	return false
}
