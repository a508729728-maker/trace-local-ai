package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/database"
	"github.com/a508729728-maker/trace-local-ai/internal/file_source"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/repository"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// TestWatcherService_CleanupInvalidIndexes 校验存量垃圾清理：
// 命中内置黑名单（WXWork 目录段 / -journal 后缀）与用户自定义规则的记录被墓碑清理，
// 正常文件不受影响；向量删除钩子随 DeleteFile 一并触发。
func TestWatcherService_CleanupInvalidIndexes(t *testing.T) {
	db, err := database.NewDB(filepath.Join(t.TempDir(), "hechugui-test-db"))
	if err != nil {
		t.Fatalf("NewDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	idx := repository.NewIndexRepo(db)
	logger := utils.NewLogger()
	writer := file_source.NewMetadataWriter(idx, nil, logger)

	var vectorDeleted []string
	writer.SetAfterDeleteHook(func(path string) error {
		vectorDeleted = append(vectorDeleted, path)
		return nil
	})

	seed := []*model.FileIndexRecord{
		{Path: `D:\工作资料\产品需求.md`},
		{Path: `D:\WXWork\Profiles\7164CE9B\Fuli`},                // 内置黑名单：目录段 wxwork
		{Path: `D:\WXWork\qtCef\WebStorage\QuotaManager-journal`}, // 内置黑名单：-journal
		{Path: `D:\我的游戏库\game.sav`},                               // 仅被自定义规则命中
		{Path: `D:\notes\meeting.md`},
	}
	for _, rec := range seed {
		rec.Drive = utils.GetDriveLetter(rec.Path) // 主键由 drive+path 组成，必须一致
		if err := idx.Set(rec); err != nil {
			t.Fatalf("seed %s: %v", rec.Path, err)
		}
	}

	ws := &WatcherService{
		indexRepo:      idx,
		metadataWriter: writer,
		pathFilter:     file_source.NewPathFilter([]string{`D:\我的游戏库\*`}),
		logger:         logger,
	}

	result := ws.CleanupInvalidIndexes()
	if result["scanned"] != len(seed) {
		t.Errorf("scanned = %d, want %d", result["scanned"], len(seed))
	}
	if result["cleaned"] != 3 {
		t.Errorf("cleaned = %d, want 3", result["cleaned"])
	}
	if result["failed"] != 0 {
		t.Errorf("failed = %d, want 0", result["failed"])
	}

	// 正常文件未被清理
	if rec, _ := idx.Get(`D:\工作资料\产品需求.md`); rec == nil || rec.IsDeleted() {
		t.Error("normal record should survive cleanup")
	}
	// 垃圾记录已置墓碑（软删除，向量删除钩子已触发）
	for _, p := range []string{`D:\WXWork\Profiles\7164CE9B\Fuli`, `D:\WXWork\qtCef\WebStorage\QuotaManager-journal`, `D:\我的游戏库\game.sav`} {
		rec, err := idx.Get(p)
		if err != nil || rec == nil || !rec.IsDeleted() {
			t.Errorf("%s should be tombstoned after cleanup", p)
		}
	}
	if len(vectorDeleted) != 3 {
		t.Errorf("vector delete hook called %d times, want 3", len(vectorDeleted))
	}

	// 幂等：重复清理无新增副作用
	result2 := ws.CleanupInvalidIndexes()
	if result2["cleaned"] != 0 || result2["scanned"] != 2 {
		t.Errorf("second pass: scanned=%d cleaned=%d, want 2/0 (tombstones skipped)", result2["scanned"], result2["cleaned"])
	}
}

// TestWatcherService_CleanupKeepsRealDocumentInCacheDir 命中缓存目录黑名单但内容是
// 真实办公文档（如企业微信 Cache\File 下用户保存的 PDF）必须保留；内容伪装的才清。
func TestWatcherService_CleanupKeepsRealDocumentInCacheDir(t *testing.T) {
	db, err := database.NewDB(filepath.Join(t.TempDir(), "hechugui-test-db"))
	if err != nil {
		t.Fatalf("NewDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	idx := repository.NewIndexRepo(db)
	logger := utils.NewLogger()
	writer := file_source.NewMetadataWriter(idx, nil, logger)

	// 目录段必须是 wxwork 才会命中内置黑名单；测试目录放在包目录下（AppData 会被结构规则排除）
	root, err := os.MkdirTemp(".", "cleanup-cache-test-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	cacheDir := filepath.Join(root, "wxwork", "Cache", "File")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	realPDF := filepath.Join(cacheDir, "合同.pdf")
	if err := os.WriteFile(realPDF, []byte("%PDF-1.7\n1 0 obj\n"), 0o644); err != nil {
		t.Fatalf("write real pdf: %v", err)
	}
	fakePDF := filepath.Join(cacheDir, "cache.pdf")
	if err := os.WriteFile(fakePDF, []byte{0x00, 0x01, 0x9F, 0x8B}, 0o644); err != nil {
		t.Fatalf("write fake pdf: %v", err)
	}

	for _, p := range []string{realPDF, fakePDF} {
		rec := &model.FileIndexRecord{Path: p}
		rec.Drive = utils.GetDriveLetter(p)
		if err := idx.Set(rec); err != nil {
			t.Fatalf("seed %s: %v", p, err)
		}
	}

	ws := &WatcherService{
		indexRepo:      idx,
		metadataWriter: writer,
		pathFilter:     file_source.NewPathFilter(nil),
		logger:         logger,
	}
	result := ws.CleanupInvalidIndexes()
	if result["scanned"] != 2 || result["cleaned"] != 1 || result["failed"] != 0 {
		t.Fatalf("cleanup result = %v, want scanned=2 cleaned=1 failed=0", result)
	}

	if rec, _ := idx.Get(realPDF); rec == nil || rec.IsDeleted() {
		t.Error("real PDF inside cache dir must survive cleanup")
	}
	if rec, _ := idx.Get(fakePDF); rec == nil || !rec.IsDeleted() {
		t.Error("fake PDF inside cache dir should be tombstoned")
	}
}
