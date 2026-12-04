package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/event"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// fakeChunkWriter 记录落库内容的假写入端。
type fakeChunkWriter struct {
	mu     sync.Mutex
	chunks map[string][]model.ChunkRecord
}

func (f *fakeChunkWriter) UpsertChunks(fileID string, chunks []model.ChunkRecord) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.chunks == nil {
		f.chunks = make(map[string][]model.ChunkRecord)
	}
	f.chunks[fileID] = append(f.chunks[fileID], chunks...)
	return len(chunks), nil
}

func (f *fakeChunkWriter) snapshot(fileID string) []model.ChunkRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]model.ChunkRecord, len(f.chunks[fileID]))
	copy(out, f.chunks[fileID])
	return out
}

func waitChunkIngest(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}

func TestChunkIngest_Enqueue_Run(t *testing.T) {
	writer := &fakeChunkWriter{}
	svc := NewChunkIngestService(writer, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go svc.Run(ctx)

	svc.Enqueue(event.VectorChunksEvent{
		FileID: "file-1",
		Path:   `D:\docs\a.pdf`,
		Chunks: []model.ChunkRecord{
			{ChunkIndex: 0, Text: "第一片"},
			{ChunkIndex: 1, Text: "第二片"},
		},
	})

	waitChunkIngest(t, 2*time.Second, func() bool { return svc.WrittenChunks() == 2 })

	got := writer.snapshot("file-1")
	if len(got) != 2 {
		t.Fatalf("persisted chunks len = %d, want 2", len(got))
	}
	// 落库时统一覆盖 FileID，生产方留空也不影响键一致性
	if got[0].FileID != "file-1" || got[1].FileID != "file-1" {
		t.Fatalf("persisted FileID = [%q,%q], want file-1", got[0].FileID, got[1].FileID)
	}
	if svc.DroppedBatches() != 0 {
		t.Fatalf("DroppedBatches() = %d, want 0", svc.DroppedBatches())
	}
}

func TestChunkIngest_Enqueue_CopiesBatch(t *testing.T) {
	writer := &fakeChunkWriter{}
	svc := NewChunkIngestService(writer, nil)

	chunks := []model.ChunkRecord{{ChunkIndex: 0, Text: "原始正文"}}
	svc.Enqueue(event.VectorChunksEvent{FileID: "file-1", Chunks: chunks})

	// 入队后修改生产方切片：不应影响已入队数据
	chunks[0].Text = "被篡改"

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go svc.Run(ctx)

	waitChunkIngest(t, 2*time.Second, func() bool { return svc.WrittenChunks() == 1 })

	got := writer.snapshot("file-1")
	if len(got) != 1 || got[0].Text != "原始正文" {
		t.Fatalf("persisted = %+v, want copy of original text", got)
	}
}

func TestChunkIngest_EmptyFileID_Drop(t *testing.T) {
	writer := &fakeChunkWriter{}
	svc := NewChunkIngestService(writer, nil)

	ctx, cancel := context.WithCancel(context.Background())
	go svc.Run(ctx)
	waitChunkIngest(t, 2*time.Second, func() bool { return svc.started.Load() })

	svc.Enqueue(event.VectorChunksEvent{FileID: "   ", Chunks: []model.ChunkRecord{{ChunkIndex: 0, Text: "x"}}})
	svc.Enqueue(event.VectorChunksEvent{FileID: "file-empty", Chunks: nil})

	// 无法直接断言「没发生」，用一次正常的入队作为顺序栅栏
	svc.Enqueue(event.VectorChunksEvent{FileID: "file-ok", Chunks: []model.ChunkRecord{{ChunkIndex: 0, Text: "ok"}}})
	waitChunkIngest(t, 2*time.Second, func() bool { return svc.WrittenChunks() == 1 })

	cancel()
	if !svc.Wait(2 * time.Second) {
		t.Fatal("worker did not stop after cancel")
	}
	if svc.WrittenChunks() != 1 {
		t.Fatalf("WrittenChunks() = %d, want 1 (invalid batches dropped)", svc.WrittenChunks())
	}
	if len(writer.snapshot("   ")) != 0 || len(writer.snapshot("file-empty")) != 0 {
		t.Fatal("invalid batches should not reach writer")
	}
}

func TestChunkIngest_Cancel_Drain(t *testing.T) {
	writer := &fakeChunkWriter{}
	svc := NewChunkIngestService(writer, nil)

	ctx, cancel := context.WithCancel(context.Background())
	go svc.Run(ctx)
	waitChunkIngest(t, 2*time.Second, func() bool { return svc.started.Load() })

	const batches = 10
	for i := 0; i < batches; i++ {
		svc.Enqueue(event.VectorChunksEvent{
			FileID: "file-1",
			Chunks: []model.ChunkRecord{{ChunkIndex: i, Text: "chunk"}},
		})
	}
	cancel()

	if !svc.Wait(3 * time.Second) {
		t.Fatal("worker did not stop after cancel")
	}
	if got := svc.WrittenChunks(); got != batches {
		t.Fatalf("WrittenChunks() = %d, want %d (queued batches must be drained)", got, batches)
	}
}
