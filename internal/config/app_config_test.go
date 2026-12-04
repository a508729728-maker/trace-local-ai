package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// testLogger 使用独立日志目录（不复用 t.TempDir：logger 持有打开的文件句柄，Windows 下会阻止清理）。
func testLogger() *utils.Logger {
	return utils.NewLoggerWithDir(filepath.Join(os.TempDir(), "hechugui-xunji-test-logs"))
}

// TestMigratePluginLifecycle 校验 schema v1 → v2 的意图迁移映射与幂等性。
func TestMigratePluginLifecycle(t *testing.T) {
	dir := t.TempDir()
	logger := testLogger()

	// 旧版配置：false 值必须显式写出（bool 零值会被 omitempty 以外的字段保留）
	raw := `{
  "version": 1,
  "plugins": {
    "manual-stopped": {"enabled": true, "manual_stop": true},
    "running": {"enabled": true, "manual_stop": false},
    "never-enabled": {"enabled": false, "manual_stop": false},
    "stopped-only": {"enabled": false, "manual_stop": true}
  }
}`
	if err := os.WriteFile(filepath.Join(dir, "app_config.json"), []byte(raw), 0644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	mgr := NewAppConfigManager(dir, logger)
	if err := mgr.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}

	cfg := mgr.GetConfig()
	if cfg.Version != configSchemaVersion {
		t.Fatalf("version = %d, want %d", cfg.Version, configSchemaVersion)
	}

	cases := map[string]string{
		"manual-stopped": IntentStopped, // 手动停止最高优先级
		"running":        IntentRunning,  // 启用且未手动停止 → 恢复意图
		"never-enabled":  IntentNone,     // 旧数据无法区分「从未启用 / 用户禁用」→ 保守 none
		"stopped-only":   IntentStopped,
	}
	for id, want := range cases {
		if got := mgr.GetPluginRunningIntent(id); got != want {
			t.Errorf("%s intent = %q, want %q", id, got, want)
		}
	}

	// 幂等：再次 Load 不改变已迁移结果，也不会重复改写
	if err := mgr.Load(); err != nil {
		t.Fatalf("second Load: %v", err)
	}
	if got := mgr.GetPluginRunningIntent("running"); got != IntentRunning {
		t.Errorf("after second Load intent = %q, want %q", got, IntentRunning)
	}
}

// TestPluginBlockedRoundTrip 校验待配置抑制位与生命周期的正交读写（false 时清空原因）。
func TestPluginBlockedRoundTrip(t *testing.T) {
	mgr := NewAppConfigManager(t.TempDir(), testLogger())
	if err := mgr.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}

	mgr.SetPluginBlocked("vector", true, "本地模型未下载")
	if blocked, reason := mgr.GetPluginBlocked("vector"); !blocked || reason != "本地模型未下载" {
		t.Fatalf("blocked = %v, reason = %q", blocked, reason)
	}

	mgr.SetPluginBlocked("vector", false, "")
	if blocked, reason := mgr.GetPluginBlocked("vector"); blocked || reason != "" {
		t.Fatalf("after clear: blocked = %v, reason = %q", blocked, reason)
	}

	mgr.SetPluginRunningIntent("vector", IntentRunning)
	mgr.ClearPluginLifecycle("vector")
	if got := mgr.GetPluginRunningIntent("vector"); got != IntentNone {
		t.Fatalf("intent after clear = %q, want %q", got, IntentNone)
	}
}
