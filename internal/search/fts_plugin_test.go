package search

import (
	"os"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

func newTestPluginIndex(t *testing.T) *FTSIndex {
	t.Helper()
	dbPath := "test_fts_plugin.db"
	idx, err := NewFTSIndex(dbPath)
	if err != nil {
		t.Fatalf("NewFTSIndex: %v", err)
	}
	t.Cleanup(func() {
		idx.Close()
		os.Remove(dbPath)
		os.Remove(dbPath + "-wal")
		os.Remove(dbPath + "-shm")
	})
	return idx
}

// TestSyncPluginItemsIdempotent 重复推送同 payload 幂等覆盖，行数不增、内容更新
func TestSyncPluginItemsIdempotent(t *testing.T) {
	idx := newTestPluginIndex(t)

	batch := []model.SearchItem{
		{Type: model.ItemTypeURL, Title: "淘宝网", Subtitle: "https://taobao.com", Action: model.ItemActionOpenURL, Payload: "https://taobao.com", Score: 1},
		{Type: model.ItemTypeURL, Title: "京东商城", Subtitle: "https://jd.com", Action: model.ItemActionOpenURL, Payload: "https://jd.com", Score: 1},
	}
	if err := idx.SyncPluginItems("nav", batch); err != nil {
		t.Fatalf("SyncPluginItems: %v", err)
	}
	if n, err := countPluginItems(idx, "nav"); err != nil || n != 2 {
		t.Fatalf("expected 2 items after first sync, got %d (err=%v)", n, err)
	}

	// 同 payload 重推：更新标题（改名后仍是一条）
	batch[0].Title = "淘宝网 - 淘！我喜欢"
	if err := idx.SyncPluginItems("nav", batch); err != nil {
		t.Fatalf("re-sync: %v", err)
	}
	if n, err := countPluginItems(idx, "nav"); err != nil || n != 2 {
		t.Fatalf("expected still 2 items after idempotent re-sync, got %d (err=%v)", n, err)
	}

	// 更新后的标题可搜
	items, err := idx.SearchPluginItems("我喜欢", 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(items) != 1 || items[0].Title != "淘宝网 - 淘！我喜欢" || items[0].Provider != "nav" {
		t.Fatalf("unexpected search result: %+v (err=%v)", items, err)
	}
	if items[0].Action != model.ItemActionOpenURL || items[0].Payload != "https://taobao.com" {
		t.Fatalf("action/payload mismatch: %+v", items[0])
	}
}

// TestSearchPluginItemsBySubtitle 中文命中标题、URL 前缀命中副标题
func TestSearchPluginItemsBySubtitle(t *testing.T) {
	idx := newTestPluginIndex(t)
	batch := []model.SearchItem{
		{Type: model.ItemTypeURL, Title: "百度一下", Subtitle: "https://www.baidu.com", Action: model.ItemActionOpenURL, Payload: "https://www.baidu.com"},
		{Type: model.ItemTypeNote, Title: "会议纪要", Subtitle: "下周三评审插件推送规范", Action: model.ItemActionOpenNote, Payload: "note-123"},
	}
	if err := idx.SyncPluginItems("nav", batch[:1]); err != nil {
		t.Fatalf("sync nav: %v", err)
	}
	if err := idx.SyncPluginItems("notes", batch[1:]); err != nil {
		t.Fatalf("sync notes: %v", err)
	}

	// 中文标题分词匹配
	items, err := idx.SearchPluginItems("会议", 10)
	if err != nil {
		t.Fatalf("search 会议: %v", err)
	}
	if len(items) != 1 || items[0].Provider != "notes" || items[0].Type != model.ItemTypeNote {
		t.Fatalf("unexpected result for 会议: %+v", items)
	}

	// 副标题 URL 关键词命中
	items, err = idx.SearchPluginItems("baidu", 10)
	if err != nil {
		t.Fatalf("search baidu: %v", err)
	}
	if len(items) != 1 || items[0].Payload != "https://www.baidu.com" {
		t.Fatalf("unexpected result for baidu: %+v", items)
	}
}

// TestClearPluginItems 按 source 精确清理，不影响其他插件数据；空表清理幂等
func TestClearPluginItems(t *testing.T) {
	idx := newTestPluginIndex(t)
	if err := idx.SyncPluginItems("nav", []model.SearchItem{
		{Type: model.ItemTypeURL, Title: "站点A", Payload: "https://a.com", Action: model.ItemActionOpenURL},
	}); err != nil {
		t.Fatalf("sync nav: %v", err)
	}
	if err := idx.SyncPluginItems("notes", []model.SearchItem{
		{Type: model.ItemTypeNote, Title: "笔记B", Payload: "note-b", Action: model.ItemActionOpenNote},
	}); err != nil {
		t.Fatalf("sync notes: %v", err)
	}

	if err := idx.ClearPluginItems("nav"); err != nil {
		t.Fatalf("clear nav: %v", err)
	}
	if n, _ := countPluginItems(idx, "nav"); n != 0 {
		t.Fatalf("nav should be empty, got %d", n)
	}
	if n, _ := countPluginItems(idx, "notes"); n != 1 {
		t.Fatalf("notes should keep 1 item, got %d", n)
	}

	// 幂等：重复清理不报错
	if err := idx.ClearPluginItems("nav"); err != nil {
		t.Fatalf("re-clear: %v", err)
	}
	// 不存在的 source 清理同样安全
	if err := idx.ClearPluginItems("unknown"); err != nil {
		t.Fatalf("clear unknown: %v", err)
	}
}

// TestSyncPluginItemsGuards 空 payload 跳过、超批次拒绝、空插件 id 拒绝
func TestSyncPluginItemsGuards(t *testing.T) {
	idx := newTestPluginIndex(t)

	// 空 payload 防御性跳过，其余正常入库
	if err := idx.SyncPluginItems("nav", []model.SearchItem{
		{Type: model.ItemTypeURL, Title: "无Payload", Action: model.ItemActionOpenURL},
		{Type: model.ItemTypeURL, Title: "有效", Payload: "https://ok.com", Action: model.ItemActionOpenURL},
	}); err != nil {
		t.Fatalf("sync with empty payload: %v", err)
	}
	if n, _ := countPluginItems(idx, "nav"); n != 1 {
		t.Fatalf("empty-payload item should be skipped, got %d", n)
	}

	// 超单批上限拒绝
	oversize := make([]model.SearchItem, maxPluginItemBatch+1)
	for i := range oversize {
		oversize[i] = model.SearchItem{Type: model.ItemTypeURL, Title: "x", Payload: "https://x.com/" + string(rune('a'+i%26)) + string(rune('0'+i/26))}
	}
	if err := idx.SyncPluginItems("nav", oversize); err == nil {
		t.Fatal("oversize batch should be rejected")
	}

	// 空插件 id 拒绝
	if err := idx.SyncPluginItems("  ", []model.SearchItem{{Title: "x", Payload: "p"}}); err == nil {
		t.Fatal("empty plugin id should be rejected")
	}
}

// TestSearchPluginItemsEmpty 无数据时搜索返回空、不报错（冷启动路径）
func TestSearchPluginItemsEmpty(t *testing.T) {
	idx := newTestPluginIndex(t)
	items, err := idx.SearchPluginItems("任何词", 10)
	if err != nil {
		t.Fatalf("search on empty table: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("expected no items, got %d", len(items))
	}
	if items, err := idx.SearchPluginItems("  ", 10); err != nil || len(items) != 0 {
		t.Fatalf("blank query should return empty, got %v (err=%v)", items, err)
	}
}

// countPluginItems 统计指定来源插件的条目数（测试辅助）
func countPluginItems(idx *FTSIndex, pluginID string) (int, error) {
	var n int
	err := idx.readDB.QueryRow(
		`SELECT COUNT(*) FROM plugin_items_fts WHERE source = ?`, pluginID,
	).Scan(&n)
	return n, err
}
