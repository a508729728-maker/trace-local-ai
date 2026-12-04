package service

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/repository"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

var excludeDirNames = map[string]bool{
	`$RECYCLE.BIN`:              true,
	`Recycled`:                  true,
	`System Volume Information`: true,
	`Recovery`:                  true,
	`Windows`:                   true,
	`Program Files`:             true,
	`Program Files (x86)`:       true,
	`ProgramData`:               true,
	`PerfLogs`:                  true,
	`INetCache`:                 true,
	`node_modules`:              true,
	`.git`:                      true,
	`.vscode`:                   true,
	`.idea`:                     true,
	`__pycache__`:               true,
	`.venv`:                     true,
	`venv`:                      true,
	`.cache`:                    true,
	// v0.9.6：应用缓存目录产物（剪映/浏览器/各类 App 的 Cache 内容无检索价值）
	`Cache`:       true,
	`Caches`:      true,
	`Code Cache`:  true,
	`GPUCache`:    true,
	`Cache2`:      true,
	`ShaderCache`: true,
	// v0.9.14：应用数据与开发者工具链缓存（与 file_source/scanner.go 保持一致）
	`AppData`:    true,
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

var excludeDirNamesLower = func() map[string]bool {
	m := make(map[string]bool, len(excludeDirNames))
	for k := range excludeDirNames {
		m[strings.ToLower(k)] = true
	}
	return m
}()

func isExcludedDir(name string) bool {
	return excludeDirNamesLower[strings.ToLower(name)]
}

var excludePathSegments = []string{
	`\AppData\Local\Temp`,
	`\AppData\Local\Microsoft\Windows\INetCache`,
	`\AppData\Local\Google\Chrome\User Data\Default\Cache`,
	`\AppData\Local\Microsoft\Edge\User Data\Default\Cache`,
	`\AppData\Local\Packages`,
	`\AppData\Local\Microsoft\Windows\Explorer`,
	`\AppData\Local\CrashDumps`,
	`\AppData\Local\D3DSCache`,
	`\AppData\Local\FontCache`,
	`\AppData\LocalLow`,
	`\AppData\`,
	`\go\pkg`,
	`\gopath\pkg`,
	`\$RECYCLE.BIN`,
	`\System Volume Information`,
}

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
// 超过即视为软件安装资源目录（编辑器/客户端自带的图标与本地化资源），整棵子树跳过。
const maxResourceDirDepth = 3

// isDeepResourceDir 是否为层级过深的 resources 目录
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
// 与 file_source/scanner.go 保持一致：多级路径段规则（如 resources\app）用段序列精确匹配，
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
// 拦不住，这里按「resources 后紧跟 app」的段序列整体跳过。
func isSoftwareResourcePath(p string) bool {
	segs := strings.FieldsFunc(strings.ToLower(p), func(r rune) bool { return r == '\\' || r == '/' })
	return hasAdjacentSegments(segs, "resources", "app")
}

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

// StreamOptions 流式扫描扩展选项（零值 = 行为与历史完全一致）
type StreamOptions struct {
	// OnFlushed batch 落盘成功后回调，入参为该批次最后一条记录的路径。
	// 断点必须与落盘边界严格对齐——否则中断时内存 batch 残留（≤500×盘数）丢失，
	// 且残留文件位于断点之前的 WalkDir 序区间，续扫覆盖不到，会造成漏索引。
	// nil 时行为同历史版本（不记断点）。
	OnFlushed func(lastPath string)

	// ResumeDrives 盘级断点（盘符如 "C:" → 该盘最后确认落盘的文件路径）。
	// 命中盘从断点文件的父目录续扫（断点之前的 WalkDir 序区间必然已入库），
	// 未命中的盘从根全量；写库 Set 覆盖语义保证重扫幂等。nil 时全部从根扫描。
	ResumeDrives map[string]string
}

// resumeStart 计算给定扫描根的续扫起点：命中断点则从断点文件的父目录开始，
// 否则原样返回 root。单盘内 WalkDir 串行保证「断点=该盘最后落盘文件」，
// 因此父目录之前（WalkDir 序）的兄弟子树必然已入库，跳过零遗漏。
func resumeStart(resume map[string]string, root string) string {
	if len(resume) == 0 {
		return root
	}
	key := strings.ToUpper(filepath.VolumeName(root))
	if last, ok := resume[key]; ok && last != "" {
		if dir := filepath.Dir(last); dir != "" {
			return dir
		}
	}
	return root
}

type IndexStrategy interface {
	ExecuteStream(ctx context.Context, scope, path string,
		onRecord func(model.FileIndexRecord) error,
		progressCallback func(int, int), opts StreamOptions) (*model.IndexResult, error)
	GetName() string
}

type RecursiveIndexStrategy struct {
	repo        *repository.IndexRepo
	logger      *utils.Logger
	enableBatch bool
}

func NewRecursiveIndexStrategy(repo *repository.IndexRepo, logger *utils.Logger) *RecursiveIndexStrategy {
	return &RecursiveIndexStrategy{
		repo:        repo,
		logger:      logger,
		enableBatch: true,
	}
}

// NewRecursiveIndexStrategyNoBatch 创建不处理 batch 的递归策略（供 ParallelIndexStrategy 使用）
func NewRecursiveIndexStrategyNoBatch() *RecursiveIndexStrategy {
	return &RecursiveIndexStrategy{
		enableBatch: false,
	}
}

func (s *RecursiveIndexStrategy) GetName() string {
	return "recursive"
}

func (s *RecursiveIndexStrategy) ExecuteStream(ctx context.Context, scope, path string,
	onRecord func(model.FileIndexRecord) error,
	progressCallback func(int, int), opts StreamOptions) (*model.IndexResult, error) {

	result := &model.IndexResult{
		Success:       true,
		IndexedFiles:  0,
		IndexedDrives: 0,
		FailedDrives:  []string{},
	}

	var localBatch []model.FileIndexRecord
	var wrappedOnRecord func(model.FileIndexRecord) error

	if s.enableBatch && s.repo != nil && s.logger != nil {
		// 启用 batch 模式：在内部处理 batch 写入
		localBatch = make([]model.FileIndexRecord, 0, 500)

		wrappedOnRecord = func(record model.FileIndexRecord) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			// 添加到本地 batch
			localBatch = append(localBatch, record)

			// batch 满了就写入数据库（落盘成功后先对齐断点，再清空 batch）
			if len(localBatch) >= 500 {
				if err := s.repo.BatchInsert(localBatch); err != nil {
					s.logger.Errorf("Recursive batch insert failed: %v", err)
					return err
				}
				if opts.OnFlushed != nil {
					opts.OnFlushed(localBatch[len(localBatch)-1].Path)
				}
				localBatch = localBatch[:0]
			}

			// 调用原始回调（用于统计）
			if onRecord != nil {
				return onRecord(record)
			}
			return nil
		}
	} else {
		// 不启用 batch 模式：直接调用原始回调
		wrappedOnRecord = func(record model.FileIndexRecord) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if onRecord != nil {
				return onRecord(record)
			}
			return nil
		}
	}

	if scope == "all" {
		drives := getWindowsDrives()
		result.IndexedDrives = len(drives)

		for _, drive := range drives {
			if ctx.Err() != nil {
				result.Success = false
				return result, ctx.Err()
			}

			// 断点续扫：命中盘从断点父目录继续，未命中盘从根全量
			if err := s.walkPathStream(ctx, resumeStart(opts.ResumeDrives, drive), wrappedOnRecord, progressCallback, result); err != nil {
				if err == ctx.Err() {
					result.Success = false
					return result, err
				}
				result.FailedDrives = append(result.FailedDrives, drive)
			}

			// 如果启用了 batch，每个 drive 处理完后刷新剩余的 batch
			if s.enableBatch && s.repo != nil && len(localBatch) > 0 {
				if err := s.repo.BatchInsert(localBatch); err != nil {
					s.logger.Errorf("Recursive batch insert failed after drive: %v", err)
					return result, err
				}
				if opts.OnFlushed != nil {
					opts.OnFlushed(localBatch[len(localBatch)-1].Path)
				}
				localBatch = localBatch[:0]
			}
		}
	} else if scope == "drive" || scope == "path" {
		// 断点续扫：命中盘从断点父目录继续（手动指定路径的重建不传 Resume，起点不变）
		if err := s.walkPathStream(ctx, resumeStart(opts.ResumeDrives, path), wrappedOnRecord, progressCallback, result); err != nil {
			if err == ctx.Err() {
				result.Success = false
				return result, err
			}
			result.FailedDrives = append(result.FailedDrives, path)
		}

		// 如果启用了 batch，处理完后刷新剩余的 batch
		if s.enableBatch && s.repo != nil && len(localBatch) > 0 {
			if err := s.repo.BatchInsert(localBatch); err != nil {
				s.logger.Errorf("Recursive batch insert failed: %v", err)
				return result, err
			}
			if opts.OnFlushed != nil {
				opts.OnFlushed(localBatch[len(localBatch)-1].Path)
			}
		}
	}

	return result, nil
}

func (s *RecursiveIndexStrategy) walkPathStream(ctx context.Context, path string,
	onRecord func(model.FileIndexRecord) error,
	progressCallback func(int, int),
	result *model.IndexResult) error {

	processedFiles := 0

	return filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		if err != nil {
			return nil
		}

		if d.IsDir() {
			if isExcludedDir(d.Name()) {
				return filepath.SkipDir
			}
			if isExcludedPath(p) {
				return filepath.SkipDir
			}
			if isDeepResourceDir(path, p, d.Name()) {
				return filepath.SkipDir
			}
			if isSoftwareResourcePath(p) {
				return filepath.SkipDir
			}
			return nil
		}

		ext := strings.ToLower(filepath.Ext(p))
		if ignoreExtensions[ext] {
			return nil
		}

		info, err := d.Info()
		if err != nil {
			return nil
		}

		drive := utils.GetDriveLetter(p)

		record := model.FileIndexRecord{
			Path:         p,
			Name:         info.Name(),
			LowerPath:    strings.ToLower(p),
			LowerName:    strings.ToLower(info.Name()),
			Size:         info.Size(),
			ModifiedTime: info.ModTime().UnixMilli(),
			CreatedTime:  info.ModTime().UnixMilli(),
			FileType:     "file",
			Extension:    ext,
			Attributes:   0,
			Drive:        drive,
			IndexedAt:    time.Now().UnixMilli(),
		}

		if err := onRecord(record); err != nil {
			return err
		}

		result.IndexedFiles++
		processedFiles++

		if progressCallback != nil && processedFiles%1000 == 0 {
			progressCallback(processedFiles, 0)
		}

		return nil
	})
}

type ParallelIndexStrategy struct {
	workerCount int
	repo        *repository.IndexRepo
	logger      *utils.Logger
}

func NewParallelIndexStrategy(workerCount int, repo *repository.IndexRepo, logger *utils.Logger) *ParallelIndexStrategy {
	if workerCount <= 0 {
		workerCount = 4
	}
	return &ParallelIndexStrategy{
		workerCount: workerCount,
		repo:        repo,
		logger:      logger,
	}
}

func (s *ParallelIndexStrategy) GetName() string {
	return "parallel"
}

func (s *ParallelIndexStrategy) ExecuteStream(ctx context.Context, scope, path string,
	onRecord func(model.FileIndexRecord) error,
	progressCallback func(int, int), opts StreamOptions) (*model.IndexResult, error) {

	result := &model.IndexResult{
		Success:       true,
		IndexedFiles:  0,
		IndexedDrives: 0,
		FailedDrives:  []string{},
	}

	if scope == "all" {
		drives := getWindowsDrives()
		result.IndexedDrives = len(drives)

		var wg sync.WaitGroup
		pool := make(chan struct{}, s.workerCount)
		errChan := make(chan error, len(drives))
		var totalCount atomic.Int64

		for _, drive := range drives {
			if ctx.Err() != nil {
				result.Success = false
				return result, ctx.Err()
			}

			wg.Add(1)
			go func(d string) {
				defer wg.Done()
				pool <- struct{}{}
				defer func() { <-pool }()

				if ctx.Err() != nil {
					return
				}

				// 每个 worker 拥有独立的 local batch
				localBatch := make([]model.FileIndexRecord, 0, 500)

				// 断点续扫：命中盘从断点父目录继续（start 只在外层解析一次，
				// 内层不带 ResumeDrives，避免对已推进的起点重复取父目录）
				start := resumeStart(opts.ResumeDrives, d)
				recursiveStrategy := NewRecursiveIndexStrategyNoBatch()
				_, err := recursiveStrategy.ExecuteStream(ctx, "drive", start,
					func(record model.FileIndexRecord) error {
						if ctx.Err() != nil {
							return ctx.Err()
						}

						// 添加到本地 batch
						localBatch = append(localBatch, record)

						// batch 满了就直接写入数据库（无共享锁；落盘成功后先对齐断点）
						if len(localBatch) >= 500 {
							if err := s.repo.BatchInsert(localBatch); err != nil {
								s.logger.Errorf("Worker batch insert failed: %v", err)
								return err
							}
							if opts.OnFlushed != nil {
								opts.OnFlushed(localBatch[len(localBatch)-1].Path)
							}
							localBatch = localBatch[:0]
						}

						// 调用原始回调（用于统计）
						if onRecord != nil {
							if err := onRecord(record); err != nil {
								return err
							}
						}

						current := totalCount.Add(1)
						if progressCallback != nil && current%1000 == 0 {
							progressCallback(int(current), 0)
						}
						return nil
					}, nil, StreamOptions{})

				// Worker 结束时刷新剩余的 local batch
				if len(localBatch) > 0 {
					if err := s.repo.BatchInsert(localBatch); err != nil {
						s.logger.Errorf("Worker final batch insert failed: %v", err)
						errChan <- err
						return
					}
					if opts.OnFlushed != nil {
						opts.OnFlushed(localBatch[len(localBatch)-1].Path)
					}
				}

				if err != nil {
					errChan <- err
					return
				}
			}(drive)
		}

		wg.Wait()
		close(errChan)

		var firstErr error
		for err := range errChan {
			if err == nil {
				continue
			}
			// 任何落盘/扫描失败都必须上报：此前只处理 ctx 取消，
			// 磁盘写失败会被静默丢弃，前端仍显示「成功、N 文件」。
			result.Success = false
			if firstErr == nil {
				firstErr = err
			}
			if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
				s.logger.Errorf("Parallel index worker failed: %v", err)
			}
		}
		if firstErr != nil {
			result.ErrorMessage = firstErr.Error()
			return result, firstErr
		}

		result.IndexedFiles = int(totalCount.Load())
	} else {
		recursiveStrategy := NewRecursiveIndexStrategyNoBatch()
		return recursiveStrategy.ExecuteStream(ctx, scope, path, onRecord, progressCallback, opts)
	}

	return result, nil
}

func getWindowsDrives() []string {
	drives := []string{}
	for _, drive := range "ABCDEFGHIJKLMNOPQRSTUVWXYZ" {
		d := string(drive) + ":\\"
		if _, err := os.Stat(d); err == nil {
			drives = append(drives, d)
		}
	}
	if len(drives) == 0 {
		drives = []string{"C:\\"}
	}
	return drives
}
