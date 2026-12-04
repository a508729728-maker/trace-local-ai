package sysload

import (
	"sync/atomic"
	"testing"
	"time"
)

// fakeReader 按预设序列返回快照，用于验证 EMA 与发布逻辑。
type fakeReader struct {
	snaps []Snapshot
	idx   int32
	calls int32
}

func (r *fakeReader) Read() Snapshot {
	atomic.AddInt32(&r.calls, 1)
	i := int(atomic.AddInt32(&r.idx, 1)) - 1
	if i >= len(r.snaps) {
		i = len(r.snaps) - 1
	}
	return r.snaps[i]
}

func TestSamplerSmoothsContinuousMetrics(t *testing.T) {
	reader := &fakeReader{snaps: []Snapshot{
		{Valid: true, SysCPU: 0.2, DiskIOPct: 0.4},
		{Valid: true, SysCPU: 0.8, DiskIOPct: 0.6},
	}}
	s := newSampler(reader, Options{Alpha: 0.3})

	s.sample() // 首帧不平滑
	if got := s.Latest().SysCPU; got != 0.2 {
		t.Fatalf("首帧应保留原始值 0.2，得到 %.3f", got)
	}
	s.sample() // 0.2*0.7 + 0.8*0.3 = 0.38
	if got := s.Latest().SysCPU; got < 0.379 || got > 0.381 {
		t.Fatalf("第二帧应按 EMA 平滑为 0.38，得到 %.3f", got)
	}
}

func TestSamplerSkipsSmoothingOnInvalid(t *testing.T) {
	reader := &fakeReader{snaps: []Snapshot{
		{Valid: true, SysCPU: 0.5},
		{Valid: false, SysCPU: 0},
	}}
	s := newSampler(reader, Options{Alpha: 0.3})
	s.sample()
	s.sample()
	got := s.Latest()
	if got.Valid {
		t.Fatalf("采集失败时 Latest 应为 Valid=false")
	}
	if got.SysCPU != 0 {
		t.Fatalf("采集失败时不应沿用旧 CPU，得到 %.3f", got.SysCPU)
	}
}

func TestSamplerLatestBeforeStart(t *testing.T) {
	s := newSampler(&fakeReader{snaps: []Snapshot{{Valid: true}}}, Options{})
	if got := s.Latest(); got.Valid {
		t.Fatalf("尚未采样时 Latest 应返回零值快照")
	}
}

func TestSamplerStartStopIdempotent(t *testing.T) {
	reader := &fakeReader{snaps: []Snapshot{{Valid: true, SysCPU: 0.1}}}
	s := newSampler(reader, Options{Interval: 10 * time.Millisecond})

	s.Start()
	s.Start()
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) && atomic.LoadInt32(&reader.calls) < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	if atomic.LoadInt32(&reader.calls) < 2 {
		t.Fatalf("采样循环未启动，calls=%d", reader.calls)
	}

	s.Stop()
	s.Stop()
}

func TestSmoothSnapshotKeepsBoolFields(t *testing.T) {
	prev := Snapshot{At: time.Now(), Valid: true, SysCPU: 0.4, ScreenLocked: false}
	raw := Snapshot{At: time.Now(), Valid: true, SysCPU: 0.6, ScreenLocked: true}
	got := smoothSnapshot(prev, raw, 0.3)
	if !got.ScreenLocked {
		t.Fatalf("布尔字段不应参与平滑")
	}
	if got.SysCPU < 0.459 || got.SysCPU > 0.461 {
		t.Fatalf("SysCPU 应为 0.46，得到 %.3f", got.SysCPU)
	}
}
