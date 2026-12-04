package file_source

import (
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// PathFilter 文件变更过滤器（监控事件入口第一道闸门）
//
// 背景：用户可能监控整个盘符（如 D:\），企业微信（WXWork）、浏览器等软件的缓存文件
// （Profiles / CefCache / WebStorage / *-journal）会以每秒数条的频率触发 MODIFIED 事件，
// 把增量索引算力耗在垃圾文件上并污染知识库。过滤器分三层：
//  1. 目录段黑名单（内置，全等匹配路径段，如 wxwork、node_modules）
//  2. 文件后缀黑名单（内置，如 .journal、.exe；含 SQLite 的 xxx-journal 形式）
//  3. 用户自定义排除规则（通配符 *，大小写不敏感，持久化到 config watcher_excludes）
//
// 内置规则刻意保守（只排除确定无知识价值的缓存/系统产物），
// 个性化需求一律走自定义规则，避免误杀用户文档。
type PathFilter struct {
	mu        sync.RWMutex
	customRes []*regexp.Regexp // 用户自定义规则（通配符编译为正则）
	skipRoots []string         // 应用自身数据根（小写绝对路径），其下全部忽略
}

// defaultSkipDirSegments 内置目录段黑名单（对路径按 \ / 切段后小写全等匹配）
var defaultSkipDirSegments = map[string]bool{
	// 应用自身与运行时产物
	"hechugui-xunji": true,
	"runtime_cache":  true,
	"temp":           true,
	"cache":          true,
	"logs":           true,
	"log":            true,
	// 系统目录
	"appdata":                   true,
	"windows":                   true,
	"program files":             true,
	"program files (x86)":       true,
	"programdata":               true,
	"$recycle.bin":              true,
	"system volume information": true,
	"config.msi":                true,
	"msocache":                  true,
	"recovery":                  true,
	// 开发依赖
	"node_modules": true,
	".git":         true,
	".svn":         true,
	".hg":          true,
	"__pycache__":  true,
	".venv":        true,
	"venv":         true,
	// 测试夹具目录（与 embedrules 保持同一口径）：testdata 存的是损坏样本/期望输出，
	// 无知识库价值，且其中的图片/音视频会被媒体索引误当作用户素材。
	"testdata": true,
	".idea":        true,
	".vs":          true,
	".vscode":      true,
	// 即时通讯/办公软件专属缓存与数据目录
	// （企业微信 / 微信 / QQ / 钉钉；CEF 内核缓存段 cefcache 同时命中腾讯系各产品的界面缓存）
	"wxwork":        true,
	"wechat":        true,
	"wechat files":  true,
	"xwechat_files": true,
	"tencent files": true,
	"dingtalk":      true,
	"cefcache":      true,
	"webstorage":    true,
	// WPS 运行数据/自动备份目录（与 embedrules 保持同一口径）
	"office6": true,
	// 游戏平台（安装库内的贴图 / 模型 / Prefab / 音效属于游戏资源，无知识库价值）
	// 只收录明确的平台/安装库目录段；不收录 "steam"、"apps" 这类宽泛词，避免误杀用户文档
	"steamapps":              true,
	"wegameapps":             true,
	"rail_apps":              true,
	"wegame":                 true,
	"tencent games":          true,
	"epic games":             true,
	"gog games":              true,
	"gog galaxy":             true,
	"battle.net":             true,
	"blizzard entertainment": true,
	"riot games":             true,
	"ubisoft game launcher":  true,
	"ea games":               true,
	"origin games":           true,
	"xboxgames":              true,
}

// defaultSkipExts 内置文件后缀黑名单（小写含点；缓存/二进制/系统产物）
var defaultSkipExts = map[string]bool{
	".tmp":        true,
	".temp":       true,
	".log":        true,
	".journal":    true,
	".lock":       true,
	".swp":        true,
	".crdownload": true,
	".part":       true,
	".ldb":        true,
	".pdb":        true,
	".obj":        true,
	".lib":        true,
	".bin":        true,
	".dat":        true,
	".pak":        true,
	".exe":        true,
	".dll":        true,
	".so":         true, // Linux 共享库（两道闸此前均缺失，对齐时补齐）
	".sys":        true,
	".msi":        true,
	".etl":        true,
	".evtx":       true,
	".lnk":        true,
	".dmp":        true,
	".iso":        true,
}

// NewPathFilter 创建过滤器（customRules 为用户自定义排除规则，可为空）
func NewPathFilter(customRules []string) *PathFilter {
	f := &PathFilter{}
	f.SetCustomRules(customRules)
	return f
}

// SetCustomRules 覆盖用户自定义排除规则（支持通配符 *，大小写不敏感匹配完整路径）
func (f *PathFilter) SetCustomRules(rules []string) {
	compiled := make([]*regexp.Regexp, 0, len(rules))
	for _, r := range rules {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		if re, err := compileWildcardRule(r); err == nil {
			compiled = append(compiled, re)
		}
	}
	f.mu.Lock()
	f.customRes = compiled
	f.mu.Unlock()
}

// SetSkipRoots 设置需整体忽略的绝对路径根（应用自身数据目录，如 <安装目录> 下的
// data 与 plugins）。主程序监控整盘时若不排除自身数据根，会把索引库/向量库/插件目录
// （含 _retired 留存目录）当用户文件重复索引：既污染索引，又长期占用插件数据文件句柄，
// 放大卸载留存时的 Access denied。空串与盘符根（如 `D:\`）一律忽略，防止误配置导致全盘不索引。
func (f *PathFilter) SetSkipRoots(roots ...string) {
	cleaned := make([]string, 0, len(roots))
	for _, r := range roots {
		r = strings.ToLower(strings.TrimRight(strings.TrimSpace(r), `\/`))
		if len(r) < 3 { // "" 或 "d:" 这类盘符根不安全
			continue
		}
		cleaned = append(cleaned, r)
	}
	f.mu.Lock()
	f.skipRoots = cleaned
	f.mu.Unlock()
}

// compileWildcardRule 把通配符规则编译为大小写不敏感的正则。
// '*' 匹配任意字符序列（含路径分隔符），其余字符按字面量转义；
// 规则同时按完整路径与基础名匹配（如 "*.journal" 命中任意目录下的 journal 文件）。
func compileWildcardRule(rule string) (*regexp.Regexp, error) {
	lower := strings.ToLower(rule)
	var sb strings.Builder
	// 边界锚点：路径首/尾或分隔符（\x5C=\、\x2F=/，避免字符类内反斜杠转义歧义）
	sb.WriteString("(?:^|[\\x5C\\x2F])")
	for _, ch := range lower {
		switch ch {
		case '*':
			sb.WriteString(".*")
		case '?':
			sb.WriteString(".")
		default:
			sb.WriteString(regexp.QuoteMeta(string(ch)))
		}
	}
	sb.WriteString("(?:$|[\\x5C\\x2F])")
	return regexp.Compile(sb.String())
}

// ShouldIgnore 判断路径是否应被过滤（true = 忽略该文件变更，不入队、不写日志）
func (f *PathFilter) ShouldIgnore(path string) bool {
	if path == "" {
		return true
	}
	lower := strings.ToLower(path)
	name := filepath.Base(lower)

	// 第零层：应用自身数据根（data / plugins / _retired）整体忽略
	f.mu.RLock()
	skipRoots := f.skipRoots
	customRes := f.customRes
	f.mu.RUnlock()
	for _, root := range skipRoots {
		if lower == root || strings.HasPrefix(lower, root+`\`) || strings.HasPrefix(lower, root+"/") {
			return true
		}
	}

	// 第三层之外的前置短路：SQLite 回滚日志（xxx-journal，无点后缀）
	if strings.HasSuffix(name, "-journal") {
		return true
	}

	// 第一层：目录段黑名单
	segs := strings.FieldsFunc(lower, func(r rune) bool { return r == '\\' || r == '/' })
	for _, seg := range segs {
		if defaultSkipDirSegments[seg] {
			return true
		}
	}
	// 软件安装资源子树（Electron 系的 resources\app）：与扫描器排除表一致，整树事件不入队
	if hasAdjacentSegments(segs, "resources", "app") {
		return true
	}

	// 第二层：后缀黑名单
	if ext := filepath.Ext(name); ext != "" && defaultSkipExts[ext] {
		return true
	}

	// 第三层：用户自定义规则
	for _, re := range customRes {
		if re.MatchString(lower) {
			return true
		}
	}
	return false
}
