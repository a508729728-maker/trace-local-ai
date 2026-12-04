package sysload

import (
	"sync"
	"time"
)

// 占空比控制参数。
const (
	// quotaInterval 中环调节周期。
	quotaInterval = 5 * time.Second
	// quotaDeadbandUp CPU 高于水位该值时增加休眠。
	quotaDeadbandUp = 0.05
	// quotaDeadbandDown CPU 低于水位该值时减少休眠。
	quotaDeadbandDown = 0.10
	// quotaStepUp 单次上调休眠（毫秒）。
	quotaStepUp = 100
	// quotaStepDown 单次下调休眠（毫秒）。
	quotaStepDown = 50
	// quotaMaxDutyMs 占空比休眠上限，防止把执行层压死。
	quotaMaxDutyMs = 400
)

// QuotaController 是 5s 中环：把整机 CPU 拉向 EffectiveCeiling。
// 档位给的是上限，本控制器只做占空比微调，不参与档位判定。
type QuotaController struct {
	sampler Sampler
	machine Machine
	stopCh  chan struct{}

	mu   sync.RWMutex
	duty int

	startOnce sync.Once
	stopOnce  sync.Once
}

// NewQuotaController 创建占空比控制器（未启动时 DutySleepMs 返回 0）。
func NewQuotaController(sampler Sampler, machine Machine) *QuotaController {
	return &QuotaController{
		sampler: sampler,
		machine: machine,
		stopCh:  make(chan struct{}),
	}
}

// Start 启动 5s 调节循环（幂等）。
func (q *QuotaController) Start() {
	q.startOnce.Do(func() {
		go q.loop()
	})
}

// Stop 停止调节循环（幂等）。
func (q *QuotaController) Stop() {
	q.stopOnce.Do(func() {
		close(q.stopCh)
	})
}

// DutySleepMs 返回当前建议的额外休眠毫秒数。
func (q *QuotaController) DutySleepMs() int {
	q.mu.RLock()
	defer q.mu.RUnlock()
	return q.duty
}

func (q *QuotaController) loop() {
	ticker := time.NewTicker(quotaInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			q.tick()
		case <-q.stopCh:
			return
		}
	}
}

// tick 读取最近一次采样，按死区调整占空比休眠。
func (q *QuotaController) tick() {
	snap := q.sampler.Latest()
	if !snap.Valid {
		return
	}
	ceiling := q.machine.EffectiveCeiling()
	if ceiling <= 0 {
		return
	}

	q.mu.Lock()
	defer q.mu.Unlock()
	switch {
	case snap.SysCPU > ceiling+quotaDeadbandUp:
		q.duty += quotaStepUp
		if q.duty > quotaMaxDutyMs {
			q.duty = quotaMaxDutyMs
		}
	case snap.SysCPU < ceiling-quotaDeadbandDown:
		q.duty -= quotaStepDown
		if q.duty < 0 {
			q.duty = 0
		}
	}
}
