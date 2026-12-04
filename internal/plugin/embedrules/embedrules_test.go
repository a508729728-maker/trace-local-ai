package embedrules

import "testing"

// TestCompileScopeEmptyMeansUnlimited 未配置/空配置时行为必须与改造前完全一致（不限制）
func TestCompileScopeEmptyMeansUnlimited(t *testing.T) {
	scopes := []*Scope{nil, CompileScope(nil), CompileScope([]string{"", "   ", "/"})}
	for i, s := range scopes {
		if !s.Empty() {
			t.Fatalf("case %d: scope should be empty, got dirs=%v", i, s.Dirs())
		}
		if !s.Contains(`C:\any\deep\file.txt`) {
			t.Fatalf("case %d: empty scope must not restrict any path", i)
		}
		if !IsIndexablePathInScope(`C:\any\deep\file.md`, 10, s) {
			t.Fatalf("case %d: empty scope must equal IsIndexablePath", i)
		}
	}
}

// TestScopeContainsBoundary 目录前缀必须命中分隔符边界，避免 D:\Docs 误吞 D:\Docs2
func TestScopeContainsBoundary(t *testing.T) {
	s := CompileScope([]string{`D:\Docs`, `E:/Work/`})
	cases := map[string]bool{
		`D:\Docs\a.txt`:     true,
		`d:/docs/sub/b.md`:  true, // 大小写与分隔符归一
		`D:\Docs`:           true,
		`D:\Docs2\b.txt`:    false,
		`D:\Other\c.txt`:    false,
		`E:\Work\x.go`:      true,
		`E:\Workshop\y.go`:  false,
		`E:\Work\deep\z.go`: true,
		`F:\Work\deep\z.go`: false,
	}
	for path, want := range cases {
		if got := s.Contains(path); got != want {
			t.Errorf("Contains(%q) = %v, want %v", path, got, want)
		}
	}
}

// TestScopeNormalizeAndDedupe 归一化后相同目录只保留一份（含 .. 折叠）
func TestScopeNormalizeAndDedupe(t *testing.T) {
	s := CompileScope([]string{` D:\Docs\ `, `d:/docs`, ``, `D:\Docs\Sub\..`})
	dirs := s.Dirs()
	if len(dirs) != 1 {
		t.Fatalf("expected 1 normalized dir, got %v", dirs)
	}
	if dirs[0] != `d:\docs` {
		t.Fatalf("normalized dir = %q, want %q", dirs[0], `d:\docs`)
	}
}

// TestScopeDriveRoot 卷根（D:\）保留尾分隔符，仍能正确前缀匹配
func TestScopeDriveRoot(t *testing.T) {
	s := CompileScope([]string{`D:\`})
	if !s.Contains(`D:\a.txt`) {
		t.Fatal("drive root scope should contain files on D:")
	}
	if s.Contains(`E:\a.txt`) {
		t.Fatal("drive root scope must not contain files on other volumes")
	}
}

// TestIsIndexablePathInScope denylist 始终优先于白名单；白名单只做进一步收窄
func TestIsIndexablePathInScope(t *testing.T) {
	scope := CompileScope([]string{`D:\Docs`})
	cases := []struct {
		path string
		size int64
		want bool
	}{
		{`D:\Docs\a.md`, 10, true},               // 白名单内 + 可索引扩展名
		{`D:\Other\a.md`, 10, false},             // 白名单外（扩展名可索引也不行）
		{`D:\Docs\node_modules\a.md`, 10, false}, // denylist 优先
		{`D:\Docs\.git\config.json`, 10, false},  // 隐藏目录段优先
		{`D:\Docs\binary.exe`, 10, false},        // 扩展名不在白名单
		{`D:\Docs\empty.md`, 0, false},           // 0B 文件
		{`D:\Docs\debug.log`, 10, false},         // .log 已从白名单拉黑（与 filter.go 口径一致）
	}
	for _, c := range cases {
		if got := IsIndexablePathInScope(c.path, c.size, scope); got != c.want {
			t.Errorf("IsIndexablePathInScope(%q, %d) = %v, want %v", c.path, c.size, got, c.want)
		}
	}
}

// TestNonEmbeddableSystemDirs 黑名单目录段与 file_source/filter.go 对齐后的拦截面
func TestNonEmbeddableSystemDirs(t *testing.T) {
	blocked := []string{
		`C:\Windows\System32\drivers\etc\hosts.txt`,
		`C:\Program Files\App\config.ini`,
		`C:\Program Files (x86)\App\readme.md`,
		`C:\ProgramData\app\conf.yaml`,
		`D:\work\temp\a.txt`,
		`D:\work\cache\b.json`,
		`D:\work\logs\c.md`,
		`D:\work\log\d.txt`,
		`E:\$Recycle.Bin\deleted.txt`,
		`C:\System Volume Information\restore.xml`,
		`C:\Config.Msi\setup.rgs`,
		`D:\Recovery\init.txt`,
		`D:\proj\venv\lib\mod.py`,
		`D:\WXWork\Cache\msg.json`,
		`D:\WeChat Files\recv\f.docx`,
		`D:\Tencent Files\q\u.ini`,
		`D:\DingTalk\cache\x.txt`,
		`D:\CefCache\data.json`,
		`D:\WebStorage\local.json`,
		`E:\SteamApps\common\readme.txt`,
		`D:\WeGameApps\rail_apps\BalladsOfHongye(2002098)\Brush\Prefab\M1\M1__青绿_山脚.png`,
		`D:\app\runtime_cache\r.bin.json`,
		`D:\proj\site-packages\pkg\__init__.py`,
		// 测试夹具目录：Go SDK 坏图样本与项目 testdata 均不进索引/媒体库
		`D:\Users\me\sdk\go1.26.2\src\image\png\testdata\invalid-crc32.png`,
		`D:\proj\testdata\fixture.png`,
	}
	for _, p := range blocked {
		if !IsNonEmbeddablePath(p) {
			t.Errorf("IsNonEmbeddablePath(%q) = false, want true", p)
		}
		if IsIndexablePath(p, 10) {
			t.Errorf("IsIndexablePath(%q) = true, want false", p)
		}
	}

	allowed := []string{
		`D:\work\myapp\temporal\note.txt`, // 含 temp 但不是独立段
		`D:\work\logger\a.md`,             // logger ≠ log 段
		`D:\work\windows-notes\b.md`,      // 非全等段不拦
		`D:\Docs\readme.md`,
		`D:\Docs\testdata-notes\readme.md`, // testdata 前缀但不是独立段，不能误杀
	}
	for _, p := range allowed {
		if IsNonEmbeddablePath(p) {
			t.Errorf("IsNonEmbeddablePath(%q) = true, want false", p)
		}
	}
}

// TestClassifyReasons 拒绝原因分类必须与布尔判定一一对应
func TestClassifyReasons(t *testing.T) {
	scope := CompileScope([]string{`D:\Docs`})
	cases := []struct {
		path   string
		size   int64
		reason string
	}{
		{`D:\Docs\a.md`, 10, ReasonOK},
		{`D:\Docs\node_modules\a.md`, 10, ReasonSystemDir},
		{`D:\Docs\.git\x.json`, 10, ReasonSystemDir},
		{`C:\Windows\notepad.md`, 10, ReasonSystemDir},
		{`D:\Docs\empty.md`, 0, ReasonEmpty},
		{`D:\Docs\a.log`, 10, ReasonExtension},
		{`D:\Docs\a.exe`, 10, ReasonExtension},
		{`D:\Other\a.md`, 10, ReasonOutOfScope},
	}
	for _, c := range cases {
		ok, reason := Classify(c.path, c.size, scope)
		if reason != c.reason {
			t.Errorf("Classify(%q, %d) reason = %q, want %q", c.path, c.size, reason, c.reason)
		}
		if wantOK := c.reason == ReasonOK; ok != wantOK {
			t.Errorf("Classify(%q, %d) ok = %v, want %v", c.path, c.size, ok, wantOK)
		}
		// 与布尔 API 一致性校验
		if got := IsIndexablePathInScope(c.path, c.size, scope); got != ok {
			t.Errorf("Classify/IsIndexablePathInScope mismatch for %q: %v vs %v", c.path, ok, got)
		}
	}
}
