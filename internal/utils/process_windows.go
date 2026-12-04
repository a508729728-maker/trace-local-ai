package utils

import "syscall"

// HiddenSysProcAttr 返回隐藏子进程控制台窗口的 SysProcAttr（Windows 专用）。
// HideWindow:    隐藏窗口
// CreationFlags: CREATE_NO_WINDOW (0x08000000) — 从根源杜绝控制台闪黑框
//
// 所有 exec.Command 调用都应设置 cmd.SysProcAttr = utils.HiddenSysProcAttr()，
// 否则 Windows 下会弹出终端黑框（尤其是 taskkill、cmd /C 等控制台程序）。
func HiddenSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
}
