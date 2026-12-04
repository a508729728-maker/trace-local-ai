package sysload

import (
	"fmt"
	"sync"
	"time"
)

// Gear 是系统级调度档位。
type Gear int

const (
	// GearPaused 磁盘/电量红线触发或手动暂停：停止取新任务（内存红线只降频，不暂停）。
	GearPaused Gear = iota
	// GearEco 用户在场：最低节奏让路。
	GearEco
	// GearNormal 短时离开：中等节奏。
	GearNormal
	// GearTurbo 长时间离开或锁屏：全速，受 CPU 软上限约束。
	GearTurbo
)

// 档位允许的 CPU 上限。最终水位 = min(用户模式水位, 档位上限)。
const (
	ceilingPaused = 0
	ceilingEco    = 0.40
	ceilingNormal = 0.70
	ceilingTurbo  = 0.85
)

func (g Gear) String() string {
	switch g {
	case GearPaused:
		return "paused"
	case GearEco:
		return "eco"
	case GearNormal:
		return "normal"
	case GearTurbo:
		return "turbo"
	default:
		return "unknown"
	}
}

// Ceiling 返回该档位允许的 CPU 上限（0~1）。
func (g Gear) Ceiling() float64 {
	switch g {
	case GearEco:
		return ceilingEco
	case GearNormal:
		return ceilingNormal
	case GearTurbo:
		return ceilingTurbo
	default:
		return ceilingPaused
	}
}

// 档位判定阈值。
const (
	// idleEcoThreshold 空闲低于该值视为用户在场。
	idleEcoThreshold = 60 * time.Second
	// idleTurboThreshold 空闲达到该值才可能升 Turbo。
	idleTurboThreshold = 180 * time.Second
	// turboMinMemMB 升 Turbo 所需的可用内存下限。
	turboMinMemMB = 1500
	// turboMinBattery 电池供电时升 Turbo 所需的电量下限。
	turboMinBattery = 50
	// batteryPausePct 电池供电低于该电量直接暂停。
	batteryPausePct = 20
	// memRedlineReleaseFrac 已暂停时解除内存红线所需的回落幅度（内存使用率，0~1）。
	memRedlineReleaseFrac = 0.03
)

// Caps 是执行能力的硬件上界（由业务侧 ResolveEmbedConfig 提供）。
type Caps struct {
	Chunk   int // 单批 chunk 上限
	Workers int // 并发 worker 上限
}

func (c Caps) normalize() Caps {
	if c.Chunk <= 0 {
		c.Chunk = 128
	}
	if c.Workers <= 0 {
		c.Workers = 1
	}
	return c
}

// Budget 是档位向执行层输出的预算，执行层只能取 min，不得反向覆盖。
type Budget struct {
	Gear        Gear
	BatchBudget int     // 单轮 chunk 上限
	Workers     int     // 并发 worker 上限
	BaseSleepMs int     // 轮间基础休眠
	AllowTuning bool    // 是否允许推理参数爬山（仅 Turbo）
	CPUCeiling  float64 // 档位上限（未与用户模式水位取交集）
	Since       time.Time
	Reason      string
	OverrideEnd time.Time
}

// Machine 是档位机接口。
type Machine interface {
	Update(Snapshot) Budget
	Current() Budget
	ForceTurbo(d time.Duration)
	SetPaused(bool)
	SetCPUCeiling(float64)
	SetRedLines(RedLines)
	EffectiveCeiling() float64
	OnGearChange(func(Budget))
}

// gearMachine 是 Machine 的实现：滞回 + 冷却 + 红线优先。
type gearMachine struct {
	mu     sync.RWMutex
	caps   Caps
	opts   Options
	logger Logger
	red    RedLines

	cur          Budget
	modeCeiling  float64 // 用户资源模式水位，0 表示未设置
	manualPaused bool
	overrideEnd  time.Time

	pending      Gear
	pendingCount int
	lastChange   time.Time
	lastSnap     Snapshot

	listeners []func(Budget)
	notify    []Budget
}

// NewMachine 创建档位机，初始档位为 Normal。
func NewMachine(caps Caps, opts Options) Machine {
	opts = opts.withDefaults()
	logger := opts.Logger
	if logger == nil {
		logger = nopLogger{}
	}
	m := &gearMachine{
		caps:   caps.normalize(),
		opts:   opts,
		logger: logger,
		red:    DefaultRedLines(),
	}
	now := opts.Now()
	m.cur = budgetFor(GearNormal, m.caps, "init", now)
	// lastChange 保持零值：启动阶段不应被冷却期挡住第一次升/降档。
	return m
}

// Update 输入一次采样，返回最新预算。采集失败（Valid=false）时保持当前档位。
func (m *gearMachine) Update(s Snapshot) Budget {
	m.mu.Lock()
	if !s.Valid {
		b := m.cur
		m.mu.Unlock()
		return b
	}
	now := m.opts.Now()
	m.lastSnap = s
	m.evaluateLocked(now, s)
	b := m.cur
	notifications := m.takeNotificationsLocked()
	listeners := m.listenersCopyLocked()
	m.mu.Unlock()
	fire(listeners, notifications)
	return b
}

// Current 返回当前预算快照。
func (m *gearMachine) Current() Budget {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cur
}

// ForceTurbo 在 d 时长内强制 Turbo；红线仍然优先（内存红线期间保持 Eco 降频，
// 磁盘/电量红线期间保持 Paused）。
func (m *gearMachine) ForceTurbo(d time.Duration) {
	if d <= 0 {
		return
	}
	m.mu.Lock()
	now := m.opts.Now()
	m.overrideEnd = now.Add(d)
	if m.cur.Gear != GearPaused {
		if throttled, _ := m.memThrottleLocked(m.lastSnap); throttled {
			// 内存仍在红线上：只延长全速意愿，不真的升档
			m.cur.OverrideEnd = m.overrideEnd
		} else {
			m.applyLocked(GearTurbo, "override_turbo", now)
			m.cur.OverrideEnd = m.overrideEnd
		}
	}
	notifications := m.takeNotificationsLocked()
	listeners := m.listenersCopyLocked()
	m.mu.Unlock()
	fire(listeners, notifications)
}

// SetPaused 手动暂停/恢复。恢复时立即按最近一次采样重新判定。
func (m *gearMachine) SetPaused(paused bool) {
	m.mu.Lock()
	if m.manualPaused == paused {
		m.mu.Unlock()
		return
	}
	m.manualPaused = paused
	now := m.opts.Now()
	if paused {
		m.applyLocked(GearPaused, "paused_manual", now)
	} else if m.lastSnap.Valid {
		m.evaluateLocked(now, m.lastSnap)
	} else {
		// 启动采样前就暂停又恢复：无有效采样，按零值快照回到保守档，
		// 避免档位卡死在 Paused 导致所有任务永久阻塞
		m.evaluateLocked(now, Snapshot{})
	}
	notifications := m.takeNotificationsLocked()
	listeners := m.listenersCopyLocked()
	m.mu.Unlock()
	fire(listeners, notifications)
}

// SetCPUCeiling 设置用户资源模式的 CPU 水位（0~1），与档位上限取交集生效。
func (m *gearMachine) SetCPUCeiling(ceiling float64) {
	if ceiling < 0 {
		ceiling = 0
	}
	if ceiling > 1 {
		ceiling = 1
	}
	m.mu.Lock()
	m.modeCeiling = ceiling
	m.mu.Unlock()
}

// SetRedLines 更新资源红线阈值（非法值回落默认）。
func (m *gearMachine) SetRedLines(r RedLines) {
	r = r.withDefaults()
	m.mu.Lock()
	m.red = r
	m.mu.Unlock()
}

// EffectiveCeiling 返回 min(用户模式水位, 档位上限)，供占空比控制器使用。
func (m *gearMachine) EffectiveCeiling() float64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	gearCeiling := m.cur.Gear.Ceiling()
	if m.modeCeiling > 0 && m.modeCeiling < gearCeiling {
		return m.modeCeiling
	}
	return gearCeiling
}

// OnGearChange 注册档位跳变回调（低频，回调需保持非阻塞）。
func (m *gearMachine) OnGearChange(fn func(Budget)) {
	if fn == nil {
		return
	}
	m.mu.Lock()
	m.listeners = append(m.listeners, fn)
	m.mu.Unlock()
}

// evaluateLocked 计算并应用档位，返回是否发生跳变。
func (m *gearMachine) evaluateLocked(now time.Time, s Snapshot) bool {
	if paused, reason := m.pausedLocked(s); paused {
		if m.cur.Gear == GearPaused {
			m.cur.Reason = reason
			return false
		}
		return m.applyLocked(GearPaused, reason, now)
	}

	// 内存红线：降频而非暂停——压到 Eco 档（更低 CPU 水位 + 更小批次 + 占空比休眠），
	// 保证索引/检索仍在推进，只是变慢；只有磁盘/电量红线与手动暂停才真正停任务。
	if throttled, reason := m.memThrottleLocked(s); throttled {
		if m.cur.Gear == GearEco && m.cur.Reason == reason {
			return false
		}
		return m.applyLocked(GearEco, reason, now)
	}

	// 红线解除/手动恢复：回到期望档，但不允许直接跳 Turbo。
	// 历史实现无冷却、无上限直接 apply：内存红线边缘反复 paused↔turbo（日志 176 次/日），
	// 且 paused→turbo 会让 worker 立刻全速开工，马上再次撞红线。
	if m.cur.Gear == GearPaused {
		// 手动恢复立即生效（用户意图优先）；自动红线恢复需满足最短保持时间，
		// 否则内存贴着红线时会 paused↔turbo 每几十秒抖动一次。
		if m.cur.Reason != "paused_manual" && now.Sub(m.lastChange) < m.opts.Cooldown {
			return false
		}
		gear, reason := m.desiredLocked(now, s)
		if gear == GearTurbo {
			gear, reason = GearNormal, "resume_from_pause"
		}
		return m.applyLocked(gear, reason, now)
	}

	gear, reason := m.desiredLocked(now, s)
	if gear == m.cur.Gear {
		m.pending = gear
		m.pendingCount = 0
		m.cur.Reason = reason
		return false
	}
	if gear != m.pending {
		m.pending = gear
		m.pendingCount = 0
	}
	m.pendingCount++
	if m.pendingCount < hysteresisSamples {
		return false
	}
	if now.Sub(m.lastChange) < m.opts.Cooldown {
		return false
	}
	return m.applyLocked(gear, reason, now)
}

// pausedLocked 判定是否暂停任务。手动暂停立即生效；磁盘/电量红线进入后需跌破
// 释放阈值才解除（释放滞回防止贴线抖动，反复打断索引批次）。
// 注意：内存红线不走暂停，而是降频到 Eco（见 memThrottleLocked）。
func (m *gearMachine) pausedLocked(s Snapshot) (bool, string) {
	if m.manualPaused {
		return true, "paused_manual"
	}
	if s.DiskFreeMB > 0 && s.DiskFreeMB < m.red.DiskFreeMB {
		return true, "disk_redline"
	}
	if s.OnBattery && s.BatteryPercent >= 0 && s.BatteryPercent < batteryPausePct {
		return true, "battery_low"
	}
	return false, ""
}

// memThrottleLocked 判定内存红线是否触发降频。
// 滞回：降频期间把阈值下调 memRedlineReleaseFrac，避免内存贴着红线时 eco↔normal 抖动；
// 降频只会压档、不会停任务，恢复时走正常 expected 档位判定（含冷却与采样滞回）。
func (m *gearMachine) memThrottleLocked(s Snapshot) (bool, string) {
	memPct := m.red.MemUsagePct
	if m.cur.Reason == "mem_redline" {
		memPct -= memRedlineReleaseFrac
	}
	if s.MemUsage() >= memPct {
		return true, "mem_redline"
	}
	return false, ""
}

// desiredLocked 只依据 L1 外生信号判定期望档位。
func (m *gearMachine) desiredLocked(now time.Time, s Snapshot) (Gear, string) {
	if now.Before(m.overrideEnd) {
		return GearTurbo, "override_turbo"
	}
	if s.ScreenLocked {
		return GearTurbo, "screen_locked"
	}
	if s.SelfForeground {
		return GearEco, "self_foreground"
	}
	if s.FullscreenApp {
		return GearEco, "fullscreen_app"
	}
	idleSec := int(s.IdleDuration / time.Second)
	switch {
	case s.IdleDuration < idleEcoThreshold:
		return GearEco, fmt.Sprintf("user_idle_%ds", idleSec)
	case s.IdleDuration < idleTurboThreshold:
		return GearNormal, fmt.Sprintf("user_idle_%ds", idleSec)
	}
	if s.MemAvailableMB < turboMinMemMB {
		return GearNormal, "idle_mem_low"
	}
	if !s.OnBattery || s.BatteryPercent < 0 || s.BatteryPercent >= turboMinBattery {
		return GearTurbo, fmt.Sprintf("user_idle_%ds", idleSec)
	}
	return GearNormal, "idle_battery_low"
}

// applyLocked 切换档位并登记通知（通知在解锁后派发）。
func (m *gearMachine) applyLocked(gear Gear, reason string, now time.Time) bool {
	prev := m.cur
	budget := budgetFor(gear, m.caps, reason, now)
	m.cur = budget
	m.pending = gear
	m.pendingCount = 0
	m.lastChange = now
	m.notify = append(m.notify, budget)
	m.logger.Info("[sysload] gear: %s→%s reason=%s", prev.Gear, gear, reason)
	return true
}

func (m *gearMachine) takeNotificationsLocked() []Budget {
	if len(m.notify) == 0 {
		return nil
	}
	out := m.notify
	m.notify = nil
	return out
}

func (m *gearMachine) listenersCopyLocked() []func(Budget) {
	if len(m.listeners) == 0 {
		return nil
	}
	out := make([]func(Budget), len(m.listeners))
	copy(out, m.listeners)
	return out
}

func fire(listeners []func(Budget), budgets []Budget) {
	for _, b := range budgets {
		for _, fn := range listeners {
			fn(b)
		}
	}
}

// budgetFor 按档位推导预算。所有上限都不超过 Caps。
func budgetFor(gear Gear, caps Caps, reason string, now time.Time) Budget {
	b := Budget{
		Gear:       gear,
		Reason:     reason,
		Since:      now,
		CPUCeiling: gear.Ceiling(),
	}
	switch gear {
	case GearEco:
		b.BatchBudget = maxInt(32, caps.Chunk/4)
		b.Workers = maxInt(1, caps.Workers/4)
		b.BaseSleepMs = 800
	case GearNormal:
		b.BatchBudget = maxInt(64, caps.Chunk*3/5)
		b.Workers = maxInt(1, caps.Workers/2)
		b.BaseSleepMs = 200
	case GearTurbo:
		b.BatchBudget = caps.Chunk
		b.Workers = caps.Workers
		b.AllowTuning = true
	}
	if b.BatchBudget > caps.Chunk {
		b.BatchBudget = caps.Chunk
	}
	if b.Workers > caps.Workers {
		b.Workers = caps.Workers
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
