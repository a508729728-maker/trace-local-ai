package pickup

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

type testOutboxEntry struct {
	ID      int64  `json:"id"`
	LocalID string `json:"local_id"`
	Op      string `json:"op"`
}

func normalizeTestOutbox(e *testOutboxEntry) bool {
	if e.ID <= 0 || e.LocalID == "" {
		return false
	}
	if e.Op == "" {
		e.Op = "upsert"
	}
	return true
}

// TestOutboxAppendReadRewrite 追加 → 读取 → 按 id 重写的基本闭环。
func TestOutboxAppendReadRewrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "outbox.jsonl")
	entries := []testOutboxEntry{
		{ID: 1, LocalID: "a"},
		{ID: 2, LocalID: "b", Op: "delete"},
	}
	if err := appendOutboxRecords(path, entries); err != nil {
		t.Fatalf("append: %v", err)
	}
	got, err := readOutboxRecords(path, 0, normalizeTestOutbox)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(got) != 2 || got[0].Op != "upsert" || got[1].Op != "delete" {
		t.Fatalf("read entries = %+v, want 2 with normalized op", got)
	}

	if err := rewriteOutboxRecords(path, got[1:]); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	got, _ = readOutboxRecords(path, 0, normalizeTestOutbox)
	if len(got) != 1 || got[0].LocalID != "b" {
		t.Fatalf("after rewrite = %+v, want only b", got)
	}
}

// TestOutboxReadSkipsTornAndDirtyLine 崩溃残留的末行半截 JSON / 非法行必须被跳过，
// 不能让整个队列读取失败（否则离线数据永远推不出去）。
func TestOutboxReadSkipsTornAndDirtyLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "outbox.jsonl")
	content := `{"id":1,"local_id":"a"}` + "\n" +
		`{"id":2,"local_id":"b"` + "\n" + // torn write
		`` + "\n" +
		`not-json` + "\n" +
		`{"id":0,"local_id":"invalid"}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	got, err := readOutboxRecords(path, 0, normalizeTestOutbox)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(got) != 1 || got[0].LocalID != "a" {
		t.Fatalf("got %+v, want only valid entry a", got)
	}
	// 文件不存在视为空队列
	empty, err := readOutboxRecords(filepath.Join(t.TempDir(), "missing.jsonl"), 0, normalizeTestOutbox)
	if err != nil || len(empty) != 0 {
		t.Fatalf("missing file = %v, %v; want empty", empty, err)
	}
}

// TestOutboxBackoff 退避从 1s 指数增长并封顶。
func TestOutboxBackoff(t *testing.T) {
	cases := []struct {
		failures int
		want     time.Duration
	}{
		{0, time.Second},
		{1, time.Second},
		{2, 2 * time.Second},
		{4, 8 * time.Second},
		{8, 60 * time.Second},
		{100, 60 * time.Second},
	}
	for _, c := range cases {
		if got := outboxBackoff(c.failures, 60*time.Second); got != c.want {
			t.Errorf("outboxBackoff(%d) = %v, want %v", c.failures, got, c.want)
		}
	}
}
