// Package file_source 文件源系统
// 负责本地目录扫描、文件变更监控、增量采集，将采集的文件元数据写入持久层。
// 与执行系统（搜索/索引）解耦：文件源只负责"发现文件"，不负责"如何索引"。
package file_source

import (
	"context"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// ====== 事件类型 ======

// FileEventType 文件变更事件类型
type FileEventType string

const (
	EventCreate FileEventType = "created" // 文件创建
	EventModify FileEventType = "modified" // 文件修改
	EventDelete FileEventType = "deleted" // 文件删除
	EventRename FileEventType = "renamed" // 文件重命名
)

// ChangeEntry 文件变更日志条目
type ChangeEntry struct {
	Time    string `json:"time"`
	Event   string `json:"event"`
	Path    string `json:"path"`
	Message string `json:"message"`
}

// ChangeEvent 文件变更事件（推送至前端）
type ChangeEvent struct {
	Type      FileEventType `json:"type"`
	Path      string        `json:"path"`
	Timestamp time.Time     `json:"timestamp"`
}

// ====== 扫描器接口 ======

// ScannerConfig 扫描器配置
type ScannerConfig struct {
	RootDirs     []string      // 扫描根目录
	ExcludeDirs  []string      // 排除目录
	ExcludeExts  []string      // 排除扩展名
	MaxDepth     int           // 最大扫描深度（0=无限制）
	Parallelism  int           // 并发扫描协程数
	BatchSize    int           // 批量提交大小
	MinFileSize  int64         // 最小文件大小（字节）
	MaxFileSize  int64         // 最大文件大小（字节）
}

// ScannerCallback 扫描进度回调
type ScannerCallback func(scanned int, added int, currentFile string)

// FileScanner 文件扫描器接口
// 遍历本地目录，发现文件并回调处理
type FileScanner interface {
	// Scan 执行完整扫描，对每个发现的文件调用 callback
	// callback 返回 error 时停止扫描
	Scan(ctx context.Context, cfg ScannerConfig, callback func(info *model.FileInfo) error) error

	// ScanIncremental 增量扫描（仅扫描自 lastScan 以来变更的文件）
	ScanIncremental(ctx context.Context, cfg ScannerConfig, lastScan time.Time, callback func(info *model.FileInfo, eventType FileEventType) error) error

	// Progress 返回当前扫描进度
	Progress() (scanned int, added int, currentFile string)
}

// ====== 监控器接口 ======

// FileWatcher 文件变更监控器接口
// 监听指定目录的文件创建/修改/删除事件，将变更推送到回调
type FileWatcher interface {
	// Watch 添加监控根路径（仅挂载根目录，不递归遍历）
	Watch(path string) error

	// PopulateWatchDirs 基于已索引目录列表批量挂载子目录监听
	PopulateWatchDirs(rootPath string, dirs []string) error

	// Unwatch 移除监控路径
	Unwatch(path string) error

	// WatchedPaths 返回当前监控的路径列表
	WatchedPaths() []string

	// Start 启动监控事件循环
	Start(ctx context.Context) error

	// Stop 停止监控事件循环
	Stop() error

	// OnEvent 设置事件回调（由 Kernel 注入 Wails EventsEmit）
	OnEvent(fn func(eventType string, data interface{}))

	// IsRunning 检查监控是否在运行
	IsRunning() bool

	// GetLogs 返回最近的变更日志
	GetLogs() []ChangeEntry
}

// ====== 采集器接口 ======

// CollectorConfig 采集器配置
type CollectorConfig struct {
	WatchPaths   []string   // 监控路径
	BatchDelay   time.Duration // 批量延迟（减少高频写入）
	MaxQueueSize int        // 最大队列长度
}

// FileCollector 文件增量采集器接口
// 接收文件变更事件，批量写入文件元数据到持久层
type FileCollector interface {
	// Start 启动采集循环
	Start(ctx context.Context) error

	// Stop 停止采集循环
	Stop() error

	// OnFileChange 接收文件变更通知
	OnFileChange(event ChangeEvent)

	// QueueSize 返回当前队列大小
	QueueSize() int
}
