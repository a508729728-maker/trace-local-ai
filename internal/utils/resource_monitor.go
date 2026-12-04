package utils

import (
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

// ResourceSnapshot 资源快照
type ResourceSnapshot struct {
	Timestamp      time.Time
	AllocMB        float64
	TotalAllocMB   float64
	SysMB          float64
	NumGoroutines  int
	NumCPU         int
	HeapObjects    uint64
	GCCount        uint32
	GCPauseMs      float64
	FilesProcessed int64
	FilesPerSec    float64
	// 扩展业务指标
	IndexingActive   bool    // 是否正在索引
	IndexProgress    float64 // 索引进度(%)
	BatchInsertCount int64   // 批量插入次数
	DBWriteLatency   float64 // 数据库写入延迟(ms)
}

// ResourceMonitor 系统资源监控器
type ResourceMonitor struct {
	logger         *Logger
	startMu        sync.Mutex // 保护 stopCh 重建与 started/stopped 状态切换
	stopCh         chan struct{}
	started        atomic.Bool
	stopped        atomic.Bool
	filesProcessed atomic.Int64
	lastSnapshot   atomic.Value
	interval       time.Duration
}

// NewResourceMonitor 创建资源监控器
func NewResourceMonitor(logger *Logger, interval time.Duration) *ResourceMonitor {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	return &ResourceMonitor{
		logger:   logger,
		stopCh:   make(chan struct{}),
		interval: interval,
	}
}

// Start 启动监控（Stop 后可再次 Start；重复调用不会叠加采样协程）
func (m *ResourceMonitor) Start() {
	m.startMu.Lock()
	defer m.startMu.Unlock()
	if m.started.Load() {
		return
	}
	// 上一轮 Stop 已关闭 stopCh：重启必须换新 channel
	m.stopCh = make(chan struct{})
	ch := m.stopCh
	m.stopped.Store(false)
	m.started.Store(true)

	go func() {
		ticker := time.NewTicker(m.interval)
		defer ticker.Stop()

		var lastFiles int64
		var lastTime = time.Now()

		for {
			select {
			case <-ticker.C:
				snapshot := m.capture(lastFiles, lastTime)
				lastFiles = snapshot.FilesProcessed
				lastTime = snapshot.Timestamp
				m.lastSnapshot.Store(snapshot)
				m.logSnapshot(snapshot)
			case <-ch:
				return
			}
		}
	}()
}

// Stop 停止监控（幂等）
func (m *ResourceMonitor) Stop() {
	m.startMu.Lock()
	defer m.startMu.Unlock()
	if !m.started.Swap(false) {
		return
	}
	close(m.stopCh)
	m.stopped.Store(true)
}

// IncrementFilesProcessed 增加已处理文件计数
func (m *ResourceMonitor) IncrementFilesProcessed(delta int64) {
	m.filesProcessed.Add(delta)
}

// GetFilesProcessed 返回累计已处理文件数（实时值，无需等快照周期）。
// 用于退出等待时判断索引是否仍在推进（有进度则延长优雅等待）。
func (m *ResourceMonitor) GetFilesProcessed() int64 {
	return m.filesProcessed.Load()
}

// GetLastSnapshot 获取最后一次快照
func (m *ResourceMonitor) GetLastSnapshot() *ResourceSnapshot {
	if v := m.lastSnapshot.Load(); v != nil {
		s := v.(ResourceSnapshot)
		return &s
	}
	return nil
}

func (m *ResourceMonitor) capture(lastFiles int64, lastTime time.Time) ResourceSnapshot {
	var memStats runtime.MemStats
	runtime.ReadMemStats(&memStats)

	now := time.Now()
	filesProcessed := m.filesProcessed.Load()

	var filesPerSec float64
	elapsed := now.Sub(lastTime).Seconds()
	if elapsed > 0 && filesProcessed > lastFiles {
		filesPerSec = float64(filesProcessed-lastFiles) / elapsed
	}

	return ResourceSnapshot{
		Timestamp:      now,
		AllocMB:        float64(memStats.Alloc) / 1024 / 1024,
		TotalAllocMB:   float64(memStats.TotalAlloc) / 1024 / 1024,
		SysMB:          float64(memStats.Sys) / 1024 / 1024,
		NumGoroutines:  runtime.NumGoroutine(),
		NumCPU:         runtime.NumCPU(),
		HeapObjects:    memStats.HeapObjects,
		GCCount:        memStats.NumGC,
		GCPauseMs:      float64(memStats.PauseNs[(memStats.NumGC+255)%256]) / 1e6,
		FilesProcessed: filesProcessed,
		FilesPerSec:    filesPerSec,
	}
}

func (m *ResourceMonitor) logSnapshot(s ResourceSnapshot) {
	m.logger.Infof(
		"[ResourceMonitor] CPU=%d cores | Goroutines=%d | Alloc=%.1fMB | Sys=%.1fMB | HeapObjects=%d | GC=%d(%.2fms) | Files=%d(%.0f/s)",
		s.NumCPU,
		s.NumGoroutines,
		s.AllocMB,
		s.SysMB,
		s.HeapObjects,
		s.GCCount,
		s.GCPauseMs,
		s.FilesProcessed,
		s.FilesPerSec,
	)
}
