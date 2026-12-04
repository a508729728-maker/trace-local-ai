//go:build !windows

package pickup

// 非 Windows 平台的跨屏 span 桩：保持 pickup 包可编译，
// 调用方（shot_wechat.go）拿到错误后自动回退单屏全屏路径。

import "fmt"

func findWindowByTitle(string) (uintptr, error) { return 0, fmt.Errorf("仅支持 Windows") }

func virtualScreenRect() (x, y, w, h int, ok bool) { return 0, 0, 0, 0, false }

func spanShotWindow(uintptr, int, int, int, int) error { return fmt.Errorf("仅支持 Windows") }

func restoreShotWindowStyle(uintptr) {}
