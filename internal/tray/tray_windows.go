//go:build windows

package tray

import (
	"crypto/md5"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 原生 Win32 托盘实现。
//
// 为什么不用 getlantern/systray：
//  1. 该库不提供图标点击/双击回调，左键单击只会弹菜单，无法做到"双击打开主界面"；
//  2. 它把"创建窗口 + GetMessage 消息循环"放在调用方 goroutine，若该 goroutine 迁移
//     到别的 OS 线程，窗口消息（点击）就再也没人收取——表现为托盘图标存在，但
//     双击/右键完全无响应，用户既打不开界面也退不出去。
//
// 这里直接持有 Win32 消息循环，并用 runtime.LockOSThread 把窗口与队列绑定在同一线程，
// 同时按需求实现：双击 → 显示主界面；右键 → 「打开主界面 / 退出」菜单。

const (
	wmDestroy       = 0x0002
	wmClose         = 0x0010
	wmCommand       = 0x0111
	wmNull          = 0x0000
	wmContextMenu   = 0x007B
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205

	// WM_APP + 1：Shell_NotifyIcon 的回调消息（鼠标事件经此消息送达窗口）
	wmTrayCallback = 0x8000 + 1

	menuIDShow = 1
	menuIDQuit = 2

	mfString    = 0x0000
	mfSeparator = 0x0800

	tpmRightButton = 0x0002
	tpmReturnCmd   = 0x0100

	imageIcon      = 1
	lrLoadFromFile = 0x0010
	smCxSmIcon     = 49
	smCySmIcon     = 50
	idiApplication = 32512

	niMessage = 0x00000001
	niIcon    = 0x00000002
	niTip     = 0x00000004

	nimAdd    = 0x00000000
	nimDelete = 0x00000002
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procGetModuleHandle       = kernel32.NewProc("GetModuleHandleW")
	procRegisterClassEx       = user32.NewProc("RegisterClassExW")
	procCreateWindowEx        = user32.NewProc("CreateWindowExW")
	procDefWindowProc         = user32.NewProc("DefWindowProcW")
	procDestroyWindow         = user32.NewProc("DestroyWindow")
	procGetMessage            = user32.NewProc("GetMessageW")
	procTranslateMessage      = user32.NewProc("TranslateMessage")
	procDispatchMessage       = user32.NewProc("DispatchMessageW")
	procPostQuitMessage       = user32.NewProc("PostQuitMessage")
	procPostMessage           = user32.NewProc("PostMessageW")
	procRegisterWindowMessage = user32.NewProc("RegisterWindowMessageW")
	procCreatePopupMenu       = user32.NewProc("CreatePopupMenu")
	procAppendMenu            = user32.NewProc("AppendMenuW")
	procDestroyMenu           = user32.NewProc("DestroyMenu")
	procTrackPopupMenu        = user32.NewProc("TrackPopupMenu")
	procGetCursorPos          = user32.NewProc("GetCursorPos")
	procSetForegroundWindow   = user32.NewProc("SetForegroundWindow")
	procLoadImage             = user32.NewProc("LoadImageW")
	procLoadIcon              = user32.NewProc("LoadIconW")
	procDestroyIcon           = user32.NewProc("DestroyIcon")
	procGetSystemMetrics      = user32.NewProc("GetSystemMetrics")
	procShellNotifyIcon       = shell32.NewProc("Shell_NotifyIconW")
)

type point struct {
	X, Y int32
}

// msg 对应 Win32 MSG（x64 下 48 字节；lPrivate 为 Win8+ 字段，仅用于占位避免越界写）
type msg struct {
	Hwnd     windows.Handle
	Message  uint32
	WParam   uintptr
	LParam   uintptr
	Time     uint32
	Pt       point
	LPrivate uint32
}

// notifyIconData 对应 NOTIFYICONDATAW，字段布局与 Windows SDK 保持一致。
// 注意 uTimeout/uVersion 在 C 里是 union，只能用 4 字节表示，否则 cbSize 会比
// sizeof(NOTIFYICONDATAW) 多 4 字节并让后续字段整体错位。
type notifyIconData struct {
	Size             uint32
	Wnd              windows.Handle
	ID               uint32
	Flags            uint32
	CallbackMessage  uint32
	Icon             windows.Handle
	Tip              [128]uint16
	State            uint32
	StateMask        uint32
	Info             [256]uint16
	TimeoutOrVersion uint32
	InfoTitle        [64]uint16
	InfoFlags        uint32
	GuidItem         windows.GUID
	BalloonIcon      windows.Handle
}

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   windows.Handle
	Icon       windows.Handle
	Cursor     windows.Handle
	Background windows.Handle
	MenuName   *uint16
	ClassName  *uint16
	IconSm     windows.Handle
}

type winTray struct {
	t *Tray

	mu                sync.Mutex
	hwnd              windows.Handle
	hIcon             windows.Handle
	added             bool
	taskbarCreatedMsg uint32
}

var (
	activeMu sync.Mutex
	active   *winTray
)

func startPlatform(t *Tray) {
	wt := &winTray{t: t}
	activeMu.Lock()
	active = wt
	activeMu.Unlock()

	go func() {
		// 关键：托盘窗口的消息队列属于创建它的 OS 线程。
		// 不锁定线程时 goroutine 可能迁移，GetMessage 便取不到发往该窗口的点击消息。
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		wt.run()
	}()
}

func stopPlatform() {
	activeMu.Lock()
	wt := active
	active = nil
	activeMu.Unlock()
	if wt == nil {
		return
	}

	// Start 是异步的：等待窗口就绪后再投递关闭消息，超时（2s）直接放弃，
	// 进程即将退出，残留的隐藏窗口会被系统回收。
	var hwnd windows.Handle
	for i := 0; i < 100; i++ {
		wt.mu.Lock()
		hwnd = wt.hwnd
		wt.mu.Unlock()
		if hwnd != 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if hwnd != 0 {
		procPostMessage.Call(uintptr(hwnd), wmClose, 0, 0)
	}
}

func (wt *winTray) run() {
	defer func() {
		if r := recover(); r != nil {
			wt.t.warnf("[Tray] native tray panicked: %v", r)
		}
	}()

	if err := wt.init(); err != nil {
		// 托盘不可用意味着"隐藏主窗口后无法恢复/退出"，必须留 Error 级证据
		wt.t.errorf("[Tray] native tray init failed, window will be unreachable after hiding: %v", err)
		return
	}
	wt.t.infof("[Tray] native tray ready (double-click = open, right-click = menu)")

	var m msg
	for {
		r, _, err := procGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		switch int32(r) {
		case -1:
			wt.t.warnf("[Tray] message loop error: %v", err)
			return
		case 0:
			return // WM_QUIT
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func (wt *winTray) init() error {
	hInst, _, instErr := procGetModuleHandle.Call(0)
	if hInst == 0 {
		return instErr
	}
	className, err := windows.UTF16PtrFromString("HechuguiTrayWnd")
	if err != nil {
		return err
	}
	windowName, _ := windows.UTF16PtrFromString("")

	wc := &wndClassEx{
		WndProc:   windows.NewCallback(wt.wndProc),
		Instance:  windows.Handle(hInst),
		ClassName: className,
	}
	wc.Size = uint32(unsafe.Sizeof(*wc))
	if r, _, regErr := procRegisterClassEx.Call(uintptr(unsafe.Pointer(wc))); r == 0 {
		return regErr
	}

	hwnd, _, createErr := procCreateWindowEx.Call(0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(windowName)),
		0, 0, 0, 0, 0,
		0, 0, hInst, 0)
	if hwnd == 0 {
		return createErr
	}
	wt.mu.Lock()
	wt.hwnd = windows.Handle(hwnd)
	wt.mu.Unlock()

	if name, nameErr := windows.UTF16PtrFromString("TaskbarCreated"); nameErr == nil {
		if r, _, _ := procRegisterWindowMessage.Call(uintptr(unsafe.Pointer(name))); r != 0 {
			wt.taskbarCreatedMsg = uint32(r)
		}
	}

	hIcon := loadTrayIcon(wt.t.icon)
	wt.mu.Lock()
	wt.hIcon = hIcon
	wt.mu.Unlock()
	wt.addIcon()
	return nil
}

// addIcon 注册托盘图标。资源管理器未就绪时 NIM_ADD 会失败，重试若干次。
func (wt *winTray) addIcon() {
	nid := wt.notifyIconData()
	for attempt := 0; attempt < 10; attempt++ {
		if r, _, _ := procShellNotifyIcon.Call(nimAdd, uintptr(unsafe.Pointer(nid))); r != 0 {
			wt.mu.Lock()
			wt.added = true
			wt.mu.Unlock()
			return
		}
		select {
		case <-wt.t.quit:
			return
		case <-time.After(300 * time.Millisecond):
		}
	}
	wt.t.warnf("[Tray] Shell_NotifyIcon(NIM_ADD) failed after retries, tray icon not visible")
}

func (wt *winTray) notifyIconData() *notifyIconData {
	wt.mu.Lock()
	hwnd, hIcon := wt.hwnd, wt.hIcon
	wt.mu.Unlock()

	nid := &notifyIconData{
		Wnd:             hwnd,
		ID:              1,
		Flags:           niMessage | niIcon | niTip,
		CallbackMessage: wmTrayCallback,
		Icon:            hIcon,
	}
	nid.Size = uint32(unsafe.Sizeof(*nid))
	if tip, err := windows.UTF16FromString("合橱瑰・寻迹"); err == nil {
		copy(nid.Tip[:], tip)
	}
	return nid
}

func (wt *winTray) removeIcon() {
	wt.mu.Lock()
	hwnd, hIcon, added := wt.hwnd, wt.hIcon, wt.added
	wt.added = false
	wt.hIcon = 0
	wt.mu.Unlock()

	if added && hwnd != 0 {
		nid := &notifyIconData{Wnd: hwnd, ID: 1}
		nid.Size = uint32(unsafe.Sizeof(*nid))
		procShellNotifyIcon.Call(nimDelete, uintptr(unsafe.Pointer(nid)))
	}
	if hIcon != 0 {
		procDestroyIcon.Call(uintptr(hIcon))
	}
}

func (wt *winTray) wndProc(hwnd windows.Handle, message uint32, wParam, lParam uintptr) (lResult uintptr) {
	// Windows 回调里的 panic 会直接终止进程，必须就地兜住
	defer func() {
		if r := recover(); r != nil {
			wt.t.warnf("[Tray] wndProc panic (msg=0x%x): %v", message, r)
			lResult = 0
		}
	}()

	switch message {
	case wmCommand:
		switch uint32(wParam) & 0xFFFF {
		case menuIDShow:
			wt.t.showWindow()
		case menuIDQuit:
			wt.t.quitApp()
		}
		return 0

	case wmTrayCallback:
		switch uint32(lParam) & 0xFFFF {
		case wmLButtonDblClk:
			wt.t.showWindow()
		case wmRButtonUp, wmContextMenu:
			wt.showMenu(hwnd)
		}
		return 0

	case wmClose:
		procDestroyWindow.Call(uintptr(hwnd))
		return 0

	case wmDestroy:
		wt.removeIcon()
		procPostQuitMessage.Call(0)
		return 0

	default:
		// 资源管理器重启后托盘图标消失，需要重新注册
		if wt.taskbarCreatedMsg != 0 && message == wt.taskbarCreatedMsg {
			wt.addIcon()
			return 0
		}
		r, _, _ := procDefWindowProc.Call(uintptr(hwnd), uintptr(message), wParam, lParam)
		return r
	}
}

// showMenu 右键菜单：打开主界面 / 退出
func (wt *winTray) showMenu(hwnd windows.Handle) {
	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hMenu)

	appendMenu(hMenu, mfString, menuIDShow, "打开主界面")
	appendMenu(hMenu, mfSeparator, 0, "")
	appendMenu(hMenu, mfString, menuIDQuit, "退出")

	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	// MSDN：显示托盘菜单前需将窗口置前台，否则点击菜单以外区域菜单不会消失
	procSetForegroundWindow.Call(uintptr(hwnd))
	cmd, _, _ := procTrackPopupMenu.Call(hMenu,
		tpmReturnCmd|tpmRightButton,
		uintptr(pt.X), uintptr(pt.Y), 0, uintptr(hwnd), 0)
	procPostMessage.Call(uintptr(hwnd), wmNull, 0, 0)

	switch uint32(cmd) {
	case menuIDShow:
		wt.t.showWindow()
	case menuIDQuit:
		wt.t.quitApp()
	}
}

func appendMenu(hMenu, flags, id uintptr, text string) {
	var p *uint16
	if text != "" {
		p, _ = windows.UTF16PtrFromString(text)
	}
	procAppendMenu.Call(hMenu, flags, id, uintptr(unsafe.Pointer(p)))
}

// loadTrayIcon 由 ICO 字节加载托盘图标：写临时文件后 LoadImage（与 SDK 一致的常规做法）。
// 失败回退到系统默认应用图标，保证托盘至少可用。
func loadTrayIcon(icon []byte) windows.Handle {
	fallback := func() windows.Handle {
		h, _, _ := procLoadIcon.Call(0, idiApplication)
		return windows.Handle(h)
	}
	if len(icon) == 0 {
		return fallback()
	}

	sum := md5.Sum(icon)
	path := filepath.Join(os.TempDir(), "hechugui_tray_"+hex.EncodeToString(sum[:])+".ico")
	if _, err := os.Stat(path); err != nil {
		if err := os.WriteFile(path, icon, 0644); err != nil {
			return fallback()
		}
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return fallback()
	}
	cx, _, _ := procGetSystemMetrics.Call(smCxSmIcon)
	cy, _, _ := procGetSystemMetrics.Call(smCySmIcon)
	h, _, _ := procLoadImage.Call(0, uintptr(unsafe.Pointer(p)), imageIcon, cx, cy, lrLoadFromFile)
	if h == 0 {
		return fallback()
	}
	return windows.Handle(h)
}
