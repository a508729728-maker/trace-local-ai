package audit

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// withTempLogDir 把审计目录切到临时目录，并在测试结束后还原包级状态。
func withTempLogDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "logs")
	oldDir, oldNow := logDirFunc, nowFunc
	logDirFunc = func() string { return dir }
	t.Cleanup(func() {
		logDirFunc, nowFunc = oldDir, oldNow
		resetErrState()
	})
	return dir
}

func resetErrState() {
	errMu.Lock()
	errHandler, errLastReport, errSuppressed, errTotal = nil, time.Time{}, 0, 0
	errMu.Unlock()
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" {
			lines = append(lines, line)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan %s: %v", path, err)
	}
	return lines
}

func TestFileNameFor(t *testing.T) {
	if got := fileNameFor(time.Date(2026, 1, 2, 23, 59, 0, 0, time.Local)); got != "audit-20260102.jsonl" {
		t.Fatalf("unexpected file name: %s", got)
	}
	// 跨日期必须切换文件，避免单文件无限增长
	day1 := time.Date(2026, 1, 2, 12, 0, 0, 0, time.Local)
	day2 := day1.AddDate(0, 0, 1)
	if fileNameFor(day1) == fileNameFor(day2) {
		t.Fatal("file name should change across dates")
	}
}

func TestAppendSplitsByDate(t *testing.T) {
	dir := withTempLogDir(t)
	day1 := time.Date(2026, 1, 2, 23, 59, 0, 0, time.Local)
	nowFunc = func() time.Time { return day1 }
	Append(Entry{Category: "skill", Skill: "demo", Action: "run", Result: "ok"})

	day2 := day1.Add(2 * time.Minute) // 次日 00:01
	nowFunc = func() time.Time { return day2 }
	Append(Entry{Category: "file_op", Action: "rename", Path: "C:/tmp/a.txt", Result: "ok"})

	for _, name := range []string{"audit-20260102.jsonl", "audit-20260103.jsonl"} {
		lines := readLines(t, filepath.Join(dir, name))
		if len(lines) != 1 {
			t.Fatalf("%s: want 1 line, got %d", name, len(lines))
		}
		var e Entry
		if err := json.Unmarshal([]byte(lines[0]), &e); err != nil {
			t.Fatalf("%s: invalid json: %v", name, err)
		}
		if e.Time == "" || e.User == "" || e.Result != "ok" {
			t.Fatalf("%s: incomplete entry: %+v", name, e)
		}
	}
}

func TestAppendReportsWriteFailureRateLimited(t *testing.T) {
	withTempLogDir(t)
	// 让 logs 目录位置被一个普通文件占位，MkdirAll 必然失败
	blocker := filepath.Join(t.TempDir(), "logs")
	if err := os.WriteFile(blocker, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	logDirFunc = func() string { return blocker }
	resetErrState()

	var mu sync.Mutex
	var reported []error
	SetErrorHandler(func(err error) {
		mu.Lock()
		reported = append(reported, err)
		mu.Unlock()
	})

	base := time.Date(2026, 1, 2, 10, 0, 0, 0, time.Local)
	nowFunc = func() time.Time { return base }
	Append(Entry{Category: "skill", Result: "ok"})
	Append(Entry{Category: "skill", Result: "ok"}) // 1 分钟内被限频，不重复上报

	mu.Lock()
	if len(reported) != 1 {
		mu.Unlock()
		t.Fatalf("want 1 rate-limited report, got %d", len(reported))
	}
	mu.Unlock()
	if got := errorCount(); got != 2 {
		t.Fatalf("want 2 failures counted, got %d", got)
	}

	// 超过限频窗口后恢复上报，并合并被抑制的次数
	nowFunc = func() time.Time { return base.Add(2 * time.Minute) }
	Append(Entry{Category: "skill", Result: "ok"})
	mu.Lock()
	defer mu.Unlock()
	if len(reported) != 2 {
		t.Fatalf("want report after window, got %d", len(reported))
	}
	if !strings.Contains(reported[1].Error(), "限频合并") {
		t.Fatalf("want suppressed count in message, got: %v", reported[1])
	}
}

func TestAppendSilentWithoutHandler(t *testing.T) {
	withTempLogDir(t)
	blocker := filepath.Join(t.TempDir(), "logs")
	if err := os.WriteFile(blocker, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	logDirFunc = func() string { return blocker }
	resetErrState()
	SetErrorHandler(nil)

	// 未注入回调时必须静默且不 panic，同时内部仍计数（可观测失败未被吞掉）
	Append(Entry{Category: "skill", Result: "ok"})
	if got := errorCount(); got != 1 {
		t.Fatalf("want 1 counted failure, got %d", got)
	}
}

func TestAppendSanitizesSnapshot(t *testing.T) {
	dir := withTempLogDir(t)
	nowFunc = func() time.Time { return time.Date(2026, 1, 2, 9, 0, 0, 0, time.Local) }

	long := strings.Repeat("数", maxSnapshotRunes+50)
	Append(Entry{
		Category: "file_op",
		Action:   "create_file",
		Old:      "absent",
		New:      "token=super-secret-value-123456 " + long,
		Result:   "ok",
	})

	lines := readLines(t, filepath.Join(dir, "audit-20260102.jsonl"))
	if len(lines) != 1 {
		t.Fatalf("want 1 line, got %d", len(lines))
	}
	var e Entry
	if err := json.Unmarshal([]byte(lines[0]), &e); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if e.Old != "absent" {
		t.Fatalf("old snapshot should be kept, got %q", e.Old)
	}
	if strings.Contains(e.New, "super-secret-value-123456") {
		t.Fatalf("snapshot should be redacted, got %q", e.New)
	}
	if runes := []rune(e.New); len(runes) > maxSnapshotRunes+1 {
		t.Fatalf("snapshot not truncated: %d runes", len(runes))
	}
}

func TestConcurrentAppendKeepsLinesIntact(t *testing.T) {
	dir := withTempLogDir(t)
	nowFunc = func() time.Time { return time.Date(2026, 1, 2, 8, 0, 0, 0, time.Local) }

	const n = 50
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func(i int) {
			defer wg.Done()
			Append(Entry{Category: "skill", Skill: "concurrent", Path: "p", Result: "ok", DurationMs: int64(i)})
		}(i)
	}
	wg.Wait()

	lines := readLines(t, filepath.Join(dir, "audit-20260102.jsonl"))
	if len(lines) != n {
		t.Fatalf("want %d lines, got %d", n, len(lines))
	}
	for _, line := range lines {
		var e Entry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("corrupted line: %q (%v)", line, err)
		}
	}
}
