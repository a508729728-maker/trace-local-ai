package tray

import (
	"context"
	"sync"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// Logger 托盘可选日志（由主程序注入）。
// 托盘初始化/事件处理失败过去被静默吞掉，导致"图标在但点了没反应"无从排查；
// 注入日志后至少能确认图标是否创建成功、事件是否真的到达。
type Logger interface {
	Infof(format string, args ...interface{})
	Warnf(format string, args ...interface{})
	Errorf(format string, args ...interface{})
}

// Tray 系统托盘服务。
// 交互约定（Windows）：
//   - 双击托盘图标 → 恢复并激活主窗口
//   - 右键托盘图标 → 弹出菜单「打开主界面 / 退出」
//   - 退出统一走 QuitApp 回调 → runtime.Quit → OnShutdown 完整清理
//
// 平台实现见 tray_windows.go（原生 Win32）与 tray_other.go（getlantern/systray 兜底）。
type Tray struct {
	icon []byte
	ctx  context.Context
	mu   sync.RWMutex
	quit chan struct{}
	log  Logger

	// quitFn 退出回调（由主程序注入 WindowService.QuitApp）。
	// 直接调 runtime.Quit 会二次触发 OnBeforeClose；未记住关闭行为时会被弹窗拦截，
	// 导致托盘"退出"无反应。统一走 QuitApp 置位强制退出标志后放行。
	quitFn func()
}

// New 创建托盘服务，icon 为 .ico 图标字节（Windows 托盘要求 ICO 格式）。
func New(icon []byte) *Tray {
	return &Tray{
		icon: icon,
		quit: make(chan struct{}),
	}
}

// SetContext 注入 Wails 上下文（由 OnStartup 调用）
func (t *Tray) SetContext(ctx context.Context) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ctx = ctx
}

func (t *Tray) getContext() context.Context {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.ctx
}

// SetLogger 注入日志（可选；须在 Start 前调用）
func (t *Tray) SetLogger(l Logger) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.log = l
}

func (t *Tray) warnf(format string, args ...interface{}) {
	t.mu.RLock()
	l := t.log
	t.mu.RUnlock()
	if l != nil {
		l.Warnf(format, args...)
	}
}

func (t *Tray) infof(format string, args ...interface{}) {
	t.mu.RLock()
	l := t.log
	t.mu.RUnlock()
	if l != nil {
		l.Infof(format, args...)
	}
}

func (t *Tray) errorf(format string, args ...interface{}) {
	t.mu.RLock()
	l := t.log
	t.mu.RUnlock()
	if l != nil {
		l.Errorf(format, args...)
	}
}

// SetQuitFunc 注入退出回调（OnStartup 时由主程序设置为 WindowService.QuitApp）
func (t *Tray) SetQuitFunc(fn func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.quitFn = fn
}

func (t *Tray) getQuitFunc() func() {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.quitFn
}

// Start 异步启动托盘（平台消息循环阻塞，须放在独立 goroutine）。
// 托盘启动失败只记日志，不影响主程序运行。
func (t *Tray) Start() {
	startPlatform(t)
}

// Stop 退出托盘（OnShutdown 时调用，保证进程退出前托盘资源释放）
func (t *Tray) Stop() {
	t.mu.Lock()
	select {
	case <-t.quit:
		t.mu.Unlock()
		return
	default:
		close(t.quit)
	}
	t.mu.Unlock()
	stopPlatform()
}

// showWindow 从托盘恢复并激活主窗口。
// Wails 的 WindowShow 内部会：最小化则先 restore，再 ShowWindow + SetForegroundWindow + SetFocus，
// 因此隐藏或最小化两种状态都能正确回到前台。
func (t *Tray) showWindow() {
	ctx := t.getContext()
	if ctx == nil {
		t.warnf("[Tray] show main window skipped: Wails context not ready")
		return
	}
	t.infof("[Tray] show main window requested")
	runtime.WindowShow(ctx)
}

// quitApp 通过 Wails 正常退出（触发 OnShutdown 完成子进程/WebView2 清理）。
// 优先走注入的退出回调（置位强制退出标志），避免 OnBeforeClose 二次拦截。
func (t *Tray) quitApp() {
	t.infof("[Tray] quit requested")
	if fn := t.getQuitFunc(); fn != nil {
		fn()
		return
	}
	ctx := t.getContext()
	if ctx == nil {
		return
	}
	runtime.Quit(ctx)
}
