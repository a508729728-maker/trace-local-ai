package file_source

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ==================== 三处一致（Pebble / FTS5 / 向量索引）端到端编排测试 ====================
//
// 生产装配链路（internal/kernel/background.go bootPluginManager + internal/kernel/init.go initServices）：
//
//	MetadataWriter.WriteFile/DeleteFile
//	  → indexRepo(Pebble) 落盘 / 墓碑
//	  → searchRepo.InvalidateFileCount（计数缓存失效）
//	  → onCacheInvalidate（init.go：watcherService.SetCacheInvalidateHook(searchService.InvalidateSearchCacheByPath)）
//	  → afterWriteFn / afterDeleteFn（background.go L106-165 编排：
//	      FTS5 增量先行 → Manager.HasHooks 门控（P3-1 薄转发）→ 0B 跳过 →
//	      <1MB 读内容 → TriggerHook(vector.sync / vector.sync_delete)）
//
// 本文件在 file_source 层复刻 background.go 的编排约定，并接入真实 plugin.Manager
//（注册 mock vector 插件使其进入 StateRunning，再经 RegisterHook 注入伪响应），
// 验证以下回归契约：
//  1. 五步顺序：Pebble → 计数失效 → 定向失效 → FTS → 向量
//  2. 向量 hook 收到 path+content（<1MB）；≥1MB 仅传路径（P1-5 防内存放大）
//  3. 0B 文件 MetadataWriter 层直接跳过；编排层双保险不触发向量
//  4. 删除走 vector.sync_delete，且不误触 vector.sync
//  5. 插件不可用时（无 hook / 未启动）编排静默降级，不向 MetadataWriter 传播错误

// syncCall vector.sync / vector.sync_delete 收到的请求参数
type syncCall struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// fakeVectorPlugin 实现 plugin.Plugin 接口的最小测试桩
// 经 RegisterPlugin → LoadPlugin → StartLoadedPlugin 进入 StateRunning，
// 使 Manager.TriggerHook 的前置存活检测（isPluginQuickAlive）放行。
type fakeVectorPlugin struct{}

func (f *fakeVectorPlugin) ID() string            { return "vector" }
func (f *fakeVectorPlugin) Name() string          { return "Vector(测试桩)" }
func (f *fakeVectorPlugin) Version() string       { return "0.0.0-test" }
func (f *fakeVectorPlugin) Description() string   { return "三处一致端到端测试桩" }
func (f *fakeVectorPlugin) Author() string        { return "test" }
func (f *fakeVectorPlugin) Category() string      { return "test" }
func (f *fakeVectorPlugin) Dependencies() []string { return nil }
func (f *fakeVectorPlugin) Init(_ *plugin.PluginContext, _ map[string]interface{}) error { return nil }
func (f *fakeVectorPlugin) Start() error         { return nil }
func (f *fakeVectorPlugin) Stop() error          { return nil }
func (f *fakeVectorPlugin) RegisterHooks(_ *plugin.HookManager) {}

// eventTrackingStore 包装 mockIndexStore，记录 Pebble 侧事件顺序
type eventTrackingStore struct {
	inner  *mockIndexStore
	events *[]string
}

func (e *eventTrackingStore) Set(record *model.FileIndexRecord) error {
	*e.events = append(*e.events, "pebble:set")
	return e.inner.Set(record)
}

func (e *eventTrackingStore) Delete(path string) error { return e.inner.Delete(path) }

func (e *eventTrackingStore) MarkDeleted(path string) error {
	*e.events = append(*e.events, "pebble:tombstone")
	return e.inner.MarkDeleted(path)
}

// eventTrackingCache 包装 mockSearchCache，记录计数失效事件顺序
type eventTrackingCache struct {
	inner  *mockSearchCache
	events *[]string
}

func (e *eventTrackingCache) InvalidateFileCount() {
	*e.events = append(*e.events, "filecount:invalidate")
	e.inner.InvalidateFileCount()
}

// syncTestHarness 三处一致端到端测试装配体
type syncTestHarness struct {
	logger       *utils.Logger
	mgr          *plugin.Manager
	store        *mockIndexStore
	events       []string
	vectorSyncs  []syncCall // vector.sync handler 收到的请求
	syncDeletes  []syncCall // vector.sync_delete handler 收到的请求
	afterWriteFn func(path string) error
	afterDeleteFn func(path string) error
	writer       *MetadataWriter
}

// startFakeVectorPlugin 注册并启动 mock vector 插件（进入 StateRunning）
func startFakeVectorPlugin(t *testing.T, mgr *plugin.Manager) {
	t.Helper()
	if err := mgr.RegisterPlugin(&fakeVectorPlugin{}); err != nil {
		t.Fatalf("RegisterPlugin(vector): %v", err)
	}
	if err := mgr.LoadPlugin("vector"); err != nil {
		t.Fatalf("LoadPlugin(vector): %v", err)
	}
	if err := mgr.StartLoadedPlugin("vector"); err != nil {
		t.Fatalf("StartLoadedPlugin(vector): %v", err)
	}
}

// vectorSyncOrchestration 复刻 background.go L106-142 的 SetVectorSyncHook 闭包编排：
// FTS5 增量先行 → HasHooks 门控 → 0B 跳过 → <1MB 读内容 → TriggerHook(vector.sync)
func vectorSyncOrchestration(logger *utils.Logger, mgr *plugin.Manager, ftsUpdate func(string) error, events *[]string) func(string) error {
	return func(path string) error {
		if err := ftsUpdate(path); err != nil {
			logger.Debugf("[Kernel] IncrementalFTSUpdate failed for %s: %v", path, err)
		}
		*events = append(*events, "fts:update")

		// P3-1：走 Manager 薄转发（HasHooks，nil 安全），不直连 hookManager
		if !mgr.HasHooks(plugin.HookVectorSync) {
			return nil
		}

		// 跳过 0B 文件，避免无效向量生成（双保险：MetadataWriter 层已跳过）
		info, err := os.Stat(path)
		if err != nil || info.Size() == 0 {
			return nil
		}

		// 读取文件文本内容用于语义嵌入（非文本文件回退到文件名）；≥1MB 仅传路径
		content := ""
		if data, err := os.ReadFile(path); err == nil && len(data) < 1024*1024 {
			content = string(data)
		}

		params, _ := json.Marshal(map[string]interface{}{
			"path":    path,
			"content": content,
		})
		// P1-10：统一走 Manager.TriggerHook（收口熔断拦截，插件冷却/异常时同步跳过）
		result := mgr.TriggerHook(plugin.HookVectorSync, params)
		var resp struct {
			Status string `json:"status"`
		}
		if json.Unmarshal(result, &resp) == nil && resp.Status != "ok" {
			logger.Debugf("[Kernel] Vector sync skipped for %s: %s", path, resp.Status)
		}
		return nil
	}
}

// vectorDeleteOrchestration 复刻 background.go L145-165 的 SetVectorDeleteHook 闭包编排：
// FTS5 同步删除 → HasHooks 门控 → TriggerHook(vector.sync_delete)
func vectorDeleteOrchestration(logger *utils.Logger, mgr *plugin.Manager, ftsDelete func(string) error, events *[]string) func(string) error {
	return func(path string) error {
		if err := ftsDelete(path); err != nil {
			logger.Debugf("[Kernel] IncrementalFTSDelete failed for %s: %v", path, err)
		}
		*events = append(*events, "fts:delete")

		if !mgr.HasHooks(plugin.HookVectorSyncDelete) {
			return nil
		}
		params, _ := json.Marshal(map[string]interface{}{
			"path": path,
		})
		result := mgr.TriggerHook(plugin.HookVectorSyncDelete, params)
		var resp struct {
			Status string `json:"status"`
		}
		if json.Unmarshal(result, &resp) == nil && resp.Status != "ok" {
			logger.Debugf("[Kernel] Vector sync-delete skipped for %s: %s", path, resp.Status)
		}
		return nil
	}
}

// newSyncTestHarness 构建端到端测试装配体
// registerHooks=false 时模拟「vector 插件运行但未注册任何 hook」的门控场景
func newSyncTestHarness(t *testing.T, registerHooks bool) *syncTestHarness {
	t.Helper()

	h := &syncTestHarness{store: newMockIndexStore()}
	h.logger = utils.NewLoggerWithDir(filepath.Join(t.TempDir(), "logs"))
	// 先注册 logger.Close（LIFO 后执行）：Shutdown 收尾日志仍可写出，且日志句柄
	// 在 t.TempDir() 清理前释放（Windows 下句柄未释放会导致 RemoveAll 失败）
	t.Cleanup(func() { h.logger.Close() })
	h.mgr = plugin.NewManager(t.TempDir(), h.logger)
	startFakeVectorPlugin(t, h.mgr)
	t.Cleanup(func() { h.mgr.Shutdown() })

	writer := NewMetadataWriter(
		&eventTrackingStore{inner: h.store, events: &h.events},
		&eventTrackingCache{inner: &mockSearchCache{}, events: &h.events},
		h.logger,
	)

	// init.go：SetCacheInvalidateHook(searchService.InvalidateSearchCacheByPath) 定向失效
	writer.SetCacheInvalidateHook(func(path string) {
		h.events = append(h.events, "cache:invalidate")
	})

	// IndexService 无接口缝，FTS5 以记录桩代替（真实 FTS 由 reconcile 巡检兜底）
	ftsUpdate := func(string) error { return nil }
	ftsDelete := func(string) error { return nil }

	h.afterWriteFn = vectorSyncOrchestration(h.logger, h.mgr, ftsUpdate, &h.events)
	h.afterDeleteFn = vectorDeleteOrchestration(h.logger, h.mgr, ftsDelete, &h.events)
	writer.SetAfterWriteHook(h.afterWriteFn)
	writer.SetAfterDeleteHook(h.afterDeleteFn)
	h.writer = writer

	if registerHooks {
		h.mgr.RegisterHook(plugin.HookVectorSync, func(_ context.Context, params []byte) ([]byte, error) {
			var call syncCall
			_ = json.Unmarshal(params, &call)
			h.vectorSyncs = append(h.vectorSyncs, call)
			h.events = append(h.events, "vector:sync")
			return []byte(`{"status":"ok"}`), nil
		}, 0, "vector")
		h.mgr.RegisterHook(plugin.HookVectorSyncDelete, func(_ context.Context, params []byte) ([]byte, error) {
			var call syncCall
			_ = json.Unmarshal(params, &call)
			h.syncDeletes = append(h.syncDeletes, call)
			h.events = append(h.events, "vector:sync_delete")
			return []byte(`{"status":"ok"}`), nil
		}, 0, "vector")
	}

	return h
}

// assertEventOrder 断言事件触发顺序完全一致
func assertEventOrder(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("事件序列长度不符:\n got  = %v\n want = %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("事件顺序不符（位置 %d）:\n got  = %v\n want = %v", i, got, want)
		}
	}
}

// TestSyncE2E_WriteFile_ThreeWayConsistency 写入路径五步顺序 + 向量收到 path+content
func TestSyncE2E_WriteFile_ThreeWayConsistency(t *testing.T) {
	h := newSyncTestHarness(t, true)

	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "doc.txt")
	content := "三处一致回归内容"
	if err := os.WriteFile(testFile, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	if err := h.writer.WriteFile(testFile); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	// 五步顺序：Pebble 落盘 → 计数失效 → 定向失效 → FTS → 向量
	assertEventOrder(t, h.events, []string{
		"pebble:set",
		"filecount:invalidate",
		"cache:invalidate",
		"fts:update",
		"vector:sync",
	})

	// Pebble 侧记录完整
	rec := h.store.Get(testFile)
	if rec == nil {
		t.Fatal("Pebble record not saved")
	}
	if rec.Size != int64(len(content)) {
		t.Errorf("record size = %d, want %d", rec.Size, len(content))
	}

	// 向量 hook 收到 path + 完整内容
	if len(h.vectorSyncs) != 1 {
		t.Fatalf("vector.sync called %d times, want 1", len(h.vectorSyncs))
	}
	if h.vectorSyncs[0].Path != testFile {
		t.Errorf("vector.sync path = %q, want %q", h.vectorSyncs[0].Path, testFile)
	}
	if h.vectorSyncs[0].Content != content {
		t.Errorf("vector.sync content = %q, want %q", h.vectorSyncs[0].Content, content)
	}
	if len(h.syncDeletes) != 0 {
		t.Errorf("vector.sync_delete should not fire on write path, got %d calls", len(h.syncDeletes))
	}
}

// TestSyncE2E_WriteFile_LargeFileOnlyPath ≥1MB 大文件仅传路径不传内容（P1-5 防内存放大）
func TestSyncE2E_WriteFile_LargeFileOnlyPath(t *testing.T) {
	h := newSyncTestHarness(t, true)

	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "large.bin")
	// background.go 约定：len(data) < 1024*1024 才传内容，1MB+1 必然只传路径
	if err := os.WriteFile(testFile, []byte(strings.Repeat("a", 1024*1024+1)), 0644); err != nil {
		t.Fatal(err)
	}

	if err := h.writer.WriteFile(testFile); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	// 大文件其余编排不变：仍走完整五步
	assertEventOrder(t, h.events, []string{
		"pebble:set",
		"filecount:invalidate",
		"cache:invalidate",
		"fts:update",
		"vector:sync",
	})

	if len(h.vectorSyncs) != 1 {
		t.Fatalf("vector.sync called %d times, want 1", len(h.vectorSyncs))
	}
	if h.vectorSyncs[0].Path != testFile {
		t.Errorf("vector.sync path = %q, want %q", h.vectorSyncs[0].Path, testFile)
	}
	if h.vectorSyncs[0].Content != "" {
		t.Errorf("≥1MB 文件 content 应为空串（仅传路径），got %d bytes", len(h.vectorSyncs[0].Content))
	}
}

// TestSyncE2E_ZeroByteFile_SkipsEverything 0B 文件：MetadataWriter 层直接跳过 + 编排层双保险
func TestSyncE2E_ZeroByteFile_SkipsEverything(t *testing.T) {
	h := newSyncTestHarness(t, true)

	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "empty.txt")
	if err := os.WriteFile(testFile, []byte{}, 0644); err != nil {
		t.Fatal(err)
	}

	// MetadataWriter 层：0B 直接 return，不落盘不触发任何 hook
	if err := h.writer.WriteFile(testFile); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	if len(h.events) != 0 {
		t.Fatalf("0B 文件不应触发任何事件，got %v", h.events)
	}
	if h.store.Get(testFile) != nil {
		t.Error("0B 文件不应写入 Pebble")
	}

	// 编排层双保险：绕过 MetadataWriter 直接调编排函数（模拟 watcher 直写路径）
	// FTS 仍触发（文件系统层面文件确实存在），但向量 hook 被 0B 跳过
	if err := h.afterWriteFn(testFile); err != nil {
		t.Fatalf("afterWriteFn failed: %v", err)
	}
	assertEventOrder(t, h.events, []string{"fts:update"})
	if len(h.vectorSyncs) != 0 {
		t.Errorf("0B 文件不应触发 vector.sync，got %d calls", len(h.vectorSyncs))
	}
}

// TestSyncE2E_DeleteFile_TombstoneAndSyncDelete 删除路径：墓碑 + FTS 删除 + vector.sync_delete
func TestSyncE2E_DeleteFile_TombstoneAndSyncDelete(t *testing.T) {
	h := newSyncTestHarness(t, true)

	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "gone.txt")
	if err := os.WriteFile(testFile, []byte("to be deleted"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := h.writer.WriteFile(testFile); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	// 只关注删除侧事件序列
	h.events = nil
	if err := h.writer.DeleteFile(testFile); err != nil {
		t.Fatalf("DeleteFile failed: %v", err)
	}

	assertEventOrder(t, h.events, []string{
		"pebble:tombstone",
		"filecount:invalidate",
		"cache:invalidate",
		"fts:delete",
		"vector:sync_delete",
	})

	// 墓碑落盘（软删除，等巡检物理清理）
	rec := h.store.Get(testFile)
	if rec == nil {
		t.Fatal("tombstone record should remain in Pebble")
	}
	if !rec.IsDeleted() {
		t.Error("record should be marked deleted (tombstone)")
	}

	// 删除走 sync_delete，不误触 sync
	if len(h.syncDeletes) != 1 {
		t.Fatalf("vector.sync_delete called %d times, want 1", len(h.syncDeletes))
	}
	if h.syncDeletes[0].Path != testFile {
		t.Errorf("vector.sync_delete path = %q, want %q", h.syncDeletes[0].Path, testFile)
	}
}

// TestSyncE2E_NoHookRegistered_FTSONly vector 插件运行但未注册 hook：HasHooks 门控降级（P3-1）
func TestSyncE2E_NoHookRegistered_FTSONly(t *testing.T) {
	h := newSyncTestHarness(t, false)

	if h.mgr.HasHooks(plugin.HookVectorSync) {
		t.Fatal("未注册 hook 时 HasHooks 应返回 false")
	}

	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "nohook.txt")
	if err := os.WriteFile(testFile, []byte("no vector plugin hooks"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := h.writer.WriteFile(testFile); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	// 门控生效：FTS 仍同步，向量 hook 整体跳过（含 TriggerHook 调用）
	assertEventOrder(t, h.events, []string{
		"pebble:set",
		"filecount:invalidate",
		"cache:invalidate",
		"fts:update",
	})
	if len(h.vectorSyncs) != 0 {
		t.Errorf("无 hook 时不应触发 vector.sync，got %d calls", len(h.vectorSyncs))
	}
}

// TestSyncE2E_PluginNotRunning_DegradesGracefully 插件已注册但未启动：TriggerHook 前置存活检测拦截，编排静默降级
func TestSyncE2E_PluginNotRunning_DegradesGracefully(t *testing.T) {
	logger := utils.NewLoggerWithDir(filepath.Join(t.TempDir(), "logs"))
	t.Cleanup(func() { logger.Close() }) // 先注册后执行（LIFO），TempDir 清理前释放句柄
	mgr := plugin.NewManager(t.TempDir(), logger)
	// 仅 RegisterPlugin（StateUnloaded），不 LoadPlugin/StartLoadedPlugin —— 模拟插件进程未启动/崩溃
	if err := mgr.RegisterPlugin(&fakeVectorPlugin{}); err != nil {
		t.Fatalf("RegisterPlugin(vector): %v", err)
	}
	t.Cleanup(func() { mgr.Shutdown() })

	syncCalled := false
	mgr.RegisterHook(plugin.HookVectorSync, func(_ context.Context, _ []byte) ([]byte, error) {
		syncCalled = true
		return []byte(`{"status":"ok"}`), nil
	}, 0, "vector")

	ftsCalled := false
	events := make([]string, 0, 4)
	orch := vectorSyncOrchestration(logger, mgr, func(string) error {
		ftsCalled = true
		return nil
	}, &events)

	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "down.txt")
	if err := os.WriteFile(testFile, []byte("plugin is down"), 0644); err != nil {
		t.Fatal(err)
	}

	// 编排函数必须静默降级：不向 MetadataWriter 传播错误（调用方 _ = mw.afterWriteFn(path)）
	if err := orch(testFile); err != nil {
		t.Fatalf("插件不可用时编排应静默降级，got error: %v", err)
	}

	if !ftsCalled {
		t.Error("插件不可用时 FTS5 同步仍应先行执行")
	}
	if syncCalled {
		t.Error("插件未启动时 hook 不应被执行（前置存活检测应拦截）")
	}
}
