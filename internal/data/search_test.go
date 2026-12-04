package data

import (
	"encoding/json"
	"testing"
	"time"
)

// TestPushMaintainsSearchProjection data.push 与搜索投影同事务：写入可搜、软删消失。
func TestPushMaintainsSearchProjection(t *testing.T) {
	svc := openPullTestService(t)
	scopes := []string{"links:rw", "notes:rw"}
	at := time.Now().Add(-time.Minute).Format(time.RFC3339Nano)

	link := Record{
		LocalID: "l1", Op: OpUpsert, Title: "Example Site", Body: "useful toolkit",
		Meta:      json.RawMessage(`{"url":"https://example.com/tool","favicon":"https://example.com/f.ico"}`),
		Rev:       1,
		CreatedAt: at, UpdatedAt: at,
	}
	if _, err := svc.Push(PushRequest{PluginID: "nav", Entity: EntityLink, IdempotencyKey: "s1", Records: []Record{link}}, scopes); err != nil {
		t.Fatalf("push link: %v", err)
	}

	items, err := svc.SearchPluginItems("toolkit", 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(items) != 1 || items[0].Payload != "https://example.com/tool" || items[0].Icon == "" {
		t.Fatalf("search projection mismatch: %+v", items)
	}

	// 笔记正文入索引（不止摘要）
	note := Record{
		LocalID: "n1", Op: OpUpsert, Title: "Roadmap", Content: "alpha beta timeline plan",
		Rev: 1, CreatedAt: at, UpdatedAt: at,
	}
	if _, err := svc.Push(PushRequest{PluginID: "notes", Entity: EntityNote, IdempotencyKey: "s2", Records: []Record{note}}, scopes); err != nil {
		t.Fatalf("push note: %v", err)
	}
	items, err = svc.SearchPluginItems("timeline", 10)
	if err != nil {
		t.Fatalf("search note: %v", err)
	}
	if len(items) != 1 || items[0].Payload != "n1" {
		t.Fatalf("note content not indexed: %+v", items)
	}

	// 软删：索引同事务移除
	del := []Record{{LocalID: "l1", Op: OpDelete, Rev: 2, UpdatedAt: time.Now().Format(time.RFC3339Nano)}}
	if _, err := svc.Push(PushRequest{PluginID: "nav", Entity: EntityLink, IdempotencyKey: "s3", Records: del}, scopes); err != nil {
		t.Fatalf("delete link: %v", err)
	}
	items, err = svc.SearchPluginItems("toolkit", 10)
	if err != nil {
		t.Fatalf("search after delete: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("deleted link still searchable: %+v", items)
	}
}

// TestClearPluginSearchItems 卸载清理只影响目标插件。
func TestClearPluginSearchItems(t *testing.T) {
	svc := openPullTestService(t)
	scopes := []string{"links:rw", "notes:rw"}
	at := time.Now().Format(time.RFC3339Nano)

	recs := []Record{
		{LocalID: "nav-1", Op: OpUpsert, Title: "Nav Alpha", Meta: json.RawMessage(`{"url":"https://alpha.example"}`), Rev: 1, CreatedAt: at, UpdatedAt: at},
	}
	if _, err := svc.Push(PushRequest{PluginID: "nav", Entity: EntityLink, IdempotencyKey: "c1", Records: recs}, scopes); err != nil {
		t.Fatalf("push nav: %v", err)
	}
	if _, err := svc.Push(PushRequest{PluginID: "notes", Entity: EntityNote, IdempotencyKey: "c2", Records: []Record{
		{LocalID: "note-1", Op: OpUpsert, Title: "Nav Alpha Note", Rev: 1, CreatedAt: at, UpdatedAt: at},
	}}, scopes); err != nil {
		t.Fatalf("push notes: %v", err)
	}

	if err := svc.ClearPluginSearchItems("nav"); err != nil {
		t.Fatalf("clear: %v", err)
	}
	items, err := svc.SearchPluginItems("alpha", 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	for _, it := range items {
		if it.Provider == "nav" {
			t.Fatalf("nav items still present after clear: %+v", items)
		}
	}
	if len(items) == 0 {
		t.Fatal("notes item should remain after clearing nav")
	}
}
