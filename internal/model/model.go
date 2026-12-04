package model

import (
	"errors"
	"time"
)

// 召回通道名（结果 DTO 的 FileInfo.Sources 取值，前端据此做通道归因）。
const (
	SourceChannelKeyword  = "keyword"
	SourceChannelSemantic = "semantic"
)

// FileInfo 文件信息模型
type FileInfo struct {
	Path         string `json:"path"`
	Name         string `json:"name"`
	Size         int64  `json:"size"`
	ModifiedTime int64  `json:"modified_time"`
	CreatedTime  int64  `json:"created_time"`
	Extension    string `json:"extension"`
	IsDirectory  bool   `json:"is_directory"`
	From         string `json:"from,omitempty"`
	// FileKey 稳定文件标识（路径规范化后的 32 位摘要），供前端画像/会话负信号做键。
	// 只下发摘要而非额外明文路径，且天然抹平大小写、斜杠与长路径前缀差异。
	FileKey string `json:"file_key,omitempty"`
	// Sources 召回该文件的通道（keyword / semantic）。双路命中同时包含两者，
	// 取代原先只靠 From 单值判断来源的方式（From 仍保留，用于展示口径）。
	Sources []string `json:"sources,omitempty"`
	// SourceRanks 各通道内的名次（1 起）。键为通道名，未命中的通道不出现。
	SourceRanks map[string]int `json:"source_ranks,omitempty"`
	// SourceScores 各通道原始分：语义为余弦相似度，关键词为位置归一化分
	//（FTS5 BM25 与余弦不同量纲，且 BM25 不随结果 DTO 外传）。
	SourceScores map[string]float64 `json:"source_scores,omitempty"`
	// VolumeSerial 文件所在卷的序列号（来自 FileIndexRecord），
	// 是移动盘盘符变化的唯一重映射依据：结果 DTO 必须携带，否则重映射链路断链。
	VolumeSerial string `json:"volume_serial,omitempty"`
	// IsRemovable 文件位于移动盘（U盘/移动硬盘），前端展示「移动盘」标签
	IsRemovable bool `json:"is_removable,omitempty"`
	// IsOffline 文件所在移动盘当前未连接，前端展示「离线」标签
	IsOffline bool `json:"is_offline,omitempty"`
	// MediaChunk 音视频切片定位区间。仅当该文件以音视频切片向量命中时携带，
	// 前端据此展示「命中时间段 00:35 - 01:05」，普通文件为 nil。
	MediaChunk *MediaChunkRange `json:"media_chunk,omitempty"`
}

// MediaChunkRange 音视频切片在原始媒体中的时间区间（毫秒）。
type MediaChunkRange struct {
	StartMs int64 `json:"start_ms"`
	EndMs   int64 `json:"end_ms"`
}

// FileIndexRecord 文件索引记录（Pebble 唯一真相源）
// 二级索引一致性设计（Pebble 是老大）：
//   - Deleted/DeletedAt: 墓碑标记。删除流程先写墓碑再清索引，崩溃后由巡检兜底，
//     区分「幽灵 ID（索引里有、Pebble 没有，需清索引）」与「删除中（墓碑，勿补索引）」
//   - FTSIndexed/LanceDBIndexed: 索引状态位，巡检精准补索引（只补缺失的，不盲扫）
type FileIndexRecord struct {
	Path           string `json:"path"`
	Name           string `json:"name"`
	LowerPath      string `json:"lower_path"`
	LowerName      string `json:"lower_name"`
	Size           int64  `json:"size"`
	ModifiedTime   int64  `json:"modified_time"`
	CreatedTime    int64  `json:"created_time"`
	FileType       string `json:"file_type"`
	Extension      string `json:"extension"`
	Attributes     uint32 `json:"attributes"`
	Drive          string `json:"drive"`
	VolumeSerial   string `json:"volume_serial"`
	IndexedAt      int64  `json:"indexed_at"`
	Deleted        bool   `json:"deleted,omitempty"`         // 墓碑标记（删除流程进行中）
	DeletedAt      int64  `json:"deleted_at,omitempty"`      // 墓碑时间（Unix 毫秒）
	FTSIndexed     bool   `json:"fts_indexed,omitempty"`     // FTS5 二级索引已建
	LanceDBIndexed bool   `json:"lancedb_indexed,omitempty"` // LanceDB 向量索引已建
	IndexVersion   int    `json:"index_version,omitempty"`   // 索引构建版本（结构变化时递增触发重建）
	// ExtractStatus 向量正文提取状态（ok/filename_only/encrypted/parse_failed，空=未处理）
	ExtractStatus string `json:"extract_status,omitempty"`
}

// IsDeleted 是否为墓碑记录
func (r *FileIndexRecord) IsDeleted() bool {
	return r != nil && r.Deleted
}

// IndexRequest 索引请求
type IndexRequest struct {
	Scope      string `json:"scope"`             // 索引范围: "all", "drive", "path"
	Path       string `json:"path"`              // 指定路径（当 scope 为 path 时）
	Strategy   string `json:"strategy"`          // 索引策略: "recursive", "parallel"
	Timeout    int    `json:"timeout,omitempty"` // 超时时间（秒）
	Foreground bool   `json:"foreground,omitempty"` // 前台任务：用户主动触发并等待结果，跳过节奏节流（由各入口在后台自动判定，前端无需传参）
	// Resume 盘级断点（盘符如 "C:" → 该盘最后确认落盘的文件路径）。仅内部续扫入口
	// （AutoRebuildIndex 检测到上次未完成）注入，前端绑定入口恒为空——命中盘从断点
	// 文件的父目录续扫，未命中的盘仍从根全量，写库 Set 覆盖语义保证幂等。
	Resume map[string]string `json:"resume,omitempty"`
}

// IndexResult 索引结果
type IndexResult struct {
	Success       bool     `json:"success"`
	IndexedFiles  int      `json:"indexed_files"`
	IndexedDrives int      `json:"indexed_drives"`
	FailedDrives  []string `json:"failed_drives"`
	Duration      int64    `json:"duration"`
	ErrorMessage  string   `json:"error_message,omitempty"`
}

// SearchRequest 搜索请求
type SearchRequest struct {
	Query     string        `json:"query"`
	Filters   SearchFilters `json:"filters"`
	SortBy    string        `json:"sort_by"`
	SortOrder string        `json:"sort_order"`
	Limit     int           `json:"limit"`
	Offset    int           `json:"offset"`
	Timeout   int           `json:"timeout,omitempty"`  // 超时时间（秒）
	TraceID   string        `json:"trace_id,omitempty"` // 全链路追踪 ID（AI 检索降级路径串接用，用户侧搜索为空）
}

// SearchFilters 搜索过滤条件
type SearchFilters struct {
	FileTypes []string `json:"file_types,omitempty"`
	MinSize   int64    `json:"min_size,omitempty"`
	MaxSize   int64    `json:"max_size,omitempty"`
	DateFrom  int64    `json:"date_from,omitempty"`
	DateTo    int64    `json:"date_to,omitempty"`
	Drives    []string `json:"drives,omitempty"`
}

// SearchResult 搜索结果
type SearchResult struct {
	Files []FileInfo `json:"files"`
	Total int        `json:"total"`
	// FileCount 文件通道命中总数（与 Total 同值，显式下发便于前端分类 Tab 与
	// 媒体/笔记等插件条目同样展示计数，无需前端猜 Total 的语义）。
	FileCount int `json:"file_count"`
	// TotalIsEstimate 标记 Total 是否为估算值。
	// 混合检索（RRF/加权融合）只持有受限候选池（关键词 200 + 语义 50），
	// 无法给出全库精确命中数，此时 Total=候选池大小 且本字段为 true；
	// 纯 FTS5 关键词检索能拿到真实计数，本字段为 false。
	// 前端据此把「共 N 条」渲染为「约 N 条」，避免深翻页到空页。
	TotalIsEstimate bool   `json:"total_is_estimate,omitempty"`
	Took            int64  `json:"took"`
	Timeout         bool   `json:"timeout,omitempty"`       // 是否超时
	ErrorMessage    string `json:"error_message,omitempty"` // 错误信息
	HybridInfo      string `json:"hybrid_info,omitempty"`   // 混合搜索信息
	// Items 插件聚合搜索结果（网址/笔记/剪贴板等非本地文件条目）。
	// 与 Files 并存：本地文件走 Files（保持分页/排序/过滤兼容），
	// 插件结果走 Items（主程序聚合多 SearchProvider 并发召回，500ms 超时兜底）。
	Items []SearchItem `json:"items,omitempty"`
	// Intent 意图判定结果（ai/question/url/path/action/unknown，v2.0）。
	// 用户侧搜索命中 IntentAI/IntentQuestion 时后端不再跑本地 FTS，
	// 直接返回空 Files 并携带此标记；前端据此直接拉起 AI 面板。
	Intent string `json:"intent,omitempty"`
	// TopScore 本轮检索的最高相似度（0~1，语义通道的余弦分）。
	// 仅语义命中参与（关键词 BM25 与余弦不同量纲，不混入）；纯关键词路径为 0，
	// 表示「本轮没有可比的相似度分数」，AI 侧据此跳过相关性熔断，避免误杀。
	TopScore float64 `json:"top_score,omitempty"`
}

// SearchItemType 统一搜索结果类型（聚合搜索）
type SearchItemType string

const (
	// ItemTypeFile 本地文件（与 Files 同源，聚合混排场景使用）
	ItemTypeFile SearchItemType = "file"
	// ItemTypeURL 网址（网址导航插件提供，回车/单击拉起系统浏览器）
	ItemTypeURL SearchItemType = "url"
	// ItemTypeNote 笔记（桌面笔记插件提供）
	ItemTypeNote SearchItemType = "note"
	// ItemTypeKnowledge 知识库文档（智能工坊 RAG 检索补充，异步回填到普通搜索）
	ItemTypeKnowledge SearchItemType = "knowledge"
)

// Search item 行为类型（前端据此决定回车/单击的动作）
const (
	// ItemActionOpenFile 用系统默认程序打开文件
	ItemActionOpenFile = "open_file"
	// ItemActionOpenURL 拉起系统浏览器打开网址
	ItemActionOpenURL = "open_url"
	// ItemActionOpenNote 唤起笔记插件并定位笔记
	ItemActionOpenNote = "open_note"
	// ItemActionOpenKnowledge 打开主程序知识库页面并查看文档（前端本地处理，不走插件激活）
	ItemActionOpenKnowledge = "open_knowledge"
)

// SearchItem 统一搜索结果项（SearchProvider 插件返回的最小契约）。
// 插件只负责填充自身数据，主程序负责并发聚合、超时熔断与前端分类渲染。
type SearchItem struct {
	// Type 结果类型：file / url / note（前端分类标签与图标依据）
	Type SearchItemType `json:"type"`
	// Provider 数据来源插件 ID（去重与"来自哪个插件"提示依据）
	Provider string `json:"provider,omitempty"`
	// Title 主标题（站点标题 / 笔记标题 / 文件名）
	Title string `json:"title"`
	// Subtitle 副标题（URL / 摘要 / 路径）
	Subtitle string `json:"subtitle,omitempty"`
	// Icon 图标：favicon URL / data URI / emoji；空则前端按 Type 兜底
	Icon string `json:"icon,omitempty"`
	// Action 激活动作：open_file / open_url / open_note
	Action string `json:"action"`
	// Payload 动作参数（URL / 文件路径 / 笔记 ID）
	Payload string `json:"payload"`
	// PreviewPath 可预览目标路径（知识库条目专用）：
	// 文件导入型文档指向原件（预览原件），手写/推送型指向知识库内部正文 txt（预览正文）。
	// 为空表示无预览目标，前端回退到默认激活动作。
	PreviewPath string `json:"preview_path,omitempty"`
	// Score 插件自评分（0-1），同一 Type 内排序参考；跨 Type 不直接比较
	Score float64 `json:"score,omitempty"`
}

// NavSiteGroup 网址导航推送分组（一个分类及其站点快照）。
// 仅用于「用户手动推送」的进程间契约：nav 插件整理好自己的分类结构后一次性交给主程序，
// 主程序只保存只读副本，nav.db 仍是唯一真相源。
type NavSiteGroup struct {
	ID    int64        `json:"id"`
	Name  string       `json:"name"`
	Sites []SearchItem `json:"sites"`
}

// PluginSearchRequest 主程序下发给插件的搜索请求（RPC "search" / HTTP /app/search 共用）
type PluginSearchRequest struct {
	Query string `json:"query"`
	Limit int    `json:"limit"`
}

// PluginSearchResponse 插件搜索响应
type PluginSearchResponse struct {
	Items []SearchItem `json:"items"`
}

// IndexStatus 搜索索引状态
type IndexStatus struct {
	IsBuilt              bool      `json:"is_built"`
	TotalFiles           int       `json:"total_files"`
	SortedWordsCount     int       `json:"sorted_words_count"`
	FileIDToPathCount    int       `json:"file_id_to_path_count"`
	RebuildStatus        string    `json:"rebuild_status"`
	LastRebuildTime      string    `json:"last_rebuild_time"`
	Progress             int       `json:"progress"`
	CurrentFile          string    `json:"current_file"`
	ErrorMessage         string    `json:"error_message"`
	Version              int       `json:"version"`
	MinCompatibleVersion int       `json:"min_compatible_version"`
	LastRebuild          time.Time `json:"last_rebuild"`
	// 向量索引状态
	VectorStatus      string `json:"vector_status"`       // idle, initializing, building, merging, completed, failed
	VectorCount       int    `json:"vector_count"`        // 已索引向量总数（文本 + 图片 + 音视频切片）
	VectorTextCount   int    `json:"vector_text_count"`   // 其中：文本文件级向量数（进度/ETA 计算口径）
	VectorImageCount  int    `json:"vector_image_count"`  // 其中：图片（CLIP）向量数
	VectorMediaCount  int    `json:"vector_media_count"`  // 其中：音视频（EG2 切片）向量数
	VectorTotal       int    `json:"vector_total"`        // 待索引总数（文本口径）
	VectorStatusError string `json:"vector_status_error"` // 向量失败原因
	VectorPhase       string `json:"vector_phase"`        // 当前阶段描述文本（前端直接展示）
	// 向量索引进度可视化扩展（v1.1 Layer 2/4，GetVectorStatusDetail 贯通到前端）
	VectorBatchNo        int     `json:"vector_batch_no"`        // 当前批次号（1 起）
	VectorTotalBatches   int     `json:"vector_total_batches"`   // 总批次数
	VectorRemainingFiles int     `json:"vector_remaining_files"` // 剩余文件数（building 时 = total - count）
	VectorSpeedPerMin    float64 `json:"vector_speed_per_min"`   // 索引速度（文件/分钟，滑动窗口 120s）
	VectorEtaSeconds     int     `json:"vector_eta_seconds"`     // 预计剩余秒数（-1 = 计算中）
	VectorStartedAtMs    int64   `json:"vector_started_at_ms"`   // 本轮构建起点（毫秒时间戳，0 = 未知）
	// 基础语义检索就绪（P0 极速通道完成即置位）：前端在 building 期间据此提示"可以先提问"
	VectorBasicReady   bool  `json:"vector_basic_ready"`
	VectorBasicReadyAt int64 `json:"vector_basic_ready_at"` // Unix 秒；0=未就绪
	// PushedSites 用户手动从网址导航推送到主程序的站点快照数量。
	// 该快照独立于文件索引：即使索引文件数为 0、插件未运行，搜索仍应可用。
	PushedSites int `json:"pushed_sites"`
}

// StreamConfig 流式对话与性能配置（全链路架构重构新增）
type StreamConfig struct {
	EnablePerfV2        bool `json:"enable_perf_v2"`        // 性能优化 V2 总开关（一键回滚）
	EnableStreamV2      bool `json:"enable_stream_v2"`      // 真流式总开关（Phase 3+）
	EnableRAGCache      bool `json:"enable_rag_cache"`      // 向量检索缓存开关
	EnableSearchCache   bool `json:"enable_search_cache"`   // 混合搜索结果缓存开关
	MaxToolRounds       int  `json:"max_tool_rounds"`       // 工具调用最大轮次（默认8）
	ContextWindowRounds int  `json:"context_window_rounds"` // 上下文滑动窗口轮数（默认4）
	HTTPPoolSize        int  `json:"http_pool_size"`        // HTTP连接池大小（默认10）
	HTTPIdleTimeout     int  `json:"http_idle_timeout"`     // HTTP空闲连接超时秒数（默认90）
	SearchCacheTTLMin   int  `json:"search_cache_ttl_min"`  // 搜索缓存 TTL（分钟，默认5）
	SearchCacheCapacity int  `json:"search_cache_capacity"` // 搜索缓存容量（默认256）
}

// FCStatusEvent FC 循环状态事件（推送至前端，用于实时进度展示）
type FCStatusEvent struct {
	Step      string `json:"step"`      // 当前步骤标识：thinking/searching/reading/generating/error
	Message   string `json:"message"`   // 可读状态描述
	Timestamp int64  `json:"timestamp"` // Unix 毫秒时间戳
	Duration  int64  `json:"duration"`  // 当前步骤已耗时（毫秒）
	Round     int    `json:"round"`     // 当前 FC 轮次（0-based）
	ToolName  string `json:"tool_name"` // 当前执行的工具名（空表示非工具执行阶段）
}

// DefaultStreamConfig 返回默认流式配置
func DefaultStreamConfig() StreamConfig {
	return StreamConfig{
		EnablePerfV2:        false,
		EnableStreamV2:      false,
		EnableRAGCache:      false,
		EnableSearchCache:   false,
		MaxToolRounds:       8,
		ContextWindowRounds: 4,
		HTTPPoolSize:        10,
		HTTPIdleTimeout:     90,
		SearchCacheTTLMin:   5,
		SearchCacheCapacity: 256,
	}
}

// AppConfig 应用配置
type AppConfig struct {
	FirstRun        bool            `json:"first_run"`
	IndexPaths      IndexPathConfig `json:"index_paths"`
	IndexStrategy   string          `json:"index_strategy"`
	ThreadCount     int             `json:"thread_count"`
	Database        DatabaseConfig  `json:"database"`
	WatcherEnabled  bool            `json:"watcher_enabled"`
	WatcherInterval int             `json:"watcher_interval"`
	WatcherPaths    []string        `json:"watcher_paths"`
	// WatcherExcludes 用户自定义监控排除规则（通配符），命中者不进入索引与监控日志。
	// 需随配置持久化，否则重启后规则丢失（此前缺失该字段导致前端写入被丢弃）。
	WatcherExcludes []string     `json:"watcher_excludes"`
	HybridSearch    HybridConfig `json:"hybrid_search"`
	// SearchHeat 搜索热度（冷热分离阶段一）：曝光/打开信号 → Pebble 热度 → 插件热清单。
	// 默认关闭，关闭时与历史行为完全一致（不记录、不下发热清单）。
	SearchHeat HeatConfig `json:"search_heat"`
	// SearchResultBias 文件级隐式反馈重排（一期）。
	// 指针用于区分「老配置缺节点」（nil → 默认开启）与「用户显式关闭」（Enabled=false）。
	SearchResultBias     *ResultBiasConfig `json:"search_result_bias,omitempty"`
	AutoAnalyze          bool              `json:"auto_analyze"`
	Stream               StreamConfig      `json:"stream"` // 流式对话配置
	IndexCheckpointPath  string            `json:"index_checkpoint_path"`
	IndexCheckpointCount int               `json:"index_checkpoint_count"`
	// IndexCheckpoints 盘级索引断点（key=盘符如 "C:"，value=该盘最后确认落盘的文件路径）。
	// 首次自动索引中断后，重启续扫按此从断点位置继续；全量跑完即清空。
	IndexCheckpoints map[string]string `json:"index_checkpoints,omitempty"`
	ConfigVersion        int               `json:"config_version"`
	AIConsent            bool              `json:"ai_consent"` // AI 使用条款同意状态（应用级配置，不依赖插件）

	// ===== 隐私政策授权（合规：全局首次同意 + AI/商城分项 opt-in） =====
	PrivacyPolicyVersion     string `json:"privacy_policy_version"`      // 已同意的隐私政策版本（空=未全局同意）
	PrivacyGlobalConsentedAt int64  `json:"privacy_global_consented_at"` // 全局同意 Unix 毫秒时间戳
	PrivacyAIConsentedAt     int64  `json:"privacy_ai_consented_at"`     // AI 分项授权 Unix 毫秒时间戳
	PrivacyStoreConsentedAt  int64  `json:"privacy_store_consented_at"`  // 商城分项授权 Unix 毫秒时间戳
	// PrivacyDeclinedAt 用户明确拒绝全局隐私政策的 Unix 毫秒时间戳（0=未拒绝过）。
	// 与「未同意」区分：拒绝后进入受限模式，启动时不再反复弹窗，用户可在设置中重新同意。
	PrivacyDeclinedAt int64 `json:"privacy_declined_at"`

	// BriefingEnabled 是否在消息中心展示「每日简报」。
	// 默认关闭（bool 零值 false），由用户在「设置 → 通知」中手动开启。
	BriefingEnabled bool `json:"briefing_enabled"`

	// Notify 通知中心设置（Phase 1：主程序内闭环）。
	// 零值经 Normalize 补齐为「默认开启 + 勿扰关闭 + 进度不入库」。
	Notify NotifySettings `json:"notify"`

	// CloseBehavior 用户记住的关闭行为："exit"=直接退出 / "tray"=最小化托盘 / ""=每次询问。
	// 必须随配置持久化，否则「记住选择」重启后失效、每次退出都弹确认框。
	CloseBehavior string `json:"close_behavior"`
}

// HeatConfig 搜索热度配置（冷热分离阶段一）
// 热度量纲是"加权次数/平均间隔"，绝对值难以标定，因此准入用分位数（HotQuantile）自适应，
// HotListLimit 再兜一层上限；样本不足 200 条时退化为全部视为热（避免冷启动无热区）。
type HeatConfig struct {
	Enabled             bool    `json:"enabled"`
	K                   int     `json:"k"`                     // 每条保留的最近事件数（LRU-K）
	HalfLifeDays        float64 `json:"half_life_days"`        // 热度衰减半衰期（天）
	FlushIntervalSec    int     `json:"flush_interval_sec"`    // 脏条目定时落盘间隔（秒）
	FlushDirtyThreshold int     `json:"flush_dirty_threshold"` // 脏条目数达到该值立即落盘
	MaxEntries          int     `json:"max_entries"`           // 全局条目上限（超出按分数淘汰）
	HotListLimit        int     `json:"hot_list_limit"`        // 下发给插件的热清单上限
	HotQuantile         float64 `json:"hot_quantile"`          // 热区准入分位数（0.80 = Top 20%）
	ExposureTopN        int     `json:"exposure_top_n"`        // 每次搜索计入曝光的条数
	ExposureWeight      float64 `json:"exposure_weight"`       // 曝光信号权重
	OpenWeight          float64 `json:"open_weight"`           // 打开信号权重
}

// DefaultHeatConfig 热度默认配置（关闭态；用户开启后按此参数运行）
func DefaultHeatConfig() HeatConfig {
	return HeatConfig{
		Enabled:             false,
		K:                   10,
		HalfLifeDays:        7,
		FlushIntervalSec:    300,
		FlushDirtyThreshold: 500,
		MaxEntries:          50000,
		HotListLimit:        5000,
		HotQuantile:         0.80,
		ExposureTopN:        5,
		ExposureWeight:      0.1,
		OpenWeight:          1.0,
	}
}

// Normalize 归一化非法/缺失字段（老配置文件新增节点时全部为零值）
func (c HeatConfig) Normalize() HeatConfig {
	d := DefaultHeatConfig()
	if c.K > 0 && c.K <= 100 {
		d.K = c.K
	}
	if c.HalfLifeDays > 0 {
		d.HalfLifeDays = c.HalfLifeDays
	}
	if c.FlushIntervalSec > 0 {
		d.FlushIntervalSec = c.FlushIntervalSec
	}
	if c.FlushDirtyThreshold > 0 {
		d.FlushDirtyThreshold = c.FlushDirtyThreshold
	}
	if c.MaxEntries > 0 {
		d.MaxEntries = c.MaxEntries
	}
	if c.HotListLimit > 0 {
		d.HotListLimit = c.HotListLimit
	}
	if c.HotQuantile >= 0.5 && c.HotQuantile <= 0.99 {
		d.HotQuantile = c.HotQuantile
	}
	if c.ExposureTopN > 0 {
		d.ExposureTopN = c.ExposureTopN
	}
	if c.ExposureWeight > 0 {
		d.ExposureWeight = c.ExposureWeight
	}
	if c.OpenWeight > 0 {
		d.OpenWeight = c.OpenWeight
	}
	d.Enabled = c.Enabled
	return d
}

// ResultBiasConfig 文件级隐式反馈重排配置（一期）。
// Enabled 是总开关：关闭后不采集事件、不参与重排，行为完全回到接入前的现状（排查/回滚用）。
// QuickCloseMs 是「打开后立刻关闭」的判定阈值，前端据此上送 quick_close（默认 3000ms）。
type ResultBiasConfig struct {
	Enabled      bool `json:"enabled"`
	QuickCloseMs int  `json:"quick_close_ms"`
}

// DefaultQuickCloseMs 秒关默认阈值（一期统一 3s，不按文件类型区分）。
const DefaultQuickCloseMs = 3000

// DefaultResultBiasConfig 文件级重排默认配置（默认开启；无反馈时行为与现状一致）。
func DefaultResultBiasConfig() ResultBiasConfig {
	return ResultBiasConfig{Enabled: true, QuickCloseMs: DefaultQuickCloseMs}
}

// Normalize 归一化非法/缺失字段：阈值只在 (0, 60000] 内接受，其余回落默认 3000ms。
func (c ResultBiasConfig) Normalize() ResultBiasConfig {
	d := DefaultResultBiasConfig()
	d.Enabled = c.Enabled
	if c.QuickCloseMs > 0 && c.QuickCloseMs <= 60000 {
		d.QuickCloseMs = c.QuickCloseMs
	}
	return d
}

// 混合搜索融合参数默认值（C2/C3）：迁移与默认配置共用，避免两处硬编码漂移。
const (
	// DefaultFilenameTierGamma 文件名档位第三路榜单权重默认值
	DefaultFilenameTierGamma = 0.2
	// DefaultSemanticRelativeRatio 语义相对质量闸默认比例。
	// 0.75 → 0.85：只保留接近本轮最高分（85% 以上）的语义命中，
	// 避免"第一名相关、后几名同主题泛化"的文档凑数污染 RRF 榜单。
	DefaultSemanticRelativeRatio = 0.85
	// DefaultRelevanceGateScore 检索相关性熔断阈值：Top1 语义相似度低于该值即视为
	// 「未命中本地知识库」，AI 不再把低分素材塞进上下文，改用通用知识作答。
	// 0.45→0.6：0.30~0.45 的跨领域噪声带只需路径蹭到关键词就能漏进门控被强行
	// 嫁接（实测问无人机答出智能马桶），对齐规范「低于 0.6 的召回不得喂给 AI」。
	DefaultRelevanceGateScore = 0.6
)

// HybridConfig 混合搜索配置
type HybridConfig struct {
	Enabled bool    `json:"enabled"`
	Alpha   float64 `json:"alpha"`
	Beta    float64 `json:"beta"`
	TopK    int     `json:"top_k"`
	// FusionMode 混合融合算法（P3-9：RRF 融合主链默认）：
	//   ""（未配置，等价 rrf）| "rrf"（倒数排名融合，主链默认）| "weighted"（传统加权线性融合）。
	// RRF 不直接比较 BM25 与余弦相似度两个异构分数域，而是按各自榜单的相对排名
	// 以 1/(k+rank) 贡献叠加，双路命中的文档天然靠前，融合更稳健；
	// alpha/beta 在两种算法下都作为关键词/语义两路的贡献权重（滑块语义不变）。
	FusionMode string `json:"fusion_mode"`
	// MinSemanticQueryLen 语义搜索最小查询长度（按 rune 计）。
	// 查询字符数 < 该值时一律纯 FTS5，不发起语义搜索（短查询优化，消灭无意义语义计算）。
	// 默认 2：「架构」「支付」「登录」这类 2 字专业名词是核心查询，必须允许走混合检索；
	// 仅 1 字符（含纯标点）才退化为纯 FTS5。
	// <=0 视为未配置，按默认值 2 处理。
	MinSemanticQueryLen int `json:"min_semantic_query_len"`
	// SemanticWaitMs 语义合并宽限期（毫秒）：关键词完成后等待该时长让语义结果到达再合并。
	// 实测语义搜索（插件 ONNX 嵌入）耗时约 0.5~1.35s，默认 1200ms 覆盖绝大多数场景；
	// 超过宽限期立即返回关键词结果（毫秒级快速路径不受影响），后台语义结果缓存供相同查询复用。
	// <=0 视为未配置，按默认 1200ms 处理。
	SemanticWaitMs int `json:"semantic_wait_ms"`
	// FilenameTierGamma 文件名档位第三路榜单权重（C3）：tier=2/1 依次成榜，
	// 按 gamma/(k+归一化名次) 加分，不再融合后整体重排（避免覆盖 RRF 单调序）。
	// 默认 0.2（最大贡献约 0.0033，相当于单通道第 20 名量级）；<=0 表示关闭该路。
	FilenameTierGamma float64 `json:"filename_tier_gamma"`
	// SemanticRelativeRatio 语义相对质量闸（C2）：保留 score >= max(地板值, 该比例×榜首分)
	// 的命中，剪掉尾部邻居。默认 0.75；<=0 表示不按相对比例剪枝（仅保留绝对地板）。
	SemanticRelativeRatio float64 `json:"semantic_relative_ratio"`
	// ExactHitFastReturn 精确文件名命中秒回（C7）：关键词 Top5 内出现 tier=2 时立即返回，
	// 语义后台完成后再经 backfill 尾部追加。默认 true。
	ExactHitFastReturn bool `json:"exact_hit_fast_return"`
	// RelevanceGateScore 相关性熔断阈值（RAG 侧生效）：语义 Top1 相似度低于该值时，
	// AI 判定「本地知识库未命中」，不注入低分素材，改用通用知识回答。
	// 语义分数区间参考 bge-small-zh：0.50~0.68 为正常召回；默认 0.45。
	// <=0 视为未配置，按 DefaultRelevanceGateScore 处理；要关闭熔断请显式设极小值（如 0.01）。
	RelevanceGateScore float64 `json:"relevance_gate_score"`
}

// IndexPathConfig 索引路径配置
type IndexPathConfig struct {
	Desktop   bool     `json:"desktop"`
	Documents bool     `json:"documents"`
	Pictures  bool     `json:"pictures"`
	Videos    bool     `json:"videos"`
	Custom    []string `json:"custom"`
}

// DatabaseConfig 数据库配置
type DatabaseConfig struct {
	Path      string `json:"path"`
	CacheSize int    `json:"cache_size"`
}

// DatabaseBackup 数据库损坏自动备份信息（4-3: 供前端人工修复入口展示）
type DatabaseBackup struct {
	Path      string    `json:"path"`
	Name      string    `json:"name"`
	SizeBytes int64     `json:"size_bytes"`
	Modified  time.Time `json:"modified"`
}

// NewDefaultAppConfig 创建默认配置
func NewDefaultAppConfig() *AppConfig {
	return &AppConfig{
		FirstRun: true,
		IndexPaths: IndexPathConfig{
			Desktop:   true,
			Documents: true,
			Pictures:  true,
			Videos:    true,
			Custom:    []string{},
		},
		IndexStrategy: "parallel",
		ThreadCount:   4,
		Database: DatabaseConfig{
			Path:      "./data",
			CacheSize: 64,
		},
		WatcherEnabled:  false,
		WatcherInterval: 5,
		WatcherPaths:    []string{},
		WatcherExcludes: []string{},
		HybridSearch: HybridConfig{
			Enabled:               false,
			Alpha:                 0.5,
			Beta:                  0.5,
			TopK:                  10,
			FusionMode:            "rrf",
			MinSemanticQueryLen:   2,
			FilenameTierGamma:     DefaultFilenameTierGamma,
			SemanticRelativeRatio: DefaultSemanticRelativeRatio,
			ExactHitFastReturn:    true,
			RelevanceGateScore:    DefaultRelevanceGateScore,
		},
		Stream:        DefaultStreamConfig(),
		SearchHeat:    DefaultHeatConfig(),
		Notify:        DefaultNotifySettings(),
		ConfigVersion: 1,
	}
}

// Timer 性能计时器
type Timer struct {
	start int64
}

// NewTimer 创建计时器
func NewTimer() *Timer {
	return &Timer{
		start: time.Now().UnixMilli(),
	}
}

// ElapsedMilliseconds 获取经过的毫秒数
func (t *Timer) ElapsedMilliseconds() int64 {
	return time.Now().UnixMilli() - t.start
}

// Response 统一响应格式
type Response struct {
	Code int         `json:"code"`
	Msg  string      `json:"msg"`
	Data interface{} `json:"data"`
	Took int64       `json:"took"`
}

// 错误码常量（Deprecated：HTTP 层兼容遗留码，仅服务端既有 HTTP 接口返回体沿用）
//
// ⚠️ 错误码真源已迁移至 internal/errors（single source of truth）：
//   - 新码一律定义在 internal/errors/codes.go，遵循「层级前缀 + 模块偏移 + 序号」
//   - 前端码表由 cmd/tools/errorsgen 从真源生成，禁止手抄
//   - 本组常量不再新增；语义等价项见 internal/errors 的 CodeXxx（1/2/3/4/5/6/99）
//
// 保留原因：Wails 绑定的 Response.Code 字段与既有 HTTP 响应体仍在使用这些值，
// 全量替换属独立改造，不在本次错误码治理范围内。
const (
	CodeSuccess            = 0
	CodeIndexingInProgress = 1
	CodeInvalidParameter   = 2
	CodeIndexNotReady      = 3
	CodeDatabaseError      = 4
	CodeFileNotFound       = 5
	CodePermissionDenied   = 6
	CodeUnknownError       = 99
)

// NewSuccessResponse 创建成功响应
func NewSuccessResponse(data interface{}, took int64) *Response {
	return &Response{
		Code: CodeSuccess,
		Msg:  "success",
		Data: data,
		Took: took,
	}
}

// NewErrorResponse 创建错误响应
func NewErrorResponse(code int, msg string) *Response {
	return &Response{
		Code: code,
		Msg:  msg,
		Data: nil,
		Took: 0,
	}
}

// ChatMessage 聊天消息
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatRequest AI对话请求
type ChatRequest struct {
	Messages []ChatMessage `json:"messages"`
}

// ChatResponse AI对话响应
type ChatResponse struct {
	Reply      string      `json:"reply"`
	References []Reference `json:"references,omitempty"`
	Confidence float64     `json:"confidence,omitempty"`
}

// AnalyzeRequest 分析请求
type AnalyzeRequest struct {
	FilePaths []string `json:"file_paths"`
	Query     string   `json:"query"`
}

// PreviewInfo 文件预览信息
type PreviewInfo struct {
	CanPreview bool   `json:"can_preview"`
	FileType   string `json:"file_type"`
	Category   string `json:"category"`
	MimeType   string `json:"mime_type"`
	Size       int64  `json:"size"`
	Name       string `json:"name"`
	Path       string `json:"path"`
}

// PreviewData 文件预览数据
type PreviewData struct {
	CanPreview bool   `json:"can_preview"`
	Category   string `json:"category"`
	MimeType   string `json:"mime_type"`
	Content    string `json:"content"`
	Name       string `json:"name"`
	Size       int64  `json:"size"`
	Error      string `json:"error,omitempty"`
	TextLines  int    `json:"text_lines,omitempty"`
	// MediaBaseDir 相对媒体基准目录（category=markdown 时使用）：
	// 正文里的 images/a.png 等相对引用以此为基准解析，知识库页与统一预览共用。
	MediaBaseDir string `json:"media_base_dir,omitempty"`
}

// Chunk 文档分块
type Chunk struct {
	ID       string    `json:"id"`
	DocID    string    `json:"doc_id"`
	KBID     string    `json:"kb_id"`
	Content  string    `json:"content"`
	Position int       `json:"position"`
	Tokens   int       `json:"tokens"`
	Metadata ChunkMeta `json:"metadata"`
}

// ChunkMeta 分块元数据
type ChunkMeta struct {
	Title string `json:"title,omitempty"`
	// DocTitle 文档展示标题：manual 推送文档为推送方标题（如笔记原标题），
	// 文件型文档为空。展示层优先用它，避免退化成 KB 内部路径（notes-<时间戳>.txt）。
	DocTitle   string `json:"doc_title,omitempty"`
	SourceFile string `json:"source_file"`
	LineStart  int    `json:"line_start"`
	LineEnd    int    `json:"line_end"`
}

// ChunkRecord 主索引切片正文（SQLite file_chunks 表一行）。
// 与向量索引共用 (file_id, chunk_index) 定位，实现「文本切片 ↔ 同页图片/同时段帧向量」
// 的原子绑定：page_num / ts_start_ms / ts_end_ms 同时描述文本与视觉切片，检索命中时可合并返回。
type ChunkRecord struct {
	// FileID 文件标识（与向量索引 file_id 一致）
	FileID string `json:"file_id"`
	// ChunkIndex 文件内切片序号（与向量索引 chunk_index 一致，从 0 起）
	ChunkIndex int `json:"chunk_index"`
	// Text 切片正文
	Text string `json:"text"`
	// PageNum 文档页码（1 起；0 表示未知）
	PageNum int `json:"page_num"`
	// TSStartMs / TSEndMs 音视频或画面切片的起止时间（毫秒；0 表示未知）
	TSStartMs int64 `json:"ts_start_ms"`
	TSEndMs   int64 `json:"ts_end_ms"`
	// Source 切片来源：text|ocr|asr|subtitle|frame|slide
	Source string `json:"source"`
	// UpdatedAt 最近写入时间（Unix 毫秒）
	UpdatedAt int64 `json:"updated_at,omitempty"`
}

// ChunkHit 切片检索命中项。
// Score 为 FTS5 BM25 取负（越大越相关），仅用于同一次关键词检索内部排序，
// 与向量相似度（0~1）不是同一量纲，不可混用。
type ChunkHit struct {
	ChunkRecord
	Score float64 `json:"score"`
}

// Reference 检索引用
type Reference struct {
	Index      int    `json:"index"`
	SourceFile string `json:"source_file"`
	// Title 文档展示标题（manual 推送文档为原标题）；为空时前端回退到 source_file 基名
	Title     string  `json:"title,omitempty"`
	ChunkID   string  `json:"chunk_id"`
	Content   string  `json:"content"`
	Score     float64 `json:"score"`
	LineStart int     `json:"line_start"`
	LineEnd   int     `json:"line_end"`
}

// LLM 永久性错误定义（供主程序和插件共用，遵循依赖倒置原则）
//
// 命名带 Perm 前缀以区别于 internal/errors 的同名"错误码"常量：
//   - model.PermErrXxx 是 error 值（error 链判定用，IsPermanentError/errors.Is）
//   - errors.ErrXxx 是 int 错误码（跨进程传递 + 前端展示用，20702/20703/20704）
//
// 两者语义相关但类型不同，切勿混用。
var (
	// PermErrBalanceInsufficient API 账户余额不足
	PermErrBalanceInsufficient = NewPermanentError("API 账户余额不足，请充值后重试")
	// PermErrAuthFailed API 认证失败
	PermErrAuthFailed = NewPermanentError("API 认证失败，请检查 API Key 是否正确")
	// PermErrRateLimited API 请求频率超限
	PermErrRateLimited = NewPermanentError("API 请求频率超限，请稍后重试")
)

// PermanentError 永久性错误（不可重试）
type PermanentError struct {
	message string
}

// NewPermanentError 创建永久性错误
func NewPermanentError(message string) *PermanentError {
	return &PermanentError{message: message}
}

// Error 实现error接口
func (e *PermanentError) Error() string {
	return e.message
}

// IsPermanentError 判断错误是否为永久性错误（不可重试）
func IsPermanentError(err error) bool {
	_, ok := err.(*PermanentError)
	if !ok {
		// 也检查 errors.Is 链
		return errors.Is(err, PermErrBalanceInsufficient) || errors.Is(err, PermErrAuthFailed)
	}
	return true
}

// ===== 智能化阶梯四：智能晨报 + 关联推荐 =====

// BriefingGroup 简报聚合项（按目录 / 按扩展名）
type BriefingGroup struct {
	// Label 展示名：目录路径（如 D:\工作\项目A）或扩展名（如 .docx）
	Label string `json:"label"`
	// Count 条目数
	Count int `json:"count"`
}

// BriefingFile 关联推荐文件项（由关键词检索结果 + 时间新鲜度排序得到）
type BriefingFile struct {
	Path string `json:"path"`
	Name string `json:"name"`
	// Extension 扩展名（小写，含点）
	Extension string `json:"extension"`
	Size      int64  `json:"size"`
	// ModifiedTime 文件修改时间（Unix 毫秒）
	ModifiedTime int64 `json:"modified_time"`
	// Reason 推荐理由码（前端按码出多语言文案）：recent7 / recent30 / older
	Reason string `json:"reason"`
}

// Briefing 智能晨报（复用文件监控事件流的活动台账聚合，零索引扫描）
type Briefing struct {
	GeneratedAt int64  `json:"generated_at"`
	Date        string `json:"date"`
	// Monitoring 文件监控是否正在运行（false 时活动数据可能不完整，前端需明示）
	Monitoring bool `json:"monitoring"`
	// HasData 台账是否有任何活动记录（区分「监控未开启」与「运行期间确实没变化」）
	HasData bool `json:"has_data"`
	// 今日与昨日的活动计数（新增 / 修改 / 删除）
	TodayCreated   int             `json:"today_created"`
	TodayModified  int             `json:"today_modified"`
	TodayDeleted   int             `json:"today_deleted"`
	YesterCreated  int             `json:"yester_created"`
	YesterModified int             `json:"yester_modified"`
	YesterDeleted  int             `json:"yester_deleted"`
	Dirs           []BriefingGroup `json:"dirs"`
	Exts           []BriefingGroup `json:"exts"`
}

// ===== 通知中心（小铃铛消息队列） =====

// Notification 通知中心消息（本机持久化，按时间倒序展示）
//
// 三轴分类（见 docs/01-架构设计/系统架构/通知中心分类分级与消息中心_v1.0.md）：
//   - source 表达业务来源（决定 Tab 与分类开关）
//   - priority 表达打扰程度（1 静默 / 2 弱触达 / 3 强触达）
//   - lifecycle 表达前端交互（actionable / informational / progress）
type Notification struct {
	ID string `json:"id"`
	// Kind 旧字段（兼容 JSON 迁移）：official=官方推送 / system=系统通知
	Kind string `json:"kind,omitempty"`
	// Source 业务来源：system | official | todo | plugin:<id>
	Source string `json:"source"`
	// Category 语义严重度：alert / warning / info / progress
	Category string `json:"category"`
	// Priority 打扰程度：1 静默 / 2 弱触达 / 3 强触达
	Priority int `json:"priority"`
	// Lifecycle 生命周期：actionable / informational / progress
	Lifecycle string `json:"lifecycle"`
	// EventKey 语义事件键（策略表匹配用），如 vector.index.failed
	EventKey string `json:"event_key,omitempty"`
	// GroupKey 进度/摘要合并键
	GroupKey string `json:"group_key,omitempty"`
	Title    string `json:"title"`
	// Content 正文（纯文本，可空）
	Content string `json:"content"`
	// Link 应用内路由（Phase 1 只接受内部路由，禁止外部 URL）
	Link string `json:"link,omitempty"`
	// Action 可操作按钮（actionable 生命周期使用）
	Action *NotificationAction `json:"action,omitempty"`
	// Progress 进度百分比（0-100，仅 progress 生命周期）
	Progress int `json:"progress,omitempty"`
	// Occurrences 合并次数（防抖合并后累加）
	Occurrences int `json:"occurrences,omitempty"`
	// Level 旧字段（兼容前端配色）：info / warning / error
	Level string `json:"level,omitempty"`
	// CreatedAt 创建时间（Unix 毫秒）
	CreatedAt int64 `json:"created_at"`
	// UpdatedAt 最后更新时间（Unix 毫秒）
	UpdatedAt int64 `json:"updated_at,omitempty"`
	// Read 是否已读
	Read bool `json:"read"`
	// ReadAt 已读时间（Unix 毫秒）
	ReadAt int64 `json:"read_at,omitempty"`
	// ScheduledAt 定时提醒触发时间（>0 表示待派发）
	ScheduledAt int64 `json:"scheduled_at,omitempty"`
	// ExpiresAt 过期时间（Unix 毫秒，0=按全局保留策略）
	ExpiresAt int64 `json:"expires_at,omitempty"`
	// Status scheduled | sent | suppressed
	Status string `json:"status,omitempty"`
}

// NotificationAction 通知上的应用内操作（不承载外部链接，避免钓鱼）
type NotificationAction struct {
	// Type 操作类型：navigate=跳转应用内路由
	Type string `json:"type"`
	// Target 应用内路由，如 settings.index
	Target string `json:"target,omitempty"`
	// Label i18n key 或纯文本按钮文案
	Label string `json:"label,omitempty"`
}

// ===== 通知中心设置 =====

// NotifySettings 通知中心设置（随 AppConfig 持久化）。
type NotifySettings struct {
	// Initialized 区分「老配置缺失」与「用户主动关闭」：
	// 老配置反序列化后为 false，此时用默认值补齐；用户保存后恒为 true。
	Initialized bool `json:"initialized"`
	// MasterEnabled 通知总开关（默认开启）
	MasterEnabled bool `json:"master_enabled"`
	// NativeEnabled 是否允许系统原生通知（默认开启）
	NativeEnabled bool `json:"native_enabled"`
	// SourceSwitches 来源分类开关：system/official/todo/plugin 四个键（默认全开）
	SourceSwitches map[string]bool `json:"source_switches"`
	// QuietHours 勿扰时段（默认关闭）
	QuietHours QuietHoursSettings `json:"quiet_hours"`
	// ProgressEnabled 是否把进度写入铃铛（默认关闭）
	ProgressEnabled bool `json:"progress_enabled"`
	// DailyCapPerPlugin 每插件每日通知上限（默认 200）
	DailyCapPerPlugin int `json:"daily_cap_per_plugin"`
}

// QuietHoursSettings 勿扰时段设置。
type QuietHoursSettings struct {
	Enabled bool `json:"enabled"`
	// Start/End 本地时间 HH:MM；跨夜时段（如 22:00–08:00）由判断逻辑处理
	Start string `json:"start"`
	End   string `json:"end"`
	// AllowStrong P3 强提醒是否穿透勿扰（默认允许）
	AllowStrong bool `json:"allow_strong"`
}

// DefaultNotifySettings 通知中心默认设置（勿扰关闭、进度不入库、P3 穿透允许）。
func DefaultNotifySettings() NotifySettings {
	return NotifySettings{
		Initialized:       true,
		MasterEnabled:     true,
		NativeEnabled:     true,
		SourceSwitches:    map[string]bool{"system": true, "official": true, "todo": true, "plugin": true},
		QuietHours:        QuietHoursSettings{Enabled: false, Start: "22:00", End: "08:00", AllowStrong: true},
		ProgressEnabled:   false,
		DailyCapPerPlugin: 200,
	}
}

// Normalize 补齐缺失字段并修正非法值（老配置反序列化后全部为零值）。
func (n NotifySettings) Normalize() NotifySettings {
	if !n.Initialized {
		return DefaultNotifySettings()
	}
	d := DefaultNotifySettings()
	if n.SourceSwitches == nil {
		n.SourceSwitches = d.SourceSwitches
	} else {
		for _, key := range []string{"system", "official", "todo", "plugin"} {
			if _, ok := n.SourceSwitches[key]; !ok {
				n.SourceSwitches[key] = true
			}
		}
	}
	if n.QuietHours.Start == "" {
		n.QuietHours.Start = d.QuietHours.Start
	}
	if n.QuietHours.End == "" {
		n.QuietHours.End = d.QuietHours.End
	}
	if n.DailyCapPerPlugin <= 0 {
		n.DailyCapPerPlugin = d.DailyCapPerPlugin
	}
	return n
}

// SourceSwitchKey 把具体 source 归一为分类开关键（plugin:<id> → plugin）。
func SourceSwitchKey(source string) string {
	if len(source) >= 7 && source[:7] == "plugin:" {
		return "plugin"
	}
	switch source {
	case "official", "todo", "system":
		return source
	default:
		return "system"
	}
}
