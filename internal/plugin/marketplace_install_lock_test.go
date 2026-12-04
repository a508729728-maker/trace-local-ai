package plugin

import (
	"strings"
	"sync"
	"testing"

	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// newLockTestManager 构造用于锁行为测试的 Manager（不连商城，走零配置路径）
func newLockTestManager(t *testing.T) *Manager {
	t.Helper()
	logger := utils.NewLoggerWithDir(t.TempDir())
	t.Cleanup(logger.Close)
	return NewManager(t.TempDir(), logger)
}

// SEC-005：商城安装入口必须在任何落盘副作用前拒绝非法 pluginID（目录穿越）。
func TestInstallFromMarketplace_RejectsInvalidPluginID(t *testing.T) {
	m := newLockTestManager(t)

	for _, id := range []string{"", "../evil", "a/b", `a\b`, ".."} {
		err := m.InstallFromMarketplace("token", id, "full")
		if err == nil {
			t.Fatalf("pluginID %q: expected error, got nil", id)
		}
		if !strings.Contains(err.Error(), "插件 id") {
			t.Fatalf("pluginID %q: expected invalid-id error, got: %v", id, err)
		}
		if !pkgerrors.IsUserFacing(err) {
			t.Fatalf("pluginID %q: expected user-facing error, got: %v", id, err)
		}
	}
}

// BIZ-005：安装/升级在途时，卸载必须被同一把锁拒绝，避免并发删除正在被替换的插件目录。
func TestUninstallPlugin_RejectedWhileInstallInProgress(t *testing.T) {
	m := newLockTestManager(t)

	m.installMu.Lock()
	defer m.installMu.Unlock()

	err := m.UninstallPlugin("1", false)
	if err == nil || !strings.Contains(err.Error(), "正在安装") {
		t.Fatalf("expected busy error while install in progress, got: %v", err)
	}
	if !pkgerrors.IsUserFacing(err) {
		t.Fatalf("expected user-facing busy error, got: %v", err)
	}
}

// D-BIZ-001：安装并发锁——在途安装期间再次发起安装应立即被拒（TryLock 不排队），
// 且返回用户可读错误（NewUserFacing 标记，不被错误码翻译层覆盖为通用安装失败）。
func TestInstallFromMarketplace_ConcurrentLock(t *testing.T) {
	m := newLockTestManager(t)

	// 模拟已有安装在途：直接持锁
	m.installMu.Lock()

	err := m.InstallFromMarketplace("token", "1", "full")
	if err == nil {
		t.Fatal("expected error while another install is in progress, got nil")
	}
	if !strings.Contains(err.Error(), "正在安装") {
		t.Fatalf("expected user-readable busy error, got: %v", err)
	}
	if !pkgerrors.IsUserFacing(err) {
		t.Fatalf("expected user-facing error to bypass translation layer, got: %v", err)
	}

	// 锁释放后不再被锁拒绝：零配置 Manager 应返回"客户端未配置"业务错误而非锁错误
	m.installMu.Unlock()
	err = m.InstallFromMarketplace("token", "1", "full")
	if err == nil || !strings.Contains(err.Error(), "商城客户端未配置") {
		t.Fatalf("expected client-not-configured error after lock release, got: %v", err)
	}
}

// D-BIZ-001：并发竞争——多个 goroutine 同一瞬间发起安装，锁保证临界区互斥：
// 未拿到锁的调用全部立即失败并返回可读错误，不允许 panic 或未分类错误泄漏。
func TestInstallFromMarketplace_TryLockUnderConcurrency(t *testing.T) {
	m := newLockTestManager(t)

	const concurrency = 20
	var wg sync.WaitGroup
	errs := make([]error, concurrency)
	start := make(chan struct{})
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start // 同一瞬间齐发，最大化锁竞争
			errs[idx] = m.InstallFromMarketplace("token", "1", "full")
		}(i)
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		if err == nil {
			t.Fatalf("call %d unexpectedly succeeded on zero-config manager", i)
		}
		msg := err.Error()
		// 合法收场只有两种：锁在途拒绝、或抢到锁后的客户端未配置错误
		if !strings.Contains(msg, "正在安装") && !strings.Contains(msg, "商城客户端未配置") {
			t.Fatalf("call %d: unexpected error: %v", i, err)
		}
	}
}
