package file_source

import "testing"

// TestIsIgnoredExtBinaryAlignment 扫描器扩展名黑名单与监控事件 PathFilter（defaultSkipExts）
// 对齐：浅层安装目录（如 D:\Trae CN\）的 .exe/.dll/.lib/.so 不再被全量扫描写入元数据库。
// .so 原先两道闸（扫描器/监控过滤器）均缺失，属本次对齐补齐项。
func TestIsIgnoredExtBinaryAlignment(t *testing.T) {
	blocked := []string{
		// 二进制/系统产物（defaultSkipExts 口径）
		".exe", ".dll", ".so", ".lib", ".sys", ".msi", ".bin", ".dat", ".pak", ".pdb", ".obj", ".iso",
		// 临时文件类（扫描器原有口径，回归保护）
		".tmp", ".bak", ".log", ".swp",
	}
	for _, ext := range blocked {
		if !isIgnoredExt(ext) {
			t.Errorf("isIgnoredExt(%q) = false, want true", ext)
		}
	}

	kept := []string{".go", ".md", ".docx", ".xlsx", ".pdf", ".pptx", ".png", ".mp4", ".zip", ""}
	for _, ext := range kept {
		if isIgnoredExt(ext) {
			t.Errorf("isIgnoredExt(%q) = true, want false", ext)
		}
	}
}

// TestIsExcludedDirCacheSegments v0.9.6 起缓存目录段整体排除（段精确匹配、大小写不敏感），
// 与 media 插件（holomedia defaultExcludeDirs）语义对齐
func TestIsExcludedDirCacheSegments(t *testing.T) {
	excluded := []string{"cache", "Cache", "CACHE", "caches", "Code Cache", "GPUCache", "cache2", "ShaderCache", ".cache"}
	for _, name := range excluded {
		if !isExcludedDir(name) {
			t.Errorf("isExcludedDir(%q) = false, want true", name)
		}
	}

	kept := []string{"mycachefiles", "cache_backup2025", "scenery"}
	for _, name := range kept {
		if isExcludedDir(name) {
			t.Errorf("isExcludedDir(%q) = true, want false", name)
		}
	}
}

// TestIsExcludedDirDeveloperCaches v0.9.14 起应用数据与开发者工具链缓存整体排除
func TestIsExcludedDirDeveloperCaches(t *testing.T) {
	excluded := []string{"AppData", "appdata", ".android", ".trae", ".trae-cn", ".gradle", ".m2", ".cargo", ".rustup", ".nuget", ".pub-cache", "testdata"}
	for _, name := range excluded {
		if !isExcludedDir(name) {
			t.Errorf("isExcludedDir(%q) = false, want true", name)
		}
	}
}

// TestIsExcludedPathGoModules GOPATH 包缓存（源码/压缩包）不做文件索引
func TestIsExcludedPathGoModules(t *testing.T) {
	for _, p := range []string{
		`C:\Users\demo\go\pkg\mod\github.com\foo\bar@v1.0.0\a.go`,
		`D:\gopath\pkg\cachedata`,
	} {
		if !isExcludedPath(p) {
			t.Errorf("isExcludedPath(%q) = false, want true", p)
		}
	}
}

// TestIsDeepResourceDir 安装包内嵌的深层 resources 目录整体跳过，
// 浅层（项目自有）resources 目录保留。
func TestIsDeepResourceDir(t *testing.T) {
	cases := []struct {
		name    string
		rootDir string
		path    string
		dirName string
		want    bool
	}{
		// Trae 客户端：D:\Trae CN\resources\app\resources（相对 D:\ 第 4 层）→ 跳过
		{"trae inner resources", `D:\`, `D:\Trae CN\resources\app\resources`, "resources", true},
		{"trae resources with win32", `D:\`, `D:\Trae CN\resources\app\resources\win32`, "win32", false},
		{"trae first resources", `D:\`, `D:\Trae CN\resources`, "resources", false},
		{"project resources depth 3", `D:\`, `D:\Projects\MyApp\resources`, "resources", false},
		{"non resources name", `D:\`, `D:\a\b\c\d\assets`, "assets", false},
	}
	for _, c := range cases {
		if got := isDeepResourceDir(c.rootDir, c.path, c.dirName); got != c.want {
			t.Errorf("%s: isDeepResourceDir(%q, %q, %q) = %v, want %v", c.name, c.rootDir, c.path, c.dirName, got, c.want)
		}
	}
}

// TestSoftwareResourcePathSkipped 软件安装资源子树（resources\app）整树跳过：
// Electron 系客户端装在盘符浅层时（如 D:\Trae CN\resources），isDeepResourceDir 的
// 深层判定拦不住，需按「resources 后紧跟 app」的段序列匹配。
func TestSoftwareResourcePathSkipped(t *testing.T) {
	blocked := []string{
		`D:\Trae CN\resources\app`,                  // 目录本身（无尾分隔符）也要 SkipDir
		`D:\Trae CN\resources\app\out\media\bg.png`, // 深层 UI 素材
		`D:\Trae CN\RESOURCES\APP\out\bg.png`,       // 大小写不敏感
		`D:\Trae CN\resources/app/out/bg.png`,       // 混写分隔符
		`C:\Program Files\SomeApp\resources\app\logo.png`,
	}
	for _, p := range blocked {
		if !isSoftwareResourcePath(p) {
			t.Errorf("isSoftwareResourcePath(%q) = false, want true", p)
		}
	}

	kept := []string{
		`D:\Trae CN\resources`,             // 浅层 resources 本身：仍由 isDeepResourceDir 按层级判定
		`D:\Trae CN\resources\apple\x.png`, // app 为前缀的目录名不得误伤
		`D:\proj\app\resources\x.png`,      // 次序颠倒（app\resources）不命中
		`D:\资料\resources汇总.docx`,           // 文件名/目录名含 resources 不受影响
	}
	for _, p := range kept {
		if isSoftwareResourcePath(p) {
			t.Errorf("isSoftwareResourcePath(%q) = true, want false", p)
		}
	}
}
