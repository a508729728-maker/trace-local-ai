// 事件主题常量与强类型载荷：为模块间解耦提供约定。
// 现无消费方，属「预留接口」——接入方按各主题注释中的意图订阅即可。
// 发布为零订阅时近乎零开销（Publish 内部拷贝空订阅表后立即返回）。
package event

import "github.com/a508729728-maker/trace-local-ai/internal/model"

// —— 内核生命周期事件（既有主题，迁移为常量，行为不变） ——

const (
	// TopicKernelBootCompleted 内核启动完成（后台初始化流程结束，载荷 nil）
	TopicKernelBootCompleted = "kernel:boot:completed"
	// TopicKernelPluginsInitialized 插件初始化完成（载荷 *plugin.Manager）
	TopicKernelPluginsInitialized = "kernel:plugins:initialized"
)

// —— 搜索 / 索引 / 插件状态事件（预留，当前无发布与消费方） ——

const (
	// TopicSearchCompleted 一次混合搜索完成（载荷 SearchCompletedEvent）
	// 消费方①：监控统计（查询量、耗时 P95 指标采集）
	// 消费方②：AI 助手上下文预热（热门查询语义结果缓存）
	TopicSearchCompleted = "search:completed"

	// TopicIndexCompleted 一次索引构建完成（载荷 IndexCompletedEvent）
	// 消费方①：状态栏/仪表盘即时刷新（替代前端轮询 GetIndexStatus）
	// 消费方②：监控上报（索引耗时、增量规模）
	TopicIndexCompleted = "index:completed"

	// TopicPluginStateChanged 插件状态变更（载荷 PluginStateChangedEvent）
	// 消费方①：状态栏插件健康度即时刷新
	// 消费方②：审计日志（插件生命周期留痕）
	// 注：当前不在 plugin 状态机内发布（避免触碰状态机禁区）；
	// 待有真实消费方后，在 registry.SetState / SetStateWithReason 统一出口接入。
	TopicPluginStateChanged = "plugin:state_changed"
)

// SearchCompletedEvent 搜索完成事件载荷
type SearchCompletedEvent struct {
	Query      string // 查询词
	DurationMs int64  // 本次搜索耗时（毫秒）
	Hits       int    // 命中文件总数
	ErrMsg     string // 失败原因（空串表示成功）

	// 缓存命中统计（Phase 5 指标：命中率 = CacheHits/(CacheHits+CacheMisses)）
	CacheHits    int64 // PerfV2 搜索结果缓存命中
	CacheMisses  int64 // PerfV2 搜索结果缓存未命中
	SemCacheHits int64 // 语义结果复用缓存命中
	SemCacheMiss int64 // 语义结果复用缓存未命中
}

// IndexCompletedEvent 索引完成事件载荷
type IndexCompletedEvent struct {
	Indexed  int64  // 本次索引文件数
	Duration int64  // 耗时（毫秒）
	ErrMsg   string // 失败原因（空串表示成功）
}

// PluginStateChangedEvent 插件状态变更事件载荷（预留）
type PluginStateChangedEvent struct {
	PluginID   string
	PluginName string
	FromState  string
	ToState    string
	Reason     string
}

// —— 切片正文入库事件（大文件流水线 P0） ——

const (
	// TopicVectorChunks 向量插件上报切片正文（载荷 VectorChunksEvent）
	// 生产方：向量插件在文档/媒体分片完成后按批发布（≤200 条或 ≤1MB/批）；
	// 消费方：主程序切片入库服务（写入 SQLite file_chunks，供检索直接回填正文，
	//         不再让大模型回读原文件）。
	TopicVectorChunks = "vector:chunks"
)

// —— 索引进度透传事件（大文件流水线 P0 §3.6） ——

const (
	// TopicIndexProgress 单文件索引阶段进度（载荷 IndexProgressEvent）
	// 生产方：向量插件在阶段切换/每片完成时经 ParentRPC 上报（200ms 节流）；
	// 消费方：内核订阅后转发为 Wails 事件 "index:progress"，前端进度条据此实时刷新。
	TopicIndexProgress = "index:progress"
)

// 索引进度阶段（状态机）。
const (
	IndexStageQueued     = "queued"     // 已入队，等待 worker
	IndexStageProbing    = "probing"    // 探测（时长/字幕轨/文件类型）
	IndexStageExtracting = "extracting" // 抽取正文（分页/分窗）
	IndexStageIndexing   = "indexing"   // 嵌入与写索引
	IndexStageDone       = "done"       // 完成
	IndexStagePartial    = "partial"    // 部分完成（超预算/部分页失败）
	IndexStageFailed     = "failed"     // 失败
)

// IndexProgressEvent 单个文件的索引进度。
//
// PageCurrent/PageTotal 对文档是页码、对音视频是「第 k 个时间窗/切片组」，
// 二者都为 0 表示当前阶段没有可细分的片。
type IndexProgressEvent struct {
	FileID      string `json:"file_id"`
	Path        string `json:"path"`
	Stage       string `json:"stage"`
	PageCurrent int    `json:"page_current"`
	PageTotal   int    `json:"page_total"`
	Percent     int    `json:"percent"`
	Message     string `json:"message"`
	Source      string `json:"source"` // pdf|office|text|video|audio
	At          int64  `json:"at"`     // Unix 毫秒
}

// VectorChunksEvent 单个文件的切片正文批次。
type VectorChunksEvent struct {
	// FileID 文件标识（与向量索引 file_id 一致）
	FileID string
	// Path 文件路径（仅用于日志排查，可为空）
	Path string
	// Chunks 本批切片；ChunkRecord.FileID 由消费方统一覆盖，生产方可留空
	Chunks []model.ChunkRecord
}
