package sysload

import (
	"testing"
	"time"
)

// fakeClock 是可手动推进的时钟，保证档位测试确定性。
type fakeClock struct {
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.Local)}
}

func (c *fakeClock) Now() time.Time { return c.now }

func (c *fakeClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

func newTestMachine(caps Caps) (*gearMachine, *fakeClock) {
	clock := newFakeClock()
	m := NewMachine(caps, Options{Now: clock.Now}).(*gearMachine)
	return m, clock
}

// healthySnap 构造一份不触发任何红线的快照。
func healthySnap(idle time.Duration) Snapshot {
	return Snapshot{
		Valid:          true,
		IdleDuration:   idle,
		MemTotalMB:     16000,
		MemAvailableMB: 8000,
		DiskFreeMB:     100 * 1024,
		BatteryPercent: 100,
	}
}

// step 推进 2s 后喂一次采样，返回最新预算。
func step(m *gearMachine, clock *fakeClock, s Snapshot) Budget {
	clock.Advance(DefaultInterval)
	return m.Update(s)
}

func TestGearLockedEscalatesToTurboAfterHysteresis(t *testing.T) {
	m, clock := newTestMachine(Caps{Chunk: 384, Workers: 8})

	s := healthySnap(5 * time.Second)
	s.ScreenLocked = true

	if b := step(m, clock, s); b.Gear != GearNormal {
		t.Fatalf("第 1 次采样不应跳档，得到 %s", b.Gear)
	}
	if b := step(m, clock, s); b.Gear != GearNormal {
		t.Fatalf("第 2 次采样不应跳档，得到 %s", b.Gear)
	}
	if b := step(m, clock, s); b.Gear != GearTurbo {
		t.Fatalf("连续 3 次锁屏后应升 Turbo，得到 %s", b.Gear)
	}
}

func TestGearUserReturnFallsBackToEco(t *testing.T) {
	m, clock := newTestMachine(Caps{Chunk: 384, Workers: 8})

	locked := healthySnap(5 * time.Second)
	locked.ScreenLocked = true
	for i := 0; i < 3; i++ {
		step(m, clock, locked)
	}
	if m.Current().Gear != GearTurbo {
		t.Fatalf("前置条件失败：应处于 Turbo，实际 %s", m.Current().Gear)
	}

	clock.Advance(DefaultCooldown)
	active := healthySnap(3 * time.Second)
	var b Budget
	for i := 0; i < 3; i++ {
		b = step(m, clock, active)
	}
	if b.Gear != GearEco {
		t.Fatalf("用户回来后应降为 Eco，得到 %s", b.Gear)
	}
}

func TestGearCooldownBlocksImmediateFlip(t *testing.T) {
	m, clock := newTestMachine(Caps{Chunk: 384, Workers: 8})

	locked := healthySnap(5 * time.Second)
	locked.ScreenLocked = true
	for i := 0; i < 3; i++ {
		step(m, clock, locked)
	}

	// 跳变后 10s 内条件反转，冷却期应压制跳变。
	active := healthySnap(2 * time.Second)
	for i := 0; i < 3; i++ {
		if b := step(m, clock, active); b.Gear != GearTurbo {
			t.Fatalf("冷却期内不应降档，得到 %s", b.Gear)
		}
	}
}

func TestGearMemRedlineThrottlesToEco(t *testing.T) {
	m, clock := newTestMachine(Caps{Chunk: 384, Workers: 8})

	s := healthySnap(time.Minute)
	s.MemTotalMB = 1000
	s.MemAvailableMB = 100 // 使用率 90% ≥ 80%

	if b := step(m, clock, s); b.Gear != GearEco || b.Reason != "mem_redline" {
		t.Fatalf("内存红线应降频到 Eco（不是暂停），得到 %s/%s", b.Gear, b.Reason)
	}

	// 红线优先于手动全速。
	m.ForceTurbo(30 * time.Minute)
	if b := m.Current(); b.Gear != GearEco {
		t.Fatalf("红线期间 ForceTurbo 不应升档，得到 %s", b.Gear)
	}
}

func TestGearDiskRedlinePauses(t *testing.T) {
	m, clock := newTestMachine(Caps{Chunk: 384, Workers: 8})

	s := healthySnap(time.Minute)
	s.DiskFreeMB = 512

	if b := step(m, clock, s); b.Gear != GearPaused || b.Reason != "disk_redline" {
		t.Fatalf("磁盘红线应立即暂停，得到 %s/%s", b.Gear, b.Reason)
	}
}

func TestGearBatteryLowPauses(t *testing.T) {
	m, clock := newTestMachine(Caps{Chunk: 384, Workers: 8})

	s := healthySnap(time.Minute)
	s.OnBattery = true
	s.BatteryPercent = 15

	if b := step(m, clock, s); b.Gear != GearPaused || b.Reason != "battery_low" {
		t.Fatalf("电池低电量应立即暂停，得到 %s/%s", b.Gear, b.Reason)
	}
}

func TestGearForceTurboOverridesAndExpires(t *testing.T) {
	m, clock := newTestMachine(Caps{Chunk: 384, Workers: 8})

	active := healthySnap(3 * time.Second)
	for i := 0; i < 3; i++ {
		step(m, clock, active)
	}
	if m.Current().Gear != GearEco {
		t.Fatalf("前置条件失败：应处于 Eco，实际 %s", m.Current().Gear)
	}

	m.ForceTurbo(30 * time.Minute)
	if b := m.Current(); b.Gear != GearTurbo || b.Reason != "override_turbo" {
		t.Fatalf("手动全速应立即生效，得到 %s/%s", b.Gear, b.Reason)
	}

	clock.Advance(31 * time.Minute)
	var b Budget
	for i := 0; i < 3; i++ {
		b = step(m, clock, active)
	}
	if b.Gear != GearEco {
		t.Fatalf("全速到期后应回落 Eco，得到 %s", b.Gear)
	}
}

func TestGearCPUDoesNotAffectGear(t *testing.T) {
	m, clock := newTestMachine(Caps{Chunk: 384, Workers: 8})

	s := healthySnap(5 * time.Second)
	for i := 0; i < 3; i++ {
		step(m, clock, s)
	}
	base := m.Current().Gear
	if base != GearEco {
		t.Fatalf("前置条件失败：应处于 Eco，实际 %s", base)
	}

	for cpu := 0.1; cpu <= 1.0; cpu += 0.1 {
		s.SysCPU = cpu
		if got := step(m, clock, s).Gear; got != base {
			t.Fatalf("CPU=%.1f 改变了档位：%s → %s", cpu, base, got)
		}
	}
}

func TestGearInvalidSnapshotKeepsGear(t *testing.T) {
	m, clock := newTestMachine(Caps{Chunk: 384, Workers: 8})

	locked := healthySnap(5 * time.Second)
	locked.ScreenLocked = true
	for i := 0; i < 3; i++ {
		step(m, clock, locked)
	}
	before := m.Current()

	invalid := Snapshot{Valid: false}
	if b := step(m, clock, invalid); b.Gear != before.Gear || b.Reason != before.Reason {
		t.Fatalf("采集失败应保持档位，期望 %s/%s，得到 %s/%s", before.Gear, before.Reason, b.Gear, b.Reason)
	}
}

func TestGearPauseAndResume(t *testing.T) {
	m, clock := newTestMachine(Caps{Chunk: 384, Workers: 8})

	active := healthySnap(5 * time.Second)
	step(m, clock, active) // 建立有效采样基准

	m.SetPaused(true)
	if b := m.Current(); b.Gear != GearPaused || b.Reason != "paused_manual" {
		t.Fatalf("手动暂停应立即生效，得到 %s/%s", b.Gear, b.Reason)
	}
	m.SetPaused(false)
	if b := m.Current(); b.Gear == GearPaused {
		t.Fatalf("恢复后不应仍处于 Paused，得到 %s", b.Gear)
	}
}

func TestEffectiveCeilingIntersection(t *testing.T) {
	m, clock := newTestMachine(Caps{Chunk: 384, Workers: 8})

	// Normal 档位 0.70，性能模式 0.85 → 交集 0.70。
	m.SetCPUCeiling(0.85)
	if got := m.EffectiveCeiling(); got != ceilingNormal {
		t.Fatalf("Normal 档位应交集为 %.2f，得到 %.2f", ceilingNormal, got)
	}

	// 实时切到 Eco：Eco 0.40 与 0.85 交集 0.40。
	active := healthySnap(5 * time.Second)
	for i := 0; i < 3; i++ {
		step(m, clock, active)
	}
	if got := m.EffectiveCeiling(); got != ceilingEco {
		t.Fatalf("Eco 档位应交集为 %.2f，得到 %.2f", ceilingEco, got)
	}

	// 节能 0.40 与 Eco 0.40 交集 0.40；切到 Turbo 仍受 0.40 限制。
	m.SetCPUCeiling(0.40)
	locked := healthySnap(5 * time.Second)
	locked.ScreenLocked = true
	clock.Advance(DefaultCooldown)
	for i := 0; i < 3; i++ {
		step(m, clock, locked)
	}
	if got := m.EffectiveCeiling(); got != 0.40 {
		t.Fatalf("节能模式在 Turbo 档位应为 0.40，得到 %.2f", got)
	}
}

func TestBudgetRespectsCaps(t *testing.T) {
	caps := Caps{Chunk: 384, Workers: 8}

	eco := budgetFor(GearEco, caps, "test", time.Time{})
	if eco.BatchBudget != 96 || eco.Workers != 2 || eco.BaseSleepMs != 800 || eco.AllowTuning {
		t.Fatalf("Eco 预算不符合预期：%+v", eco)
	}

	normal := budgetFor(GearNormal, caps, "test", time.Time{})
	if normal.BatchBudget != 230 || normal.Workers != 4 || normal.BaseSleepMs != 200 || normal.AllowTuning {
		t.Fatalf("Normal 预算不符合预期：%+v", normal)
	}

	turbo := budgetFor(GearTurbo, caps, "test", time.Time{})
	if turbo.BatchBudget != 384 || turbo.Workers != 8 || turbo.BaseSleepMs != 0 || !turbo.AllowTuning {
		t.Fatalf("Turbo 预算不符合预期：%+v", turbo)
	}

	paused := budgetFor(GearPaused, caps, "test", time.Time{})
	if paused.BatchBudget != 0 || paused.Workers != 0 || paused.AllowTuning || paused.CPUCeiling != 0 {
		t.Fatalf("Paused 预算不符合预期：%+v", paused)
	}

	small := budgetFor(GearTurbo, Caps{Chunk: 32, Workers: 1}, "test", time.Time{})
	if small.BatchBudget > 32 || small.Workers > 1 {
		t.Fatalf("预算不得超过 Caps：%+v", small)
	}
}

func TestGearChangeCallback(t *testing.T) {
	clock := newFakeClock()
	m := NewMachine(Caps{Chunk: 384, Workers: 8}, Options{Now: clock.Now})

	got := make([]Gear, 0, 4)
	m.OnGearChange(func(b Budget) { got = append(got, b.Gear) })

	locked := healthySnap(5 * time.Second)
	locked.ScreenLocked = true
	for i := 0; i < 3; i++ {
		clock.Advance(DefaultInterval)
		m.Update(locked)
	}
	if len(got) != 1 || got[0] != GearTurbo {
		t.Fatalf("回调应收到 1 次 Turbo 跳变，得到 %v", got)
	}
}
