package sysload

import (
	"sync"
	"sync/atomic"
	"time"
)

// Sampler 周期采集系统状态，并向其他组件发布最近一次快照。
type Sampler interface {
	Start()
	Stop()
	Latest() Snapshot
}

// SnapshotReader 是平台采集实现，便于单测注入。
type SnapshotReader interface {
	Read() Snapshot
}

// sampler 是 Sampler 的默认实现：2s ticker + EMA + 原子指针发布。
type sampler struct {
	opts   Options
	reader SnapshotReader
	cur    atomic.Pointer[Snapshot]
	stopCh chan struct{}

	startOnce sync.Once
	stopOnce  sync.Once
}

// NewSampler 创建按平台真实采集的采样器。
func NewSampler(opts Options) Sampler {
	return newSampler(newPlatformReader(), opts)
}

func newSampler(reader SnapshotReader, opts Options) *sampler {
	return &sampler{
		opts:   opts.withDefaults(),
		reader: reader,
		stopCh: make(chan struct{}),
	}
}

// Start 启动采样循环（幂等），启动时立即采集一次，避免 Latest 返回空快照。
func (s *sampler) Start() {
	s.startOnce.Do(func() {
		s.sample()
		go s.loop()
	})
}

// Stop 停止采样循环（幂等）。
func (s *sampler) Stop() {
	s.stopOnce.Do(func() {
		close(s.stopCh)
	})
}

// Latest 返回最近一次快照；尚未采样时返回零值（Valid=false）。
func (s *sampler) Latest() Snapshot {
	if p := s.cur.Load(); p != nil {
		return *p
	}
	return Snapshot{}
}

func (s *sampler) loop() {
	ticker := time.NewTicker(s.opts.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.sample()
		case <-s.stopCh:
			return
		}
	}
}

func (s *sampler) sample() {
	raw := s.reader.Read()
	if raw.At.IsZero() {
		raw.At = s.opts.Now()
	}
	var prev Snapshot
	if p := s.cur.Load(); p != nil {
		prev = *p
	}
	snapshot := smoothSnapshot(prev, raw, s.opts.Alpha)
	s.cur.Store(&snapshot)
}
