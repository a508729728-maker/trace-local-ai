//go:build !windows

package sysload

import "time"

// stubReader 是非 Windows 平台的空桩：采集恒失败，档位机据此保持当前档。
type stubReader struct{}

func newPlatformReader() SnapshotReader {
	return stubReader{}
}

func (stubReader) Read() Snapshot {
	return Snapshot{At: time.Now(), BatteryPercent: -1, Valid: false}
}
