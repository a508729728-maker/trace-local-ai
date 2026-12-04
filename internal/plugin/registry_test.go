package plugin

import (
	"testing"
	"time"
)

// ==================== Registry.Unregister 孤儿进程清理回归测试（P1-8） ====================

// TestRegistry_Unregister_StopsLoadedPlugin 验证：非 Running 状态（StateLoaded）卸载时
// 同样调用幂等 Stop()，确保残留子进程/连接被清理，不留孤儿进程
func TestRegistry_Unregister_StopsLoadedPlugin(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mp := newMockPlugin("vector")
	if err := mgr.RegisterPlugin(mp); err != nil {
		t.Fatalf("RegisterPlugin failed: %v", err)
	}

	// 模拟插件已加载但未启动（StateLoaded），此时子进程/连接可能残留
	mgr.registry.SetState("vector", StateLoaded)

	if err := mgr.registry.Unregister("vector"); err != nil {
		t.Fatalf("Unregister failed: %v", err)
	}

	if mp.stopCalled != 1 {
		t.Errorf("expected Stop() called once for StateLoaded plugin, got %d", mp.stopCalled)
	}

	if _, ok := mgr.registry.Get("vector"); ok {
		t.Error("plugin should be removed from registry after Unregister")
	}
}

// TestRegistry_Unregister_StopsErrorPlugin 验证：StateError 插件卸载时同样清理
func TestRegistry_Unregister_StopsErrorPlugin(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mp := newMockPlugin("vector")
	if err := mgr.RegisterPlugin(mp); err != nil {
		t.Fatalf("RegisterPlugin failed: %v", err)
	}

	// 模拟插件启动失败进入 StateError（子进程可能残留）
	mgr.registry.SetState("vector", StateError)

	if err := mgr.registry.Unregister("vector"); err != nil {
		t.Fatalf("Unregister failed: %v", err)
	}

	if mp.stopCalled != 1 {
		t.Errorf("expected Stop() called once for StateError plugin, got %d", mp.stopCalled)
	}
}

// TestRegistry_Unregister_UnloadedPluginIdempotent 验证：StateUnloaded（从未启动）插件
// 卸载时 Stop() 幂等且不报错
func TestRegistry_Unregister_UnloadedPluginIdempotent(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mp := newMockPlugin("vector")
	if err := mgr.RegisterPlugin(mp); err != nil {
		t.Fatalf("RegisterPlugin failed: %v", err)
	}

	// 默认 StateUnloaded，直接卸载
	if err := mgr.registry.Unregister("vector"); err != nil {
		t.Fatalf("Unregister failed: %v", err)
	}

	if _, ok := mgr.registry.Get("vector"); ok {
		t.Error("plugin should be removed from registry after Unregister")
	}
}

// ==================== Registry.Unregister 死锁回归测试 ====================

// mockCallbackStopPlugin 模拟 AppPlugin 的 Stop 链路：Stop() 内部回调
// Registry.ResolveKey（AppPlugin.Stop → mgr.CloseAppPlugin → resolvePluginID → ResolveKey），
// 该链路会请求 r.mu.RLock()。若 Unregister 在持有写锁期间调用 Stop()，
// 同一 goroutine 持写锁再请求读锁将永久死锁（用户表现为卸载 App 型插件卡在「卸载中…」）。
type mockCallbackStopPlugin struct {
	mockPlugin
	registry *Registry
}

func (p *mockCallbackStopPlugin) Stop() error {
	p.mu.Lock()
	p.stopCalled++
	p.mu.Unlock()
	// 复现真实 AppPlugin.Stop 链路：Stop 内查询注册表（需 RLock）
	_ = p.registry.ResolveKey(p.id)
	return nil
}

// TestRegistry_Unregister_NoDeadlockWhenStopQueriesRegistry 验证：
// Stop() 内回调 ResolveKey 时 Unregister 必须限时完成，不得死锁
func TestRegistry_Unregister_NoDeadlockWhenStopQueriesRegistry(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mp := &mockCallbackStopPlugin{mockPlugin: *newMockPlugin("clipboard"), registry: mgr.registry}
	if err := mgr.RegisterPlugin(mp); err != nil {
		t.Fatalf("RegisterPlugin failed: %v", err)
	}
	mgr.registry.SetState("clipboard", StateRunning)

	done := make(chan error, 1)
	go func() {
		done <- mgr.registry.Unregister("clipboard")
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Unregister failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Unregister deadlocked: Stop() queries registry (ResolveKey) but Unregister held the write lock — fix regressed")
	}

	if _, ok := mgr.registry.Get("clipboard"); ok {
		t.Error("plugin should be removed from registry after Unregister")
	}
	if mp.stopCalled != 1 {
		t.Errorf("expected Stop() called once, got %d", mp.stopCalled)
	}
}
