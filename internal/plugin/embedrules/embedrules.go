// Package embedrules 可索引文件判定规则（主进程与 vector 插件共享）。
//
// 背景：向量化建库的 Phase 1 需要从主进程搜索库（86 万+ 文件）过滤出可索引文件。
// 此前规则只存在于插件侧（isIndexableFile），主进程不得不把全部文件路径原样
// 通过 RPC 传输给插件（单次 JSON 峰值 130MB+，双进程各自再驻留 200MB+ 结构体），
// 大库场景下内存峰值叠加 ONNX 模型加载，是插件进程静默死亡（OOM）的主要诱因。
//
// 规则下沉到本共享包后，主进程在 IterateAllFiles 回调内即可前置过滤
// （利用 Pebble 记录自带的 Size/IsDirectory，完全免 Stat），RPC 传输量削减 ~95%；
// 插件侧保留同一份规则做兜底复核，两端判定永远一致。
package embedrules

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/plugin/doctypes"
)

// indexableExts 可索引扩展名白名单（文本/代码；办公文档由 doctypes 注册表提供）
var indexableExts = map[string]bool{
	".txt": true, ".md": true, ".markdown": true, ".rst": true,
	".go": true, ".py": true, ".js": true, ".ts": true, ".tsx": true, ".jsx": true,
	".java": true, ".c": true, ".cpp": true, ".h": true, ".hpp": true,
	".cs": true, ".rs": true, ".rb": true, ".php": true, ".swift": true,
	".kt": true, ".scala": true, ".lua": true, ".r": true, ".sql": true,
	".html": true, ".htm": true, ".css": true, ".scss": true, ".less": true,
	".xml": true, ".json": true, ".yaml": true, ".yml": true, ".toml": true,
	".ini": true, ".cfg": true, ".conf": true, ".env": true,
	".sh": true, ".bash": true, ".zsh": true, ".bat": true, ".ps1": true,
	".dockerfile": true, ".makefile": true, ".cmake": true,
	".csv": true, ".tsv": true,
	// 注意：.log 已按 v1.0 瘦身方案从白名单移除（与 file_source/filter.go 后缀黑名单口径一致），
	// 日志文件体量占比高且检索价值低；后续若需检索日志请走「自定义索引范围」之外的能力。
	// 办公文档扩展名不在此处重复维护：统一由 internal/plugin/doctypes 的 Extract 能力位提供，
	// 与 vector/extract 的正文提取白名单共用同一张表，避免两处清单再次漂移。
	".vue": true, ".svelte": true, ".astro": true,
}

// isIndexableExt 扩展名是否可索引：文本/代码白名单 + 办公文档注册表（doctypes）。
func isIndexableExt(ext string) bool {
	return indexableExts[ext] || doctypes.SupportsExtract(ext)
}

// indexableNames 无扩展名的特殊可索引文件名
var indexableNames = map[string]bool{
	"dockerfile": true, "makefile": true, "readme": true,
	"license": true, "changelog": true,
}

// nonEmbeddableDirSegments 不可嵌入目录段黑名单（对路径按分隔符切段后小写全等匹配）。
// 口径与 internal/file_source/filter.go 的 defaultSkipDirSegments 对齐：
// 凡在此处增删，必须同步另一侧，保证「全量建库过滤」与「增量监控过滤」一致。
// 点开头目录段（.git/.vscode 等）由 IsNonEmbeddablePath 的点前缀规则统一拦截，不在此列。
var nonEmbeddableDirSegments = map[string]bool{
	// 运行时产物
	"runtime_cache": true,
	"temp":          true,
	"cache":         true,
	"logs":          true,
	"log":           true,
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
	"node_modules":  true,
	"__pycache__":   true,
	"site-packages": true,
	"venv":          true,
	// 测试夹具目录（Go/JVM/前端共同约定：testdata 存放损坏样本、期望输出等测试数据）。
	// 典型样本：Go SDK src/image/png/testdata/invalid-*.png 曾被当作相册图片送去 CLIP 解码。
	"testdata": true,
	// 即时通讯/办公软件缓存与数据目录
	"wxwork":        true,
	"wechat":        true,
	"wechat files":  true,
	"xwechat_files": true,
	"tencent files": true,
	"dingtalk":      true,
	"cefcache":      true,
	"webstorage":    true,
	// WPS 运行数据/自动备份目录：读取常因云同步占位而长时间阻塞，且备份文件无知识库价值
	"office6": true,
	// 游戏平台（安装库内的贴图 / 模型 / Prefab / 音效属于游戏资源，无知识库价值）
	// 与 file_source/filter.go 保持同一口径：只收明确的平台/安装库目录段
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

// IsNonEmbeddablePath 判断路径是否属于不可嵌入区域：
//  1. 任一目录段以 "." 开头（.android、.trae-cn、.vscode、.git、.cache 等）；
//  2. 命中 nonEmbeddableDirSegments 黑名单目录段（Windows 系统目录、应用缓存、依赖目录等）。
func IsNonEmbeddablePath(path string) bool {
	vol := filepath.VolumeName(path)
	rest := strings.TrimPrefix(path, vol)
	for _, seg := range strings.Split(rest, string(filepath.Separator)) {
		seg = strings.ToLower(seg)
		switch seg {
		case "", ".", "..":
			continue
		}
		if nonEmbeddableDirSegments[seg] {
			return true
		}
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

// IsIndexablePath 判断文件是否可索引（文本文件 + 办公文档）。
// size >= 0 时直接使用调用方提供的文件大小（主进程 Pebble 记录自带，免 Stat）；
// size < 0 时回退 os.Stat 探测（插件侧兜底复核路径）。
func IsIndexablePath(path string, size int64) bool {
	// 系统/应用目录先行短路：纯字符串匹配比 Stat 便宜，且这类文件读取必失败
	if IsNonEmbeddablePath(path) {
		return false
	}
	if size < 0 {
		info, err := os.Stat(path)
		if err != nil || info.Size() == 0 {
			return false
		}
		size = info.Size()
	} else if size == 0 {
		return false
	}
	if isIndexableExt(strings.ToLower(filepath.Ext(path))) {
		return true
	}
	return indexableNames[strings.ToLower(filepath.Base(path))]
}

// ==================== 索引范围（目录白名单） ====================
//
// 索引范围是「用户显式指定的目录白名单」：只有落在这些目录下的文件才进入向量化。
// 未配置（nil / 空）时行为与 IsIndexablePath 完全一致（不限制），保证现网默认不变；
// 白名单只做「进一步收窄」，IsNonEmbeddablePath 的系统目录拦截始终优先。

// Scope 索引范围（目录前缀白名单）的预编译形式。
// roots 已归一化（统一分隔符、小写、去尾部分隔符），避免在 10 万级文件循环里反复归一化配置项。
type Scope struct {
	roots []string
}

// CompileScope 归一化并编译索引范围：去空项、去重、统一分隔符与大小写、去尾部分隔符。
func CompileScope(dirs []string) *Scope {
	s := &Scope{}
	if len(dirs) == 0 {
		return s
	}
	seen := make(map[string]bool, len(dirs))
	for _, d := range dirs {
		n := normalizeScopeDir(d)
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		s.roots = append(s.roots, n)
	}
	return s
}

// Empty 是否未设置范围（未设置 = 不限制，保持既有全量索引行为）。
func (s *Scope) Empty() bool {
	return s == nil || len(s.roots) == 0
}

// Dirs 返回归一化后的目录列表（用于回写配置，避免把用户输入的原样脏值持久化）。
func (s *Scope) Dirs() []string {
	if s == nil || len(s.roots) == 0 {
		return nil
	}
	out := make([]string, len(s.roots))
	copy(out, s.roots)
	return out
}

// Contains 判断路径是否落在范围内；未设置范围时恒为 true。
func (s *Scope) Contains(path string) bool {
	if s.Empty() {
		return true
	}
	p := normalizePathKey(path)
	if p == "" {
		return false
	}
	for _, root := range s.roots {
		if p == root {
			return true
		}
		// 目录前缀匹配：必须命中分隔符边界，避免 C:\data 误吞 C:\database
		if strings.HasPrefix(p, strings.TrimRight(root, string(filepath.Separator))+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// IsIndexablePathInScope 在 IsIndexablePath 基础上叠加索引范围白名单。
// scope 为 nil / 空时行为完全等于 IsIndexablePath（默认不变）。
func IsIndexablePathInScope(path string, size int64, scope *Scope) bool {
	if !IsIndexablePath(path, size) {
		return false
	}
	return scope.Contains(path)
}

// ==================== 过滤统计 ====================
//
// 主进程全量遍历（GetVectorData）用 Classify 替代布尔判定，按拒绝原因聚合计数，
// 让"黑名单/白名单每一步各砍掉多少无效文件"在日志里可观测（v1.0 瘦身方案 P0）。

const (
	// ReasonOK 通过全部判定，可索引
	ReasonOK = "ok"
	// ReasonSystemDir 命中不可嵌入目录段黑名单（含点开头目录段）
	ReasonSystemDir = "system_dir"
	// ReasonEmpty 0B 文件或 Stat 失败（无法读取）
	ReasonEmpty = "empty"
	// ReasonExtension 扩展名/文件名不在可索引白名单
	ReasonExtension = "extension"
	// ReasonOutOfScope 在索引范围（目录白名单）之外
	ReasonOutOfScope = "out_of_scope"
)

// Classify 与 IsIndexablePathInScope 判定逻辑完全一致，额外返回拒绝原因常量。
// 通过时返回 (true, ReasonOK)；仅统计场景使用，常规判定仍走布尔 API（少一次字符串分配）。
func Classify(path string, size int64, scope *Scope) (bool, string) {
	if IsNonEmbeddablePath(path) {
		return false, ReasonSystemDir
	}
	if size < 0 {
		info, err := os.Stat(path)
		if err != nil || info.Size() == 0 {
			return false, ReasonEmpty
		}
		size = info.Size()
	} else if size == 0 {
		return false, ReasonEmpty
	}
	if !isIndexableExt(strings.ToLower(filepath.Ext(path))) &&
		!indexableNames[strings.ToLower(filepath.Base(path))] {
		return false, ReasonExtension
	}
	if !scope.Contains(path) {
		return false, ReasonOutOfScope
	}
	return true, ReasonOK
}

func normalizePathKey(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	p = strings.ReplaceAll(p, "/", string(filepath.Separator))
	return strings.ToLower(filepath.Clean(p))
}

func normalizeScopeDir(dir string) string {
	p := normalizePathKey(dir)
	if p == "" {
		return ""
	}
	vol := filepath.VolumeName(p)
	// 无卷名的裸根（如 "/"、"\"）语义不明确，视为无效配置项，避免误当全盘白名单
	if vol == "" && p == string(filepath.Separator) {
		return ""
	}
	// 卷根（如 D:\）保留尾分隔符，其余去尾分隔符，便于统一用 "root+sep" 做前缀匹配
	if len(p) > len(vol)+1 {
		p = strings.TrimSuffix(p, string(filepath.Separator))
	}
	return p
}
