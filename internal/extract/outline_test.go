package extract

// outline_test.go 结构化目录特征提取单测（2026-11-07 v2 章节定位增强）。
// 覆盖：DOCX Heading/标题样式/outlineLvl、PPTX 幻灯片标题、PDF 页首行过滤、不支持格式报错。

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/a508729728-maker/trace-local-ai/internal/extract/extracttest"
)

func TestExtractOutlineDocx(t *testing.T) {
	dir := t.TempDir()
	path := extracttest.WriteZip(t, filepath.Join(dir, "doc.docx"), map[string]string{
		"word/document.xml": `<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>
    <w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>系统架构</w:t></w:r></w:p>
    <w:p><w:r><w:t>本系统采用分层架构设计。</w:t></w:r></w:p>
    <w:p><w:pPr><w:pStyle w:val="Heading2"/></w:pPr><w:r><w:t>接入层</w:t></w:r></w:p>
    <w:p><w:pPr><w:pStyle w:val="标题1"/></w:pPr><w:r><w:t>数据模型</w:t></w:r></w:p>
    <w:p><w:pPr><w:outlineLvl w:val="1"/></w:pPr><w:r><w:t>二级大纲兜底</w:t></w:r></w:p>
    <w:p><w:r><w:t>样式后置的标题</w:t></w:r><w:pPr><w:pStyle w:val="heading 3"/></w:pPr></w:p>
    <w:p><w:pPr><w:pStyle w:val="Normal"/></w:pPr><w:r><w:t>普通段落不算标题</w:t></w:r></w:p>
  </w:body>
</w:document>`,
	})

	entries, err := ExtractOutline(context.Background(), path, ".docx")
	if err != nil {
		t.Fatalf("ExtractOutline(docx) failed: %v", err)
	}
	want := []OutlineEntry{
		{Level: 1, Title: "系统架构"},
		{Level: 2, Title: "接入层"},
		{Level: 1, Title: "数据模型"},
		{Level: 2, Title: "二级大纲兜底"},
		{Level: 3, Title: "样式后置的标题"},
	}
	if len(entries) != len(want) {
		t.Fatalf("entries = %v, want %d items", entries, len(want))
	}
	for i, w := range want {
		if entries[i].Level != w.Level || entries[i].Title != w.Title {
			t.Errorf("entries[%d] = {Level:%d Title:%q}, want {Level:%d Title:%q}",
				i, entries[i].Level, entries[i].Title, w.Level, w.Title)
		}
	}
}

// TestExtractOutlineDocxSparse 仅 1 个标题 → 条目不足报错，由调用方降级正则/窗口。
func TestExtractOutlineDocxSparse(t *testing.T) {
	dir := t.TempDir()
	path := extracttest.WriteZip(t, filepath.Join(dir, "doc.docx"), map[string]string{
		"word/document.xml": `<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="w"><w:body>
  <w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>唯一标题</w:t></w:r></w:p>
</w:body></w:document>`,
	})
	if _, err := ExtractOutline(context.Background(), path, ".docx"); err == nil {
		t.Fatal("single heading should report sparse error")
	}
}

func TestExtractOutlinePptx(t *testing.T) {
	dir := t.TempDir()
	path := extracttest.WriteZip(t, filepath.Join(dir, "deck.pptx"), map[string]string{
		"ppt/slides/slide1.xml": `<p:sld xmlns:p="p" xmlns:a="a"><p:cSld><p:txBody><a:p><a:r><a:t>项目立项汇报</a:t></a:r></a:p></p:txBody></p:cSld></p:sld>`,
		"ppt/slides/slide2.xml": `<p:sld xmlns:p="p" xmlns:a="a"><p:cSld><p:txBody><a:p><a:r><a:t></a:t></a:r><a:r><a:t>预算与排期</a:t></a:r></a:p></p:txBody></p:cSld></p:sld>`,
		"ppt/slides/slide3.xml": `<p:sld xmlns:p="p" xmlns:a="a"><p:cSld><p:txBody><a:p><a:r><a:rPr/><a:t>  </a:t></a:r></a:p></p:txBody></p:cSld></p:sld>`,
	})

	entries, err := ExtractOutline(context.Background(), path, ".pptx")
	if err != nil {
		t.Fatalf("ExtractOutline(pptx) failed: %v", err)
	}
	want := []OutlineEntry{
		{Level: 1, Title: "项目立项汇报", Page: 1},
		{Level: 1, Title: "预算与排期", Page: 2},
		{Level: 1, Title: "第 3 页（无标题文本）", Page: 3},
	}
	if len(entries) != len(want) {
		t.Fatalf("entries = %v, want %d items", entries, len(want))
	}
	for i, w := range want {
		if entries[i] != w {
			t.Errorf("entries[%d] = %+v, want %+v", i, entries[i], w)
		}
	}
}

func TestExtractOutlineUnsupported(t *testing.T) {
	if _, err := ExtractOutline(context.Background(), "x.txt", ".txt"); err == nil {
		t.Fatal("unsupported ext should return error")
	}
}

func TestPdfFirstMeaningfulLine(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"\n \n12\n- 13 -\n第14页\n第一章 引言\n正文", "第一章 引言"},
		{"IV\n目录", "目录"},
		{"\n\n  2026  \n", ""},
	}
	for _, c := range cases {
		if got := pdfFirstMeaningfulLine(c.in); got != c.want {
			t.Errorf("pdfFirstMeaningfulLine(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	long := strings.Repeat("长", 70)
	got := pdfFirstMeaningfulLine(long)
	if utf8.RuneCountInString(got) != outlineTitleMaxRunes+1 || !strings.HasSuffix(got, "…") {
		t.Errorf("long line not truncated to %d runes: %d", outlineTitleMaxRunes+1, utf8.RuneCountInString(got))
	}
}
