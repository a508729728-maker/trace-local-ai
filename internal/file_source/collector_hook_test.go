package file_source

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// ==================== 阶梯四：采集器批次钩子（晨报台账数据源）回归 ====================
//
// 钩子挂在 flushBatch 的「按路径合并之后」，语义为「本批次真正发生变更的文件」：
// 同一路径的多条事件只回调最后一次，保证台账计数与采集器实际落库动作一一对应。

// waitBatchHook 收集批次钩子回调，直到收满 want 条或超时
func waitBatchHook(t *testing.T, calls <-chan string, want int) map[string]bool {
	t.Helper()
	got := make(map[string]bool)
	deadline := time.After(3 * time.Second)
	for len(got) < want {
		select {
		case v := <-calls:
			got[v] = true
		case <-deadline:
			t.Fatalf("批次钩子未在超时内收满 %d 条，已收到: %v", want, got)
		}
	}
	return got
}

func TestCollectorBatchHookFiresAfterPathMerge(t *testing.T) {
	dir := t.TempDir()
	store := newMockIndexStore()
	c := NewFSCollector(
		NewMetadataWriter(store, &mockSearchCache{}, nil),
		CollectorConfig{BatchDelay: 30 * time.Millisecond, MaxQueueSize: 16},
		nil,
	)

	calls := make(chan string, 16)
	c.SetBatchHook(func(eventType string, path string) {
		calls <- eventType + "|" + filepath.Base(path)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := c.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer func() { _ = c.Stop() }()

	a := filepath.Join(dir, "a.txt")
	b := filepath.Join(dir, "b.md")
	gone := filepath.Join(dir, "gone.txt")
	renamed := filepath.Join(dir, "renamed.txt")
	for _, f := range []string{a, b} {
		if err := os.WriteFile(f, []byte("hello"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	now := time.Now()
	c.OnFileChange(ChangeEvent{Type: EventCreate, Path: a, Timestamp: now})
	// 同一路径的后续事件在批内合并，以最新事件为准 → 台账只应记一次 modified
	c.OnFileChange(ChangeEvent{Type: EventModify, Path: a, Timestamp: now})
	c.OnFileChange(ChangeEvent{Type: EventCreate, Path: b, Timestamp: now})
	c.OnFileChange(ChangeEvent{Type: EventDelete, Path: gone, Timestamp: now})
	c.OnFileChange(ChangeEvent{Type: EventRename, Path: renamed, Timestamp: now})

	got := waitBatchHook(t, calls, 4)

	// 三种落库动作 + 重命名各回调一次，事件名与采集器 switch 使用的类型常量一致
	for _, want := range []string{"modified|a.txt", "created|b.md", "deleted|gone.txt", "renamed|renamed.txt"} {
		if !got[want] {
			t.Errorf("缺少批次钩子回调: %s（实际: %v）", want, got)
		}
	}
	// 被合并掉的 created 不应回调（否则台账会把「新建+修改」重复计数）
	if got["created|a.txt"] {
		t.Errorf("同路径事件应合并为最新一条，不应回调 created|a.txt（实际: %v）", got)
	}
}

func TestCollectorWithoutBatchHookStillFlushes(t *testing.T) {
	dir := t.TempDir()
	store := newMockIndexStore()
	c := NewFSCollector(
		NewMetadataWriter(store, &mockSearchCache{}, nil),
		CollectorConfig{BatchDelay: 20 * time.Millisecond, MaxQueueSize: 8},
		nil,
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := c.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer func() { _ = c.Stop() }()

	f := filepath.Join(dir, "no-hook.txt")
	if err := os.WriteFile(f, []byte("content"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.OnFileChange(ChangeEvent{Type: EventCreate, Path: f, Timestamp: time.Now()})

	deadline := time.Now().Add(2 * time.Second)
	for store.Get(f) == nil {
		if time.Now().After(deadline) {
			t.Fatal("未设置批次钩子时不应影响原有落库链路")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
