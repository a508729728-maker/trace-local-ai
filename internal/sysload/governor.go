package sysload

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultCaps 返回主程序默认执行能力上界：并发 worker 取 CPU 核数一半，单批 128。
// 插件侧可传入自己的 Caps；主程序索引任务使用本默认值。
func DefaultCaps() Caps {
	workers := runtime.NumCPU() / 2
	if workers < 1 {
		workers = 1
	}
	return Caps{Chunk: 128, Workers: workers}
}

// Governor 是主程序持有的全局资源调度中心：
//   - 采样系统状态（空闲/锁屏/前台/内存/电源/磁盘）并驱动档位机；
//   - 持有全局资源模式（节能/均衡/性能），与档位上限取交集；
//   - 向主程序任务提供暂停闸门与节奏休眠，向插件广播模式变更。
//
// 生命周期独立于任何插件：插件未运行、未启动时调度状态依然可用。
type Governor struct {
	sampler Sampler
	machine Machine
	quota   *QuotaController
	logger  Logger

	interval time.Duration
	stopCh   chan struct{}
	startOne sync.Once
	stopOne  sync.Once
	running  atomic.Bool

	mu        sync.RWMutex
	mode      PowerMode
	listeners []func(PowerMode)
}

// NewGovernor 创建全局调度中心（未启动时档位为 init、模式为均衡）。
func NewGovernor(opts Options) *Governor {
	opts = opts.withDefaults()
	logger := opts.Logger
	if logger == nil {
		logger = nopLogger{}
	}
	mode := PowerModeBalanced
	machine := NewMachine(DefaultCaps(), opts)
	machine.SetCPUCeiling(mode.Watermark())
	return &Governor{
		sampler:  NewSampler(opts),
		machine:  machine,
		logger:   logger,
		interval: opts.Interval,
		mode:     mode,
		stopCh:   make(chan struct{}),
	}
}

// Start 启动采样与档位循环（幂等）。
func (g *Governor) Start() {
	g.startOne.Do(func() {
		g.sampler.Start()
		g.quota = NewQuotaController(g.sampler, g.machine)
		g.quota.Start()
		g.running.Store(true)
		go g.loop()
		g.logger.Info("[sysload] global governor started (mode=%s, interval=%s)", g.Mode(), g.interval)
	})
}

// Stop 停止采样与档位循环（幂等）。
func (g *Governor) Stop() {
	g.stopOne.Do(func() {
		g.running.Store(false)
		close(g.stopCh)
		g.sampler.Stop()
		if g.quota != nil {
			g.quota.Stop()
		}
	})
}

// Running 返回采样与档位循环是否已启动（未同意隐私政策时保持 false）。
func (g *Governor) Running() bool {
	return g.running.Load()
}

func (g *Governor) loop() {
	ticker := time.NewTicker(g.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			g.machine.Update(g.sampler.Latest())
		case <-g.stopCh:
			return
		}
	}
}

// Mode 返回当前全局资源模式。
func (g *Governor) Mode() PowerMode {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.mode
}

// SetMode 设置全局资源模式并下发 CPU 水位；变更时同步通知监听者。
// 非法值回落均衡，返回最终生效值。
func (g *Governor) SetMode(mode PowerMode) PowerMode {
	mode = ParsePowerMode(string(mode))

	g.mu.Lock()
	changed := g.mode != mode
	g.mode = mode
	listeners := make([]func(PowerMode), len(g.listeners))
	copy(listeners, g.listeners)
	g.mu.Unlock()

	g.machine.SetCPUCeiling(mode.Watermark())
	if changed {
		g.logger.Info("[sysload] global power mode: %s (watermark=%.2f)", mode, mode.Watermark())
		for _, fn := range listeners {
			fn(mode)
		}
	}
	return mode
}

// OnModeChange 注册模式变更回调（低频，回调需保持非阻塞）。
func (g *Governor) OnModeChange(fn func(PowerMode)) {
	if fn == nil {
		return
	}
	g.mu.Lock()
	g.listeners = append(g.listeners, fn)
	g.mu.Unlock()
}

// Budget 返回当前档位预算。
func (g *Governor) Budget() Budget {
	return g.machine.Current()
}

// EffectiveCeiling 返回 min(模式水位, 档位上限)。
func (g *Governor) EffectiveCeiling() float64 {
	return g.machine.EffectiveCeiling()
}

// DutySleepMs 返回中环占空比建议的额外休眠（未启动时为 0）。
func (g *Governor) DutySleepMs() int {
	if g.quota == nil {
		return 0
	}
	return g.quota.DutySleepMs()
}

// SetPaused 手动暂停/恢复任务调度（委托档位机）。暂停期间 WaitIfPaused 会阻塞取新任务。
func (g *Governor) SetPaused(paused bool) {
	g.machine.SetPaused(paused)
}

// WaitIfPaused 在红线/手动暂停时阻塞取新任务，直到恢复或 ctx/调度中心结束。
// 返回 false 表示应放弃当前任务。
func (g *Governor) WaitIfPaused(ctx context.Context) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	if g.machine.Current().Gear != GearPaused {
		return true
	}
	timer := time.NewTimer(500 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-g.stopCh:
			return false
		case <-timer.C:
		}
		if g.machine.Current().Gear != GearPaused {
			return true
		}
		timer.Reset(500 * time.Millisecond)
	}
}

// Throttle 按当前档位做一次节奏休眠（档位基础休眠 + 占空比调整）。
// 返回 false 表示 ctx 结束或调度中心已停止。
func (g *Governor) Throttle(ctx context.Context) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	sleepMs := g.machine.Current().BaseSleepMs + g.DutySleepMs()
	if sleepMs <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(time.Duration(sleepMs) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-g.stopCh:
		return false
	case <-timer.C:
		return true
	}
}
