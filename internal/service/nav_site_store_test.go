package service

import (
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

func navTestItem(title, url, desc string) model.SearchItem {
	return model.SearchItem{
		Type:     model.ItemTypeURL,
		Title:    title,
		Subtitle: desc,
		Payload:  url,
	}
}

// 全量推送：替换旧快照、按 URL 去重、检索可命中
func TestNavSiteStoreReplaceAllAndSearch(t *testing.T) {
	dir := t.TempDir()
	store := NewNavSiteStore(dir, nil)

	if _, err := store.ReplaceNavSites("all", 0, []model.NavSiteGroup{
		{ID: 1, Name: "开发", Sites: []model.SearchItem{navTestItem("GitHub", "https://github.com", "代码托管")}},
		{ID: 2, Name: "娱乐", Sites: []model.SearchItem{navTestItem("哔哩哔哩", "https://bilibili.com", "视频")}},
	}); err != nil {
		t.Fatalf("replace all: %v", err)
	}
	if got := store.Count(); got != 2 {
		t.Fatalf("count = %d, want 2", got)
	}

	// 再次全量推送：旧站点必须被清除
	if _, err := store.ReplaceNavSites("all", 0, []model.NavSiteGroup{
		{ID: 1, Name: "开发", Sites: []model.SearchItem{
			navTestItem("GitHub", "https://github.com", "代码托管"),
			navTestItem("GitHub 镜像", "https://github.com", "重复 URL 应去重"),
		}},
	}); err != nil {
		t.Fatalf("replace all second: %v", err)
	}
	if got := store.Count(); got != 1 {
		t.Fatalf("count after replace = %d, want 1", got)
	}

	hits := store.Search("github", 8)
	if len(hits) != 1 || hits[0].Title != "GitHub" {
		t.Fatalf("search github = %+v, want GitHub", hits)
	}
	if hits[0].Action != model.ItemActionOpenURL || hits[0].Provider != "nav" {
		t.Fatalf("normalized item = %+v", hits[0])
	}

	if hits := store.Search("不存在的关键词", 8); len(hits) != 0 {
		t.Fatalf("unexpected hits: %+v", hits)
	}
}

// 分类推送：只替换目标分类，其余分类保留
func TestNavSiteStoreReplaceCategoryKeepsOthers(t *testing.T) {
	store := NewNavSiteStore(t.TempDir(), nil)
	if _, err := store.ReplaceNavSites("all", 0, []model.NavSiteGroup{
		{ID: 1, Name: "开发", Sites: []model.SearchItem{navTestItem("GitHub", "https://github.com", "")}},
		{ID: 2, Name: "娱乐", Sites: []model.SearchItem{navTestItem("哔哩哔哩", "https://bilibili.com", "")}},
	}); err != nil {
		t.Fatalf("replace all: %v", err)
	}

	if _, err := store.ReplaceNavSites("category", 1, []model.NavSiteGroup{
		{ID: 1, Name: "开发", Sites: []model.SearchItem{navTestItem("GitLab", "https://gitlab.com", "")}},
	}); err != nil {
		t.Fatalf("replace category: %v", err)
	}
	if got := store.Count(); got != 2 {
		t.Fatalf("count = %d, want 2", got)
	}
	if hits := store.Search("github", 8); len(hits) != 0 {
		t.Fatalf("github should be removed, got %+v", hits)
	}
	if hits := store.Search("gitlab", 8); len(hits) != 1 {
		t.Fatalf("gitlab hits = %+v", hits)
	}
	if hits := store.Search("哔哩哔哩", 8); len(hits) != 1 {
		t.Fatalf("other category should survive, got %+v", hits)
	}
}

// 落盘后可重新加载（主程序重启仍能搜到用户推送的站点）
func TestNavSiteStorePersistAndReload(t *testing.T) {
	dir := t.TempDir()
	store := NewNavSiteStore(dir, nil)
	if _, err := store.ReplaceNavSites("all", 0, []model.NavSiteGroup{
		{ID: 1, Name: "工具", Sites: []model.SearchItem{navTestItem("Qdrant", "https://qdrant.tech", "向量库")}},
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}

	reloaded := NewNavSiteStore(dir, nil)
	reloaded.Load()
	if got := reloaded.Count(); got != 1 {
		t.Fatalf("reloaded count = %d, want 1", got)
	}
	if hits := reloaded.Search("qdrant", 8); len(hits) != 1 || hits[0].Payload != "https://qdrant.tech" {
		t.Fatalf("reloaded search = %+v", hits)
	}
}

// 合并去重：插件实时结果优先，快照只补充未命中的 URL
func TestMergeSearchItemsDedup(t *testing.T) {
	primary := []model.SearchItem{{Type: model.ItemTypeURL, Provider: "nav", Title: "实时", Payload: "https://a.com"}}
	extra := []model.SearchItem{
		{Type: model.ItemTypeURL, Provider: "nav", Title: "快照-同 URL", Payload: "https://A.com"},
		{Type: model.ItemTypeURL, Provider: "nav", Title: "快照-新 URL", Payload: "https://b.com"},
	}
	out := mergeSearchItems(primary, extra)
	if len(out) != 2 {
		t.Fatalf("merged len = %d, want 2: %+v", len(out), out)
	}
	if out[0].Title != "实时" {
		t.Fatalf("primary should win, got %+v", out[0])
	}
}

// 三路网址结果统一按 Score 降序：高分（标题命中）排在实时低分（描述碰词）之前
func TestMergeSearchItemsOrdersByScore(t *testing.T) {
	primary := []model.SearchItem{
		{Type: model.ItemTypeURL, Provider: "nav", Title: "描述碰词", Payload: "https://a.com", Score: 0.4},
	}
	extra := []model.SearchItem{
		{Type: model.ItemTypeURL, Provider: "nav", Title: "标题命中", Payload: "https://b.com", Score: 0.9},
	}
	out := mergeSearchItems(primary, extra)
	if len(out) != 2 {
		t.Fatalf("merged len = %d, want 2", len(out))
	}
	if out[0].Title != "标题命中" {
		t.Fatalf("higher score should rank first, got %+v", out)
	}
}
