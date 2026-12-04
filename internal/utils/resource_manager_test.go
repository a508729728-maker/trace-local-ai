package utils

import (
	"testing"
	"time"
)

func newRestartTestLogger(t *testing.T) *Logger {
	t.Helper()
	logger := NewLoggerWithDir(t.TempDir())
	t.Cleanup(logger.Close)
	return logger
}

// BIZ-006：Stop 关闭 stopCh 后必须能再次 Start（每轮索引复用同一管理器），
// 且重复 Start/Stop 不得叠加协程或 panic。
func TestResourceManagerRestartable(t *testing.T) {
	rm := NewResourceManager(newRestartTestLogger(t))

	rm.Start()
	rm.Start() // 幂等：不得叠加调速循环
	rm.Stop()
	rm.Stop() // 幂等：不得重复 close(panic)

	rm.Start()
	if !rm.started.Load() {
		t.Fatal("restart failed: started should be true")
	}
	select {
	case <-rm.stopCh:
		t.Fatal("stopCh should be recreated on restart")
	default:
	}
	rm.Stop()
}

// BIZ-006 同源缺陷：ResourceMonitor 同样存在「Stop 后无法重启」与重复启动叠加采样。
func TestResourceMonitorRestartable(t *testing.T) {
	m := NewResourceMonitor(newRestartTestLogger(t), time.Hour)

	m.Start()
	m.Start()
	m.Stop()
	m.Stop()

	m.Start()
	if !m.started.Load() {
		t.Fatal("restart failed: started should be true")
	}
	select {
	case <-m.stopCh:
		t.Fatal("stopCh should be recreated on restart")
	default:
	}
	m.Stop()
}
