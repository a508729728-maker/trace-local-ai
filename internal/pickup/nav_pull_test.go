package pickup

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/data"
)

func openNavTestStore(t *testing.T) *NavStore {
	t.Helper()
	store, err := OpenNavStore(t.TempDir())
	if err != nil {
		t.Fatalf("open nav store: %v", err)
	}
	return store
}

func remoteLink(id int, title, url string, at time.Time) data.PullRecord {
	return data.PullRecord{
		LocalID:   strconvItoa(id),
		Title:     title,
		Body:      title + "\n" + url,
		Meta:      json.RawMessage(fmt.Sprintf(`{"url":%q,"category_id":1,"sort":1}`, url)),
		Rev:       1,
		CreatedAt: at.Format(time.RFC3339Nano),
		UpdatedAt: at.Format(time.RFC3339Nano),
	}
}

func strconvItoa(v int) string { return fmt.Sprintf("%d", v) }

// TestApplyRemoteKeepsPendingLocalChanges outbox 未推送的本地记录不被远程值覆盖
func TestApplyRemoteKeepsPendingLocalChanges(t *testing.T) {
	store := openNavTestStore(t)
	catID, err := store.EnsureCategory("本地分类")
	if err != nil {
		t.Fatalf("ensure category: %v", err)
	}
	siteID, err := store.UpsertSite(catID, "本地站点", "https://local.example.com", "本地描述", "")
	if err != nil {
		t.Fatalf("upsert site: %v", err)
	}

	at := time.Now()
	if _, _, err := store.ApplyRemote(navEntityCategory, []data.PullRecord{{
		LocalID:   strconvItoa(int(catID)),
		Title:     "远端分类",
		Rev:       9,
		UpdatedAt: at.Format(time.RFC3339Nano),
	}}, ""); err != nil {
		t.Fatalf("apply remote category: %v", err)
	}
	if _, _, err := store.ApplyRemote(navEntityLink, []data.PullRecord{
		remoteLink(int(siteID), "远端站点", "https://remote.example.com", at),
	}, ""); err != nil {
		t.Fatalf("apply remote link: %v", err)
	}

	cats, err := store.ListCategories()
	if err != nil {
		t.Fatalf("list categories: %v", err)
	}
	if len(cats) != 1 || cats[0].Name != "本地分类" {
		t.Fatalf("pending category overwritten: %+v", cats)
	}
	site, err := store.GetSite(siteID)
	if err != nil {
		t.Fatalf("get site: %v", err)
	}
	if site.Title != "本地站点" || site.URL != "https://local.example.com" {
		t.Fatalf("pending site overwritten: %+v", site)
	}

	// 远程 server_rev 仍需记录，供后续 push 版本比较
	store.mu.Lock()
	rev := store.data.ServerRev[navRevKey(navEntityLink, strconvItoa(int(siteID)))]
	store.mu.Unlock()
	if rev != 1 {
		t.Fatalf("server_rev=%d want 1", rev)
	}
}

// TestApplyRemoteInsertAndSoftDelete 远程新增合并进本地缓存，软删记录移除本地副本
func TestApplyRemoteInsertAndSoftDelete(t *testing.T) {
	store := openNavTestStore(t)
	at := time.Now().Add(-time.Minute)

	if _, _, err := store.ApplyRemote(navEntityLink, []data.PullRecord{
		remoteLink(20, "远程站点", "https://remote.example.com", at),
	}, "cursor-1"); err != nil {
		t.Fatalf("apply remote: %v", err)
	}
	if store.PullCursor(navEntityLink) != "cursor-1" {
		t.Fatalf("cursor not recorded: %q", store.PullCursor(navEntityLink))
	}
	site, err := store.GetSite(20)
	if err != nil {
		t.Fatalf("remote site not merged: %v", err)
	}
	if site.Title != "远程站点" || site.URL != "https://remote.example.com" {
		t.Fatalf("unexpected merged site: %+v", site)
	}

	applied, removed, err := store.ApplyRemote(navEntityLink, []data.PullRecord{{
		LocalID:   "20",
		Deleted:   true,
		Rev:       2,
		UpdatedAt: time.Now().Format(time.RFC3339Nano),
	}}, "cursor-2")
	if err != nil {
		t.Fatalf("apply soft delete: %v", err)
	}
	if applied != 0 || removed != 1 {
		t.Fatalf("applied=%d removed=%d want 0/1", applied, removed)
	}
	if _, err := store.GetSite(20); err == nil {
		t.Fatal("soft-deleted site should be removed from local cache")
	}
}

// TestApplyRemoteLRU 已同步站点收敛到 500 条，未推送站点不被淘汰
func TestApplyRemoteLRU(t *testing.T) {
	store := openNavTestStore(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	records := make([]data.PullRecord, 0, 600)
	for i := 1; i <= 600; i++ {
		records = append(records, remoteLink(i, fmt.Sprintf("站点%d", i), "https://example.com", base.Add(time.Duration(i)*time.Second)))
	}
	if _, _, err := store.ApplyRemote(navEntityLink, records, "c"); err != nil {
		t.Fatalf("apply remote: %v", err)
	}
	sites, err := store.ListSites(0)
	if err != nil {
		t.Fatalf("list sites: %v", err)
	}
	if len(sites) != navCacheRecentCap {
		t.Fatalf("cache size=%d want %d", len(sites), navCacheRecentCap)
	}
	if _, err := store.GetSite(1); err == nil {
		t.Fatal("oldest site should be evicted")
	}
	if _, err := store.GetSite(600); err != nil {
		t.Fatalf("newest site should be kept: %v", err)
	}

	// 未推送的本地站点即使最旧也必须保留
	pendingStore := openNavTestStore(t)
	catID, err := pendingStore.EnsureCategory("分类")
	if err != nil {
		t.Fatalf("ensure category: %v", err)
	}
	pendingID, err := pendingStore.UpsertSite(catID, "待推送", "https://pending.example.com", "", "")
	if err != nil {
		t.Fatalf("upsert pending site: %v", err)
	}
	records = records[:0]
	for i := 100; i < 700; i++ {
		records = append(records, remoteLink(i, fmt.Sprintf("远端%d", i), "https://example.com", base.Add(time.Duration(i)*time.Second)))
	}
	if _, _, err := pendingStore.ApplyRemote(navEntityLink, records, "c2"); err != nil {
		t.Fatalf("apply remote: %v", err)
	}
	if _, err := pendingStore.GetSite(pendingID); err != nil {
		t.Fatalf("pending site must survive LRU: %v", err)
	}
	sites, err = pendingStore.ListSites(0)
	if err != nil {
		t.Fatalf("list sites: %v", err)
	}
	if len(sites) != navCacheRecentCap+1 {
		t.Fatalf("cache size=%d want %d (500 synced + 1 pending)", len(sites), navCacheRecentCap+1)
	}
}

// TestApplyRemoteAdvancesLocalSequences 远程大 id 之后本地新 id 不撞号
func TestApplyRemoteAdvancesLocalSequences(t *testing.T) {
	store := openNavTestStore(t)
	at := time.Now()
	if _, _, err := store.ApplyRemote(navEntityLink, []data.PullRecord{
		remoteLink(88888, "远端", "https://remote.example.com", at),
	}, ""); err != nil {
		t.Fatalf("apply remote: %v", err)
	}
	catID, err := store.EnsureCategory("本地分类")
	if err != nil {
		t.Fatalf("ensure category: %v", err)
	}
	id, err := store.UpsertSite(catID, "本地新增", "https://local.example.com", "", "")
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if id <= 88888 {
		t.Fatalf("local id=%d should be greater than remote max id", id)
	}
}
