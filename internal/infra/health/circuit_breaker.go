package health

import (
	"sync"
	"time"
)

// CircuitBreaker 通用熔断器
// 连续失败达到阈值 → 进入冷却期 → 半开探测（仅放行一次）→ 恢复或重新熔断
type CircuitBreaker struct {
	mu               sync.Mutex
	failureCount     int
	failureLimit     int
	cooldownUntil    time.Time
	cooldownDuration time.Duration
	brokenAt         time.Time
	isBroken         bool
	halfOpen         bool // H-24：半开探测中（已放行一次探测，等待成功/失败结算）
}

// NewCircuitBreaker 创建熔断器
// failureLimit: 连续失败触发熔断的阈值
// cooldownDuration: 熔断冷却时间
func NewCircuitBreaker(failureLimit int, cooldownDuration time.Duration) *CircuitBreaker {
	return &CircuitBreaker{
		failureLimit:    failureLimit,
		cooldownDuration: cooldownDuration,
	}
}

// RecordFailure 记录一次失败
// 返回 true 表示刚刚触发了熔断（首次）
func (cb *CircuitBreaker) RecordFailure() bool {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	cb.failureCount++
	if cb.failureCount >= cb.failureLimit {
		if !cb.isBroken {
			cb.isBroken = true
			cb.brokenAt = time.Now()
			cb.cooldownUntil = time.Now().Add(cb.cooldownDuration)
			return true
		}
		// H-24：已熔断且半开探测失败 → 立即重新熔断（重置冷却，等待下次探测）
		if cb.halfOpen {
			cb.halfOpen = false
			cb.cooldownUntil = time.Now().Add(cb.cooldownDuration)
		}
	}
	return false
}

// RecordSuccess 记录一次成功，重置失败计数
// 返回 true 表示熔断已恢复（从半开状态恢复）
func (cb *CircuitBreaker) RecordSuccess() bool {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	wasBroken := cb.isBroken
	cb.failureCount = 0
	cb.isBroken = false
	cb.halfOpen = false
	cb.cooldownUntil = time.Time{}
	return wasBroken
}

// Allow 检查当前是否允许通过
// 返回 (允许, 原因)
func (cb *CircuitBreaker) Allow() (bool, string) {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	if !cb.isBroken {
		return true, ""
	}

	if time.Now().Before(cb.cooldownUntil) {
		remaining := cb.cooldownUntil.Sub(time.Now()).Round(time.Second)
		return false, "circuit breaker active, cooldown remaining: " + remaining.String()
	}

	// H-24：冷却期结束进入半开探测——仅放行一次，等待结算；未结算前拒绝并发探测
	if cb.halfOpen {
		return false, "circuit breaker half-open probe pending, awaiting result"
	}
	cb.halfOpen = true
	return true, "circuit breaker half-open probe"
}

// IsBroken 返回当前是否处于熔断状态
func (cb *CircuitBreaker) IsBroken() bool {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	return cb.isBroken && time.Now().Before(cb.cooldownUntil)
}

// BrokenAt 返回熔断触发时间
func (cb *CircuitBreaker) BrokenAt() time.Time {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	return cb.brokenAt
}

// FailureCount 返回当前连续失败次数
func (cb *CircuitBreaker) FailureCount() int {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	return cb.failureCount
}

// Reset 重置熔断器状态
func (cb *CircuitBreaker) Reset() {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.failureCount = 0
	cb.isBroken = false
	cb.halfOpen = false
	cb.cooldownUntil = time.Time{}
	cb.brokenAt = time.Time{}
}

// Config 返回当前配置
func (cb *CircuitBreaker) Config() (failureLimit int, cooldownDuration time.Duration) {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	return cb.failureLimit, cb.cooldownDuration
}
