package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/config"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// writePluginConfig 在 plugins/<id>/plugin.json 写入最小配置
func writePluginConfig(t *testing.T, pluginsDir, id string, enabled bool) string {
	t.Helper()
	dir := filepath.Join(pluginsDir, id)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("mkdir plugin dir: %v", err)
	}
	cfg := map[string]interface{}{
		"id":      id,
		"name":    "Demo " + id,
		"version": "1.0.0",
		"enabled": enabled,
		"config":  map[string]interface{}{},
	}
	data, _ := json.Marshal(cfg)
	path := filepath.Join(dir, "plugin.json")
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatalf("write plugin.json: %v", err)
	}
	return path
}

// readPluginConfigEnabled 读取 plugin.json 中落盘的 enabled 值（确认是否已回写收敛）
func readPluginConfigEnabled(t *testing.T, path string) bool {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read plugin.json: %v", err)
	}
	var probe struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		t.Fatalf("unmarshal plugin.json: %v", err)
	}
	return probe.Enabled
}

// newMigratedAppConfig 构造已迁移状态的全局配置管理器：注册插件并按需设定权威 enabled
func newMigratedAppConfig(t *testing.T, dataDir string, logger *utils.Logger, pluginID string, enabled bool) *config.AppConfigManager {
	t.Helper()
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		t.Fatalf("mkdir data dir: %v", err)
	}
	appCfg := config.NewAppConfigManager(dataDir, logger)
	if err := appCfg.Load(); err != nil {
		t.Fatalf("load app config: %v", err)
	}
	appCfg.RegisterPlugin(pluginID, filepath.Join("plugins", pluginID), "1.0.0")
	appCfg.SetPluginEnabled(pluginID, enabled)
	appCfg.SetMigrated()
	if err := appCfg.Save(); err != nil {
		t.Fatalf("save app config: %v", err)
	}
	return appCfg
}

// TestLoadAllEnabledConflictConverges P3-9d：plugin.json 显式 enabled 与 app_config 权威值不一致时，
// LoadAll 应按 app_config 覆盖并回写收敛 plugin.json（不再静默漂移）。
func TestLoadAllEnabledConflictConverges(t *testing.T) {
	root := t.TempDir()
	pluginsDir := filepath.Join(root, "plugins")
	dataDir := filepath.Join(root, "data")
	logger := utils.NewLoggerWithDir(filepath.Join(root, "logs"))
	defer logger.Close()

	// app_config 权威：demo 插件为禁用
	appCfg := newMigratedAppConfig(t, dataDir, logger, "demo", false)
	// plugin.json 遗留：enabled=true（历史漂移）
	cfgPath := writePluginConfig(t, pluginsDir, "demo", true)

	cfgMgr := NewPluginConfigManager(pluginsDir, logger)
	cfgMgr.SetAppConfigManager(appCfg)

	configs, err := cfgMgr.LoadAll()
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if len(configs) != 1 {
		t.Fatalf("expected 1 config, got %d", len(configs))
	}
	if configs[0].Enabled {
		t.Errorf("in-memory Enabled should follow app_config (false), got true")
	}
	if readPluginConfigEnabled(t, cfgPath) {
		t.Errorf("plugin.json should be healed to enabled=false, still true")
	}
}

// TestLoadAllEnabledConsistentKeepsFile P3-9d：两源一致时不应触发任何回写（文件字节不变）。
func TestLoadAllEnabledConsistentKeepsFile(t *testing.T) {
	root := t.TempDir()
	pluginsDir := filepath.Join(root, "plugins")
	dataDir := filepath.Join(root, "data")
	logger := utils.NewLoggerWithDir(filepath.Join(root, "logs"))
	defer logger.Close()

	appCfg := newMigratedAppConfig(t, dataDir, logger, "demo", false)
	cfgPath := writePluginConfig(t, pluginsDir, "demo", false)
	before, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read plugin.json: %v", err)
	}

	cfgMgr := NewPluginConfigManager(pluginsDir, logger)
	cfgMgr.SetAppConfigManager(appCfg)
	if _, err := cfgMgr.LoadAll(); err != nil {
		t.Fatalf("LoadAll: %v", err)
	}

	after, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read plugin.json: %v", err)
	}
	if string(before) != string(after) {
		t.Errorf("consistent state should not rewrite plugin.json, bytes changed")
	}
}

// TestLoadAllWithoutAppConfigKeepsFile P3-9d 降级：appConfigMgr 未注入时（子进程/纯插件场景），
// plugin.json 的 enabled 仍是唯一来源，不应被改写。
func TestLoadAllWithoutAppConfigKeepsFile(t *testing.T) {
	root := t.TempDir()
	pluginsDir := filepath.Join(root, "plugins")
	logger := utils.NewLoggerWithDir(filepath.Join(root, "logs"))
	defer logger.Close()

	cfgPath := writePluginConfig(t, pluginsDir, "demo", true)

	cfgMgr := NewPluginConfigManager(pluginsDir, logger) // 不注入 appConfigMgr
	configs, err := cfgMgr.LoadAll()
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if len(configs) != 1 || !configs[0].Enabled {
		t.Fatalf("expected single enabled config without app config, got %+v", configs)
	}
	if !readPluginConfigEnabled(t, cfgPath) {
		t.Errorf("plugin.json should stay enabled=true without app_config, changed")
	}
}

// TestLoadConfigEnabledConflictConverges P3-9d：单插件加载路径（LoadConfig）同样执行冲突检测与回写。
func TestLoadConfigEnabledConflictConverges(t *testing.T) {
	root := t.TempDir()
	pluginsDir := filepath.Join(root, "plugins")
	dataDir := filepath.Join(root, "data")
	logger := utils.NewLoggerWithDir(filepath.Join(root, "logs"))
	defer logger.Close()

	appCfg := newMigratedAppConfig(t, dataDir, logger, "demo", true)
	cfgPath := writePluginConfig(t, pluginsDir, "demo", false)

	cfgMgr := NewPluginConfigManager(pluginsDir, logger)
	cfgMgr.SetAppConfigManager(appCfg)

	cfg, err := cfgMgr.LoadConfig("demo")
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if !cfg.Enabled {
		t.Errorf("in-memory Enabled should follow app_config (true), got false")
	}
	if !readPluginConfigEnabled(t, cfgPath) {
		t.Errorf("plugin.json should be healed to enabled=true, still false")
	}
}
