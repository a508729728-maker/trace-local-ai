package service

import (
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// TestKnowledgeItemTitle 搜索结果标题优先级：文档展示标题 > 分块章节标题 > 来源文件名 > 兜底文案
func TestKnowledgeItemTitle(t *testing.T) {
	cases := []struct {
		name string
		meta model.ChunkMeta
		want string
	}{
		{
			name: "manual 文档优先用推送方原标题",
			meta: model.ChunkMeta{
				DocTitle:   "季度复盘：标题显示",
				Title:      "第一节",
				SourceFile: `runtime_cache_rag\kb_1\docs\notes-1730000000000000000.txt`,
			},
			want: "季度复盘：标题显示",
		},
		{
			name: "无 doc_title 时回退到章节标题",
			meta: model.ChunkMeta{
				Title:      "第一节",
				SourceFile: `runtime_cache_rag\kb_1\docs\notes-1730000000000000000.txt`,
			},
			want: "第一节",
		},
		{
			name: "无标题时回退到来源文件名（去扩展名）",
			meta: model.ChunkMeta{
				SourceFile: `D:\docs\架构设计.md`,
			},
			want: "架构设计",
		},
		{
			name: "全空时用兜底文案",
			meta: model.ChunkMeta{},
			want: "知识库文档",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := knowledgeItemTitle(model.Chunk{Metadata: tc.meta})
			if got != tc.want {
				t.Fatalf("knowledgeItemTitle = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestBuildKnowledgeItemPreviewPath 知识库条目的预览目标：取分块来源路径（原件或 KB 正文 txt）
func TestBuildKnowledgeItemPreviewPath(t *testing.T) {
	chunk := model.Chunk{
		ID:      "chunk-1",
		KBID:    "kb-1",
		DocID:   "doc-1",
		Content: "  分布式锁的三种实现  ",
		Metadata: model.ChunkMeta{
			SourceFile: ` D:\docs\架构设计.pdf `,
		},
	}

	item := buildKnowledgeItem(chunk, 0.87)

	if item.Type != model.ItemTypeKnowledge {
		t.Fatalf("Type = %q, want %q", item.Type, model.ItemTypeKnowledge)
	}
	if item.Action != model.ItemActionOpenKnowledge {
		t.Fatalf("Action = %q, want %q", item.Action, model.ItemActionOpenKnowledge)
	}
	if item.Payload != "kb-1|doc-1" {
		t.Fatalf("Payload = %q, want kb-1|doc-1", item.Payload)
	}
	if item.PreviewPath != `D:\docs\架构设计.pdf` {
		t.Fatalf("PreviewPath = %q, want %q", item.PreviewPath, `D:\docs\架构设计.pdf`)
	}
	if item.Score != 0.87 {
		t.Fatalf("Score = %v, want 0.87", item.Score)
	}
}

// TestBuildKnowledgeItemEmptySource 来源路径为空时不产出预览目标（前端回退默认激活）
func TestBuildKnowledgeItemEmptySource(t *testing.T) {
	item := buildKnowledgeItem(model.Chunk{KBID: "kb-1", DocID: "doc-1"}, 0.5)
	if item.PreviewPath != "" {
		t.Fatalf("PreviewPath = %q, want empty", item.PreviewPath)
	}
}
