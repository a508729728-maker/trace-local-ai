package notification

import (
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// ===== 事件 → 分类分级策略（纯函数，无 IO） =====
// OCP：新增事件只需在 rules 注册一条，不改 service。

// Rule 单个事件的默认策略。
type Rule struct {
	Category     string
	Priority     Priority
	Lifecycle    string
	DedupeWindow time.Duration
}

// rules Phase 1 首批主程序事件策略表。
//
// 判断标准（设计文档 §4.5）：
//   - 不做任何事会造成数据丢失/错过日程/安全问题 → P2 或 P3
//   - 页面上已持续可见 → P1
//   - 高频可推导 → 合并/静默/不入库
var rules = map[string]Rule{
	EventIndexCompleted:      {CategoryInfo, PrioritySilent, LifecycleInformational, 5 * time.Second},
	EventIndexFailed:         {CategoryWarning, PriorityWeak, LifecycleActionable, 30 * time.Second},
	EventBackupCompleted:     {CategoryInfo, PriorityWeak, LifecycleInformational, 5 * time.Second},
	EventBackupPendingReboot: {CategoryWarning, PriorityWeak, LifecycleActionable, time.Minute},
	EventMaintenanceFailed:   {CategoryWarning, PriorityWeak, LifecycleActionable, 30 * time.Second},
	EventPluginCrashLoop:     {CategoryAlert, PriorityStrong, LifecycleActionable, 5 * time.Minute},
	EventResourceL3:          {CategoryWarning, PriorityWeak, LifecycleInformational, 10 * time.Minute},
	EventDBUnavailable:       {CategoryAlert, PriorityStrong, LifecycleActionable, 5 * time.Minute},
	EventOfficialSecurity:    {CategoryWarning, PriorityWeak, LifecycleActionable, time.Hour},
}

// defaultRule 未知事件默认降级为静默，避免插件/新事件刷屏。
var defaultRule = Rule{CategoryInfo, PrioritySilent, LifecycleInformational, 5 * time.Second}

// Resolve 把 PushRequest 解析为 Event（应用策略表 + 合法值夹紧）。
func Resolve(req PushRequest) Event {
	source := NormalizeSource(req.Source)
	key := strings.TrimSpace(req.EventKey)

	rule, ok := rules[key]
	if !ok {
		rule = defaultRule
	}

	category := normalizeCategory(req.Category)
	lifecycle := rule.Lifecycle
	priority := rule.Priority

	if req.Progress > 0 {
		category = CategoryProgress
		lifecycle = LifecycleProgress
	}
	if category == "" {
		category = rule.Category
	}
	if lifecycle == LifecycleProgress {
		category = CategoryProgress
	}

	// 内部可信来源可指定优先级；插件来源不允许越过策略表上限。
	if req.Priority >= PrioritySilent && req.Priority <= PriorityStrong {
		if IsPluginSource(source) && req.Priority > rule.Priority {
			priority = rule.Priority
		} else {
			priority = req.Priority
		}
	}

	return Event{
		Source:       source,
		EventKey:     key,
		Category:     category,
		Priority:     NormalizePriority(priority),
		Lifecycle:    lifecycle,
		Title:        strings.TrimSpace(req.Title),
		Content:      strings.TrimSpace(req.Content),
		Link:         strings.TrimSpace(req.Link),
		Action:       req.Action,
		GroupKey:     strings.TrimSpace(req.GroupKey),
		Progress:     clampProgress(req.Progress),
		DedupeWindow: rule.DedupeWindow,
		ScheduledAt:  req.ScheduledAt,
		ExpiresAt:    req.ExpiresAt,
	}
}

// normalizeCategory 归一 category，非法值返回空（由规则兜底）。
func normalizeCategory(category string) string {
	switch strings.TrimSpace(category) {
	case CategoryAlert:
		return CategoryAlert
	case CategoryWarning:
		return CategoryWarning
	case CategoryInfo:
		return CategoryInfo
	case CategoryProgress:
		return CategoryProgress
	default:
		return ""
	}
}

// WithinQuietHours 判断当前是否处于勿扰时段（支持跨夜，如 22:00–08:00）。
func WithinQuietHours(q model.QuietHoursSettings, now time.Time) bool {
	if !q.Enabled {
		return false
	}
	start, ok1 := parseClock(q.Start)
	end, ok2 := parseClock(q.End)
	if !ok1 || !ok2 || start == end {
		return false
	}
	cur := now.Hour()*60 + now.Minute()
	if start < end {
		return cur >= start && cur < end
	}
	// 跨夜：22:00–08:00 表示 cur >= 22:00 或 cur < 08:00
	return cur >= start || cur < end
}

// parseClock 解析 HH:MM 为分钟数。
func parseClock(v string) (int, bool) {
	t, err := time.Parse("15:04", strings.TrimSpace(v))
	if err != nil {
		return 0, false
	}
	return t.Hour()*60 + t.Minute(), true
}
