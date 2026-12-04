package service

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// fakeKnowledgeSource 知识库/笔记数据来源替身：按 event 返回预置原始 JSON
type fakeKnowledgeSource struct {
	hooks     map[string][]byte
	appResp   any
	appErr    error
	lastPath  string
	lastEvent string
}

func (f *fakeKnowledgeSource) HasHooks(event string) bool {
	_, ok := f.hooks[event]
	return ok
}

func (f *fakeKnowledgeSource) TriggerHook(event string, params []byte) []byte {
	f.lastEvent = event
	return f.hooks[event]
}

func (f *fakeKnowledgeSource) FetchAppPluginJSON(pluginID, path string, out any) error {
	f.lastPath = path
	if f.appErr != nil {
		return f.appErr
	}
	raw, err := json.Marshal(f.appResp)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

// newPreviewServiceWithSource 构造注入了替身数据源的预览服务
func newPreviewServiceWithSource(src knowledgePreviewSource) *PreviewService {
	svc := NewPreviewService(utils.NewLogger())
	svc.SetKnowledgePreviewSource(src)
	return svc
}

func TestKnowledgeOriginalPath(t *testing.T) {
	cases := []struct {
		name string
		doc  *knowledgeDoc
		want string
	}{
		{"nil 文档", nil, ""},
		{"原件优先", &knowledgeDoc{OriginPath: `D:\a\b.md`, SourcePath: `D:\kb\docs\x.txt`}, `D:\a\b.md`},
		{"回退内部路径", &knowledgeDoc{SourcePath: `D:\kb\docs\x.txt`}, `D:\kb\docs\x.txt`},
		{"全空", &knowledgeDoc{}, ""},
	}
	for _, c := range cases {
		if got := knowledgeOriginalPath(c.doc); got != c.want {
			t.Fatalf("%s: 期望 %q，实际 %q", c.name, c.want, got)
		}
	}
}

func TestKnowledgeMediaBaseDir(t *testing.T) {
	dir := t.TempDir()
	origin := filepath.Join(dir, "notes", "a.md")
	internal := filepath.Join(dir, ".kb", "docs", "x.txt")

	cases := []struct {
		name string
		doc  *knowledgeDoc
		want string
	}{
		{"nil 文档", nil, ""},
		{"文件导入型以内部路径为基准", &knowledgeDoc{FileType: "markdown", SourcePath: internal}, filepath.Join(dir, ".kb", "docs")},
		{"manual 以原件为基准", &knowledgeDoc{FileType: "manual", SourcePath: internal, OriginPath: origin}, filepath.Join(dir, "notes")},
		{"manual 无原件则无基准", &knowledgeDoc{FileType: "manual", SourcePath: internal}, ""},
		{"纯文件名无目录", &knowledgeDoc{FileType: "manual", OriginPath: "a.md"}, ""},
	}
	for _, c := range cases {
		if got := knowledgeMediaBaseDir(c.doc); got != c.want {
			t.Fatalf("%s: 期望 %q，实际 %q", c.name, c.want, got)
		}
	}
}

func TestIsRichPreviewCategory(t *testing.T) {
	rich := []string{"image", "pdf", "office", "mindmap", "adobe"}
	for _, category := range rich {
		if !isRichPreviewCategory(category) {
			t.Fatalf("%s 应为富类型", category)
		}
	}
	for _, category := range []string{"text", "markdown", ""} {
		if isRichPreviewCategory(category) {
			t.Fatalf("%s 不应为富类型", category)
		}
	}
}

func TestKnowledgeDocTitle(t *testing.T) {
	dir := t.TempDir()
	if got := knowledgeDocTitle(nil); got != "知识库文档" {
		t.Fatalf("nil 文档标题异常: %q", got)
	}
	if got := knowledgeDocTitle(&knowledgeDoc{FileName: "季度报告"}); got != "季度报告" {
		t.Fatalf("展示名优先异常: %q", got)
	}
	doc := &knowledgeDoc{
		OriginPath: filepath.Join(dir, "原始名.md"),
		SourcePath: filepath.Join(dir, "内部名.txt"),
	}
	if got := knowledgeDocTitle(doc); got != "原始名" {
		t.Fatalf("原件名次优先异常: %q", got)
	}
	if got := knowledgeDocTitle(&knowledgeDoc{SourcePath: filepath.Join(dir, "内部名.txt")}); got != "内部名" {
		t.Fatalf("内部路径名兜底异常: %q", got)
	}
	if got := knowledgeDocTitle(&knowledgeDoc{}); got != "知识库文档" {
		t.Fatalf("空文档兜底异常: %q", got)
	}
}

func TestMarkdownPreviewData(t *testing.T) {
	content := "# 标题\n\n正文"
	data := markdownPreviewData("文档名", content, `D:\notes`)
	if !data.CanPreview || data.Category != "markdown" || data.Name != "文档名" {
		t.Fatalf("Markdown 预览数据异常: %+v", data)
	}
	if data.Content != content || data.Size != int64(len(content)) || data.MediaBaseDir != `D:\notes` {
		t.Fatalf("Markdown 预览字段异常: %+v", data)
	}
}

func TestGetKnowledgePreviewUsesRichOriginal(t *testing.T) {
	dir := t.TempDir()
	imagePath := filepath.Join(dir, "cover.png")
	if err := os.WriteFile(imagePath, []byte("fake-png"), 0644); err != nil {
		t.Fatalf("准备图片失败: %v", err)
	}
	docs, _ := json.Marshal(map[string]any{
		"documents": []map[string]string{{
			"id":          "doc-1",
			"source_path": imagePath,
			"file_name":   "封面",
		}},
	})
	svc := newPreviewServiceWithSource(&fakeKnowledgeSource{
		hooks: map[string][]byte{plugin.HookRAGGetDocuments: docs},
	})

	data := svc.GetKnowledgePreview("kb-1", "doc-1")
	if !data.CanPreview || data.Category != "image" {
		t.Fatalf("富类型原件应走文件预览: %+v", data)
	}
	if data.Name != "封面" {
		t.Fatalf("预览标题应使用文档展示名: %q", data.Name)
	}
	if data.Content == "" {
		t.Fatalf("图片内容应为 base64")
	}
}

func TestGetKnowledgePreviewFallsBackToMarkdown(t *testing.T) {
	dir := t.TempDir()
	origin := filepath.Join(dir, "notes", "a.md")
	internal := filepath.Join(dir, ".kb", "docs", "x.txt")
	docs, _ := json.Marshal(map[string]any{
		"documents": []map[string]string{{
			"id":          "doc-1",
			"source_path": internal,
			"file_name":   "手动笔记",
			"file_type":   "manual",
			"origin_path": origin,
		}},
	})
	content := "# 标题\n\n![](images/a.png)"
	body, _ := json.Marshal(map[string]string{"content": content})
	svc := newPreviewServiceWithSource(&fakeKnowledgeSource{
		hooks: map[string][]byte{
			plugin.HookRAGGetDocuments:       docs,
			plugin.HookRAGGetDocumentContent: body,
		},
	})

	data := svc.GetKnowledgePreview("kb-1", "doc-1")
	if !data.CanPreview || data.Category != "markdown" {
		t.Fatalf("文本类文档应返回 Markdown 正文: %+v", data)
	}
	if data.Content != content {
		t.Fatalf("正文不一致: %q", data.Content)
	}
	if data.MediaBaseDir != filepath.Join(dir, "notes") {
		t.Fatalf("manual 文档媒体基准应为原件目录: %q", data.MediaBaseDir)
	}
}

func TestGetKnowledgePreviewDegrades(t *testing.T) {
	t.Run("数据源未就绪", func(t *testing.T) {
		svc := NewPreviewService(utils.NewLogger())
		data := svc.GetKnowledgePreview("kb-1", "doc-1")
		if data.CanPreview || !strings.Contains(data.Error, "知识库还没准备好") {
			t.Fatalf("未注入数据源应降级: %+v", data)
		}
	})

	t.Run("插件未运行", func(t *testing.T) {
		svc := newPreviewServiceWithSource(&fakeKnowledgeSource{})
		data := svc.GetKnowledgePreview("kb-1", "doc-1")
		if data.CanPreview || !strings.Contains(data.Error, "智能工坊未运行") {
			t.Fatalf("无 hook 应提示插件未运行: %+v", data)
		}
	})

	t.Run("文档不存在", func(t *testing.T) {
		docs, _ := json.Marshal(map[string]any{"documents": []map[string]string{}})
		svc := newPreviewServiceWithSource(&fakeKnowledgeSource{
			hooks: map[string][]byte{plugin.HookRAGGetDocuments: docs},
		})
		data := svc.GetKnowledgePreview("kb-1", "doc-404")
		if data.CanPreview || !strings.Contains(data.Error, "文档不存在") {
			t.Fatalf("缺失文档应返回可读错误: %+v", data)
		}
	})

	t.Run("正文为空", func(t *testing.T) {
		docs, _ := json.Marshal(map[string]any{
			"documents": []map[string]string{{"id": "doc-1", "file_type": "manual"}},
		})
		body, _ := json.Marshal(map[string]string{"content": "   "})
		svc := newPreviewServiceWithSource(&fakeKnowledgeSource{
			hooks: map[string][]byte{
				plugin.HookRAGGetDocuments:       docs,
				plugin.HookRAGGetDocumentContent: body,
			},
		})
		data := svc.GetKnowledgePreview("kb-1", "doc-1")
		if data.CanPreview || !strings.Contains(data.Error, "正文为空") {
			t.Fatalf("空正文应提示: %+v", data)
		}
	})

	t.Run("正文接口返回业务错误", func(t *testing.T) {
		docs, _ := json.Marshal(map[string]any{
			"documents": []map[string]string{{"id": "doc-1", "file_type": "manual"}},
		})
		body, _ := json.Marshal(map[string]string{"error": "读取失败"})
		svc := newPreviewServiceWithSource(&fakeKnowledgeSource{
			hooks: map[string][]byte{
				plugin.HookRAGGetDocuments:       docs,
				plugin.HookRAGGetDocumentContent: body,
			},
		})
		data := svc.GetKnowledgePreview("kb-1", "doc-1")
		if data.CanPreview || !strings.Contains(data.Error, "读取失败") {
			t.Fatalf("业务错误应透出: %+v", data)
		}
	})
}

func TestGetNotePreview(t *testing.T) {
	t.Run("正常返回 Markdown", func(t *testing.T) {
		src := &fakeKnowledgeSource{appResp: map[string]string{
			"id":      "note-1",
			"title":   "周会记录",
			"content": "- [ ] 待办",
		}}
		svc := newPreviewServiceWithSource(src)
		data := svc.GetNotePreview("note-1")
		if !data.CanPreview || data.Category != "markdown" || data.Name != "周会记录" {
			t.Fatalf("笔记预览异常: %+v", data)
		}
		if !strings.Contains(src.lastPath, "/app/note?id=note-1") {
			t.Fatalf("请求路径异常: %q", src.lastPath)
		}
	})

	t.Run("无标题兜底", func(t *testing.T) {
		svc := newPreviewServiceWithSource(&fakeKnowledgeSource{appResp: map[string]string{"content": "正文"}})
		data := svc.GetNotePreview("note-2")
		if data.Name != "未命名笔记" {
			t.Fatalf("无标题应兜底: %q", data.Name)
		}
	})

	t.Run("插件不可用", func(t *testing.T) {
		svc := newPreviewServiceWithSource(&fakeKnowledgeSource{appErr: errors.New("mgmt endpoint not ready")})
		data := svc.GetNotePreview("note-3")
		if data.CanPreview || !strings.Contains(data.Error, "笔记暂时无法预览") {
			t.Fatalf("插件不可用应降级: %+v", data)
		}
	})
}
