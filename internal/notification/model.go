package notification

import (
	"errors"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// ===== 通知中心领域模型（纯数据，无 IO） =====
// 三轴分类见 docs/01-架构设计/系统架构/通知中心分类分级与消息中心_v1.0.md §3。

// Priority 打扰程度：决定右下角行为。
type Priority int

const (
	// PrioritySilent P1 静默：只进铃铛 + 红点，绝不弹窗
	PrioritySilent Priority = 1
	// PriorityWeak P2 弱触达：前台 Toast / 后台原生通知
	PriorityWeak Priority = 2
	// PriorityStrong P3 强触达：原生通知 + 应用内强提示，穿透勿扰与资源降级
	PriorityStrong Priority = 3
)

// 来源（source）常量。插件统一使用 "plugin:<factoryID>"。
const (
	SourceSystem   = "system"
	SourceOfficial = "official"
	SourceTodo     = "todo"
	SourcePlugin   = "plugin:"
)

// 语义严重度（category）。
const (
	CategoryAlert    = "alert"
	CategoryWarning  = "warning"
	CategoryInfo     = "info"
	CategoryProgress = "progress"
)

// 生命周期（lifecycle）。
const (
	LifecycleActionable    = "actionable"
	LifecycleInformational = "informational"
	LifecycleProgress      = "progress"
)

// 存储状态（status）。
const (
	StatusScheduled  = "scheduled"
	StatusSent       = "sent"
	StatusSuppressed = "suppressed"
)

// ErrSuppressed 事件被设置/策略拦截（不入库或不入库不派发），调用方可忽略。
var ErrSuppressed = errors.New("notification suppressed")

// 首批 Phase 1 事件键（主程序自己产生的事件）。
const (
	EventIndexCompleted      = "system.index.completed"
	EventIndexFailed         = "system.index.failed"
	EventBackupCompleted     = "system.backup.completed"
	EventBackupPendingReboot = "system.backup.pending_reboot"
	EventMaintenanceFailed   = "system.maintenance.failed"
	EventPluginCrashLoop     = "system.plugin.crash_loop"
	EventResourceL3          = "system.resource.l3"
	EventDBUnavailable       = "system.db.unavailable"
	EventOfficialSecurity    = "official.security.update"
)

// PushRequest 内部可信调用入口（系统服务/定时器）。
// 插件接入 Phase 2 时由 Token 覆盖 Source，且不允许指定 Priority。
type PushRequest struct {
	Source   string
	EventKey string
	Category string
	Title    string
	Content  string
	Link     string
	Action   *model.NotificationAction
	GroupKey string
	Progress int
	Priority Priority
	// ScheduledAt >0 表示定时提醒（Phase 2 由 scheduler 派发）
	ScheduledAt int64
	ExpiresAt   int64
}

// Event 经策略解析后的事件（决定入库字段与触达方式）。
type Event struct {
	Source    string
	EventKey  string
	Category  string
	Priority  Priority
	Lifecycle string
	Title     string
	Content   string
	Link      string
	Action    *model.NotificationAction
	GroupKey  string
	Progress  int
	// DedupeWindow 同 dedupeKey 合并窗口
	DedupeWindow time.Duration
	ScheduledAt  int64
	ExpiresAt    int64
}

// DedupeKey 合并键：source + event_key + group_key。
func (e Event) DedupeKey() string {
	return strings.Join([]string{e.Source, e.EventKey, e.GroupKey}, "|")
}

// ToNotification 转换为持久化模型（id/时间由调用方填充）。
func (e Event) ToNotification() model.Notification {
	status := StatusSent
	if e.ScheduledAt > 0 {
		status = StatusScheduled
	}
	return model.Notification{
		Source:      e.Source,
		Category:    e.Category,
		Priority:    int(e.Priority),
		Lifecycle:   e.Lifecycle,
		EventKey:    e.EventKey,
		GroupKey:    e.GroupKey,
		Title:       e.Title,
		Content:     e.Content,
		Link:        e.Link,
		Action:      e.Action,
		Progress:    clampProgress(e.Progress),
		Occurrences: 1,
		Level:       levelForCategory(e.Category),
		ScheduledAt: e.ScheduledAt,
		ExpiresAt:   e.ExpiresAt,
		Status:      status,
		Read:        false,
	}
}

// IsPluginSource 判断是否插件来源。
func IsPluginSource(source string) bool {
	return strings.HasPrefix(source, SourcePlugin)
}

// NormalizeSource 归一来源：空值按 system；插件 id 自动补 plugin: 前缀。
func NormalizeSource(source string) string {
	source = strings.TrimSpace(source)
	if source == "" {
		return SourceSystem
	}
	if source == SourceSystem || source == SourceOfficial || source == SourceTodo {
		return source
	}
	if IsPluginSource(source) {
		return source
	}
	return SourcePlugin + source
}

// NormalizePriority 夹紧非法优先级。
func NormalizePriority(p Priority) Priority {
	if p < PrioritySilent || p > PriorityStrong {
		return PrioritySilent
	}
	return p
}

// levelForCategory 兼容旧前端的配色字段。
func levelForCategory(category string) string {
	switch category {
	case CategoryAlert:
		return "error"
	case CategoryWarning:
		return "warning"
	default:
		return "info"
	}
}

func clampProgress(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}
