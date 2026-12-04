package service

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/infra/health"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// TestCircuitBreaker_InitialState 测试熔断器初始状态
func TestCircuitBreaker_InitialState(t *testing.T) {
	logger := utils.NewLogger()
	s := &AIService{
		logger: logger,
	}

	if s.isPluginChatBroken() {
		t.Error("circuit breaker should be closed initially")
	}
}

// TestCircuitBreaker_OpenAfterFailures 测试连续失败后熔断
func TestCircuitBreaker_OpenAfterFailures(t *testing.T) {
	logger := utils.NewLogger()
	s := &AIService{
		logger:       logger,
		pluginChatCB: health.NewCircuitBreaker(pluginChatFailureThreshold, pluginChatCooldownDuration),
	}

	// 连续失败 3 次
	for i := 0; i < pluginChatFailureThreshold; i++ {
		s.recordPluginChatFailure(fmt.Errorf("test error %d", i))
	}

	if !s.isPluginChatBroken() {
		t.Error("circuit breaker should be open after threshold failures")
	}

	if s.pluginChatCB.FailureCount() != pluginChatFailureThreshold {
		t.Errorf("expected %d failures, got %d", pluginChatFailureThreshold, s.pluginChatCB.FailureCount())
	}
}

// TestCircuitBreaker_HalfOpenAfterCooldown 测试冷却期后的半开状态
func TestCircuitBreaker_HalfOpenAfterCooldown(t *testing.T) {
	s := &AIService{
		logger:       utils.NewLogger(),
		pluginChatCB: health.NewCircuitBreaker(pluginChatFailureThreshold, 30*time.Millisecond), // 短冷却便于测试
	}

	// 触发熔断
	for i := 0; i < pluginChatFailureThreshold; i++ {
		s.recordPluginChatFailure(fmt.Errorf("test error %d", i))
	}
	// 等待冷却过期
	time.Sleep(60 * time.Millisecond)

	// 冷却期结束后应允许探测（半开状态）
	if s.isPluginChatBroken() {
		t.Error("circuit breaker should be half-open after cooldown, not fully open")
	}

	// 确认失败计数未变
	if s.pluginChatCB.FailureCount() != pluginChatFailureThreshold {
		t.Errorf("failure count should remain %d during half-open, got %d",
			pluginChatFailureThreshold, s.pluginChatCB.FailureCount())
	}
}

// TestCircuitBreaker_SuccessReset 测试成功后重置
func TestCircuitBreaker_SuccessReset(t *testing.T) {
	s := &AIService{
		logger:       utils.NewLogger(),
		pluginChatCB: health.NewCircuitBreaker(pluginChatFailureThreshold, pluginChatCooldownDuration),
	}

	// 有失败但未到阈值
	s.recordPluginChatFailure(fmt.Errorf("failure 1"))
	s.recordPluginChatFailure(fmt.Errorf("failure 2"))

	s.recordPluginChatSuccess()

	if s.pluginChatCB.FailureCount() != 0 {
		t.Errorf("failure count should be reset to 0 after success, got %d", s.pluginChatCB.FailureCount())
	}

	if s.pluginChatCB.IsBroken() {
		t.Error("circuit breaker should not be broken after reset")
	}
}

// TestCircuitBreaker_ConcurrentAccess 测试并发安全
func TestCircuitBreaker_ConcurrentAccess(t *testing.T) {
	logger := utils.NewLogger()
	s := &AIService{
		logger:       logger,
		pluginChatCB: health.NewCircuitBreaker(pluginChatFailureThreshold, pluginChatCooldownDuration),
	}

	var wg sync.WaitGroup
	iterations := 50

	// 并发记录失败
	for i := 0; i < iterations; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s.recordPluginChatFailure(fmt.Errorf("concurrent error %d", i))
		}(i)
	}
	wg.Wait()

	// 并发记录成功
	for i := 0; i < iterations; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.recordPluginChatSuccess()
		}()
	}
	wg.Wait()

	// 最终计数器应为 0（所有失败都被成功重置了）
	if s.pluginChatCB.FailureCount() != 0 {
		t.Errorf("concurrent test: expected 0 failures, got %d", s.pluginChatCB.FailureCount())
	}
}

// TestStreamBuffer_Basic 测试流式缓冲基础功能
func TestStreamBuffer_Basic(t *testing.T) {
	var chunks []string
	sb := newStreamBuffer(func(s string) {
		chunks = append(chunks, s)
	}, 0)

	sb.Write("Hello")
	sb.Write(" World")
	sb.Flush()

	if len(chunks) == 0 {
		t.Error("expected at least one chunk")
	}
}

// TestStreamBuffer_SemanticChunking 测试语义分片
func TestStreamBuffer_SemanticChunking(t *testing.T) {
	var chunks []string
	sb := newStreamBuffer(func(s string) {
		chunks = append(chunks, s)
	}, 0)

	// 写入一个长句子，应在句号处分片
	text := strings.Repeat("这是一个测试句子。", 10)
	sb.Write(text)
	sb.Flush()

	if len(chunks) < 2 {
		t.Errorf("expected at least 2 chunks from semantic chunking, got %d", len(chunks))
	}
}

// TestStreamBuffer_EmptyInput 测试空输入
func TestStreamBuffer_EmptyInput(t *testing.T) {
	var chunks []string
	sb := newStreamBuffer(func(s string) {
		chunks = append(chunks, s)
	}, 0)

	sb.Flush() // 空缓冲不触发回调

	if len(chunks) != 0 {
		t.Errorf("expected 0 chunks for empty input, got %d", len(chunks))
	}
}
