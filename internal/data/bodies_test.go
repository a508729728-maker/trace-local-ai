package data

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestPushPullNoteContent 正文单独落 plugin_bodies：写入、更新、软删都要与主行同步。
func TestPushPullNoteContent(t *testing.T) {
	svc := openPullTestService(t)
	scopes := []string{"notes:rw"}
	at := time.Now().Add(-time.Minute)

	big := strings.Repeat("正", 300000) // 约 900KB，远超 MaxFieldRunes 但仍远小于 8MB
	rec := Record{
		LocalID:   "n1",
		Op:        OpUpsert,
		Title:     "标题",
		Body:      "摘要",
		Content:   big,
		Tags:      "a,b",
		Meta:      json.RawMessage(`{"pinned":true}`),
		Rev:       1,
		CreatedAt: at.Format(time.RFC3339Nano),
		UpdatedAt: at.Format(time.RFC3339Nano),
	}
	if _, err := svc.Push(PushRequest{PluginID: "notes", Entity: EntityNote, IdempotencyKey: "k1", Records: []Record{rec}}, scopes); err != nil {
		t.Fatalf("push: %v", err)
	}

	res, err := svc.Pull(PullRequest{PluginID: "notes", Entity: EntityNote, Limit: 10}, scopes)
	if err != nil {
		t.Fatalf("pull: %v", err)
	}
	if len(res.Records) != 1 || res.Records[0].Content != big {
		t.Fatalf("content mismatch: got %d bytes", len(res.Records[0].Content))
	}

	// 更新正文：同一条记录再次推送应覆盖正文
	rec.Content = "新正文"
	rec.Rev = 2
	rec.UpdatedAt = at.Add(time.Minute).Format(time.RFC3339Nano)
	if _, err := svc.Push(PushRequest{PluginID: "notes", Entity: EntityNote, IdempotencyKey: "k2", Records: []Record{rec}}, scopes); err != nil {
		t.Fatalf("push update: %v", err)
	}
	res, err = svc.Pull(PullRequest{PluginID: "notes", Entity: EntityNote, LocalIDs: []string{"n1"}}, scopes)
	if err != nil {
		t.Fatalf("pull by id: %v", err)
	}
	if len(res.Records) != 1 || res.Records[0].Content != "新正文" {
		t.Fatalf("updated content mismatch: %+v", res.Records)
	}

	// 软删：正文随之回收
	del := []Record{{LocalID: "n1", Op: OpDelete, Rev: 3, UpdatedAt: at.Add(2 * time.Minute).Format(time.RFC3339Nano)}}
	if _, err := svc.Push(PushRequest{PluginID: "notes", Entity: EntityNote, IdempotencyKey: "k3", Records: del}, scopes); err != nil {
		t.Fatalf("push delete: %v", err)
	}
	res, err = svc.Pull(PullRequest{PluginID: "notes", Entity: EntityNote, LocalIDs: []string{"n1"}}, scopes)
	if err != nil {
		t.Fatalf("pull deleted: %v", err)
	}
	if len(res.Records) != 1 || !res.Records[0].Deleted || res.Records[0].Content != "" {
		t.Fatalf("deleted record should drop content: %+v", res.Records)
	}
}

// TestPushNoteContentTooLarge 正文超过上限整批拒绝（不静默截断）。
func TestPushNoteContentTooLarge(t *testing.T) {
	svc := openPullTestService(t)
	scopes := []string{"notes:rw"}
	rec := Record{
		LocalID: "big", Op: OpUpsert, Title: "t",
		Content:   strings.Repeat("x", MaxContentBytes+1),
		CreatedAt: time.Now().Format(time.RFC3339Nano),
		UpdatedAt: time.Now().Format(time.RFC3339Nano),
	}
	if _, err := svc.Push(PushRequest{PluginID: "notes", Entity: EntityNote, IdempotencyKey: "big", Records: []Record{rec}}, scopes); err == nil {
		t.Fatal("expected content size error")
	}
}

// TestPushSameRevDifferentContentIsConflict 版本号相同但正文不同必须判冲突（正文参与内容比较）。
func TestPushSameRevDifferentContentIsConflict(t *testing.T) {
	svc := openPullTestService(t)
	scopes := []string{"notes:rw"}
	at := time.Now().Add(-time.Minute)
	base := Record{
		LocalID: "c1", Op: OpUpsert, Title: "t", Content: "A", Rev: 1,
		CreatedAt: at.Format(time.RFC3339Nano), UpdatedAt: at.Format(time.RFC3339Nano),
	}
	if _, err := svc.Push(PushRequest{PluginID: "notes", Entity: EntityNote, IdempotencyKey: "c1", Records: []Record{base}}, scopes); err != nil {
		t.Fatalf("push: %v", err)
	}
	base.Content = "B"
	base.Meta = json.RawMessage(`{}`)
	res, err := svc.Push(PushRequest{PluginID: "notes", Entity: EntityNote, IdempotencyKey: "c2", Records: []Record{base}}, scopes)
	if err != nil {
		t.Fatalf("push conflict: %v", err)
	}
	if res.Conflicts != 1 {
		t.Fatalf("conflicts=%d want 1", res.Conflicts)
	}
}
