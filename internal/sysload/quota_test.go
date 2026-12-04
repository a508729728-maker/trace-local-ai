package sysload

import (
	"testing"
	"time"
)

// stubSampler 固定返回一份快照。
type stubSampler struct {
	snap Snapshot
}

func (s stubSampler) Start()           {}
func (s stubSampler) Stop()            {}
func (s stubSampler) Latest() Snapshot { return s.snap }

// stubMachine 只提供 EffectiveCeiling，其余方法空实现。
type stubMachine struct {
	ceiling float64
}

func (m stubMachine) Update(Snapshot) Budget    { return Budget{} }
func (m stubMachine) Current() Budget           { return Budget{} }
func (m stubMachine) ForceTurbo(time.Duration)  {}
func (m stubMachine) SetPaused(bool)            {}
func (m stubMachine) SetCPUCeiling(float64)     {}
func (m stubMachine) SetRedLines(RedLines)      {}
func (m stubMachine) EffectiveCeiling() float64 { return m.ceiling }
func (m stubMachine) OnGearChange(func(Budget)) {}

func TestQuotaAdjustsDutyAroundCeiling(t *testing.T) {
	sampler := &stubSampler{snap: Snapshot{Valid: true, SysCPU: 0.90}}
	q := NewQuotaController(sampler, stubMachine{ceiling: 0.70})

	q.tick()
	if got := q.DutySleepMs(); got != quotaStepUp {
		t.Fatalf("CPU 高于水位应增加休眠 %dms，得到 %dms", quotaStepUp, got)
	}
	q.tick()
	if got := q.DutySleepMs(); got != 2*quotaStepUp {
		t.Fatalf("第二次应累加到 %dms，得到 %dms", 2*quotaStepUp, got)
	}

	sampler.snap = Snapshot{Valid: true, SysCPU: 0.30}
	q.tick()
	if got := q.DutySleepMs(); got != 2*quotaStepUp-quotaStepDown {
		t.Fatalf("CPU 低于水位应下调 %dms，得到 %dms", quotaStepDown, got)
	}
}

func TestQuotaIgnoresDeadbandAndInvalid(t *testing.T) {
	q := NewQuotaController(stubSampler{snap: Snapshot{Valid: true, SysCPU: 0.72}}, stubMachine{ceiling: 0.70})
	q.tick()
	if got := q.DutySleepMs(); got != 0 {
		t.Fatalf("死区内不应调整，得到 %dms", got)
	}

	q = NewQuotaController(stubSampler{snap: Snapshot{Valid: false, SysCPU: 0.99}}, stubMachine{ceiling: 0.70})
	q.tick()
	if got := q.DutySleepMs(); got != 0 {
		t.Fatalf("采集失败不应调整，得到 %dms", got)
	}
}

func TestQuotaClampToMax(t *testing.T) {
	q := NewQuotaController(stubSampler{snap: Snapshot{Valid: true, SysCPU: 0.99}}, stubMachine{ceiling: 0.40})
	for i := 0; i < 20; i++ {
		q.tick()
	}
	if got := q.DutySleepMs(); got != quotaMaxDutyMs {
		t.Fatalf("休眠上限应为 %dms，得到 %dms", quotaMaxDutyMs, got)
	}
}
