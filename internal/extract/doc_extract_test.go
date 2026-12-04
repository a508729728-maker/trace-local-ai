package extract

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/a508729728-maker/trace-local-ai/internal/extract/extracttest"
)

func TestExtractDocxText(t *testing.T) {
	dir := t.TempDir()
	path := extracttest.BuildDocx(t, dir)

	content, err := extractDocxText(path)
	if err != nil {
		t.Fatalf("extractDocxText failed: %v", err)
	}
	for _, want := range []string{"自动混合搜索方案文档", "混合检索与向量检索"} {
		if !strings.Contains(content, want) {
			t.Errorf("extracted content missing %q: %q", want, content)
		}
	}
}

// TestExtractXlsxText 验证 sharedStrings + worksheet 单元格文本提取。
func TestExtractXlsxText(t *testing.T) {
	dir := t.TempDir()
	path := extracttest.WriteZip(t, filepath.Join(dir, "report.xlsx"), map[string]string{
		"xl/sharedStrings.xml": `<?xml version="1.0" encoding="UTF-8"?>
<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
  <si><t>2026年度报表</t></si>
  <si><t>华东区销售额</t></si>
</sst>`,
		"xl/worksheets/sheet1.xml": `<?xml version="1.0" encoding="UTF-8"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
  <sheetData>
    <row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c></row>
    <row r="2"><c r="A2" t="inlineStr"><is><t>备注：含 inline 文本</t></is></c><c r="B2"><v>1234.5</v></c></row>
  </sheetData>
</worksheet>`,
	})

	content, err := extractDocText(path)
	if err != nil {
		t.Fatalf("extractDocText(xlsx) failed: %v", err)
	}
	for _, want := range []string{"2026年度报表", "华东区销售额", "备注：含 inline 文本", "1234.5"} {
		if !strings.Contains(content, want) {
			t.Errorf("xlsx content missing %q: %q", want, content)
		}
	}
}

// TestExtractPptxText 验证 slides/*.xml 文本提取与段落换行。
func TestExtractPptxText(t *testing.T) {
	dir := t.TempDir()
	path := extracttest.WriteZip(t, filepath.Join(dir, "deck.pptx"), map[string]string{
		"ppt/slides/slide2.xml": `<p:sld xmlns:p="p" xmlns:a="a">
  <a:p><a:r><a:t>第二页：检索架构</a:t></a:r></a:p>
</p:sld>`,
		"ppt/slides/slide1.xml": `<p:sld xmlns:p="p" xmlns:a="a">
  <a:p><a:r><a:t>第一页：混合搜索</a:t></a:r></a:p>
  <a:p><a:r><a:t>向量权重配置说明</a:t></a:r></a:p>
</p:sld>`,
	})

	content, err := extractDocText(path)
	if err != nil {
		t.Fatalf("extractDocText(pptx) failed: %v", err)
	}
	for _, want := range []string{"第一页：混合搜索", "向量权重配置说明", "第二页：检索架构"} {
		if !strings.Contains(content, want) {
			t.Errorf("pptx content missing %q: %q", want, content)
		}
	}
	// 按 slide 序号自然排序：第一页应在第二页之前
	if strings.Index(content, "第一页") > strings.Index(content, "第二页") {
		t.Errorf("slides should be ordered naturally, got: %q", content)
	}
}

// TestExtractOdfText 验证 odt/ods/odp 的 content.xml 提取。
func TestExtractOdfText(t *testing.T) {
	for _, ext := range []string{".odt", ".ods", ".odp"} {
		dir := t.TempDir()
		path := extracttest.WriteZip(t, filepath.Join(dir, "doc"+ext), map[string]string{
			"content.xml": `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="o" xmlns:text="t">
  <office:body><office:text>
    <text:h>开放文档标题</text:h>
    <text:p>正文段落内容</text:p>
    <text:p>表格单元格里的<text:tab/>关键词</text:p>
  </office:text></office:body>
</office:document-content>`,
		})
		content, err := extractDocText(path)
		if err != nil {
			t.Fatalf("extractDocText(%s) failed: %v", ext, err)
		}
		for _, want := range []string{"开放文档标题", "正文段落内容", "关键词"} {
			if !strings.Contains(content, want) {
				t.Errorf("%s content missing %q: %q", ext, want, content)
			}
		}
	}
}

// TestExtractWpsOLEFilenameOnly 验证无法识别内部流的 OLE 容器（WPS/ET/DPS）
// 返回 filename_only 标记（不打 Warn）。夹具必须是结构合法的 CFB，
// 否则会走"容器损坏"的 parse_failed 路径。
func TestExtractWpsOLEFilenameOnly(t *testing.T) {
	for _, ext := range []string{".wps", ".et", ".dps"} {
		dir := t.TempDir()
		path := writeTestCFBFile(t, dir, "legacy"+ext, []testCFBStream{
			{name: "Contents", data: []byte("unknown legacy payload")},
		})
		_, err := extractDocText(path)
		if !errors.Is(err, ErrDocFilenameOnly) {
			t.Errorf("%s should be filename_only, got err=%v", ext, err)
		}
		if got := ExtractStatusFromError(err); got != ExtractStatusFilenameOnly {
			t.Errorf("%s status = %s, want filename_only", ext, got)
		}
	}
}

// TestExtractOoxmlOLEEncrypted 验证 docx/xlsx/pptx 的 OLE 容器按加密文档处理。
func TestExtractOoxmlOLEEncrypted(t *testing.T) {
	for _, ext := range []string{".docx", ".xlsx", ".pptx"} {
		dir := t.TempDir()
		path := filepath.Join(dir, "locked"+ext)
		hdr := []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1, 0x00, 0x00}
		if err := os.WriteFile(path, hdr, 0644); err != nil {
			t.Fatalf("write ole stub: %v", err)
		}
		_, err := extractDocText(path)
		if !errors.Is(err, ErrDocEncrypted) {
			t.Errorf("%s should be encrypted, got err=%v", ext, err)
		}
		if got := ExtractStatusFromError(err); got != ExtractStatusEncrypted {
			t.Errorf("%s status = %s, want encrypted", ext, got)
		}
	}
}

// TestExtractCorruptZipExplicitError 验证损坏 zip 返回明确错误（parse_failed），不静默回退。
func TestExtractCorruptZipExplicitError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "broken.xlsx")
	if err := os.WriteFile(path, append([]byte{'P', 'K', 0x03, 0x04}, []byte("not a real zip payload")...), 0644); err != nil {
		t.Fatalf("write corrupt zip: %v", err)
	}
	_, err := extractDocText(path)
	if err == nil {
		t.Fatal("corrupt zip should return error")
	}
	if IsFilenameOnlyError(err) {
		t.Errorf("corrupt zip must not be treated as filename_only: %v", err)
	}
	if got := ExtractStatusFromError(err); got != ExtractStatusParseFailed {
		t.Errorf("status = %s, want parse_failed", got)
	}
}

// TestTextLimiterTruncation 验证正文硬上限按字符量截断且不产生非法 UTF-8。
func TestTextLimiterTruncation(t *testing.T) {
	lim := &textLimiter{}
	lim.write(strings.Repeat("中", maxExtractedTextBytes/3+10))
	if lim.buf.Len() > maxExtractedTextBytes {
		t.Errorf("text exceeds cap: %d > %d", lim.buf.Len(), maxExtractedTextBytes)
	}
	if !utf8.ValidString(lim.buf.String()) {
		t.Error("truncated text must remain valid UTF-8")
	}
	if !lim.full() {
		t.Error("limiter should report full after reaching cap")
	}
}
