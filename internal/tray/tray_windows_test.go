//go:build windows

package tray

import (
	"testing"
	"unsafe"
)

// Win32 结构体布局必须与 SDK 完全一致：
// cbSize/越界写一旦错位，Shell_NotifyIcon 会直接失败或读取到错误的回调消息，
// 表现为"托盘图标不出现 / 点击没反应"。这里用尺寸做回归护栏。
func TestWin32StructLayout(t *testing.T) {
	cases := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"NOTIFYICONDATAW", unsafe.Sizeof(notifyIconData{}), 976},
		{"MSG", unsafe.Sizeof(msg{}), 48},
		{"WNDCLASSEXW", unsafe.Sizeof(wndClassEx{}), 80},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s size = %d, want %d", c.name, c.got, c.want)
		}
	}
}
