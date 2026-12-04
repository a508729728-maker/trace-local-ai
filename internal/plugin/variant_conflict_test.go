package plugin

import (
	"archive/zip"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// writeVariantTestZip 生成用于变体探测的最小插件包（plugin.json + 可选全量版资产）
func writeVariantTestZip(t *testing.T, path, manifest string, fullAssets bool) {
	t.Helper()

	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	defer f.Close()

	zw := zip.NewWriter(f)
	w, err := zw.Create("plugin.json")
	if err != nil {
		t.Fatalf("create plugin.json entry: %v", err)
	}
	if _, err := w.Write([]byte(manifest)); err != nil {
		t.Fatalf("write plugin.json: %v", err)
	}
	if fullAssets {
		w, err = zw.Create("bin/ffmpeg.exe")
		if err != nil {
			t.Fatalf("create ffmpeg entry: %v", err)
		}
		if _, err := w.Write([]byte("stub")); err != nil {
			t.Fatalf("write ffmpeg: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip writer: %v", err)
	}
}

// TestDetectVariantFromDir 历史包（无 variant 声明）按目录内全量版资产探测变体
func TestDetectVariantFromDir(t *testing.T) {
	dir := t.TempDir()
	if got := detectVariantFromDir(dir); got != "" {
		t.Fatalf("empty dir variant = %q, want unknown", got)
	}

	// ffmpeg 命中全量版
	binDir := filepath.Join(dir, "withFfmpeg", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "ffmpeg.exe"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := detectVariantFromDir(filepath.Join(dir, "withFfmpeg")); got != VariantFull {
		t.Fatalf("dir with ffmpeg variant = %s, want full", got)
	}

	// ggml 模型命中全量版
	modelDir := filepath.Join(dir, "withGgml", "models")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelDir, "ggml-small.bin"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := detectVariantFromDir(filepath.Join(dir, "withGgml")); got != VariantFull {
		t.Fatalf("dir with ggml variant = %s, want full", got)
	}

	// 轻量版按需下载的 BGE 模型不能作为全量版判据，且不足以判定变体归属
	bgeDir := filepath.Join(dir, "lite", "models", "bge")
	if err := os.MkdirAll(bgeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bgeDir, "model_quantized.onnx"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := detectVariantFromDir(filepath.Join(dir, "lite")); got != "" {
		t.Fatalf("dir with on-demand BGE model variant = %q, want unknown", got)
	}
}

// TestReadLocalZipManifest_Variant 变体归属：显式声明优先，历史包按 zip 内全量资产探测
func TestReadLocalZipManifest_Variant(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name         string
		manifest     string
		fullAssets   bool
		wantVariant  string
		wantDeclared bool
	}{
		{
			name:         "历史轻量包（无声明无资产）",
			manifest:     `{"id":"vector","version":"0.3.43"}`,
			wantVariant:  VariantLite,
			wantDeclared: false,
		},
		{
			name:         "历史全量包（无声明含资产）",
			manifest:     `{"id":"vector","version":"0.3.43"}`,
			fullAssets:   true,
			wantVariant:  VariantFull,
			wantDeclared: false,
		},
		{
			name:         "显式声明轻量版（即便含资产也以声明为准）",
			manifest:     `{"id":"vector","version":"0.3.43","variant":"lite"}`,
			fullAssets:   true,
			wantVariant:  VariantLite,
			wantDeclared: true,
		},
		{
			name:         "显式声明全量版",
			manifest:     `{"id":"vector","version":"0.3.43","variant":"full"}`,
			wantVariant:  VariantFull,
			wantDeclared: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			zipPath := filepath.Join(dir, strings.ReplaceAll(tc.name, "/", "_")+".zip")
			writeVariantTestZip(t, zipPath, tc.manifest, tc.fullAssets)

			manifest, err := readLocalZipManifest(zipPath)
			if err != nil {
				t.Fatalf("readLocalZipManifest: %v", err)
			}
			if manifest.variantDeclared != tc.wantDeclared {
				t.Fatalf("variantDeclared = %v, want %v", manifest.variantDeclared, tc.wantDeclared)
			}
			if got := manifest.effectiveVariant(); got != tc.wantVariant {
				t.Fatalf("effectiveVariant = %s, want %s", got, tc.wantVariant)
			}
		})
	}
}

// TestCheckVariantConflictAgainst 全量版与轻量版互斥：同变体放行，换变体拒绝
func TestCheckVariantConflictAgainst(t *testing.T) {
	mgr := NewManager(t.TempDir(), utils.NewLogger())
	defer mgr.Shutdown()

	if err := mgr.checkVariantConflictAgainst(nil, VariantLite); err != nil {
		t.Fatalf("未安装时应放行: %v", err)
	}

	mp := newMockPlugin("vector")
	if err := mgr.registry.Register(mp, &PluginInfo{
		ID: "vector", Name: "智能工坊", Version: "0.3.43", Variant: VariantFull,
	}); err != nil {
		t.Fatalf("register: %v", err)
	}
	entry, ok := mgr.registry.Get("vector")
	if !ok {
		t.Fatal("entry not found after register")
	}

	if err := mgr.checkVariantConflictAgainst(entry, VariantFull); err != nil {
		t.Fatalf("同变体应放行: %v", err)
	}
	err := mgr.checkVariantConflictAgainst(entry, VariantLite)
	if err == nil {
		t.Fatal("已装全量版时安装轻量版应被拒绝")
	}
	if !strings.Contains(err.Error(), "二选一") {
		t.Fatalf("错误提示应说明二选一限制: %v", err)
	}

	// 反向：已装轻量版时安装全量版同样拒绝
	mpLite := newMockPlugin("vector-lite")
	if err := mgr.registry.Register(mpLite, &PluginInfo{
		ID: "vector-lite", Name: "智能工坊轻量", Version: "0.3.43", Variant: VariantLite,
	}); err != nil {
		t.Fatalf("register lite: %v", err)
	}
	liteEntry, _ := mgr.registry.Get("vector-lite")
	if err := mgr.checkVariantConflictAgainst(liteEntry, VariantFull); err == nil {
		t.Fatal("已装轻量版时安装全量版应被拒绝")
	}
	if err := mgr.checkVariantConflictAgainst(liteEntry, VariantLite); err != nil {
		t.Fatalf("轻量版同变体升级应放行: %v", err)
	}
}

// TestInstalledVariantOf_UnknownDoesNotBlock 历史包无 variant 声明时的判定：
// 目录含全量版资产 → 全量版；无资产 → 无法判定，不能误拦单变体插件（如剪贴板）的安装
func TestInstalledVariantOf_UnknownDoesNotBlock(t *testing.T) {
	pluginsDir := t.TempDir()
	mgr := NewManager(pluginsDir, utils.NewLogger())
	defer mgr.Shutdown()

	// 单变体插件场景：目录只有本体，无任何全量版资产
	dir := filepath.Join(pluginsDir, "clipboard")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	clip := newMockPlugin("clipboard")
	if err := mgr.registry.Register(clip, &PluginInfo{ID: "clipboard", Name: "剪贴板", Version: "0.1.14"}); err != nil {
		t.Fatalf("register: %v", err)
	}
	clipEntry, _ := mgr.registry.Get("clipboard")
	if got := mgr.installedVariantOf(clipEntry); got != "" {
		t.Fatalf("installedVariantOf = %q, want unknown", got)
	}
	if err := mgr.checkVariantConflictAgainst(clipEntry, VariantFull); err != nil {
		t.Fatalf("无法判定变体时不应阻断安装: %v", err)
	}

	// 历史全量包场景：目录含 ffmpeg，判为全量版并拒绝装轻量版
	fullDir := filepath.Join(pluginsDir, "vector", "bin")
	if err := os.MkdirAll(fullDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fullDir, "ffmpeg.exe"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	vec := newMockPlugin("vector")
	if err := mgr.registry.Register(vec, &PluginInfo{ID: "vector", Name: "智能工坊", Version: "0.3.43"}); err != nil {
		t.Fatalf("register vector: %v", err)
	}
	vecEntry, _ := mgr.registry.Get("vector")
	if got := mgr.installedVariantOf(vecEntry); got != VariantFull {
		t.Fatalf("installedVariantOf = %q, want full", got)
	}
	if err := mgr.checkVariantConflictAgainst(vecEntry, VariantLite); err == nil {
		t.Fatal("历史全量版安装轻量版应被拒绝")
	}
	if err := mgr.checkVariantConflictAgainst(vecEntry, VariantFull); err != nil {
		t.Fatalf("同变体升级应放行: %v", err)
	}
}

// TestResolveRowInstalledVariant 商城卡片「已安装/锁定」状态的变体归位：
// 装了轻量版（历史包未声明 variant、目录无全量版资产）时，轻量版卡必须显示已安装，
// 全量版卡必须被判定为另一变体（前端据此锁定），不能反着来。
func TestResolveRowInstalledVariant(t *testing.T) {
	cases := []struct {
		name         string
		detected     string
		rowVariant   string
		multiVariant bool
		want         string
	}{
		{"历史轻量版装在了轻量版行", "", VariantLite, true, VariantLite},
		{"历史轻量版装在了全量版行", "", VariantFull, true, VariantLite},
		{"历史全量版（资产可探测）", VariantFull, VariantFull, true, VariantFull},
		{"声明的轻量版", VariantLite, VariantLite, true, VariantLite},
		{"单变体插件（剪贴板）", "", VariantFull, false, VariantFull},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := resolveRowInstalledVariant(c.detected, c.rowVariant, c.multiVariant)
			if got != c.want {
				t.Fatalf("resolveRowInstalledVariant(%q,%q,%v) = %q, want %q",
					c.detected, c.rowVariant, c.multiVariant, got, c.want)
			}
		})
	}

	// 场景回归：历史轻量版 + 商城有全量/轻量两行 → 轻量行已安装、全量行互斥
	lightInstalled := resolveRowInstalledVariant("", VariantLite, true) == VariantLite
	fullConflict := resolveRowInstalledVariant("", VariantFull, true) != VariantFull
	if !lightInstalled || !fullConflict {
		t.Fatalf("历史轻量版场景错位：lightInstalled=%v fullConflict=%v", lightInstalled, fullConflict)
	}
}

// TestStoreCatalogVariantStates 端到端校验商城卡片状态：
// 真实 HTTP 列表接口 → fetchCloudCatalog → StoreItem，覆盖历史轻量版 / 历史全量版 / 声明变体 / 单变体插件。
func TestStoreCatalogVariantStates(t *testing.T) {
	const vectorRows = `[
		{"id":7,"name":"智能工坊","author":"合橱瑰","latestVersion":"0.3.43","variant":"full","file_size":898735826},
		{"id":7,"name":"智能工坊","author":"合橱瑰","latestVersion":"0.3.43","variant":"lite","file_size":13268562}
	]`
	const clipboardRows = `[{"id":9,"name":"剪贴板","author":"合橱瑰","latestVersion":"0.1.14"}]`

	run := func(t *testing.T, pluginsDir string, register func(*Manager), rows string) map[string]StoreItem {
		t.Helper()
		mgr := NewManager(pluginsDir, utils.NewLogger())
		defer mgr.Shutdown()
		register(mgr)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/plugins" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true,"message":"ok","data":{"list":` + rows + `,"total":2}}`))
		}))
		defer srv.Close()
		mgr.SetMarketplaceConfig(srv.URL, filepath.Join(pluginsDir, "marketplace"))

		byVariant := make(map[string]StoreItem, 2)
		for _, it := range mgr.GetStoreCatalog() {
			byVariant[it.Variant] = *it
		}
		return byVariant
	}

	t.Run("历史轻量版未声明variant", func(t *testing.T) {
		dir := t.TempDir()
		byVariant := run(t, dir, func(mgr *Manager) {
			if err := os.MkdirAll(filepath.Join(dir, "vector"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := mgr.registry.Register(newMockPlugin("vector"), &PluginInfo{
				ID: "vector", Name: "智能工坊", Version: "0.3.40",
			}); err != nil {
				t.Fatalf("register: %v", err)
			}
		}, vectorRows)

		lite, ok := byVariant[VariantLite]
		if !ok {
			t.Fatal("商城缺少轻量版行")
		}
		if !lite.Installed || lite.InstalledVariant != VariantLite {
			t.Fatalf("轻量版行应显示已安装: installed=%v installedVariant=%q",
				lite.Installed, lite.InstalledVariant)
		}
		if lite.Version != "0.3.40" {
			t.Fatalf("已安装时版本应展示本地版本，got %q", lite.Version)
		}

		full, ok := byVariant[VariantFull]
		if !ok {
			t.Fatal("商城缺少全量版行")
		}
		if full.Installed {
			t.Fatal("装了轻量版时全量版不应显示已安装")
		}
		if full.InstalledVariant != VariantLite {
			t.Fatalf("全量版行应标记本地已装轻量版（前端据此锁定），got %q", full.InstalledVariant)
		}
	})

	t.Run("历史全量版含资产", func(t *testing.T) {
		dir := t.TempDir()
		byVariant := run(t, dir, func(mgr *Manager) {
			if err := os.MkdirAll(filepath.Join(dir, "vector", "bin"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "vector", "bin", "ffmpeg.exe"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := mgr.registry.Register(newMockPlugin("vector"), &PluginInfo{
				ID: "vector", Name: "智能工坊", Version: "0.3.40",
			}); err != nil {
				t.Fatalf("register: %v", err)
			}
		}, vectorRows)

		if full := byVariant[VariantFull]; !full.Installed || full.InstalledVariant != VariantFull {
			t.Fatalf("全量版行应显示已安装: installed=%v installedVariant=%q",
				full.Installed, full.InstalledVariant)
		}
		if lite := byVariant[VariantLite]; lite.Installed || lite.InstalledVariant != VariantFull {
			t.Fatalf("轻量版行应被锁定: installed=%v installedVariant=%q",
				lite.Installed, lite.InstalledVariant)
		}
	})

	t.Run("声明轻量版variant", func(t *testing.T) {
		dir := t.TempDir()
		byVariant := run(t, dir, func(mgr *Manager) {
			if err := os.MkdirAll(filepath.Join(dir, "vector"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := mgr.registry.Register(newMockPlugin("vector"), &PluginInfo{
				ID: "vector", Name: "智能工坊", Version: "0.3.43", Variant: VariantLite,
			}); err != nil {
				t.Fatalf("register: %v", err)
			}
		}, vectorRows)

		if lite := byVariant[VariantLite]; !lite.Installed {
			t.Fatal("声明轻量版时应显示已安装")
		}
		if full := byVariant[VariantFull]; full.Installed || full.InstalledVariant != VariantLite {
			t.Fatalf("全量版行应被锁定: installed=%v installedVariant=%q",
				full.Installed, full.InstalledVariant)
		}
	})

	t.Run("单变体插件历史包", func(t *testing.T) {
		dir := t.TempDir()
		byVariant := run(t, dir, func(mgr *Manager) {
			if err := os.MkdirAll(filepath.Join(dir, "clipboard"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := mgr.registry.Register(newMockPlugin("clipboard"), &PluginInfo{
				ID: "clipboard", Name: "剪贴板", Version: "0.1.14",
			}); err != nil {
				t.Fatalf("register: %v", err)
			}
		}, clipboardRows)

		row, ok := byVariant[VariantFull]
		if !ok {
			t.Fatal("商城缺少剪贴板行")
		}
		if !row.Installed || row.InstalledVariant != VariantFull {
			t.Fatalf("单变体插件已安装应显示已安装: installed=%v installedVariant=%q",
				row.Installed, row.InstalledVariant)
		}
	})
}

// TestNormalizeStoreNameStripsVariantSuffix 商城名带变体后缀时须归一到本地主名，
// 否则已安装插件在商城永远查不到，表现为「装完还能再装」并允许降级覆盖。
func TestNormalizeStoreNameStripsVariantSuffix(t *testing.T) {
	cases := map[string]string{
		"智能工坊(轻量版）":   "智能工坊", // 商城历史数据括号半/全角混用
		"智能工坊（全量版）":   "智能工坊",
		"智能工坊 (Lite)": "智能工坊",
		"桌面笔记（轻量版）":   "笔记", // 变体后缀 + 命名差异别名需叠加生效
		"剪贴板":         "剪贴板",
	}
	for in, want := range cases {
		if got := normalizeStoreName(in); got != want {
			t.Errorf("normalizeStoreName(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestVariantFromStoreName 云端 variant 字段与名称冲突时，按名称后缀纠偏。
func TestVariantFromStoreName(t *testing.T) {
	cases := map[string]string{
		"智能工坊(轻量版）":         VariantLite,
		"智能工坊（全量版）":         VariantFull,
		"智能工坊":              "",
		"HoloMedia媒体库(测试版）": "",
	}
	for in, want := range cases {
		if got := variantFromStoreName(in); got != want {
			t.Errorf("variantFromStoreName(%q) = %q, want %q", in, got, want)
		}
	}
}
