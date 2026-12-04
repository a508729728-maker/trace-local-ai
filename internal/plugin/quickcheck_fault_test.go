package plugin

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// ==================== 三组故障测试 ====================
// 测试 1：直接杀掉插件进程（kill-9）→ 进程退出判断，立刻降级
// 测试 2：插件内部阻塞 RPC（人为 sleep 死锁，不退出进程）→ 30s 心跳超时触发降级
// 测试 3：慢速内存泄漏压测 → 响应变慢，心跳间隔拉长，提前触发降级，最后进程崩溃兜底
// 注意：心跳阈值已从 3s 调整为 30s（配合看门狗 HTTP 健康检查 60s 间隔）

// ==================== 测试 1：杀进程（kill-9） ====================
// 验证：进程退出判断，立刻降级
// 场景：插件进程被 OOM-kill 或 kill-9 终止，进程不再存活，注册表状态变更

func TestQuickCheck_ProcessKilled_ImmediateDegradation(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mp := registerTestPlugin(t, mgr, "vector")

	// 确认插件运行中，前置检测通过
	if !mgr.isPluginQuickAlive("vector") {
		t.Fatal("expected plugin to be alive before kill")
	}

	// 模拟 kill-9：进程退出 → 注册表状态变为 StateError
	mgr.registry.SetState("vector", StateError)

	// 验证：进程退出判断 → 前置检测返回 false
	if mgr.isPluginQuickAlive("vector") {
		t.Fatal("expected isPluginQuickAlive=false after process killed")
	}

	// 新语义：自愈网关先尝试后台重启；mock 可重启 → 本次调用继续正常流程
	//（hook 未注册 → hook not found），不再直接降级拒绝
	result := mgr.TriggerHook("vector.search", []byte(`{"query":"test"}`))
	var resp map[string]interface{}
	if err := json.Unmarshal(result, &resp); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}
	if resp["error"] == "component unavailable" {
		t.Errorf("recoverable plugin should auto-restart instead of rejecting, got: %v", resp)
	}
	entry, _ := mgr.registry.Get("vector")
	if entry.State != StateRunning {
		t.Errorf("plugin should be running after auto-recovery, got %s", entry.State.String())
	}

	// 重启也失败（如安装文件损坏）→ 立即降级且快速返回，不再死锁式报错
	mp.mu.Lock()
	mp.startErr = fmt.Errorf("simulated restart failure")
	mp.mu.Unlock()
	mgr.registry.SetState("vector", StateError)
	delete(mgr.hookRecoveryStates, "vector") // 重置限流，允许立即再次恢复

	start := time.Now()
	result = mgr.TriggerHook("vector.search", []byte(`{"query":"test"}`))
	elapsed := time.Since(start)

	if elapsed > 100*time.Millisecond {
		t.Errorf("degradation response too slow: %v (expected <100ms)", elapsed)
	}
	if err := json.Unmarshal(result, &resp); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}
	if resp["error"] != "component unavailable" {
		t.Errorf("expected 'component unavailable' when restart fails, got '%v'", resp["error"])
	}
	if msg, _ := resp["message"].(string); !strings.Contains(msg, "自动恢复") {
		t.Errorf("message should explain auto-recovery was attempted, got: %s", msg)
	}

	t.Log("PASS: Process killed → auto-restart; un-restartable → immediate degradation")
}

// ==================== 测试 2：RPC 阻塞死锁 ====================
// 验证：30s 心跳超时触发降级（重点！最贴近线上隐性故障）
// 场景：插件进程存活但 RPC handler 内部死锁，不再应答任何请求

func TestQuickCheck_RPCBlocked_HeartbeatExpired_Degradation(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	// 注册并启动插件（模拟正常运行）
	_ = registerTestPlugin(t, mgr, "vector")

	// 先建立心跳（模拟之前正常应答过）
	mgr.updateHeartbeat("vector")

	// 确认心跳正常，前置检测通过
	if !mgr.isPluginQuickAlive("vector") {
		t.Fatal("expected plugin to be alive with fresh heartbeat")
	}

	// 模拟 RPC 死锁：直接设置心跳为 61s 前（超 60s 阈值，vector 插件）
	mgr.heartbeatMu.Lock()
	mgr.lastHeartbeat["vector"] = time.Now().Add(-61 * time.Second)
	mgr.heartbeatMu.Unlock()

	// 验证：心跳超时 → 前置检测返回 false
	if mgr.isPluginQuickAlive("vector") {
		t.Fatal("expected isPluginQuickAlive=false after heartbeat expired (>60s)")
	}

	// 新语义：进程存活但锁死 → 自愈网关先停后启强制重启（StartLoadedPlugin 对
	// running 态幂等直返，必须先 Stop 才能重建），就绪后本次调用继续正常流程
	//（hook 未注册 → hook not found），不再返回降级响应
	result := mgr.TriggerHook("vector.search", []byte(`{"query":"test"}`))
	var resp map[string]interface{}
	if err := json.Unmarshal(result, &resp); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}
	if resp["error"] == "component unavailable" {
		t.Errorf("stuck plugin should be auto-restarted instead of rejecting, got: %v", resp)
	}
	entry, _ := mgr.registry.Get("vector")
	if entry.State != StateRunning {
		t.Errorf("plugin should be running after auto-recovery, got %s", entry.State.String())
	}
	if !mgr.isPluginQuickAlive("vector") {
		t.Error("heartbeat should be refreshed after auto-recovery")
	}

	t.Log("PASS: RPC deadlock → heartbeat expired → auto stop+start restart → call proceeds")
}

// 验证心跳在阈值内仍正常
func TestQuickCheck_Heartbeat_BoundaryWithin30s(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "vector")
	mgr.updateHeartbeat("vector")

	// 心跳在 50s 内 → 应该通过（vector 插件 60s 阈值）
	mgr.heartbeatMu.Lock()
	mgr.lastHeartbeat["vector"] = time.Now().Add(-50 * time.Second)
	mgr.heartbeatMu.Unlock()

	if !mgr.isPluginQuickAlive("vector") {
		t.Fatal("expected isPluginQuickAlive=true within 60s threshold")
	}

	t.Log("PASS: Heartbeat within 60s threshold → alive")
}

// 验证心跳刚好超过阈值时触发降级
func TestQuickCheck_Heartbeat_ExactlyExceeded30s(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "vector")
	mgr.updateHeartbeat("vector")

	// 心跳刚好超过 60 秒 → 应该触发降级
	mgr.heartbeatMu.Lock()
	mgr.lastHeartbeat["vector"] = time.Now().Add(-61 * time.Second)
	mgr.heartbeatMu.Unlock()

	if mgr.isPluginQuickAlive("vector") {
		t.Fatal("expected isPluginQuickAlive=false when heartbeat >60s")
	}

	t.Log("PASS: Heartbeat just over 60s threshold → degradation")
}

// 验证心跳刷新后恢复可用
func TestQuickCheck_HeartbeatRecovery(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "vector")
	mgr.updateHeartbeat("vector")

	// 设置心跳过期（61s 前，vector 插件 60s 阈值）
	mgr.heartbeatMu.Lock()
	mgr.lastHeartbeat["vector"] = time.Now().Add(-61 * time.Second)
	mgr.heartbeatMu.Unlock()
	if mgr.isPluginQuickAlive("vector") {
		t.Fatal("expected degraded after heartbeat expired")
	}

	// 刷新心跳（模拟 RPC 恢复应答 / HTTP 健康检查通过）
	mgr.updateHeartbeat("vector")

	// 验证心跳恢复后前置检测通过
	if !mgr.isPluginQuickAlive("vector") {
		t.Fatal("expected recovery after heartbeat refresh")
	}

	t.Log("PASS: Heartbeat refreshed → recovery → alive again")
}

// ==================== 测试 3：慢速内存泄漏压测 ====================
// 验证：先出现 RPC 响应变慢，心跳间隔拉长，提前触发降级，最后进程崩溃兜底
// OOM 只是故障最终结果，「内存上涨带来的响应卡顿、假死」才是故障过程
// 注意：心跳阈值已调整为 30s，测试中直接操控时间戳模拟

func TestQuickCheck_MemoryLeak_GradualSlowdown(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "vector")

	// ===== 阶段 1：正常响应（心跳间隔 5s） =====
	mgr.updateHeartbeat("vector")
	mgr.heartbeatMu.Lock()
	mgr.lastHeartbeat["vector"] = time.Now().Add(-5 * time.Second)
	mgr.heartbeatMu.Unlock()
	if !mgr.isPluginQuickAlive("vector") {
		t.Fatal("phase 1: expected alive with 5s heartbeat (within 60s threshold)")
	}
	t.Log("Phase 1 PASS: 5s heartbeat → alive")

	// ===== 阶段 2：响应开始变慢（心跳间隔 50s，仍在 60s 阈值内） =====
	mgr.heartbeatMu.Lock()
	mgr.lastHeartbeat["vector"] = time.Now().Add(-50 * time.Second)
	mgr.heartbeatMu.Unlock()
	if !mgr.isPluginQuickAlive("vector") {
		t.Fatal("phase 2: expected alive with 50s heartbeat (within 60s)")
	}
	t.Log("Phase 2 PASS: 50s heartbeat → still alive")

	// ===== 阶段 3：内存上涨导致卡顿，心跳间隔超过 60s → 触发降级 =====
	mgr.heartbeatMu.Lock()
	mgr.lastHeartbeat["vector"] = time.Now().Add(-61 * time.Second)
	mgr.heartbeatMu.Unlock()
	if mgr.isPluginQuickAlive("vector") {
		t.Fatal("phase 3: expected degraded with heartbeat >60s")
	}
	t.Log("Phase 3 PASS: 61s heartbeat → degradation triggered")

	// 验证：锁死触发自愈网关，后台重启后本次调用继续正常流程
	//（hook 未注册 → hook not found），不再直接降级拒绝
	result := mgr.TriggerHook("vector.search", []byte(`{"query":"test"}`))
	var resp map[string]interface{}
	if err := json.Unmarshal(result, &resp); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}
	if resp["error"] == "component unavailable" {
		t.Errorf("phase 3: stuck plugin should auto-restart instead of rejecting, got '%v'", resp["error"])
	}
	// 重启成功刷新心跳，恢复存活
	if !mgr.isPluginQuickAlive("vector") {
		t.Error("phase 3: expected alive after auto-recovery refreshed heartbeat")
	}
	t.Log("Phase 3 PASS: TriggerHook triggers auto-recovery, call proceeds")

	// ===== 阶段 4：内存持续上涨，最终进程崩溃 → 自愈网关重启兜底 =====
	// 模拟进程崩溃：状态变为 StateError
	mgr.registry.SetState("vector", StateError)

	// 验证：状态错误 → 前置检测判定不存活
	if mgr.isPluginQuickAlive("vector") {
		t.Fatal("phase 4: expected not alive after process crash")
	}

	// 重置限流，允许本阶段立即再次自愈（阶段 3 的恢复已消耗一次窗口）
	delete(mgr.hookRecoveryStates, "vector")
	result = mgr.TriggerHook("vector.search", []byte(`{"query":"test"}`))
	if err := json.Unmarshal(result, &resp); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}
	if resp["error"] == "component unavailable" {
		t.Errorf("phase 4: crashed plugin should auto-restart instead of rejecting, got '%v'", resp["error"])
	}
	entry, _ := mgr.registry.Get("vector")
	if entry.State != StateRunning {
		t.Errorf("phase 4: plugin should be running after auto-recovery, got %s", entry.State.String())
	}
	t.Log("Phase 4 PASS: Process crash → state error → auto-restart → call proceeds")

	t.Log("PASS: Memory leak scenario → gradual slowdown → early degradation → auto-recovery fallback")
}

// ==================== 综合场景：降级不影响主程序 ====================
// 验证：插件故障时，TriggerHook 始终快速返回（不阻塞 30s RPC watchdog）、不抛异常。
// 新语义：可恢复故障（error/锁死）先自愈后穿透到 hook 层；自愈失败才快速降级。

func TestQuickCheck_DegradationDoesNotBlockMainProgram(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mp := registerTestPlugin(t, mgr, "vector")

	// 模拟多种故障场景，验证 TriggerHook 始终快速返回（微秒级）
	scenarios := []struct {
		name    string
		setup   func()
		event   string
		wantErr string // 期望 error 字段；空串表示自愈成功后应穿透到 hook 层
	}{
		{
			name: "process killed + restart fails",
			setup: func() {
				mgr.registry.SetState("vector", StateError)
				mp.mu.Lock()
				mp.startErr = fmt.Errorf("simulated restart failure")
				mp.mu.Unlock()
			},
			event:   "vector.search",
			wantErr: "component unavailable",
		},
		{
			name: "heartbeat expired auto-restarts",
			setup: func() {
				// 重置限流（上一场景的恢复尝试消耗了 10s 窗口）
				delete(mgr.hookRecoveryStates, "vector")
				mgr.registry.SetState("vector", StateRunning)
				mp.mu.Lock()
				mp.startErr = nil
				mp.mu.Unlock()
				mgr.updateHeartbeat("vector")
				mgr.heartbeatMu.Lock()
				mgr.lastHeartbeat["vector"] = time.Now().Add(-61 * time.Second)
				mgr.heartbeatMu.Unlock()
			},
			event:   "vector.search",
			wantErr: "", // 自愈重启成功 → 本次调用继续正常流程（hook 未注册 → hook not found）
		},
		{
			name: "circuit broken",
			setup: func() {
				// 心跳新鲜（上一场景自愈已刷新）→ 网关不恢复 → 冷却期硬拦截
				delete(mgr.hookRecoveryStates, "vector")
				mgr.restartMu.Lock()
				mgr.circuitBreaker["vector"] = &CircuitBreakerState{
					IsBroken:         true,
					BrokenAt:         time.Now(),
					CooldownDuration: 1 * time.Minute,
				}
				mgr.restartMu.Unlock()
			},
			event:   "vector.search",
			wantErr: "circuit broken",
		},
	}

	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			sc.setup()

			start := time.Now()
			result := mgr.TriggerHook(sc.event, []byte(`{"query":"test"}`))
			elapsed := time.Since(start)

			// 验证：响应快速返回。此处是回归哨兵（防 30s RPC 级阻塞），非性能基准：
			// 降级路径本身是纯内存判断，但内部含 logger Warnf 文件/控制台 IO，
			// Windows 上单次写盘可达数 ms，1ms 断言在 CI 抖动下必然 flaky，故阈值取 100ms。
			if elapsed > 100*time.Millisecond {
				t.Errorf("degradation response too slow: %v (expected <100ms)", elapsed)
			}

			var resp map[string]interface{}
			if err := json.Unmarshal(result, &resp); err != nil {
				t.Fatalf("failed to parse response: %v", err)
			}
			if sc.wantErr == "" {
				if resp["error"] == "component unavailable" || resp["error"] == "circuit broken" {
					t.Errorf("recovery succeeded, call should proceed to hook layer, got: %v", resp["error"])
				}
			} else if resp["error"] != sc.wantErr {
				t.Errorf("expected '%s', got '%v'", sc.wantErr, resp["error"])
			}

			t.Logf("PASS %s: %v", sc.name, elapsed)
		})
	}
}

// 验证 health 检查不被前置检测拦截（避免循环依赖）
func TestQuickCheck_HealthCheckBypassesQuickCheck(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "vector")

	// 设置心跳过期（61s 前）
	mgr.updateHeartbeat("vector")
	mgr.heartbeatMu.Lock()
	mgr.lastHeartbeat["vector"] = time.Now().Add(-61 * time.Second)
	mgr.heartbeatMu.Unlock()

	// 确认前置检测返回 false
	if mgr.isPluginQuickAlive("vector") {
		t.Fatal("expected isPluginQuickAlive=false with expired heartbeat")
	}

	// 但 health 检查应绕过前置检测（不返回 component unavailable）
	// 注意：health hook 未注册，会返回 "hook not found" 而非 "component unavailable"
	result := mgr.TriggerHook("vector.health", []byte("{}"))
	var resp map[string]interface{}
	if err := json.Unmarshal(result, &resp); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}
	if resp["error"] == "component unavailable" {
		t.Fatal("health check should NOT be blocked by quick check (circular dependency prevention)")
	}

	t.Log("PASS: Health check bypasses quick check → no circular dependency")
}

// 验证首次调用（无心跳记录）允许通过
func TestQuickCheck_FirstCallNoHeartbeat_Allowed(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "vector")

	// 未建立心跳 → 首次调用应允许通过
	if !mgr.isPluginQuickAlive("vector") {
		t.Fatal("expected first call (no heartbeat) to be allowed")
	}

	t.Log("PASS: First call without heartbeat → allowed (bootstrap opportunity)")
}

// 验证管理/配置类事件绕过前置检测（避免死锁：心跳过期后无法切换模式）
func TestQuickCheck_ManagementEventsBypassQuickCheck(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "vector")

	// 设置心跳过期（61s 前）
	mgr.updateHeartbeat("vector")
	mgr.heartbeatMu.Lock()
	mgr.lastHeartbeat["vector"] = time.Now().Add(-61 * time.Second)
	mgr.heartbeatMu.Unlock()

	// 确认前置检测返回 false
	if mgr.isPluginQuickAlive("vector") {
		t.Fatal("expected isPluginQuickAlive=false with expired heartbeat")
	}

	// 管理类事件应绕过前置检测，不被拦截
	managementEvents := []string{
		"vector.set_mode",
		"vector.get_config",
		"vector.get_status",
		"vector.llm_config",
		"vector.llm_providers",
		"vector.validate",
		"vector.get_model_info",
		"vector.index_status",
		"rerank.configure",
		"rerank.status",
		"rag.list_kb",
		"rag.get_kb_stats",
		"rag.get_documents",
	}

	for _, event := range managementEvents {
		result := mgr.TriggerHook(event, []byte("{}"))
		var resp map[string]interface{}
		if err := json.Unmarshal(result, &resp); err != nil {
			t.Fatalf("event %s: failed to parse response: %v", event, err)
		}
		if resp["error"] == "component unavailable" {
			t.Errorf("event %s: management event should NOT be blocked by quick check", event)
		} else {
			t.Logf("PASS: %s bypassed quick check", event)
		}
	}
}

// 验证业务类事件在自愈失败时仍被拦截，不会打到死插件上
//（自愈成功时业务事件穿透到 hook 层，由 HealthCheck/ManagementEvents 用例覆盖；
//   chat 事件走 HTTP 通道，不在此列表）
func TestQuickCheck_BusinessEventsStillBlocked(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mp := registerTestPlugin(t, mgr, "vector")

	// 设置心跳过期（61s 前）
	mgr.updateHeartbeat("vector")
	mgr.heartbeatMu.Lock()
	mgr.lastHeartbeat["vector"] = time.Now().Add(-61 * time.Second)
	mgr.heartbeatMu.Unlock()

	// 自愈无法成功（插件无法重启）→ 业务事件必须被拒绝降级
	mp.mu.Lock()
	mp.startErr = fmt.Errorf("simulated restart failure")
	mp.mu.Unlock()

	// 业务类事件应被自愈网关/前置检测拦截
	businessEvents := []string{
		"vector.search",
		"vector.index",
		"vector.rebuild_index",
		"vector.generate_embedding",
		"vector.generate_embeddings",
		"rerank.rerank",
		"rag.search_all",
		"rag.rebuild_index",
		"rag.add_documents",
	}

	for _, event := range businessEvents {
		result := mgr.TriggerHook(event, []byte("{}"))
		var resp map[string]interface{}
		if err := json.Unmarshal(result, &resp); err != nil {
			t.Fatalf("event %s: failed to parse response: %v", event, err)
		}
		if resp["error"] != "component unavailable" {
			t.Errorf("event %s: business event should be blocked when recovery fails, got: %v", event, resp["error"])
		} else {
			t.Logf("PASS: %s blocked after failed recovery", event)
		}
	}
}
