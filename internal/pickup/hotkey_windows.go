//go:build windows

package pickup

// Windows 全局快捷键实现：RegisterHotKey(hwnd=NULL) + 独立线程消息循环。
//
// 为何不用 Wails 主线程：RegisterHotKey 把 WM_HOTKEY 投递到「注册线程」的消息队列，
// Wails 主线程已有自己的消息泵，侵入它风险高；这里用独立 goroutine 锁定 OS 线程，
// 在该线程上注册并 GetMessage 循环。注销时向该线程投递 WM_QUIT，循环退出后
// 同线程 UnregisterHotKey，保证线程亲和性符合 Win32 要求。

import (
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmHotkeyUser = 0x0312 // WM_HOTKEY
	wmQuitThread = 0x0012 // WM_QUIT

	modAlt      = 0x0001
	modControl  = 0x0002
	modShift    = 0x0004
	modWin      = 0x0008
	modNoRepeat = 0x4000 // 按住不放不重复触发（Vista+）

	// hotkeyRegisterID 同一插件进程同一时刻只注册一个快捷键，固定 ID 即可
	hotkeyRegisterID = 1
)

var (
	// user32 复用 shot_span_windows.go 中已加载的实例，避免重复声明
	procRegisterHotKey    = user32.NewProc("RegisterHotKey")
	procUnregisterHotKey  = user32.NewProc("UnregisterHotKey")
	procGetMessageW       = user32.NewProc("GetMessageW")
	procPostThreadMessage = user32.NewProc("PostThreadMessageW")
)

// winMsg MSG 结构（仅消息分发所需字段）
type winMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      struct{ x, y int32 }
}

// hotkeyRegistration 一次全局快捷键注册的生命周期
type hotkeyRegistration struct {
	mu       sync.Mutex
	threadID uint32
	stopped  bool
	done     chan struct{}
}

// registerGlobalHotkey 在独立 OS 线程注册全局快捷键，触发时回调 cb（新 goroutine 执行）。
// 注册失败（被其他程序占用等）立即返回错误，不产生残留线程。
func registerGlobalHotkey(c hotkeyCombo, cb func()) (*hotkeyRegistration, error) {
	mods := uint32(modNoRepeat)
	if c.Ctrl {
		mods |= modControl
	}
	if c.Shift {
		mods |= modShift
	}
	if c.Alt {
		mods |= modAlt
	}
	if c.Win {
		mods |= modWin
	}
	vk, ok := hotkeyVKCode(c.Key)
	if !ok {
		return nil, fmt.Errorf("不支持的按键：%s", c.Key)
	}

	reg := &hotkeyRegistration{done: make(chan struct{})}
	errCh := make(chan error, 1)
	ready := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		reg.mu.Lock()
		reg.threadID = windows.GetCurrentThreadId()
		reg.mu.Unlock()
		close(ready)

		ret, _, callErr := procRegisterHotKey.Call(0, hotkeyRegisterID, uintptr(mods), uintptr(vk))
		if ret == 0 {
			errCh <- fmt.Errorf("快捷键注册失败（%v），可能已被其他程序占用", callErr)
			close(reg.done)
			return
		}
		errCh <- nil

		var m winMsg
		for {
			got, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			// 返回 0 = 收到 WM_QUIT；-1 = 出错
			if got == 0 || got == ^uintptr(0) {
				break
			}
			if m.message == wmQuitThread {
				break
			}
			if m.message == wmHotkeyUser && m.wParam == hotkeyRegisterID && cb != nil {
				go cb()
			}
		}
		procUnregisterHotKey.Call(0, hotkeyRegisterID)
		close(reg.done)
	}()

	<-ready
	if err := <-errCh; err != nil {
		return nil, err
	}
	return reg, nil
}

// stop 投递 WM_QUIT 结束消息循环并等待注册线程退出（幂等）
func (h *hotkeyRegistration) stop() {
	h.mu.Lock()
	tid := h.threadID
	stopped := h.stopped
	h.stopped = true
	h.mu.Unlock()
	if stopped || tid == 0 {
		return
	}
	procPostThreadMessage.Call(uintptr(tid), wmQuitThread, 0, 0)
	<-h.done
}

// hotkeyVKCode 主键 → Windows 虚拟键码
func hotkeyVKCode(key string) (uint32, bool) {
	if len(key) == 1 {
		b := key[0]
		switch {
		case b >= 'A' && b <= 'Z': // 0x41-0x5A
			return uint32(b), true
		case b >= '0' && b <= '9': // 0x30-0x39
			return uint32(b), true
		}
	}
	switch key {
	case "Space":
		return 0x20, true
	case "PrintScreen":
		return 0x2C, true
	}
	// F1-F12 → 0x70-0x7B
	if len(key) >= 2 && key[0] == 'F' {
		n := 0
		for _, ch := range key[1:] {
			if ch < '0' || ch > '9' {
				return 0, false
			}
			n = n*10 + int(ch-'0')
		}
		if n >= 1 && n <= 12 {
			return uint32(0x70 + n - 1), true
		}
	}
	return 0, false
}
