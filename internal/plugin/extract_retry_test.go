//go:build windows

package plugin

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// lockFileBlockingRename 以仅 FILE_SHARE_READ 共享模式持有文件读句柄，
// 模拟杀毒软件/运行中进程占用文件：阻塞父目录 rename 与该文件的写入打开
// （Access denied），返回释放函数。这是 Windows 文件锁导致插件目录
// rename 失败的最小复现（无 SHARE_DELETE 句柄存在期间目录无法整体移动）。
func lockFileBlockingRename(t *testing.T, path string) (release func()) {
	t.Helper()
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatalf("UTF16PtrFromString(%s): %v", path, err)
	}
	handle, err := syscall.CreateFile(p, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil,
		syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("CreateFile(%s): %v", path, err)
	}
	return func() { syscall.CloseHandle(handle) }
}

// writeTestZip 构造仅含文本文件的测试 zip 包
func writeTestZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip.Create(%s): %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("zip write(%s): %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
}

// TestRenameDirRetryWithRecover_HookInvokedOnEachFailure 持锁占用期间重试，
// 每轮失败 recover hook 均被调用，耗尽 attempts 后返回最后一次错误
func TestRenameDirRetryWithRecover_HookInvokedOnEachFailure(t *testing.T) {
	base := t.TempDir()
	src := filepath.Join(base, "plugin")
	dst := src + ".bak"
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "plugin.exe"), []byte("bin"), 0o644); err != nil {
		t.Fatal(err)
	}
	release := lockFileBlockingRename(t, filepath.Join(src, "plugin.exe"))
	defer release()

	var hookCalls atomic.Int32
	err := renameDirRetryWithRecover(src, dst, 3, 10*time.Millisecond, func() {
		hookCalls.Add(1)
	})
	if err == nil {
		t.Fatal("expected rename to fail while file handle is held")
	}
	if got := hookCalls.Load(); got != 3 {
		t.Fatalf("recover hook called %d times, want 3", got)
	}
}

// TestRenameDirRetryWithRecover_SucceedsAfterRecover 句柄在重试期间释放
// （模拟 recover hook 清杀进程后句柄释放），重试最终成功
func TestRenameDirRetryWithRecover_SucceedsAfterRecover(t *testing.T) {
	base := t.TempDir()
	src := filepath.Join(base, "plugin")
	dst := src + ".bak"
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "plugin.exe"), []byte("bin"), 0o644); err != nil {
		t.Fatal(err)
	}
	release := lockFileBlockingRename(t, filepath.Join(src, "plugin.exe"))
	// 300ms 后释放句柄：退避 50/100/200/400ms，第 4 轮重试时应已释放
	time.AfterFunc(300*time.Millisecond, release)

	var hookCalls atomic.Int32
	err := renameDirRetryWithRecover(src, dst, 6, 50*time.Millisecond, func() {
		hookCalls.Add(1)
	})
	if err != nil {
		t.Fatalf("rename should succeed after handle release: %v", err)
	}
	if hookCalls.Load() == 0 {
		t.Fatal("recover hook should have been invoked at least once")
	}
	if _, err := os.Stat(dst); err != nil {
		t.Fatalf("renamed dir missing: %v", err)
	}
}

// TestWaitProcessExit_NonexistentProcess 查询不存在的进程应立即返回 true，
// 不空耗轮询时长
func TestWaitProcessExit_NonexistentProcess(t *testing.T) {
	start := time.Now()
	if !waitProcessExit("hechugui-no-such-process-under-test.exe", 5*time.Second) {
		t.Fatal("nonexistent process should be reported as exited")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("waitProcessExit took %v for nonexistent process, want immediate", elapsed)
	}
}

// TestExtractPluginAtomicWithRecover_BackupSuccess 常规路径回归：
// 备份 rename 成功 → .bak 生成 → 正式目录为新版本
func TestExtractPluginAtomicWithRecover_BackupSuccess(t *testing.T) {
	base := t.TempDir()
	pluginDir := filepath.Join(base, "plugins", "demo")
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.json"), []byte(`{"id":"demo","version":"1.0.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	zipPath := filepath.Join(base, "demo.zip")
	writeTestZip(t, zipPath, map[string]string{
		"plugin.json": `{"id":"demo","version":"2.0.0"}`,
	})

	logger := utils.NewLoggerWithDir(t.TempDir())
	defer logger.Close()
	if err := extractPluginAtomicWithRecover(zipPath, pluginDir, logger, nil); err != nil {
		t.Fatalf("extract: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(pluginDir, "plugin.json"))
	if err != nil || !strings.Contains(string(data), "2.0.0") {
		t.Fatalf("plugin dir should contain new plugin.json v2.0.0: %v %s", err, data)
	}
	bakData, err := os.ReadFile(filepath.Join(pluginDir+".bak", "plugin.json"))
	if err != nil || !strings.Contains(string(bakData), "1.0.0") {
		t.Fatalf(".bak should keep old plugin.json v1.0.0: %v %s", err, bakData)
	}
}

// TestExtractPluginAtomicWithRecover_InPlaceOverwriteFallback 备份 rename 彻底
// 失败（目录内文件被持续占用）时降级就地逐文件覆盖：新版本落位、旧目录中
// 新包没有的文件原地保留（等效用户数据迁移语义）、无 .bak、tmpDir 清理干净
func TestExtractPluginAtomicWithRecover_InPlaceOverwriteFallback(t *testing.T) {
	base := t.TempDir()
	pluginDir := filepath.Join(base, "plugins", "demo")
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.json"), []byte(`{"id":"demo","version":"1.0.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	// 旧目录独有文件（模拟用户数据/运行时依赖，新包不含）——持续占用阻塞备份 rename
	legacy := filepath.Join(pluginDir, "old-only.txt")
	if err := os.WriteFile(legacy, []byte("legacy-user-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	release := lockFileBlockingRename(t, legacy)
	defer release()

	zipPath := filepath.Join(base, "demo.zip")
	writeTestZip(t, zipPath, map[string]string{
		"plugin.json": `{"id":"demo","version":"2.0.0"}`,
	})

	logger := utils.NewLoggerWithDir(t.TempDir())
	defer logger.Close()
	if err := extractPluginAtomicWithRecover(zipPath, pluginDir, logger, nil); err != nil {
		t.Fatalf("in-place overwrite fallback should succeed, got: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(pluginDir, "plugin.json"))
	if err != nil || !strings.Contains(string(data), "2.0.0") {
		t.Fatalf("plugin dir should be overwritten to v2.0.0: %v %s", err, data)
	}
	legacyData, err := os.ReadFile(legacy)
	if err != nil || string(legacyData) != "legacy-user-data" {
		t.Fatalf("legacy file should be preserved in place: %v %s", err, legacyData)
	}
	if _, err := os.Stat(pluginDir + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("no .bak expected after in-place overwrite, stat err: %v", err)
	}
	if _, err := os.Stat(pluginDir + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf(".tmp should be cleaned up, stat err: %v", err)
	}
}

// TestExtractPluginAtomicWithRecover_BothPathsFail 报错可操作化：
// 备份 rename 与就地覆盖均失败（同名文件被占用）时返回带原因与建议的错误
func TestExtractPluginAtomicWithRecover_BothPathsFail(t *testing.T) {
	base := t.TempDir()
	pluginDir := filepath.Join(base, "plugins", "demo")
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 同名文件被占用：既阻塞备份 rename，又阻塞就地覆盖写 plugin.json
	blocked := filepath.Join(pluginDir, "plugin.json")
	if err := os.WriteFile(blocked, []byte(`{"id":"demo","version":"1.0.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	release := lockFileBlockingRename(t, blocked)
	defer release()

	zipPath := filepath.Join(base, "demo.zip")
	writeTestZip(t, zipPath, map[string]string{
		"plugin.json": `{"id":"demo","version":"2.0.0"}`,
	})

	logger := utils.NewLoggerWithDir(t.TempDir())
	defer logger.Close()
	err := extractPluginAtomicWithRecover(zipPath, pluginDir, logger, nil)
	if err == nil {
		t.Fatal("expected failure when blocked file exists both in rename and copy paths")
	}
	if !strings.Contains(err.Error(), "备份旧版本失败") {
		t.Fatalf("error should keep original cause prefix, got: %v", err)
	}
	if !strings.Contains(err.Error(), "重启主程序") {
		t.Fatalf("error should contain actionable advice, got: %v", err)
	}
}
