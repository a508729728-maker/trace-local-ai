package plugin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 回归背景：商城安装后注册键为数字 id（如 "10"），zip 内二进制保持工厂命名（nav-plugin.exe），
// 启动侧旧逻辑只查 <注册键>-plugin.exe（10-plugin.exe）导致 10110「插件无法启动，请确认插件包完整」。
// 修复后查找策略：manifest binary → <注册键>-plugin.exe → <工厂id>-plugin.exe。

func writeBin(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("stub"), 0644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

// 商城标准场景：plugin.json 已对齐（ID=10, InternalID=nav, binary=nav-plugin.exe）
func TestFindAppPluginBin_MarketplaceManifestBinary(t *testing.T) {
	dir := t.TempDir()
	writeBin(t, dir, "nav-plugin.exe")
	app := &AppPlugin{
		dir:  dir,
		info: &PluginInfo{ID: "10", InternalID: "nav", Binary: "nav-plugin.exe"},
	}
	m := &Manager{}
	got := m.findAppPluginBin(app)
	if got != filepath.Join(dir, "nav-plugin.exe") {
		t.Fatalf("expect manifest binary hit, got %q", got)
	}
	if err := m.ensureAppPluginBinary(app); err != nil {
		t.Fatalf("ensureAppPluginBinary should pass, got %v", err)
	}
}

// 兜底场景：旧商城包缺 binary 字段，仅工厂命名二进制存在
func TestFindAppPluginBin_InternalIDFallback(t *testing.T) {
	dir := t.TempDir()
	writeBin(t, dir, "clipboard-plugin.exe")
	app := &AppPlugin{
		dir:  dir,
		info: &PluginInfo{ID: "5", InternalID: "clipboard"},
	}
	m := &Manager{}
	got := m.findAppPluginBin(app)
	if got != filepath.Join(dir, "clipboard-plugin.exe") {
		t.Fatalf("expect internal-id fallback hit, got %q", got)
	}
}

// 本地安装场景：注册键即工厂 id，契约命名 <id>-plugin.exe
func TestFindAppPluginBin_LocalContractNaming(t *testing.T) {
	dir := t.TempDir()
	writeBin(t, dir, "nav-plugin.exe")
	app := &AppPlugin{
		dir:  dir,
		info: &PluginInfo{ID: "nav"},
	}
	m := &Manager{}
	if got := m.findAppPluginBin(app); got != filepath.Join(dir, "nav-plugin.exe") {
		t.Fatalf("expect contract naming hit, got %q", got)
	}
}

// 全部缺失：返回空并给出首选期望路径
func TestEnsureAppPluginBinary_Missing(t *testing.T) {
	dir := t.TempDir()
	app := &AppPlugin{
		dir:  dir,
		info: &PluginInfo{ID: "10", InternalID: "nav", Binary: "nav-plugin.exe"},
	}
	m := &Manager{}
	if got := m.findAppPluginBin(app); got != "" {
		t.Fatalf("expect empty hit, got %q", got)
	}
	err := m.ensureAppPluginBinary(app)
	if err == nil {
		t.Fatal("expect error when binary missing")
	}
	want := "app host binary missing: " + filepath.Join(dir, "10-plugin.exe")
	if got := err.Error(); !strings.HasPrefix(got, want) {
		t.Fatalf("error should report preferred path %q, got %q", want, got)
	}
}
