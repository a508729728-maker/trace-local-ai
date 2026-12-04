package plugin

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// ==================== 测试工具 ====================

// buildTestPluginZip 生成最小测试插件包（plugin.json + payload 文件）
func buildTestPluginZip(t *testing.T, manifest map[string]interface{}) []byte {
	t.Helper()
	mj, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("plugin.json")
	if err != nil {
		t.Fatalf("create plugin.json entry: %v", err)
	}
	if _, err := w.Write(mj); err != nil {
		t.Fatalf("write plugin.json: %v", err)
	}
	w2, err := zw.Create("assets/payload.bin")
	if err != nil {
		t.Fatalf("create payload entry: %v", err)
	}
	if _, err := w2.Write(bytes.Repeat([]byte("x"), 1024)); err != nil {
		t.Fatalf("write payload: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip writer: %v", err)
	}
	return buf.Bytes()
}

func le16(b []byte) uint16 { return uint16(b[0]) | uint16(b[1])<<8 }

func le32(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

// corruptZipEntryCRC 破坏指定条目在 central directory 中的 CRC 字段，模拟「打包
// 产物损坏」：主程序解压该条目时报 zip: checksum error（2026-11 智能工坊 v0.3.46
// 导入事故——onnxruntime.dll CRC 错误导致升级失败、插件列表变空——的复现手段）。
// central directory 位于文件尾部：定位 EOCD（PK\x05\x06）→ 读 central directory
// 偏移 → 遍历条目（PK\x01\x02，CRC 位于固定偏移 16，4 字节 LE）。
func corruptZipEntryCRC(t *testing.T, data []byte, entryName string) []byte {
	t.Helper()
	eo := -1
	for i := len(data) - 22; i >= 0; i-- {
		if data[i] == 'P' && data[i+1] == 'K' && data[i+2] == 0x05 && data[i+3] == 0x06 {
			eo = i
			break
		}
	}
	if eo < 0 {
		t.Fatal("EOCD not found")
	}
	cdOff := int(le32(data[eo+16 : eo+20]))
	for off := cdOff; off+46 <= len(data) && le32(data[off:off+4]) == 0x02014b50; {
		nameLen := int(le16(data[off+28 : off+30]))
		if string(data[off+46:off+46+nameLen]) == entryName {
			data[off+16] ^= 0xFF // 破坏 CRC
			return data
		}
		extraLen := int(le16(data[off+30 : off+32]))
		commentLen := int(le16(data[off+32 : off+34]))
		off += 46 + nameLen + extraLen + commentLen
	}
	t.Fatalf("entry %q not found in central directory", entryName)
	return nil
}

func writeTestZipBytes(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "plugin.zip")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write zip: %v", err)
	}
	return path
}

// ==================== verifyZipCRC（升级前置完整性校验） ====================

func TestVerifyZipCRC(t *testing.T) {
	goodZip := buildTestPluginZip(t, map[string]interface{}{
		"id": "vectortest", "version": "2.0.0",
	})

	t.Run("完好包通过", func(t *testing.T) {
		path := writeTestZipBytes(t,goodZip)
		if err := verifyZipCRC(path); err != nil {
			t.Fatalf("expected nil error for intact zip, got %v", err)
		}
	})

	t.Run("条目CRC损坏被拦截", func(t *testing.T) {
		corrupted := corruptZipEntryCRC(t, goodZip, "assets/payload.bin")
		path := writeTestZipBytes(t,corrupted)
		if err := verifyZipCRC(path); err == nil {
			t.Fatal("expected error for corrupted payload entry, got nil")
		}
	})

	t.Run("manifest条目CRC损坏被拦截", func(t *testing.T) {
		corrupted := corruptZipEntryCRC(t, goodZip, "plugin.json")
		path := writeTestZipBytes(t,corrupted)
		if err := verifyZipCRC(path); err == nil {
			t.Fatal("expected error for corrupted plugin.json entry, got nil")
		}
	})

	t.Run("非zip文件被拦截", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "notzip.zip")
		if err := os.WriteFile(path, []byte("this is not a zip"), 0o644); err != nil {
			t.Fatalf("write file: %v", err)
		}
		if err := verifyZipCRC(path); err == nil {
			t.Fatal("expected error for non-zip file, got nil")
		}
	})
}

// ==================== 升级前置校验端到端：损坏包不再破坏注册 ====================

// TestUpgradeLocalPlugin_CorruptZip_KeepsRegistration 复现 2026-11 v0.3.46 导入事故：
// 升级包内条目 CRC 损坏 → 旧实现已停止/注销旧插件后才在解压阶段失败，
// 插件从列表消失（ListPlugins 返回 0 条）；修复后前置 CRC 校验在破坏性动作前拦截，
// 旧注册原地保留。
func TestUpgradeLocalPlugin_CorruptZip_KeepsRegistration(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mp := newMockPlugin("vectortest")
	if err := mgr.RegisterPlugin(mp); err != nil {
		t.Fatalf("RegisterPlugin failed: %v", err)
	}
	entry, ok := mgr.registry.Get("vectortest")
	if !ok {
		t.Fatal("plugin not registered")
	}
	entry.State = StateUnloaded

	// zip 内 plugin.json 完好（manifest 可读、版本更高），payload 条目 CRC 损坏
	//（与真实事故一致：manifest 读取成功、解压阶段才发现损坏）
	zipData := buildTestPluginZip(t, map[string]interface{}{
		"id": "vectortest", "version": "2.0.0",
	})
	zipData = corruptZipEntryCRC(t, zipData, "assets/payload.bin")
	zipPath := writeTestZipBytes(t, zipData)

	manifest := &localManifest{ID: "vectortest", Version: "2.0.0"}
	err := mgr.upgradeLocalPlugin(entry, manifest, zipPath)
	if err == nil {
		t.Fatal("expected upgrade to fail with corrupted zip")
	}

	// 关键断言：前置校验拦截后，旧注册必须原地保留（插件不出现在列表之外）
	if entry2, ok := mgr.registry.Get("vectortest"); !ok {
		t.Fatal("REGRESSION: old registration was removed after failed upgrade (plugin list would be empty)")
	} else if entry2.Plugin != entry.Plugin {
		t.Fatal("registry entry was replaced unexpectedly")
	}
}

// ==================== restoreUpgradeRegistration（升级失败恢复注册） ====================

func writePluginManifest(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	manifest := `{"id":"vectortest","name":"Vector Test","version":"1.0.0","ui_mode":"window"}`
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(manifest), 0o644); err != nil {
		t.Fatalf("write plugin.json: %v", err)
	}
}

func TestRestoreUpgradeRegistration_FromMainDir(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	// 主目录完好（解压失败的典型场景：主目录未被触碰，仅注册被注销）
	writePluginManifest(t, filepath.Join(mgr.configManager.pluginsDir, "vectortest"))

	mgr.restoreUpgradeRegistration("vectortest", true)

	entry, ok := mgr.registry.Get("vectortest")
	if !ok {
		t.Fatal("plugin was not restored to registry")
	}
	if entry.Info == nil {
		t.Fatal("restored entry has no Info")
	}
	if !entry.Info.Enabled {
		t.Errorf("expected Enabled=true (old state), got false")
	}
	if entry.Info.Version != "1.0.0" {
		t.Errorf("expected restored version 1.0.0, got %q", entry.Info.Version)
	}
}

func TestRestoreUpgradeRegistration_FromBakBackup(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	// 主目录缺失、.bak 完好（解压阶段失败且旧目录已备份的场景）
	pluginsDir := mgr.configManager.pluginsDir
	bakDir := filepath.Join(pluginsDir, "vectortest.bak")
	writePluginManifest(t, bakDir)

	mgr.restoreUpgradeRegistration("vectortest", false)

	if _, err := os.Stat(filepath.Join(pluginsDir, "vectortest", "plugin.json")); err != nil {
		t.Fatalf(".bak was not restored to main dir: %v", err)
	}
	if _, err := os.Stat(bakDir); !os.IsNotExist(err) {
		t.Errorf("expected .bak dir to be consumed after restore, stat err=%v", err)
	}
	if _, ok := mgr.registry.Get("vectortest"); !ok {
		t.Fatal("plugin was not restored to registry from .bak")
	}
}

func TestRestoreUpgradeRegistration_AlreadyRegistered(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	mp := registerTestPlugin(t, mgr, "vectortest")
	mgr.restoreUpgradeRegistration("vectortest", false)

	entry, ok := mgr.registry.Get("vectortest")
	if !ok {
		t.Fatal("plugin missing from registry")
	}
	if entry.Plugin != Plugin(mp) {
		t.Fatal("registry entry was replaced despite still being registered")
	}
}

func TestRestoreUpgradeRegistration_NoManifest(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	// 主目录与 .bak 均无效：放弃恢复（不 panic、不注册幽灵条目）
	mgr.restoreUpgradeRegistration("vectortest", false)

	if _, ok := mgr.registry.Get("vectortest"); ok {
		t.Fatal("ghost entry registered without any plugin manifest on disk")
	}
}
