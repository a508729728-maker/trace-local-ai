package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/contentcheck"
	"github.com/a508729728-maker/trace-local-ai/internal/file_source"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin/embedrules"
	"github.com/a508729728-maker/trace-local-ai/internal/repository"
	"github.com/a508729728-maker/trace-local-ai/internal/sysload"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

const (
	// catchUpIdleThreshold 补扫只在「闲时」启动：距最后一次键鼠输入 ≥ 2 分钟即视为用户离开；
	// 屏幕锁定时无需等待（用户不在场）。不设固定启动延时，用户在场时一直等待。
	catchUpIdleThreshold = 2 * time.Minute
	// catchUpIdlePollInterval 闲时判定的轮询间隔（仅用于等待空闲，不是扫描定时器）
	catchUpIdlePollInterval = 15 * time.Second
	// catchUpScanMaxFiles 单根路径单次补扫最多补录文件数（剩余文件下次启动继续，幂等可收敛）
	catchUpScanMaxFiles = 2000
	// catchUpScanMaxDuration 单根路径单次补扫的「有效扫描时长」上限（等待空闲的时间不计入）
	catchUpScanMaxDuration = 10 * time.Minute
)

// WatcherLogEntry 文件变更日志条目
type WatcherLogEntry struct {
	Time    string `json:"time"`
	Event   string `json:"event"`
	Path    string `json:"path"`
	Message string `json:"message"`
}

// WatcherService 文件监控服务
// 委托给 file_source 模块实现实际的文件监控和增量采集
type WatcherService struct {
	config  *ConfigService
	logger  *utils.Logger
	onEvent func(event string, data interface{})
	mu      sync.RWMutex

	// ===== 文件源系统组件 =====
	fileWatcher    file_source.FileWatcher
	fileCollector  file_source.FileCollector
	metadataWriter *file_source.MetadataWriter
	indexRepo      *repository.IndexRepo   // 用于查询已索引目录列表
	pathFilter     *file_source.PathFilter // 事件过滤器（含用户自定义排除规则）

	// N-5：监控组件根 ctx 的取消函数——Start 注入 WithCancel，Stop 时取消，
	// 应用退出时采集/监听内部派生的 ctx 及时终止（原为无界 context.Background）
	cancel context.CancelFunc

	// 启动/新增目录补扫：fsnotify 只捕获监听建立之后的变更，应用关闭期间新增的
	// 文件不会产生任何事件。catchUpRoots 记录正在补扫的根路径，避免重复并发遍历。
	catchUpMu    sync.Mutex
	catchUpRoots map[string]bool
	// sysLoad 系统闲时采样（键鼠空闲 / 锁屏）：补扫只在用户离开时执行，
	// 用户在场时让路前台操作，不做抢占式全盘遍历。
	sysLoad sysload.Sampler
}

// NewWatcherService 创建文件监控服务实例
func NewWatcherService(config *ConfigService, indexSvc *IndexService, logger *utils.Logger) *WatcherService {
	watcher := file_source.NewFSWatcher()
	metadataWriter := file_source.NewMetadataWriter(indexSvc.repo, indexSvc.searchRepo, logger)
	// 代次守卫：与 IndexService 共享同一计数器，全量重建时推进，
	// 增量写入落盘前校验，丢弃基于旧快照的陈旧写入（防幽灵文件复活）。
	metadataWriter.SetGenerationGuard(indexSvc.Generation())
	collector := file_source.NewFSCollector(metadataWriter, file_source.CollectorConfig{
		BatchDelay:   500 * time.Millisecond,
		MaxQueueSize: 1000,
	}, logger)

	watcher.SetCollector(collector)

	// 从配置恢复用户自定义排除规则（通配符），与内置黑名单共同过滤监控事件
	var customRules []string
	if config != nil {
		if val, err := config.Get("watcher_excludes"); err == nil && val != nil {
			if arr, ok := val.([]string); ok {
				customRules = arr
			}
		}
	}
	pathFilter := file_source.NewPathFilter(customRules)
	// 排除应用自身数据根（<安装目录> 下的 data / plugins）：整盘监控时若索引到自身
	// 索引库、插件向量库与 _retired 留存目录，会污染索引并长期占用插件数据文件句柄
	pathFilter.SetSkipRoots(utils.GetAppDataRoot())
	watcher.SetFilter(pathFilter)

	ws := &WatcherService{
		config:         config,
		logger:         logger,
		fileWatcher:    watcher,
		fileCollector:  collector,
		metadataWriter: metadataWriter,
		indexRepo:      indexSvc.repo,
		pathFilter:     pathFilter,
		catchUpRoots:   make(map[string]bool),
		sysLoad:        sysload.NewSampler(sysload.Options{}),
	}
	return ws
}

// SetOnEvent 设置事件回调（由 Kernel 注入 Wails EventsEmit）
func (s *WatcherService) SetOnEvent(fn func(event string, data interface{})) {
	s.onEvent = fn
	s.fileWatcher.OnEvent(fn)
}

// GetLogs 获取文件变更日志
func (s *WatcherService) GetLogs() []WatcherLogEntry {
	entries := s.fileWatcher.GetLogs()
	result := make([]WatcherLogEntry, len(entries))
	for i, e := range entries {
		result[i] = WatcherLogEntry{
			Time:    e.Time,
			Event:   e.Event,
			Path:    e.Path,
			Message: e.Message,
		}
	}
	return result
}

// Start 启动监控
func (s *WatcherService) Start() error {
	s.logger.Info("[WatcherService] Start() called")

	// N-5：监控组件是长生命周期服务，不能用固定超时的 ctx（30s 后会被误杀）；
	// 改用 WithCancel 并在 Stop() 取消，保证退出时内部派生任务及时终止
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.cancel = cancel
	// 采样器是一次性的（Start/Stop 各自只生效一次），监控停止后再次启动时重建，
	// 保证"闲时补扫"的判定在开关监控后仍然可用
	s.sysLoad = sysload.NewSampler(sysload.Options{})
	s.mu.Unlock()

	s.logger.Info("[WatcherService] Starting file collector...")
	if err := s.fileCollector.Start(ctx); err != nil {
		s.logger.Warnf("[WatcherService] fileCollector.Start failed: %v", err)
		return err
	}

	// 从配置恢复监控路径（仅挂载根目录，子目录异步从索引库批量挂载）
	val, _ := s.config.Get("watcher_paths")
	paths, _ := val.([]string)
	s.logger.Infof("[WatcherService] Restoring %d watch paths from config", len(paths))
	for _, path := range paths {
		s.logger.Infof("[WatcherService] Watching root path: %s", path)
		if err := s.fileWatcher.Watch(path); err != nil {
			s.logger.Warnf("Failed to restore watch for path %s: %v", path, err)
		}
		// 异步从索引库获取子目录列表并批量挂载（带 panic 恢复）
		go func(p string) {
			defer func() {
				if r := recover(); r != nil {
					fmt.Fprintf(os.Stderr, "[WatcherService] populateWatchDirsAsync goroutine panicked: %v\n", r)
				}
			}()
			s.populateWatchDirsAsync(p)
		}(path)
	}

	s.logger.Info("[WatcherService] Starting file watcher...")
	fmt.Fprintf(os.Stderr, "[WatcherService] Starting file watcher...\n")
	if err := s.fileWatcher.Start(ctx); err != nil {
		s.fileCollector.Stop()
		s.logger.Warnf("[WatcherService] fileWatcher.Start failed: %v", err)
		return err
	}

	s.logger.Info("[WatcherService] File watcher started successfully")

	// 启动补扫（异步）：应用关闭期间新增/改动的办公文档与媒体文件不会产生
	// fsnotify 事件，不补扫就会出现"文件明明在本地，检索却完全找不到"。
	// 按索引库 mtime 比对补齐，重复执行幂等；启动时机由系统闲时状态决定。
	if len(paths) > 0 {
		go func(roots []string) {
			for _, p := range roots {
				s.catchUpScanAsync(p)
			}
		}(append([]string(nil), paths...))
	}
	return nil
}

// Stop 停止监控（带超时保护，防止阻塞 Shutdown 流程）
func (s *WatcherService) Stop() error {
	s.logger.Info("[WatcherService] Stop() called")

	// 闲时采样先停：补扫协程随 fileWatcher 停止而退出，采样器无需继续 2s 轮询
	if smp := s.idleSampler(); smp != nil {
		smp.Stop()
	}

	// N-5：先取消监控根 ctx，通知采集/监听内部派生的 ctx 及时终止，再走各组件停止流程
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.mu.Unlock()

	// 文件监控器停止（带 3s 超时保护）
	watcherDone := make(chan error, 1)
	go func() {
		watcherDone <- s.fileWatcher.Stop()
	}()
	select {
	case err := <-watcherDone:
		if err != nil {
			s.logger.Warnf("[WatcherService] fileWatcher.Stop error: %v", err)
		} else {
			s.logger.Info("[WatcherService] fileWatcher stopped")
		}
	case <-time.After(3 * time.Second):
		s.logger.Warn("[WatcherService] fileWatcher.Stop timeout (3s), forcing continue")
	}

	// 文件采集器停止（带 1s 超时保护）
	collectorDone := make(chan error, 1)
	go func() {
		collectorDone <- s.fileCollector.Stop()
	}()
	select {
	case err := <-collectorDone:
		if err != nil {
			s.logger.Warnf("[WatcherService] fileCollector.Stop error: %v", err)
		} else {
			s.logger.Info("[WatcherService] fileCollector stopped")
		}
	case <-time.After(1 * time.Second):
		s.logger.Warn("[WatcherService] fileCollector.Stop timeout (1s), forcing continue")
	}

	s.logger.Info("[WatcherService] Stop() completed")
	return nil
}

// AddWatch 添加监控路径（立即返回，子目录监听异步从索引库批量挂载）
func (s *WatcherService) AddWatch(path string) error {
	s.logger.Infof("[WatcherService] AddWatch(%s) called", path)
	s.mu.Lock()

	// 检查 fileWatcher 是否已挂载此路径（而非检查 config）
	// 启动时从 config 恢复路径，config 已有但 fileWatcher 是新实例，需要重新挂载
	for _, p := range s.fileWatcher.WatchedPaths() {
		if p == path {
			s.logger.Infof("[WatcherService] AddWatch(%s): already watched", path)
			s.mu.Unlock()
			return nil
		}
	}

	// 更新 config（如果路径不在 config 中）
	val, _ := s.config.Get("watcher_paths")
	existing, _ := val.([]string)
	alreadyInConfig := false
	for _, p := range existing {
		if p == path {
			alreadyInConfig = true
			break
		}
	}
	if !alreadyInConfig {
		newPaths := make([]string, len(existing), len(existing)+1)
		copy(newPaths, existing)
		newPaths = append(newPaths, path)
		s.config.Set("watcher_paths", newPaths)
		if err := s.config.Save(); err != nil {
			s.logger.Warnf("[WatcherService] AddWatch(%s): config.Save failed: %v", path, err)
		}
	}

	// 仅挂载根目录（快速，不阻塞）
	if err := s.fileWatcher.Watch(path); err != nil {
		s.mu.Unlock()
		return err
	}

	s.mu.Unlock()

	s.logger.Infof("Added watch for path: %s", path)

	// 异步从索引库获取子目录列表并批量挂载（不阻塞前端，带 panic 恢复）
	go func(p string) {
		defer func() {
			if r := recover(); r != nil {
				fmt.Fprintf(os.Stderr, "[WatcherService] AddWatch populateWatchDirsAsync goroutine panicked: %v\n", r)
			}
		}()
		s.populateWatchDirsAsync(p)
	}(path)

	// 目录补扫：监听只对"加入监控之后"的变更生效，目录里已存在的文档/媒体需主动补录，
	// 否则用户新增监控一个装满 PDF 的目录后，这些文件永远不会进索引。
	go func(p string) {
		defer func() {
			if r := recover(); r != nil {
				fmt.Fprintf(os.Stderr, "[WatcherService] AddWatch catchUpScan goroutine panicked: %v\n", r)
			}
		}()
		s.catchUpScanAsync(p)
	}(path)

	return nil
}

// populateWatchDirsAsync 从索引库查询已索引的子目录列表，批量挂载文件监听
// 复用全量索引阶段缓存的目录树，避免运行时 filepath.Walk 扫盘
func (s *WatcherService) populateWatchDirsAsync(path string) {
	// 使用 stderr 直写确保日志可见（绕过 logrus 缓冲）
	fmt.Fprintf(os.Stderr, "[WatcherService] populateWatchDirsAsync(%s) started\n", path)
	defer func() {
		if r := recover(); r != nil {
			msg := fmt.Sprintf("[WatcherService] populateWatchDirsAsync(%s) panicked: %v", path, r)
			fmt.Fprintln(os.Stderr, msg)
			if s.logger != nil {
				s.logger.Error(msg)
			}
		}
	}()

	if s.logger != nil {
		s.logger.Infof("[WatcherService] populateWatchDirsAsync(%s) started", path)
	}
	if s.indexRepo == nil {
		fmt.Fprintf(os.Stderr, "[WatcherService] populateWatchDirsAsync(%s): indexRepo is nil\n", path)
		if s.logger != nil {
			s.logger.Warnf("IndexRepo not available, skipping populate for %s", path)
		}
		return
	}

	fmt.Fprintf(os.Stderr, "[WatcherService] populateWatchDirsAsync(%s): querying directories...\n", path)
	dirs, err := s.indexRepo.GetDirectoriesByPrefix(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[WatcherService] populateWatchDirsAsync(%s): GetDirectoriesByPrefix error: %v\n", path, err)
		if s.logger != nil {
			s.logger.Warnf("Failed to get indexed dirs for %s: %v", path, err)
		}
		return
	}

	if len(dirs) == 0 {
		// 索引库无此路径的目录记录 → 用 filepath.Walk 递归扫描挂载子目录
		// fsnotify v1.9.0 默认不递归监听（enableRecurse=false），必须逐个 Add 子目录
		fmt.Fprintf(os.Stderr, "[WatcherService] populateWatchDirsAsync(%s): no indexed dirs, falling back to filepath.Walk\n", path)
		if s.logger != nil {
			s.logger.Infof("No indexed dirs for %s, using filepath.Walk to populate subdirs", path)
		}
		s.populateWatchDirsByWalk(path)
		return
	}

	fmt.Fprintf(os.Stderr, "[WatcherService] populateWatchDirsAsync(%s): populating %d subdirs...\n", path, len(dirs))
	if err := s.fileWatcher.PopulateWatchDirs(path, dirs); err != nil {
		fmt.Fprintf(os.Stderr, "[WatcherService] populateWatchDirsAsync(%s): PopulateWatchDirs error: %v\n", path, err)
		if s.logger != nil {
			s.logger.Warnf("Failed to populate watch dirs for %s: %v", path, err)
		}
		return
	}

	fmt.Fprintf(os.Stderr, "[WatcherService] populateWatchDirsAsync(%s): completed, %d subdirs\n", path, len(dirs))
	if s.logger != nil {
		s.logger.Infof("Populated %d subdirs for watch: %s", len(dirs), path)
	}
}

// skipWatchDirs 不需要监控的系统目录（避免无意义的系统文件事件）
var skipWatchDirs = map[string]bool{
	"windows":                   true,
	"$recycle.bin":              true,
	"system volume information": true,
	"$windows.~ws":              true,
	"$windows.~bt":              true,
	"perflogs":                  true,
	"program files":             true,
	"program files (x86)":       true,
	"programdata":               true,
	"appdata":                   true,
	"config.msi":                true,
	"intel":                     true,
	"amd":                       true,
	"nvidia corporation":        true,
	"$sysreset":                 true,
	"recovery":                  true,
	"msocache":                  true,
	"documents and settings":    true,
}

// populateWatchDirsByWalk 使用 filepath.Walk 递归扫描目录并挂载监听
// 当索引库中没有该路径的目录记录时作为 fallback 使用
// fsnotify v1.9.0 默认不递归监听，必须逐个 Add 子目录
func (s *WatcherService) populateWatchDirsByWalk(rootPath string) {
	if s.logger != nil {
		s.logger.Infof("[WatcherService] populateWatchDirsByWalk(%s) started", rootPath)
	}

	var dirs []string
	count := 0
	err := filepath.Walk(rootPath, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return nil // 跳过无权限的目录
		}
		if !info.IsDir() {
			return nil
		}

		// 跳过系统目录
		base := strings.ToLower(info.Name())
		if path != rootPath && skipWatchDirs[base] {
			return filepath.SkipDir
		}

		if count >= 50000 {
			return filepath.SkipDir
		}
		dirs = append(dirs, path)
		count++
		return nil
	})
	if err != nil {
		if s.logger != nil {
			s.logger.Warnf("[WatcherService] populateWatchDirsByWalk(%s) error: %v", rootPath, err)
		}
		return
	}

	if len(dirs) == 0 {
		if s.logger != nil {
			s.logger.Warnf("[WatcherService] populateWatchDirsByWalk(%s) found 0 dirs", rootPath)
		}
		return
	}

	if s.logger != nil {
		s.logger.Infof("[WatcherService] populateWatchDirsByWalk(%s) found %d dirs, populating...", rootPath, len(dirs))
	}
	if err := s.fileWatcher.PopulateWatchDirs(rootPath, dirs); err != nil {
		if s.logger != nil {
			s.logger.Warnf("[WatcherService] populateWatchDirsByWalk(%s) PopulateWatchDirs error: %v", rootPath, err)
		}
		return
	}

	if s.logger != nil {
		s.logger.Infof("[WatcherService] populateWatchDirsByWalk(%s) completed, %d subdirs", rootPath, len(dirs))
	}
}

// RemoveWatch 移除监控路径
func (s *WatcherService) RemoveWatch(path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	val, _ := s.config.Get("watcher_paths")
	existing, _ := val.([]string)
	newPaths := make([]string, 0, len(existing))
	for _, p := range existing {
		if p != path {
			newPaths = append(newPaths, p)
		}
	}
	s.config.Set("watcher_paths", newPaths)
	if err := s.config.Save(); err != nil {
		s.logger.Warnf("[WatcherService] RemoveWatch(%s): config.Save failed: %v", path, err)
	}

	if err := s.fileWatcher.Unwatch(path); err != nil {
		return err
	}

	s.logger.Infof("Removed watch for path: %s", path)
	return nil
}

// GetWatchPaths 获取所有监控路径
func (s *WatcherService) GetWatchPaths() []string {
	return s.fileWatcher.WatchedPaths()
}

// IsRunning 检查监控是否在运行
func (s *WatcherService) IsRunning() bool {
	return s.fileWatcher.IsRunning()
}

// SetWatcherExcludes 覆盖用户自定义排除规则并立即生效（监控运行中也无需重启）
func (s *WatcherService) SetWatcherExcludes(rules []string) {
	if s.pathFilter != nil {
		s.pathFilter.SetCustomRules(rules)
	}
	s.logger.Infof("[WatcherService] watcher excludes updated: %d custom rules", len(rules))
}

// CleanupInvalidIndexes 存量垃圾清理：遍历现有索引，把命中过滤规则（内置黑名单 +
// 用户自定义排除规则）的记录走与增量删除完全相同的安全链路 —— MarkDeleted 墓碑 +
// afterDeleteFn 向量删除 + 搜索缓存失效；FTS5/LanceDB 残留由巡检兜底物理清理。
// 单条失败不中断整体。返回 {"scanned": 扫描数, "cleaned": 清理数, "failed": 失败数}。
//
// 内容真实性兜底：缓存目录（如企业微信 Cache\File）里也可能存在用户真实的 PDF/WPS
// 办公文档，路径规则命中只说明"疑似垃圾"。对仍存在且内容与扩展名相符的文件予以保留，
// 只清真正打不开的伪装数据；AppData/.git/node_modules 等结构噪音目录不做保留。
func (s *WatcherService) CleanupInvalidIndexes() map[string]int {
	scanned, cleaned, failed, kept := 0, 0, 0, 0
	if s.indexRepo != nil && s.pathFilter != nil && s.metadataWriter != nil {
		err := s.indexRepo.IterateAll(func(rec model.FileIndexRecord) error {
			if rec.IsDeleted() {
				return nil // 已是墓碑，跳过
			}
			scanned++
			if !s.pathFilter.ShouldIgnore(rec.Path) {
				return nil
			}
			// 内容校验优先：黑名单目录里也可能有真实文档（用户显式加入/同步落地），
			// 只要文件存在且内容通过魔数/文本校验就保留。
			// 历史实现额外要求"路径不在内置黑名单目录"，导致 Cache/File 下的真实 PDF
			// 被一并删除（存量单测 TestWatcherService_CleanupKeepsRealDocumentInCacheDir 长期失败）。
			// Reason==ReasonOK 才保留：未知扩展名（unverified）仍按黑名单清理。
			if res := contentcheck.CheckFile(rec.Path); res.OK && res.Reason == contentcheck.ReasonOK {
				kept++
				return nil
			}
			if err := s.metadataWriter.DeleteFile(rec.Path); err != nil {
				failed++
				s.logger.Warnf("[WatcherService] cleanup failed for %s: %v", rec.Path, err)
				return nil
			}
			cleaned++
			return nil
		})
		if err != nil {
			s.logger.Errorf("[WatcherService] cleanup iterate aborted: %v", err)
		}
	}
	s.logger.Infof("[WatcherService] invalid index cleanup done: scanned=%d cleaned=%d kept=%d failed=%d", scanned, cleaned, kept, failed)
	return map[string]int{"scanned": scanned, "cleaned": cleaned, "failed": failed}
}

// DeleteIndexRecord 删除单条索引记录（走与增量删除完全相同的安全链路：
// 墓碑落盘 + 向量删除钩子 + 搜索缓存失效）。供搜索侧发现"磁盘上已不对应任何文件"
// 的陈旧记录时就地清理，避免为了几条脏数据做全库扫描。
func (s *WatcherService) DeleteIndexRecord(path string) error {
	if s.metadataWriter == nil {
		return errors.New("metadata writer not initialized")
	}
	return s.metadataWriter.DeleteFile(path)
}

// SetVectorSyncHook 设置文件写入后的向量同步回调（用于增量更新向量索引）
func (s *WatcherService) SetVectorSyncHook(fn func(path string) error) {
	if s.metadataWriter != nil {
		s.metadataWriter.SetAfterWriteHook(fn)
	}
}

// SetVectorDeleteHook 设置文件删除后的向量索引删除回调（P1-5）
func (s *WatcherService) SetVectorDeleteHook(fn func(path string) error) {
	if s.metadataWriter != nil {
		s.metadataWriter.SetAfterDeleteHook(fn)
	}
}

// SetCacheInvalidateHook 设置文件变更后的搜索缓存定向失效回调（P1-5）
func (s *WatcherService) SetCacheInvalidateHook(fn func(path string)) {
	if s.metadataWriter != nil {
		s.metadataWriter.SetCacheInvalidateHook(fn)
	}
}

// SetActivityHook 设置文件活动统计回调（阶梯四：智能晨报数据采集）。
// 回调在采集器「按路径合并后」按事件类型触发（created/modified/deleted/renamed），
// 须在监控启动前调用；实现必须非阻塞（台账为 O(1) 内存累加，无 IO）。
func (s *WatcherService) SetActivityHook(fn func(eventType string, path string)) {
	if c, ok := s.fileCollector.(*file_source.FSCollector); ok && c != nil {
		c.SetBatchHook(fn)
	}
}

// catchUpScanAsync 后台补录 root 下「索引库没有」或「mtime 已变更」的可索引文档与媒体文件。
//
// 为什么需要：fsnotify 只能上报监听建立之后的变更。应用关闭期间拖入的 PDF/Office
// 文档、新增的整文件夹、以及监听建立前就已存在的文件都不会产生任何事件，
// 结果就是「文件在本地，检索/向量库完全找不到」。补扫按索引库记录的 mtime 判定，
// 重复执行幂等（已入库且未变更的文件直接跳过），因此不需要额外的水位线状态。
//
// 何时执行：不做固定延时、也不做定时任务，只在系统「闲时」执行——键鼠空闲达到
// catchUpIdleThreshold 或屏幕已锁定。用户在场时一直等待；扫描途中用户回来则就地
// 暂停，待再次空闲后继续，避免抢磁盘/CPU 影响前台使用。
func (s *WatcherService) catchUpScanAsync(root string) {
	if s.metadataWriter == nil || s.indexRepo == nil {
		return
	}
	root = filepath.Clean(root)
	if root == "" {
		return
	}

	// 同一根路径同一时刻只补扫一次（Start 与 AddWatch 可能对同一路径各触发一次）
	s.catchUpMu.Lock()
	if s.catchUpRoots[root] {
		s.catchUpMu.Unlock()
		return
	}
	s.catchUpRoots[root] = true
	s.catchUpMu.Unlock()
	defer func() {
		s.catchUpMu.Lock()
		delete(s.catchUpRoots, root)
		s.catchUpMu.Unlock()
	}()

	// 采样器幂等启动：AddWatch 触发时 Start() 可能因当时没有监控根而未启动
	if smp := s.idleSampler(); smp != nil {
		smp.Start()
	}
	// 用户在场时不动磁盘，等闲时再开始
	if !s.waitForIdle() {
		return
	}

	start := time.Now()
	deadline := start.Add(catchUpScanMaxDuration)
	scanned, added := 0, 0

	err := filepath.Walk(root, func(p string, info os.FileInfo, walkErr error) error {
		if walkErr != nil || info == nil {
			return nil
		}
		if added >= catchUpScanMaxFiles || time.Now().After(deadline) || !s.fileWatcher.IsRunning() {
			return filepath.SkipAll
		}
		if info.IsDir() {
			if p == root {
				return nil
			}
			// 与监控事件同一套黑名单：缓存/系统/依赖目录整棵跳过，避免整盘遍历成本失控
			if skipWatchDirs[strings.ToLower(info.Name())] || embedrules.IsNonEmbeddablePath(p) ||
				(s.pathFilter != nil && s.pathFilter.ShouldIgnore(p+string(filepath.Separator))) {
				return filepath.SkipDir
			}
			return nil
		}

		scanned++
		// 只补录「会进检索」的文件：可索引文档（含 PDF/Office）与媒体库文件。
		// 其余文件即使补录元数据也不会产生可检索内容，纯属浪费 IO。
		if !embedrules.IsIndexablePath(p, info.Size()) && !plugin.IsMediaExt(filepath.Ext(p)) {
			return nil
		}
		// 已入库且 mtime 一致：本轮无需重复写（幂等，后续启动会再次校验）
		if rec, getErr := s.indexRepo.Get(p); getErr == nil && rec != nil &&
			rec.ModifiedTime == info.ModTime().UnixMilli() {
			return nil
		}

		// 走与 watcher 事件完全相同的写入链路：元数据 → FTS 增量 → 媒体派生 → 向量同步
		if err := s.metadataWriter.WriteFile(p); err != nil {
			return nil
		}
		added++
		if added%20 == 0 {
			// 用户回来了：就地暂停，等下一次空闲再继续；等空闲的时长不计入扫描上限
			pauseStart := time.Now()
			if !s.waitForIdle() {
				return filepath.SkipAll
			}
			deadline = deadline.Add(time.Since(pauseStart))
			time.Sleep(20 * time.Millisecond) // 让路：不与前台检索/用户操作抢磁盘
		}
		return nil
	})

	if s.logger != nil {
		s.logger.Infof("[WatcherService] catch-up scan finished: root=%s scanned=%d added=%d elapsed=%s err=%v",
			root, scanned, added, time.Since(start).Round(time.Second), err)
	}
}

// idleSampler 读取当前闲时采样器（Start 会重建实例，需在锁内取用）
func (s *WatcherService) idleSampler() sysload.Sampler {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sysLoad
}

// waitForIdle 阻塞直到系统进入闲时（键鼠空闲达标或已锁屏），期间用户在场就一直等。
// 返回 false 表示监控已停止，调用方应结束补扫。
func (s *WatcherService) waitForIdle() bool {
	smp := s.idleSampler()
	if smp == nil {
		return false
	}
	// 空闲采集不可用（非 Windows 平台或 API 采样失败）时，等满 2 分钟按闲时处理，
	// 避免补扫永久不执行；正常平台该分支不会走到。
	const invalidSnapLimit = 8 // 8 × 15s = 2min
	warned := false
	invalidSnaps := 0
	for {
		if !s.fileWatcher.IsRunning() {
			return false
		}
		snap := smp.Latest()
		if snap.Valid {
			invalidSnaps = 0
			if snap.ScreenLocked || snap.IdleDuration >= catchUpIdleThreshold {
				return true
			}
		} else {
			invalidSnaps++
			if invalidSnaps >= invalidSnapLimit {
				return true
			}
		}
		if !warned && s.logger != nil {
			s.logger.Infof("[WatcherService] catch-up scan waiting for idle (user idle >= %s or screen locked)", catchUpIdleThreshold)
			warned = true
		}
		time.Sleep(catchUpIdlePollInterval)
	}
}
