package pickup

// 微信式截图跨屏 span 辅助（仅 Windows）。
//
// Wails v2 的 WindowFullscreen 只覆盖窗口当前所在显示器，无法跨多显示器铺满虚拟桌面；
// 且运行时不支持运行期切换 Frameless。因此用 user32 直接操作插件窗口：
//  1. FindWindowW 按窗口标题取 hwnd（标题 = 插件名，ShotBegin 已记录）；
//  2. SetWindowLongPtrW 剥离 WS_CAPTION|WS_THICKFRAME（标题栏 + 可调边框）；
//  3. SetWindowPos 把窗口铺满虚拟桌面（GetSystemMetrics 的 SM_*VIRTUALSCREEN，
//     物理像素，坐标可为负）并置顶 HWND_TOPMOST。
//
// 任一步失败由调用方回退旧的「WindowSetPosition(0,0)+WindowFullscreen」单屏全屏路径；
// 退出截图时由 restoreShotWindowStyle 在隐藏态恢复窗口样式，避免可见跳动。

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	user32                = syscall.NewLazyDLL("user32.dll")
	procFindWindowW       = user32.NewProc("FindWindowW")
	procGetWindowLongPtrW = user32.NewProc("GetWindowLongPtrW")
	procSetWindowLongPtrW = user32.NewProc("SetWindowLongPtrW")
	procSetWindowPos      = user32.NewProc("SetWindowPos")
	procGetSystemMetrics  = user32.NewProc("GetSystemMetrics")
)

// gwlStyle 定义为有类型变量：常量 -16 无法直接转换为 uintptr
var gwlStyle = int32(-16) // GWL_STYLE

const (
	wsCaption    = 0x00C00000
	wsThickframe = 0x00040000

	hwndTopmost   = ^uintptr(0) // (HWND)-1
	hwndNotopmost = ^uintptr(1) // (HWND)-2

	swpNosize       = 0x0001
	swpNomove       = 0x0002
	swpNoactivate   = 0x0010
	swpFramechanged = 0x0020
	swpShow         = 0x0040

	smXVirtualScreen  = 76
	smYVirtualScreen  = 77
	smCXVirtualScreen = 78
	smCYVirtualScreen = 79
)

// findWindowByTitle 按精确标题查找顶层窗口句柄（对隐藏窗口同样有效）
func findWindowByTitle(title string) (uintptr, error) {
	ptr, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return 0, err
	}
	hwnd, _, _ := procFindWindowW.Call(0, uintptr(unsafe.Pointer(ptr)))
	if hwnd == 0 {
		return 0, fmt.Errorf("窗口未找到: %s", title)
	}
	return hwnd, nil
}

// virtualScreenRect 返回虚拟桌面矩形（物理像素；多显示器时坐标可能为负）
func virtualScreenRect() (x, y, w, h int, ok bool) {
	get := func(idx uintptr) int {
		v, _, _ := procGetSystemMetrics.Call(idx)
		return int(int32(v))
	}
	x, y = get(smXVirtualScreen), get(smYVirtualScreen)
	w, h = get(smCXVirtualScreen), get(smCYVirtualScreen)
	return x, y, w, h, w > 0 && h > 0
}

// spanShotWindow 将指定 hwnd 窗口铺满整个虚拟桌面并置顶（物理像素坐标）
func spanShotWindow(hwnd uintptr, vx, vy, vw, vh int) error {
	style, _, _ := procGetWindowLongPtrW.Call(hwnd, uintptr(gwlStyle))
	next := style &^ uintptr(wsCaption|wsThickframe)
	procSetWindowLongPtrW.Call(hwnd, uintptr(gwlStyle), next)
	r1, _, _ := procSetWindowPos.Call(
		hwnd,
		hwndTopmost,
		uintptr(vx), uintptr(vy), uintptr(vw), uintptr(vh),
		uintptr(swpFramechanged|swpShow),
	)
	if r1 == 0 {
		return fmt.Errorf("SetWindowPos failed")
	}
	return nil
}

// restoreShotWindowStyle 恢复窗口标题栏与可调边框样式（应在窗口隐藏态调用，
// 仅改样式不移动窗口，几何还原交给 Wails 的 SetSize/SetPosition）
func restoreShotWindowStyle(hwnd uintptr) {
	style, _, _ := procGetWindowLongPtrW.Call(hwnd, uintptr(gwlStyle))
	procSetWindowLongPtrW.Call(hwnd, uintptr(gwlStyle), style|uintptr(wsCaption|wsThickframe))
	procSetWindowPos.Call(
		hwnd,
		hwndNotopmost,
		0, 0, 0, 0,
		uintptr(swpNomove|swpNosize|swpNoactivate|swpFramechanged),
	)
}
