package file_source

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// filteredLogInterval 被过滤事件的摘要日志最小间隔（避免日志被垃圾事件刷屏）
const filteredLogInterval = 10 * time.Second

// FSWatcher 文件系统监控器实现
// 基于 fsnotify 监听指定目录的文件创建/修改/删除事件
type FSWatcher struct {
	watchers      map[string]*fsnotify.Watcher // key: rootPath
	isRunning     bool
	mu            sync.RWMutex
	logs          []ChangeEntry
	logsMu        sync.RWMutex
	onEvent       func(eventType string, data interface{})
	onEventMu     sync.RWMutex // 独立锁，避免 addLog 在持有 mu.Lock() 时死锁
	lastEventTime time.Time
	done          chan struct{}

	collector FileCollector
	filter    *PathFilter

	// 被过滤事件计数（按 filteredLogInterval 汇总为一条 FILTERED 日志，保证可观测又不刷屏）
	filteredCount       int
	lastFilteredLogTime time.Time
}

// NewFSWatcher 创建文件系统监控器实例
func NewFSWatcher() *FSWatcher {
	return &FSWatcher{
		watchers: make(map[string]*fsnotify.Watcher),
		filter:   NewPathFilter(nil),
	}
}

// SetFilter 替换事件过滤器（服务层启动时注入含用户自定义规则的实例）
func (w *FSWatcher) SetFilter(f *PathFilter) {
	if f == nil {
		return
	}
	w.mu.Lock()
	w.filter = f
	w.mu.Unlock()
}

// maxWatchDirs 单个监控根路径下的最大子目录数上限
// 超过此数量后停止添加，避免监控整盘时内存爆炸
const maxWatchDirs = 50000

// Watch 添加监控根路径（仅挂载根目录，不递归遍历磁盘）
// 子目录监听由 PopulateWatchDirs 基于已索引目录列表批量挂载
func (w *FSWatcher) Watch(path string) error {
	w.addLog("DEBUG", path, "Watch() called")

	w.mu.Lock()
	defer w.mu.Unlock()

	// 跳过已存在的监控
	if _, exists := w.watchers[path]; exists {
		w.addLog("DEBUG", path, "Watch() already exists, returning")
		return nil
	}

	w.addLog("DEBUG", path, "Watch() creating fsnotify watcher...")
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		w.addLog("ERROR", path, fmt.Sprintf("Watch() fsnotify.NewWatcher failed: %v", err))
		return err
	}

	// 仅添加根路径
	w.addLog("DEBUG", path, "Watch() calling fsnotify.Add...")
	if err := watcher.Add(path); err != nil {
		watcher.Close()
		w.addLog("ERROR", path, fmt.Sprintf("Watch() fsnotify.Add failed: %v", err))
		return err
	}

	w.watchers[path] = watcher
	w.addLog("DEBUG", path, "Watch() completed successfully")

	// 添加变更日志
	w.addLog("WATCH", path, "添加监控目录")

	// 如果已在运行中，启动事件循环
	if w.isRunning {
		go w.watch(path, watcher)
	}

	return nil
}

// PopulateWatchDirs 基于已索引的目录列表批量挂载子目录监听
// dirs 来自全量索引数据库（IndexRepo.GetDirectoriesByPrefix），无需运行时扫盘
func (w *FSWatcher) PopulateWatchDirs(rootPath string, dirs []string) error {
	w.mu.RLock()
	watcher, exists := w.watchers[rootPath]
	w.mu.RUnlock()

	if !exists {
		return fmt.Errorf("watch root not found: %s", rootPath)
	}

	count := 0
	for _, dir := range dirs {
		if count >= maxWatchDirs {
			break
		}
		if dir == rootPath {
			continue
		}
		// 黑名单目录（缓存/系统/自定义排除规则）不挂载监听，从源头杜绝垃圾事件
		w.mu.RLock()
		filter := w.filter
		w.mu.RUnlock()
		if filter != nil && filter.ShouldIgnore(dir+string(filepath.Separator)) {
			continue
		}
		if err := watcher.Add(dir); err != nil {
			continue // 忽略无权限的目录
		}
		count++
	}

	w.addLog("POPULATE", rootPath, fmt.Sprintf("批量挂载子目录监听 %d 个", count))
	return nil
}

// Unwatch 移除监控路径
func (w *FSWatcher) Unwatch(path string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if watcher, exists := w.watchers[path]; exists {
		watcher.Close()
		delete(w.watchers, path)
		w.addLog("UNWATCH", path, "移除监控目录")
	}

	return nil
}

// WatchedPaths 返回当前监控的路径列表
func (w *FSWatcher) WatchedPaths() []string {
	w.mu.RLock()
	defer w.mu.RUnlock()

	paths := make([]string, 0, len(w.watchers))
	for p := range w.watchers {
		paths = append(paths, p)
	}
	return paths
}

// Start 启动监控事件循环
func (w *FSWatcher) Start(ctx context.Context) error {
	w.mu.Lock()
	if w.isRunning {
		w.mu.Unlock()
		return nil
	}
	w.isRunning = true
	w.done = make(chan struct{})

	// 为所有已注册的 watcher 启动事件循环
	for rootPath, watcher := range w.watchers {
		go w.watch(rootPath, watcher)
	}
	w.mu.Unlock()

	w.addLog("START", "", "监控服务已启动")
	return nil
}

// Stop 停止监控事件循环
func (w *FSWatcher) Stop() error {
	w.mu.Lock()
	if !w.isRunning {
		w.mu.Unlock()
		return nil
	}
	w.isRunning = false

	// 关闭 done 通道
	if w.done != nil {
		close(w.done)
	}

	// 关闭所有 watcher
	for path, watcher := range w.watchers {
		watcher.Close()
		delete(w.watchers, path)
	}
	w.mu.Unlock()

	w.addLog("STOP", "", "监控服务已停止")
	return nil
}

// OnEvent 设置事件回调（由 Kernel 注入）
func (w *FSWatcher) OnEvent(fn func(eventType string, data interface{})) {
	w.onEventMu.Lock()
	defer w.onEventMu.Unlock()
	w.onEvent = fn
}

// SetCollector 设置事件采集器，监控事件将转发给采集器处理
func (w *FSWatcher) SetCollector(c FileCollector) {
	w.onEventMu.Lock()
	defer w.onEventMu.Unlock()
	w.collector = c
}

// IsRunning 检查监控是否在运行
func (w *FSWatcher) IsRunning() bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.isRunning
}

// GetLogs 返回最近的变更日志
func (w *FSWatcher) GetLogs() []ChangeEntry {
	w.logsMu.RLock()
	defer w.logsMu.RUnlock()

	result := make([]ChangeEntry, len(w.logs))
	copy(result, w.logs)
	return result
}

// watch 监控指定路径的文件变更事件
func (w *FSWatcher) watch(rootPath string, watcher *fsnotify.Watcher) {
	for {
		select {
		case event, ok := <-watcher.Events:
			if !ok {
				return
			}

			// 新创建的目录递归添加监控
			if event.Has(fsnotify.Create) {
				if info, statErr := os.Stat(event.Name); statErr == nil && info.IsDir() {
					w.addNewDirectoriesRecursive(watcher, event.Name)
					w.addLog("CREATE_DIR", event.Name, "新目录已添加监控")
					// 整目录复制/解压时 fsnotify 只报「目录创建」，目录内既有文件不会再
					// 产生事件；挂上监听后补推一轮，避免新放入的文档/媒体漏扫。
					go w.enqueueExistingInNewDir(event.Name)
				}
			}

			w.onFileChange(event)

		case err, ok := <-watcher.Errors:
			if !ok {
				return
			}
			if err != nil {
				w.addLog("ERROR", rootPath, err.Error())
			}

		case <-w.done:
			return
		}
	}
}

// onFileChange 处理文件变更事件
func (w *FSWatcher) onFileChange(event fsnotify.Event) {
	// 第一道闸门：过滤非用户文件（缓存/黑名单目录/后缀/自定义排除规则）。
	// 命中即丢弃（不入队、不进监控日志），仅按 10s 汇总一条 FILTERED 摘要保证可观测。
	w.mu.RLock()
	filter := w.filter
	w.mu.RUnlock()
	if filter != nil && filter.ShouldIgnore(event.Name) {
		w.recordFiltered(event.Name)
		return
	}

	var eventType FileEventType
	var message string

	switch {
	case event.Has(fsnotify.Create):
		eventType = EventCreate
		message = "文件已创建"
	case event.Has(fsnotify.Write):
		eventType = EventModify
		message = "文件已修改"
	case event.Has(fsnotify.Remove):
		eventType = EventDelete
		message = "文件已删除"
	case event.Has(fsnotify.Rename):
		eventType = EventRename
		message = "文件已重命名"
	default:
		return
	}

	w.addLog(string(eventType), event.Name, message)

	// 转发事件给采集器（使用 onEventMu 避免与 mu 死锁）
	w.onEventMu.RLock()
	collector := w.collector
	w.onEventMu.RUnlock()
	if collector != nil {
		collector.OnFileChange(ChangeEvent{
			Type:      eventType,
			Path:      event.Name,
			Timestamp: time.Now(),
		})
	}
}

// recordFiltered 记录被过滤事件计数，并按 filteredLogInterval 汇总输出一条摘要日志
func (w *FSWatcher) recordFiltered(path string) {
	w.logsMu.Lock()
	w.filteredCount++
	now := time.Now()
	shouldLog := now.Sub(w.lastFilteredLogTime) >= filteredLogInterval
	if shouldLog {
		w.lastFilteredLogTime = now
		count := w.filteredCount
		w.filteredCount = 0
		w.logsMu.Unlock()

		w.addLog("FILTERED", filepath.Dir(path), fmt.Sprintf("已过滤 %d 条无关文件变更（缓存/黑名单/自定义规则）", count))
		return
	}
	w.logsMu.Unlock()
}

// addLog 记录变更日志并推送事件（带 200ms 节流保护）
// 注意：使用 onEventMu 而非 mu，避免在持有 mu.Lock() 时调用 addLog 造成自死锁
func (w *FSWatcher) addLog(eventType, path, message string) {
	entry := ChangeEntry{
		Time:    time.Now().Format("15:04:05"),
		Event:   eventType,
		Path:    path,
		Message: message,
	}

	w.logsMu.Lock()
	w.logs = append(w.logs, entry)
	if len(w.logs) > 100 {
		w.logs = w.logs[len(w.logs)-100:]
	}
	w.logsMu.Unlock()

	// 使用独立锁读取 onEvent，避免与 mu.Lock() 死锁
	w.onEventMu.RLock()
	onEvent := w.onEvent
	w.onEventMu.RUnlock()

	if onEvent != nil {
		now := time.Now()
		if now.Sub(w.lastEventTime) < 200*time.Millisecond {
			return
		}
		w.lastEventTime = now
		onEvent("watcher:change", entry)
	}
}

// enqueueExistingInNewDir 新目录挂载监听后，把目录内已存在的文件补推为创建事件。
// fsnotify 既不递归也不回放：整个文件夹被复制/解压进来时，只有目录本身触发 CREATE，
// 里面的文件不会有任何事件，必须主动补推一轮才能进入增量采集与向量链路。
// 延迟 2s 等复制落盘（CREATE 事件常早于目录内容写完），单目录最多补推 2000 个文件。
func (w *FSWatcher) enqueueExistingInNewDir(dir string) {
	const maxBackfill = 2000

	time.Sleep(2 * time.Second)

	count := 0
	_ = filepath.Walk(dir, func(p string, info os.FileInfo, walkErr error) error {
		if walkErr != nil || info == nil || info.IsDir() {
			return nil
		}
		if count >= maxBackfill {
			return filepath.SkipAll
		}
		count++
		w.onFileChange(fsnotify.Event{Name: p, Op: fsnotify.Create})
		return nil
	})
	if count > 0 {
		w.addLog("BACKFILL", dir, fmt.Sprintf("新目录既有文件补推 %d 个", count))
	}
}

// addNewDirectoriesRecursive 为新创建的目录递归添加监控（带数量上限与黑名单过滤）
func (w *FSWatcher) addNewDirectoriesRecursive(watcher *fsnotify.Watcher, newDirPath string) {
	w.mu.RLock()
	filter := w.filter
	w.mu.RUnlock()

	dirCount := 0
	_ = filepath.Walk(newDirPath, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil || !info.IsDir() {
			return nil
		}
		// 缓存/黑名单目录（如 WXWork 新建缓存子目录）不挂载
		if filter != nil && path != newDirPath && filter.ShouldIgnore(path+string(filepath.Separator)) {
			return filepath.SkipDir
		}
		if dirCount >= 1000 {
			return filepath.SkipDir
		}
		if addErr := watcher.Add(path); addErr != nil {
			return nil
		}
		dirCount++
		return nil
	})
}
