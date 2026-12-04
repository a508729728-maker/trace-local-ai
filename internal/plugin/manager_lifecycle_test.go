package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// ==================== 插件状态机迁移矩阵专项测试（§6.1：插件状态机） ====================
// 状态集合：StateUnloaded → StateLoaded → StateRunning / StateError
// 覆盖：LoadPlugin / StartLoadedPlugin / StopLoadedPlugin / UnloadPlugin /
//       EnablePlugin / DisablePlugin 的合法迁移、幂等、自动 reload、回退与 panic 保护

// panicMockPlugin 在指定生命周期阶段 panic 的测试替身（验证 recover 保护）
type panicMockPlugin struct {
	mockPlugin
	panicAt string // "init" | "start" | "stop"
}

func newPanicMockPlugin(id, panicAt string) *panicMockPlugin {
	return &panicMockPlugin{mockPlugin: *newMockPlugin(id), panicAt: panicAt}
}

func (p *panicMockPlugin) Init(ctx *PluginContext, cfg map[string]interface{}) error {
	if p.panicAt == "init" {
		panic("boom-init")
	}
	return p.mockPlugin.Init(ctx, cfg)
}

func (p *panicMockPlugin) Start() error {
	if p.panicAt == "start" {
		panic("boom-start")
	}
	return p.mockPlugin.Start()
}

func (p *panicMockPlugin) Stop() error {
	if p.panicAt == "stop" {
		panic("boom-stop")
	}
	return p.mockPlugin.Stop()
}

// stateOf 获取插件当前状态（测试辅助）
func stateOf(t *testing.T, mgr *Manager, pluginID string) PluginState {
	t.Helper()
	entry, err := mgr.GetPlugin(pluginID)
	if err != nil {
		t.Fatalf("plugin %s not found in registry: %v", pluginID, err)
	}
	return entry.State
}

// assertState 断言插件状态并给出可读错误信息
func assertState(t *testing.T, mgr *Manager, pluginID string, want PluginState) {
	t.Helper()
	got := stateOf(t, mgr, pluginID)
	if got != want {
		t.Errorf("plugin %s state = %s, want %s", pluginID, got.String(), want.String())
	}
}

// ---------- 主干：完整生命周期 Unloaded→Loaded→Running→Loaded→Unloaded ----------

func TestStateMachine_HappyPathTransitions(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "sm-happy")
	assertState(t, mgr, "sm-happy", StateRunning)

	// Running → Loaded（停止）
	if err := mgr.StopLoadedPlugin("sm-happy"); err != nil {
		t.Fatalf("StopLoadedPlugin: %v", err)
	}
	assertState(t, mgr, "sm-happy", StateLoaded)

	// Loaded → Unloaded（卸载）
	if err := mgr.UnloadPlugin("sm-happy"); err != nil {
		t.Fatalf("UnloadPlugin: %v", err)
	}
	assertState(t, mgr, "sm-happy", StateUnloaded)

	// Unloaded → Loaded → Running（重新加载启动）
	if err := mgr.LoadPlugin("sm-happy"); err != nil {
		t.Fatalf("LoadPlugin: %v", err)
	}
	assertState(t, mgr, "sm-happy", StateLoaded)
	if err := mgr.StartLoadedPlugin("sm-happy"); err != nil {
		t.Fatalf("StartLoadedPlugin: %v", err)
	}
	assertState(t, mgr, "sm-happy", StateRunning)
}

// ---------- Unload 语义：hooks 注销 ----------

func TestStateMachine_UnloadFromRunning_UnregistersHooks(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "sm-unload-hook")
	mgr.GetHookManager().RegisterHook("sm-unload-hook.action",
		func(_ context.Context, _ []byte) ([]byte, error) {
			return []byte(`{"ok":true}`), nil
		}, 0, "sm-unload-hook")

	// 卸载前 hook 可用
	result := mgr.GetHookManager().TriggerHook("sm-unload-hook.action", nil)
	if strings.Contains(string(result), "hook not found") {
		t.Fatalf("hook should be registered before unload, got: %s", string(result))
	}

	// Running 直接卸载 → Unloaded + hooks 注销
	if err := mgr.UnloadPlugin("sm-unload-hook"); err != nil {
		t.Fatalf("UnloadPlugin: %v", err)
	}
	assertState(t, mgr, "sm-unload-hook", StateUnloaded)

	result = mgr.GetHookManager().TriggerHook("sm-unload-hook.action", nil)
	// 卸载后 hooks 已注销且事件被移出白名单，hook 必须不可用。错误文案因内部校验
	// 顺序而异（"hook not found" 或 "hook event not in whitelist"），故断言语义化结果：
	// 不得再返回成功响应。
	if strings.Contains(string(result), `"ok":true`) {
		t.Errorf("hooks should be unregistered after unload, hook still callable: %s", string(result))
	}
}

// ---------- 失败迁移：Init/Start 失败 → Error ----------

func TestStateMachine_LoadInitFailure_GoesError(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mp := newMockPlugin("sm-init-fail")
	if err := mgr.RegisterPlugin(mp); err != nil {
		t.Fatalf("RegisterPlugin: %v", err)
	}
	mp.initErr = fmt.Errorf("simulated init failure")

	if err := mgr.LoadPlugin("sm-init-fail"); err == nil {
		t.Fatal("expected LoadPlugin to fail on init error")
	}
	assertState(t, mgr, "sm-init-fail", StateError)
}

func TestStateMachine_StartFailure_GoesError(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mp := newMockPlugin("sm-start-fail")
	if err := mgr.RegisterPlugin(mp); err != nil {
		t.Fatalf("RegisterPlugin: %v", err)
	}
	mp.startErr = fmt.Errorf("simulated start failure")

	if err := mgr.LoadPlugin("sm-start-fail"); err != nil {
		t.Fatalf("LoadPlugin: %v", err)
	}
	if err := mgr.StartLoadedPlugin("sm-start-fail"); err == nil {
		t.Fatal("expected StartLoadedPlugin to fail on start error")
	}
	assertState(t, mgr, "sm-start-fail", StateError)
}

// ---------- 自动 reload：Error / Unloaded 状态可直接 Start ----------

func TestStateMachine_StartFromError_AutoReloads(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mp := registerTestPlugin(t, mgr, "sm-from-error")
	mp.startErr = fmt.Errorf("fail once")

	// 制造 Error 态
	if err := mgr.StartLoadedPlugin("sm-from-error"); err == nil {
		// 已在 Running，先卸载再用 startErr 重新进入 Error 态
		mgr.UnloadPlugin("sm-from-error")
		if err := mgr.StartLoadedPlugin("sm-from-error"); err == nil {
			t.Fatal("expected start failure to enter Error state")
		}
	}
	assertState(t, mgr, "sm-from-error", StateError)

	// 清障后直接 Start：应自动 reload（Error → Loaded → Running）
	mp.startErr = nil
	if err := mgr.StartLoadedPlugin("sm-from-error"); err != nil {
		t.Fatalf("StartLoadedPlugin from Error state should auto-reload: %v", err)
	}
	assertState(t, mgr, "sm-from-error", StateRunning)
}

func TestStateMachine_StartFromUnloaded_AutoReloads(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "sm-from-unloaded")
	if err := mgr.UnloadPlugin("sm-from-unloaded"); err != nil {
		t.Fatalf("UnloadPlugin: %v", err)
	}
	assertState(t, mgr, "sm-from-unloaded", StateUnloaded)

	// Unloaded 态直接 Start：应自动 reload
	if err := mgr.StartLoadedPlugin("sm-from-unloaded"); err != nil {
		t.Fatalf("StartLoadedPlugin from Unloaded state should auto-reload: %v", err)
	}
	assertState(t, mgr, "sm-from-unloaded", StateRunning)
}

// ---------- 幂等性：重复 Load / Start 不产生副作用 ----------

func TestStateMachine_LoadIdempotent_WhenLoadedOrRunning(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mp := registerTestPlugin(t, mgr, "sm-idem")
	assertState(t, mgr, "sm-idem", StateRunning)

	// Running 态重复 Load：幂等返回 nil
	if err := mgr.LoadPlugin("sm-idem"); err != nil {
		t.Fatalf("LoadPlugin on Running should be idempotent: %v", err)
	}
	assertState(t, mgr, "sm-idem", StateRunning)

	// 停止后 Loaded 态重复 Load：幂等返回 nil
	if err := mgr.StopLoadedPlugin("sm-idem"); err != nil {
		t.Fatalf("StopLoadedPlugin: %v", err)
	}
	if err := mgr.LoadPlugin("sm-idem"); err != nil {
		t.Fatalf("LoadPlugin on Loaded should be idempotent: %v", err)
	}
	assertState(t, mgr, "sm-idem", StateLoaded)

	// Start 不应被重复调用（幂等 Load 不触发重新 Init/Start）
	mp.mu.Lock()
	calls := mp.startCalled
	mp.mu.Unlock()
	if calls != 1 {
		t.Errorf("expected startCalled=1 after idempotent loads, got %d", calls)
	}
}

func TestStateMachine_StartIdempotent_WhenRunning(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mp := registerTestPlugin(t, mgr, "sm-start-idem")
	assertState(t, mgr, "sm-start-idem", StateRunning)

	if err := mgr.StartLoadedPlugin("sm-start-idem"); err != nil {
		t.Fatalf("StartLoadedPlugin on Running should be idempotent: %v", err)
	}
	assertState(t, mgr, "sm-start-idem", StateRunning)

	mp.mu.Lock()
	calls := mp.startCalled
	mp.mu.Unlock()
	if calls != 1 {
		t.Errorf("expected startCalled=1 (no double start), got %d", calls)
	}
}

// ---------- 非法迁移：状态前置校验 ----------

func TestStateMachine_StopFromLoaded_Idempotent(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "sm-stop-loaded")
	if err := mgr.StopLoadedPlugin("sm-stop-loaded"); err != nil {
		t.Fatalf("precondition: StopLoadedPlugin on Running should succeed: %v", err)
	}
	assertState(t, mgr, "sm-stop-loaded", StateLoaded)

	// Loaded（非 Running）再 Stop 应幂等成功（未运行视为已停止，直接成功）
	if err := mgr.StopLoadedPlugin("sm-stop-loaded"); err != nil {
		t.Fatalf("expected StopLoadedPlugin on Loaded state to be idempotent success: %v", err)
	}
	assertState(t, mgr, "sm-stop-loaded", StateLoaded) // 状态不变
}

func TestStateMachine_UnknownPluginID_Fails(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	if err := mgr.LoadPlugin("no-such-plugin"); err == nil {
		t.Error("LoadPlugin should fail for unknown plugin")
	}
	if err := mgr.StartLoadedPlugin("no-such-plugin"); err == nil {
		t.Error("StartLoadedPlugin should fail for unknown plugin")
	}
	if err := mgr.StopLoadedPlugin("no-such-plugin"); err == nil {
		t.Error("StopLoadedPlugin should fail for unknown plugin")
	}
	if err := mgr.UnloadPlugin("no-such-plugin"); err == nil {
		t.Error("UnloadPlugin should fail for unknown plugin")
	}
	if err := mgr.EnablePlugin("no-such-plugin"); err == nil {
		t.Error("EnablePlugin should fail for unknown plugin")
	}
	if err := mgr.DisablePlugin("no-such-plugin"); err == nil {
		t.Error("DisablePlugin should fail for unknown plugin")
	}
}

// ---------- 手动启用/禁用全周期 ----------

func TestStateMachine_EnableDisable_FullCycle(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "sm-cycle")
	// 禁用：Stop（不卸载）+ Enabled=false；生命周期落 stopped（插件生命周期规范 §4）
	if err := mgr.DisablePlugin("sm-cycle"); err != nil {
		t.Fatalf("DisablePlugin: %v", err)
	}
	assertState(t, mgr, "sm-cycle", StateStopped)
	entry, _ := mgr.GetPlugin("sm-cycle")
	if entry.Info.Enabled {
		t.Error("expected Enabled=false after DisablePlugin")
	}

	// 再启用：Load + Start + 清零重启计数
	if err := mgr.EnablePlugin("sm-cycle"); err != nil {
		t.Fatalf("EnablePlugin: %v", err)
	}
	assertState(t, mgr, "sm-cycle", StateRunning)
	entry, _ = mgr.GetPlugin("sm-cycle")
	if !entry.Info.Enabled {
		t.Error("expected Enabled=true after EnablePlugin")
	}
}

func TestStateMachine_EnablePlugin_InitFailure_KeepsDisabled(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mp := newMockPlugin("sm-enable-fail")
	if err := mgr.RegisterPlugin(mp); err != nil {
		t.Fatalf("RegisterPlugin: %v", err)
	}
	mp.initErr = fmt.Errorf("simulated init failure")

	if err := mgr.EnablePlugin("sm-enable-fail"); err == nil {
		t.Fatal("expected EnablePlugin to fail on init error")
	}
	entry, _ := mgr.GetPlugin("sm-enable-fail")
	if entry.Info.Enabled {
		t.Error("expected Enabled=false rollback after failed EnablePlugin")
	}
	assertState(t, mgr, "sm-enable-fail", StateError)
}

func TestStateMachine_EnablePlugin_ResetsRestartCount(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "sm-reset-count")
	mgr.StopLoadedPlugin("sm-reset-count")

	// 预置残留重启计数（模拟之前故障巡检遗留）
	mgr.restartMu.Lock()
	mgr.restartCount["sm-reset-count"] = 2
	mgr.restartMu.Unlock()

	// P2-3：用户手动启用成功 → 计数清零，避免残留旧计数导致后续误熔断
	if err := mgr.EnablePlugin("sm-reset-count"); err != nil {
		t.Fatalf("EnablePlugin: %v", err)
	}

	mgr.restartMu.RLock()
	count := mgr.restartCount["sm-reset-count"]
	mgr.restartMu.RUnlock()
	if count != 0 {
		t.Errorf("P2-3: expected restartCount reset to 0 after manual enable, got %d", count)
	}
}

// ---------- Unload 语义：Stop 报错仍卸载 / panic 保护 ----------

func TestStateMachine_UnloadStopError_StillUnloads(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mp := registerTestPlugin(t, mgr, "sm-unload-err")
	mp.stopErr = fmt.Errorf("simulated stop failure")

	// Stop 返回 error（非 panic）：UnloadPlugin 记录日志但状态仍应设为 Unloaded
	if err := mgr.UnloadPlugin("sm-unload-err"); err != nil {
		t.Fatalf("UnloadPlugin should not fail on stop error: %v", err)
	}
	assertState(t, mgr, "sm-unload-err", StateUnloaded)
}

func TestStateMachine_PanicProtection_Init(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	pp := newPanicMockPlugin("sm-panic-init", "init")
	if err := mgr.RegisterPlugin(pp); err != nil {
		t.Fatalf("RegisterPlugin: %v", err)
	}

	// Init panic → recover → 返回错误 + StateError，主程序不崩
	if err := mgr.LoadPlugin("sm-panic-init"); err == nil {
		t.Fatal("expected LoadPlugin to return error on init panic")
	}
	assertState(t, mgr, "sm-panic-init", StateError)
}

func TestStateMachine_PanicProtection_Start(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	pp := newPanicMockPlugin("sm-panic-start", "start")
	if err := mgr.RegisterPlugin(pp); err != nil {
		t.Fatalf("RegisterPlugin: %v", err)
	}
	if err := mgr.LoadPlugin("sm-panic-start"); err != nil {
		t.Fatalf("LoadPlugin: %v", err)
	}

	// Start panic → recover → 返回错误 + StateError
	if err := mgr.StartLoadedPlugin("sm-panic-start"); err == nil {
		t.Fatal("expected StartLoadedPlugin to return error on start panic")
	}
	assertState(t, mgr, "sm-panic-start", StateError)
}

func TestStateMachine_PanicProtection_StopAndUnload(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	// Stop panic（StopLoadedPlugin 路径）
	pp := newPanicMockPlugin("sm-panic-stop", "stop")
	if err := mgr.RegisterPlugin(pp); err != nil {
		t.Fatalf("RegisterPlugin: %v", err)
	}
	if err := mgr.LoadPlugin("sm-panic-stop"); err != nil {
		t.Fatalf("LoadPlugin: %v", err)
	}
	if err := mgr.StartLoadedPlugin("sm-panic-stop"); err != nil {
		t.Fatalf("StartLoadedPlugin: %v", err)
	}
	if err := mgr.StopLoadedPlugin("sm-panic-stop"); err == nil {
		t.Fatal("expected StopLoadedPlugin to return error on stop panic")
	}
	assertState(t, mgr, "sm-panic-stop", StateError)

	// Stop panic（UnloadPlugin 路径）：recover → StateError
	pp2 := newPanicMockPlugin("sm-panic-unload", "stop")
	if err := mgr.RegisterPlugin(pp2); err != nil {
		t.Fatalf("RegisterPlugin: %v", err)
	}
	if err := mgr.LoadPlugin("sm-panic-unload"); err != nil {
		t.Fatalf("LoadPlugin: %v", err)
	}
	if err := mgr.UnloadPlugin("sm-panic-unload"); err == nil {
		t.Fatal("expected UnloadPlugin to return error on stop panic")
	}
	assertState(t, mgr, "sm-panic-unload", StateError)
}

// ---------- 状态迁移与降级联动：Error 态触发钩子先自愈再拦截 ----------

// Error 态触发钩子的新语义：自愈网关先后台重启插件（见 manager_hook_recovery.go），
// 就绪后本次调用继续正常流程；仅恢复失败才返回拒绝响应，且文案区分「恢复失败」。
func TestStateMachine_ErrorState_AutoRecoverBeforeHook(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mp := registerTestPlugin(t, mgr, "sm-err-block")
	mgr.registry.SetState("sm-err-block", StateError)

	// 恢复成功：调用穿透到 hook 层（hook 未注册 → hook not found），
	// 不再被状态错误拦截为 component unavailable，且状态机回归 Running
	result := mgr.TriggerHook("sm-err-block.search", []byte(`{}`))
	var resp map[string]interface{}
	if err := json.Unmarshal(result, &resp); err != nil {
		t.Fatalf("response should be valid JSON: %s", string(result))
	}
	if resp["error"] == "component unavailable" {
		t.Errorf("error state should auto-recover instead of rejecting, got: %v", resp)
	}
	assertState(t, mgr, "sm-err-block", StateRunning)

	// 恢复失败（Start 持续报错）：才返回拒绝响应，文案说明已尝试自动恢复
	mp.mu.Lock()
	mp.startErr = fmt.Errorf("simulated start failure")
	mp.mu.Unlock()
	mgr.registry.SetState("sm-err-block", StateError)
	delete(mgr.hookRecoveryStates, "sm-err-block") // 重置限流，允许立即再次恢复

	result = mgr.TriggerHook("sm-err-block.search", []byte(`{}`))
	if err := json.Unmarshal(result, &resp); err != nil {
		t.Fatalf("response should be valid JSON: %s", string(result))
	}
	if resp["error"] != "component unavailable" {
		t.Errorf("expected degraded response when recovery fails, got: %v", resp["error"])
	}
	if msg, _ := resp["message"].(string); !strings.Contains(msg, "自动恢复") {
		t.Errorf("message should explain auto-recovery was attempted, got: %s", msg)
	}
}
