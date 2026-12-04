package file_source

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// mockIndexStore 实现 IndexStore 接口，用于测试
// 带锁：采集器在独立 goroutine 落库，测试主 goroutine 同时读取会造成数据竞争
type mockIndexStore struct {
	mu      sync.Mutex
	records map[string]*model.FileIndexRecord
}

func newMockIndexStore() *mockIndexStore {
	return &mockIndexStore{records: make(map[string]*model.FileIndexRecord)}
}

func (m *mockIndexStore) Set(record *model.FileIndexRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.records[record.Path] = record
	return nil
}

func (m *mockIndexStore) Delete(path string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.records, path)
	return nil
}

// MarkDeleted 写入墓碑标记（软删除，与 IndexRepo.MarkDeleted 语义一致）
func (m *mockIndexStore) MarkDeleted(path string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rec, ok := m.records[path]; ok {
		rec.Deleted = true
	}
	return nil
}

func (m *mockIndexStore) Get(path string) *model.FileIndexRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.records[path]
}

// mockSearchCache 实现 SearchCache 接口，用于测试
type mockSearchCache struct {
	invalidated bool
}

func (m *mockSearchCache) InvalidateFileCount() {
	m.invalidated = true
}

func TestMetadataWriter_WriteFile_RecordsVolumeSerial(t *testing.T) {
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "test.txt")
	if err := os.WriteFile(testFile, []byte("hello world"), 0644); err != nil {
		t.Fatal(err)
	}

	indexStore := newMockIndexStore()
	searchCache := &mockSearchCache{}
	logger := utils.NewLogger()

	writer := NewMetadataWriter(indexStore, searchCache, logger)

	if err := writer.WriteFile(testFile); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	saved := indexStore.Get(testFile)
	if saved == nil {
		t.Fatal("record not saved")
	}

	if saved.VolumeSerial == "" {
		t.Error("VolumeSerial should not be empty for a valid file path")
	} else {
		t.Logf("VolumeSerial correctly recorded: %s", saved.VolumeSerial)
	}
}

func TestMetadataWriter_SetAfterWriteHook_Called(t *testing.T) {
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "hook_test.txt")
	if err := os.WriteFile(testFile, []byte("hook test"), 0644); err != nil {
		t.Fatal(err)
	}

	indexStore := newMockIndexStore()
	searchCache := &mockSearchCache{}
	logger := utils.NewLogger()

	writer := NewMetadataWriter(indexStore, searchCache, logger)

	var capturedPath string
	writer.SetAfterWriteHook(func(path string) error {
		capturedPath = path
		return nil
	})

	if err := writer.WriteFile(testFile); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	if capturedPath != testFile {
		t.Errorf("afterWriteHook not called or wrong path: got %q, want %q", capturedPath, testFile)
	} else {
		t.Logf("afterWriteHook correctly called with path: %s", capturedPath)
	}
}

func TestMetadataWriter_DeleteFile(t *testing.T) {
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "delete_test.txt")
	if err := os.WriteFile(testFile, []byte("delete test"), 0644); err != nil {
		t.Fatal(err)
	}

	indexStore := newMockIndexStore()
	searchCache := &mockSearchCache{}
	logger := utils.NewLogger()

	writer := NewMetadataWriter(indexStore, searchCache, logger)

	// 先写入
	if err := writer.WriteFile(testFile); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	if indexStore.Get(testFile) == nil {
		t.Fatal("record should exist before delete")
	}

	// 再删除（软删除：写墓碑，记录仍在但标记 Deleted）
	if err := writer.DeleteFile(testFile); err != nil {
		t.Fatalf("DeleteFile failed: %v", err)
	}

	rec := indexStore.Get(testFile)
	if rec == nil {
		t.Error("record should still exist as tombstone after delete")
	}
	if rec != nil && !rec.IsDeleted() {
		t.Error("record should be marked deleted (tombstone) after delete")
	}

	t.Log("MetadataWriter.DeleteFile tested")
}

func TestMetadataWriter_WriteFile_FileNotExist(t *testing.T) {
	indexStore := newMockIndexStore()
	searchCache := &mockSearchCache{}
	logger := utils.NewLogger()

	writer := NewMetadataWriter(indexStore, searchCache, logger)

	nonExistentPath := filepath.Join(t.TempDir(), "nonexistent.txt")
	err := writer.WriteFile(nonExistentPath)

	// 文件不存在时应删除索引（不报错）
	if err != nil {
		t.Logf("Expected graceful handling, got: %v", err)
	}

	t.Log("MetadataWriter.WriteFile with nonexistent file handled")
}

func TestMetadataWriter_SearchCacheInvalidated(t *testing.T) {
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "cache_test.txt")
	if err := os.WriteFile(testFile, []byte("cache test"), 0644); err != nil {
		t.Fatal(err)
	}

	indexStore := newMockIndexStore()
	searchCache := &mockSearchCache{}
	logger := utils.NewLogger()

	writer := NewMetadataWriter(indexStore, searchCache, logger)

	if err := writer.WriteFile(testFile); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	if !searchCache.invalidated {
		t.Error("SearchCache.InvalidateFileCount should have been called after WriteFile")
	}

	// 测试 DeleteFile 也会触发缓存失效
	searchCache.invalidated = false

	if err := writer.DeleteFile(testFile); err != nil {
		t.Fatalf("DeleteFile failed: %v", err)
	}

	if !searchCache.invalidated {
		t.Error("SearchCache.InvalidateFileCount should have been called after DeleteFile")
	}

	t.Log("SearchCache invalidation verified")
}

func TestMetadataWriter_AfterDeleteHook_Called(t *testing.T) {
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "delete_hook_test.txt")
	if err := os.WriteFile(testFile, []byte("delete hook test"), 0644); err != nil {
		t.Fatal(err)
	}

	indexStore := newMockIndexStore()
	searchCache := &mockSearchCache{}
	logger := utils.NewLogger()

	writer := NewMetadataWriter(indexStore, searchCache, logger)
	var capturedPath string
	writer.SetAfterDeleteHook(func(path string) error {
		capturedPath = path
		return nil
	})

	if err := writer.WriteFile(testFile); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	if err := writer.DeleteFile(testFile); err != nil {
		t.Fatalf("DeleteFile failed: %v", err)
	}

	if capturedPath != testFile {
		t.Errorf("afterDeleteHook not called or wrong path: got %q, want %q", capturedPath, testFile)
	}
}

func TestMetadataWriter_CacheInvalidateHook_Called(t *testing.T) {
	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "cache_invalidate_test.txt")
	if err := os.WriteFile(testFile, []byte("cache invalidate test"), 0644); err != nil {
		t.Fatal(err)
	}

	indexStore := newMockIndexStore()
	searchCache := &mockSearchCache{}
	logger := utils.NewLogger()

	writer := NewMetadataWriter(indexStore, searchCache, logger)

	var invalidatedWrites, invalidatedDeletes []string
	writer.SetCacheInvalidateHook(func(path string) {
		invalidatedWrites = append(invalidatedWrites, path)
	})

	if err := writer.WriteFile(testFile); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	if len(invalidatedWrites) != 1 || invalidatedWrites[0] != testFile {
		t.Errorf("cache invalidate hook should fire on write with path %q, got %v", testFile, invalidatedWrites)
	}

	// 删除路径也触发缓存失效回调
	writer.SetCacheInvalidateHook(func(path string) {
		invalidatedDeletes = append(invalidatedDeletes, path)
	})
	if err := writer.DeleteFile(testFile); err != nil {
		t.Fatalf("DeleteFile failed: %v", err)
	}
	if len(invalidatedDeletes) != 1 || invalidatedDeletes[0] != testFile {
		t.Errorf("cache invalidate hook should fire on delete with path %q, got %v", testFile, invalidatedDeletes)
	}
}
