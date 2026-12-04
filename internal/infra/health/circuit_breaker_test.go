package health

import (
	"testing"
	"time"
)

func TestCircuitBreaker_AllowInitially(t *testing.T) {
	cb := NewCircuitBreaker(3, 30*time.Second)

	allowed, reason := cb.Allow()
	if !allowed {
		t.Errorf("should allow initially, got reason: %s", reason)
	}
	if cb.IsBroken() {
		t.Error("should not be broken initially")
	}
	if cb.FailureCount() != 0 {
		t.Errorf("failure count should be 0, got %d", cb.FailureCount())
	}
}

func TestCircuitBreaker_RecordFailureTriggBroken(t *testing.T) {
	cb := NewCircuitBreaker(3, 100*time.Millisecond)

	// 前 2 次不应触发
	for i := 0; i < 2; i++ {
		triggered := cb.RecordFailure()
		if triggered {
			t.Errorf("should not trigger at failure %d", i+1)
		}
	}

	// 第 3 次触发熔断
	triggered := cb.RecordFailure()
	if !triggered {
		t.Error("should trigger breaker on 3rd failure")
	}
	if !cb.IsBroken() {
		t.Error("should be broken after 3 failures")
	}
	if cb.FailureCount() != 3 {
		t.Errorf("failure count should be 3, got %d", cb.FailureCount())
	}
}

func TestCircuitBreaker_CooldownThenHalfOpen(t *testing.T) {
	cb := NewCircuitBreaker(1, 50*time.Millisecond)

	// 触发熔断
	cb.RecordFailure()
	if !cb.IsBroken() {
		t.Fatal("should be broken")
	}

	// 熔断中应拒绝
	allowed, reason := cb.Allow()
	if allowed {
		t.Error("should be blocked during cooldown")
	}
	if reason == "" {
		t.Error("should have a reason during cooldown")
	}

	// 等待冷却期结束
	time.Sleep(100 * time.Millisecond)

	// 冷却结束应半开（允许通过）
	allowed, reason = cb.Allow()
	if !allowed {
		t.Errorf("should allow in half-open state, got reason: %s", reason)
	}
}

func TestCircuitBreaker_RecordSuccessRecovers(t *testing.T) {
	cb := NewCircuitBreaker(1, 100*time.Millisecond)

	// 触发熔断
	cb.RecordFailure()
	if !cb.IsBroken() {
		t.Fatal("should be broken")
	}

	// 等待冷却
	time.Sleep(150 * time.Millisecond)

	// 半开 + 成功 = 恢复
	recovered := cb.RecordSuccess()
	if !recovered {
		t.Error("should recover from broken state")
	}
	if cb.IsBroken() {
		t.Error("should not be broken after recovery")
	}
	if cb.FailureCount() != 0 {
		t.Errorf("failure count should be 0 after recovery, got %d", cb.FailureCount())
	}
}

func TestCircuitBreaker_HalfOpenBlocksConcurrentProbes(t *testing.T) {
	cb := NewCircuitBreaker(1, 50*time.Millisecond)

	// 触发熔断
	cb.RecordFailure()

	// 等待冷却结束
	time.Sleep(100 * time.Millisecond)

	// 第一次 Allow：进入半开，放行探测
	allowed, reason := cb.Allow()
	if !allowed {
		t.Fatalf("first Allow should enter half-open and allow probe, got reason: %s", reason)
	}

	// 第二次 Allow（探测未结算）：应拒绝并发探测（H-24）
	allowed, _ = cb.Allow()
	if allowed {
		t.Error("second Allow should be blocked while half-open probe is pending")
	}
}

func TestCircuitBreaker_HalfOpenFailureReBreaks(t *testing.T) {
	cb := NewCircuitBreaker(1, 50*time.Millisecond)

	// 触发熔断
	cb.RecordFailure()
	if !cb.IsBroken() {
		t.Fatal("should be broken")
	}

	// 等待冷却结束，进入半开
	time.Sleep(100 * time.Millisecond)
	allowed, _ := cb.Allow()
	if !allowed {
		t.Fatal("should allow half-open probe")
	}

	// 半开探测失败 → 立即重新熔断（冷却期重置）
	cb.RecordFailure()
	if !cb.IsBroken() {
		t.Error("should be re-broken after half-open probe failure")
	}
	// 重新熔断后应拒绝
	if allowed, _ := cb.Allow(); allowed {
		t.Error("should be blocked right after half-open probe failure (cooldown reset)")
	}
}

func TestCircuitBreaker_Reset(t *testing.T) {
	cb := NewCircuitBreaker(2, 60*time.Second)
	cb.RecordFailure()
	cb.RecordFailure()

	if !cb.IsBroken() {
		t.Fatal("should be broken")
	}

	cb.Reset()
	if cb.IsBroken() {
		t.Error("should not be broken after reset")
	}
	if cb.FailureCount() != 0 {
		t.Errorf("failure count should be 0 after reset, got %d", cb.FailureCount())
	}
}

func TestCircuitBreaker_Config(t *testing.T) {
	cb := NewCircuitBreaker(5, 2*time.Minute)
	limit, duration := cb.Config()
	if limit != 5 {
		t.Errorf("limit should be 5, got %d", limit)
	}
	if duration != 2*time.Minute {
		t.Errorf("duration should be 2m, got %v", duration)
	}
}
