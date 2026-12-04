package file_source

import "testing"

// TestPathFilterDefaults 校验内置黑名单：企业微信缓存 / 系统目录 / 缓存后缀（回归 D:\WXWork 事件风暴场景）
func TestPathFilterDefaults(t *testing.T) {
	f := NewPathFilter(nil)

	blocked := []string{
		// 企业微信（截图事件风暴来源）
		`D:\WXWork\Profiles\7164CE9BD8B4061AAD5E81E81984CAD1\Fuli`,
		`D:\WXWork\qtCef\WebStorage\QuotaManager-journal`,
		`D:\WXWork\1688853271675516\WXWorkCefCache\Network\Cookies-journal`,
		// 其他软件专属缓存/数据目录（微信 / QQ / 钉钉 / Steam / 系统目录）
		`C:\Users\demo\Documents\xwechat_files\wxid_x\msg\attach.bin`,
		`C:\Users\demo\Documents\WeChat Files\wxid_x\FileStorage\MsgAttach\thumb.jpg`,
		`C:\Users\demo\Documents\Tencent Files\123456\nt_qq\nt_data`,
		`D:\DingTalk\cache\skin\panel.dat`,
		`D:\Steam\steamapps\workshop\content\12345`,
		// 游戏平台安装库（WeGame / rail_apps）：Prefab 贴图等游戏资源不应进知识库
		`D:\WeGameApps\rail_apps\BalladsOfHongye(2002098)\Brush\Prefab\M1\M1__青绿_山脚.png`,
		`C:\Windows\Temp\foo.tmp`,
		`C:\Program Files\Common Files\foo.dll`,
		// SQLite 回滚日志（无点后缀形式）
		`D:\data\indexdb-journal`,
		// 系统与开发依赖
		`C:\Users\demo\AppData\Local\Temp\x.tmp`,
		`D:\proj\node_modules\vue\index.js`,
		// 测试夹具目录（Go/JVM/前端约定）：损坏样本图/测试视频不进文件库与媒体索引
		`D:\proj\testdata\fixture.png`,
		`D:\Users\PC\sdk\go1.26.2\src\image\png\testdata\invalid-crc32.png`,
		`D:\proj\.git\objects\ab\cd12`,
		`D:\app\hechugui-xunji\logs\app.log`,
		`D:\app\foo.exe`,
		`D:\app\lib.dll`,
		`D:\cache\pic.pak`,
		`E:\tmp\write.temp`,
		// 软件安装资源子树（Electron 系的 resources\app）
		`D:\Trae CN\resources\app\out\media\custom-agent-mcp-empty-bg-light.png`,
		`D:\Trae CN\resources\app\package.json`,
	}
	for _, p := range blocked {
		if !f.ShouldIgnore(p) {
			t.Errorf("ShouldIgnore(%q) = false, want true", p)
		}
	}

	allowed := []string{
		`D:\工作资料\产品需求.md`,
		`D:\notes\meeting.md`,
		`C:\Users\demo\Downloads\report.pdf`,
		`D:\proj\main.go`,
		`D:\资料\cache设计思路.txt`, // "cache" 仅按完整路径段匹配，不误杀文件名含 cache 的文档
		`D:\logistics\发货清单.xlsx`,
		`D:\Trae CN\resources\apple\x.png`, // resources\app 按段序列匹配，apple 不误伤
		`D:\proj\resources\a.png`,          // 浅层 resources（无 app 段）不受影响
	}
	for _, p := range allowed {
		if f.ShouldIgnore(p) {
			t.Errorf("ShouldIgnore(%q) = true, want false", p)
		}
	}
}

// TestPathFilterSkipRoots 应用自身数据根整体忽略（data / plugins / _retired），
// 防止整盘监控时索引自身索引库与插件向量库、并长期占用插件数据文件句柄
func TestPathFilterSkipRoots(t *testing.T) {
	f := NewPathFilter(nil)
	f.SetSkipRoots(`D:\hechugui\`, `C:\Apps\app\data`)

	blocked := []string{
		`D:\hechugui\plugins\vector\vector_storage\files.lance`,
		`D:\hechugui\plugins\_retired\vector_20261021_093225\model\embed.onnx`,
		`D:\hechugui\data\fts_index.db`,
		`d:\HECHUGUI\plugins\vector\runtime_cache_rag\kb_1\vector_index.json`,
		`C:\Apps\app\data\nav_sites.json`,
	}
	for _, p := range blocked {
		if !f.ShouldIgnore(p) {
			t.Errorf("ShouldIgnore(%q) = false, want true", p)
		}
	}

	allowed := []string{
		`D:\hechugui备份\合同.docx`, // 前缀需按路径段对齐，不得误杀同前缀目录
		`D:\工作资料\hechugui\plugins\说明.md`,
		`C:\Apps\app\database\notes.md`,
	}
	for _, p := range allowed {
		if f.ShouldIgnore(p) {
			t.Errorf("ShouldIgnore(%q) = true, want false", p)
		}
	}

	// 盘符根等不安全配置必须被忽略，避免"全盘不索引"
	f.SetSkipRoots(`D:\`, `D:`)
	if f.ShouldIgnore(`D:\工作资料\产品需求.md`) {
		t.Error("drive root skip root must be ignored")
	}
}

// TestPathFilterCustomRules 校验用户自定义通配符规则（大小写不敏感、命中任意层级）
func TestPathFilterCustomRules(t *testing.T) {
	f := NewPathFilter([]string{`D:\私人资料\*`, `*.secret`, `E:\media\?Temp\*`})

	blocked := []string{
		`D:\私人资料\合同.docx`,
		`D:\私人资料\子目录\照片.jpg`,
		`d:\private\DV3000.secret`,
		`X:\anywhere\notes.SECRET`,
		`E:\media\1Temp\a.mp4`,
	}
	for _, p := range blocked {
		if !f.ShouldIgnore(p) {
			t.Errorf("custom rule ShouldIgnore(%q) = false, want true", p)
		}
	}

	allowed := []string{
		`D:\工作资料\合同.docx`,   // 仅 D:\私人资料 被排除
		`D:\私人资料备份\合同.docx`, // 目录段需精确命中，"私人资料备份" 不受影响
		`D:\notes\secret思路.md`,
	}
	for _, p := range allowed {
		if f.ShouldIgnore(p) {
			t.Errorf("custom rule ShouldIgnore(%q) = true, want false", p)
		}
	}

	// 动态覆盖规则后旧规则失效
	f.SetCustomRules([]string{`*.kdbx`})
	if !f.ShouldIgnore(`D:\pw.kdbx`) {
		t.Error("after SetCustomRules, D:\\pw.kdbx should be ignored")
	}
	if f.ShouldIgnore(`D:\私人资料\合同.docx`) {
		t.Error("old custom rule should no longer apply after SetCustomRules")
	}
}
