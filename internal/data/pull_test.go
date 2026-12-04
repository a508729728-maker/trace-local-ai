package data

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func openPullTestService(t *testing.T) *Service {
	t.Helper()
	repo, err := Open(filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatalf("open repo: %v", err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	svc := NewService(repo, nil)
	if svc == nil {
		t.Fatal("nil service")
	}
	return svc
}

func pullTestRecord(id, title string, at time.Time) Record {
	return Record{
		LocalID:   id,
		Op:        OpUpsert,
		Title:     title,
		Body:      title + "\nhttps://example.com/" + id,
		Meta:      json.RawMessage(fmt.Sprintf(`{"url":"https://example.com/%s"}`, id)),
		CreatedAt: at.Format(time.RFC3339Nano),
		UpdatedAt: at.Format(time.RFC3339Nano),
	}
}

// TestPullPaginationAndSoftDelete 分页游标不重不漏，软删记录带 deleted=true 返回
func TestPullPaginationAndSoftDelete(t *testing.T) {
	svc := openPullTestService(t)
	scopes := []string{"links:rw"}
	base := time.Now().Add(-time.Hour)

	records := []Record{
		pullTestRecord("1", "A", base),
		pullTestRecord("2", "B", base.Add(time.Second)),
		pullTestRecord("3", "C", base.Add(2*time.Second)),
	}
	if _, err := svc.Push(PushRequest{PluginID: "nav", Entity: EntityLink, IdempotencyKey: "pull-1", Records: records}, scopes); err != nil {
		t.Fatalf("push: %v", err)
	}

	seen := map[string]bool{}
	var cursor string
	pages := 0
	for {
		res, err := svc.Pull(PullRequest{PluginID: "nav", Entity: EntityLink, Cursor: cursor, Limit: 2}, scopes)
		if err != nil {
			t.Fatalf("pull: %v", err)
		}
		pages++
		for _, rec := range res.Records {
			if seen[rec.LocalID] {
				t.Fatalf("duplicate local_id %s across pages", rec.LocalID)
			}
			seen[rec.LocalID] = true
			if rec.Deleted {
				t.Fatalf("record %s should not be deleted", rec.LocalID)
			}
		}
		if !res.HasMore {
			break
		}
		if res.NextCursor == "" || res.NextCursor == cursor {
			t.Fatalf("has_more but cursor not advancing: %q", res.NextCursor)
		}
		cursor = res.NextCursor
		if pages > 10 {
			t.Fatal("pagination did not converge")
		}
	}
	if len(seen) != 3 {
		t.Fatalf("seen=%d want 3", len(seen))
	}

	// 软删：删除 local_id=2 后全量拉取应看到 deleted=true
	if _, err := svc.Push(PushRequest{
		PluginID:       "nav",
		Entity:         EntityLink,
		IdempotencyKey: "pull-del",
		Records: []Record{{
			LocalID:   "2",
			Op:        OpDelete,
			UpdatedAt: base.Add(3 * time.Second).Format(time.RFC3339Nano),
		}},
	}, scopes); err != nil {
		t.Fatalf("delete push: %v", err)
	}

	res, err := svc.Pull(PullRequest{PluginID: "nav", Entity: EntityLink}, scopes)
	if err != nil {
		t.Fatalf("pull after delete: %v", err)
	}
	foundDeleted := false
	for _, rec := range res.Records {
		if rec.LocalID == "2" {
			foundDeleted = rec.Deleted
		}
	}
	if !foundDeleted {
		t.Fatal("soft-deleted record should be returned with deleted=true")
	}
}

// TestPullByLocalIDs 按 id 精确拉取（冲突回填）：只返回目标记录且不产生游标
func TestPullByLocalIDs(t *testing.T) {
	svc := openPullTestService(t)
	scopes := []string{"links:rw"}
	base := time.Now().Add(-time.Hour)
	if _, err := svc.Push(PushRequest{
		PluginID:       "nav",
		Entity:         EntityLink,
		IdempotencyKey: "byid-1",
		Records: []Record{
			pullTestRecord("1", "A", base),
			pullTestRecord("2", "B", base.Add(time.Second)),
			pullTestRecord("3", "C", base.Add(2*time.Second)),
		},
	}, scopes); err != nil {
		t.Fatalf("push: %v", err)
	}

	res, err := svc.Pull(PullRequest{PluginID: "nav", Entity: EntityLink, LocalIDs: []string{"1", "3", "1"}}, scopes)
	if err != nil {
		t.Fatalf("pull by ids: %v", err)
	}
	if len(res.Records) != 2 || res.HasMore || res.NextCursor != "" {
		t.Fatalf("unexpected result: %d records, hasMore=%v cursor=%q", len(res.Records), res.HasMore, res.NextCursor)
	}
	got := map[string]bool{}
	for _, rec := range res.Records {
		got[rec.LocalID] = true
	}
	if !got["1"] || !got["3"] || got["2"] {
		t.Fatalf("unexpected ids: %+v", got)
	}
}

// TestNormalizeSyncedAt 历史 RFC3339Nano 格式一次性归一为固定宽度 UTC
func TestNormalizeSyncedAt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := openSchema(path)
	if err != nil {
		t.Fatalf("open schema: %v", err)
	}
	if _, err := db.Exec(
		`INSERT INTO plugin_links (gid, plugin_id, local_id, created_at, updated_at, synced_at)
		 VALUES ('nav:1', 'nav', '1', '2026-01-01T00:00:00+08:00', '2026-01-01T00:00:00+08:00', '2026-01-01T00:00:00+08:00')`); err != nil {
		t.Fatalf("insert legacy row: %v", err)
	}
	if _, err := db.Exec(`DELETE FROM data_meta WHERE key = ?`, syncedAtFormatKey); err != nil {
		t.Fatalf("reset meta: %v", err)
	}
	_ = db.Close()

	db, err = openSchema(path)
	if err != nil {
		t.Fatalf("reopen schema: %v", err)
	}
	defer db.Close()
	var got string
	if err := db.QueryRow(`SELECT synced_at FROM plugin_links WHERE gid = 'nav:1'`).Scan(&got); err != nil {
		t.Fatalf("query synced_at: %v", err)
	}
	want := "2025-12-31T16:00:00.000000000Z"
	if got != want {
		t.Fatalf("synced_at=%q want %q", got, want)
	}
	var v string
	if err := db.QueryRow(`SELECT value FROM data_meta WHERE key = ?`, syncedAtFormatKey).Scan(&v); err != nil || v != "v2" {
		t.Fatalf("format meta=%q err=%v", v, err)
	}
}

func TestPullScopeAndEntityValidation(t *testing.T) {
	svc := openPullTestService(t)
	base := time.Now().Add(-time.Minute)
	if _, err := svc.Push(PushRequest{
		PluginID:       "nav",
		Entity:         EntityLink,
		IdempotencyKey: "scope-1",
		Records:        []Record{pullTestRecord("1", "A", base)},
	}, []string{"links:rw"}); err != nil {
		t.Fatalf("push: %v", err)
	}

	if _, err := svc.Pull(PullRequest{PluginID: "nav", Entity: EntityLink}, []string{"links:r"}); err != nil {
		t.Fatalf("read-only scope should allow pull: %v", err)
	}
	if _, err := svc.Pull(PullRequest{PluginID: "nav", Entity: EntityLink}, []string{"links:w"}); err == nil {
		t.Fatal("write-only scope must not allow pull")
	}
	if _, err := svc.Pull(PullRequest{PluginID: "nav", Entity: EntityLink}, []string{"notes:rw"}); err == nil {
		t.Fatal("scope of another entity must not allow pull")
	}
	if _, err := svc.Pull(PullRequest{PluginID: "nav", Entity: "unknown"}, []string{"links:rw"}); err == nil {
		t.Fatal("unknown entity must be rejected")
	}
	if _, err := svc.Pull(PullRequest{PluginID: "nav", Entity: EntityLink, Cursor: "not-base64!!"}, []string{"links:rw"}); err == nil {
		t.Fatal("invalid cursor must be rejected")
	}
}
