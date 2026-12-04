package data

import (
	"encoding/json"
	"path/filepath"
	"testing"

	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
)

const (
	testPlugin = "nav"
	testScope  = "links:rw"
	testTime   = "2026-11-04T10:00:00+08:00"
)

func newTestRepo(t *testing.T) *Repository {
	t.Helper()
	repo, err := Open(filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatalf("open test repo: %v", err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	return repo
}

func scopes() []string { return []string{testScope} }

func linkRecord(localID, title, updatedAt string, rev int64) Record {
	return Record{
		LocalID:   localID,
		Op:        OpUpsert,
		Title:     title,
		Body:      "搜索引擎",
		Meta:      json.RawMessage(`{"url":"https://baidu.com"}`),
		Rev:       rev,
		UpdatedAt: updatedAt,
	}
}

// TestPushInsertAndReadBack 正向：写入后可读回业务实体，字段完整。
func TestPushInsertAndReadBack(t *testing.T) {
	repo := newTestRepo(t)
	svc := NewService(repo, nil)

	res, err := svc.Push(PushRequest{
		PluginID:       testPlugin,
		Entity:         EntityLink,
		IdempotencyKey: "nav-20261104-0001",
		Records:        []Record{linkRecord("42", "百度", testTime, 1)},
	}, scopes())
	if err != nil {
		t.Fatalf("push: %v", err)
	}
	if res.Applied != 1 || res.Skipped != 0 || res.Conflicts != 0 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.ServerRev["42"] != 1 {
		t.Fatalf("server_rev = %d, want 1", res.ServerRev["42"])
	}

	var title, body, pluginID, gid string
	if err := repo.db.QueryRow(
		`SELECT gid, plugin_id, title, body FROM plugin_links WHERE local_id = ?`, "42",
	).Scan(&gid, &pluginID, &title, &body); err != nil {
		t.Fatalf("query row: %v", err)
	}
	if gid != "nav:42" || pluginID != testPlugin || title != "百度" || body != "搜索引擎" {
		t.Fatalf("unexpected row: gid=%s plugin=%s title=%s body=%s", gid, pluginID, title, body)
	}
}

// TestPushIdempotentReplay 同一 idempotency_key 重放：不重复写，返回首次结果。
func TestPushIdempotentReplay(t *testing.T) {
	repo := newTestRepo(t)
	svc := NewService(repo, nil)
	req := PushRequest{
		PluginID:       testPlugin,
		Entity:         EntityLink,
		IdempotencyKey: "nav-20261104-0002",
		Records:        []Record{linkRecord("7", "必应", testTime, 3)},
	}

	first, err := svc.Push(req, scopes())
	if err != nil {
		t.Fatalf("first push: %v", err)
	}
	// 第二次故意改内容：命中幂等键应返回首次回执，库内不变
	req.Records[0].Title = "被篡改"
	second, err := svc.Push(req, scopes())
	if err != nil {
		t.Fatalf("replay push: %v", err)
	}
	if first.Applied != second.Applied || second.Applied != 1 {
		t.Fatalf("replay result mismatch: first=%+v second=%+v", first, second)
	}
	if second.ServerRev["7"] != 3 {
		t.Fatalf("replay server_rev = %d, want 3", second.ServerRev["7"])
	}
	var title string
	if err := repo.db.QueryRow(`SELECT title FROM plugin_links WHERE local_id = ?`, "7").Scan(&title); err != nil {
		t.Fatalf("query row: %v", err)
	}
	if title != "必应" {
		t.Fatalf("replay rewrote row: title=%s", title)
	}
}

// TestPushBatchTooLarge 单批 >100 条：42902 且主库零变化。
func TestPushBatchTooLarge(t *testing.T) {
	repo := newTestRepo(t)
	svc := NewService(repo, nil)
	records := make([]Record, MaxBatchRecords+1)
	for i := range records {
		records[i] = linkRecord(string(rune('a'+i%26))+string(rune('0'+i/26)), "x", testTime, 1)
	}
	_, err := svc.Push(PushRequest{
		PluginID:       testPlugin,
		Entity:         EntityLink,
		IdempotencyKey: "nav-20261104-0003",
		Records:        records,
	}, scopes())
	if pkgerrors.GetCode(err) != pkgerrors.ErrDataBatchTooLarge {
		t.Fatalf("code = %d, want %d (err=%v)", pkgerrors.GetCode(err), pkgerrors.ErrDataBatchTooLarge, err)
	}
	var count int64
	if err := repo.db.QueryRow(`SELECT COUNT(*) FROM plugin_links`).Scan(&count); err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 0 {
		t.Fatalf("batch rejected but rows written: %d", count)
	}
}

// TestPushCapacityExceeded 超容量：42901 且整批回滚（不部分写入）。
func TestPushCapacityExceeded(t *testing.T) {
	repo := newTestRepo(t)
	repo.capacity = 1
	svc := NewService(repo, nil)

	_, err := svc.Push(PushRequest{
		PluginID:       testPlugin,
		Entity:         EntityLink,
		IdempotencyKey: "nav-20261104-0004",
		Records:        []Record{linkRecord("1", "A", testTime, 1), linkRecord("2", "B", testTime, 1)},
	}, scopes())
	if pkgerrors.GetCode(err) != pkgerrors.ErrDataCapacityExceeded {
		t.Fatalf("code = %d, want %d (err=%v)", pkgerrors.GetCode(err), pkgerrors.ErrDataCapacityExceeded, err)
	}
	var count int64
	if err := repo.db.QueryRow(`SELECT COUNT(*) FROM plugin_links`).Scan(&count); err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 0 {
		t.Fatalf("capacity rejected but rows written: %d", count)
	}
}

// TestPushScopeDenied 未声明写能力 / 仅只读：42905。
func TestPushScopeDenied(t *testing.T) {
	repo := newTestRepo(t)
	svc := NewService(repo, nil)
	req := PushRequest{
		PluginID:       testPlugin,
		Entity:         EntityLink,
		IdempotencyKey: "nav-20261104-0005",
		Records:        []Record{linkRecord("1", "A", testTime, 1)},
	}
	for _, sc := range [][]string{nil, {"links:r"}, {"notes:rw"}} {
		_, err := svc.Push(req, sc)
		if pkgerrors.GetCode(err) != pkgerrors.ErrDataSchemaInvalid {
			t.Fatalf("scopes=%v code = %d, want %d (err=%v)", sc, pkgerrors.GetCode(err), pkgerrors.ErrDataSchemaInvalid, err)
		}
	}
}

// TestPushConflictRules LWW 三级判定：更旧 skipped / 更新覆盖 / 同时间同 rev 内容不同记冲突。
func TestPushConflictRules(t *testing.T) {
	repo := newTestRepo(t)
	svc := NewService(repo, nil)

	push := func(key string, rec Record) PushResult {
		t.Helper()
		res, err := svc.Push(PushRequest{
			PluginID:       testPlugin,
			Entity:         EntityLink,
			IdempotencyKey: key,
			Records:        []Record{rec},
		}, scopes())
		if err != nil {
			t.Fatalf("push %s: %v", key, err)
		}
		return res
	}

	push("k1", linkRecord("9", "旧标题", testTime, 1))

	// 更旧：skipped，服务端 rev 不变
	older := linkRecord("9", "更旧标题", "2026-11-04T09:00:00+08:00", 1)
	if res := push("k2", older); res.Skipped != 1 || res.ServerRev["9"] != 1 {
		t.Fatalf("older update: %+v", res)
	}

	// 更新：覆盖，rev = max(1, 1) + 1
	newer := linkRecord("9", "新标题", "2026-11-04T11:00:00+08:00", 1)
	if res := push("k3", newer); res.Applied != 1 || res.ServerRev["9"] != 2 {
		t.Fatalf("newer update: %+v", res)
	}

	// 同时间同 rev、内容不同：冲突留痕，服务端保留
	conflict := linkRecord("9", "另一标题", "2026-11-04T11:00:00+08:00", 2)
	res := push("k4", conflict)
	if res.Conflicts != 1 || res.Applied != 0 || res.ServerRev["9"] != 2 {
		t.Fatalf("conflict: %+v", res)
	}
	if len(res.ConflictDetail) != 1 || res.ConflictDetail[0].LocalID != "9" {
		t.Fatalf("conflict detail: %+v", res.ConflictDetail)
	}

	var title string
	var conflicts int64
	if err := repo.db.QueryRow(`SELECT title FROM plugin_links WHERE local_id = ?`, "9").Scan(&title); err != nil {
		t.Fatalf("query row: %v", err)
	}
	if title != "新标题" {
		t.Fatalf("server row overwritten by conflict: %s", title)
	}
	if err := repo.db.QueryRow(`SELECT COUNT(*) FROM plugin_sync_conflicts WHERE gid = ?`, "nav:9").Scan(&conflicts); err != nil {
		t.Fatalf("count conflicts: %v", err)
	}
	if conflicts != 1 {
		t.Fatalf("conflict rows = %d, want 1", conflicts)
	}
}

// TestPushSoftDelete 软删幂等：首次 applied，重复 delete skipped，行仍在但 deleted_at 非空。
func TestPushSoftDelete(t *testing.T) {
	repo := newTestRepo(t)
	svc := NewService(repo, nil)

	mustPush := func(key string, rec Record) PushResult {
		t.Helper()
		res, err := svc.Push(PushRequest{
			PluginID:       testPlugin,
			Entity:         EntityLink,
			IdempotencyKey: key,
			Records:        []Record{rec},
		}, scopes())
		if err != nil {
			t.Fatalf("push %s: %v", key, err)
		}
		return res
	}

	mustPush("d1", linkRecord("5", "待删", testTime, 1))
	del := Record{LocalID: "5", Op: OpDelete, UpdatedAt: "2026-11-04T12:00:00+08:00", Rev: 1}
	if res := mustPush("d2", del); res.Applied != 1 {
		t.Fatalf("delete: %+v", res)
	}
	if res := mustPush("d3", del); res.Skipped != 1 {
		t.Fatalf("repeat delete should skip: %+v", res)
	}

	var deletedAt string
	var rev int64
	if err := repo.db.QueryRow(`SELECT deleted_at, rev FROM plugin_links WHERE local_id = ?`, "5").
		Scan(&deletedAt, &rev); err != nil {
		t.Fatalf("query row: %v", err)
	}
	if deletedAt == "" {
		t.Fatal("row not soft-deleted")
	}
	if rev != 2 {
		t.Fatalf("rev after delete = %d, want 2", rev)
	}
}

// TestPushRejectsInvalidSchema 非法实体 / local_id / meta / 时间：42905。
func TestPushRejectsInvalidSchema(t *testing.T) {
	repo := newTestRepo(t)
	svc := NewService(repo, nil)

	cases := []struct {
		name string
		req  PushRequest
	}{
		{"unknown entity", PushRequest{PluginID: testPlugin, Entity: "unknown", IdempotencyKey: "e1"}},
		{"bad local_id", PushRequest{PluginID: testPlugin, Entity: EntityLink, IdempotencyKey: "e2",
			Records: []Record{{LocalID: "a/b", Op: OpUpsert, UpdatedAt: testTime}}}},
		{"bad meta", PushRequest{PluginID: testPlugin, Entity: EntityLink, IdempotencyKey: "e3",
			Records: []Record{{LocalID: "ok", Op: OpUpsert, Meta: json.RawMessage(`{oops`), UpdatedAt: testTime}}}},
		{"bad time", PushRequest{PluginID: testPlugin, Entity: EntityLink, IdempotencyKey: "e4",
			Records: []Record{{LocalID: "ok", Op: OpUpsert, UpdatedAt: "2026-11-04 10:00:00"}}}},
		{"bad op", PushRequest{PluginID: testPlugin, Entity: EntityLink, IdempotencyKey: "e5",
			Records: []Record{{LocalID: "ok", Op: "merge", UpdatedAt: testTime}}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := svc.Push(c.req, scopes())
			if pkgerrors.GetCode(err) != pkgerrors.ErrDataSchemaInvalid {
				t.Fatalf("code = %d, want %d (err=%v)", pkgerrors.GetCode(err), pkgerrors.ErrDataSchemaInvalid, err)
			}
		})
	}
}

// TestAckRemovesReceipts data.ack：按幂等键清理回执，重复清理不报错。
func TestAckRemovesReceipts(t *testing.T) {
	repo := newTestRepo(t)
	svc := NewService(repo, nil)

	if _, err := svc.Push(PushRequest{
		PluginID:       testPlugin,
		Entity:         EntityLink,
		IdempotencyKey: "ack-1",
		Records:        []Record{linkRecord("1", "A", testTime, 1)},
	}, scopes()); err != nil {
		t.Fatalf("push: %v", err)
	}

	res, err := svc.Ack(AckRequest{PluginID: testPlugin, IdempotencyKeys: []string{"ack-1"}})
	if err != nil {
		t.Fatalf("ack: %v", err)
	}
	if res.Removed != 1 {
		t.Fatalf("removed = %d, want 1", res.Removed)
	}
	res, err = svc.Ack(AckRequest{PluginID: testPlugin, IdempotencyKeys: []string{"ack-1"}})
	if err != nil {
		t.Fatalf("repeat ack: %v", err)
	}
	if res.Removed != 0 {
		t.Fatalf("repeat removed = %d, want 0", res.Removed)
	}

	// 回执清理后同一幂等键可重新执行（不再是重放）
	again, err := svc.Push(PushRequest{
		PluginID:       testPlugin,
		Entity:         EntityLink,
		IdempotencyKey: "ack-1",
		Records:        []Record{linkRecord("1", "A2", "2026-11-04T13:00:00+08:00", 1)},
	}, scopes())
	if err != nil {
		t.Fatalf("push after ack: %v", err)
	}
	if again.Applied != 1 || again.ServerRev["1"] != 2 {
		t.Fatalf("push after ack: %+v", again)
	}
}
