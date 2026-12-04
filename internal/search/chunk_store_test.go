package search

import (
	"path/filepath"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// newTestFTSIndex 创建临时目录下的 FTSIndex（含 files_fts 与切片正文库）。
func newTestFTSIndex(t *testing.T) *FTSIndex {
	t.Helper()
	idx, err := NewFTSIndex(filepath.Join(t.TempDir(), "fts_index.db"))
	if err != nil {
		t.Fatalf("NewFTSIndex() error = %v", err)
	}
	t.Cleanup(func() {
		if err := idx.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})
	return idx
}

func TestUpsertChunks_Then_GetChunks(t *testing.T) {
	idx := newTestFTSIndex(t)

	n, err := idx.UpsertChunks("file-1", []model.ChunkRecord{
		{ChunkIndex: 0, Text: "第一章 荒野少年", PageNum: 1, Source: "text"},
		{ChunkIndex: 1, Text: "第二章 城市之光", PageNum: 2, TSStartMs: 1000, TSEndMs: 2000},
	})
	if err != nil {
		t.Fatalf("UpsertChunks() error = %v", err)
	}
	if n != 2 {
		t.Fatalf("UpsertChunks() written = %d, want 2", n)
	}

	got, err := idx.GetChunks("file-1", []int{1, 0})
	if err != nil {
		t.Fatalf("GetChunks() error = %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("GetChunks() len = %d, want 2", len(got))
	}
	// 按 chunk_index 升序返回，与入参顺序无关
	if got[0].ChunkIndex != 0 || got[1].ChunkIndex != 1 {
		t.Fatalf("GetChunks() order = [%d,%d], want [0,1]", got[0].ChunkIndex, got[1].ChunkIndex)
	}
	if got[0].FileID != "file-1" || got[0].Text != "第一章 荒野少年" || got[0].PageNum != 1 {
		t.Fatalf("GetChunks()[0] = %+v, want file-1/第一章 荒野少年/page 1", got[0])
	}
	if got[0].Source != "text" {
		t.Fatalf("GetChunks()[0].Source = %q, want text", got[0].Source)
	}
	if got[0].UpdatedAt == 0 {
		t.Fatal("GetChunks()[0].UpdatedAt = 0, want non-zero")
	}
	if got[1].TSStartMs != 1000 || got[1].TSEndMs != 2000 {
		t.Fatalf("GetChunks()[1] ts = [%d,%d], want [1000,2000]", got[1].TSStartMs, got[1].TSEndMs)
	}
}

func TestUpsertChunks_EmptyFileID_Rejected(t *testing.T) {
	idx := newTestFTSIndex(t)

	if _, err := idx.UpsertChunks("  ", []model.ChunkRecord{{ChunkIndex: 0, Text: "x"}}); err != ErrEmptyChunkFileID {
		t.Fatalf("UpsertChunks(empty) error = %v, want ErrEmptyChunkFileID", err)
	}
	if err := idx.DeleteChunksByFile(""); err != ErrEmptyChunkFileID {
		t.Fatalf("DeleteChunksByFile(empty) error = %v, want ErrEmptyChunkFileID", err)
	}
}

func TestUpsertChunks_EmptyBatch_Noop(t *testing.T) {
	idx := newTestFTSIndex(t)

	n, err := idx.UpsertChunks("file-1", nil)
	if err != nil {
		t.Fatalf("UpsertChunks(nil) error = %v", err)
	}
	if n != 0 {
		t.Fatalf("UpsertChunks(nil) written = %d, want 0", n)
	}

	got, err := idx.GetChunks("file-1", nil)
	if err != nil {
		t.Fatalf("GetChunks(nil indexes) error = %v", err)
	}
	if got != nil {
		t.Fatalf("GetChunks(nil indexes) = %+v, want nil", got)
	}
}

func TestUpsertChunks_SkipsNegativeIndex(t *testing.T) {
	idx := newTestFTSIndex(t)

	n, err := idx.UpsertChunks("file-1", []model.ChunkRecord{
		{ChunkIndex: -1, Text: "无效切片"},
		{ChunkIndex: 0, Text: "有效切片"},
	})
	if err != nil {
		t.Fatalf("UpsertChunks() error = %v", err)
	}
	if n != 1 {
		t.Fatalf("UpsertChunks() written = %d, want 1", n)
	}

	got, err := idx.GetChunks("file-1", []int{-1, 0})
	if err != nil {
		t.Fatalf("GetChunks() error = %v", err)
	}
	if len(got) != 1 || got[0].ChunkIndex != 0 {
		t.Fatalf("GetChunks() = %+v, want only chunk 0", got)
	}
}

func TestUpsertChunks_Overwrite_KeepsFTSInSync(t *testing.T) {
	idx := newTestFTSIndex(t)

	if _, err := idx.UpsertChunks("file-1", []model.ChunkRecord{
		{ChunkIndex: 0, Text: "alpha legacy content"},
	}); err != nil {
		t.Fatalf("first UpsertChunks() error = %v", err)
	}
	if hits := mustSearchChunks(t, idx, "alpha", 10); len(hits) != 1 {
		t.Fatalf("SearchChunks(alpha) len = %d, want 1", len(hits))
	}

	// 覆盖同一 (file_id, chunk_index)：FTS 中旧文本必须被清掉
	if _, err := idx.UpsertChunks("file-1", []model.ChunkRecord{
		{ChunkIndex: 0, Text: "beta current content"},
	}); err != nil {
		t.Fatalf("second UpsertChunks() error = %v", err)
	}
	if hits := mustSearchChunks(t, idx, "alpha", 10); len(hits) != 0 {
		t.Fatalf("SearchChunks(alpha) len = %d, want 0 (old text should be removed)", len(hits))
	}
	hits := mustSearchChunks(t, idx, "beta", 10)
	if len(hits) != 1 || hits[0].Text != "beta current content" {
		t.Fatalf("SearchChunks(beta) = %+v, want 1 hit with new text", hits)
	}
}

func TestSearchChunks_BM25RanksMoreMatchesFirst(t *testing.T) {
	idx := newTestFTSIndex(t)

	if _, err := idx.UpsertChunks("file-1", []model.ChunkRecord{
		{ChunkIndex: 0, Text: "sqlite backup strategy"},
		{ChunkIndex: 1, Text: "sqlite sqlite sqlite sqlite backup"},
	}); err != nil {
		t.Fatalf("UpsertChunks() error = %v", err)
	}

	hits := mustSearchChunks(t, idx, "sqlite", 10)
	if len(hits) != 2 {
		t.Fatalf("SearchChunks(sqlite) len = %d, want 2", len(hits))
	}
	if hits[0].ChunkIndex != 1 {
		t.Fatalf("SearchChunks(sqlite) first = chunk %d, want chunk 1 (more matches)", hits[0].ChunkIndex)
	}
	if hits[0].Score <= 0 {
		t.Fatalf("SearchChunks(sqlite) score = %f, want > 0", hits[0].Score)
	}
}

func TestSearchChunks_ChineseSegmentMatch(t *testing.T) {
	idx := newTestFTSIndex(t)

	// 正文是一整段连续中文：unicode61 会把它当单个 token，
	// 只有 text_seg（jieba 分词）才能让「荒野」这类句中词命中。
	if _, err := idx.UpsertChunks("file-1", []model.ChunkRecord{
		{ChunkIndex: 0, Text: "一名从荒野成长的少年走进了城市", PageNum: 1},
	}); err != nil {
		t.Fatalf("UpsertChunks() error = %v", err)
	}

	hits := mustSearchChunks(t, idx, "荒野", 10)
	if len(hits) != 1 {
		t.Fatalf("SearchChunks(荒野) len = %d, want 1", len(hits))
	}
	if hits[0].PageNum != 1 {
		t.Fatalf("SearchChunks(荒野) page = %d, want 1", hits[0].PageNum)
	}
}

func TestUpsertChunks_SplitsBatchesOver500(t *testing.T) {
	idx := newTestFTSIndex(t)

	const total = 520
	chunks := make([]model.ChunkRecord, total)
	for i := range chunks {
		chunks[i] = model.ChunkRecord{ChunkIndex: i, Text: "batch item"}
	}
	n, err := idx.UpsertChunks("big-file", chunks)
	if err != nil {
		t.Fatalf("UpsertChunks() error = %v", err)
	}
	if n != total {
		t.Fatalf("UpsertChunks() written = %d, want %d", n, total)
	}

	got, err := idx.GetChunks("big-file", []int{0, 499, 500, 519})
	if err != nil {
		t.Fatalf("GetChunks() error = %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("GetChunks() len = %d, want 4 (跨批边界)", len(got))
	}
}

func TestDeleteChunksByFile_RemovesRowsAndFTS(t *testing.T) {
	idx := newTestFTSIndex(t)

	if _, err := idx.UpsertChunks("file-a", []model.ChunkRecord{
		{ChunkIndex: 0, Text: "needle alpha"},
		{ChunkIndex: 1, Text: "needle beta"},
	}); err != nil {
		t.Fatalf("UpsertChunks(file-a) error = %v", err)
	}
	if _, err := idx.UpsertChunks("file-b", []model.ChunkRecord{
		{ChunkIndex: 0, Text: "needle gamma"},
	}); err != nil {
		t.Fatalf("UpsertChunks(file-b) error = %v", err)
	}

	if err := idx.DeleteChunksByFile("file-a"); err != nil {
		t.Fatalf("DeleteChunksByFile() error = %v", err)
	}

	got, err := idx.GetChunks("file-a", []int{0, 1})
	if err != nil {
		t.Fatalf("GetChunks(file-a) error = %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("GetChunks(file-a) len = %d, want 0", len(got))
	}

	hits := mustSearchChunks(t, idx, "needle", 10)
	if len(hits) != 1 || hits[0].FileID != "file-b" {
		t.Fatalf("SearchChunks(needle) = %+v, want only file-b", hits)
	}
}

// SearchChunksInFile 只返回指定文件的切片：同批其它文件不占用名额。
func TestSearchChunksInFile_ScopesToFile(t *testing.T) {
	idx := newTestFTSIndex(t)

	if _, err := idx.UpsertChunks("file-a", []model.ChunkRecord{
		{ChunkIndex: 0, Text: "needle alpha one"},
		{ChunkIndex: 1, Text: "needle alpha two"},
	}); err != nil {
		t.Fatalf("UpsertChunks(file-a) error = %v", err)
	}
	if _, err := idx.UpsertChunks("file-b", []model.ChunkRecord{
		{ChunkIndex: 0, Text: "needle needle needle needle"},
	}); err != nil {
		t.Fatalf("UpsertChunks(file-b) error = %v", err)
	}

	hits, err := idx.SearchChunksInFile("file-a", "needle", 10)
	if err != nil {
		t.Fatalf("SearchChunksInFile() error = %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("SearchChunksInFile(file-a) len = %d, want 2", len(hits))
	}
	for _, hit := range hits {
		if hit.FileID != "file-a" {
			t.Fatalf("SearchChunksInFile() hit = %+v, want file-a only", hit)
		}
	}

	if hits, err := idx.SearchChunksInFile("file-c", "needle", 10); err != nil || len(hits) != 0 {
		t.Fatalf("SearchChunksInFile(file-c) = (%+v, %v), want empty", hits, err)
	}
}

// mustSearchChunks 执行切片检索，失败直接终止测试。
func mustSearchChunks(t *testing.T, idx *FTSIndex, query string, limit int) []model.ChunkHit {
	t.Helper()
	hits, err := idx.SearchChunks(query, limit)
	if err != nil {
		t.Fatalf("SearchChunks(%q) error = %v", query, err)
	}
	return hits
}

// TestChunkCount_BackfillAudit 回灌对账口径：空库为 0，写入后与 (file_id, chunk_index)
// 去重后的总行数一致（覆盖「迁移清空 → 回灌前后」两个对账时点）。
func TestChunkCount_BackfillAudit(t *testing.T) {
	idx := newTestFTSIndex(t)

	count, err := idx.ChunkCount()
	if err != nil {
		t.Fatalf("ChunkCount() error = %v", err)
	}
	if count != 0 {
		t.Fatalf("ChunkCount() = %d, want 0 (empty store)", count)
	}

	if _, err := idx.UpsertChunks("file-a", []model.ChunkRecord{
		{ChunkIndex: 0, Text: "第一章"},
		{ChunkIndex: 1, Text: "第二章"},
	}); err != nil {
		t.Fatalf("UpsertChunks(file-a) error = %v", err)
	}
	// 同键覆盖（幂等回灌）：总数不应增长
	if _, err := idx.UpsertChunks("file-a", []model.ChunkRecord{
		{ChunkIndex: 0, Text: "第一章（回灌覆盖）"},
	}); err != nil {
		t.Fatalf("UpsertChunks(file-a overwrite) error = %v", err)
	}
	if _, err := idx.UpsertChunks("file-b", []model.ChunkRecord{
		{ChunkIndex: 0, Text: "另一文件切片"},
	}); err != nil {
		t.Fatalf("UpsertChunks(file-b) error = %v", err)
	}

	count, err = idx.ChunkCount()
	if err != nil {
		t.Fatalf("ChunkCount() error = %v", err)
	}
	if count != 3 {
		t.Fatalf("ChunkCount() = %d, want 3 (2 unique file-a + 1 file-b)", count)
	}
}
