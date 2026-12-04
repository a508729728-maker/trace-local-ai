package kernel

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/config"
	"github.com/a508729728-maker/trace-local-ai/internal/data"
	"github.com/a508729728-maker/trace-local-ai/internal/event"
	"github.com/a508729728-maker/trace-local-ai/internal/metrics"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/notification"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/repository"
	"github.com/a508729728-maker/trace-local-ai/internal/search"
	"github.com/a508729728-maker/trace-local-ai/internal/service"
	"github.com/a508729728-maker/trace-local-ai/internal/storage"
	"github.com/a508729728-maker/trace-local-ai/internal/sysload"
	"github.com/a508729728-maker/trace-local-ai/internal/theme"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// AppVersion 主程序版本号，需与项目根目录 VERSION 文件保持同步。
// 正式版与 VERSION 完全一致；测试版由 scripts/build-test.ps1 通过
// -ldflags "-X github.com/a508729728-maker/trace-local-ai/internal/kernel.AppVersion=vX.Y.Z-test.N" 注入预发布标识，
// 测试标识不写入源码，避免污染版本源。
var AppVersion = "v0.11.2"

// Kernel 内核管理器（智控调度中心 v2）
// 通过 EventBus 和 LifecycleManager 解耦模块间通信与生命周期管理。
// 保持所有 GetXxx() 方法向后兼容。
type Kernel struct {
	// ===== 基础设施 =====
	db      storage.DB
	logger  *utils.Logger
	dataDir string // 4-3: 数据目录（用于数据库备份管理等人为维护入口）

	// ===== 核心模块 =====
	ftsIndex *search.FTSIndex
	// 大文件流水线 P0：切片正文入库通道（插件经 EventBus 上报 → SQLite file_chunks）。
	// FTS5 未就绪时为 nil，事件订阅与 worker 均跳过。
	chunkIngest    *service.ChunkIngestService
	indexRepo      *repository.IndexRepo
	searchRepo     *repository.SearchRepo
	configRepo     *repository.ConfigRepo
	indexService   *service.IndexService
	searchService  *service.SearchService
	configService  *service.ConfigService
	watcherService *service.WatcherService
	previewService *service.PreviewService
	driveMonitor   *service.DriveMonitor
	reconcile      *service.ReconcileService
	// 冷热分离阶段一：文件热度服务（Pebble 热度表 + 热清单下发）
	heatService *service.HeatService
	// 阶梯四：文件活动台账（晨报数据源）+ 晨报/关联推荐服务（纯本地，零大模型）
	activityLedger  *service.FileActivityLedger
	briefingService *service.BriefingService
	// 网址导航手动推送快照（用户主动导出，独立于插件进程的只读索引）
	navSiteStore *service.NavSiteStore
	// 通知中心消息中心（独立 notifications.db；官方/系统/插件事件统一入口）
	notifySvc  *notification.Service
	notifyRepo *notification.Repository
	// AI 回复沉淀为知识库文档（「沉淀为 Wiki」）
	wikiSinkService *service.WikiSinkService

	// 插件业务数据权威存储（data/app.db）：ParentRPC data.push/data.ack 的唯一落库入口。
	// 初始化失败时为 nil，数据面返回 40005，文件索引/搜索不受影响。
	pluginData *data.Service
	// 插件数据主库维护入口（P4 精简版：体检 / 快照 / 回滚 / 搜索投影重建）。
	// pluginData 初始化失败时同为 nil。
	pluginDataMaintenance *data.Maintenance

	// ===== 子系统 =====
	pluginManager *plugin.Manager
	themeManager  *theme.Manager
	appConfigMgr  *config.AppConfigManager
	// governor 全局资源调度中心（主程序与所有插件共用，独立于插件进程）
	governor *sysload.Governor

	// ===== 调度中心 =====
	eventBus *event.Bus
	metrics  *metrics.Collector

	// ===== 状态 =====
	initialScanning atomic.Bool
	initialScanDone atomic.Bool
	shutdownOnce    sync.Once // 2-17: 防重复 Shutdown

	// ===== 隐私启动闸门（合规：未同意前绝不启动扫描/索引/插件）=====
	// backgroundOnce 保证隐私敏感后台初始化只执行一次（同意时直接放行 / 同意后由闸门唤醒）。
	backgroundOnce sync.Once
	// privacyGate 在用户同意时 close，阻塞等待的协程据此放行；拒绝时保持关闭。
	privacyGate     chan struct{}
	privacyGateOnce sync.Once
	// privacyDeclined 运行期拒绝标记（与配置 PrivacyDeclinedAt 同步，供无锁快路径判断）。
	privacyDeclined atomic.Bool

	// ===== 上下文 =====
	ctx      context.Context
	cancel   context.CancelFunc
	wailsCtx context.Context
}

// NewKernel 创建内核实例（智控调度中心）
func NewKernel() *Kernel {
	ctx, cancel := context.WithCancel(context.Background())
	return &Kernel{
		ctx:         ctx,
		cancel:      cancel,
		eventBus:    event.NewBus(),
		privacyGate: make(chan struct{}),
	}
}

// Initialize 初始化内核（同步初始化 + 后台启动）
//
// 隐私闸门：同步阶段只做「不触碰用户文件」的最小初始化（基础设施 / 仓储 / FTS /
// 服务对象 / 主题 / 配置 / 指标订阅）。插件管理器、Watcher、首次扫描、一致性巡检
// 全部属于隐私敏感任务，仅在用户已同意隐私政策时才启动：
//   - 已同意 → 直接启动；
//   - 未同意 → 挂起，等待 AcceptPrivacyAgreement() 放行，或 DeclinePrivacyAgreement() 进入受限模式。
func (k *Kernel) Initialize() error {
	if err := k.InitializeMinimal(); err != nil {
		return err
	}
	// 基础后台任务（配置迁移 / 通知留存）与用户文件无关，可立即执行
	go k.InitializeBackground()

	k.privacyDeclined.Store(k.configService != nil && k.configService.IsPrivacyDeclined())
	if k.IsGlobalPrivacyConsented() {
		k.logger.Info("[Privacy] consent already granted, starting privacy-sensitive background")
		k.startPrivacySensitiveBackground()
	} else {
		k.logger.Info("[Privacy] consent pending: watcher / index / plugins are suspended until consent")
		go k.awaitPrivacyConsent()
	}
	return nil
}

// awaitPrivacyConsent 等待隐私闸门放行（用户同意）或内核退出。
// 使用 channel 而非轮询：拒绝时闸门保持关闭，协程一直阻塞到 ctx 结束，零 CPU 开销。
func (k *Kernel) awaitPrivacyConsent() {
	select {
	case <-k.privacyGate:
		k.logger.Info("[Privacy] gate opened after consent, starting suspended background tasks")
		k.startPrivacySensitiveBackground()
	case <-k.ctx.Done():
		k.logger.Info("[Privacy] kernel shutting down before consent; background tasks never started")
	}
}

// InitializeMinimal 最小化初始化内核（同步，快速启动）
// 分步执行：基础设施 → 仓储 → FTS5 → 服务 → 插件 → 主题 → 配置
func (k *Kernel) InitializeMinimal() error {
	appDataRoot := utils.GetAppDataRoot()
	dataDir := utils.GetDataDirectory()
	k.dataDir = dataDir

	// ===== 第一步：基础设施（日志 + 数据库）=====
	k.initLogging(appDataRoot)
	if err := k.initDatabase(dataDir); err != nil {
		return err
	}

	// ===== 第二步：仓储 =====
	k.initRepositories()

	// ===== 第二·五步：应用待处理的备份恢复（须在打开 FTS5 / 拉起插件之前完成文件替换） =====
	k.applyPendingBackupRestore(appDataRoot, dataDir)

	// ===== 第三步：FTS5 全文搜索加速层（失败不阻塞）=====
	k.initFTS5(dataDir)

	// ===== 第四步：服务层 =====
	k.initServices()

	// ===== 第四·五步：插件业务数据权威库（data/app.db，失败不阻塞）=====
	k.initPluginData(dataDir)

	// ===== 第五步：插件管理器 =====
	k.initPluginManager(appDataRoot)

	// ===== 第六步：全局配置 =====
	k.initAppConfig(dataDir)

	// ===== 第六·五步：全局资源调度中心（主程序 + 所有插件共用）=====
	k.initResourceGovernor()

	// ===== 第七步：主题管理器 =====
	k.initThemeManager(appDataRoot)

	// ===== 第八步：指标采集（EventBus 驱动，进程内聚合） =====
	k.initMetricsSubscriptions()

	// ===== 第九步：通知中心订阅（主程序事件 → 分类分级 → 铃铛/系统通知） =====
	k.initNotificationSubscriptions()

	k.logger.Info("Kernel minimal initialization completed (v2 lifecycle)")
	return nil
}

// ====== Shutdown ======

// Shutdown 关闭内核（2-17: sync.Once 防重复执行，Wails 每次退出只触发一次）
func (k *Kernel) Shutdown() error {
	var resultErr error
	k.shutdownOnce.Do(func() {
		resultErr = k.doShutdown()
	})
	return resultErr
}

func (k *Kernel) doShutdown() error {
	if k.logger == nil {
		if k.cancel != nil {
			k.cancel()
		}
		return nil
	}
	k.logger.Info("[Shutdown] Step 1/9: Shutting down kernel (v2 lifecycle)...")

	// 通过 EventBus 通知所有监听者
	k.eventBus.Publish("kernel:shutdown:begin", nil)

	k.logger.Info("[Shutdown] Step 2/9: Cancelling root context...")
	k.cancel()

	// 全局资源调度中心先停：停止采样与占空比循环，唤醒所有等待中的任务
	if k.governor != nil {
		k.governor.Stop()
	}

	// 大文件流水线 P0：等待切片入库队列落盘（ctx 取消后 worker 会先 drain 再退出）。
	// 有界等待，避免异常情况下拖慢退出。
	if k.chunkIngest != nil {
		if !k.chunkIngest.Wait(3 * time.Second) {
			k.logger.Warn("[Shutdown] Chunk ingest drain timeout, pending chunks may be lost")
		}
	}

	if k.indexService != nil {
		// Step 3/9 取消并入 Step 8/9 的 finish-or-checkpoint 等待：退出时若索引仍在
		// 推进则给优雅收尾窗口（批次落盘+断点保存），停滞/到期才请求断点取消。
		// 历史实现在此立即 Cancel，导致在跑的建库必然中断、8s 等待形同虚设。
		k.logger.Info("[Shutdown] Step 3/9: Index cancel deferred to Step 8/9 (finish-or-checkpoint policy)")
	} else {
		k.logger.Info("[Shutdown] Step 3/9: Index service is nil, skipping")
	}

	if k.searchService != nil {
		k.logger.Info("[Shutdown] Step 4/9: Cancelling search index build...")
		k.searchService.CancelBuildIndex()
		k.logger.Info("[Shutdown] Step 4/9: Search index build cancelled")
	} else {
		k.logger.Info("[Shutdown] Step 4/9: Search service is nil, skipping")
	}

	if k.watcherService != nil {
		k.logger.Info("[Shutdown] Step 5/9: Stopping watcher service...")
		if err := k.watcherService.Stop(); err != nil {
			k.logger.Warnf("[Shutdown] Failed to stop watcher: %v", err)
		}
		k.logger.Info("[Shutdown] Step 5/9: Watcher service stopped")
	} else {
		k.logger.Info("[Shutdown] Step 5/9: Watcher service is nil, skipping")
	}

	// 2-8: 停止 U盘监控
	if k.driveMonitor != nil {
		if err := k.driveMonitor.Stop(k.ctx); err != nil {
			k.logger.Warnf("[Shutdown] Failed to stop drive monitor: %v", err)
		}
	}

	// 阶梯四：活动台账最终落盘（定时刷盘之外的最后兜底，失败仅记日志）
	if k.activityLedger != nil {
		if err := k.activityLedger.Flush(); err != nil {
			k.logger.Warnf("[Shutdown] Failed to flush activity ledger: %v", err)
		}
	}

	// 冷热分离阶段一：热度退出兜底落盘（必须在关闭数据库之前）
	if k.heatService != nil {
		k.heatService.Stop()
	}

	if k.pluginManager != nil {
		k.logger.Info("[Shutdown] Step 6/9: Shutting down plugin manager...")
		if err := k.pluginManager.Shutdown(); err != nil {
			k.logger.Warnf("[Shutdown] Failed to shutdown plugin manager: %v", err)
		}
		k.logger.Info("[Shutdown] Step 6/9: Plugin manager shutdown complete")
	} else {
		k.logger.Info("[Shutdown] Step 6/9: Plugin manager is nil, skipping")
	}

	// 等待索引操作完成（finish-or-checkpoint 策略，总上限 3 分钟）。
	// 有真实进度则延长等待让建库自然收尾；停滞/到期才请求断点取消，取消后仍有
	// 一个宽限窗口等待当前批次落盘。历史实现固定 8s 且先 Cancel，长任务必然中断。
	if k.indexService != nil {
		k.logger.Info("[Shutdown] Step 8/9: Waiting for index operations (finish-or-checkpoint, max 3m)...")
		if k.indexService.WaitForShutdown(3*time.Minute, 15*time.Second) {
			k.logger.Info("[Shutdown] Step 8/9: Index operations settled within shutdown window")
		} else {
			k.logger.Warn("[Shutdown] Step 8/9: Index shutdown timeout, forcing close (checkpoint preserved)")
		}
	} else {
		k.logger.Info("[Shutdown] Step 8/9: Index service is nil, skipping index wait")
	}

	// 插件数据权威库退出关闭（与 Pebble 独立；先关业务库，再关主库）
	if k.pluginData != nil {
		if err := k.pluginData.Close(); err != nil {
			k.logger.Warnf("[Shutdown] Failed to close plugin data db: %v", err)
		}
	}

	// 通知库与主库独立，最后关闭（通知是控制面，尽量保留到退出前）
	if k.notifyRepo != nil {
		if err := k.notifyRepo.Close(); err != nil {
			k.logger.Warnf("[Shutdown] Failed to close notifications db: %v", err)
		}
	}

	if k.db != nil {
		k.logger.Info("[Shutdown] Step 9/9: Closing database...")
		if err := k.db.Close(); err != nil {
			k.logger.Warnf("[Shutdown] Failed to close database: %v", err)
		}
		k.logger.Info("[Shutdown] Step 9/9: Database closed")
	} else {
		k.logger.Info("[Shutdown] Step 9/9: Database is nil, skipping")
	}

	// 清理 WebView2 子进程
	k.logger.Info("[Shutdown] Cleaning up WebView2 child processes...")
	if err := utils.KillChildWebView2Processes(); err != nil {
		k.logger.Warnf("[Shutdown] Failed to kill WebView2 processes: %v", err)
	} else {
		k.logger.Info("[Shutdown] WebView2 child processes cleaned up")
	}

	k.eventBus.Publish("kernel:shutdown:complete", nil)
	k.logger.Info("[Shutdown] Kernel shutdown completed (v2 lifecycle)")
	return nil
}

// ====== Getter 方法（向后兼容所有 main.go 调用方）======

// P3-7 C3（kernel 依赖注入收敛）：以下 GetXxx() 一律返回「消费侧接口类型」
// （定义于各实现包 contracts.go，见 internal/{service,plugin,theme,metrics}/contracts.go），
// 供 main.go 组合根 / internal/app 层构造注入消费；kernel 结构体内部字段保持具体类型不变。
// 接口方法集是否被具体实现满足，由 kernel/contracts.go 编译期断言兜底。

func (k *Kernel) GetIndexService() service.IndexServicePort {
	if k == nil {
		return nil
	}
	return k.indexService
}

func (k *Kernel) GetSearchService() service.SearchServicePort {
	if k == nil {
		return nil
	}
	return k.searchService
}

// SetSemanticBackfillHook 注入语义后台回填钩子（f3）：混合搜索语义结果超过宽限期
// 在后台完成时回调（query + FileInfo），供组合根（main）接线 Wails 事件推送。
// kernel 不依赖 Wails，仅转发到具体搜索服务；nil hook 等价于关闭回填。
func (k *Kernel) SetSemanticBackfillHook(hook func(query string, files []model.FileInfo)) {
	if k == nil || k.searchService == nil {
		return
	}
	k.searchService.SetSemanticBackfillHook(hook)
}

// SetKnowledgeAugmentHook 注入普通搜索的知识库结果异步回填钩子（f5）：
// 智能工坊 RAG 命中在后台完成时回调（query + 知识库条目），供组合根（main）接线 Wails 事件推送。
// kernel 不依赖 Wails，仅转发到具体搜索服务；nil hook 等价于关闭回填。
func (k *Kernel) SetKnowledgeAugmentHook(hook func(query string, items []model.SearchItem)) {
	if k == nil || k.searchService == nil {
		return
	}
	k.searchService.SetKnowledgeAugmentHook(hook)
}

// GetNavSiteStore 返回网址导航手动推送快照（只读副本，供索引状态/诊断消费）。
func (k *Kernel) GetNavSiteStore() *service.NavSiteStore {
	if k == nil {
		return nil
	}
	return k.navSiteStore
}

// GetChunkStore 返回主索引切片正文库端口（大文件流水线 P0 §3.5 检索回填）。
// FTS5 未初始化时返回 nil，消费侧据此跳过切片回填、回退到原文件解析。
func (k *Kernel) GetChunkStore() service.ChunkReader {
	if k == nil || k.ftsIndex == nil {
		return nil
	}
	return k.ftsIndex
}

// GetConfigService 配置服务端口
func (k *Kernel) GetConfigService() service.ConfigServicePort {
	if k == nil {
		return nil
	}
	return k.configService
}

// GetNotificationService 返回通知中心服务（小铃铛 + 系统通知统一入口）
func (k *Kernel) GetNotificationService() *notification.Service {
	if k == nil {
		return nil
	}
	return k.notifySvc
}

// GetDataDirectory 返回数据目录（4-3: 供数据库备份管理等维护入口使用）
func (k *Kernel) GetDataDirectory() string {
	if k == nil {
		return ""
	}
	return k.dataDir
}

func (k *Kernel) GetWatcherService() service.WatcherServicePort {
	if k == nil {
		return nil
	}
	return k.watcherService
}

// GetBriefingService 返回智能晨报/关联推荐服务（阶梯四）。
// 返回具体类型而非端口：调用方为 app 层薄壳，无需额外接口。
func (k *Kernel) GetBriefingService() *service.BriefingService {
	if k == nil {
		return nil
	}
	return k.briefingService
}

// GetWikiSinkService 返回「沉淀为 Wiki」服务（AI 回复写入知识库）。
func (k *Kernel) GetWikiSinkService() *service.WikiSinkService {
	if k == nil {
		return nil
	}
	return k.wikiSinkService
}

func (k *Kernel) IsInitialScanning() bool {
	if k == nil {
		return false
	}
	return k.initialScanning.Load()
}

func (k *Kernel) IsInitialScanDone() bool {
	if k == nil {
		return false
	}
	return k.initialScanDone.Load()
}

func (k *Kernel) shouldAutoIndex() bool {
	firstRun := k.configService.GetBool("first_run", true)
	k.logger.Infof("shouldAutoIndex: first_run=%v", firstRun)
	if firstRun {
		k.logger.Info("First run detected, will auto index")
		return true
	}
	hasData, err := k.indexService.HasIndexedData()
	if err != nil {
		k.logger.Warnf("Failed to check indexed data: %v", err)
		return true
	}
	k.logger.Infof("shouldAutoIndex: hasData=%v", hasData)
	return !hasData
}

func (k *Kernel) GetResourceSnapshot() *utils.ResourceSnapshot {
	if k == nil || k.indexService == nil {
		return nil
	}
	monitor := k.indexService.GetResourceMonitor()
	if monitor == nil {
		return nil
	}
	return monitor.GetLastSnapshot()
}

func (k *Kernel) GetPluginManager() plugin.PluginManagerPort {
	if k == nil {
		return nil
	}
	return k.pluginManager
}

// GetUpdatePackageVerifier 返回主程序更新包 Ed25519 验签闭包（D-SEC-001，供 UpdateService 注入）。
// 复用商城客户端的 TOFU 公钥固定与验签能力；Manager 未初始化时返回 nil（调用方 fail-closed）。
func (k *Kernel) GetUpdatePackageVerifier() func(zipPath string, signatureBase64 string) error {
	if k == nil || k.pluginManager == nil {
		return nil
	}
	return k.pluginManager.UpdatePackageVerifier()
}

// GetPluginDataMaintenance 返回插件数据主库维护入口（P4 精简版）；未初始化时为 nil。
func (k *Kernel) GetPluginDataMaintenance() *data.Maintenance {
	if k == nil {
		return nil
	}
	return k.pluginDataMaintenance
}

func (k *Kernel) GetAppConfigManager() *config.AppConfigManager {
	if k == nil {
		return nil
	}
	return k.appConfigMgr
}

func (k *Kernel) GetThemeManager() theme.ThemeManagerPort {
	if k == nil {
		return nil
	}
	return k.themeManager
}

func (k *Kernel) GetPreviewService() service.PreviewServicePort {
	if k == nil {
		return nil
	}
	return k.previewService
}

func (k *Kernel) GetContext() context.Context {
	if k == nil {
		return context.Background()
	}
	return k.ctx
}

func (k *Kernel) SetWailsContext(ctx context.Context) {
	if k != nil {
		k.wailsCtx = ctx
	}
}

func (k *Kernel) GetWailsContext() context.Context {
	if k == nil || k.wailsCtx == nil {
		return context.Background()
	}
	return k.wailsCtx
}

// GetLogger 返回内核日志器
func (k *Kernel) GetLogger() *utils.Logger {
	if k == nil {
		return nil
	}
	return k.logger
}

// ====== EventBus 接入点（供未来模块间解耦使用）======

// EventBus 返回全局事件总线
func (k *Kernel) EventBus() *event.Bus {
	if k == nil {
		return nil
	}
	return k.eventBus
}

// GetMetrics 返回进程内指标聚合器（Phase 5：缓存命中率/性能基线可观测）。
// P3-7 C3：返回 metrics.MetricsPort 消费侧接口；k.metrics 当前未初始化（无 consumer），
// 显式判空返回 nil 接口，避免 nil 具体指针被包装为非 nil 接口破坏调用方 nil 判定。
func (k *Kernel) GetMetrics() metrics.MetricsPort {
	if k == nil || k.metrics == nil {
		return nil
	}
	return k.metrics
}

// initMetricsSubscriptions 订阅 EventBus 事件驱动指标聚合。
// 发布方为 app 层薄壳（search:completed / index:completed，见 event/topics.go），
// 零订阅时发布近乎零开销；本订阅使指标采集在搜索/索引发生时自动记录。
func (k *Kernel) initMetricsSubscriptions() {
	k.eventBus.Subscribe(event.TopicSearchCompleted, func(_ string, data interface{}) {
		if e, ok := data.(event.SearchCompletedEvent); ok {
			k.metrics.RecordSearch(1, e.DurationMs, int64(e.Hits), e.CacheHits, e.CacheMisses, e.SemCacheHits, e.SemCacheMiss)
		}
	}, 0)
	k.eventBus.Subscribe(event.TopicIndexCompleted, func(_ string, data interface{}) {
		if e, ok := data.(event.IndexCompletedEvent); ok {
			k.metrics.RecordIndex(e.Indexed, e.Duration, e.ErrMsg)
		}
	}, 0)
}

// initNotificationSubscriptions 把主程序事件接入通知中心（Phase 1 只在主程序内闭环）。
//
// 首批事件：索引构建完成/失败（经 EventBus，覆盖手动索引与后台任务）。
// 备份/维护事件由 app.DataMaintenanceService 直接上报；插件崩溃由 Manager 回调上报。
func (k *Kernel) initNotificationSubscriptions() {
	if k.notifySvc == nil {
		return
	}
	k.eventBus.Subscribe(event.TopicIndexCompleted, func(_ string, data interface{}) {
		e, ok := data.(event.IndexCompletedEvent)
		if !ok {
			return
		}
		if e.ErrMsg != "" {
			_, _ = k.notifySvc.Push(context.Background(), notification.PushRequest{
				Source:   notification.SourceSystem,
				EventKey: notification.EventIndexFailed,
				Title:    "索引构建失败",
				Content:  e.ErrMsg,
				Link:     "settings.index",
			})
			return
		}
		if e.Indexed > 0 {
			_, _ = k.notifySvc.Push(context.Background(), notification.PushRequest{
				Source:   notification.SourceSystem,
				EventKey: notification.EventIndexCompleted,
				Title:    "索引构建完成",
				Content:  fmt.Sprintf("本次索引 %d 个文件", e.Indexed),
				Link:     "settings.index",
			})
		}
	}, 0)
}
