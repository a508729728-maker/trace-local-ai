package service

// 本文件定义 kernel 对外暴露的服务子系统「消费侧接口」（P3-7 C3：kernel 依赖注入收敛）。
// 遵循 P3-6「接口与实现同包」先例：接口就近放在具体实现所在包（service），
// 由 internal/kernel 的 GetXxx() 以接口类型返回，供 internal/app 层 Wails 服务构造注入消费。
// 方法集 = app 层实际调用方法并集（编译器报错补齐）；仅收敛依赖方向，不改变运行行为。
// 编译期断言见 internal/kernel/contracts.go。

import "github.com/a508729728-maker/trace-local-ai/internal/model"

// SearchServicePort 搜索服务消费侧接口（internal/app.SearchService / IndexService 调用面并集）
type SearchServicePort interface {
	Search(req *model.SearchRequest) *model.SearchResult
	// SearchMedia 主程序统一媒体检索（图片走向量语义，视频/音频走文件名关键词）
	SearchMedia(req *model.MediaSearchRequest) *model.MediaSearchResult
	GetSearchCacheStats() (hits int64, misses int64, size int)
	SemanticCacheStats() (hits, misses int64)
	GetHistory(limit int) ([]string, error)
	ClearHistory() error
	RemoveHistory(query string) error
	OpenFile(path string) error
	OpenFolder(path string) error
	// OpenURL 拉起系统默认浏览器打开网址（聚合搜索 url 结果激活）
	OpenURL(rawURL string) error
	// ActivateSearchItem 聚合搜索结果统一激活（open_url/open_file/open_note 分发）
	ActivateSearchItem(item model.SearchItem) error
	IsReady() bool
	CopyPath(path string) (string, error)
	CopyFileName(path string) (string, error)
	// ClassifyIntent 统一搜索框意图路由（url/path/action/question/unknown），纯本地规则
	ClassifyIntent(query string) string
	// RecordSearchFeedback 记录搜索结果反馈（👍/👎/点击），本地聚合计数用于动态调权
	RecordSearchFeedback(req model.SearchFeedbackRequest) error
	// RecordSearchEvent 记录普通/语义搜索的隐式行为事件（一期），驱动文件级轻量重排
	RecordSearchEvent(req model.SearchEventRequest) error
	GetFileCount() (int, error)
	IsIndexBuilding() bool
	// BuildIndexIncremental 全量索引写入 Pebble 后补建 FTS（按 FTSIndexed 状态位只补新文件）
	BuildIndexIncremental()
}

// IndexServicePort 索引服务消费侧接口（internal/app.IndexService / 根目录 test_mode.go 调用面并集）
type IndexServicePort interface {
	ExecuteIndex(req *model.IndexRequest) (*model.IndexResult, error)
	GetStatus() (bool, error)
	Cancel() error
	IsIndexing() bool
	ClearAllData()
	// ReserveIndexing / CancelReservedIndexing 预占互斥槽位：ForceRebuild 先抢锁再清库，
	// 避免「索引进行中清空全库 + 请求被拒」留下空索引（BIZ-001）。
	ReserveIndexing() bool
	CancelReservedIndexing()
	// GetIndexStatusSnapshot 聚合索引状态快照（app 层 GetIndexStatus 委托目标，审计 §6.1 下沉）
	GetIndexStatusSnapshot(flags IndexRuntimeFlags) (*model.IndexStatus, error)
}

// ConfigServicePort 配置服务消费侧接口（internal/app.ConfigService / WindowService 调用面并集）
type ConfigServicePort interface {
	Get(key string) (interface{}, error)
	Set(key string, value interface{}) error
	GetAll() *model.AppConfig
	Save() error
	GetHybridConfig() model.HybridConfig
	SetHybridConfig(hc model.HybridConfig) error
	GetAIConsent() bool
	SetAIConsent(consent bool) error
	GetBriefingEnabled() bool
	SetBriefingEnabled(enabled bool) error
	GetNotifySettings() model.NotifySettings
	SetNotifySettings(settings model.NotifySettings) error
	GetHeatEnabled() bool
	SetHeatEnabled(enabled bool) error
	// GetResultBiasConfig 文件级隐式反馈重排配置（缺节点按默认开启兜底）
	GetResultBiasConfig() model.ResultBiasConfig
	SetResultBiasConfig(cfg model.ResultBiasConfig) error
}

// WatcherServicePort 目录监控服务消费侧接口（internal/app.WatcherService 调用面）
type WatcherServicePort interface {
	Start() error
	Stop() error
	AddWatch(path string) error
	RemoveWatch(path string) error
	GetWatchPaths() []string
	GetLogs() []WatcherLogEntry
	IsRunning() bool
	// SetWatcherExcludes 覆盖用户自定义排除规则（通配符），立即生效
	SetWatcherExcludes(rules []string)
	// CleanupInvalidIndexes 扫描现有索引并删除命中过滤规则的存量记录，
	// 返回 {"scanned": 扫描数, "cleaned": 清理数, "failed": 失败数}
	CleanupInvalidIndexes() map[string]int
}

// PreviewServicePort 文件预览服务消费侧接口（internal/app.PreviewService 调用面）
type PreviewServicePort interface {
	GetPreviewInfo(filePath string) *model.PreviewInfo
	GetPreviewData(filePath string) *model.PreviewData
	CanPreview(filePath string) bool
	// GetKnowledgePreview 知识库文档预览：优先原件（富类型），否则返回 Markdown 正文
	GetKnowledgePreview(kbID, docID string) *model.PreviewData
	// GetNotePreview 笔记预览：由 notes 插件按需提供 Markdown 正文
	GetNotePreview(noteID string) *model.PreviewData
}
