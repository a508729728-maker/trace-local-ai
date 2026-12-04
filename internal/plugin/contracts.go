package plugin

// 本文件定义 kernel 暴露的插件管理器「消费侧接口 PluginManagerPort」（P3-7 C3：kernel 依赖注入收敛）。
// 遵循 P3-6「接口与实现同包」先例：接口就近放在具体实现所在包（plugin），
// 由 internal/kernel.GetPluginManager() 以接口类型返回，供 internal/app 层插件域服务构造注入消费。
//
// 方法集按「app 层实际调用面」收口（接口膨胀控制，见 P3-7 要求）：
// 覆盖 app 层 plugin 域服务（PluginService/Install/Config/Store）、StatusNoticeService、
// app.IndexService（仅 GetPlugin）对 *plugin.Manager 的全部调用；不包含 kernel 内部
// init/lifecycle/shutdown 经具体字段直调的方法（如 Shutdown/GetConfigManager/SetMarketplaceConfig 等）。
// 仅收敛依赖方向，不改变任何运行行为；编译期断言见 internal/kernel/contracts.go。

// PluginIDVector 向量/智能工坊插件的工厂 ID（插件标识的唯一来源）。
const PluginIDVector = "vector"

// VectorStatusDetail 向量索引构建状态详情（进度可视化扩展字段，v1.1 Layer 2/4）。
// 消费侧共享契约：impl/vector（生产）→ host.go/remote.go（RPC 转发）→ app.IndexService（组装）。
// 新增字段为增量 JSON 字段，旧前端忽略不报错；旧 GetVectorStatus 5 元组接口保留不动（兼容其他消费点）。
type VectorStatusDetail struct {
	Status         string  `json:"status"`          // idle, initializing, building, merging, completed, failed
	Count          int     `json:"count"`           // 已索引向量数（仅文本文件级，进度/ETA 计算口径）
	Total          int     `json:"total"`           // 全局待索引总数（已含后续批次）
	Phase          string  `json:"phase"`           // 当前阶段描述文本（前端直接展示）
	Error          string  `json:"error"`           // 失败原因
	BatchNo        int     `json:"batch_no"`        // 当前第几批（1 起；无分批场景=1）
	TotalBatches   int     `json:"total_batches"`   // 预估总批数（随批次动态修正，含当前批）
	RemainingFiles int     `json:"remaining_files"` // 剩余待索引文件数
	SpeedPerMin    float64 `json:"speed_per_min"`   // 处理速度（文件/分钟，滑动窗口；0=未稳定）
	EtaSeconds     int     `json:"eta_seconds"`     // 预估剩余秒数（-1=计算中/未知）
	StartedAtMs    int64   `json:"started_at_ms"`   // 本次构建开始时间（Unix 毫秒；0=未知）

	// 统计口径拆解：Count 只含文本文件级向量，图片（CLIP）与音视频（EG2 切片）走独立索引，
	// 各自按索引条目计数；AllCount 为三者之和，供状态栏「向量完成」展示真实总量。
	// 进度百分比/剩余文件数仍必须用 TextCount（图片与音视频有自己的全量重建节奏，混入会让进度跳变）。
	TextCount       int `json:"text_count"`
	ImageCount      int `json:"image_count"`
	MultimodalCount int `json:"multimodal_count"`
	AllCount        int `json:"all_count"`

	// BasicReady 基础语义检索是否已可用（P0 极速通道完成即置位）。
	// 前端据此在「全量重建进行中」提前提示可提问，无需等图片/音视频/大文件跑完。
	BasicReady   bool  `json:"basic_ready"`
	BasicReadyAt int64 `json:"basic_ready_at"` // Unix 秒；0=尚未就绪
}

// LifecyclePort 插件生命周期消费侧接口：启停 / 重载 / 启用禁用 / 卸载 / 留存数据 / 健康。
type LifecyclePort interface {
	// ===== 启用 / 禁用 =====
	EnablePlugin(pluginID string) error
	DisablePlugin(pluginID string) error
	ForceEnablePlugin(pluginID string) error
	LoadPlugin(pluginID string) error
	// ===== 启动 / 停止 =====
	StartLoadedPlugin(pluginID string) error
	// StartLoadedPluginWithSource 显式声明启动来源（机器来源不触发全量重建类副作用）。
	StartLoadedPluginWithSource(pluginID string, source StartSource) error
	// RunBackgroundHook 后台任务统一入口：未运行/待配置时跳过并记待办，绝不拉起插件。
	RunBackgroundHook(pluginID string, level BackgroundTaskLevel, event string, params []byte) ([]byte, bool)
	// PluginLifecycleSnapshot 读取运行意图 / 待配置 / 轻量确认的持久化视图（只读）。
	PluginLifecycleSnapshot(pluginID string) (intent string, blocked bool, reason string, lightAck bool)
	// AckLightMode 记录用户已阅读轻量模式缺点说明。
	AckLightMode(pluginID string) error
	StopLoadedPlugin(pluginID string) error
	// StartPluginByUser/StopPluginByUser 用户手动启停（前端按钮唯一入口）：
	// 手动停止落 StateStopped 独立状态并置 UserManualStopped 标记，Patrol/HookRecovery
	// 强制检查标记静默；仅 StartPluginByUser 清除标记（Manual Stop ≠ Crashed）。
	StartPluginByUser(pluginID string) error
	StopPluginByUser(pluginID string) error
	// ===== 卸载 / 安装（本地 zip） =====
	UninstallPlugin(pluginID string, keepData bool) error
	// InstallFromLocalZip 从本地 zip 导入/升级插件，返回插件注册键（供前端后续恢复留存数据）
	InstallFromLocalZip(zipPath string) (string, error)

	// ===== 卸载留存数据（vector_storage/runtime_cache_rag/model 暂存于 plugins/_retired/，重装后可恢复） =====
	HasRetirableData(pluginID string) bool
	CheckRetiredData(pluginID string) ([]*RetiredDataInfo, error)
	RestoreRetiredData(pluginID string) error
	DiscardRetiredData(pluginID string) error

	// ===== 健康 =====
	GetPluginHealthPort(pluginID string) int
}

// 编译期断言：*Manager 满足生命周期窄接口。
var _ LifecyclePort = (*Manager)(nil)

// QueryPort 插件查询消费侧接口：列表 / 详情 / 安装目录等元数据查询。
type QueryPort interface {
	ListPlugins() []*PluginEntryDTO
	GetPlugin(pluginID string) (*PluginEntry, error)
	GetPluginsDir() string
}

// 编译期断言：*Manager 满足查询窄接口。
var _ QueryPort = (*Manager)(nil)

// MarketplacePort 插件商城消费侧接口：目录 / 安装升级 / 账号登录态 / 授权校验 / 商城健康。
type MarketplacePort interface {
	// ===== 商城目录与安装升级 =====
	GetStoreCatalog() []*StoreItem
	// InstallFromStore/UpgradeFromStore 的 variant 为分发包变体（full/lite），空串等价 full
	InstallFromStore(pluginID string, variant string) error
	UpgradeFromStore(pluginID string, variant string) error
	// ConsumeInstallWarning 取出并清除安装/升级降级提示（如"原地覆盖、无 .bak 回滚点"）
	ConsumeInstallWarning(pluginID string) string

	// ===== 商城账号 =====
	StoreLogin(username, password string) (*StoreLoginStatus, error)
	StoreRegister(username, password, nickname string) (*StoreLoginStatus, error)
	SyncStoreAuth(username, token string) error
	StoreLogout() error
	GetStoreLoginStatus() StoreLoginStatus

	// ===== 授权与商城健康 =====
	VerifyInstalledLicenses() ([]LicenseStatus, error)
	GetMarketplaceURL() string
	CheckMarketplaceHealth() *MarketplaceHealthStatus
}

// 编译期断言：*Manager 满足商城窄接口。
var _ MarketplacePort = (*Manager)(nil)

// AppPluginPort 应用型插件（拾趣套件抽屉）与钩子调用等剩余能力消费侧接口。
type AppPluginPort interface {
	// ===== 熔断 / 钩子诊断与调用 =====
	GetCircuitStatus(pluginID string) *CircuitBreakerState
	ListHooks() map[string][]*Hook
	HasHooks(event string) bool
	TriggerHook(event string, params []byte) []byte

	// ===== 日志上报 =====
	// UploadLogBundle 上传日志排障包（manifest JSON + bundle.zip），自动携带登录 token
	UploadLogBundle(manifest []byte, zipPath, clientID string) (*LogUploadAck, error)

	// ===== 应用型插件（拾趣套件抽屉） =====
	ListAppPlugins() []*AppPluginInfo
	LaunchAppPlugin(pluginID string) error
	CloseAppPlugin(pluginID string) error
	SetAppPluginResident(pluginID string, resident bool) error
}

// 编译期断言：*Manager 满足应用型插件窄接口。
var _ AppPluginPort = (*Manager)(nil)

// PluginManagerPort 插件管理器全量消费侧接口（保持向后兼容：四个窄接口的组合）。
// 仅需部分能力的消费方应直接依赖对应窄接口（LifecyclePort/QueryPort/MarketplacePort/AppPluginPort），
// 避免接口膨胀导致的 ISP 违背。
type PluginManagerPort interface {
	LifecyclePort
	QueryPort
	MarketplacePort
	AppPluginPort
}
