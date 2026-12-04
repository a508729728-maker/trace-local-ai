//go:build windows

package pickup

import (
	"crypto/sha256"
	"fmt"
	"syscall"
	"unsafe"
)

// AcquireSingleInstance 通过命名互斥体保证同一数据目录仅运行一个实例。
// 数据目录（PluginDir）作互斥体名的唯一键：同目录互斥、不同目录（多套独立部署）互不干扰。
// 返回 false 表示已有实例在运行（已尝试把旧窗口带到前台），调用方应直接退出。
// 互斥体句柄不显式释放——进程退出时由系统回收，与进程生命周期天然一致。
func AcquireSingleInstance(dataDir string, windowTitle string) bool {
	const (
		errorAlreadyExists = 0xB7 // ERROR_ALREADY_EXISTS (183)
	)
	sum := sha256.Sum256([]byte(dataDir))
	name := fmt.Sprintf("Local\\notes-single-%x", sum[:8])

	ptr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return true // 名字构造失败：不阻塞启动（保护失败好过打不开）
	}
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	h, _, callErr := kernel32.NewProc("CreateMutexW").Call(0, 0, uintptr(unsafe.Pointer(ptr)))
	if h == 0 {
		return true // 创建失败（理论上不发生）：不阻塞启动
	}
	if errno, ok := callErr.(syscall.Errno); ok && errno == errorAlreadyExists {
		activateExistingWindow(windowTitle)
		return false
	}
	return true
}

// activateExistingWindow 按窗口标题找到已有实例并将其带到前台（重复双击的预期行为：
// 不是再开一个，而是把已经打开的那个亮出来）。
func activateExistingWindow(title string) {
	t, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return
	}
	user32 := syscall.NewLazyDLL("user32.dll")
	hwnd, _, _ := user32.NewProc("FindWindowW").Call(0, uintptr(unsafe.Pointer(t)))
	if hwnd != 0 {
		user32.NewProc("SetForegroundWindow").Call(hwnd)
	}
}
