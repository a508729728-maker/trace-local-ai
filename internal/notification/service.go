package notification

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ===== 通知编排服务（依赖 4 个小接口，便于单测与替换） =====

// Store 持久化端口（repository 实现）。
type Store interface {
	Insert(model.Notification) error
	Bump(id, content string, occurrences int, updatedAt int64) error
	FindActiveByGroup(groupKey string, updatedSince int64) (model.Notification, bool, error)
	UpdateProgress(model.Notification) error
	List(limit int) ([]model.Notification, error)
	MarkRead(id string, at int64) error
	MarkAllRead(at int64) error
	Remove(id string) error
	CountBySourceSince(source string, since int64) (int, error)
	Prune(nowMs int64) (int, error)
}

// NativeSender 系统原生通知适配器（Wails 实现）。
type NativeSender interface {
	// Send 发送系统通知；返回是否成功。
	Send(n model.Notification) bool
	// Foreground 应用窗口是否在前台（用于 P2 前台 Toast / 后台原生二选一）。
	Foreground() bool
}

// Emitter 前端事件推送端口（Wails 实现）。
type Emitter interface {
	// Updated 铃铛数据变更（notification:updated）
	Updated()
	// Toast 应用内提示（notification:toast），strong=true 表示强提示
	Toast(n model.Notification, strong bool)
}

// SettingsProvider 设置读取端口（ConfigService 实现）。
type SettingsProvider interface {
	GetNotifySettings() model.NotifySettings
}

// Service 通知中心编排：设置 → 策略 → 去重 → 入库 → 派发。
type Service struct {
	repo     Store
	native   NativeSender
	emitter  Emitter
	settings SettingsProvider
	limiter  *Limiter
	logger   *utils.Logger
	now      func() time.Time
	mu       sync.Mutex // 串行化 Push 的合并判定
}

// NewService 构造通知服务；repo 为空时服务不可用（各方法安全降级）。
func NewService(repo Store, native NativeSender, emitter Emitter, settings SettingsProvider, logger *utils.Logger) *Service {
	return &Service{
		repo:     repo,
		native:   native,
		emitter:  emitter,
		settings: settings,
		limiter:  NewLimiter(),
		logger:   logger,
		now:      time.Now,
	}
}

// Push 统一推送入口（内部可信调用）。
//
// 返回 ErrSuppressed 表示被设置/策略拦截，调用方无需报错。
func (s *Service) Push(ctx context.Context, req PushRequest) (model.Notification, error) {
	_ = ctx
	if s == nil || s.repo == nil {
		return model.Notification{}, ErrSuppressed
	}
	if strings.TrimSpace(req.Title) == "" {
		return model.Notification{}, fmt.Errorf("通知标题不能为空")
	}

	ev := Resolve(req)
	settings := s.settingsOrDefault()

	if !settings.MasterEnabled {
		return model.Notification{}, ErrSuppressed
	}
	if !settings.SourceSwitches[model.SourceSwitchKey(ev.Source)] {
		return model.Notification{}, ErrSuppressed
	}
	if ev.Lifecycle == LifecycleProgress && !settings.ProgressEnabled {
		return model.Notification{}, ErrSuppressed
	}

	now := s.now()
	if ev.ScheduledAt > 0 {
		n := ev.ToNotification()
		n.ID = newID()
		n.CreatedAt = now.UnixMilli()
		n.UpdatedAt = n.CreatedAt
		if err := s.repo.Insert(n); err != nil {
			return model.Notification{}, err
		}
		s.emitUpdated()
		return n, nil
	}

	// 每插件每日上限：Phase 1 无插件 API，仍保留兜底避免将来被刷爆。
	if IsPluginSource(ev.Source) {
		if capped, err := s.overDailyCap(ev.Source, now, settings); err == nil && capped {
			s.logInfof("[Notification] daily cap reached for %s, suppressed: %s", ev.Source, ev.EventKey)
			return model.Notification{}, ErrSuppressed
		}
	}

	// 进度：按 group_key 原地更新，避免每次进度都新增一行。
	if ev.Lifecycle == LifecycleProgress && ev.GroupKey != "" {
		existing, ok, err := s.repo.FindActiveByGroup(ev.GroupKey, now.Add(-24*time.Hour).UnixMilli())
		if err != nil {
			return model.Notification{}, err
		}
		if ok {
			s.mu.Lock()
			delta := ev.Progress - existing.Progress
			if delta < 0 {
				delta = -delta
			}
			tooSoon := now.Sub(time.UnixMilli(existing.UpdatedAt)) < 5*time.Second
			if tooSoon && delta < 10 {
				s.mu.Unlock()
				return existing, nil
			}
			existing.Title = ev.Title
			existing.Content = ev.Content
			existing.Progress = ev.Progress
			existing.Action = ev.Action
			existing.UpdatedAt = now.UnixMilli()
			err = s.repo.UpdateProgress(existing)
			s.mu.Unlock()
			if err != nil {
				return model.Notification{}, err
			}
			s.emitUpdated()
			return existing, nil
		}
	}

	// 防抖合并：同 dedupeKey 在窗口内只保留一行，occurrences 累加。
	dedupeKey := ev.DedupeKey()
	s.mu.Lock()
	if id, merged := s.limiter.Merge(dedupeKey, now, ev.DedupeWindow); merged {
		s.mu.Unlock()
		if err := s.repo.Bump(id, ev.Content, 1, now.UnixMilli()); err != nil {
			return model.Notification{}, err
		}
		s.emitUpdated()
		return model.Notification{ID: id, Source: ev.Source, EventKey: ev.EventKey,
			Title: ev.Title, Content: ev.Content, Priority: int(ev.Priority)}, nil
	}

	n := ev.ToNotification()
	n.ID = newID()
	n.CreatedAt = now.UnixMilli()
	n.UpdatedAt = n.CreatedAt
	if err := s.repo.Insert(n); err != nil {
		s.mu.Unlock()
		return model.Notification{}, err
	}
	s.limiter.Remember(dedupeKey, n.ID, now)
	s.mu.Unlock()

	s.emitUpdated()
	s.dispatch(ev, n, settings, now)
	return n, nil
}

// List 返回通知快照（新 → 旧）。
func (s *Service) List() []model.Notification {
	if s == nil || s.repo == nil {
		return []model.Notification{}
	}
	items, err := s.repo.List(0)
	if err != nil {
		s.logWarnf("[Notification] list failed: %v", err)
		return []model.Notification{}
	}
	return items
}

// MarkRead 标记单条已读。
func (s *Service) MarkRead(id string) error {
	if s == nil || s.repo == nil {
		return nil
	}
	if err := s.repo.MarkRead(id, s.now().UnixMilli()); err != nil {
		return err
	}
	s.emitUpdated()
	return nil
}

// MarkAllRead 全部标记已读。
func (s *Service) MarkAllRead() error {
	if s == nil || s.repo == nil {
		return nil
	}
	if err := s.repo.MarkAllRead(s.now().UnixMilli()); err != nil {
		return err
	}
	s.emitUpdated()
	return nil
}

// Remove 删除单条（用户忽略）。
func (s *Service) Remove(id string) error {
	if s == nil || s.repo == nil {
		return nil
	}
	if err := s.repo.Remove(id); err != nil {
		return err
	}
	s.emitUpdated()
	return nil
}

// Prune 执行一次老化清理。
func (s *Service) Prune() (int, error) {
	if s == nil || s.repo == nil {
		return 0, nil
	}
	return s.repo.Prune(s.now().UnixMilli())
}

// ===== 内部方法 =====

func (s *Service) settingsOrDefault() model.NotifySettings {
	if s.settings == nil {
		return model.DefaultNotifySettings()
	}
	return s.settings.GetNotifySettings().Normalize()
}

func (s *Service) overDailyCap(source string, now time.Time, settings model.NotifySettings) (bool, error) {
	cap := settings.DailyCapPerPlugin
	if cap <= 0 {
		return false, nil
	}
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).UnixMilli()
	count, err := s.repo.CountBySourceSince(source, dayStart)
	if err != nil {
		return false, err
	}
	return count >= cap, nil
}

// dispatch 按触达矩阵派发（P3 穿透勿扰；P2 前台 Toast/后台原生；P1 仅铃铛）。
func (s *Service) dispatch(ev Event, n model.Notification, settings model.NotifySettings, now time.Time) {
	quiet := WithinQuietHours(settings.QuietHours, now)
	strongThruQuiet := ev.Priority >= PriorityStrong && settings.QuietHours.AllowStrong

	switch ev.Priority {
	case PriorityStrong:
		if quiet && !strongThruQuiet {
			return
		}
		if settings.NativeEnabled && s.native != nil {
			s.native.Send(n)
		}
		if s.emitter != nil {
			s.emitter.Toast(n, true)
		}
	case PriorityWeak:
		if quiet {
			return
		}
		foreground := s.native == nil || s.native.Foreground()
		if foreground {
			if s.emitter != nil {
				s.emitter.Toast(n, false)
			}
			return
		}
		if settings.NativeEnabled && s.native != nil {
			s.native.Send(n)
		}
	}
}

func (s *Service) emitUpdated() {
	if s.emitter != nil {
		s.emitter.Updated()
	}
}

func (s *Service) logInfof(format string, args ...interface{}) {
	if s.logger != nil {
		s.logger.Infof(format, args...)
	}
}

func (s *Service) logWarnf(format string, args ...interface{}) {
	if s.logger != nil {
		s.logger.Warnf(format, args...)
	}
}

// newID 生成通知 ID（毫秒时间戳 + 随机后缀，前端直接作为 key）。
func newID() string {
	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return fmt.Sprintf("%d-%s", time.Now().UnixMilli(), hex.EncodeToString(buf[:]))
}
