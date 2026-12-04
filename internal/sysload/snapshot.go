// Package sysload 提供系统级闲时调度决策：采集系统负载、判定档位、给出执行预算。
//
// 三条不变式（后续接入执行层时不得违反）：
//  1. 只输出上限：执行器的目标值一律取 min(档位预算, 其他调速器)，不做反向覆盖。
//  2. 外环只读外生信号：空闲时长/锁屏/前台窗口独占升降档权；内存/电源/磁盘只有否决权；
//     CPU 只进 5s 占空比反馈，不参与档位判定。
//  3. 档位跳变不改 ONNX：本包不感知推理参数，任何预算变化都不得触发 SetInferParams。
//
// 依赖约束：只依赖标准库与 golang.org/x/sys/windows，不 import 任何业务包。
package sysload

import "time"

// 默认节奏参数。
const (
	// DefaultInterval 采样周期。
	DefaultInterval = 2 * time.Second
	// DefaultAlpha EMA 平滑系数（仅作用于连续型指标）。
	DefaultAlpha = 0.3
	// DefaultCooldown 档位跳变后的冷却时间。
	DefaultCooldown = 30 * time.Second
	// hysteresisSamples 升降档所需的连续一致采样次数（2s × 3 = 6s）。
	hysteresisSamples = 3
)

// Snapshot 是一次系统状态采样。字段按来源分三层：
//   - L1 外生信号：IdleDuration / ScreenLocked / SelfForeground / FullscreenApp，独占升降档权；
//   - L2 资源红线：MemAvailableMB / MemTotalMB / OnBattery / BatteryPercent / DiskFreeMB，只有否决权；
//   - L3 观测指标：SysCPU / DiskIOPct，不参与档位判定。
type Snapshot struct {
	At             time.Time
	Valid          bool
	IdleDuration   time.Duration // L1 距最后一次用户输入
	ScreenLocked   bool          // L1 锁屏
	SelfForeground bool          // L1 前台窗口属于本进程
	FullscreenApp  bool          // L1 前台存在全屏应用
	MemTotalMB     uint64        // L2 物理内存总量（计算使用率用）
	MemAvailableMB uint64        // L2 可用物理内存
	OnBattery      bool          // L2 是否使用电池
	BatteryPercent int           // L2 电量百分比，-1 表示未知
	DiskFreeMB     uint64        // L2 系统盘剩余空间
	SysCPU         float64       // L3 整机 CPU 使用率（已扣本进程），0~1
	DiskIOPct      float64       // L3 磁盘忙占比，0~1（预留观测）
}

// MemUsage 返回物理内存使用率（0~1）。总量未知时返回 0，避免误触发红线。
func (s Snapshot) MemUsage() float64 {
	if s.MemTotalMB == 0 {
		return 0
	}
	avail := s.MemAvailableMB
	if avail > s.MemTotalMB {
		avail = s.MemTotalMB
	}
	return 1 - float64(avail)/float64(s.MemTotalMB)
}

// RedLines 是资源红线阈值，触发后任何模式都暂停取任务。
type RedLines struct {
	MemUsagePct float64 // 内存使用率上限，默认 0.80
	DiskFreeMB  uint64  // 磁盘剩余下限，默认 1024MB
}

// DefaultRedLines 返回默认红线。
func DefaultRedLines() RedLines {
	return RedLines{MemUsagePct: 0.80, DiskFreeMB: 1024}
}

func (r RedLines) withDefaults() RedLines {
	if r.MemUsagePct <= 0 || r.MemUsagePct >= 1 {
		r.MemUsagePct = DefaultRedLines().MemUsagePct
	}
	if r.DiskFreeMB == 0 {
		r.DiskFreeMB = DefaultRedLines().DiskFreeMB
	}
	return r
}

// Options 是采样器与档位机的公共参数，零值即生产默认值。
type Options struct {
	Interval time.Duration
	Alpha    float64
	Cooldown time.Duration
	Now      func() time.Time
	Logger   Logger
}

func (o Options) withDefaults() Options {
	if o.Interval <= 0 {
		o.Interval = DefaultInterval
	}
	if o.Alpha <= 0 || o.Alpha > 1 {
		o.Alpha = DefaultAlpha
	}
	if o.Cooldown <= 0 {
		o.Cooldown = DefaultCooldown
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return o
}

// smoothSnapshot 对连续型指标做 EMA 平滑；布尔/计数型不参与，采集失败时原样返回。
func smoothSnapshot(prev Snapshot, raw Snapshot, alpha float64) Snapshot {
	if !raw.Valid || prev.At.IsZero() {
		return raw
	}
	raw.SysCPU = prev.SysCPU*(1-alpha) + raw.SysCPU*alpha
	raw.DiskIOPct = prev.DiskIOPct*(1-alpha) + raw.DiskIOPct*alpha
	return raw
}
