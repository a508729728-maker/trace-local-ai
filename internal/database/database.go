package database

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/cockroachdb/pebble"
	"github.com/cockroachdb/pebble/vfs"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// maxCorruptBackups 损坏数据库备份最大保留份数（超出自动清理最旧的）
const maxCorruptBackups = 5

// ErrClosed 数据库已关闭：关闭后继续读写返回该错误，
// 而不是把已关闭的 Pebble 句柄交给底层触发 panic: pebble: closed。
var ErrClosed = errors.New("database: closed")

// Options 数据库选项
type Options struct {
	DBPath string
}

// DB 数据库封装
type DB struct {
	pebbleDB          *pebble.DB
	path              string
	cache             *pebble.Cache
	corruptBackupPath string // 4-3: 最近一次损坏自动备份路径（空=本次打开未发生备份）

	// mu 保护关闭生命周期：每次读写先 acquire 登记在途计数，操作结束 release。
	// Close 先把 closed 置位（拒绝新操作），再等待在途操作全部退出后才真正关闭 Pebble，
	// 避免「DB 已关闭但 GetMany worker / 迭代器仍在访问」触发 panic: pebble: closed。
	mu       sync.Mutex
	closed   bool
	inflight sync.WaitGroup
}

// acquire 登记一次在途数据库操作；关闭流程开始后返回 ErrClosed。
func (d *DB) acquire() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return ErrClosed
	}
	d.inflight.Add(1)
	return nil
}

// release 注销一次在途数据库操作
func (d *DB) release() {
	d.inflight.Done()
}

// NewDB 创建数据库实例
func NewDB(path string) (*DB, error) {
	var db *pebble.DB
	var err error
	corruptBackupPath := ""

	defer func() {
		if r := recover(); r != nil {
			err = &panicError{msg: "panic occurred during database open"}
			db = nil
		}
	}()

	if err := cleanupStaleLock(path); err != nil {
		return nil, err
	}

	cache := pebble.NewCache(64 << 20)

	opts := &pebble.Options{
		MemTableSize: 64 << 20,
		BytesPerSync: 1 << 20,
		Cache:        cache,
		FS:           vfs.Default,
	}

	db, err = pebble.Open(path, opts)
	if err != nil {
		cache.Unref()
		if isCorruptedError(err) {
			// 4-3: 数据库损坏 → 先备份原始数据（改名保留），再重建全新数据库，避免数据无备份直接丢失
			backupPath, backupErr := backupCorruptedDB(path)
			if backupErr != nil {
				return nil, fmt.Errorf("数据库损坏且自动备份失败: %v", backupErr)
			}
			corruptBackupPath = backupPath
			cache = pebble.NewCache(64 << 20)
			opts.Cache = cache
			db, err = pebble.Open(path, opts)
			if err != nil {
				return nil, err
			}
		} else {
			// 锁错误等非损坏错误：不删除任何数据（可能为另一实例占用或环境问题），交由上层人工处理
			return nil, err
		}
	}
	return &DB{pebbleDB: db, path: path, cache: cache, corruptBackupPath: corruptBackupPath}, nil
}

// GetCorruptBackupPath 返回最近一次损坏自动备份的目录路径（本次打开未发生备份时返回空串）
func (d *DB) GetCorruptBackupPath() string {
	if d == nil {
		return ""
	}
	return d.corruptBackupPath
}

func cleanupStaleLock(dbPath string) error {
	lockPath := filepath.Join(dbPath, "LOCK")
	if info, err := os.Stat(lockPath); err == nil && info.Size() < 1024 {
		if err := os.Remove(lockPath); err != nil {
			return err
		}
	}
	return nil
}

func isCorruptedError(err error) bool {
	errMsg := err.Error()
	return contains(errMsg, "corrupt") || contains(errMsg, "invalid memory address") || contains(errMsg, "nil pointer dereference")
}

// panicError 用于包装 panic 错误
type panicError struct {
	msg string
}

func (e *panicError) Error() string {
	return e.msg
}

// backupCorruptedDB 将损坏的数据库目录重命名为备份目录（<path>.corrupt-<毫秒时间戳>），
// 随后按 maxCorruptBackups 上限清理最旧备份。返回备份目录路径。
func backupCorruptedDB(path string) (string, error) {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return "", nil
	}
	ts := utils.TimestampFilename()
	backupPath := fmt.Sprintf("%s.corrupt-%s", path, ts)
	// 极端情况下（同毫秒多次备份）追加序号避免冲突
	for i := 2; ; i++ {
		if _, err := os.Stat(backupPath); os.IsNotExist(err) {
			break
		}
		backupPath = fmt.Sprintf("%s.corrupt-%s-%d", path, ts, i)
	}
	if err := os.Rename(path, backupPath); err != nil {
		return "", fmt.Errorf("备份损坏数据库 %s → %s 失败: %v", path, backupPath, err)
	}
	pruneCorruptBackups(path)
	return backupPath, nil
}

// pruneCorruptBackups 仅保留最近 maxCorruptBackups 份损坏备份，其余删除
func pruneCorruptBackups(dbPath string) {
	paths, err := listCorruptBackupPaths(dbPath)
	if err != nil {
		return
	}
	if len(paths) > maxCorruptBackups {
		for _, p := range paths[maxCorruptBackups:] {
			_ = os.RemoveAll(p)
		}
	}
}

// listCorruptBackupPaths 列出数据库损坏备份目录（按修改时间从新到旧）
func listCorruptBackupPaths(dbPath string) ([]string, error) {
	matches, err := filepath.Glob(dbPath + ".corrupt-*")
	if err != nil {
		return nil, err
	}
	type backupEntry struct {
		path    string
		modTime time.Time
	}
	entries := make([]backupEntry, 0, len(matches))
	for _, m := range matches {
		if info, err := os.Stat(m); err == nil && info.IsDir() {
			entries = append(entries, backupEntry{path: m, modTime: info.ModTime()})
		}
	}
	// 按修改时间倒序（最新在前）；同名同刻时按路径名倒序保证确定性
	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].modTime.Equal(entries[j].modTime) {
			return entries[i].modTime.After(entries[j].modTime)
		}
		return entries[i].path > entries[j].path
	})
	paths := make([]string, 0, len(entries))
	for _, e := range entries {
		paths = append(paths, e.path)
	}
	return paths, nil
}

// contains 判断字符串是否包含子串
func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > 0 && containsHelper(s, substr))
}

func containsHelper(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// Close 关闭数据库（幂等）。
// 先置 closed 拒绝新读写，再等待在途读写（含未关闭的迭代器/批处理）全部返回，
// 最后才关闭 Pebble 句柄，避免关闭与并发读写的竞态 panic。
func (d *DB) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	d.mu.Unlock()

	d.inflight.Wait()

	var err error
	if d.pebbleDB != nil {
		err = d.pebbleDB.Close()
	}
	// cache 必须在 pebbleDB 关闭之后再 Unref（Pebble 关闭过程仍会访问 cache）
	if d.cache != nil {
		d.cache.Unref()
		d.cache = nil
	}
	lockPath := filepath.Join(d.path, "LOCK")
	os.Remove(lockPath)
	return err
}

// Get 获取键值
func (d *DB) Get(key []byte) ([]byte, error) {
	if err := d.acquire(); err != nil {
		return nil, err
	}
	defer d.release()

	val, closer, err := d.pebbleDB.Get(key)
	if err != nil {
		return nil, err
	}
	defer closer.Close()
	result := make([]byte, len(val))
	copy(result, val)
	return result, nil
}

// GetMany 批量获取键值（并发读取，Pebble 并发读安全）。
// 返回与 keys 一一对应的结果切片：不存在的 key 返回 (nil, nil)（等价 ErrNotFound），
// 单个 key 读失败返回 (nil, err)。用于读侧批量回查，避免 for 循环逐个 Get 的 IO 串行开销。
func (d *DB) GetMany(keys [][]byte, workers int) ([][]byte, []error) {
	results := make([][]byte, len(keys))
	errs := make([]error, len(keys))
	if len(keys) == 0 {
		return results, errs
	}
	// 整个批量读（含 worker 协程）都在同一笔在途操作内，
	// 保证 Close 不会在 worker 读 Pebble 的中途关闭数据库。
	if err := d.acquire(); err != nil {
		for i := range errs {
			errs[i] = err
		}
		return results, errs
	}
	defer d.release()

	if workers <= 0 {
		workers = 8
	}
	if workers > len(keys) {
		workers = len(keys)
	}

	var wg sync.WaitGroup
	indexCh := make(chan int)

	// 固定 worker 池消费索引，每 worker 串行 Get（Pebble 单连接读安全，并发由引擎内部调度）
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range indexCh {
				val, closer, err := d.pebbleDB.Get(keys[i])
				if err != nil {
					if err == pebble.ErrNotFound {
						results[i] = nil
						continue
					}
					errs[i] = err
					continue
				}
				out := make([]byte, len(val))
				copy(out, val)
				results[i] = out
				closer.Close()
			}
		}()
	}

	for i := range keys {
		indexCh <- i
	}
	close(indexCh)
	wg.Wait()

	return results, errs
}

// Set 设置键值
func (d *DB) Set(key, value []byte) error {
	if err := d.acquire(); err != nil {
		return err
	}
	defer d.release()
	return d.pebbleDB.Set(key, value, pebble.Sync)
}

// Delete 删除键
func (d *DB) Delete(key []byte) error {
	if err := d.acquire(); err != nil {
		return err
	}
	defer d.release()
	return d.pebbleDB.Delete(key, pebble.Sync)
}

// Iter 迭代器包装：Close 时注销在途操作，
// 使 DB.Close 能等到迭代器用完再关闭 Pebble（嵌入 *pebble.Iterator，调用方无需改用法）。
type Iter struct {
	*pebble.Iterator
	release func()
	once    sync.Once
}

// Close 关闭迭代器并注销在途操作（幂等）
func (it *Iter) Close() error {
	var err error
	it.once.Do(func() {
		if it.Iterator != nil {
			err = it.Iterator.Close()
		}
		it.release()
	})
	return err
}

// NewIter 创建迭代器
func (d *DB) NewIter(opts *pebble.IterOptions) (*Iter, error) {
	if err := d.acquire(); err != nil {
		return nil, err
	}
	iter, err := d.pebbleDB.NewIter(opts)
	if err != nil {
		d.release()
		return nil, err
	}
	return &Iter{Iterator: iter, release: d.release}, nil
}

// Batch 批处理包装：Close 时注销在途操作（嵌入 *pebble.Batch，调用方无需改用法）。
type Batch struct {
	*pebble.Batch
	release func()
	once    sync.Once
}

// Close 关闭批处理并注销在途操作（幂等）
func (b *Batch) Close() error {
	var err error
	b.once.Do(func() {
		if b.Batch != nil {
			err = b.Batch.Close()
		}
		b.release()
	})
	return err
}

// NewBatch 创建批量操作
func (d *DB) NewBatch() (*Batch, error) {
	if err := d.acquire(); err != nil {
		return nil, err
	}
	return &Batch{Batch: d.pebbleDB.NewBatch(), release: d.release}, nil
}
