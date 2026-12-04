package plugin

import (
	"context"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/config"
)

// ==================== 用户手动停止（Manual Stop）状态机门禁测试 ====================
// 规格（v0.9.57 状态机重构，2026-11-11 日志实证手动停止被 HookRecovery 反复拉起）：
//   1. 『用户主动停止』与『异常崩溃』完全独立：手动停止落 StateStopped；
//   2. 前端「停止」→ StopPluginByUser 置位 UserManualStopped 标记；
//   3. Patrol / HookRecovery / 熔断自愈 / 崩溃自愈在自动拉起前强制检查标记，
//      标记为 true 一律静默，绝不自动重试/重连/拉起；
//   4. 仅用户再次点「启动」（StartPluginByUser/EnablePlugin）清除标记。

// ---------- 1. 停止落 StateStopped 独立状态 + 置位标记 ----------

func TestManualStop_UserStopFallsToStoppedState(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerTestPlugin(t, mgr, "ms-state")
	assertState(t, mgr, "ms-state", StateRunning)

	if err := mgr.StopPluginByUser("ms-state"); err != nil {
		t.Fatalf("StopPluginByUser: %v", err)
	}
	assertState(t, mgr, "ms-state", StateStopped)
	if !mgr.IsUserManualStopped("ms-state") {
		t.Fatal("UserManualStopped flag must be set after StopPluginByUser")
	}

	// 幂等：重复停止保持 StateStopped + 标记
	if err := mgr.StopPluginByUser("ms-state"); err != nil {
		t.Fatalf("idempotent StopPluginByUser: %v", err)
	}
	assertState(t, mgr, "ms-state", StateStopped)
	if !mgr.IsUserManualStopped("ms-state") {
		t.Fatal("manual flag must persist across idempotent stop")
	}
}

// ---------- 2. 门禁核心：手动停止后所有自动拉起路径一律静默 ----------

func TestManualStop_NoAutoRestartAfterUserStop(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	const id = "ms-silence"
	_ = registerTestPlugin(t, mgr, id)
	mgr.GetHookManager().RegisterHook(id+".get_status",
		func(_ context.Context, _ []byte) ([]byte, error) {
			return []byte(`{"ok":true}`), nil
		}, 0, id)
	if err := mgr.StopPluginByUser(id); err != nil {
		t.Fatalf("StopPluginByUser: %v", err)
	}

	// (a) HookRecovery 网关：needsHookRecovery 必须为 false
	if mgr.needsHookRecovery(id) {
		t.Fatal("needsHookRecovery must be false for user-stopped plugin")
	}
	// 任意 hook 触发（含管理事件轮询）不得改变状态（若网关触发拉起会翻成 running）
	mgr.TriggerHook(id+".get_status", []byte(`{}`))
	assertState(t, mgr, id, StateStopped)

	// (b) Patrol 巡逻兵：跑一个完整巡检周期，StateStopped 必须被跳过
	mgr.runPatrolCycle()
	assertState(t, mgr, id, StateStopped)

	// (c) 熔断/巡逻自愈入口：tryHandlePluginFailure 静默
	mgr.tryHandlePluginFailure(id)
	assertState(t, mgr, id, StateStopped)

	// (d) 崩溃自愈入口：handlePluginCrashExit 静默
	mgr.handlePluginCrashExit(id, 2)
	assertState(t, mgr, id, StateStopped)
}

// ---------- 3. 标记位独立有效：loaded 态 + 标记 → 静默（防状态/标记漂移） ----------

func TestManualStop_FlagAloneSilencesRecovery(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	const id = "ms-flag"
	_ = registerTestPlugin(t, mgr, id)
	mgr.StopLoadedPlugin(id) // 内部管道路径：loaded 态（不置标记）

	// 直接置位标记（模拟状态与标记短暂不一致的窗口），标记必须独立生效
	mgr.setUserManualStopped(id, true)
	if mgr.needsHookRecovery(id) {
		t.Fatal("needsHookRecovery must check UserManualStopped flag even in loaded state")
	}
	if !mgr.IsUserManualStopped(id) {
		t.Fatal("flag should be set")
	}
	mgr.setUserManualStopped(id, false)
	// 清除标记后 loaded 仍不可自愈：loaded 无法区分「安装后待启用」与「用户要求运行」，
	// 自动拉起只允许从明确故障态（error / 心跳过期）恢复（人机分离约束）。
	if mgr.needsHookRecovery(id) {
		t.Fatal("loaded state must not be auto-recovered: explicit user start required")
	}
}

// ---------- 4. 用户启动清标记：StartPluginByUser → running + 标记清除 ----------

func TestManualStop_StartByUserClearsFlag(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	const id = "ms-start"
	_ = registerTestPlugin(t, mgr, id)
	if err := mgr.StopPluginByUser(id); err != nil {
		t.Fatalf("StopPluginByUser: %v", err)
	}

	if err := mgr.StartPluginByUser(id); err != nil {
		t.Fatalf("StartPluginByUser: %v", err)
	}
	assertState(t, mgr, id, StateRunning)
	if mgr.IsUserManualStopped(id) {
		t.Fatal("manual flag must be cleared by StartPluginByUser (user start is the only clear path)")
	}
}

// ---------- 5. 管道语义保真：loaded 前态走 StopPluginByUser 不误标 ----------

func TestManualStop_LoadedPreStateNotMarked(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	const id = "ms-loaded"
	_ = registerTestPlugin(t, mgr, id)
	mgr.StopLoadedPlugin(id) // loaded（安装后待启用）
	assertState(t, mgr, id, StateLoaded)

	// restartPlugin/autoRecover 管道会触达此处：不得把 loaded 误标成手动停止
	if err := mgr.StopPluginByUser(id); err != nil {
		t.Fatalf("StopPluginByUser on loaded: %v", err)
	}
	assertState(t, mgr, id, StateLoaded)
	if mgr.IsUserManualStopped(id) {
		t.Fatal("loaded pre-state must NOT set manual flag (install-and-wait design relies on auto-pull)")
	}
}

// ---------- 6. EnablePlugin 清标记（用户启用 = 启动意图） ----------

func TestManualStop_EnablePluginClearsFlag(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	const id = "ms-enable"
	_ = registerTestPlugin(t, mgr, id)
	if err := mgr.StopPluginByUser(id); err != nil {
		t.Fatalf("StopPluginByUser: %v", err)
	}

	if err := mgr.EnablePlugin(id); err != nil {
		t.Fatalf("EnablePlugin: %v", err)
	}
	assertState(t, mgr, id, StateRunning)
	if mgr.IsUserManualStopped(id) {
		t.Fatal("EnablePlugin must clear manual flag (stale flag would silence future crash self-heal)")
	}
}

// ---------- 7. 持久化往返（#1 整改）：手动停止跨重启保持 ----------

// setupManualStopPersistence 测试环境装配：给 configManager 注入基于临时目录的 appConfigMgr
// （AppConfigManager 不自动创建 dataDir，须用已存在的目录）
func setupManualStopPersistence(t *testing.T, mgr *Manager) {
	t.Helper()
	appMgr := config.NewAppConfigManager(t.TempDir(), mgr.logger)
	if err := appMgr.Load(); err != nil {
		t.Fatalf("Load app config: %v", err)
	}
	mgr.configManager.SetAppConfigManager(appMgr)
}

// TestManualStop_PersistRoundTrip 手动停止/手动启动必须同步写持久层（用户意图通道）。
func TestManualStop_PersistRoundTrip(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()
	setupManualStopPersistence(t, mgr)

	const id = "ms-persist"
	_ = registerTestPlugin(t, mgr, id)

	// 手动停止 → 持久化标记 true
	if err := mgr.StopPluginByUser(id); err != nil {
		t.Fatalf("StopPluginByUser: %v", err)
	}
	if flag := mgr.configManager.GetPluginManualStop(id); flag == nil || !*flag {
		t.Fatal("persisted manual stop flag must be true after StopPluginByUser")
	}

	// 用户手动启动 → 持久化标记 false
	if err := mgr.StartPluginByUser(id); err != nil {
		t.Fatalf("StartPluginByUser: %v", err)
	}
	if flag := mgr.configManager.GetPluginManualStop(id); flag == nil || *flag {
		t.Fatal("persisted manual stop flag must be false after StartPluginByUser")
	}
}

// TestManualStop_RestorePersistedBlocksStartup 启动回灌：持久层标记 true 时
// 阻止自动拉起并灌回内存标记（四条自愈路径的既有内存检查直接生效）。
func TestManualStop_RestorePersistedBlocksStartup(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()
	setupManualStopPersistence(t, mgr)

	const id = "ms-restore"
	_ = registerTestPlugin(t, mgr, id)

	// 模拟上次会话用户手动停止（直接写持久层，内部已落盘）
	if err := mgr.configManager.SetPluginManualStop(id, true); err != nil {
		t.Fatalf("persist manual stop: %v", err)
	}

	if !mgr.restorePersistedManualStop(id) {
		t.Fatal("restorePersistedManualStop must return true for persisted flag")
	}
	if !mgr.IsUserManualStopped(id) {
		t.Fatal("in-memory manual flag must be restored for self-heal paths")
	}

	// 未设置/已清除标记 → 正常自动拉起路径
	if err := mgr.configManager.SetPluginManualStop(id, false); err != nil {
		t.Fatalf("persist manual stop clear: %v", err)
	}
	if mgr.restorePersistedManualStop(id) {
		t.Fatal("restore must return false when flag is unset/false")
	}
}
