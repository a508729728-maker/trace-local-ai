package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// fakeChunkReader 内存版切片库，实现 ChunkReader 端口（P0 §3.5 检索回填）。
type fakeChunkReader struct {
	byFile  map[string][]model.ChunkHit
	global  []model.ChunkHit
	upserts chan []model.ChunkRecord
}

func (f *fakeChunkReader) SearchChunks(string, int) ([]model.ChunkHit, error) {
	return f.global, nil
}

func (f *fakeChunkReader) SearchChunksInFile(fileID, _ string, _ int) ([]model.ChunkHit, error) {
	return f.byFile[fileID], nil
}

func (f *fakeChunkReader) UpsertChunks(_ string, chunks []model.ChunkRecord) (int, error) {
	if f.upserts != nil {
		f.upserts <- chunks
	}
	return len(chunks), nil
}

// 切片库命中时直接回填，不触碰原文件（测试用不存在的路径即可证明）。
func TestMaterialContentWithLocation_PrefersChunks(t *testing.T) {
	const fileID = `C:\docs\novel.pdf`
	reader := &fakeChunkReader{byFile: map[string][]model.ChunkHit{
		fileID: {{ChunkRecord: model.ChunkRecord{
			FileID: fileID, ChunkIndex: 3, Text: "第三章 荒野少年走进了城市", PageNum: 12, Source: "text",
		}}},
	}}
	svc := &AIService{chunkReader: reader}

	content, location, err := svc.materialContentWithLocation(context.Background(), fileID, "荒野", nil)
	if err != nil {
		t.Fatalf("materialContentWithLocation() error = %v", err)
	}
	if !strings.Contains(content, "荒野少年") {
		t.Fatalf("content = %q, want 切片正文", content)
	}
	if location != "第 12 页" {
		t.Fatalf("location = %q, want 第 12 页", location)
	}
}

// 未建切片时回退解析原文件，并把正文懒入库供下次检索命中。
func TestMaterialContentWithLocation_FallbackParsesAndIndexes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(path, []byte(strings.Repeat("本地检索正文段落。", 40)), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	reader := &fakeChunkReader{upserts: make(chan []model.ChunkRecord, 1)}
	svc := &AIService{chunkReader: reader}

	content, location, err := svc.materialContentWithLocation(context.Background(), path, "检索", nil)
	if err != nil {
		t.Fatalf("materialContentWithLocation() error = %v", err)
	}
	if !strings.Contains(content, "本地检索正文") {
		t.Fatalf("content = %q, want 原文件正文", content)
	}
	if location != "" {
		t.Fatalf("location = %q, want empty（纯文本无页码/时间轴）", location)
	}

	select {
	case chunks := <-reader.upserts:
		if len(chunks) == 0 {
			t.Fatal("懒入库切片数 = 0, want > 0")
		}
		if chunks[0].FileID != path || chunks[0].ChunkIndex != 0 {
			t.Fatalf("chunk[0] = %+v, want fileID=%s chunkIndex=0", chunks[0], path)
		}
		if chunks[0].Source != materialChunkSourceText {
			t.Fatalf("chunk[0].Source = %q, want %q", chunks[0].Source, materialChunkSourceText)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("懒入库未在超时内触发")
	}
}

// 30 秒内的画面切片应并入同时段对白切片，超出时间窗的保持独立。
func TestMergeMediaSnippets_MergesFrameWithinWindow(t *testing.T) {
	merged := mergeMediaSnippets([]materialSnippet{
		{text: "这一刻他终于开口", startMs: 30000, endMs: 60000, source: "subtitle"},
		{text: "画面 00:00:35", startMs: 35000, endMs: 35000, source: "frame"},
		{text: "画面 00:05:00", startMs: 300000, endMs: 300000, source: "frame"},
	})

	if len(merged) != 2 {
		t.Fatalf("mergeMediaSnippets() len = %d, want 2", len(merged))
	}
	if !strings.HasPrefix(merged[0].text, "画面 00:00:35 / ") {
		t.Fatalf("merged[0].text = %q, want 画面在前、对白在后", merged[0].text)
	}
	if merged[1].source != "frame" {
		t.Fatalf("merged[1].source = %q, want frame（超出时间窗不合并）", merged[1].source)
	}
}

// 全局切片兜底：同文件多切片聚合成一条来源，纯画面切片不当作素材。
func TestSearchChunksAsMaterials_GroupsByFileAndSkipsFrameOnly(t *testing.T) {
	reader := &fakeChunkReader{global: []model.ChunkHit{
		{ChunkRecord: model.ChunkRecord{FileID: "a.mp4", ChunkIndex: 0, Text: "他推开门走了进去", TSStartMs: 30000, TSEndMs: 60000, Source: "subtitle"}},
		{ChunkRecord: model.ChunkRecord{FileID: "a.mp4", ChunkIndex: 1, Text: "第二段对白", TSStartMs: 60000, TSEndMs: 90000, Source: "subtitle"}},
		{ChunkRecord: model.ChunkRecord{FileID: "b.mp4", ChunkIndex: 0, Text: "画面 00:01:00", TSStartMs: 60000, TSEndMs: 60000, Source: "frame"}},
	}}
	svc := &AIService{chunkReader: reader}

	text, refs := svc.searchChunksAsMaterials(context.Background(), "推开门")
	if len(refs) != 1 || refs[0].SourceFile != "a.mp4" {
		t.Fatalf("refs = %+v, want 仅 a.mp4", refs)
	}
	if !strings.Contains(text, "他推开门走了进去") || !strings.Contains(text, "第二段对白") {
		t.Fatalf("text = %q, want 同文件两条切片都回填", text)
	}
	if strings.Contains(text, "b.mp4") {
		t.Fatalf("text = %q, 纯画面切片不应作为素材", text)
	}
}
