//go:build !windows

package pickup

// AcquireSingleInstance 非 Windows 平台暂不做单实例保护，直接放行。
// （桌面笔记应用当前仅面向 Windows 打包；如后续覆盖其他平台再按平台机制补齐）
func AcquireSingleInstance(dataDir string, windowTitle string) bool { return true }
