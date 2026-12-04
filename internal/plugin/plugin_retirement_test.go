package plugin

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// newRetireTestManager 构建最小 Manager（仅文件系统判定，无需注册插件）
func newRetireTestManager(t *testing.T) (*Manager, string) {
	t.Helper()
	dir := t.TempDir()
	logger := utils.NewLoggerWithDir(filepath.Join(dir, "logs"))
	t.Cleanup(func() { logger.Close() }) // Windows 下先释放日志句柄再清理 TempDir
	return NewManager(dir, logger), dir
}

// TestHasRetirableData 卸载确认框的留存判定：白名单目录存在且非空才算可留存
// （pickup 类 Runtime 初始化会无条件创建 model 空目录，空目录不能算有数据）
func TestHasRetirableData(t *testing.T) {
	m, dir := newRetireTestManager(t)

	// 空插件目录（如剪贴板等工具类插件）：无可留存数据
	if m.HasRetirableData("clipboard") {
		t.Error("empty plugin dir: HasRetirableData = true, want false")
	}

	// Runtime 无条件创建的空 model 目录不算（模拟 pickup Init() 行为）
	_ = os.MkdirAll(filepath.Join(dir, "clipboard", "model"), 0755)
	if m.HasRetirableData("clipboard") {
		t.Error("empty model dir: HasRetirableData = true, want false")
	}

	// 非白名单目录不算
	_ = os.MkdirAll(filepath.Join(dir, "vector", "plugin_config"), 0755)
	if m.HasRetirableData("vector") {
		t.Error("non-whitelist dir only: HasRetirableData = true, want false")
	}

	// 白名单目录有内容才命中（vector_storage）
	_ = os.MkdirAll(filepath.Join(dir, "vector", "vector_storage"), 0755)
	_ = os.WriteFile(filepath.Join(dir, "vector", "vector_storage", "col.tar"), []byte("x"), 0644)
	if !m.HasRetirableData("vector") {
		t.Error("vector_storage non-empty: HasRetirableData = false, want true")
	}

	// 白名单目录有内容才命中（model）
	_ = os.WriteFile(filepath.Join(dir, "vector", "model", "embed.onnx"), []byte("x"), 0644)
	if !m.HasRetirableData("vector") {
		t.Error("model non-empty: HasRetirableData = false, want true")
	}

	// 同名文件不算（白名单仅收录目录）
	filePlugin := filepath.Join(dir, "fake")
	_ = os.MkdirAll(filePlugin, 0755)
	_ = os.WriteFile(filepath.Join(filePlugin, "model"), []byte("not a dir"), 0644)
	if m.HasRetirableData("fake") {
		t.Error("model is a file: HasRetirableData = true, want false")
	}
}

// TestRetirePluginDataKeepsWhitelistedDirs 留存必须覆盖全部白名单目录：
// 历史遗漏 runtime_cache_rag（知识库文档/chunks）导致「保留数据」后知识库仍被删除
func TestRetirePluginDataKeepsWhitelistedDirs(t *testing.T) {
	m, dir := newRetireTestManager(t)

	pluginDir := filepath.Join(dir, "vector")
	for _, name := range []string{"vector_storage", "runtime_cache_rag", "plugin_config"} {
		_ = os.MkdirAll(filepath.Join(pluginDir, name), 0755)
	}
	_ = os.MkdirAll(filepath.Join(pluginDir, "model"), 0755)
	_ = os.WriteFile(filepath.Join(pluginDir, "vector_storage", "files.lance"), []byte("v"), 0644)
	_ = os.WriteFile(filepath.Join(pluginDir, "runtime_cache_rag", "vector_index.json"), []byte("{}"), 0644)
	_ = os.WriteFile(filepath.Join(pluginDir, "model", "embed.onnx"), []byte("m"), 0644)
	_ = os.WriteFile(filepath.Join(pluginDir, "plugin_config", "keep.json"), []byte("{}"), 0644)

	destDir, moved, err := m.retirePluginData("vector")
	if err != nil {
		t.Fatalf("retirePluginData failed: %v", err)
	}
	if destDir == "" {
		t.Fatal("retirePluginData returned empty destDir, want _retired entry")
	}
	if len(moved) != 3 {
		t.Fatalf("moved = %v, want 3 whitelisted dirs (vector_storage/runtime_cache_rag/model)", moved)
	}
	for _, name := range []string{"vector_storage", "runtime_cache_rag", "model"} {
		if st, err := os.Stat(filepath.Join(destDir, name)); err != nil || !st.IsDir() {
			t.Errorf("%s not retired to %s", name, destDir)
		}
		if _, err := os.Stat(filepath.Join(pluginDir, name)); !os.IsNotExist(err) {
			t.Errorf("%s still exists in plugin dir after retire", name)
		}
	}
	// 非白名单目录留在插件目录，随卸载删除
	if _, err := os.Stat(filepath.Join(pluginDir, "plugin_config", "keep.json")); err != nil {
		t.Error("non-whitelisted dir should stay in plugin dir")
	}
	// 归属元数据：重装换键后仍可匹配恢复
	if _, err := os.Stat(filepath.Join(destDir, retiredMetaFile)); err != nil {
		t.Errorf("retired meta not written: %v", err)
	}
}

// TestRetirePluginDataNoData 无白名单数据时不留空暂存目录
func TestRetirePluginDataNoData(t *testing.T) {
	m, dir := newRetireTestManager(t)

	pluginDir := filepath.Join(dir, "clipboard")
	_ = os.MkdirAll(filepath.Join(pluginDir, "plugin_config"), 0755)

	destDir, moved, err := m.retirePluginData("clipboard")
	if err != nil {
		t.Fatalf("retirePluginData failed: %v", err)
	}
	if destDir != "" || len(moved) != 0 {
		t.Errorf("destDir=%q moved=%v, want empty", destDir, moved)
	}
	if entries, err := os.ReadDir(filepath.Join(dir, retiredRootName)); err == nil && len(entries) > 0 {
		t.Errorf("empty _retired root should hold no entry, got %d", len(entries))
	}
}

// TestRestoreRetiredDataRoundTrip 留存 -> 重装 -> 恢复闭环：知识库与向量索引必须回来
func TestRestoreRetiredDataRoundTrip(t *testing.T) {
	m, dir := newRetireTestManager(t)

	pluginDir := filepath.Join(dir, "vector")
	_ = os.MkdirAll(filepath.Join(pluginDir, "vector_storage"), 0755)
	_ = os.MkdirAll(filepath.Join(pluginDir, "runtime_cache_rag", "kb_1"), 0755)
	_ = os.WriteFile(filepath.Join(pluginDir, "runtime_cache_rag", "kb_1", "vector_index.json"), []byte("{}"), 0644)

	if _, _, err := m.retirePluginData("vector"); err != nil {
		t.Fatalf("retirePluginData failed: %v", err)
	}
	// 模拟卸载删除插件目录后重装：新目录为空
	_ = os.RemoveAll(pluginDir)
	_ = os.MkdirAll(pluginDir, 0755)

	if err := m.RestoreRetiredData("vector"); err != nil {
		t.Fatalf("RestoreRetiredData failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(pluginDir, "runtime_cache_rag", "kb_1", "vector_index.json")); err != nil {
		t.Error("runtime_cache_rag (knowledge base) not restored")
	}
	if _, err := os.Stat(filepath.Join(pluginDir, "vector_storage")); err != nil {
		t.Error("vector_storage not restored")
	}
}
