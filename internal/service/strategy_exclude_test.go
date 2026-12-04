package service

import "testing"

// TestStrategySoftwareResourcePath 递归索引策略与 file_source/scanner.go 排除表保持一致：
// resources\app 子树（Electron 系安装资源）整树跳过；浅层 resources 仍按 isDeepResourceDir 层级判定。
func TestStrategySoftwareResourcePath(t *testing.T) {
	blocked := []string{
		`D:\Trae CN\resources\app`,
		`D:\Trae CN\resources\app\out\media\bg.png`,
		`d:\trae cn\resources\app\package.json`,
	}
	for _, p := range blocked {
		if !isSoftwareResourcePath(p) {
			t.Errorf("isSoftwareResourcePath(%q) = false, want true", p)
		}
	}

	kept := []string{
		`D:\Trae CN\resources`,
		`D:\Trae CN\resources\apple\x.png`,
		`D:\proj\app\resources\x.png`,
	}
	for _, p := range kept {
		if isSoftwareResourcePath(p) {
			t.Errorf("isSoftwareResourcePath(%q) = true, want false", p)
		}
	}
}

// TestStrategyExcludeRulesCovered 扫描黑名单对常见软件安装/资源目录的覆盖。
// 实际 walk 在目录节点即 SkipDir（子文件不会被遍历到），因此按目录节点断言；
// 路径段全等匹配与「路径包含 \X\」语义等价且更防误杀（前缀目录不命中）。
func TestStrategyExcludeRulesCovered(t *testing.T) {
	blockedDirs := []struct{ name, path string }{
		{"node_modules", `D:\proj\node_modules`},
		{"Program Files", `C:\Program Files`},
		{".git", `D:\proj\.git`},
		{"AppData", `C:\Users\demo\AppData`},
	}
	for _, c := range blockedDirs {
		if !isExcludedDir(c.name) {
			t.Errorf("isExcludedDir(%q) = false, want true", c.name)
		}
	}

	blockedPaths := []string{
		`D:\Trae CN\resources\app\out\media\bg.png`, // 软件安装资源子树
		`C:\Users\demo\AppData\Local\Temp\x.tmp`,      // 临时目录（\AppData\ 路径段命中）
	}
	for _, p := range blockedPaths {
		if !isExcludedPath(p) && !isSoftwareResourcePath(p) {
			t.Errorf("exclusion rules should cover %q", p)
		}
	}

	kept := []string{
		`D:\工作资料\产品需求.md`,
		`D:\资料\program files备份说明.txt`, // 段全等匹配不误伤同名前缀文件
	}
	for _, p := range kept {
		if isExcludedDir(lastSegment(p)) || isExcludedPath(p) || isSoftwareResourcePath(p) {
			t.Errorf("exclusion rules should NOT cover %q", p)
		}
	}
}

// lastSegment 取路径末段（测试辅助）
func lastSegment(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '\\' || p[i] == '/' {
			return p[i+1:]
		}
	}
	return p
}
