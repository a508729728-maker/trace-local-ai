package plugin

import (
	"strings"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/event"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

type fakeFileChunkSink struct {
	events []event.VectorChunksEvent
}

func (f *fakeFileChunkSink) PublishFileChunks(ev event.VectorChunksEvent) error {
	f.events = append(f.events, ev)
	return nil
}

// TestParentRPCPushFileChunksBoundaries 锁定切片上报的边界：
// token 校验 + vector 白名单 + fileID 非空 + 单批条数/字节限流 + FileID 服务端覆盖。
func TestParentRPCPushFileChunksBoundaries(t *testing.T) {
	sink := &fakeFileChunkSink{}
	svc := &ParentRPCService{
		tokens:  map[string]bool{"tok": true},
		manager: &Manager{fileChunkSink: sink},
	}

	newArgs := func() *PushFileChunksArgs {
		return &PushFileChunksArgs{
			Token:  "tok",
			Plugin: "vector",
			FileID: `C:\docs\标书.pdf`,
			Path:   `C:\docs\标书.pdf`,
			Chunks: []model.ChunkRecord{
				{ChunkIndex: 0, Text: "第一段"},
				{ChunkIndex: 1, Text: "第二段", PageNum: 3},
			},
		}
	}
	var reply PushFileChunksReply

	args := newArgs()
	args.Token = "bad"
	if err := svc.PushFileChunks(args, &reply); err == nil {
		t.Fatal("invalid token should be rejected")
	}

	args = newArgs()
	args.Plugin = "pickup"
	if err := svc.PushFileChunks(args, &reply); err == nil {
		t.Fatal("non-vector plugin should be rejected")
	}

	args = newArgs()
	args.FileID = "  "
	if err := svc.PushFileChunks(args, &reply); err == nil {
		t.Fatal("empty file id should be rejected")
	}

	args = newArgs()
	args.Chunks = make([]model.ChunkRecord, maxChunkUploadBatch+1)
	if err := svc.PushFileChunks(args, &reply); err == nil {
		t.Fatal("oversized batch should be rejected")
	}

	args = newArgs()
	args.Chunks = []model.ChunkRecord{{ChunkIndex: 0, Text: strings.Repeat("x", maxChunkUploadBytes+1)}}
	if err := svc.PushFileChunks(args, &reply); err == nil {
		t.Fatal("oversized batch bytes should be rejected")
	}

	args = newArgs()
	for i := range args.Chunks {
		args.Chunks[i].FileID = "forged"
	}
	if err := svc.PushFileChunks(args, &reply); err != nil {
		t.Fatalf("PushFileChunks: %v", err)
	}
	if reply.Accepted != 2 {
		t.Fatalf("accepted = %d, want 2", reply.Accepted)
	}
	if len(sink.events) != 1 {
		t.Fatalf("published events = %d, want 1", len(sink.events))
	}
	ev := sink.events[0]
	if ev.FileID != args.FileID {
		t.Fatalf("event file id = %q, want %q", ev.FileID, args.FileID)
	}
	for i, c := range ev.Chunks {
		if c.FileID != args.FileID {
			t.Fatalf("chunk %d file id = %q, want server-side override", i, c.FileID)
		}
	}
}

// TestParentRPCPushFileChunksSinkMissing 未注入切片写入端时返回失败（插件只告警）。
func TestParentRPCPushFileChunksSinkMissing(t *testing.T) {
	svc := &ParentRPCService{
		tokens:  map[string]bool{"tok": true},
		manager: &Manager{},
	}
	args := &PushFileChunksArgs{
		Token:  "tok",
		Plugin: "vector",
		FileID: "a.pdf",
		Chunks: []model.ChunkRecord{{ChunkIndex: 0, Text: "x"}},
	}
	var reply PushFileChunksReply
	if err := svc.PushFileChunks(args, &reply); err == nil {
		t.Fatal("missing sink should be reported")
	}
}
