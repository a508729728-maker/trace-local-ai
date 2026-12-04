package pickup

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// newSharedOCRTestRuntime 构造一个模拟主程序托管环境的 Runtime：
// <temp>/plugins/<id>/ 为插件目录，共享 OCR 根目录落在 <temp>/data/ocr_models。
func newSharedOCRTestRuntime(t *testing.T, pluginID string) *Runtime {
	t.Helper()
	root := t.TempDir()
	plugins := filepath.Join(root, "plugins")
	logger := utils.NewLoggerWithDir(t.TempDir())
	t.Cleanup(logger.Close)
	return &Runtime{
		PluginID:   pluginID,
		InternalID: pluginID,
		PluginsDir: plugins,
		PluginDir:  filepath.Join(plugins, pluginID),
		Logger:     logger,
	}
}

// writeLegacyModels 在旧版插件级模型目录写入三件套
func writeLegacyModels(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("MkdirAll(%s) error = %v", dir, err)
	}
	for _, n := range []string{ocrDetModel, ocrRecModel, ocrDictFile} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("model-"+n), 0644); err != nil {
			t.Fatalf("WriteFile(%s) error = %v", n, err)
		}
	}
}

// TestSharedOCRDir 共享目录定位：托管模式落在主程序 data 下，独立裸跑落在 exe 同级
func TestSharedOCRDir(t *testing.T) {
	rt := newSharedOCRTestRuntime(t, "clipboard")
	want := filepath.Join(filepath.Dir(rt.PluginsDir), "data", "ocr_models")
	if got := rt.sharedOCRDir(); got != want {
		t.Errorf("managed sharedOCRDir() = %q, want %q", got, want)
	}

	exeDir := t.TempDir()
	standalone := &Runtime{Standalone: true, PluginsDir: exeDir, PluginID: "clipboard"}
	if got, want := standalone.sharedOCRDir(), filepath.Join(exeDir, "ocr_models"); got != want {
		t.Errorf("standalone sharedOCRDir() = %q, want %q", got, want)
	}
}

// TestMigrateLegacyModels 旧版插件级模型迁移到共享目录，并删除旧副本
func TestMigrateLegacyModels(t *testing.T) {
	rt := newSharedOCRTestRuntime(t, "clipboard")
	legacy := rt.ModelDir()
	writeLegacyModels(t, legacy)

	o := NewOCRService(rt)
	// 迁移前：读取回退旧目录，保证升级后立即可用
	if got := o.readModelDir(ocrEngineMobile); got != legacy {
		t.Fatalf("before migrate readModelDir() = %q, want legacy %q", got, legacy)
	}

	o.migrateLegacyModels()

	shared := o.sharedModelDirForTier(ocrEngineMobile)
	if !tierModelsReady(shared) {
		t.Fatalf("shared model dir not ready after migrate: %s", shared)
	}
	for _, n := range []string{ocrDetModel, ocrRecModel, ocrDictFile} {
		if !fileExists(filepath.Join(shared, n)) {
			t.Errorf("shared model %s missing", n)
		}
		if fileExists(filepath.Join(legacy, n)) {
			t.Errorf("legacy model %s should be removed after migrate", n)
		}
	}
	if got := o.readModelDir(ocrEngineMobile); got != shared {
		t.Errorf("after migrate readModelDir() = %q, want shared %q", got, shared)
	}
}

// TestMigrateSkipsWhenSharedReady 共享目录已就绪时迁移不覆盖、不报错
func TestMigrateSkipsWhenSharedReady(t *testing.T) {
	rt := newSharedOCRTestRuntime(t, "screenshot")
	writeLegacyModels(t, rt.ModelDir())

	o := NewOCRService(rt)
	shared := o.sharedModelDirForTier(ocrEngineMobile)
	writeLegacyModels(t, shared)
	// 共享目录内容作为权威版本（旧目录内容不同也不应覆盖）
	if err := os.WriteFile(filepath.Join(shared, ocrDictFile), []byte("shared-dict"), 0644); err != nil {
		t.Fatal(err)
	}

	o.migrateLegacyModels()

	data, err := os.ReadFile(filepath.Join(shared, ocrDictFile))
	if err != nil {
		t.Fatalf("ReadFile(shared dict) error = %v", err)
	}
	if string(data) != "shared-dict" {
		t.Errorf("shared dict overwritten: %q", string(data))
	}
}

// TestLoadOCREngineSharedAndMigrate 引擎选择：共享配置优先，旧版插件级配置自动迁移
func TestLoadOCREngineSharedAndMigrate(t *testing.T) {
	rt := newSharedOCRTestRuntime(t, "clipboard")

	// 无任何配置：默认 mobile，且不是用户显式选择
	if got := rt.LoadOCREngine(); got != ocrEngineMobile {
		t.Errorf("default engine = %q, want mobile", got)
	}
	if rt.EngineExplicitlySet() {
		t.Error("EngineExplicitlySet() = true, want false without config")
	}

	// 旧版插件级配置：读取并迁移到共享目录
	if err := os.MkdirAll(rt.ConfigDir(), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rt.ConfigDir(), ocrEngineFile), []byte(`{"engine":"server"}`), 0644); err != nil {
		t.Fatal(err)
	}
	if got := rt.LoadOCREngine(); got != ocrEngineServer {
		t.Errorf("legacy engine = %q, want server", got)
	}
	if !fileExists(rt.sharedOCREnginePath()) {
		t.Fatal("legacy engine config should be migrated to shared dir")
	}

	// 共享配置优先：直接改共享文件，所有插件读到同一值
	if err := os.WriteFile(rt.sharedOCREnginePath(), []byte(`{"engine":"cloud"}`), 0644); err != nil {
		t.Fatal(err)
	}
	if got := rt.LoadOCREngine(); got != ocrEngineCloud {
		t.Errorf("shared engine = %q, want cloud", got)
	}
	if !rt.EngineExplicitlySet() {
		t.Error("EngineExplicitlySet() = false, want true with shared config")
	}
}

// TestSaveOCREngineWritesShared 保存引擎选择写共享目录，另一个插件进程读取一致
func TestSaveOCREngineWritesShared(t *testing.T) {
	rtA := newSharedOCRTestRuntime(t, "screenshot")
	if err := rtA.SaveOCREngine(ocrEngineServer); err != nil {
		t.Fatalf("SaveOCREngine() error = %v", err)
	}

	// 模拟另一个插件进程读取同一共享配置
	rtB := &Runtime{
		PluginID:   "clipboard",
		PluginsDir: rtA.PluginsDir,
		PluginDir:  filepath.Join(rtA.PluginsDir, "clipboard"),
		Logger:     rtA.Logger,
	}
	if got := rtB.LoadOCREngine(); got != ocrEngineServer {
		t.Errorf("shared engine = %q, want server", got)
	}
}
