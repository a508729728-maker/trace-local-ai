package file_source

import (
	"context"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// 排除的目录名（与 service/strategy.go 中保持一致）
var excludeDirNamesLower = map[string]bool{
	`$recycle.bin`:              true,
	`recycled`:                  true,
	`system volume information`: true,
	`recovery`:                  true,
	`windows`:                   true,
	`program files`:             true,
	`program files (x86)`:       true,
	`programdata`:               true,
	`perflogs`:                  true,
	`inetcache`:                 true,
	`node_modules`:              true,
	`.git`:                      true,
	`.vscode`:                   true,
	`.idea`:                     true,
	`__pycache__`:               true,
	`.venv`:                     true,
	`venv`:                      true,
	`.cache`:                    true,
	// 测试夹具目录（与 embedrules / PathFilter 保持同一口径）：全量扫描即跳过，
	// 避免 Go/JVM 项目 testdata 下的损坏样本图、测试视频进入文件库与媒体索引。
	`testdata`: true,
	// v0.9.6：应用缓存目录产物（剪映/浏览器/各类 App 的 Cache 内容无检索价值）
	`cache`:       true,
	`caches`:      true,
	`code cache`:  true,
	`gpucache`:    true,
	`cache2`:      true,
	`shadercache`: true,
	// v0.9.14：应用数据与开发者工具链缓存（AppData 整树、Trae/VSCode 扩展、移动端 IDE 缓存）
	`appdata`:    true,
	`.android`:   true,
	`.trae`:      true,
	`.trae-cn`:   true,
	`.gradle`:    true,
	`.m2`:        true,
	`.cargo`:     true,
	`.rustup`:    true,
	`.nuget`:     true,
	`.pub-cache`: true,
}

// isExcludedDir 检查目录名是否在排除列表中
func isExcludedDir(name string) bool {
	return excludeDirNamesLower[strings.ToLower(name)]
}

// 排除的路径段（大小写不敏感）
var excludePathSegments = []string{
	`\appdata\local\temp`,
	`\appdata\local\microsoft\windows\inetcache`,
	`\appdata\local\google\chrome\user data\default\cache`,
	`\appdata\local\microsoft\edge\user data\default\cache`,
	`\appdata\local\packages`,
	`\appdata\local\microsoft\windows\explorer`,
	`\appdata\local\crashdumps`,
	`\appdata\local\d3dscache`,
	`\appdata\local\fontcache`,
	`\appdata\locallow`,
	`\appdata\`,
	`\go\pkg`,
	`\gopath\pkg`,
	`\$recycle.bin`,
	`\system volume information`,
}

// isExcludedPath 检查路径是否包含排除的路径段
func isExcludedPath(path string) bool {
	lowerPath := strings.ToLower(path)
	for _, seg := range excludePathSegments {
		if strings.Contains(lowerPath, strings.ToLower(seg)) {
			return true
		}
	}
	return false
}

// maxResourceDirDepth resources 目录允许的最大层级（相对扫描根，根下第 1 层 = 1）。
// 软件安装/编辑器客户端自带的资源目录通常嵌套很深（如 D:\Trae CN\resources\app\resources\win32），
// 超过该层级即整棵子树跳过，避免把安装包 UI 素材当用户文件索引。
const maxResourceDirDepth = 3

// isDeepResourceDir 是否为层级过深的 resources 目录（需整体 SkipDir）
func isDeepResourceDir(rootDir, p, name string) bool {
	if !strings.EqualFold(name, "resources") {
		return false
	}
	rel, err := filepath.Rel(rootDir, p)
	if err != nil {
		return false
	}
	depth := strings.Count(rel, string(filepath.Separator)) + 1
	return depth > maxResourceDirDepth
}

// hasAdjacentSegments 路径段序列中是否存在与 want 完全一致的相邻子序列（均已小写）。
// 用于表达多级路径段规则（如 resources\app），比子串匹配精确：
// resources\apple、次序颠倒的 app\resources 均不会误命中。
func hasAdjacentSegments(segs []string, want ...string) bool {
	if len(segs) < len(want) {
		return false
	}
	for i := 0; i+len(want) <= len(segs); i++ {
		match := true
		for j := range want {
			if segs[i+j] != want[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// isSoftwareResourcePath 是否位于软件安装资源子树（Electron 系应用的 resources\app）。
// 编辑器/客户端常装在盘符浅层（如 D:\Trae CN\resources），isDeepResourceDir 的深层判定
// 拦不住，这里按「resources 后紧跟 app」的段序列整体跳过，安装包 UI 素材不再进索引。
func isSoftwareResourcePath(p string) bool {
	segs := strings.FieldsFunc(strings.ToLower(p), func(r rune) bool { return r == '\\' || r == '/' })
	return hasAdjacentSegments(segs, "resources", "app")
}

// 忽略的文件扩展名
var ignoreExtensions = map[string]bool{
	".tmp":       true,
	".temp":      true,
	".log":       true,
	".bak":       true,
	".cache":     true,
	".thumbs.db": true,
	".ds_store":  true,
	".swp":       true,
	".swo":       true,
	"~":          true,
}

// isIgnoredExt 扫描器扩展名过滤：临时文件类（ignoreExtensions）+ 内置二进制/系统产物
// 黑名单（defaultSkipExts，与监控事件 PathFilter 同源）。此前扫描器仅排临时文件，
// 浅层安装目录（如 D:\Trae CN\）的 .exe/.dll/.lib/.so 会被全量扫描写入元数据库，
// 成为 FTS 行数虚高与检索噪音；二进制不参与 Embedding，纯占库。
func isIgnoredExt(ext string) bool {
	return ignoreExtensions[ext] || defaultSkipExts[ext]
}

// FSScanner 文件系统扫描器实现
// 使用 filepath.WalkDir 遍历目录，发现文件并回调处理
type FSScanner struct {
	scannedFiles int32  // atomic
	addedFiles   int32  // atomic
	currentFile  string // 当前处理的文件路径
	mu           sync.RWMutex
}

// NewFSScanner 创建文件系统扫描器实例
func NewFSScanner() *FSScanner {
	return &FSScanner{}
}

// Scan 执行完整扫描
// 遍历配置的根目录，对每个发现的文件调用 callback
func (s *FSScanner) Scan(ctx context.Context, cfg ScannerConfig, callback func(info *model.FileInfo) error) error {
	// 重置计数器
	atomic.StoreInt32(&s.scannedFiles, 0)
	atomic.StoreInt32(&s.addedFiles, 0)

	rootDirs := cfg.RootDirs
	if len(rootDirs) == 0 {
		return nil
	}

	for _, rootDir := range rootDirs {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		if !utils.IsDriveReady(rootDir) {
			continue
		}

		// 同一根目录下的文件同属一个卷，卷序列号按根目录探测一次即可
		volumeSerial := utils.GetVolumeSerial(rootDir)

		err := filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, walkErr error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if walkErr != nil {
				if !utils.IsDriveReady(p) {
					return filepath.SkipDir
				}
				return nil
			}

			if !utils.IsDriveReady(p) {
				return filepath.SkipDir
			}

			if d.IsDir() {
				if isExcludedDir(d.Name()) {
					return filepath.SkipDir
				}
				if isExcludedPath(p) {
					return filepath.SkipDir
				}
				if isDeepResourceDir(rootDir, p, d.Name()) {
					return filepath.SkipDir
				}
				if isSoftwareResourcePath(p) {
					return filepath.SkipDir
				}
				return nil
			}

			// 检查最大深度限制
			if cfg.MaxDepth > 0 {
				relPath, relErr := filepath.Rel(rootDir, p)
				if relErr == nil {
					depth := strings.Count(relPath, string(filepath.Separator))
					if depth > cfg.MaxDepth {
						return nil
					}
				}
			}

			// 检查忽略的扩展名（临时文件类 + 二进制/系统产物，与 PathFilter 对齐）
			ext := strings.ToLower(filepath.Ext(p))
			if isIgnoredExt(ext) {
				return nil
			}

			// 检查自定义排除扩展名
			isExcludedExt := false
			for _, excludedExt := range cfg.ExcludeExts {
				if strings.EqualFold(ext, excludedExt) {
					isExcludedExt = true
					break
				}
			}
			if isExcludedExt {
				return nil
			}

			atomic.AddInt32(&s.scannedFiles, 1)

			// 获取文件信息
			info, err := d.Info()
			if err != nil {
				return nil
			}

			// 大小过滤（0B 文件直接跳过，无实际内容可索引）
			size := info.Size()
			if size == 0 {
				return nil
			}
			if cfg.MinFileSize > 0 && size < cfg.MinFileSize {
				return nil
			}
			if cfg.MaxFileSize > 0 && size > cfg.MaxFileSize {
				return nil
			}

			// 更新当前处理的文件路径
			s.mu.Lock()
			s.currentFile = p
			s.mu.Unlock()

			// 构造 FileInfo
			fileInfo := model.FileInfo{
				Path:         p,
				Name:         info.Name(),
				Size:         size,
				ModifiedTime: info.ModTime().UnixMilli(),
				Extension:    ext,
				VolumeSerial: volumeSerial,
			}

			if err := callback(&fileInfo); err != nil {
				return err
			}

			atomic.AddInt32(&s.addedFiles, 1)
			return nil
		})

		if err != nil {
			if err == ctx.Err() {
				return err
			}
			// 单个根目录扫描失败不中断其他根目录
			continue
		}
	}

	return nil
}

// ScanIncremental 增量扫描（仅扫描自 lastScan 以来修改的文件）
func (s *FSScanner) ScanIncremental(ctx context.Context, cfg ScannerConfig, lastScan time.Time, callback func(info *model.FileInfo, eventType FileEventType) error) error {
	// 重置计数器
	atomic.StoreInt32(&s.scannedFiles, 0)
	atomic.StoreInt32(&s.addedFiles, 0)

	rootDirs := cfg.RootDirs
	if len(rootDirs) == 0 {
		return nil
	}

	for _, rootDir := range rootDirs {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		if !utils.IsDriveReady(rootDir) {
			continue
		}

		// 同一根目录下的文件同属一个卷，卷序列号按根目录探测一次即可
		volumeSerial := utils.GetVolumeSerial(rootDir)

		err := filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, walkErr error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if walkErr != nil {
				if !utils.IsDriveReady(p) {
					return filepath.SkipDir
				}
				return nil
			}

			if !utils.IsDriveReady(p) {
				return filepath.SkipDir
			}

			if d.IsDir() {
				if isExcludedDir(d.Name()) {
					return filepath.SkipDir
				}
				if isExcludedPath(p) {
					return filepath.SkipDir
				}
				if isDeepResourceDir(rootDir, p, d.Name()) {
					return filepath.SkipDir
				}
				if isSoftwareResourcePath(p) {
					return filepath.SkipDir
				}
				return nil
			}

			// 检查忽略的扩展名（临时文件类 + 二进制/系统产物，与 PathFilter 对齐）
			ext := strings.ToLower(filepath.Ext(p))
			if isIgnoredExt(ext) {
				return nil
			}

			// 获取文件信息
			info, err := d.Info()
			if err != nil {
				return nil
			}

			// 增量模式：仅处理 lastScan 之后修改的文件
			if !info.ModTime().After(lastScan) {
				return nil
			}

			atomic.AddInt32(&s.scannedFiles, 1)

			// 大小过滤（0B 文件直接跳过）
			size := info.Size()
			if size == 0 {
				return nil
			}
			if cfg.MinFileSize > 0 && size < cfg.MinFileSize {
				return nil
			}
			if cfg.MaxFileSize > 0 && size > cfg.MaxFileSize {
				return nil
			}

			s.mu.Lock()
			s.currentFile = p
			s.mu.Unlock()

			fileInfo := model.FileInfo{
				Path:         p,
				Name:         info.Name(),
				Size:         size,
				ModifiedTime: info.ModTime().UnixMilli(),
				Extension:    ext,
				VolumeSerial: volumeSerial,
			}

			if err := callback(&fileInfo, EventModify); err != nil {
				return err
			}

			atomic.AddInt32(&s.addedFiles, 1)
			return nil
		})

		if err != nil {
			if err == ctx.Err() {
				return err
			}
			continue
		}
	}

	return nil
}

// Progress 返回当前扫描进度
func (s *FSScanner) Progress() (scanned int, added int, currentFile string) {
	scanned = int(atomic.LoadInt32(&s.scannedFiles))
	added = int(atomic.LoadInt32(&s.addedFiles))
	s.mu.RLock()
	currentFile = s.currentFile
	s.mu.RUnlock()
	return
}
