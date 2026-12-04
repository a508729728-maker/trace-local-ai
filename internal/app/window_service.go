package app

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/a508729728-maker/trace-local-ai/internal/service"
)

// CloseConfirmTimeout 关闭询问等待前端回执的上限。
// 超时即认为前端已失效（页面被错误页顶掉、渲染卡死等），调用方应放行退出，
// 否则用户点标题栏 X 永远退不出去（曾出现：页面被 404 顶掉后软件无法关闭）。
const CloseConfirmTimeout = 2 * time.Second

// WindowService 窗口关闭行为与系统托盘管理
type WindowService struct {
	cfg service.ConfigServicePort // 构造注入：配置服务消费端口（kernel.GetConfigService()，仅 Get/Set）
	ctx context.Context
	mu  sync.RWMutex

	// quitRequested 标记用户已确认"直接退出"，使 OnBeforeClose 跳过询问直接放行。
	// 参照 single_instance_pipe.go 的 externalExitRequested 模式：
	// runtime.Quit 会二次触发 OnBeforeClose，若无此标志，未记住关闭行为时会再次弹窗并阻止关闭，导致"点了退出没反应"。
	quitRequested atomic.Bool

	// ackAt 最近一次前端回执时间戳（UnixMilli），由 AckCloseRequest 写入、HasAckSince 判读。
	// 用于区分"前端存活"与"前端已失效"（页面被 404 顶掉/渲染卡死）。
	// 不用 channel 回执：channel 无法作为 Wails 绑定的返回值/参数（非 JSON 可序列化，
	// 见 bind_contract_test 契约），时间戳方案让询问-回执链路全部落在 JSON 安全类型上。
	ackAt atomic.Int64
}

// NewWindowService 创建窗口服务（P3-7 C3：构造注入配置服务端口，不再经 kernel Getter 取子系统）
func NewWindowService(cfg service.ConfigServicePort) *WindowService {
	return &WindowService{cfg: cfg}
}

// SetContext 设置 Wails 上下文（由 OnStartup 注入）
func (s *WindowService) SetContext(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ctx = ctx
}

// getContext 安全获取上下文
func (s *WindowService) getContext() context.Context {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.ctx == nil {
		return context.Background()
	}
	return s.ctx
}

// QuitApp 用户选择"直接退出"：置位强制退出标志，允许窗口关闭，Wails 执行 OnShutdown → Kernel.Shutdown
func (s *WindowService) QuitApp() {
	s.quitRequested.Store(true)
	ctx := s.getContext()
	runtime.Quit(ctx)
}

// IsQuitRequested 是否已确认直接退出（OnBeforeClose 据此跳过关闭行为询问）
func (s *WindowService) IsQuitRequested() bool {
	return s.quitRequested.Load()
}

// BeginCloseConfirm 向前端发出关闭询问（Wails 绑定安全：返回询问发起时间戳，供 HasAckSince 判读）。
// 前端收到 "window:close-requested" 事件弹出关闭询问框后应回执 AckCloseRequest。
// 不阻塞调用方：OnBeforeClose 在主线程上执行，阻塞等待会拖死整个窗口消息循环。
func (s *WindowService) BeginCloseConfirm() int64 {
	begin := time.Now().UnixMilli()
	runtime.EventsEmit(s.getContext(), "window:close-requested", nil)
	return begin
}

// AckCloseRequest 前端收到关闭询问后的回执（Wails RPC 绑定）。
// 仅用于证明页面存活：后端据此取消"页面失联 → 强制退出"的兜底。
func (s *WindowService) AckCloseRequest() {
	s.ackAt.Store(time.Now().UnixMilli())
}

// HasAckSince 判读 begin 之后是否收到过前端回执（页面存活判定，Wails 绑定安全）。
func (s *WindowService) HasAckSince(begin int64) bool {
	return s.ackAt.Load() > begin
}

// MinimizeToTray 用户选择"最小化到托盘"：隐藏主窗口，进程保持运行
func (s *WindowService) MinimizeToTray() {
	ctx := s.getContext()
	runtime.WindowHide(ctx)
}

// GetCloseBehavior 获取用户记住的关闭行为（"exit"/"tray"/""）
func (s *WindowService) GetCloseBehavior() string {
	cfg := s.cfg
	if cfg == nil {
		return ""
	}
	val, err := cfg.Get("close_behavior")
	if err != nil || val == nil {
		return ""
	}
	if behavior, ok := val.(string); ok {
		return behavior
	}
	return ""
}

// SetCloseBehavior 设置并保存用户的关闭行为偏好
// behavior: "exit"=直接退出, "tray"=最小化托盘, ""=每次询问
func (s *WindowService) SetCloseBehavior(behavior string) error {
	cfg := s.cfg
	if cfg == nil {
		return fmt.Errorf("config service not available")
	}
	return cfg.Set("close_behavior", behavior)
}
