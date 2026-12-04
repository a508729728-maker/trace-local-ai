//go:build windows

package sysload

import "testing"

// TestPlatformReaderSmoke 验证 Win32 采集链路可用（无法采集时降级跳过）。
func TestPlatformReaderSmoke(t *testing.T) {
	s := newPlatformReader().Read()
	t.Logf("snapshot: valid=%v idle=%s locked=%v selfFg=%v fullscreen=%v mem=%d/%dMB diskFree=%dMB cpu=%.3f battery=%d",
		s.Valid, s.IdleDuration, s.ScreenLocked, s.SelfForeground, s.FullscreenApp,
		s.MemAvailableMB, s.MemTotalMB, s.DiskFreeMB, s.SysCPU, s.BatteryPercent)

	if !s.Valid {
		t.Skip("当前会话无法采集系统状态（非交互会话），跳过实机校验")
	}
	if s.MemTotalMB == 0 || s.MemAvailableMB > s.MemTotalMB {
		t.Fatalf("内存采集异常：avail=%d total=%d", s.MemAvailableMB, s.MemTotalMB)
	}
	if s.DiskFreeMB == 0 {
		t.Fatalf("磁盘剩余空间采集异常：%dMB", s.DiskFreeMB)
	}
	if s.BatteryPercent < -1 || s.BatteryPercent > 100 {
		t.Fatalf("电量采集异常：%d", s.BatteryPercent)
	}
}
