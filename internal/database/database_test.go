package database

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cockroachdb/pebble"
)

// openTestDB 在临时目录下打开一个空数据库
func openTestDB(t *testing.T) *DB {
	t.Helper()
	db, err := NewDB(filepath.Join(t.TempDir(), "pebble.db"))
	if err != nil {
		t.Fatalf("NewDB failed: %v", err)
	}
	return db
}

// TestClosedOperationsReturnErrClosed 关闭后的读写/迭代/批处理应返回 ErrClosed（而非交给底层 panic）
func TestClosedOperationsReturnErrClosed(t *testing.T) {
	db := openTestDB(t)
	if err := db.Set([]byte("k"), []byte("v")); err != nil {
		t.Fatalf("Set failed: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	if _, err := db.Get([]byte("k")); err != ErrClosed {
		t.Fatalf("Get after close = %v, want ErrClosed", err)
	}
	if err := db.Set([]byte("k"), []byte("v2")); err != ErrClosed {
		t.Fatalf("Set after close = %v, want ErrClosed", err)
	}
	if err := db.Delete([]byte("k")); err != ErrClosed {
		t.Fatalf("Delete after close = %v, want ErrClosed", err)
	}
	if _, err := db.NewIter(&pebble.IterOptions{}); err != ErrClosed {
		t.Fatalf("NewIter after close = %v, want ErrClosed", err)
	}
	if _, err := db.NewBatch(); err != ErrClosed {
		t.Fatalf("NewBatch after close = %v, want ErrClosed", err)
	}
	values, errs := db.GetMany([][]byte{[]byte("k")}, 4)
	if errs[0] != ErrClosed || values[0] != nil {
		t.Fatalf("GetMany after close = (%v, %v), want (nil, ErrClosed)", values[0], errs[0])
	}
	// 幂等：重复 Close 不报错
	if err := db.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}
}

// TestCloseWaitsForInflightIterator 未关闭的迭代器应阻止 Close 真正关闭 Pebble，
// 期间迭代器仍可正常读取，Close 在迭代器关闭后才返回。
func TestCloseWaitsForInflightIterator(t *testing.T) {
	db := openTestDB(t)
	if err := db.Set([]byte("k"), []byte("v")); err != nil {
		t.Fatalf("Set failed: %v", err)
	}
	iter, err := db.NewIter(&pebble.IterOptions{})
	if err != nil {
		t.Fatalf("NewIter failed: %v", err)
	}

	closed := make(chan error, 1)
	go func() { closed <- db.Close() }()

	select {
	case <-closed:
		t.Fatal("Close returned while iterator still open")
	case <-time.After(200 * time.Millisecond):
	}

	// Close 等待期间，迭代器仍可安全访问（修复前这里会 panic: pebble: closed）
	if !iter.First() || iter.Error() != nil {
		t.Fatalf("iterator unusable while Close is waiting: %v", iter.Error())
	}
	if err := iter.Close(); err != nil {
		t.Fatalf("iter.Close failed: %v", err)
	}

	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("Close failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return after iterator closed")
	}
}

// TestGetManyConcurrentWithClose 关闭与并发批量读同时发生时不 panic（对应 crash 日志中的 pebble: closed）
func TestGetManyConcurrentWithClose(t *testing.T) {
	db := openTestDB(t)
	keys := make([][]byte, 0, 200)
	for i := 0; i < 200; i++ {
		key := []byte("k" + string(rune('a'+i%26)) + string(rune('a'+i/26)))
		keys = append(keys, key)
		if err := db.Set(key, []byte("v")); err != nil {
			t.Fatalf("Set failed: %v", err)
		}
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				db.GetMany(keys, 8)
			}
		}()
	}
	if err := db.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	wg.Wait()
}

// mkFakeDBDir 在父目录下创建一个模拟数据库目录（含标记文件）
func mkFakeDBDir(t *testing.T, parent, name string) string {
	t.Helper()
	dir := filepath.Join(parent, name)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("MkdirAll(%s) failed: %v", dir, err)
	}
	marker := filepath.Join(dir, "CURRENT")
	if err := os.WriteFile(marker, []byte("fake-pebble-data"), 0644); err != nil {
		t.Fatalf("WriteFile(%s) failed: %v", marker, err)
	}
	return dir
}

func TestBackupCorruptedDB(t *testing.T) {
	parent := t.TempDir()
	dbPath := mkFakeDBDir(t, parent, "pebble.db")

	backupPath, err := backupCorruptedDB(dbPath)
	if err != nil {
		t.Fatalf("backupCorruptedDB failed: %v", err)
	}
	if !strings.Contains(backupPath, "pebble.db.corrupt-") {
		t.Fatalf("backup path %q does not contain expected prefix", backupPath)
	}
	// 原目录应已不存在，备份目录应存在且含标记文件
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatalf("original dir %s should be moved away", dbPath)
	}
	if _, err := os.Stat(filepath.Join(backupPath, "CURRENT")); err != nil {
		t.Fatalf("backup dir missing marker file: %v", err)
	}
}

func TestBackupPrunesOldest(t *testing.T) {
	parent := t.TempDir()
	dbPath := filepath.Join(parent, "pebble.db")

	// 连续触发 maxCorruptBackups+2 次备份（每次先重建原目录）
	var backups []string
	for i := 0; i < maxCorruptBackups+2; i++ {
		mkFakeDBDir(t, parent, "pebble.db")
		bp, err := backupCorruptedDB(dbPath)
		if err != nil {
			t.Fatalf("backup #%d failed: %v", i, err)
		}
		backups = append(backups, bp)
	}

	paths, err := listCorruptBackupPaths(dbPath)
	if err != nil {
		t.Fatalf("listCorruptBackupPaths failed: %v", err)
	}
	if len(paths) != maxCorruptBackups {
		t.Fatalf("expected %d backups after prune, got %d", maxCorruptBackups, len(paths))
	}
	// 最旧的备份应被清理（不在列表中）
	if _, err := os.Stat(backups[0]); !os.IsNotExist(err) {
		t.Fatalf("oldest backup %s should have been pruned", backups[0])
	}
	// 最新的一份应保留
	last := backups[len(backups)-1]
	if _, err := os.Stat(last); err != nil {
		t.Fatalf("newest backup %s should be kept: %v", last, err)
	}
}
