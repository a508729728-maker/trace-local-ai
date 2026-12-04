package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
	"github.com/a508729728-maker/trace-local-ai/internal/file_source"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/repository"
	"github.com/a508729728-maker/trace-local-ai/internal/search"
	"github.com/a508729728-maker/trace-local-ai/internal/sysload"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

const (
	defaultBatchSize = 500
)

var recordPool = sync.Pool{
	New: func() interface{} {
		return make([]model.FileIndexRecord, 0, defaultBatchSize)
	},
}

// normalizeIndexTimeout 归一化索引超时（秒），阻断渲染层传入异常值：
//   - 0 表示前端未传参，沿用既有默认值 3600；
//   - 负数收敛到最小 1 秒，避免 WithTimeout 立即取消；
//   - 超过 3600 收敛到上限，避免单个任务长期占用。
func normalizeIndexTimeout(seconds int) int {
	const (
		defaultTimeout = 3600
		maxTimeout     = 3600
	)
	if seconds == 0 {
		return defaultTimeout
	}
	if seconds < 1 {
		return 1
	}
	if seconds > maxTimeout {
		return maxTimeout
	}
	return seconds
}

type IndexService struct {
	repo            *repository.IndexRepo
	searchRepo      *repository.SearchRepo
	config          *ConfigService
	logger          *utils.Logger
	fileIDCounter   uint32
	resourceMonitor *utils.ResourceMonitor
	resourceManager *utils.ResourceManager
	// resourceGovernor 全局资源调度中心（内核注入）：红线暂停时让路，其余档位按节奏限速
	resourceGovernor *sysload.Governor
	// checkpointMu 串行化断点读-改-写（多 worker 并发落盘回调，防 map 更新丢失）
	checkpointMu     sync.Mutex
	indexingMu       sync.Mutex    // 保护索引状态
	indexingDone     chan struct{} // 索引完成信号
	isIndexing       bool          // P0-2：是否正在构建索引（入口互斥，防并发双写）
	reservedIndexing bool          // ForceRebuild 预占槽位：先抢锁再清库，ExecuteIndex 消费后复位
	cancelFunc       context.CancelFunc
	cancelMu         sync.Mutex

	// ===== 执行系统组件 =====
	fileScanner file_source.FileScanner

	// 2-9: 索引数据变化后清理搜索缓存的钩子（由内核注入）
	cacheInvalidator func()

	// FTS5 全文索引（由内核注入）：文件删除时同步删除 FTS 记录，保持 records 统计与实际文件一致
	ftsIndex *search.FTSIndex

	// ===== GetIndexStatusSnapshot 聚合依赖（审计 §6.1：状态快照自 app 绑定层下沉） =====
	ss SearchServicePort // 文件计数 / FTS 构建状态（构造注入，晚于 searchService 构造）
	pm plugin.QueryPort  // vector 插件状态查询（pluginManager 晚于服务层构造，SetPluginManager 后置注入）

	// generation 索引代次（全量重建推进，增量写入快照校验），与 Watcher 共享同一实例
	generation *repository.IndexGeneration
}

// Generation 返回索引代次计数器（供 Watcher 注入 MetadataWriter 做陈旧写入丢弃）。
func (is *IndexService) Generation() *repository.IndexGeneration {
	return is.generation
}

// SetFTSIndex 注入 FTS5 全文索引（删除文件时同步清理 FTS 记录）
func (is *IndexService) SetFTSIndex(idx *search.FTSIndex) {
	is.ftsIndex = idx
}

func NewIndexService(repo *repository.IndexRepo, searchRepo *repository.SearchRepo, config *ConfigService, logger *utils.Logger, ss SearchServicePort) *IndexService {
	resourceManager := utils.NewResourceManager(logger)
	is := &IndexService{
		repo:            repo,
		searchRepo:      searchRepo,
		config:          config,
		logger:          logger,
		fileIDCounter:   0,
		resourceMonitor: utils.NewResourceMonitor(logger, 2*time.Second),
		resourceManager: resourceManager,
		indexingDone:    make(chan struct{}),

		fileScanner: file_source.NewFSScanner(),
		ss:          ss,
		generation:  repository.NewIndexGeneration(),
	}
	return is
}

// SetPluginManager 注入插件管理器（GetIndexStatusSnapshot 查 vector 插件状态；
// pluginManager 晚于服务层构造，由 kernel.initPluginManager 后置注入）
func (is *IndexService) SetPluginManager(pm plugin.QueryPort) {
	is.pm = pm
}

// SetResourceGovernor 注入全局资源调度中心（内核在初始化完成后注入）。
// 注入后索引任务按全局档位让路：红线暂停取新任务，其余档位按节奏限速。
func (is *IndexService) SetResourceGovernor(g *sysload.Governor) {
	is.resourceGovernor = g
}

// IndexRuntimeFlags 组合根提供的运行时标记：业务层无法自取的 kernel 态
// （初始扫描进度由 kernel 维护、推送快照数由 NavSiteStore 持有）
type IndexRuntimeFlags struct {
	IsInitialScanning bool // kernel 初始扫描进行中
	IsInitialScanDone bool // kernel 初始扫描已完成
	PushedSites       int  // 用户手动推送的网址导航快照数
}

// GetIndexStatusSnapshot 聚合索引状态快照（供前端轮询；自 app 绑定层 GetIndexStatus 下沉，审计 §6.1）。
// kernel 态经 flags 传入；vector 插件状态经 pm 现场查询（v1.1：优先 GetVectorStatusDetail，
// fallback 旧 5 元组），pm 未注入或插件未注册时向量字段按 idle 降级。
func (is *IndexService) GetIndexStatusSnapshot(flags IndexRuntimeFlags) (*model.IndexStatus, error) {
	totalFiles := 0
	if is.ss != nil {
		if n, err := is.ss.GetFileCount(); err == nil {
			totalFiles = n
		}
	}

	isIndexing := is.IsIndexing()
	isSearchIndexBuilding := is.ss != nil && is.ss.IsIndexBuilding()

	rebuildStatus := "idle"
	progress := 100

	if flags.IsInitialScanning {
		rebuildStatus = "rebuilding"
		progress = 0
	} else if isIndexing {
		rebuildStatus = "rebuilding"
		progress = 0
	} else if isSearchIndexBuilding && totalFiles > 0 {
		rebuildStatus = "loading"
		progress = 50
	} else if !flags.IsInitialScanDone && totalFiles == 0 {
		rebuildStatus = "initializing"
		progress = 0
	}

	// 查询向量插件状态（v1.1：优先消费 GetVectorStatusDetail，fallback 到旧 5 元组）
	vectorStatus := "idle"
	vectorCount := 0
	vectorTextCount := 0
	vectorImageCount := 0
	vectorMediaCount := 0
	vectorTotal := 0
	vectorPhase := ""
	vectorStatusError := ""
	var vectorDetail plugin.VectorStatusDetail
	hasVectorDetail := false
	if pm := is.pm; pm != nil {
		if entry, err := pm.GetPlugin(plugin.PluginIDVector); err == nil && entry != nil {
			if vp, ok := entry.Plugin.(interface {
				GetVectorStatusDetail() plugin.VectorStatusDetail
			}); ok {
				vectorDetail = vp.GetVectorStatusDetail()
				hasVectorDetail = true
				vectorStatus = vectorDetail.Status
				vectorTotal = vectorDetail.Total
				vectorPhase = vectorDetail.Phase
				vectorStatusError = vectorDetail.Error
				// VectorCount 为全部向量条目（文本 + 图片 + 音视频切片）；
				// 旧版插件未下发分项字段时退化为文本文件级计数（保持历史行为）。
				vectorCount = vectorDetail.AllCount
				vectorTextCount = vectorDetail.TextCount
				vectorImageCount = vectorDetail.ImageCount
				vectorMediaCount = vectorDetail.MultimodalCount
				if vectorTextCount == 0 {
					vectorTextCount = vectorDetail.Count
				}
				if vectorCount == 0 {
					vectorCount = vectorTextCount
				}
			} else if vp, ok := entry.Plugin.(interface {
				GetVectorStatus() (string, int, int, string, string)
			}); ok {
				vectorStatus, vectorCount, vectorTotal, vectorPhase, vectorStatusError = vp.GetVectorStatus()
				vectorTextCount = vectorCount
			}
		}
	}

	status := &model.IndexStatus{
		IsBuilt:              totalFiles > 0,
		TotalFiles:           totalFiles,
		RebuildStatus:        rebuildStatus,
		LastRebuildTime:      "",
		Progress:             progress,
		CurrentFile:          "",
		ErrorMessage:         "",
		Version:              1,
		MinCompatibleVersion: 1,
		VectorStatus:         vectorStatus,
		VectorCount:          vectorCount,
		VectorTextCount:      vectorTextCount,
		VectorImageCount:     vectorImageCount,
		VectorMediaCount:     vectorMediaCount,
		VectorTotal:          vectorTotal,
		VectorPhase:          vectorPhase,
		VectorStatusError:    vectorStatusError,
	}
	// 用户手动推送的网址导航快照：独立于文件索引，前端据此在文件索引为空时仍允许搜索
	status.PushedSites = flags.PushedSites
	if hasVectorDetail {
		status.VectorBatchNo = vectorDetail.BatchNo
		status.VectorTotalBatches = vectorDetail.TotalBatches
		status.VectorRemainingFiles = vectorDetail.RemainingFiles
		status.VectorSpeedPerMin = vectorDetail.SpeedPerMin
		status.VectorEtaSeconds = vectorDetail.EtaSeconds
		status.VectorBasicReady = vectorDetail.BasicReady
		status.VectorBasicReadyAt = vectorDetail.BasicReadyAt
		status.VectorStartedAtMs = vectorDetail.StartedAtMs
	}
	return status, nil
}

// WaitForCompletion 等待索引完成（用于优雅关闭）。
// 只有确实在构建时才等待：indexingDone 在构造时是未关闭的通道，
// 若进程内从未跑过全量构建（例如只做了增量入库），这里会一直阻塞到外层超时，
// 退出时白白多等 8 秒并打出「Index shutdown timeout」的误导性告警。
func (is *IndexService) WaitForCompletion() {
	is.indexingMu.Lock()
	if !is.isIndexing {
		is.indexingMu.Unlock()
		is.logger.Info("No indexing in progress, proceeding with shutdown")
		return
	}
	done := is.indexingDone
	is.indexingMu.Unlock()

	select {
	case <-done:
		is.logger.Info("Indexing completed, proceeding with shutdown")
	case <-time.After(30 * time.Minute):
		is.logger.Warn("Indexing timeout, forcing shutdown")
	}
}

// WaitForShutdown 退出等待（finish-or-checkpoint 策略）：索引进行中且有真实进度则
// 延长等待，让在跑的批次落盘、断点保存；长时间无推进或到达总上限才请求取消
// （断点安全收尾），取消后再给一个停滞宽限窗口。返回是否在时限内自然完成。
//   - maxWait：总等待上限（如 3 分钟），到达后请求取消避免退出被长任务拖死；
//   - stallAfter：连续无进度时长（如 15 秒），超过视为停滞并请求取消。
func (is *IndexService) WaitForShutdown(maxWait, stallAfter time.Duration) bool {
	is.indexingMu.Lock()
	if !is.isIndexing {
		is.indexingMu.Unlock()
		is.logger.Info("[Shutdown] No indexing in progress, proceeding immediately")
		return true
	}
	done := is.indexingDone
	is.indexingMu.Unlock()

	deadline := time.Now().Add(maxWait)
	lastProgress := time.Now()
	lastFiles := is.currentFilesProcessed()
	cancelRequested := false

	// 轮询间隔自适应：生产 15s 停滞阈值 → 1s 轮询；测试小阈值 → 快速轮询
	poll := stallAfter / 3
	if poll > time.Second {
		poll = time.Second
	}
	if poll < 50*time.Millisecond {
		poll = 50 * time.Millisecond
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()

	for {
		select {
		case <-done:
			is.logger.Info("[Shutdown] Indexing completed gracefully within shutdown window")
			return true
		case <-ticker.C:
			if cur := is.currentFilesProcessed(); cur > lastFiles {
				lastFiles = cur
				lastProgress = time.Now()
			}
			stalled := time.Since(lastProgress) >= stallAfter
			expired := time.Now().After(deadline)

			if !cancelRequested && (stalled || expired) {
				reason := "stalled (no progress)"
				if expired {
					reason = "deadline reached"
				}
				is.logger.Warnf("[Shutdown] Indexing %s, requesting checkpoint-safe cancel", reason)
				_ = is.Cancel()
				cancelRequested = true
				// 取消后重置停滞计时：给优雅收尾（当前批次落盘+断点保存）留出宽限窗口
				lastProgress = time.Now()
				continue
			}
			if cancelRequested && time.Since(lastProgress) >= stallAfter {
				is.logger.Warn("[Shutdown] Graceful cancel did not finish within grace window, forcing close (checkpoint preserved)")
				return false
			}
		}
	}
}

// currentFilesProcessed 当前累计已处理文件数（资源监控未就绪时返回 0）。
func (is *IndexService) currentFilesProcessed() int64 {
	if is.resourceMonitor == nil {
		return 0
	}
	return is.resourceMonitor.GetFilesProcessed()
}

func (is *IndexService) GetResourceMonitor() *utils.ResourceMonitor {
	return is.resourceMonitor
}

// throttleGate 索引任务的全局资源让路裁决（每 N 个文件调用一次）：
//   - WaitIfPaused：磁盘/电量红线或手动暂停属硬保护，任何任务（含前台）都必须遵守；
//   - Throttle：节奏让路仅对后台任务生效——前台任务（用户主动触发并等待结果）
//     本身就是"被让路的对象"，跳过休眠，避免首次索引被节流拖成 50 文件/秒。
//
// 返回 error 表示应中止当前任务（ctx 结束、调度中心停止或处于暂停态）。
func throttleGate(gov *sysload.Governor, foreground bool, ctx context.Context) error {
	if gov == nil {
		return nil
	}
	if !gov.WaitIfPaused(ctx) {
		return ctx.Err()
	}
	if !foreground && !gov.Throttle(ctx) {
		return ctx.Err()
	}
	return nil
}

// ReserveIndexing 预占索引互斥槽位。
// ForceRebuild 用它实现「先抢锁、后清库」：抢占失败直接返回，绝不改动已有数据。
// 占用成功后必须调用 ExecuteIndex（内部消费该槽位）；若中途放弃，调用 CancelReservedIndexing 释放。
func (is *IndexService) ReserveIndexing() bool {
	is.indexingMu.Lock()
	defer is.indexingMu.Unlock()
	if is.isIndexing {
		return false
	}
	is.isIndexing = true
	is.reservedIndexing = true
	is.indexingDone = make(chan struct{})
	return true
}

// CancelReservedIndexing 释放尚未被 ExecuteIndex 消费的预占槽位（失败兜底，幂等）。
func (is *IndexService) CancelReservedIndexing() {
	is.indexingMu.Lock()
	defer is.indexingMu.Unlock()
	if !is.reservedIndexing {
		return
	}
	is.reservedIndexing = false
	if !is.isIndexing {
		return
	}
	is.isIndexing = false
	select {
	case <-is.indexingDone:
	default:
		close(is.indexingDone)
	}
}

func (is *IndexService) ExecuteIndex(req *model.IndexRequest) (*model.IndexResult, error) {

	// P0-2：入口互斥——索引构建中重复触发直接返回「正在构建」，避免并发双写
	is.indexingMu.Lock()
	if is.reservedIndexing {
		// ForceRebuild 已在清库前预占槽位，此处直接消费，不再重复抢锁
		is.reservedIndexing = false
	} else if is.isIndexing {
		is.indexingMu.Unlock()
		is.logger.Warn("[ExecuteIndex] Indexing already in progress, rejecting duplicate request")
		return nil, fmt.Errorf("索引正在构建中，请稍后再试")
	} else {
		is.isIndexing = true
		// 重置索引完成信号
		is.indexingDone = make(chan struct{})
	}
	is.indexingMu.Unlock()

	// 代次推进：全量重建开始即递增。此前已快照旧代次的增量写入任务
	// 在落盘前会被判定为陈旧并丢弃，避免其覆盖重建/删除结果（幽灵文件复活）。
	gen := is.generation.Bump()
	is.logger.Infof("[ExecuteIndex] Index generation bumped to %d", gen)

	result := &model.IndexResult{
		Success:       true,
		IndexedFiles:  0,
		IndexedDrives: 0,
		FailedDrives:  []string{},
	}

	atomic.StoreUint32(&is.fileIDCounter, 0)

	var indexedCount atomic.Int64

	// panic捕获：记录崩溃时的资源快照和堆栈信息
	// 统一在一个 defer 中处理：先 SetIndexingStatus(false)，再 Stop 资源管理器
	// 必须保证 SetIndexingStatus(false) 在 resourceManager.Stop() 之前执行
	// 否则 Stop() 检测到 isIndexing=true 会阻塞等待，而 SetIndexingStatus(false) 无法执行，导致同协程死锁
	defer func() {
		if r := recover(); r != nil {
			is.logger.Errorf("Indexing panicked: %v", r)

			snapshot := is.resourceMonitor.GetLastSnapshot()
			if snapshot != nil {
				is.logger.Errorf("Resource snapshot at panic: Goroutines=%d, Alloc=%.1fMB, Sys=%.1fMB, HeapObjects=%d, GC=%d",
					snapshot.NumGoroutines, snapshot.AllocMB, snapshot.SysMB, snapshot.HeapObjects, snapshot.GCCount)
			}

			policy := is.resourceManager.GetPolicy()
			if policy != nil {
				is.logger.Errorf("Resource policy at panic: MaxWorkers=%d, CurrentWorkers=%d, BatchSize=%d, MemoryLimit=%dMB",
					policy.MaxWorkers, policy.CurrentWorkers, policy.BatchSize, policy.MemoryLimitMB)
			}

			result.Success = false
			result.ErrorMessage = "Indexing panicked: internal error"
		}
		is.resourceManager.SetIndexingStatus(false)
		is.logger.Info("[ExecuteIndex] SetIndexingStatus(false) called in defer")
		// 断点只在完整跑完时清除；失败/panic/ctx 取消一律保留——重启续扫按断点位置继续
		if result.Success {
			is.clearCheckpoint()
		}
		is.indexingMu.Lock()
		select {
		case <-is.indexingDone:
		default:
			close(is.indexingDone)
		}
		is.isIndexing = false
		is.indexingMu.Unlock()

		is.resourceMonitor.Stop()
		is.resourceManager.Stop()
	}()

	is.resourceManager.SetIndexingStatus(true)
	is.logger.Debug("[ExecuteIndex] SetIndexingStatus(true) called")

	is.resourceMonitor.Start()
	is.resourceManager.Start()

	workerCount := is.resourceManager.GetCurrentWorkers()
	is.logger.Debugf("Using dynamic worker count: %d", workerCount)

	var strategy IndexStrategy
	if req.Strategy == "parallel" {
		strategy = NewParallelIndexStrategy(workerCount, is.repo, is.logger)
	} else {
		strategy = NewRecursiveIndexStrategy(is.repo, is.logger)
	}

	is.logger.Debug("Starting file indexing with strategy: " + strategy.GetName())

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(normalizeIndexTimeout(req.Timeout))*time.Second)
	defer cancel()

	is.cancelMu.Lock()
	is.cancelFunc = cancel
	is.cancelMu.Unlock()

	batchSize := is.resourceManager.GetCurrentBatchSize()
	if batchSize <= 0 {
		batchSize = defaultBatchSize
	}

	// parallel 策略已在 worker 内部处理 batch 写入，这里只做统计
	onRecord := func(record model.FileIndexRecord) error {
		count := indexedCount.Add(1)
		is.resourceMonitor.IncrementFilesProcessed(1)

		// 全局资源调度：每 20 个文件让路一次，避免逐文件休眠把索引拖成龟速。
		if count%20 == 0 {
			if err := throttleGate(is.resourceGovernor, req.Foreground, ctx); err != nil {
				return err
			}
		}

		return nil
	}

	progressCallback := func(processed, total int) {
		if total > 0 {
			percent := float64(processed) / float64(total) * 100
			is.logger.Debugf("Indexing progress: %d/%d (%.1f%%)", processed, total, percent)
		}
	}

	opts := StreamOptions{
		OnFlushed: func(lastPath string) {
			// 断点与落盘边界严格对齐：只在 batch 成功写入后推进（onRecord 时机不对齐，
			// 未落盘的内存 batch 残留会位于断点之前的 WalkDir 序区间，续扫造成漏索引）
			is.saveCheckpoint(lastPath, int(indexedCount.Load()))
		},
		ResumeDrives: req.Resume,
	}
	strategyResult, err := strategy.ExecuteStream(ctx, req.Scope, req.Path, onRecord, progressCallback, opts)
	if err != nil {
		is.logger.Errorf("File traversal failed: %v", err)
		result.Success = false // defer 依据 result.Success 决定是否清断点，失败必须保留
		return &model.IndexResult{
			Success:      false,
			ErrorMessage: pkgerrors.ErrorMessage(pkgerrors.ErrRebuildIndexFail),
		}, pkgerrors.WrapWithCode(err, pkgerrors.ErrRebuildIndexFail)
	}

	result.IndexedDrives = strategyResult.IndexedDrives
	result.FailedDrives = strategyResult.FailedDrives
	result.IndexedFiles = int(indexedCount.Load())

	is.logger.Infof("本地索引完成：共索引 %d 个文件", result.IndexedFiles)
	is.searchRepo.InvalidateFileCount()
	is.invalidateSearchCache() // 2-9: 索引数据变化，清空搜索缓存

	// FTS 补齐：本次扫描写入的文件 FTSIndexed=false，而 FTSBuilder 是一次性构建，
	// 不重置则同会话内新文件关键词搜不到（只能等下次启动巡检 backfill）。
	// 放这里可覆盖自动扫描 / 手动强制重建 / 迁移重建三条入口。
	if is.ss != nil {
		is.ss.BuildIndexIncremental()
	}

	runtime.GC()

	is.logger.Debug("Indexing completed successfully")
	return result, nil
}

func (is *IndexService) flushBatch(batch []model.FileIndexRecord) error {
	if len(batch) == 0 {
		return nil
	}

	is.logger.Debugf("Flushing batch of %d files", len(batch))

	if err := is.repo.BatchInsert(batch); err != nil {
		is.logger.Errorf("Failed to batch insert files: %v", err)
		return err
	}

	return nil
}

func (is *IndexService) AutoRebuildIndex() error {
	hasData, err := is.repo.HasAnyData()
	if err != nil {
		return err
	}
	if hasData {
		// first_run 仍为 true = 首次自动扫描从未正常走完（中断残留数据），
		// 此时应续扫补齐而非跳过（key=盘符+路径，Set 覆盖语义，重复入库幂等无副作用）。
		// 正常场景（first_run=false）维持"已有索引即跳过"的既有语义。
		if !is.config.GetBool("first_run", true) {
			is.logger.Debug("Index already exists, skipping auto rebuild")
			return nil
		}
		is.logger.Info("检测到上次索引未完成，正在继续补齐...")
	}

	is.logger.Info("未发现本地索引，开始首次自动索引...")

	req := &model.IndexRequest{
		Scope:      "all",
		Strategy:   "parallel",
		Timeout:    3600,
		Foreground: true, // 首次自动索引发生在用户盯着进度等待时，属前台任务，不节奏节流
	}

	// 中断续扫：有残留数据时按盘级断点继续（断点=各盘最后确认落盘的文件路径），
	// 命中盘从断点父目录续扫，未命中盘从根全量；全新扫描（无断点）Resume 为空走原路径。
	if hasData {
		if resume := is.loadCheckpoints(); len(resume) > 0 {
			req.Resume = resume
			is.logger.Infof("检测到 %d 个盘存在索引断点，将从中断位置续扫", len(resume))
		}
	}

	result, err := is.ExecuteIndex(req)
	if err != nil {
		return err
	}

	if result.Success {
		is.logger.Infof("自动索引完成：共索引 %d 个文件", result.IndexedFiles)
	} else {
		is.logger.Errorf("自动索引失败：%s", result.ErrorMessage)
		return fmt.Errorf("%s", result.ErrorMessage)
	}

	return nil
}

func (is *IndexService) HasIndexedData() (bool, error) {
	return is.repo.HasAnyData()
}

// IncrementalFTSUpdate 增量文件接入 FTS5 全文索引（watcher 事件路径，P1-5）。
// Pebble 主存储已由 MetadataWriter 写入，此处仅同步 FTS5 并置索引位，避免双写。
// 原 UpdateIndex（FileIndexer.UpdateFile + FTS5 + 缓存清理）无调用方，
// 由本方法 + MetadataWriter 缓存失效回调（SearchService.InvalidateSearchCacheByPath）重写替代（A-1-3）。
func (is *IndexService) IncrementalFTSUpdate(path string) error {
	if is.ftsIndex == nil {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() == 0 {
		return nil
	}
	name := filepath.Base(path)
	ext := strings.ToLower(filepath.Ext(path))
	// 与 FTSBuilder 保持一致：文件名附加中文分词增强 name 列
	indexName := name
	if tokenized := search.TokenizeChinese(name); tokenized != "" {
		indexName = name + " " + tokenized
	}
	if err := is.ftsIndex.IndexFile(path, indexName, path, ext); err != nil {
		is.logger.Warnf("[IndexService] IncrementalFTSUpdate failed for %s: %v", path, err)
		return err
	}
	// FTS 写入成功，置状态位，巡检无需再补
	if err := is.repo.BatchMarkFTSIndexed([]string{path}); err != nil {
		is.logger.Warnf("[IndexService] Failed to mark FTSIndexed for %s: %v", path, err)
	}
	return nil
}

// SetExtractStatus 回写文件正文提取状态（ok/filename_only/encrypted/parse_failed）。
// 来源：vector.sync 响应（插件侧提取结果）；记录不存在（未入库/墓碑）时静默跳过。
func (is *IndexService) SetExtractStatus(path, status string) {
	if path == "" || status == "" || is.repo == nil {
		return
	}
	rec, err := is.repo.Get(path)
	if err != nil || rec == nil || rec.ExtractStatus == status {
		return
	}
	rec.ExtractStatus = status
	if err := is.repo.Update(rec); err != nil {
		is.logger.Warnf("[IndexService] Failed to update extract_status for %s: %v", path, err)
	}
}

// IncrementalFTSDelete 文件删除时同步清 FTS5 记录（watcher 事件路径，P1-5）。
// 墓碑已由 MetadataWriter 写入，此处仅清 FTS5，防止 FTS 表残留已删除文件导致 records 统计虚高。
// 原 RemoveFromIndex（FileIndexer.RemoveFile + FTS5 + 缓存清理）由本方法重写替代（A-1-3）。
func (is *IndexService) IncrementalFTSDelete(path string) error {
	if is.ftsIndex == nil {
		return nil
	}
	if err := is.ftsIndex.DeleteFile(path); err != nil {
		is.logger.Warnf("[IndexService] IncrementalFTSDelete failed for %s: %v", path, err)
		return err
	}
	return nil
}

func (is *IndexService) GetStatus() (bool, error) {
	hasData, err := is.repo.HasAnyData()
	if err != nil {
		return false, err
	}
	return hasData, nil
}

func (is *IndexService) Cancel() error {
	is.cancelMu.Lock()
	defer is.cancelMu.Unlock()

	if is.cancelFunc != nil {
		is.cancelFunc()
		is.cancelFunc = nil
		is.logger.Info("Indexing cancelled by user")
	}
	return nil
}

// IsIndexing 检查是否正在索引
func (is *IndexService) IsIndexing() bool {
	if is.resourceManager == nil {
		return false
	}
	return is.resourceManager.IsIndexing()
}

// ClearAllData 清空所有索引数据
func (is *IndexService) ClearAllData() {
	// 清空同样推进代次：清空前已快照旧代次的增量写入在落盘前会被丢弃，
	// 避免「清空后又被在途增量任务写回」。
	is.logger.Infof("[ClearAllData] Index generation bumped to %d", is.generation.Bump())
	if err := is.repo.DeleteAll(); err != nil {
		is.logger.Errorf("Failed to clear index data: %v", err)
	} else {
		is.logger.Info("All index data cleared")
	}
	is.searchRepo.InvalidateFileCount()
	is.invalidateSearchCache() // 2-9: 索引清空，搜索缓存失效
	is.clearCheckpoint()       // 数据已清空，断点一并作废（防脏断点误导续扫）
}

// saveCheckpoint 保存索引断点进度（盘级 map：盘符 → 该盘最后确认落盘的文件路径）。
// 只在 batch 落盘成功后被 OnFlushed 调用，断点与落盘边界严格对齐：
// 单盘 WalkDir 串行保证该盘断点之前的文件全部已入库，中断残留（未落盘 batch）
// 必然位于断点之后的 WalkDir 序区间，续扫可零遗漏覆盖。
func (is *IndexService) saveCheckpoint(currentPath string, indexedCount int) {
	if is.config == nil {
		return
	}
	key := strings.ToUpper(filepath.VolumeName(currentPath))
	is.checkpointMu.Lock()
	defer is.checkpointMu.Unlock()
	cp := is.loadCheckpoints()
	if cp == nil {
		cp = make(map[string]string)
	}
	cp[key] = currentPath
	_ = is.config.Set("index_checkpoints", cp)
}

// loadCheckpoints 读取盘级断点（无断点返回 nil）
func (is *IndexService) loadCheckpoints() map[string]string {
	if is.config == nil {
		return nil
	}
	if v, err := is.config.Get("index_checkpoints"); err == nil {
		if m, ok := v.(map[string]string); ok && len(m) > 0 {
			return m
		}
	}
	return nil
}

// clearCheckpoint 清除索引断点（索引完整跑完后调用；含旧版单路径字段的历史残留清理）
func (is *IndexService) clearCheckpoint() {
	if is.config == nil {
		return
	}
	_ = is.config.Set("index_checkpoints", map[string]string(nil))
	_ = is.config.Set("index_checkpoint_path", "")
	_ = is.config.Set("index_checkpoint_count", 0)
}

// SetCacheInvalidator 设置搜索缓存清理钩子（索引数据变化后调用，2-9）
func (is *IndexService) SetCacheInvalidator(fn func()) {
	is.cacheInvalidator = fn
}

// invalidateSearchCache 索引数据变化时通知清理搜索缓存
func (is *IndexService) invalidateSearchCache() {
	if is.cacheInvalidator != nil {
		is.cacheInvalidator()
	}
}
