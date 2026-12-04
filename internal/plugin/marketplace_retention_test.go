package plugin

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestCleanTrashDir_KeepNewestAndExpireOld 回收站清理：每插件保留最近 3 份，且超过 7 天的备份一律删除
func TestCleanTrashDir_KeepNewestAndExpireOld(t *testing.T) {
	m, dir := newRetireTestManager(t)
	trash := filepath.Join(dir, trashDirName)

	// 归档备份是目录（插件目录整体重命名），此处同样建目录以覆盖真实形态
	mkBackup := func(name string, age time.Duration) {
		p := filepath.Join(trash, name)
		if err := os.MkdirAll(p, 0755); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
		ts := time.Now().Add(-age)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatalf("chtimes %s: %v", p, err)
		}
	}
	mkBackup("notes_1.bak", 10*24*time.Hour) // 超期
	mkBackup("notes_2.bak", 5*24*time.Hour)  // 超量（第 4 新）
	mkBackup("notes_3.bak", 4*24*time.Hour)
	mkBackup("notes_4.bak", 3*24*time.Hour)
	mkBackup("notes_5.bak", 2*24*time.Hour)
	mkBackup("vector_1.bak", 30*24*time.Hour) // 数量未超限但超期

	m.cleanTrashDir()

	for _, name := range []string{"notes_1.bak", "notes_2.bak", "vector_1.bak"} {
		if _, err := os.Stat(filepath.Join(trash, name)); !os.IsNotExist(err) {
			t.Errorf("%s should be removed, err=%v", name, err)
		}
	}
	for _, name := range []string{"notes_3.bak", "notes_4.bak", "notes_5.bak"} {
		if _, err := os.Stat(filepath.Join(trash, name)); err != nil {
			t.Errorf("%s should be kept: %v", name, err)
		}
	}
}

// TestRestorePluginUserData_FallbackUnlistedDir 升级恢复：白名单目录 + 未列入清单的目录都要迁回，
// 新包已自带同名目录时以新包为准（不能用旧数据覆盖新版本）
func TestRestorePluginUserData_FallbackUnlistedDir(t *testing.T) {
	m, dir := newRetireTestManager(t)
	pluginDir := filepath.Join(dir, "vector")
	bak := pluginDir + ".bak"

	writeFile := func(path, content string) {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatalf("mkdir for %s: %v", path, err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	writeFile(filepath.Join(bak, "runtime_cache_rag", "kb_1", "doc.json"), "{}") // 白名单
	writeFile(filepath.Join(bak, "custom_data", "state.db"), "db")               // 未列入清单（兜底）
	writeFile(filepath.Join(bak, "runtime_cache", "old.txt"), "old")             // 新包已有同名目录
	writeFile(filepath.Join(pluginDir, "runtime_cache", "new.txt"), "new")

	if err := m.restorePluginUserData("vector"); err != nil {
		t.Fatalf("restorePluginUserData: %v", err)
	}
	for _, p := range []string{
		filepath.Join(pluginDir, "runtime_cache_rag", "kb_1", "doc.json"),
		filepath.Join(pluginDir, "custom_data", "state.db"),
		filepath.Join(pluginDir, "runtime_cache", "new.txt"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("expected restored %s: %v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(pluginDir, "runtime_cache", "old.txt")); err == nil {
		t.Error("new package dir should win, old.txt must not be restored")
	}
}
