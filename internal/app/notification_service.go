package app

import (
	"github.com/a508729728-maker/trace-local-ai/internal/kernel"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/notification"
	"github.com/a508729728-maker/trace-local-ai/internal/service"
)

// NotificationUpdateEvent 消息队列变更事件名（Go → 前端铃铛实时刷新）
const NotificationUpdateEvent = notification.EventUpdated

// NotificationService 通知中心 Wails 绑定（薄适配层）。
//
// 职责边界：
//   - 只暴露读接口与设置接口；推送入口（notification.Service.Push）仅供主程序内部调用，
//     不绑定到前端，避免 WebView 被注入后刷通知；
//   - 通知持久化在独立 data/notifications.db，事件 notification:updated 由服务层派发。
type NotificationService struct {
	svc *notification.Service
	cs  service.ConfigServicePort
}

// NewNotificationService 创建通知中心绑定服务；svc 为空时各方法安全降级。
func NewNotificationService(k *kernel.Kernel, svc *notification.Service, cs service.ConfigServicePort) *NotificationService {
	_ = k // 保留 kernel 参数以对齐组合根构造签名
	return &NotificationService{svc: svc, cs: cs}
}

// GetBriefingEnabled 获取「在消息中心展示每日简报」开关（默认关闭）
func (s *NotificationService) GetBriefingEnabled() bool {
	if s == nil || s.cs == nil {
		return false
	}
	return s.cs.GetBriefingEnabled()
}

// SetBriefingEnabled 设置「展示每日简报」开关（默认关闭，用户手动开启）
func (s *NotificationService) SetBriefingEnabled(enabled bool) error {
	if s == nil || s.cs == nil {
		return nil
	}
	return s.cs.SetBriefingEnabled(enabled)
}

// GetNotifications 获取通知快照（新 → 旧）
func (s *NotificationService) GetNotifications() []model.Notification {
	if s == nil || s.svc == nil {
		return []model.Notification{}
	}
	return s.svc.List()
}

// MarkNotificationRead 标记单条通知已读
func (s *NotificationService) MarkNotificationRead(id string) error {
	if s == nil || s.svc == nil {
		return nil
	}
	return s.svc.MarkRead(id)
}

// MarkAllNotificationsRead 全部标记已读
func (s *NotificationService) MarkAllNotificationsRead() error {
	if s == nil || s.svc == nil {
		return nil
	}
	return s.svc.MarkAllRead()
}

// DismissNotification 移除单条通知（用户手动忽略）
func (s *NotificationService) DismissNotification(id string) error {
	if s == nil || s.svc == nil {
		return nil
	}
	return s.svc.Remove(id)
}

// GetNotifySettings 获取通知中心设置（总开关/来源开关/勿扰/进度）
func (s *NotificationService) GetNotifySettings() model.NotifySettings {
	if s == nil || s.cs == nil {
		return model.DefaultNotifySettings()
	}
	return s.cs.GetNotifySettings()
}

// SetNotifySettings 保存通知中心设置，立即生效
func (s *NotificationService) SetNotifySettings(settings model.NotifySettings) error {
	if s == nil || s.cs == nil {
		return nil
	}
	return s.cs.SetNotifySettings(settings)
}
