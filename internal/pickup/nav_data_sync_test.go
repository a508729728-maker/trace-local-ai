package pickup

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// TestNavOutboxLifecycle 本地增删改 → outbox 追加 → 合并最新状态 → 按行清理
func TestNavOutboxLifecycle(t *testing.T) {
	ns, err := OpenNavStore(t.TempDir())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer ns.Close()

	catID, err := ns.EnsureCategory("工具")
	if err != nil {
		t.Fatalf("ensure category: %v", err)
	}
	siteID, err := ns.UpsertSite(catID, "示例", "https://example.com", "演示站点", "")
	if err != nil {
		t.Fatalf("upsert site: %v", err)
	}
	if err := ns.UpdateSite(siteID, catID, "示例站", "更新后的描述"); err != nil {
		t.Fatalf("update site: %v", err)
	}
	if err := ns.DeleteSite(siteID); err != nil {
		t.Fatalf("delete site: %v", err)
	}

	entries, err := ns.PendingOutbox()
	if err != nil {
		t.Fatalf("pending outbox: %v", err)
	}
	if len(entries) != 4 {
		t.Fatalf("outbox entries=%d want 4 (category + upsert + update + delete)", len(entries))
	}

	latest := navSelectLatest(entries)
	if len(latest) != 2 {
		t.Fatalf("latest entries=%d want 2 (category + site delete)", len(latest))
	}
	var siteEntry, catEntry *navOutboxEntry
	for i := range latest {
		switch latest[i].Entity {
		case navEntityLink:
			siteEntry = &latest[i]
		case navEntityCategory:
			catEntry = &latest[i]
		}
	}
	if siteEntry == nil || siteEntry.Op != navOutboxOpDelete {
		t.Fatalf("site latest should be delete: %+v", siteEntry)
	}
	if catEntry == nil || catEntry.Op != navOutboxOpUpsert || catEntry.Payload.Title != "工具" {
		t.Fatalf("category latest wrong: %+v", catEntry)
	}

	rec := navRecordFromOutbox(*siteEntry)
	if rec.Op != "delete" || rec.Title != "" {
		t.Fatalf("delete record wrong: %+v", rec)
	}

	covered := navCoveredIDs(entries, latest)
	if ids := covered[navOutboxKey(*siteEntry)]; len(ids) != 3 {
		t.Fatalf("site covered ids=%v want 3 (upsert+update+delete)", ids)
	}
	if err := ns.RemoveOutboxEntries(covered[navOutboxKey(*siteEntry)]); err != nil {
		t.Fatalf("remove outbox: %v", err)
	}
	left, _ := ns.PendingOutbox()
	if len(left) != 1 || left[0].Entity != navEntityCategory {
		t.Fatalf("left entries=%+v want category only", left)
	}
}

// TestNavRecordMapsSiteFields outbox → data.Record 的字段映射（URL 必须进 body 供主库检索）
func TestNavRecordMapsSiteFields(t *testing.T) {
	ns, err := OpenNavStore(t.TempDir())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer ns.Close()
	catID, _ := ns.EnsureCategory("工具")
	if _, err := ns.UpsertSite(catID, "示例站", "https://example.com", "演示", "icon.png"); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	entries, _ := ns.PendingOutbox()
	var link *navOutboxEntry
	for i := range entries {
		if entries[i].Entity == navEntityLink {
			link = &entries[i]
		}
	}
	if link == nil {
		t.Fatal("link outbox entry missing")
	}
	rec := navRecordFromOutbox(*link)
	if rec.Title != "示例站" || rec.Tags != "工具" || rec.Rev != link.Rev {
		t.Fatalf("record wrong: %+v", rec)
	}
	if !strings.Contains(rec.Body, "演示") || !strings.Contains(rec.Body, "https://example.com") {
		t.Fatalf("body should carry desc and url: %q", rec.Body)
	}
	var meta map[string]interface{}
	if err := json.Unmarshal(rec.Meta, &meta); err != nil {
		t.Fatalf("meta invalid: %v", err)
	}
	if meta["url"] != "https://example.com" || meta["category_name"] != "工具" {
		t.Fatalf("meta wrong: %+v", meta)
	}
}

// TestNavOutboxSkipsCorruptTail 崩溃留下的残缺末行不应阻断后续读取与推送
func TestNavOutboxSkipsCorruptTail(t *testing.T) {
	dir := t.TempDir()
	ns, err := OpenNavStore(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer ns.Close()

	catID, _ := ns.EnsureCategory("未分类")
	if _, err := ns.UpsertSite(catID, "A", "https://a.example.com", "", ""); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	f, err := os.OpenFile(ns.OutboxPath(), os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatalf("open outbox: %v", err)
	}
	if _, err := f.WriteString(`{"id":999,"op":"upsert","entity":"link"`); err != nil {
		t.Fatalf("append corrupt line: %v", err)
	}
	f.Close()

	entries, err := ns.PendingOutbox()
	if err != nil {
		t.Fatalf("pending outbox: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries=%d want 2 valid lines", len(entries))
	}
}

// TestNavCacheReloadKeepsOutboxSeq 重开本地存储后自增序号不得回退（避免行 id 复用误删）
func TestNavCacheReloadKeepsOutboxSeq(t *testing.T) {
	dir := t.TempDir()
	ns, err := OpenNavStore(dir)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	catID, _ := ns.EnsureCategory("未分类")
	if _, err := ns.UpsertSite(catID, "A", "https://a.example.com", "", ""); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	before, _ := ns.PendingOutbox()
	if err := ns.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	reopened, err := OpenNavStore(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	catID2, _ := reopened.EnsureCategory("新分类")
	if id, _ := reopened.UpsertSite(catID2, "B", "https://b.example.com", "", ""); id == 0 {
		t.Fatalf("upsert after reopen failed")
	}
	after, _ := reopened.PendingOutbox()
	if len(after) <= len(before) {
		t.Fatalf("outbox after=%d before=%d", len(after), len(before))
	}
	last := after[len(after)-1]
	if last.ID <= before[len(before)-1].ID {
		t.Fatalf("outbox id reused: last=%d previous=%d", last.ID, before[len(before)-1].ID)
	}
}
