package plugin

import (
	"sync"
	"testing"
)

// ==================== CONC-001 调用方封口回归测试 ====================
//
// 背景：Registry.Get 返回共享 *PluginEntry，25+ 处调用方直接读写 entry.State / entry.Ctx，
// 与 SetStateWithReason / SetConfig 的写锁形成无锁竞争。
// P1 起状态与上下文一律走 StateOf / CtxOf / SetCtx / TakeCtx 的加锁访问。

func TestRegistry_StateOf(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	if err := mgr.RegisterPlugin(newMockPlugin("vector")); err != nil {
		t.Fatalf("RegisterPlugin failed: %v", err)
	}

	// 未注册 / 未知 ID 一律返回 unloaded，不 panic
	if got := mgr.registry.StateOf("not-exist"); got != StateUnloaded {
		t.Fatalf("unknown StateOf = %s, want unloaded", got)
	}
	if got := mgr.registry.StateOf("vector"); got != StateUnloaded {
		t.Fatalf("initial StateOf = %s, want unloaded", got)
	}

	mgr.registry.SetState("vector", StateRunning)
	if got := mgr.registry.StateOf("vector"); got != StateRunning {
		t.Fatalf("StateOf = %s, want running", got)
	}

	// 停止态独立语义仍生效（v0.9.57）
	mgr.registry.SetState("vector", StateStopped)
	if got := mgr.registry.StateOf("vector"); got != StateStopped {
		t.Fatalf("StateOf after stop = %s, want stopped", got)
	}
}

func TestRegistry_TakeCtx(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	if err := mgr.RegisterPlugin(newMockPlugin("vector")); err != nil {
		t.Fatalf("RegisterPlugin failed: %v", err)
	}

	if got := mgr.registry.TakeCtx("vector"); got != nil {
		t.Fatalf("TakeCtx on empty = %v, want nil", got)
	}

	ctx := &PluginContext{pluginID: "vector"}
	if !mgr.registry.SetCtx("vector", ctx) {
		t.Fatal("SetCtx should succeed for registered plugin")
	}
	if got := mgr.registry.CtxOf("vector"); got != ctx {
		t.Fatal("CtxOf should return the stored context")
	}

	taken := mgr.registry.TakeCtx("vector")
	if taken != ctx {
		t.Fatal("TakeCtx should return the stored context")
	}
	if got := mgr.registry.CtxOf("vector"); got != nil {
		t.Fatalf("CtxOf after take = %v, want nil", got)
	}
	if again := mgr.registry.TakeCtx("vector"); again != nil {
		t.Fatal("second TakeCtx should be nil (幂等)")
	}

	// 未注册插件写入返回 false，不 panic
	if mgr.registry.SetCtx("not-exist", ctx) {
		t.Fatal("SetCtx on unknown plugin should return false")
	}
}

// TestRegistry_StateAndCtx_Concurrent -race 门禁用例：
// 写侧模拟 SetState / SetCtx / TakeCtx，读侧模拟 StateOf / CtxOf / ListAll，
// 覆盖迁移前「Get 返回共享指针后被无锁读写」的竞争窗口。
func TestRegistry_StateAndCtx_Concurrent(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	if err := mgr.RegisterPlugin(newMockPlugin("vector")); err != nil {
		t.Fatalf("RegisterPlugin failed: %v", err)
	}
	ctxA := &PluginContext{pluginID: "vector"}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				_ = mgr.registry.StateOf("vector")
				_ = mgr.registry.CtxOf("vector")
				_ = mgr.registry.ListAll()
				_ = mgr.registry.ListAllDTO()
			}
		}()
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			states := []PluginState{StateLoaded, StateRunning, StateStopped, StateError}
			for j := 0; j < 200; j++ {
				mgr.registry.SetState("vector", states[(n+j)%len(states)])
				if j%2 == 0 {
					mgr.registry.SetCtx("vector", ctxA)
				} else {
					mgr.registry.TakeCtx("vector")
				}
			}
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 200; j++ {
			mgr.registry.SetConfig("vector", map[string]interface{}{"n": j})
			_ = mgr.registry.CtxOf("vector")
		}
	}()
	wg.Wait()
}
