package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ==================== Mock 插件（用于测试） ====================

// mockPlugin 实现 Plugin 接口的测试替身
type mockPlugin struct {
	id          string
	name        string
	version     string
	startErr    error
	stopErr     error
	initErr     error
	startCalled int
	stopCalled  int
	mu          sync.Mutex
}

func newMockPlugin(id string) *mockPlugin {
	return &mockPlugin{
		id:      id,
		name:    "test-" + id,
		version: "1.0.0",
	}
}

func (p *mockPlugin) ID() string             { return p.id }
func (p *mockPlugin) Name() string           { return p.name }
func (p *mockPlugin) Version() string        { return p.version }
func (p *mockPlugin) Description() string    { return "mock plugin for testing" }
func (p *mockPlugin) Author() string         { return "test" }
func (p *mockPlugin) Category() string       { return "test" }
func (p *mockPlugin) Dependencies() []string { return nil }
func (p *mockPlugin) Init(_ *PluginContext, _ map[string]interface{}) error {
	return p.initErr
}
func (p *mockPlugin) Start() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.startCalled++
	return p.startErr
}
func (p *mockPlugin) Stop() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stopCalled++
	return p.stopErr
}
func (p *mockPlugin) RegisterHooks(_ *HookManager) {}

// newTestManager 创建用于单元测试的 Manager 实例
func newTestManager(t *testing.T) (*Manager, func()) {
	t.Helper()

	logger := utils.NewLogger()
	tmpDir := t.TempDir()
	mgr := NewManager(tmpDir, logger)

	// 使用极短配置加速测试
	mgr.watchdogCfg = WatchdogConfig{
		Interval:           100 * time.Millisecond, // 测试用短间隔
		MaxHealthFailures:  2,                      // 测试用更少次数
		MaxRestartAttempts: 2,
		CooldownDuration:   500 * time.Millisecond, // 测试用短冷却
		RestartDelay:       10 * time.Millisecond,
		PluginOverrides:    make(map[string]PluginWatchdogConfig),
	}

	cleanup := func() {
		mgr.Shutdown()
	}

	return mgr, cleanup
}

// registerTestPlugin 注册一个 mock 插件到 manager 并加载启动
func registerTestPlugin(t *testing.T, mgr *Manager, pluginID string) *mockPlugin {
	t.Helper()

	mp := newMockPlugin(pluginID)
	if err := mgr.RegisterPlugin(mp); err != nil {
		t.Fatalf("RegisterPlugin failed: %v", err)
	}
	if err := mgr.LoadPlugin(pluginID); err != nil {
		t.Fatalf("LoadPlugin failed: %v", err)
	}
	if err := mgr.StartLoadedPlugin(pluginID); err != nil {
		t.Fatalf("StartLoadedPlugin failed: %v", err)
	}
	return mp
}

// ==================== 配置相关测试 ====================

func TestDefaultWatchdogConfig(t *testing.T) {
	cfg := DefaultWatchdogConfig()

	if cfg.Interval != 60*time.Second {
		t.Errorf("expected Interval=60s, got %v", cfg.Interval)
	}
	if cfg.MaxHealthFailures != 3 {
		t.Errorf("expected MaxHealthFailures=3, got %d", cfg.MaxHealthFailures)
	}
	if cfg.MaxRestartAttempts != 2 {
		t.Errorf("expected MaxRestartAttempts=2, got %d", cfg.MaxRestartAttempts)
	}
	if cfg.CooldownDuration != 5*time.Minute {
		t.Errorf("expected CooldownDuration=5min, got %v", cfg.CooldownDuration)
	}
	if cfg.RestartDelay != 2*time.Second {
		t.Errorf("expected RestartDelay=2s, got %v", cfg.RestartDelay)
	}
	if cfg.PluginOverrides == nil {
		t.Error("expected non-nil PluginOverrides map")
	}
}

func TestGetPluginConfig_NoOverride(t *testing.T) {
	cfg := WatchdogConfig{
		MaxRestartAttempts: 3,
		CooldownDuration:   10 * time.Minute,
		PluginOverrides:    make(map[string]PluginWatchdogConfig),
	}

	maxRestarts, cooldown, _ := cfg.getPluginConfig("unknown-plugin")
	if maxRestarts != 3 {
		t.Errorf("expected maxRestarts=3, got %d", maxRestarts)
	}
	if cooldown != 10*time.Minute {
		t.Errorf("expected cooldown=10min, got %v", cooldown)
	}
}

func TestGetPluginConfig_WithOverride(t *testing.T) {
	five := 5
	twentyMin := 20 * time.Minute
	cfg := WatchdogConfig{
		MaxRestartAttempts: 2,
		CooldownDuration:   5 * time.Minute,
		PluginOverrides: map[string]PluginWatchdogConfig{
			"vector": {
				MaxRestartAttempts: &five,
				CooldownDuration:   &twentyMin,
			},
		},
	}

	maxRestarts, cooldown, _ := cfg.getPluginConfig("vector")
	if maxRestarts != 5 {
		t.Errorf("expected vector maxRestarts=5, got %d", maxRestarts)
	}
	if cooldown != 20*time.Minute {
		t.Errorf("expected vector cooldown=20min, got %v", cooldown)
	}

	// 未覆盖的插件仍使用全局默认值
	maxR2, cool2, _ := cfg.getPluginConfig("other")
	if maxR2 != 2 {
		t.Errorf("expected other maxRestarts=2, got %d", maxR2)
	}
	if cool2 != 5*time.Minute {
		t.Errorf("expected other cooldown=5min, got %v", cool2)
	}
}

func TestGetPluginConfig_PartialOverride(t *testing.T) {
	five := 5
	cfg := WatchdogConfig{
		MaxRestartAttempts: 2,
		CooldownDuration:   5 * time.Minute,
		PluginOverrides: map[string]PluginWatchdogConfig{
			"vector": {
				MaxRestartAttempts: &five,
				// CooldownDuration 为 nil，应继承全局
			},
		},
	}

	maxRestarts, cooldown, _ := cfg.getPluginConfig("vector")
	if maxRestarts != 5 {
		t.Errorf("expected maxRestarts=5, got %d", maxRestarts)
	}
	if cooldown != 5*time.Minute { // 应继承全局默认值
		t.Errorf("expected inherited cooldown=5min, got %v", cooldown)
	}
}

// ==================== isInCooldown 测试 ====================

func TestIsInCooldown_NoState(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	if mgr.isInCooldown("nonexistent") {
		t.Error("expected false for nonexistent plugin")
	}
}

func TestIsInCooldown_NotBroken(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mgr.circuitBreaker["test"] = &CircuitBreakerState{
		IsBroken:         false,
		BrokenAt:         time.Now(),
		CooldownDuration: 1 * time.Minute,
	}

	if mgr.isInCooldown("test") {
		t.Error("expected false when IsBroken=false")
	}
}

func TestIsInCooldown_WithinCooldown(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mgr.circuitBreaker["test"] = &CircuitBreakerState{
		IsBroken:         true,
		BrokenAt:         time.Now(),
		CooldownDuration: 1 * time.Minute,
	}

	if !mgr.isInCooldown("test") {
		t.Error("expected true when within cooldown period")
	}
}

func TestIsInCooldown_CooldownExpired(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mgr.circuitBreaker["test"] = &CircuitBreakerState{
		IsBroken:         true,
		BrokenAt:         time.Now().Add(-2 * time.Minute), // 2分钟前熔断
		CooldownDuration: 1 * time.Minute,                  // 冷却1分钟
	}

	if mgr.isInCooldown("test") {
		t.Error("expected false when cooldown has expired")
	}
}

// ==================== resetRestartCount 测试 ====================

func TestResetRestartCount(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mgr.restartCount["test"] = 5
	mgr.resetRestartCount("test")

	if mgr.restartCount["test"] != 0 {
		t.Errorf("expected 0 after reset, got %d", mgr.restartCount["test"])
	}
}

func TestResetRestartCount_NonExistent(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	// 不存在的 key 不应 panic
	mgr.resetRestartCount("nonexistent")
	if v, ok := mgr.restartCount["nonexistent"]; ok && v != 0 {
		t.Errorf("unexpected value for nonexistent key: %d", v)
	}
}

// ==================== GetCircuitStatus 测试 ====================

func TestGetCircuitStatus_NilWhenNotSet(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	status := mgr.GetCircuitStatus("nonexistent")
	if status != nil {
		t.Error("expected nil for nonexistent plugin")
	}
}

func TestGetCircuitStatus_ReturnsCopy(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	now := time.Now()
	mgr.circuitBreaker["test"] = &CircuitBreakerState{
		IsBroken:         true,
		BrokenAt:         now,
		CooldownDuration: 5 * time.Minute,
		TotalRestarts:    3,
		cancelFunc:       func() {}, // 模拟 cancelFunc
	}

	status := mgr.GetCircuitStatus("test")
	if status == nil {
		t.Fatal("expected non-nil status")
	}
	if !status.IsBroken {
		t.Error("expected IsBroken=true")
	}
	if status.TotalRestarts != 3 {
		t.Errorf("expected TotalRestarts=3, got %d", status.TotalRestarts)
	}
	if status.cancelFunc != nil {
		t.Error("cancelFunc should be nil in returned copy")
	}
	// 验证返回的是副本：修改不应影响原始数据
	status.IsBroken = false
	if !mgr.circuitBreaker["test"].IsBroken {
		t.Error("modifying copy should not affect original")
	}
}

// ==================== handlePluginFailure — 重启成功路径 ====================

func TestHandlePluginFailure_RestartSuccess(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mp := registerTestPlugin(t, mgr, "test-restart-ok")

	// 第一次调用 handlePluginFailure：应该尝试重启并成功
	mgr.handlePluginFailure("test-restart-ok")

	mp.mu.Lock()
	startCalls := mp.startCalled
	stopCalls := mp.stopCalled
	mp.mu.Unlock()

	if stopCalls < 1 {
		t.Errorf("expected Stop called at least once, got %d", stopCalls)
	}
	if startCalls < 1 {
		t.Errorf("expected Start called at least once, got %d", startCalls)
	}
	// 重启成功后计数器应归零
	if mgr.restartCount["test-restart-ok"] != 0 {
		t.Errorf("expected restartCount=0 after success, got %d",
			mgr.restartCount["test-restart-ok"])
	}
}

// ==================== handlePluginFailure — 熔断路径 ====================

func TestHandlePluginFailure_CircuitBreakAfterMaxRetries(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "test-cb")

	// 设置插件重启总是失败
	entry, _ := mgr.GetPlugin("test-cb")
	badPlugin := entry.Plugin.(*mockPlugin)
	badPlugin.startErr = fmt.Errorf("simulated start failure")

	// 第一次失败 → restartCount=1
	mgr.handlePluginFailure("test-cb")
	if mgr.restartCount["test-cb"] != 1 {
		t.Errorf("expected restartCount=1 after first failed restart, got %d",
			mgr.restartCount["test-cb"])
	}

	// 第二次失败 → restartCount=2 >= maxAttempts(2)，P1-9：重启失败后立即熔断
	// （不再等待下一轮巡检；Error 态也不被巡检跳过）
	mgr.handlePluginFailure("test-cb")
	if mgr.restartCount["test-cb"] != 2 {
		t.Errorf("expected restartCount=2 after second failed restart, got %d",
			mgr.restartCount["test-cb"])
	}
	cb := mgr.GetCircuitStatus("test-cb")
	if cb == nil || !cb.IsBroken {
		t.Fatal("P1-9: circuit breaker should trigger on the 2nd restart failure (attempts >= maxAttempts)")
	}
	if cb.TotalRestarts != 2 {
		t.Errorf("expected TotalRestarts=2, got %d", cb.TotalRestarts)
	}

	// 第三次调用：已熔断 → handlePluginFailure 应直接跳过（幂等）
	mgr.handlePluginFailure("test-cb")
	if mgr.restartCount["test-cb"] != 2 {
		t.Errorf("expected restartCount unchanged (still 2) after skip, got %d",
			mgr.restartCount["test-cb"])
	}

	// 验证插件状态已设为 Error
	entryAfter, _ := mgr.GetPlugin("test-cb")
	if entryAfter.State != StateError {
		t.Errorf("expected StateError, got %s", entryAfter.State.String())
	}
}

// ==================== handlePluginFailure — 已熔断时跳过 ====================

func TestHandlePluginFailure_SkipWhenAlreadyBroken(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "test-skip")

	// 手动设置已熔断状态
	mgr.circuitBreaker["test-skip"] = &CircuitBreakerState{
		IsBroken:         true,
		BrokenAt:         time.Now(),
		CooldownDuration: 1 * time.Minute,
	}

	// 调用 handlePluginFailure 应直接跳过
	mgr.handlePluginFailure("test-skip")

	// restartCount 不应增加
	if mgr.restartCount["test-skip"] != 0 {
		t.Errorf("expected restartCount unchanged (still 0), got %d",
			mgr.restartCount["test-skip"])
	}
}

// ==================== cancelAllCooldowns 测试 ====================

func TestCancelAllCooldowns(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	var mu sync.Mutex // 保护 cancelled：3 个 goroutine 并发写 map，无锁会触发 fatal error: concurrent map writes
	cancelled := make(map[string]bool)
	var wg sync.WaitGroup

	// 注册3个处于冷却期的插件
	for _, id := range []string{"a", "b", "c"} {
		ctx, cancel := context.WithCancel(context.Background())
		mgr.circuitBreaker[id] = &CircuitBreakerState{
			IsBroken:         true,
			BrokenAt:         time.Now(),
			CooldownDuration: 1 * time.Minute,
			cancelFunc:       cancel,
		}
		// 用 goroutine 监听取消信号
		wg.Add(1)
		go func(id string, ctx context.Context) {
			defer wg.Done()
			<-ctx.Done()
			mu.Lock()
			cancelled[id] = true
			mu.Unlock()
		}(id, ctx)
	}

	mgr.cancelAllCooldowns()

	// 所有冷却计时器应被取消（等待 goroutine 记录完成，同时避免泄漏到后续测试）
	wg.Wait()
	if len(cancelled) != 3 {
		t.Errorf("expected 3 cancelled timers, got %d", len(cancelled))
	}
	for id, wasCancelled := range cancelled {
		if !wasCancelled {
			t.Errorf("plugin %s timer was not cancelled", id)
		}
	}
	// circuitBreaker map 应被清空
	if len(mgr.circuitBreaker) != 0 {
		t.Errorf("expected empty circuitBreaker map, got %d entries", len(mgr.circuitBreaker))
	}
}

// ==================== EnablePlugin 冷却期拦截测试 ====================

func TestEnablePlugin_RejectedDuringCooldown(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "test-enable-block")

	// 先停止插件（EnablePlugin 需要 Loaded 或 Unloaded 状态）
	mgr.StopLoadedPlugin("test-enable-block")

	// 设置冷却期状态
	mgr.circuitBreaker["test-enable-block"] = &CircuitBreakerState{
		IsBroken:         true,
		BrokenAt:         time.Now(),
		CooldownDuration: 1 * time.Minute,
	}

	err := mgr.EnablePlugin("test-enable-block")
	if err == nil {
		t.Fatal("expected error during cooldown period, got nil")
	}
	// 错误信息应说明正在自动恢复
	if !containsChinese(err.Error(), "自动恢复") {
		t.Errorf("error message should mention auto recovery, got: %s", err.Error())
	}
}

func TestEnablePlugin_AllowedAfterCooldownExpires(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "test-enable-allow")
	mgr.StopLoadedPlugin("test-enable-allow")

	// 设置已过期的冷却期
	mgr.circuitBreaker["test-enable-allow"] = &CircuitBreakerState{
		IsBroken:         true,
		BrokenAt:         time.Now().Add(-2 * time.Minute),
		CooldownDuration: 1 * time.Minute,
	}

	err := mgr.EnablePlugin("test-enable-allow")
	if err != nil {
		t.Errorf("expected no error after cooldown expiry, got: %v", err)
	}
}

// ==================== P1-9：重启失败达到阈值立即熔断 ====================

func TestHandlePluginFailure_CircuitBreakImmediate(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "test-immediate-cb")

	entry, _ := mgr.GetPlugin("test-immediate-cb")
	badPlugin := entry.Plugin.(*mockPlugin)
	badPlugin.startErr = fmt.Errorf("simulated start failure")

	// 第一次失败 → restartCount=1，未达阈值（2）不熔断
	mgr.handlePluginFailure("test-immediate-cb")
	if cb := mgr.GetCircuitStatus("test-immediate-cb"); cb != nil && cb.IsBroken {
		t.Fatal("first failure should NOT trigger circuit break")
	}
	if mgr.restartCount["test-immediate-cb"] != 1 {
		t.Fatalf("expected restartCount=1, got %d", mgr.restartCount["test-immediate-cb"])
	}

	// 第二次失败 → restartCount=2 >= maxAttempts(2) → 立即熔断（P1-9：无需等下一轮巡检）
	mgr.handlePluginFailure("test-immediate-cb")
	cb := mgr.GetCircuitStatus("test-immediate-cb")
	if cb == nil || !cb.IsBroken {
		t.Fatal("P1-9: circuit break should trigger immediately on 2nd restart failure")
	}
	if cb.TotalRestarts != 2 {
		t.Errorf("expected TotalRestarts=2, got %d", cb.TotalRestarts)
	}
	// 插件进入 Error 态
	entryAfter, _ := mgr.GetPlugin("test-immediate-cb")
	if entryAfter.State != StateError {
		t.Errorf("expected StateError, got %s", entryAfter.State.String())
	}
	// 熔断期间调用应被拦截（冷却期硬拦截）
	result := mgr.TriggerHook("test-immediate-cb.search", []byte(`{}`))
	if !strings.Contains(string(result), "circuit broken") {
		t.Errorf("expected degraded 'circuit broken' response, got: %s", string(result))
	}
}

// ==================== P2-2：tryHandlePluginFailure 并发守卫 ====================

func TestTryHandlePluginFailure_RestartingGuard(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "test-guard")

	// 手动置位 restarting，模拟一次重启正在进行
	mgr.restartMu.Lock()
	mgr.restarting["test-guard"] = true
	mgr.restartMu.Unlock()

	// 再次触发应被拦截：不进入重启流程、不清除标志、不改变状态
	mgr.tryHandlePluginFailure("test-guard")

	mgr.restartMu.RLock()
	still := mgr.restarting["test-guard"]
	mgr.restartMu.RUnlock()
	if !still {
		t.Error("restarting flag should remain set (blocked call must not clear it)")
	}
	if mgr.restartCount["test-guard"] != 0 {
		t.Errorf("restartCount should stay 0, got %d", mgr.restartCount["test-guard"])
	}
	entry, _ := mgr.GetPlugin("test-guard")
	if entry.State != StateRunning {
		t.Errorf("plugin should stay Running (no restart started), got %s", entry.State.String())
	}
}

// ==================== P1-9：runErrorRecovery 冷却过后重置计数 ====================

func TestRunErrorRecovery_CooldownExpiredReset(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "test-recover")
	entry, _ := mgr.GetPlugin("test-recover")
	mp := entry.Plugin.(*mockPlugin)
	mp.startErr = fmt.Errorf("simulated start failure")

	// 构造：熔断标记存在但冷却已过（IsBroken=false），残留计数 2
	mgr.restartMu.Lock()
	mgr.circuitBreaker["test-recover"] = &CircuitBreakerState{
		IsBroken:         false,
		BrokenAt:         time.Now().Add(-10 * time.Minute),
		CooldownDuration: time.Minute,
	}
	mgr.restartCount["test-recover"] = 2
	mgr.restartMu.Unlock()

	mgr.runErrorRecovery("test-recover")

	// runErrorRecovery 内部先同步清零旧计数，再异步发起一次全新重启尝试（失败 → count=1）
	deadline := time.Now().Add(15 * time.Second)
	for {
		mgr.restartMu.RLock()
		count := mgr.restartCount["test-recover"]
		mgr.restartMu.RUnlock()
		if count == 1 {
			break // 已重置并完成新一轮失败尝试
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for fresh restart attempt, restartCount=%d", count)
		}
		time.Sleep(100 * time.Millisecond)
	}

	// 一次失败未达阈值（2），不应熔断
	if cb := mgr.GetCircuitStatus("test-recover"); cb != nil && cb.IsBroken {
		t.Fatal("single fresh failure should not re-trigger circuit break")
	}
}

// ==================== 健康检查判断逻辑测试 ====================

func TestHealthCheckLogic_HHealthyTrue(t *testing.T) {
	// {"healthy": true} 应判定为健康
	resp := map[string]interface{}{"healthy": true}
	isHealthy := evaluateHealthResponse(resp)
	if !isHealthy {
		t.Error("expected healthy=true when healthy field is true")
	}
}

func TestHealthCheckLogic_HealthyFalse(t *testing.T) {
	// {"healthy": false, "reason": "embedder is nil"} 应判定为不健康
	resp := map[string]interface{}{
		"healthy": false,
		"reason":  "embedder is nil",
	}
	isHealthy := evaluateHealthResponse(resp)
	if isHealthy {
		t.Error("expected healthy=false when healthy field is false")
	}
}

func TestHealthCheckLogic_ErrorFieldFallback(t *testing.T) {
	// {"error": "something wrong"} 无 healthy 字段时应回退到 error 字段判断
	resp := map[string]interface{}{"error": "something went wrong"}
	isHealthy := evaluateHealthResponse(resp)
	if isHealthy {
		t.Error("expected healthy=false when error field is present (fallback)")
	}
}

func TestHealthCheckLogic_EmptyMap(t *testing.T) {
	// {} 无任何字段应判定为健康（默认安全）
	resp := map[string]interface{}{}
	isHealthy := evaluateHealthResponse(resp)
	if !isHealthy {
		t.Error("expected healthy=true for empty response (default safe)")
	}
}

// evaluateHealthResponse 从 health 响应中提取是否健康的判断
// 这个函数复刻了 StartWatchdog 中的核心逻辑，用于独立验证
func evaluateHealthResponse(healthResp map[string]interface{}) bool {
	isHealthy := true
	if healthyVal, ok := healthResp["healthy"]; ok {
		if b, ok := healthyVal.(bool); ok {
			isHealthy = b
		}
	} else if _, hasError := healthResp["error"]; hasError {
		isHealthy = false
	}
	return isHealthy
}

// ==================== 多插件独立计数测试 ====================

func TestIndependentPerPluginCounters(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "plugin-a")
	_ = registerTestPlugin(t, mgr, "plugin-b")

	// 让 plugin-a 重启失败
	entryA, _ := mgr.GetPlugin("plugin-a")
	entryA.Plugin.(*mockPlugin).startErr = fmt.Errorf("fail")

	mgr.handlePluginFailure("plugin-a") // restartCount=1
	mgr.handlePluginFailure("plugin-a") // restartCount=2 >= maxAttempts(2) → P1-9 立即熔断
	mgr.handlePluginFailure("plugin-a") // 已熔断 → 直接跳过（幂等）

	// plugin-b 的计数器不受影响
	if mgr.restartCount["plugin-b"] != 0 {
		t.Errorf("plugin-b restartCount should still be 0, got %d", mgr.restartCount["plugin-b"])
	}

	// plugin-a 应已触发熔断
	cbA := mgr.GetCircuitStatus("plugin-a")
	if cbA == nil || !cbA.IsBroken {
		t.Error("plugin-a should be in circuit break")
	}
	// plugin-b 不受影响
	cbB := mgr.GetCircuitStatus("plugin-b")
	if cbB != nil {
		t.Error("plugin-b should NOT be in circuit break")
	}
}

// ==================== 冷却到期自动解除 ====================

func TestCooldownAutoExpiry(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	// 使用非常短的冷却时间
	shortCooldown := 80 * time.Millisecond
	mgr.watchdogCfg.CooldownDuration = shortCooldown

	_ = registerTestPlugin(t, mgr, "test-expiry")
	mgr.StopLoadedPlugin("test-expiry")

	// 手动触发熔断
	mgr.restartMu.Lock()
	mgr.triggerCircuitBreakLocked("test-expiry")
	mgr.restartMu.Unlock()

	// 刚熔断时应在冷却期内
	if !mgr.isInCooldown("test-expiry") {
		t.Error("should be in cooldown immediately after circuit break")
	}

	// 等待冷却到期
	time.Sleep(shortCooldown + 50*time.Millisecond)

	// 冷却过后不再在冷却期内
	if mgr.isInCooldown("test-expiry") {
		t.Error("should NOT be in cooldown after cooldown duration passed")
	}
}

// ==================== JSON 健康响应解析测试 ====================

func TestHealthJSONParsing(t *testing.T) {
	tests := []struct {
		name        string
		jsonStr     string
		wantHealthy bool
	}{
		{
			name:        "standard healthy response",
			jsonStr:     `{"healthy":true,"reason":"ok"}`,
			wantHealthy: true,
		},
		{
			name:        "standard unhealthy response",
			jsonStr:     `{"healthy":false,"reason":"embedder is nil"}`,
			wantHealthy: false,
		},
		{
			name:        "error field fallback (recover scenario)",
			jsonStr:     `{"error":"panic recovered","stack":"..."}`,
			wantHealthy: false,
		},
		{
			name:        "invalid json",
			jsonStr:     `not valid json`,
			wantHealthy: false, // JSON 解析失败视为不健康
		},
		{
			name:        "empty json object",
			jsonStr:     `{}`,
			wantHealthy: true, // 空对象默认健康
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var resp map[string]interface{}
			parseErr := json.Unmarshal([]byte(tt.jsonStr), &resp)

			if parseErr != nil {
				// JSON 解析失败 → 视为不健康
				if tt.wantHealthy {
					t.Errorf("parse error should mean unhealthy, but wanted healthy")
				}
				return
			}

			got := evaluateHealthResponse(resp)
			if got != tt.wantHealthy {
				t.Errorf("evaluateHealthResponse() = %v, want %v (input: %s)",
					got, tt.wantHealthy, tt.jsonStr)
			}
		})
	}
}

// ==================== 辅助函数 ====================

// containsChinese 检查字符串是否包含指定中文子串
func containsChinese(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
