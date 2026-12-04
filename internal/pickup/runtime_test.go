package pickup

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestNewFromArgs 校验宿主启动参数解析（拆分插件共用同一入口约定）
func TestNewFromArgs(t *testing.T) {
	args := []string{
		"clipboard-plugin.exe",
		"--app-launch",
		"--plugin-id=clipboard",
		"--plugins-dir=C:\\plugins",
		"--resident=true",
	}
	rt, err := NewFromArgs(args, "clipboard")
	if err != nil {
		t.Fatalf("NewFromArgs() error = %v", err)
	}
	if rt.PluginID != "clipboard" {
		t.Errorf("PluginID = %q, want %q", rt.PluginID, "clipboard")
	}
	if rt.PluginsDir != `C:\plugins` {
		t.Errorf("PluginsDir = %q, want %q", rt.PluginsDir, `C:\plugins`)
	}
	if !rt.Resident {
		t.Error("Resident = false, want true")
	}
	wantDir := filepath.Join(`C:\plugins`, "clipboard")
	if rt.PluginDir != wantDir {
		t.Errorf("PluginDir = %q, want %q", rt.PluginDir, wantDir)
	}
	if rt.Version == "" {
		t.Error("Version should not be empty")
	}
}

// TestNewFromArgsMissing 校验缺参：无 defaultPluginID 时报错（主程序契约不放松）
func TestNewFromArgsMissing(t *testing.T) {
	if _, err := NewFromArgs([]string{"app.exe"}, ""); err == nil {
		t.Error("missing plugin-id without default: want error, got nil")
	}
}

// TestNewFromArgsStandalone 校验独立运行（双击 exe 裸跑）：
// 缺 --plugin-id 回落宿主默认 ID，缺 --plugins-dir 回落 exe 所在目录
func TestNewFromArgsStandalone(t *testing.T) {
	rt, err := NewFromArgs([]string{"nav-plugin.exe"}, "nav")
	if err != nil {
		t.Fatalf("NewFromArgs() error = %v", err)
	}
	if rt.PluginID != "nav" {
		t.Errorf("PluginID = %q, want %q", rt.PluginID, "nav")
	}
	if !rt.Standalone {
		t.Error("Standalone = false, want true")
	}
	if rt.PluginsDir == "" {
		t.Error("PluginsDir should default to exe directory, got empty")
	}
	if !strings.HasSuffix(filepath.ToSlash(rt.PluginDir), "/nav") {
		t.Errorf("PluginDir = %q, want suffix /nav", rt.PluginDir)
	}

	// 只缺 plugins-dir：plugin-id 显式给出不算独立运行
	rt2, err := NewFromArgs([]string{"app.exe", "--plugin-id=clipboard"}, "clipboard")
	if err != nil {
		t.Fatalf("NewFromArgs() error = %v", err)
	}
	if rt2.Standalone {
		t.Error("Standalone should be false when plugin-id is explicit")
	}
	if rt2.PluginsDir == "" {
		t.Error("PluginsDir should default to exe directory, got empty")
	}
}

// TestRuntimeDirLayout 校验拆分后各插件数据目录互相隔离（plugins/<id>/...）
func TestRuntimeDirLayout(t *testing.T) {
	rt, err := NewFromArgs([]string{"app.exe", "--plugin-id=clipboard", "--plugins-dir=t/plugins"}, "clipboard")
	if err != nil {
		t.Fatalf("NewFromArgs() error = %v", err)
	}
	cases := map[string]string{
		"ModelDir":   filepath.Join("t/plugins", "clipboard", "model"),
		"ConfigDir":  filepath.Join("t/plugins", "clipboard", "plugin_config"),
		"CacheDir":   filepath.Join("t/plugins", "clipboard", "runtime_cache"),
		"LogDir":     filepath.Join("t/plugins", "clipboard", "runtime_cache", "logs"),
		"HistoryDir": filepath.Join("t/plugins", "clipboard", "runtime_cache", "history"),
	}
	if got := rt.ModelDir(); got != cases["ModelDir"] {
		t.Errorf("ModelDir = %q, want %q", got, cases["ModelDir"])
	}
	if got := rt.ConfigDir(); got != cases["ConfigDir"] {
		t.Errorf("ConfigDir = %q, want %q", got, cases["ConfigDir"])
	}
	if got := rt.CacheDir(); got != cases["CacheDir"] {
		t.Errorf("CacheDir = %q, want %q", got, cases["CacheDir"])
	}
	if got := rt.LogDir(); got != cases["LogDir"] {
		t.Errorf("LogDir = %q, want %q", got, cases["LogDir"])
	}
	if got := rt.HistoryDir(); got != cases["HistoryDir"] {
		t.Errorf("HistoryDir = %q, want %q", got, cases["HistoryDir"])
	}
	if !strings.HasSuffix(rt.CacheDir(), filepath.Join("clipboard", "runtime_cache")) {
		t.Errorf("cache dir should be plugin-scoped, got %q", rt.CacheDir())
	}
}

// TestShouldBlockCloseGate 验证关窗拦截门控：只有显式开启 PreCloseFlush 的插件才会被
// 拦截一次以等待前端落盘，其余插件（如 nav/剪贴板）关闭行为不受影响。
func TestShouldBlockCloseGate(t *testing.T) {
	if (&Runtime{}).ShouldBlockClose() {
		t.Fatal("未开启 PreCloseFlush 的插件不应拦截关闭")
	}

	rt := &Runtime{PreCloseFlush: true}
	rt.forceQuit = true
	if rt.ShouldBlockClose() {
		t.Fatal("已请求退出时应放行")
	}

	rt = &Runtime{PreCloseFlush: true}
	rt.closeFlushSent = true
	if rt.ShouldBlockClose() {
		t.Fatal("已拦截过一次后应放行，避免窗口关不掉")
	}

	if !(&Runtime{Resident: true}).ShouldBlockClose() {
		t.Fatal("常驻模式应拦截关闭并隐藏窗口")
	}

	// 未进入关窗流程时回执应为空操作（不得触发退出）
	(&Runtime{}).ReadyToClose()
}
