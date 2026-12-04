package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// 插件安装/注销（卸载）端到端生命周期测试：使用仓库根 chajian/ 下的真实打包产物驱动全流程。
// 覆盖此前缺口（无 InstallFromLocalZip 全流程测试、无 UninstallPlugin 端到端测试）：
//  1. 安装：zip 校验 → 原子解压 → plugin.json 契约（binary/variant）→ 注册 → 目录结构
//  2. 变体互斥：full/lite 二选一（2026-11-11「变体缺失」问题域回归）
//  3. 卸载留存：keepData=true → 白名单数据移入 _retired → 重装可恢复
//  4. 卸载清空：keepData=false → 目录删除且不产生留存条目
//
// 产物不存在时 Skip（CI 无打包产物环境不误报）；包名随版本更新时同步改常量。

const (
	e2eFullZipName = "vector-v0.3.48.zip"
	e2eLiteZipName = "vector-v0.3.48-lite.zip"
	e2ePluginID    = "vector"
)

func locatePackagedZip(t *testing.T, filename string) string {
	t.Helper()
	if p := os.Getenv("EG2_TEST_ZIP"); p != "" && strings.Contains(p, filename) {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	// go test 的 cwd 为包目录（internal/plugin），仓库根即 ../../../
	candidate := filepath.Join("..", "..", "..", "chajian", filename)
	if _, err := os.Stat(candidate); err != nil {
		t.Skipf("打包产物不存在，跳过端到端测试: %s", candidate)
	}
	return candidate
}

func newLifecycleE2EManager(t *testing.T) (*Manager, string) {
	t.Helper()
	if !LocalImportEnabled {
		t.Skip("本地导入为测试版构建特性：go test -tags localimport ./internal/plugin/ -run E2E")
	}
	pluginsDir := t.TempDir()
	logger := utils.NewLoggerWithDir(filepath.Join(pluginsDir, "logs"))
	m := NewManager(pluginsDir, logger)
	// Cleanup LIFO：先 Shutdown 停插件宿主子进程（LoadPlugin 会拉起子进程写
	// runtime_cache/logs，不先停会占用文件句柄）→ 再关主日志 → 最后删 TempDir
	t.Cleanup(logger.Close)
	t.Cleanup(func() { _ = m.Shutdown() })
	return m, pluginsDir
}

func mustInstall(t *testing.T, m *Manager, zipPath string) string {
	t.Helper()
	id, err := m.InstallFromLocalZip(zipPath)
	if err != nil {
		t.Fatalf("InstallFromLocalZip(%s) 失败: %v", filepath.Base(zipPath), err)
	}
	if id == "" {
		t.Fatal("InstallFromLocalZip 返回空插件 ID")
	}
	return id
}

/** 断言 plugin.json 契约：id / version / variant / binary 指向真实文件 */
func assertPluginManifest(t *testing.T, pluginsDir, id, wantVariant, wantVersion string) string {
	t.Helper()
	pluginDir := filepath.Join(pluginsDir, id)
	manifestPath := filepath.Join(pluginDir, "plugin.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("plugin.json 缺失: %v", err)
	}
	var manifest struct {
		ID      string `json:"id"`
		Version string `json:"version"`
		Variant string `json:"variant"`
		Binary  string `json:"binary"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("plugin.json 解析失败: %v", err)
	}
	if manifest.ID != e2ePluginID {
		t.Errorf("plugin.json.id = %q, want %q", manifest.ID, e2ePluginID)
	}
	if wantVersion != "" && manifest.Version != wantVersion {
		t.Errorf("plugin.json.version = %q, want %q", manifest.Version, wantVersion)
	}
	if wantVariant != "" && manifest.Variant != wantVariant {
		t.Errorf("plugin.json.variant = %q, want %q（变体声明缺失即「变体缺失」复发）", manifest.Variant, wantVariant)
	}
	if manifest.Binary == "" {
		t.Fatal("plugin.json.binary 为空（binary 声明缺失）")
	}
	if _, err := os.Stat(filepath.Join(pluginDir, filepath.FromSlash(manifest.Binary))); err != nil {
		t.Errorf("binary 指向的文件不存在: %s", manifest.Binary)
	}
	return pluginDir
}

/** 断言安装落盘目录结构（ensurePluginDirs：model/plugin_config/runtime_cache，日志目录嵌套 runtime_cache/logs） */
func assertPluginDirs(t *testing.T, pluginDir string) {
	t.Helper()
	for _, name := range []string{"model", "plugin_config", "runtime_cache"} {
		if info, err := os.Stat(filepath.Join(pluginDir, name)); err != nil || !info.IsDir() {
			t.Errorf("安装后缺少数据目录 %s/", name)
		}
	}
	if info, err := os.Stat(filepath.Join(pluginDir, "runtime_cache", "logs")); err != nil || !info.IsDir() {
		t.Error("安装后缺少日志目录 runtime_cache/logs/")
	}
}

// TestInstallFromLocalZip_E2E_Full 全量包安装全流程：解压 → 契约 → 目录 → 注册可查
func TestInstallFromLocalZip_E2E_Full(t *testing.T) {
	zipPath := locatePackagedZip(t, e2eFullZipName)
	m, pluginsDir := newLifecycleE2EManager(t)

	id := mustInstall(t, m, zipPath)
	pluginDir := assertPluginManifest(t, pluginsDir, id, "full", "0.3.48")
	assertPluginDirs(t, pluginDir)

	// 注册后 Get 应可查到（前端「插件管理」列表数据源）
	if _, ok := m.registry.Get(id); !ok {
		t.Errorf("安装后注册表查不到插件 %s（前端插件管理页将不显示）", id)
	}
}

// TestVariantConflict_E2E_FullThenLite 变体互斥回归：full 已装时装 lite 必须被拒且提示先卸载；
// 卸载 full 后 lite 可正常安装（2026-11-11「变体缺失」问题域端到端回归）
func TestVariantConflict_E2E_FullThenLite(t *testing.T) {
	fullZip := locatePackagedZip(t, e2eFullZipName)
	liteZip := locatePackagedZip(t, e2eLiteZipName)
	m, pluginsDir := newLifecycleE2EManager(t)

	id := mustInstall(t, m, fullZip)

	_, err := m.InstallFromLocalZip(liteZip)
	if err == nil {
		t.Fatal("full 已装时安装 lite 应被变体互斥拒绝")
	}
	if !strings.Contains(err.Error(), "卸载") {
		t.Errorf("变体互斥错误应引导用户先卸载，got: %v", err)
	}
	// 被拒后原安装必须完好（目录与注册均未被破坏）
	assertPluginManifest(t, pluginsDir, id, "full", "0.3.48")
	if _, ok := m.registry.Get(id); !ok {
		t.Error("变体互斥拒绝后原插件注册丢失")
	}

	// 卸载 full → lite 可安装（二选一切换路径）
	if err := m.UninstallPlugin(id, false); err != nil {
		t.Fatalf("卸载 full 失败: %v", err)
	}
	liteID := mustInstall(t, m, liteZip)
	assertPluginManifest(t, pluginsDir, liteID, "lite", "0.3.48")
}

// TestUninstallPlugin_E2E_KeepDataRoundTrip 卸载留存闭环：
// 运行数据（vector_storage 等）在 keepData=true 卸载后移入 _retired，重装可无损恢复
func TestUninstallPlugin_E2E_KeepDataRoundTrip(t *testing.T) {
	liteZip := locatePackagedZip(t, e2eLiteZipName)
	m, pluginsDir := newLifecycleE2EManager(t)

	id := mustInstall(t, m, liteZip)
	pluginDir := filepath.Join(pluginsDir, id)

	// 模拟运行期数据（白名单目录 + 标记文件）
	marker := filepath.Join(pluginDir, "vector_storage", "vector_index.json")
	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte(`{"mock":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if !m.HasRetirableData(id) {
		t.Fatal("存在白名单数据时 HasRetirableData 应为 true")
	}

	// keepData=true 卸载：插件目录删除，数据移入 _retired
	if err := m.UninstallPlugin(id, true); err != nil {
		t.Fatalf("keepData=true 卸载失败: %v", err)
	}
	if _, err := os.Stat(pluginDir); !os.IsNotExist(err) {
		t.Errorf("卸载后插件目录仍存在: %s", pluginDir)
	}
	retiredInfos, err := m.CheckRetiredData(id)
	if err != nil {
		t.Fatalf("CheckRetiredData 失败: %v", err)
	}
	if len(retiredInfos) == 0 {
		t.Fatal("keepData=true 卸载后应产生留存条目")
	}
	if _, ok := m.registry.Get(id); ok {
		t.Error("卸载后注册表仍保留该插件（前端将显示幽灵插件）")
	}

	// 重装 → 恢复留存数据 → 标记文件回归原位
	reid := mustInstall(t, m, liteZip)
	if err := m.RestoreRetiredData(reid); err != nil {
		t.Fatalf("RestoreRetiredData 失败: %v", err)
	}
	restored, err := os.ReadFile(filepath.Join(pluginsDir, reid, "vector_storage", "vector_index.json"))
	if err != nil {
		t.Fatalf("留存数据未恢复到重装目录: %v", err)
	}
	if !strings.Contains(string(restored), `"mock":true`) {
		t.Errorf("恢复的数据内容不符: %s", restored)
	}

	// keepData=false 卸载：不留存
	if err := m.UninstallPlugin(reid, false); err != nil {
		t.Fatalf("keepData=false 卸载失败: %v", err)
	}
	if infos, _ := m.CheckRetiredData(reid); len(infos) != 0 {
		t.Errorf("keepData=false 卸载不应产生留存条目, got %d", len(infos))
	}
}

