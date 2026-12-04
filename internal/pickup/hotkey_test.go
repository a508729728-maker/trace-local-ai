package pickup

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

func newHotkeyTestRuntime(t *testing.T) *Runtime {
	root := t.TempDir()
	plugins := filepath.Join(root, "plugins")
	logger := utils.NewLoggerWithDir(t.TempDir())
	t.Cleanup(logger.Close)
	rt := &Runtime{PluginID: "screenshot", InternalID: "screenshot", PluginsDir: plugins,
		PluginDir: filepath.Join(plugins, "screenshot"), Logger: logger}
	rt.residentOrig = false
	return rt
}

func TestParseHotkeyCombo(t *testing.T) {
	cases := []struct {
		in      string
		wantKey string
		wantOK  bool
	}{
		{"Ctrl+Shift+A", "A", true},
		{"alt+a", "A", true},
		{"Control+5", "5", true},
		{"F9", "F9", true},
		{"Ctrl+Alt+F12", "F12", true},
		{"Ctrl+Space", "Space", true},
		{"PrintScreen", "PrintScreen", true},
		{"Win+Shift+S", "S", true},
		{"", "", false},
		{"A", "", false},            // 单字母无修饰键
		{"Ctrl+", "", false},        // 缺主键
		{"Ctrl+Foo", "", false},     // 未知主键
		{"Fn+P", "", false},         // 未知修饰键
		{"Ctrl+Shift+;", "", false}, // 标点暂不支持
	}
	for _, c := range cases {
		got, err := ParseHotkeyCombo(c.in)
		if c.wantOK && err != nil {
			t.Errorf("ParseHotkeyCombo(%q) unexpected error: %v", c.in, err)
			continue
		}
		if !c.wantOK && err == nil {
			t.Errorf("ParseHotkeyCombo(%q) expected error, got %+v", c.in, got)
			continue
		}
		if c.wantOK && got.Key != c.wantKey {
			t.Errorf("ParseHotkeyCombo(%q).Key = %q, want %q", c.in, got.Key, c.wantKey)
		}
	}
}

func TestNormalizeAccelerator(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Shift+Ctrl+A", "Ctrl+Shift+A"},
		{"alt+A", "Alt+A"},
		{"Meta+Shift+S", "Shift+Win+S"}, // 规范序 Ctrl+Shift+Alt+Win
		{"F5", "F5"},
		{"Ctrl+Foo", "Ctrl+Foo"}, // 解析失败原样返回
	}
	for _, c := range cases {
		if got := NormalizeAccelerator(c.in); got != c.want {
			t.Errorf("NormalizeAccelerator(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestHotkeySettingsRoundtrip(t *testing.T) {
	rt := newHotkeyTestRuntime(t)
	// 文件缺失：关闭 + 未设置
	st := rt.LoadHotkeySettings()
	if st.Enabled || st.Accelerator != "" {
		t.Fatalf("default = %+v, want disabled/empty", st)
	}
	if err := rt.SaveHotkeySettings(hotkeySettings{Enabled: true, Accelerator: "Ctrl+Shift+A"}); err != nil {
		t.Fatalf("save: %v", err)
	}
	st = rt.LoadHotkeySettings()
	if !st.Enabled || st.Accelerator != "Ctrl+Shift+A" {
		t.Fatalf("roundtrip = %+v", st)
	}
}

func TestHotkeyApplyRegisterAndDisable(t *testing.T) {
	rt := newHotkeyTestRuntime(t)
	// 冷僻组合逐个尝试，避免占用常用键位；全部被其他程序占用时跳过（环境限制而非代码缺陷）
	candidates := []string{"Ctrl+Alt+F12", "Ctrl+Shift+Alt+F12", "Ctrl+Alt+F11", "Ctrl+Shift+Alt+F10"}
	applied := ""
	for _, accel := range candidates {
		err := rt.hotkeyApply(true, accel)
		if err == nil {
			applied = accel
			break
		}
		if !strings.Contains(err.Error(), "占用") {
			t.Fatalf("register %q: %v", accel, err)
		}
	}
	if applied == "" {
		t.Skipf("候选快捷键均被其他程序占用：%v", candidates)
	}
	if !rt.hotkeyEnabled || rt.hotkeyAccel != applied {
		t.Fatalf("state not applied: enabled=%v accel=%q", rt.hotkeyEnabled, rt.hotkeyAccel)
	}
	if !rt.Resident {
		t.Fatal("hotkey enabled should force resident")
	}
	if err := rt.hotkeyApply(false, ""); err != nil {
		t.Fatalf("disable: %v", err)
	}
	if rt.hotkeyEnabled || rt.hotkeyReg != nil || rt.Resident {
		t.Fatalf("disable should unregister and restore resident=false, got enabled=%v reg=%v resident=%v",
			rt.hotkeyEnabled, rt.hotkeyReg != nil, rt.Resident)
	}
}

func TestHotkeyApplyInvalid(t *testing.T) {
	rt := newHotkeyTestRuntime(t)
	for _, accel := range []string{"A", "Ctrl+Foo", ""} {
		if err := rt.hotkeyApply(true, accel); err == nil {
			t.Errorf("hotkeyApply(true, %q) expected error", accel)
		}
	}
	if rt.hotkeyEnabled || rt.Resident {
		t.Fatal("failed apply should not change state")
	}
}
