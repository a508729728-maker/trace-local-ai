package notification

import (
	"context"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// 前端事件名（Phase 1 固定契约）。
const (
	EventUpdated = "notification:updated"
	EventToast   = "notification:toast"
)

// ToastPayload notification:toast 事件载荷（纯文本，前端按 strong 决定样式）。
type ToastPayload struct {
	ID       string                    `json:"id"`
	Title    string                    `json:"title"`
	Content  string                    `json:"content"`
	Priority int                       `json:"priority"`
	Category string                    `json:"category"`
	Level    string                    `json:"level"`
	Strong   bool                      `json:"strong"`
	Link     string                    `json:"link,omitempty"`
	Action   *model.NotificationAction `json:"action,omitempty"`
}

// WailsBridge 系统通知 + 前端事件适配器。
//
// 声音由 Windows 通知设置决定（Wails NotificationOptions 无声音字段），
// 因此 P3 的承诺是「必定产生系统级提醒」，不承诺强制响铃。
type WailsBridge struct {
	ctxProvider func() context.Context
}

// NewWailsBridge 创建 Wails 适配器；ctxProvider 返回 nil 时所有方法安全跳过。
func NewWailsBridge(ctxProvider func() context.Context) *WailsBridge {
	return &WailsBridge{ctxProvider: ctxProvider}
}

// Send 发送 Windows 原生通知。
func (b *WailsBridge) Send(n model.Notification) bool {
	ctx := b.context()
	if ctx == nil {
		return false
	}
	sent := false
	safeCall(func() {
		if !wailsRuntime.IsNotificationAvailable(ctx) {
			return
		}
		_ = wailsRuntime.SendNotification(ctx, wailsRuntime.NotificationOptions{
			ID:    n.ID,
			Title: n.Title,
			Body:  n.Content,
			Data:  map[string]interface{}{"link": n.Link},
		})
		sent = true
	})
	return sent
}

// Foreground 应用窗口是否在前台（最小化视为后台）。
func (b *WailsBridge) Foreground() bool {
	ctx := b.context()
	if ctx == nil {
		return false
	}
	foreground := false
	safeCall(func() {
		foreground = !wailsRuntime.WindowIsMinimised(ctx)
	})
	return foreground
}

// Updated 通知铃铛数据变更事件。
func (b *WailsBridge) Updated() {
	ctx := b.context()
	if ctx == nil {
		return
	}
	safeCall(func() { wailsRuntime.EventsEmit(ctx, EventUpdated, nil) })
}

// Toast 应用内提示事件（P1 不发送）。
func (b *WailsBridge) Toast(n model.Notification, strong bool) {
	ctx := b.context()
	if ctx == nil {
		return
	}
	payload := ToastPayload{
		ID:       n.ID,
		Title:    n.Title,
		Content:  n.Content,
		Priority: n.Priority,
		Category: n.Category,
		Level:    n.Level,
		Strong:   strong,
		Link:     n.Link,
		Action:   n.Action,
	}
	safeCall(func() { wailsRuntime.EventsEmit(ctx, EventToast, payload) })
}

func (b *WailsBridge) context() context.Context {
	if b == nil || b.ctxProvider == nil {
		return nil
	}
	return b.ctxProvider()
}

// safeCall 包一层 recover：Wails 前端未就绪时 runtime 调用可能 panic。
func safeCall(fn func()) {
	defer func() { _ = recover() }()
	fn()
}
