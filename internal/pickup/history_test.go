package pickup

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// openTestHistory 打开临时历史库（每个用例独立 TempDir，互不污染）
func openTestHistory(t *testing.T) *HistoryStore {
	t.Helper()
	hs, err := OpenHistory(t.TempDir())
	if err != nil {
		t.Fatalf("OpenHistory() error = %v", err)
	}
	t.Cleanup(func() { _ = hs.Close() })
	return hs
}

// TestHistoryFindImageByHash 图片按内容 hash 判重：
// 同 hash 再次复制（跨会话/一键复制自录）应命中已有条目并刷新时间，不产生重复记录
func TestHistoryFindImageByHash(t *testing.T) {
	hs := openTestHistory(t)

	meta := map[string]string{"type": "image", "name": "clip-a.png", "hash": "abc123"}
	id1, err := hs.Add("image", "C:\\images\\clip-a.png", meta)
	if err != nil {
		t.Fatalf("Add(image) error = %v", err)
	}

	// 命中：返回同一 id，不新增
	id2, found := hs.FindImageByHash("abc123")
	if !found {
		t.Fatal("FindImageByHash(abc123) not found, want hit")
	}
	if id2 != id1 {
		t.Errorf("FindImageByHash id = %d, want existing %d", id2, id1)
	}
	images, _ := hs.List("image", "", 0)
	if len(images) != 1 {
		t.Fatalf("after hit, List(image) len = %d, want 1 (no duplicate)", len(images))
	}

	// 未命中：不同 hash 返回 false
	if _, found := hs.FindImageByHash("different"); found {
		t.Error("FindImageByHash(different) found, want miss")
	}
	// 空 hash 防御
	if _, found := hs.FindImageByHash(""); found {
		t.Error("FindImageByHash(empty) found, want miss")
	}

	// 其他 kind 的 meta 含相同 hash 不应误命中（限定 kind='image'）
	_, err = hs.Add("file", "C:\\f.bin", map[string]string{"hash": "abc123"})
	if err != nil {
		t.Fatalf("Add(file) error = %v", err)
	}
	if id, found := hs.FindImageByHash("abc123"); !found || id != id1 {
		t.Errorf("hash match should only hit image kind: got id=%d found=%v", id, found)
	}
}

// TestHistoryAddAndList 基础写入/查询：kind 过滤 + pinned 优先 + id 倒序
func TestHistoryAddAndList(t *testing.T) {
	hs := openTestHistory(t)

	if _, err := hs.Add("text", "第一条", nil); err != nil {
		t.Fatalf("Add(text) error = %v", err)
	}
	if _, err := hs.Add("text", "第二条", nil); err != nil {
		t.Fatalf("Add(text) error = %v", err)
	}
	if _, err := hs.Add("color", "#ff0000", map[string]string{"type": "color"}); err != nil {
		t.Fatalf("Add(color) error = %v", err)
	}

	// kind 过滤
	texts, err := hs.List("text", "", 0)
	if err != nil {
		t.Fatalf("List(text) error = %v", err)
	}
	if len(texts) != 2 {
		t.Fatalf("List(text) len = %d, want 2", len(texts))
	}
	if texts[0].Content != "第二条" {
		t.Errorf("newest first: got %q, want %q", texts[0].Content, "第二条")
	}

	// 全量
	all, err := hs.List("", "", 0)
	if err != nil {
		t.Fatalf("List(all) error = %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("List(all) len = %d, want 3", len(all))
	}

	// 默认 limit（0 → 200）不截断少量数据
	if len(texts[0].Meta) != 0 {
		// text 无 meta，允许空 map
		_ = texts[0].Meta
	}
}

// TestHistoryTextDedup 剪贴板文本去重：同文本刷新时间并返回原 id，不产生重复条目
func TestHistoryTextDedup(t *testing.T) {
	hs := openTestHistory(t)

	id1, err := hs.Add("text", "重复内容", nil)
	if err != nil {
		t.Fatalf("Add #1 error = %v", err)
	}
	id2, err := hs.Add("text", "重复内容", nil)
	if err != nil {
		t.Fatalf("Add #2 error = %v", err)
	}
	if id1 != id2 {
		t.Errorf("dedup: id1 = %d, id2 = %d, want equal", id1, id2)
	}
	items, _ := hs.List("text", "", 0)
	if len(items) != 1 {
		t.Fatalf("after dedup len = %d, want 1", len(items))
	}

	// 非 text 类型不去重（图片路径可能同名不同批）
	c1, _ := hs.Add("image", "clip-a.png", nil)
	c2, _ := hs.Add("image", "clip-a.png", nil)
	if c1 == c2 {
		t.Errorf("non-text kinds should not dedup: %d == %d", c1, c2)
	}
}

// TestHistoryPin 置顶排序：pinned 条目排在最前
func TestHistoryPin(t *testing.T) {
	hs := openTestHistory(t)

	id1, _ := hs.Add("text", "旧条目", nil)
	id2, _ := hs.Add("text", "新条目", nil)

	if err := hs.Pin(id1, true); err != nil {
		t.Fatalf("Pin error = %v", err)
	}
	items, _ := hs.List("text", "", 0)
	if len(items) != 2 || items[0].ID != id1 || !items[0].Pinned {
		t.Errorf("pinned item should rank first, got %+v", items)
	}
	if items[1].ID != id2 || items[1].Pinned {
		t.Errorf("unpinned item should rank second, got %+v", items[1])
	}

	// 取消置顶恢复 id 倒序
	if err := hs.Pin(id1, false); err != nil {
		t.Fatalf("Unpin error = %v", err)
	}
	items, _ = hs.List("text", "", 0)
	if items[0].ID != id2 {
		t.Errorf("after unpin newest should rank first, got id %d", items[0].ID)
	}
}

// TestHistoryDeleteAndClear 删除单条与按 kind 清空
func TestHistoryDeleteAndClear(t *testing.T) {
	hs := openTestHistory(t)

	idText, _ := hs.Add("text", "文本", nil)
	_, _ = hs.Add("color", "#00ff00", nil)

	if err := hs.Delete(idText); err != nil {
		t.Fatalf("Delete error = %v", err)
	}
	texts, _ := hs.List("text", "", 0)
	if len(texts) != 0 {
		t.Errorf("after delete len = %d, want 0", len(texts))
	}

	// 按 kind 清空不影响其他类型
	if err := hs.Clear("color"); err != nil {
		t.Fatalf("Clear(color) error = %v", err)
	}
	colors, _ := hs.List("color", "", 0)
	if len(colors) != 0 {
		t.Errorf("after Clear(color) len = %d, want 0", len(colors))
	}

	// 全量清空
	idText2, _ := hs.Add("text", "文本2", nil)
	idColor2, _ := hs.Add("color", "#0000ff", nil)
	if idText2 == 0 || idColor2 == 0 {
		t.Fatal("setup: add failed")
	}
	if err := hs.Clear(""); err != nil {
		t.Fatalf("Clear(all) error = %v", err)
	}
	all, _ := hs.List("", "", 0)
	if len(all) != 0 {
		t.Errorf("after Clear(all) len = %d, want 0", len(all))
	}
}

// TestHistoryKeywordFilter 关键词过滤：命中 content 或 meta
func TestHistoryKeywordFilter(t *testing.T) {
	hs := openTestHistory(t)

	hs.Add("text", "今天天气不错", nil)
	hs.Add("image", "clip-2026.png", map[string]string{"type": "image", "name": "clip-2026.png"})
	hs.Add("color", "#abcdef", map[string]string{"type": "color", "name": "#abcdef"})

	// content 命中
	items, err := hs.List("", "天气", 0)
	if err != nil {
		t.Fatalf("List(keyword) error = %v", err)
	}
	if len(items) != 1 || items[0].Content != "今天天气不错" {
		t.Errorf("content keyword: got %+v", items)
	}

	// meta 命中
	items, _ = hs.List("image", "2026", 0)
	if len(items) != 1 || items[0].Kind != "image" {
		t.Errorf("meta keyword: got %+v", items)
	}

	// 无命中
	items, _ = hs.List("", "不存在的关键词xyz", 0)
	if len(items) != 0 {
		t.Errorf("no-match keyword: got %+v", items)
	}
}

// TestHistoryPrune 裁剪：超过 500 条时只保留最近 500 条（防无界膨胀）
func TestHistoryPrune(t *testing.T) {
	hs := openTestHistory(t)
	hs.SetMaxKeep(500) // 显式指定上限，避免断言依赖产品默认档位（默认 50）

	for i := 0; i < 505; i++ {
		if _, err := hs.Add("text", fmt.Sprintf("内容-%04d", i), nil); err != nil {
			t.Fatalf("Add #%d error = %v", i, err)
		}
	}
	items, err := hs.List("text", "", 1000)
	if err != nil {
		t.Fatalf("List error = %v", err)
	}
	if len(items) != 500 {
		t.Fatalf("after prune len = %d, want 500", len(items))
	}
	// 最早的 5 条被裁掉
	for _, it := range items {
		if it.Content == "内容-0000" || it.Content == "内容-0004" {
			t.Errorf("oldest records should be pruned, found %q", it.Content)
		}
	}
}

// TestHistoryRecentUseOrder 重新复制旧内容后应置顶：
// 文本去重命中只刷新 created_at、不改 id，列表必须按时间而非 id 排序，
// 否则用户会误以为「刚复制的内容没被记录」。
func TestHistoryRecentUseOrder(t *testing.T) {
	hs := openTestHistory(t)

	idOld, err := hs.Add("text", "旧内容A", nil)
	if err != nil {
		t.Fatalf("Add(A) error = %v", err)
	}
	if _, err := hs.Add("text", "新内容B", nil); err != nil {
		t.Fatalf("Add(B) error = %v", err)
	}

	// 再次复制 A：去重命中返回原 id，但 created_at 刷新为最新
	again, err := hs.Add("text", "旧内容A", nil)
	if err != nil {
		t.Fatalf("Add(A again) error = %v", err)
	}
	if again != idOld {
		t.Errorf("dedup id = %d, want existing %d", again, idOld)
	}

	items, err := hs.List("text", "", 0)
	if err != nil {
		t.Fatalf("List error = %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("len = %d, want 2 (dedup should not add)", len(items))
	}
	if items[0].Content != "旧内容A" {
		t.Errorf("recently copied item should rank first, got %q", items[0].Content)
	}
}

// TestHistoryPruneKeepsRecentlyUsed 裁剪按「最后使用时间」而非 id：
// 频繁复用的老条目不应因为 id 小而被优先裁掉。
func TestHistoryPruneKeepsRecentlyUsed(t *testing.T) {
	hs := openTestHistory(t)
	hs.SetMaxKeep(3)

	if _, err := hs.Add("text", "常用老条目", nil); err != nil {
		t.Fatalf("Add(keep) error = %v", err)
	}
	if _, err := hs.Add("text", "临时1", nil); err != nil {
		t.Fatalf("Add(1) error = %v", err)
	}
	if _, err := hs.Add("text", "临时2", nil); err != nil {
		t.Fatalf("Add(2) error = %v", err)
	}
	// 重新复制老条目 → 时间刷新为最新
	if _, err := hs.Add("text", "常用老条目", nil); err != nil {
		t.Fatalf("touch keep error = %v", err)
	}
	// 新增一条触发裁剪：应淘汰时间最早、且未被复用的「临时1」
	if _, err := hs.Add("text", "新条目", nil); err != nil {
		t.Fatalf("Add(new) error = %v", err)
	}

	items, err := hs.List("text", "", 100)
	if err != nil {
		t.Fatalf("List error = %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("after prune len = %d, want 3", len(items))
	}
	for _, it := range items {
		if it.Content == "临时1" {
			t.Error("least recently used entry should be pruned")
		}
	}
	if items[0].Content != "新条目" {
		t.Errorf("newest should rank first, got %q", items[0].Content)
	}
	found := false
	for _, it := range items {
		if it.Content == "常用老条目" {
			found = true
		}
	}
	if !found {
		t.Error("recently reused old entry should be retained")
	}
}

// TestHistoryListLimitClamp limit 钳制：<=0 或 >1000 时回落 200
func TestHistoryListLimitClamp(t *testing.T) {
	hs := openTestHistory(t)
	hs.SetMaxKeep(500) // 保留上限调高，避免默认档位（50）先裁掉条目干扰 limit 断言

	for i := 0; i < 250; i++ {
		hs.Add("text", fmt.Sprintf("条目-%03d", i), nil)
	}
	items, _ := hs.List("text", "", 0)
	if len(items) != 200 {
		t.Errorf("limit 0 → 200: got %d", len(items))
	}
	items, _ = hs.List("text", "", 5000)
	if len(items) != 200 {
		t.Errorf("limit 5000 → 200: got %d", len(items))
	}
}

// TestHistoryPath 数据库文件落在 cache 目录
func TestHistoryPath(t *testing.T) {
	dir := t.TempDir()
	hs, err := OpenHistory(dir)
	if err != nil {
		t.Fatalf("OpenHistory() error = %v", err)
	}
	defer hs.Close()
	if hs.Path() == "" {
		t.Error("Path() should not be empty")
	}
}

// TestOpenHistoryMigratesLegacySchema 旧库（缺 sync_id/rev/server_rev 列）必须能平滑升级。
// 回归：init 里若在建表后立刻建 sync_id 唯一索引，旧库会报 "no such column: sync_id"，
// 导致 OpenHistory 直接失败、历史库永久降级（现象：剪贴板监听正常但历史一条都不落库）。
func TestOpenHistoryMigratesLegacySchema(t *testing.T) {
	dir := t.TempDir()
	legacy, err := sql.Open("sqlite", filepath.Join(dir, "history.db"))
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	if _, err := legacy.Exec(`CREATE TABLE history (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		kind TEXT NOT NULL,
		content TEXT NOT NULL,
		meta TEXT NOT NULL DEFAULT '{}',
		pinned INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL
	);
	INSERT INTO history(kind, content, created_at) VALUES('text', '旧条目', '2026-11-01T10:00:00Z');`); err != nil {
		legacy.Close()
		t.Fatalf("create legacy schema: %v", err)
	}
	legacy.Close()

	hs, err := OpenHistory(dir)
	if err != nil {
		t.Fatalf("OpenHistory on legacy db error = %v", err)
	}
	defer hs.Close()

	// 旧数据保留 + 新增列可写入
	items, err := hs.List("text", "", 10)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(items) != 1 || items[0].Content != "旧条目" {
		t.Fatalf("legacy row lost: %+v", items)
	}
	if _, err := hs.Add("text", "新条目", nil); err != nil {
		t.Fatalf("Add() after migration error = %v", err)
	}

	// 补齐的列与唯一索引均需存在（同步能力依赖 sync_id）
	cols := map[string]bool{}
	rows, err := hs.db.Query(`SELECT name FROM pragma_table_info('history')`)
	if err != nil {
		t.Fatalf("pragma_table_info: %v", err)
	}
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil {
			cols[n] = true
		}
	}
	rows.Close()
	for _, c := range []string{"sync_id", "rev", "server_rev"} {
		if !cols[c] {
			t.Errorf("column %q not migrated", c)
		}
	}
	var idxCount int
	if err := hs.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master
		WHERE type='index' AND name='idx_history_sync_id'`).Scan(&idxCount); err != nil {
		t.Fatalf("check index: %v", err)
	}
	if idxCount != 1 {
		t.Error("idx_history_sync_id not created after migration")
	}
}

// makeTestImage 在 imagesDir 下写一个占位 PNG 并返回路径
func makeTestImage(t *testing.T, hs *HistoryStore, name string) string {
	t.Helper()
	if err := os.MkdirAll(hs.imagesDir, 0755); err != nil {
		t.Fatalf("mkdir images: %v", err)
	}
	p := filepath.Join(hs.imagesDir, name)
	if err := os.WriteFile(p, []byte("png"), 0644); err != nil {
		t.Fatalf("write image: %v", err)
	}
	return p
}

// TestHistoryDeleteRemovesImageFile 主数据老化（§2.7）：删图片条目同步删 PNG，不留孤儿
func TestHistoryDeleteRemovesImageFile(t *testing.T) {
	hs := openTestHistory(t)
	img := makeTestImage(t, hs, "clip-del.png")
	txt := makeTestImage(t, hs, "clip-keep.png")

	imgID, err := hs.Add("image", img, map[string]string{"type": "image"})
	if err != nil {
		t.Fatalf("Add(image) error = %v", err)
	}
	if _, err := hs.Add("image", txt, map[string]string{"type": "image"}); err != nil {
		t.Fatalf("Add(image) error = %v", err)
	}

	if err := hs.Delete(imgID); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if _, err := os.Stat(img); !os.IsNotExist(err) {
		t.Errorf("deleted image entry should remove %s, stat err = %v", img, err)
	}
	if _, err := os.Stat(txt); err != nil {
		t.Errorf("other image file should stay, stat err = %v", err)
	}
}

// TestHistoryClearKeepsFilesForOtherKinds 只清 text 时不能误删图片文件
func TestHistoryClearKeepsFilesForOtherKinds(t *testing.T) {
	hs := openTestHistory(t)
	img := makeTestImage(t, hs, "clip-clear.png")
	if _, err := hs.Add("image", img, nil); err != nil {
		t.Fatalf("Add(image) error = %v", err)
	}
	if _, err := hs.Add("text", "hello", nil); err != nil {
		t.Fatalf("Add(text) error = %v", err)
	}

	if err := hs.Clear("text"); err != nil {
		t.Fatalf("Clear(text) error = %v", err)
	}
	if _, err := os.Stat(img); err != nil {
		t.Fatalf("Clear(text) must not delete image file: %v", err)
	}

	if err := hs.Clear(""); err != nil {
		t.Fatalf("Clear(all) error = %v", err)
	}
	if _, err := os.Stat(img); !os.IsNotExist(err) {
		t.Errorf("Clear(all) should delete image file, stat err = %v", err)
	}
}

// TestHistoryPruneOlderThanRemovesImageFile 按天数清理时同步回收 PNG
func TestHistoryPruneOlderThanRemovesImageFile(t *testing.T) {
	hs := openTestHistory(t)
	img := makeTestImage(t, hs, "clip-old.png")
	old := time.Now().AddDate(0, 0, -10).Format(time.RFC3339Nano)

	hs.mu.Lock()
	_, err := hs.db.Exec(`INSERT INTO history(kind, content, meta, pinned, created_at) VALUES('image', ?, '{}', 0, ?)`, img, old)
	hs.mu.Unlock()
	if err != nil {
		t.Fatalf("seed old row: %v", err)
	}

	n, err := hs.PruneOlderThan(7)
	if err != nil {
		t.Fatalf("PruneOlderThan() error = %v", err)
	}
	if n != 1 {
		t.Fatalf("PruneOlderThan removed %d rows, want 1", n)
	}
	if _, err := os.Stat(img); !os.IsNotExist(err) {
		t.Errorf("pruned image row should remove file, stat err = %v", err)
	}
	if n, _ := hs.PruneOlderThan(0); n != 0 {
		t.Errorf("PruneOlderThan(0) = %d, want 0 (disabled)", n)
	}
}

// TestHistoryCleanupOrphanImages 回收崩溃遗留的孤儿 PNG，保留在库文件与保护期内的新文件
func TestHistoryCleanupOrphanImages(t *testing.T) {
	hs := openTestHistory(t)
	referenced := makeTestImage(t, hs, "clip-ref.png")
	orphan := makeTestImage(t, hs, "clip-orphan.png")
	freshOrphan := makeTestImage(t, hs, "clip-fresh.png")
	if _, err := hs.Add("image", referenced, nil); err != nil {
		t.Fatalf("Add(image) error = %v", err)
	}
	// 孤儿置为「早已存在」，新文件保持当前时间以验证保护期
	past := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(orphan, past, past); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	if n := hs.CleanupOrphanImages(time.Hour); n != 1 {
		t.Fatalf("CleanupOrphanImages removed %d, want 1", n)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Error("orphan image should be removed")
	}
	if _, err := os.Stat(referenced); err != nil {
		t.Errorf("referenced image must stay: %v", err)
	}
	if _, err := os.Stat(freshOrphan); err != nil {
		t.Errorf("fresh orphan within grace must stay: %v", err)
	}
}
