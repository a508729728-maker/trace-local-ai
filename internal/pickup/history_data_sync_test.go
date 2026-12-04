package pickup

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/data"
)

// TestHistoryOutboxTextVsMedia 文本类进正文列，图片/文件只传 meta 摘要。
func TestHistoryOutboxTextVsMedia(t *testing.T) {
	hs, err := OpenHistory(t.TempDir())
	if err != nil {
		t.Fatalf("OpenHistory() error = %v", err)
	}
	defer hs.Close()

	textID, err := hs.Add("text", "这是一条需要恢复的文本历史", nil)
	if err != nil {
		t.Fatalf("Add(text) error = %v", err)
	}
	imgID, err := hs.Add("image", "C:\\images\\clip-a.png", map[string]string{"name": "clip-a.png", "hash": "h1"})
	if err != nil {
		t.Fatalf("Add(image) error = %v", err)
	}

	entries, err := hs.PendingOutbox()
	if err != nil {
		t.Fatalf("PendingOutbox() error = %v", err)
	}
	records, overflow := hs.buildPushRecords(entries)
	if len(overflow) != 0 {
		t.Fatalf("overflow = %v, want none", overflow)
	}
	byID := map[string]data.Record{}
	for _, rec := range records {
		byID[rec.LocalID] = rec
	}

	textSyncID := historySyncIDOf(t, hs, textID)
	text := byID[textSyncID]
	if text.Content != "这是一条需要恢复的文本历史" || text.Body == "" {
		t.Fatalf("text record content/body = %q/%q, want full content and excerpt", text.Content, text.Body)
	}
	imgSyncID := historySyncIDOf(t, hs, imgID)
	img := byID[imgSyncID]
	if img.Content != "" || img.Body != "" {
		t.Fatalf("image record content/body = %q/%q, want empty (media only meta)", img.Content, img.Body)
	}
	var meta map[string]string
	if err := json.Unmarshal(img.Meta, &meta); err != nil {
		t.Fatalf("image meta unmarshal: %v", err)
	}
	if meta["kind"] != "image" || meta["path"] != "C:\\images\\clip-a.png" || meta["name"] != "clip-a.png" {
		t.Fatalf("image meta = %+v, want kind/path/name", meta)
	}
}

// TestHistoryOutboxDedup 重复内容只保留一行；多次登记只推送最新一次。
func TestHistoryOutboxDedup(t *testing.T) {
	hs, err := OpenHistory(t.TempDir())
	if err != nil {
		t.Fatalf("OpenHistory() error = %v", err)
	}
	defer hs.Close()

	id1, _ := hs.Add("text", "重复内容", nil)
	time.Sleep(2 * time.Millisecond)
	id2, _ := hs.Add("text", "重复内容", nil)
	if id1 != id2 {
		t.Fatalf("duplicate text ids = %d/%d, want same row", id1, id2)
	}
	items, err := hs.List("text", "", 10)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("List() len = %d, want 1 (dedup)", len(items))
	}

	entries, _ := hs.PendingOutbox()
	selected := historySelectLatest(entries)
	if len(selected) != 1 {
		t.Fatalf("selected = %d, want 1 latest entry", len(selected))
	}
	records, _ := hs.buildPushRecords(selected)
	if len(records) != 1 || records[0].LocalID != historySyncIDOf(t, hs, id1) {
		t.Fatalf("records = %+v, want single latest row", records)
	}
}

// TestHistoryApplyRemote 远端文本可回填（重装恢复），软删可移除本地行，游标持久化。
func TestHistoryApplyRemote(t *testing.T) {
	hs, err := OpenHistory(t.TempDir())
	if err != nil {
		t.Fatalf("OpenHistory() error = %v", err)
	}
	defer hs.Close()

	meta, _ := json.Marshal(map[string]string{"kind": "text", "pinned": "1"})
	records := []data.PullRecord{
		{
			LocalID: "1001", Title: "远端标题", Body: "远端正文", Content: "来自主库的文本",
			Meta: meta, Rev: 3, CreatedAt: "2026-01-02T03:04:05+08:00",
		},
		{
			LocalID: "1002", Deleted: true, Rev: 2,
			CreatedAt: "2026-01-02T03:04:05+08:00",
		},
	}
	applied, removed, err := hs.ApplyRemote(records, "cursor-1")
	if err != nil {
		t.Fatalf("ApplyRemote() error = %v", err)
	}
	if applied != 1 || removed != 1 {
		t.Fatalf("applied/removed = %d/%d, want 1/1", applied, removed)
	}
	if got := hs.PullCursor(); got != "cursor-1" {
		t.Fatalf("PullCursor() = %q, want cursor-1", got)
	}

	items, err := hs.List("text", "", 10)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(items) != 1 || items[0].Content != "来自主库的文本" || !items[0].Pinned {
		t.Fatalf("restored items = %+v, want content/pinned", items)
	}
	if meta := items[0].Meta; meta["kind"] != "" || meta["pinned"] != "" || meta["path"] != "" {
		t.Fatalf("local meta should not keep sync markers: %+v", meta)
	}

	// 重装后本地自增 id 会从 1 开始；sync_id 必须继续沿用远端标识，不能撞车覆盖。
	id, err := hs.Add("text", "重装后新增", nil)
	if err != nil {
		t.Fatalf("Add() after restore error = %v", err)
	}
	if got := historySyncIDOf(t, hs, id); got == "" || got == "1001" {
		t.Fatalf("new local sync_id = %q, want independent stable id", got)
	}
}

// historySyncIDOf 读取本地行的稳定同步标识（不依赖自增 id）。
func historySyncIDOf(t *testing.T, hs *HistoryStore, id int64) string {
	t.Helper()
	var syncID string
	if err := hs.db.QueryRow(`SELECT sync_id FROM history WHERE id=?`, id).Scan(&syncID); err != nil {
		t.Fatalf("read sync_id(id=%d): %v", id, err)
	}
	return syncID
}
