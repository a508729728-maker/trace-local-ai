package plugin

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// trashDirName 插件旧版本回收站目录名
// 升级成功后旧版本 .bak 移入此处归档（命名 <id>_<ts>.bak），保留最近 trashKeepCount 个供人工回滚，
// 避免升级残留目录长期驻留 plugins/ 形成"双胞胎目录"干扰发现/启动。
const trashDirName = "_trash"

// trashKeepCount _trash 中每个插件保留的备份数量（防频繁升级导致回收站膨胀）
const trashKeepCount = 3

// trashMaxAge _trash 备份最长保留时长：超过该时长的备份即使数量未超限也删除
// （备份含 model / vector_storage / runtime_cache_rag，单份可达数百 MB，仅按数量裁剪仍会长期占盘）
const trashMaxAge = 7 * 24 * time.Hour

// Manager 插件管理器
type Manager struct {
	registry              *Registry
	hookManager           *HookManager
	configManager         *PluginConfigManager
	logger                *utils.Logger
	fileIterator          func(callback func(path string, name string) error) error
	fileInfoIterator      func(callback func(fi model.FileInfo) error) error // 带完整 FileInfo 的迭代器（主进程侧免 Stat 前置过滤）
	searchHistoryProvider func(limit int) ([]string, error)
	// hotFilesProvider 热清单提供者（冷热分离阶段一，由 Kernel 注入 service.HeatService）。
	// 热度关闭或未注入时返回 nil，插件按旧的 mtime/搜索历史判定热区。
	hotFilesProvider func(limit int, quantile float64) []HotFileItem

	// mainUIAction 主程序前端 UI 动作处理器（由 Kernel 注入）。
	// 插件经 ParentRPC.RequestMainUI 请求主程序代为执行窗口/页面级动作。
	mainUIAction func(action, params string) bool

	// installProgress 安装/升级进度回调（由 Kernel 注入，转发为 Wails 事件）
	installProgressMu sync.RWMutex
	installProgressFn func(InstallProgress)

	// aiPublic 公共 AI 服务处理器（阶段三阶梯二，由 Kernel 注入）。
	// 插件经 ParentRPC.ai.* 方法请求摘要/标签/分类/OCR/向量化，主进程统一收口
	// Token 预算与配置权威源；nil 时 ai.* 方法返回 unavailable，调用方自行降级。
	aiPublic AIPublicHandler

	// navSiteSink 网址导航快照写入端（由 Kernel 注入 service.NavSiteStore）。
	// 仅 ParentRPC.PushNavSites（session token + nav 白名单）可写入，属于用户手动导出通道。
	navSiteSink NavSiteSink

	// pluginSearchSink 插件搜索数据 FTS 写入端（由 Kernel 注入，适配 fts.FTSIndex）。
	// 仅 ParentRPC.SyncPluginSearchItems/RemovePluginSearchItems（session token + 白名单）可写入；
	// 卸载/停用插件时按 source 自动清理，保证主程序 FTS 只存用户授权推送的数据。
	pluginSearchSink PluginSearchSink

	// fileChunkSink 切片正文写入端（由 Kernel 注入，转发到 EventBus TopicVectorChunks）。
	// 仅 ParentRPC.PushFileChunks（session token + vector 白名单）可写入；
	// 与 files_fts 物理隔离（file_chunks 表），失败只告警、不影响向量索引。
	fileChunkSink FileChunkSink

	// indexProgressSink 索引进度透传写入端（由 Kernel 注入，转发到 EventBus TopicIndexProgress）。
	// 仅 ParentRPC.PushIndexProgress（session token + vector 白名单）可写入；
	// 事件只用于前端可视化，丢失不影响索引正确性。
	indexProgressSink IndexProgressSink

	// indexSnapshotter 主索引 SQLite 快照导出端（由 Kernel 注入，适配 search.FTSIndex）。
	// 仅 ParentRPC.ExportIndexSnapshot（session token + vector 白名单）可调用，
	// 供 vector.backup_create 在维护窗口内取 VACUUM INTO 一致性快照。
	indexSnapshotter IndexSnapshotter

	// pluginData 插件业务数据权威写入端（由 Kernel 注入 data.Service）。
	// 仅 ParentRPC data.push/data.ack 可写入（Token 绑定 plugin_id + data_scopes 准入）。
	pluginData PluginDataService

	// crashReporter 崩溃熔断上报端口（由 Kernel 注入，转发到通知中心）。
	// 只在自动重启耗尽、转人工处理时回调一次，避免逐次崩溃刷通知。
	crashReporter func(pluginID string)

	// pluginStartedHook 插件启动成功回调（由 Kernel 注入）：用于把全局资源模式同步给插件。
	pluginStartedHookMu sync.RWMutex
	pluginStartedHook   func(pluginID string)

	parentRPCServer *ParentRPCServer // 双向 RPC 服务端，供子进程主动拉取数据

	// 统一巡检协程：合并 QuickCheck + Watchdog，按状态分支执行 readiness/liveness 探针
	patrolCancel context.CancelFunc
	patrolWg     sync.WaitGroup

	// ===== 熔断与自愈相关（全局机制，每插件独立实例） =====
	watchdogCfg    WatchdogConfig                  // 全局配置（含插件级覆盖）
	restartCount   map[string]int                  // pluginID → 连续重启失败次数（Watchdog 侧）
	circuitBreaker map[string]*CircuitBreakerState // pluginID → 熔断状态
	restarting     map[string]bool                 // pluginID → 是否正在重启流程中（P2-2 异步调用防并发重复重启）
	restartMu      sync.RWMutex                    // 保护以上 map 的并发访问

	// ===== 崩溃自愈（P2-1） =====
	// 子进程以 exit code 2（Go fatal error）死亡时，做有限次（3 次）指数退避自动重启；
	// 人工 EnablePlugin/DisablePlugin 通过 epoch 递增立即作废在途任务（人工优先于自动调度）。
	shuttingDown      atomic.Bool      // 关闭中标志：终止崩溃自愈等待，避免退出后拉起插件
	crashRestartCount map[string]int   // pluginID → 连续崩溃自愈重启次数
	crashRestarting   map[string]bool  // pluginID → 崩溃自愈窗口是否进行中
	crashRestartEpoch map[string]int64 // pluginID → 人工介入代次（变化即作废在途自愈）
	// ===== 熔断拒绝日志聚合（P2-1） =====
	cbRejectLog map[string]*cbRejectAccum // pluginID → 30s 聚合窗口
	cbRejectMu  sync.Mutex

	// ===== 安装/升级降级提示（P2-2） =====
	installWarnings  map[string]installWarning // pluginID → 待前端消费的 warning
	installWarningMu sync.Mutex

	// ===== 商城安装/升级互斥锁（D-BIZ-001） =====
	// 安装/升级流程跨"下载→验签→停旧→解压→注册→加载"多个全局步骤，任意插件在途时
	// 并发安装另一插件都可能踩到注册表竞态、目录替换冲突。全局互斥 + TryLock：
	// 拿不到锁立即返回用户可读提示，不排队（安装耗时数十秒，排队只会积压重复请求）。
	installMu sync.Mutex

	// ===== 主程序主动熔断（调用侧） =====
	callFailureCount map[string]int // pluginID → 主程序调用连续失败次数
	callFailureMu    sync.RWMutex   // 保护 callFailureCount 的并发访问

	// ===== Ping 探活缓存 =====
	pingCache   map[string]time.Time // pluginID → 上次 ping 成功时间
	pingCacheMu sync.RWMutex         // 保护 pingCache 的并发访问

	// ===== 心跳追踪（前置快速检测） =====
	// 记录每个插件最后一次成功应答的时间，用于 RPC 入口前置检测
	// 阈值 1s：超过 1s 未应答视为不可用，直接降级，不发起 RPC
	lastHeartbeat map[string]time.Time // pluginID → 上次成功应答时间
	heartbeatMu   sync.RWMutex         // 保护 lastHeartbeat 的并发访问

	// ===== QuickCheck 拒绝告警节流 =====
	quickCheckLastWarn map[string]time.Time // pluginID → 上次 QuickCheck 拒绝告警时间
	quickCheckWarnMu   sync.Mutex           // 保护 quickCheckLastWarn

	// ===== 启动窗口标记（QuickCheck 启动期等待） =====
	// pluginID → StartLoadedPlugin 开始时间。插件从 loaded 进入 running 期间
	// （加载子进程 + 大模型，耗时数秒）状态仍是 loaded，QuickCheck 依据该标记
	// 判定「正在启动中」，短暂等待就绪而不是直接拒绝搜索请求。
	startupSince map[string]time.Time
	startupMu    sync.RWMutex

	// ===== 钩子触发侧故障自愈（HookRecovery） =====
	// TriggerHook 检测到插件 error/卡死/未启动时，后台有界重启插件并等待就绪后
	// 继续本次调用；singleflight（同插件并发触发共享一次恢复）+ 最小间隔限流。
	hookRecoveryStates map[string]*hookRecoveryState // pluginID → 恢复流程状态
	hookRecoveryMu     sync.Mutex                    // 保护 hookRecoveryStates

	// ===== 用户手动停止标记（UserManualStopped） =====
	// 用户在前端点击「停止」时置位，Patrol 巡逻兵与 HookRecovery 容灾恢复在
	// 自动拉起前强制检查：标记为 true 一律静默，绝不自动重试/重连/拉起。
	// 仅用户再次点击「启动」（StartPluginByUser）才清除。
	manualStopped map[string]bool // pluginID → 用户是否手动停止
	manualStopMu  sync.RWMutex    // 保护 manualStopped

	// ===== 机器来源临时抑制（machineSuppress，仅内存，不持久化） =====
	// 机器来源启动遇到「待配置」时，以「插件 + 配置指纹」为键做短时抑制，
	// 避免同配置下反复尝试启动（日志风暴）；配置变化/用户显式启动即清除，进程重启自然失效。
	machineSuppress   map[string]machineSuppressEntry // pluginID → 抑制项
	machineSuppressMu sync.Mutex                      // 保护 machineSuppress

	// ===== 后台待办（pending） =====
	// 后台任务遇到未运行插件时登记待办，用户下次显式启动后补做（light/heavy）。
	pending   *pendingStore
	pendingMu sync.Mutex

	// ===== 统一巡检状态追踪 =====
	// 以下字段仅由巡检协程写入，读取需加 patrolMu 读锁
	loadedSince        map[string]time.Time // pluginID → 进入 StateLoaded 的时间（就绪超时判定）
	readinessFailCount map[string]int       // pluginID → 连续就绪探测失败次数
	livenessFailCount  map[string]int       // pluginID → 连续存活探测失败次数（取代旧 Watchdog 的 failCount 局部变量）
	patrolHealth       map[string]bool      // pluginID → 最近一次巡检结果（供 QuickCheck 快速读取）
	patrolBusy         map[string]bool      // pluginID → 最近一次巡检忙碌状态（供 IsPluginBusy 快速读取，零开销）
	readinessWarnLast  map[string]time.Time // pluginID → 上次「等待手动启动」提示时间（告警节流）
	patrolMu           sync.RWMutex         // 统一巡检状态读写锁

	httpClient *http.Client // 方案二：复用 HTTP 客户端（避免每次创建新连接）
	chatClient *http.Client // 聊天通道专用客户端（180s 长超时，DUP-002 三端点共享）

	// ===== 商城集成 =====
	marketplaceURL      string             // 商城地址（持久化到 app_config.json）
	marketplaceClient   *MarketplaceClient // 云端商城客户端
	marketplaceCacheDir string             // 商城缓存目录
	// marketplaceMu 保护上面三个字段：后台初始化协程写入、Wails UI 协程读取
	marketplaceMu sync.RWMutex
	// marketplaceReady 客户端配置完成信号：UI 早于后台初始化调用时等待它，避免误报"未配置"
	marketplaceReady     chan struct{}
	marketplaceReadyOnce sync.Once

	// ===== 崩溃计数（自动回滚用） =====
	crashCounters map[string]int // 插件崩溃次数计数 map[pluginID]count
}

// NewManager 创建插件管理器实例
func NewManager(pluginsDir string, logger *utils.Logger) *Manager {
	m := &Manager{
		registry:           NewRegistry(logger),
		hookManager:        NewHookManager(logger),
		configManager:      NewPluginConfigManager(pluginsDir, logger),
		logger:             logger,
		marketplaceReady:   make(chan struct{}),
		watchdogCfg:        DefaultWatchdogConfig(),
		restartCount:       make(map[string]int),
		circuitBreaker:     make(map[string]*CircuitBreakerState),
		restarting:         make(map[string]bool),
		crashRestartCount:  make(map[string]int),
		crashRestarting:    make(map[string]bool),
		crashRestartEpoch:  make(map[string]int64),
		cbRejectLog:        make(map[string]*cbRejectAccum),
		installWarnings:    make(map[string]installWarning),
		callFailureCount:   make(map[string]int),
		pingCache:          make(map[string]time.Time),
		lastHeartbeat:      make(map[string]time.Time),
		quickCheckLastWarn: make(map[string]time.Time),
		startupSince:       make(map[string]time.Time),
		hookRecoveryStates: make(map[string]*hookRecoveryState),
		manualStopped:      make(map[string]bool),
		loadedSince:        make(map[string]time.Time),
		readinessFailCount: make(map[string]int),
		livenessFailCount:  make(map[string]int),
		patrolHealth:       make(map[string]bool),
		patrolBusy:         make(map[string]bool),
		readinessWarnLast:  make(map[string]time.Time),
		crashCounters:      make(map[string]int),
		httpClient:         &http.Client{Timeout: 2 * time.Second}, // 方案二：复用 HTTP 客户端
		chatClient:         &http.Client{Timeout: chatHTTPTimeout}, // 聊天通道：180s 长超时（DUP-002）
	}

	parentRPCServer, err := NewParentRPCServer(m)
	if err != nil {
		logger.Warnf("[Plugin] Failed to start parent RPC server: %v", err)
	}
	m.parentRPCServer = parentRPCServer

	m.configurePluginOverrides()

	return m
}

// configurePluginOverrides 配置插件级别的看门狗覆盖配置
// 向量插件在大规模索引构建时可能需要更长时间响应健康检查，增加容忍度
// rerank 插件在重排序时 CPU 密集，需要更长心跳容忍度
func (m *Manager) configurePluginOverrides() {
	vectorMaxHealthFailures := 6
	m.watchdogCfg.PluginOverrides[PluginIDVector] = PluginWatchdogConfig{
		MaxHealthFailures: &vectorMaxHealthFailures,
	}
	rerankMaxHealthFailures := 5
	m.watchdogCfg.PluginOverrides["rerank"] = PluginWatchdogConfig{
		MaxHealthFailures: &rerankMaxHealthFailures,
	}
}

// getHeartbeatThreshold 返回插件的心跳超时阈值
// 默认 45s；CPU 密集型插件（vector/rerank）使用 60s 容忍长时间推理
func (m *Manager) getHeartbeatThreshold(pluginID string) time.Duration {
	switch pluginID {
	case PluginIDVector, "rerank":
		return 60 * time.Second
	default:
		return 45 * time.Second
	}
}

// GetPluginsDir 获取插件目录路径
func (m *Manager) GetPluginsDir() string {
	return m.configManager.pluginsDir
}

// GetPlugin 获取指定插件条目（支持注册键与内部工厂 id，如 "vector"）
func (m *Manager) GetPlugin(pluginID string) (*PluginEntry, error) {
	entry, ok := m.registry.Get(pluginID)
	if !ok {
		return nil, fmt.Errorf("plugin not found: %s", pluginID)
	}
	return entry, nil
}

// resolvePluginID 将外部插件标识（商店行 id 或内部工厂 id）解析为注册表权威键。
// 商城安装后注册键为商店行 id（如 4），但前端/主程序仍可能以工厂 id（如 vector）调用，
// 统一归一化后再操作注册表、配置与 hooks，避免键不一致导致状态更新/持久化失效。
func (m *Manager) resolvePluginID(id string) string {
	return m.registry.ResolveKey(id)
}

// SetSearching 设置搜索状态（搜索与索引互斥机制）
// 搜索开始时调用 SetSearching(true)，向量索引将立即暂停，确保搜索获得 100% CPU/IO 资源
// 搜索结束时调用 SetSearching(false)，索引将在延迟恢复后继续
func (m *Manager) SetSearching(searching bool) {
	entry, err := m.GetPlugin(PluginIDVector)
	if err != nil {
		return
	}
	// 类型断言：VectorPlugin 实现了 SetSearching 方法
	if setter, ok := entry.Plugin.(interface{ SetSearching(bool) }); ok {
		setter.SetSearching(searching)
	}
}
