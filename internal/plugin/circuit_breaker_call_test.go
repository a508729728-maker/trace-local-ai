package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	apperrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
)

// ==================== 3.1 TriggerHook 主动熔断检查 ====================

func TestTriggerHook_RejectedDuringCooldown(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "test-cb-hook")

	// 设置冷却期状态
	mgr.circuitBreaker["test-cb-hook"] = &CircuitBreakerState{
		IsBroken:         true,
		BrokenAt:         time.Now(),
		CooldownDuration: 1 * time.Minute,
	}

	// 调用应被熔断拦截，返回 circuit broken 响应
	result := mgr.TriggerHook("test-cb-hook.search", nil)

	var resp map[string]interface{}
	if err := json.Unmarshal(result, &resp); err != nil {
		t.Fatalf("result should be valid JSON, got: %s", string(result))
	}
	if resp["error"] != "circuit broken" {
		t.Errorf("expected 'circuit broken' error, got: %v", resp["error"])
	}
}

// TestTriggerHook_StateError_AutoRecovers 状态错误拦截已被自愈网关接管
//（见 manager_hook_recovery.go）：error 态触发钩子 → 后台有界重启 → 就绪后
// 本次调用继续正常流程；仅恢复失败或冷却期内才返回拒绝响应。
func TestTriggerHook_StateError_AutoRecovers(t *testing.T) {
	t.Run("recovery succeeds: call proceeds, state back to running", func(t *testing.T) {
		mgr, cleanup := newTestManager(t)
		defer cleanup()

		mp := registerTestPlugin(t, mgr, "test-err-hook")
		// 手动设为 Error 状态（模拟故障插件）
		mgr.registry.SetState("test-err-hook", StateError)

		result := mgr.TriggerHook("test-err-hook.search", nil)

		var resp map[string]interface{}
		if err := json.Unmarshal(result, &resp); err != nil {
			t.Fatalf("result should be valid JSON, got: %s", string(result))
		}
		// 自愈成功：不应再被状态错误拦截为 component unavailable
		if resp["error"] == "component unavailable" {
			t.Errorf("state error should auto-recover before rejection, got: %v", resp)
		}
		// 插件应被重启并回到运行态
		entry, ok := mgr.registry.Get("test-err-hook")
		if !ok || entry.State != StateRunning {
			t.Errorf("plugin should be running after auto-recovery, got state=%v", entry.State.String())
		}
		mp.mu.Lock()
		if mp.startCalled < 1 {
			t.Errorf("expected recovery to call Start, startCalled=%d", mp.startCalled)
		}
		mp.mu.Unlock()
	})

	t.Run("recovery fails: rejected with recovery-pending message", func(t *testing.T) {
		mgr, cleanup := newTestManager(t)
		defer cleanup()

		mp := registerTestPlugin(t, mgr, "test-err-hook-fail")
		mgr.registry.SetState("test-err-hook-fail", StateError)
		// 恢复路径 Start 必失败（模拟插件无法启动）
		mp.mu.Lock()
		mp.startErr = fmt.Errorf("simulated start failure")
		mp.mu.Unlock()

		result := mgr.TriggerHook("test-err-hook-fail.search", nil)

		var resp map[string]interface{}
		if err := json.Unmarshal(result, &resp); err != nil {
			t.Fatalf("result should be valid JSON, got: %s", string(result))
		}
		if resp["error"] != "component unavailable" {
			t.Errorf("expected 'component unavailable' when recovery fails, got: %v", resp["error"])
		}
		msg, _ := resp["message"].(string)
		if !strings.Contains(msg, "自动恢复") {
			t.Errorf("message should explain auto-recovery was attempted, got: %s", msg)
		}
	})

	t.Run("cooldown: recovery skipped, circuit broken rejection", func(t *testing.T) {
		mgr, cleanup := newTestManager(t)
		defer cleanup()

		_ = registerTestPlugin(t, mgr, "test-err-hook-cb")
		mgr.registry.SetState("test-err-hook-cb", StateError)
		// 冷却期内自愈不抢跑（熔断退避语义优先）
		mgr.circuitBreaker["test-err-hook-cb"] = &CircuitBreakerState{
			IsBroken:         true,
			BrokenAt:         time.Now(),
			CooldownDuration: 1 * time.Minute,
		}

		result := mgr.TriggerHook("test-err-hook-cb.search", nil)

		var resp map[string]interface{}
		if err := json.Unmarshal(result, &resp); err != nil {
			t.Fatalf("result should be valid JSON, got: %s", string(result))
		}
		if resp["error"] != "circuit broken" {
			t.Errorf("expected 'circuit broken' during cooldown, got: %v", resp["error"])
		}
	})
}

func TestTriggerHook_PassesWhenHealthy(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mp := registerTestPlugin(t, mgr, "test-ok-hook")

	// 注册一个 hook handler，验证正常调用能到达
	mgr.GetHookManager().RegisterHook("test-ok-hook.search",
		func(_ context.Context, _ []byte) ([]byte, error) {
			return []byte(`{"result":"ok"}`), nil
		}, 0, "test-ok-hook")

	result := mgr.TriggerHook("test-ok-hook.search", nil)

	var resp map[string]interface{}
	if err := json.Unmarshal(result, &resp); err != nil {
		t.Fatalf("result should be valid JSON, got: %s", string(result))
	}
	if resp["result"] != "ok" {
		t.Errorf("expected result='ok', got: %v", resp["result"])
	}

	// 验证插件未被干扰
	mp.mu.Lock()
	if mp.stopCalled > 0 || mp.startCalled > 1 {
		t.Error("plugin should not have been stopped/restarted by circuit break check")
	}
	mp.mu.Unlock()
}

func TestTriggerHook_NoDotEvent_PassesThrough(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	// 不含 "." 的事件名 → 无法提取 pluginID → 直接透传，不拦截
	result := mgr.TriggerHook("unknown_event", nil)

	var resp map[string]interface{}
	json.Unmarshal(result, &resp) // 可能是 "hook not found" 错误，但不应该是 circuit broken
	if resp["error"] == "circuit broken" || resp["error"] == "component unavailable" {
		t.Error("event without dot should pass through without circuit break check")
	}
}

// ==================== extractPluginIDFromEvent ====================

func TestExtractPluginIDFromEvent(t *testing.T) {
	tests := []struct {
		event    string
		expected string
	}{
		{"vector.search", "vector"},
		{"vector.health", "vector"},
		{"rag.search_all", "rag"},
		{"holomedia.list", "holomedia"},
		{"nodot", ""},
		{"", ""},
		{"a.b.c", "a"}, // 只取第一个点前的部分
	}

	for _, tt := range tests {
		t.Run(tt.event, func(t *testing.T) {
			got := extractPluginIDFromEvent(tt.event)
			if got != tt.expected {
				t.Errorf("extractPluginIDFromEvent(%q) = %q, want %q", tt.event, got, tt.expected)
			}
		})
	}
}

// ==================== 响应格式辅助函数 ====================

func TestCircuitBrokenResponseFormat(t *testing.T) {
	result := circuitBrokenResponse("vector.search")
	var resp map[string]interface{}
	if err := json.Unmarshal(result, &resp); err != nil {
		t.Fatalf("invalid JSON: %s", string(result))
	}
	if resp["error"] != "circuit broken" {
		t.Errorf("unexpected error field: %v", resp["error"])
	}
	if resp["event"] != "vector.search" {
		t.Errorf("unexpected event field: %v", resp["event"])
	}
}

func TestComponentUnavailableResponseFormat(t *testing.T) {
	result := componentUnavailableResponse("vector.chat")
	var resp map[string]interface{}
	if err := json.Unmarshal(result, &resp); err != nil {
		t.Fatalf("invalid JSON: %s", string(result))
	}
	if resp["error"] != "component unavailable" {
		t.Errorf("unexpected error field: %v", resp["error"])
	}
}

// 管理类事件（如模式切换）不能沿用"已切换到本地搜索"的文案，
// 否则用户会误以为切换成功降级，实际是插件未运行/熔断中。
func TestUnavailableMessage_ManagementEvent(t *testing.T) {
	if msg := unavailableMessage("vector.set_mode"); strings.Contains(msg, "已切换到本地搜索") {
		t.Errorf("mode switch must not claim fallback to local search, got: %s", msg)
	}
	if msg, want := unavailableMessage("vector.search"), apperrors.ErrorMessage(apperrors.ErrSearchPluginDown); msg != want {
		t.Errorf("search event message = %q, want %q", msg, want)
	}
}

// 不可用响应必须带上真实原因（未启动/熔断冷却等），不能再只有一句笼统的「暂时不可用」
func TestComponentUnavailableResponse_CarriesReason(t *testing.T) {
	reason := "未启动（可能已在插件管理中被停止或禁用），请启用后重试"
	result := componentUnavailableResponse("vector.search", reason)
	var resp map[string]interface{}
	if err := json.Unmarshal(result, &resp); err != nil {
		t.Fatalf("invalid JSON: %s", string(result))
	}
	msg, _ := resp["message"].(string)
	if !strings.Contains(msg, "未启动") {
		t.Errorf("message should contain real reason, got: %s", msg)
	}
	if !strings.Contains(msg, "已改用本地搜索") {
		t.Errorf("search event message should mention local keyword fallback, got: %s", msg)
	}
	if resp["code"] != float64(apperrors.ErrSearchPluginDown) {
		t.Errorf("code = %v, want %d", resp["code"], apperrors.ErrSearchPluginDown)
	}
}

// ==================== 3.2 callFailureCount 失败计数器 ====================

func TestRecordCallFailure_Counting(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	// 连续记录 2 次失败
	mgr.recordCallFailure("test-plugin")
	mgr.recordCallFailure("test-plugin")

	if count := mgr.GetCallFailureCount("test-plugin"); count != 2 {
		t.Errorf("expected failure count=2, got %d", count)
	}
}

func TestRecordCallFailure_TriggerCircuitBreak(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	// 使用阈值=2 加速测试
	mgr.watchdogCfg.CallFailureThreshold = 2

	_ = registerTestPlugin(t, mgr, "test-cb-fail")

	mgr.recordCallFailure("test-cb-fail") // count=1
	if mgr.GetCallFailureCount("test-cb-fail") != 1 {
		t.Errorf("expected count=1, got %d", mgr.GetCallFailureCount("test-cb-fail"))
	}

	mgr.recordCallFailure("test-cb-fail") // count=2 >= threshold(2) → 触发熔断

	// 验证已触发熔断
	cb := mgr.GetCircuitStatus("test-cb-fail")
	if cb == nil || !cb.IsBroken {
		t.Fatal("expected circuit break to be triggered after reaching failure threshold")
	}
	// 熔断后计数器应被重置
	if mgr.GetCallFailureCount("test-cb-fail") != 0 {
		t.Errorf("expected count reset to 0 after circuit break, got %d",
			mgr.GetCallFailureCount("test-cb-fail"))
	}
}

func TestRecordCallSuccess_Reset(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	// 先积累 2 次失败
	mgr.recordCallFailure("test-reset")
	mgr.recordCallFailure("test-reset")

	if mgr.GetCallFailureCount("test-reset") != 2 {
		t.Fatalf("expected count=2 before success, got %d", mgr.GetCallFailureCount("test-reset"))
	}

	// 一次成功重置
	mgr.recordCallSuccess("test-reset")
	if mgr.GetCallFailureCount("test-reset") != 0 {
		t.Errorf("expected count=0 after success reset, got %d", mgr.GetCallFailureCount("test-reset"))
	}
}

func TestRecordCallSuccess_NoOpWhenZero(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	// 从未失败过 → 重置应为空操作（不 panic）
	mgr.recordCallSuccess("never-failed")
	if mgr.GetCallFailureCount("never-failed") != 0 {
		t.Error("count should remain 0")
	}
}

func TestGetCallFailureCount_NonExistent(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	if count := mgr.GetCallFailureCount("nonexistent"); count != 0 {
		t.Errorf("expected 0 for nonexistent plugin, got %d", count)
	}
}

func TestCallFailureIndependentPerPlugin(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mgr.watchdogCfg.CallFailureThreshold = 2

	// plugin-a 失败达到阈值触发熔断
	mgr.recordCallFailure("plugin-a")
	mgr.recordCallFailure("plugin-a") // → 熔断

	// plugin-b 的计数不受影响
	mgr.recordCallFailure("plugin-b")
	if mgr.GetCallFailureCount("plugin-b") != 1 {
		t.Errorf("plugin-b should have independent count, got %d", mgr.GetCallFailureCount("plugin-b"))
	}

	// plugin-a 应已熔断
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

func TestCallFailureThreshold_DefaultValue(t *testing.T) {
	cfg := DefaultWatchdogConfig()
	if cfg.CallFailureThreshold != 3 {
		t.Errorf("default CallFailureThreshold should be 3, got %d", cfg.CallFailureThreshold)
	}
}

func TestRecordCallFallbackThreshold_Zero(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	// 配置阈值为 0 → 应使用兜底默认值 3
	mgr.watchdogCfg.CallFailureThreshold = 0

	for i := 0; i < 3; i++ {
		mgr.recordCallFailure("test-zero")
	}
	// 第 3 次应触发熔断（兜底阈值=3）
	cb := mgr.GetCircuitStatus("test-zero")
	if cb == nil || !cb.IsBroken {
		t.Error("should trigger circuit break at fallback threshold=3 when configured as 0")
	}
}

// ==================== 3.2.1 管理事件豁免 + 启动成功解除熔断（2026-10-21 修复） ====================

// TestTriggerHook_ManagementEventFailure_NotCounted 管理事件（get_status 等前端 3s 轮询）
// 失败不计入调用侧熔断——手动停止插件的瞬间在途轮询必然失败，计数会导致
// 「手动停止动作本身触发熔断」，冷却期内插件被重新拉起也调不动（2026-10-21 事故）。
func TestTriggerHook_ManagementEventFailure_NotCounted(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "test-mgmt-exempt")

	// 管理事件 hook 返回传输级故障（模拟插件停止瞬间在途轮询失败，
	// 该结果命中 isCallSideFailure，但事件类别为管理事件 → 应豁免计数）
	mgr.GetHookManager().RegisterHook("test-mgmt-exempt.get_status",
		func(_ context.Context, _ []byte) ([]byte, error) {
			return []byte(`{"error":"plugin not running"}`), nil
		}, 0, "test-mgmt-exempt")

	// 连续失败 5 次（超过默认阈值 3）→ 不应计数，更不应熔断
	for i := 0; i < 5; i++ {
		mgr.TriggerHook("test-mgmt-exempt.get_status", nil)
	}

	if count := mgr.GetCallFailureCount("test-mgmt-exempt"); count != 0 {
		t.Errorf("management event failures should not be counted, got count=%d", count)
	}
	if cb := mgr.GetCircuitStatus("test-mgmt-exempt"); cb != nil {
		t.Error("management event failures should never trigger circuit break")
	}
}

// TestTriggerHook_BackgroundSyncFailure_NotCounted 后台同步任务（vector.sync 等
// 文件监控驱动事件）失败不计熔断——sync 由文件监控自动触发而非用户调用，
// 手动停止瞬间在途 sync 失败与轮询同性质，计入会污染熔断判定（2026-10-21 事故三连击首击）。
func TestTriggerHook_BackgroundSyncFailure_NotCounted(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "test-sync-exempt")

	mgr.GetHookManager().RegisterHook("test-sync-exempt.sync",
		func(_ context.Context, _ []byte) ([]byte, error) {
			return []byte(`{"error":"plugin not running"}`), nil
		}, 0, "test-sync-exempt")

	for i := 0; i < 5; i++ {
		mgr.TriggerHook("test-sync-exempt.sync", nil)
	}

	if count := mgr.GetCallFailureCount("test-sync-exempt"); count != 0 {
		t.Errorf("background sync failures should not be counted, got count=%d", count)
	}
	if cb := mgr.GetCircuitStatus("test-sync-exempt"); cb != nil {
		t.Error("background sync failures should never trigger circuit break")
	}
}

// TestTriggerHook_BusinessEventFailure_StillCounted 对照组：业务事件失败仍计入调用侧熔断，
// 确认管理事件豁免没有把计数机制整个关掉。
func TestTriggerHook_BusinessEventFailure_StillCounted(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mgr.watchdogCfg.CallFailureThreshold = 2

	_ = registerTestPlugin(t, mgr, "test-biz-count")

	mgr.GetHookManager().RegisterHook("test-biz-count.search",
		func(_ context.Context, _ []byte) ([]byte, error) {
			return []byte(`{"error":"plugin not running"}`), nil
		}, 0, "test-biz-count")

	mgr.TriggerHook("test-biz-count.search", nil)
	if mgr.GetCallFailureCount("test-biz-count") != 1 {
		t.Errorf("expected count=1, got %d", mgr.GetCallFailureCount("test-biz-count"))
	}

	mgr.TriggerHook("test-biz-count.search", nil) // 达到阈值 → 熔断
	if cb := mgr.GetCircuitStatus("test-biz-count"); cb == nil || !cb.IsBroken {
		t.Error("business event failures should still trigger circuit break")
	}
}

// TestStartLoadedPlugin_ClearsCircuitBreak 启动成功后自动解除熔断冷却——
// 消灭「插件显示运行中、调用却被冷却期拦截」的状态矛盾（2026-10-21 事故）。
func TestStartLoadedPlugin_ClearsCircuitBreak(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "test-start-clear")

	// 预置熔断冷却状态（模拟停止瞬间轮询三连击触发）
	mgr.circuitBreaker["test-start-clear"] = &CircuitBreakerState{
		IsBroken:         true,
		BrokenAt:         time.Now(),
		CooldownDuration: 5 * time.Minute,
	}

	// 模拟「重新加载」流程：停止 → loaded → 再启动
	if err := mgr.StopLoadedPlugin("test-start-clear"); err != nil {
		t.Fatalf("StopLoadedPlugin failed: %v", err)
	}
	if err := mgr.StartLoadedPlugin("test-start-clear"); err != nil {
		t.Fatalf("StartLoadedPlugin failed: %v", err)
	}

	// 启动成功 → 熔断应被解除，状态为运行中
	if cb := mgr.GetCircuitStatus("test-start-clear"); cb != nil {
		t.Error("circuit breaker should be cleared after successful start")
	}
	entry, ok := mgr.registry.Get("test-start-clear")
	if !ok || entry.State != StateRunning {
		t.Errorf("plugin should be running after start, got state=%v", entry.State.String())
	}
}

// ==================== 3.3 Ping 探活缓存 ====================

func TestIsPluginReady_CacheHit(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "test-ping-cache")

	// 注册一个健康 hook 返回 healthy=true
	mgr.GetHookManager().RegisterHook("test-ping-cache.health",
		func(_ context.Context, _ []byte) ([]byte, error) {
			return []byte(`{"healthy":true}`), nil
		}, 0, "test-ping-cache")

	// 第一次调用：无缓存 → 实际探测
	if !mgr.IsPluginReady("test-ping-cache") {
		t.Error("first call should return true for healthy plugin")
	}

	// 第二次调用：应在缓存期内命中（10秒窗口），不再调用 hook
	if !mgr.IsPluginReady("test-ping-cache") {
		t.Error("cached call should return true")
	}
}

func TestIsPluginReady_CacheExpiry(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "test-ping-expiry")

	callCount := 0
	mgr.GetHookManager().RegisterHook("test-ping-expiry.health",
		func(_ context.Context, _ []byte) ([]byte, error) {
			callCount++
			return []byte(`{"healthy":true}`), nil
		}, 0, "test-ping-expiry")

	// 第一次探测
	mgr.IsPluginReady("test-ping-expiry")
	firstCalls := callCount

	// 缓存期内：不应再次调用 hook
	mgr.IsPluginReady("test-ping-expiry")
	if callCount != firstCalls {
		t.Error("should use cache within 10s window, not re-probe")
	}

	// 手动将缓存时间戳调到 11 秒前 → 模拟缓存过期
	mgr.pingCacheMu.Lock()
	mgr.pingCache["test-ping-expiry"] = time.Now().Add(-11 * time.Second)
	mgr.pingCacheMu.Unlock()

	// 再次探测：缓存过期 → 应重新调用 hook
	mgr.IsPluginReady("test-ping-expiry")
	if callCount != firstCalls+1 {
		t.Errorf("expected re-probe after cache expiry, total calls=%d (was %d)",
			callCount, firstCalls)
	}
}

func TestIsPluginReady_UnhealthyResponse(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "test-ping-unhealthy")

	mgr.GetHookManager().RegisterHook("test-ping-unhealthy.health",
		func(_ context.Context, _ []byte) ([]byte, error) {
			return []byte(`{"healthy":false,"reason":"model not loaded"}`), nil
		}, 0, "test-ping-unhealthy")

	if mgr.IsPluginReady("test-ping-unhealthy") {
		t.Error("should return false when healthy=false")
	}

	// 失败不写入缓存
	mgr.pingCacheMu.RLock()
	_, cached := mgr.pingCache["test-ping-unhealthy"]
	mgr.pingCacheMu.RUnlock()
	if cached {
		t.Error("unhealthy response should NOT be cached")
	}
}

func TestIsPluginReady_ErrorFieldFallback(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "test-ping-error")

	mgr.GetHookManager().RegisterHook("test-ping-error.health",
		func(_ context.Context, _ []byte) ([]byte, error) {
			return []byte(`{"error":"internal error"}`), nil
		}, 0, "test-ping-error")

	if mgr.IsPluginReady("test-ping-error") {
		t.Error("should return false when error field present")
	}
}

func TestIsPluginReady_EmptyResponse_DefaultHealthy(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "test-ping-empty")

	mgr.GetHookManager().RegisterHook("test-ping-empty.health",
		func(_ context.Context, _ []byte) ([]byte, error) {
			return []byte(`{}`), nil
		}, 0, "test-ping-empty")

	if !mgr.IsPluginReady("test-ping-empty") {
		t.Error("empty response should default to healthy (true)")
	}
}

func TestClearPingCache(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "test-clear-ping")

	// 先写入缓存
	mgr.pingCacheMu.Lock()
	mgr.pingCache["test-clear-ping"] = time.Now()
	mgr.pingCacheMu.Unlock()

	// 清除
	mgr.ClearPingCache("test-clear-ping")

	// 验证已清除
	mgr.pingCacheMu.RLock()
	_, exists := mgr.pingCache["test-clear-ping"]
	mgr.pingCacheMu.RUnlock()
	if exists {
		t.Error("ping cache should be cleared after ClearPingCache")
	}
}

// ==================== 3.4 ExecuteWithCircuitBreak 包装器 ====================

func TestExecuteWithCircuitBreak_SuccessPath(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "test-ewcb-ok")

	result, err := mgr.ExecuteWithCircuitBreak("test-ewcb-ok", func() ([]byte, error) {
		return []byte(`{"data":"hello"}`), nil
	})

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(result) != `{"data":"hello"}` {
		t.Errorf("unexpected result: %s", string(result))
	}
	// 成功后失败计数应保持为 0
	if mgr.GetCallFailureCount("test-ewcb-ok") != 0 {
		t.Error("failure count should remain 0 after success")
	}
}

func TestExecuteWithCircuitBreak_CooldownRejection(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	// 设置冷却期
	mgr.circuitBreaker["test-ewcb-cb"] = &CircuitBreakerState{
		IsBroken:         true,
		BrokenAt:         time.Now(),
		CooldownDuration: 1 * time.Minute,
	}

	result, err := mgr.ExecuteWithCircuitBreak("test-ewcb-cb", func() ([]byte, error) {
		return []byte(`{"should":"not execute"}`), nil
	})

	if !errors.Is(err, apperrors.ErrCircuitBroken) {
		t.Errorf("expected ErrCircuitBroken, got: %v", err)
	}
	if result != nil {
		t.Error("result should be nil on circuit break")
	}
}

func TestExecuteWithCircuitBreak_StateErrorRejection(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "test-ewcb-err")
	mgr.registry.SetState("test-ewcb-err", StateError)

	_, err := mgr.ExecuteWithCircuitBreak("test-ewcb-err", func() ([]byte, error) {
		return []byte(`{"should":"not execute"}`), nil
	})

	if !errors.Is(err, apperrors.ErrComponentUnavailable) {
		t.Errorf("expected ErrComponentUnavailable, got: %v", err)
	}
}

func TestExecuteWithCircuitBreak_FailureRecorded(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "test-ewcb-fail")

	// 执行返回错误的函数
	_, err := mgr.ExecuteWithCircuitBreak("test-ewcb-fail", func() ([]byte, error) {
		return nil, fmt.Errorf("simulated failure")
	})

	if err == nil {
		t.Fatal("expected error from fn")
	}

	// 失败应被记录
	if mgr.GetCallFailureCount("test-ewcb-fail") != 1 {
		t.Errorf("expected failure count=1, got %d", mgr.GetCallFailureCount("test-ewcb-fail"))
	}
}

func TestExecuteWithCircuitBreak_FailureResetsOnSuccess(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "test-ewcb-reset")

	// 先失败 1 次
	mgr.ExecuteWithCircuitBreak("test-ewcb-reset", func() ([]byte, error) {
		return nil, fmt.Errorf("fail once")
	})
	if mgr.GetCallFailureCount("test-ewcb-reset") != 1 {
		t.Fatalf("expected count=1 after failure, got %d", mgr.GetCallFailureCount("test-ewcb-reset"))
	}

	// 再成功 → 应重置
	mgr.ExecuteWithCircuitBreak("test-ewcb-reset", func() ([]byte, error) {
		return []byte(`{"ok":true}`), nil
	})
	if mgr.GetCallFailureCount("test-ewcb-reset") != 0 {
		t.Errorf("expected count=0 after success, got %d", mgr.GetCallFailureCount("test-ewcb-reset"))
	}
}

// ==================== 综合集成测试 ====================

func TestIntegration_FullCircuitBreakLifecycle(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mgr.watchdogCfg.CallFailureThreshold = 2

	mp := registerTestPlugin(t, mgr, "test-full-cycle")

	// 模拟 service 层调用：fn() 解析 hook 响应，发现错误时返回 Go error
	// 这才是 ExecuteWithCircuitBreak 的真实使用方式
	callWithFailureCheck := func() ([]byte, error) {
		result := mgr.hookManager.TriggerHook("test-full-cycle.action", nil)
		var resp map[string]interface{}
		json.Unmarshal(result, &resp)
		if _, hasError := resp["error"]; hasError {
			return nil, fmt.Errorf("plugin call failed: %v", resp["error"])
		}
		return result, nil
	}

	// 注册一个会失败的 hook
	mgr.GetHookManager().RegisterHook("test-full-cycle.action",
		func(_ context.Context, _ []byte) ([]byte, error) {
			return nil, fmt.Errorf("plugin internal error")
		}, 0, "test-full-cycle")

	// Phase 1: 正常调用阶段 — 通过 ExecuteWithCircuitBreak 调用
	_, _ = mgr.ExecuteWithCircuitBreak("test-full-cycle", callWithFailureCheck)
	if mgr.GetCallFailureCount("test-full-cycle") != 1 {
		t.Errorf("phase1: expected count=1, got %d", mgr.GetCallFailureCount("test-full-cycle"))
	}

	// Phase 2: 再次失败 → 达到阈值 → 自动熔断
	_, _ = mgr.ExecuteWithCircuitBreak("test-full-cycle", callWithFailureCheck)

	cb := mgr.GetCircuitStatus("test-full-cycle")
	if cb == nil || !cb.IsBroken {
		t.Fatal("phase2: expected auto circuit break after threshold reached")
	}

	// Phase 3: 熔断后 TriggerHook 直接拦截（不执行 hook）
	rejected := mgr.TriggerHook("test-full-cycle.action", nil)
	var resp map[string]interface{}
	json.Unmarshal(rejected, &resp)
	if resp["error"] != "circuit broken" {
		t.Errorf("phase3: TriggerHook should reject during cooldown, got: %v", resp)
	}

	// Phase 4: ExecuteWithCircuitBreak 也应返回 ErrCircuitBroken
	_, err := mgr.ExecuteWithCircuitBreak("test-full-cycle", func() ([]byte, error) {
		return []byte(`{}`), nil
	})
	if !errors.Is(err, apperrors.ErrCircuitBroken) {
		t.Errorf("phase4: expected ErrCircuitBroken, got: %v", err)
	}

	// 验证插件本身未被额外停止/重启（熔断只是标记 + 拦截）
	mp.mu.Lock()
	// 插件仍处于 Running 状态（熔断只改 State 为 Error）
	mp.mu.Unlock()
	entry, _ := mgr.GetPlugin("test-full-cycle")
	if entry.State != StateError {
		t.Errorf("phase4: expected StateError after circuit break, got %s", entry.State.String())
	}
}

func TestIntegration_PingCacheSurvivesCircuitBreak(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "test-ping-survive")

	healthCalled := 0
	mgr.GetHookManager().RegisterHook("test-ping-survive.health",
		func(_ context.Context, _ []byte) ([]byte, error) {
			healthCalled++
			return []byte(`{"healthy":true}`), nil
		}, 0, "test-ping-survive")

	// 探活成功 → 写入缓存
	mgr.IsPluginReady("test-ping-survive")
	if healthCalled != 1 {
		t.Fatalf("expected 1 health call, got %d", healthCalled)
	}

	// 触发熔断（不影响 ping 缓存 map 本身）
	mgr.restartMu.Lock()
	mgr.triggerCircuitBreakLocked("test-ping-survive")
	mgr.restartMu.Unlock()

	// ping 缓存仍在（缓存和熔断是独立机制）
	mgr.pingCacheMu.RLock()
	_, hasCache := mgr.pingCache["test-ping-survive"]
	mgr.pingCacheMu.RUnlock()
	if !hasCache {
		t.Error("ping cache should survive circuit break trigger")
	}
}

// ==================== Shutdown 清理测试 ====================

func TestShutdown_ClearsPingCache(t *testing.T) {
	mgr, _ := newTestManager(t)

	_ = registerTestPlugin(t, mgr, "test-shutdown-ping")

	// 写入缓存
	mgr.pingCacheMu.Lock()
	mgr.pingCache["test-shutdown-ping"] = time.Now()
	mgr.pingCacheMu.Unlock()

	// Shutdown
	mgr.Shutdown()

	// 验证缓存已清理
	mgr.pingCacheMu.RLock()
	count := len(mgr.pingCache)
	mgr.pingCacheMu.RUnlock()
	if count != 0 {
		t.Errorf("ping cache should be empty after shutdown, got %d entries", count)
	}
}

// ==================== 辅助：错误信息包含事件名 ====================

func TestTriggerHook_ResponseContainsEventName(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mgr.circuitBreaker["my-plugin"] = &CircuitBreakerState{
		IsBroken:         true,
		BrokenAt:         time.Now(),
		CooldownDuration: 1 * time.Minute,
	}

	result := string(mgr.TriggerHook("my-plugin.dosomething", nil))
	if !strings.Contains(result, `"event":"my-plugin.dosomething"`) {
		t.Errorf("response should contain original event name, got: %s", result)
	}
}
