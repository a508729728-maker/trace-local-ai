package skills

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeOOXMLZip 生成只含文本部件的最小 OOXML 压缩包（用于验证纯本地解析）。
func writeOOXMLZip(t *testing.T, path string, entries map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	defer f.Close()

	zw := zip.NewWriter(f)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create entry %s: %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("write entry %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
}

func TestOfficeReadSkillReadsDocx(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "合同.docx")
	writeOOXMLZip(t, path, map[string]string{
		"word/document.xml": `<?xml version="1.0"?><w:document xmlns:w="x"><w:body>` +
			`<w:p><w:r><w:t>合同金额</w:t></w:r><w:r><w:t> 100 万元</w:t></w:r></w:p>` +
			`</w:body></w:document>`,
	})

	text, err := (&OfficeReadSkill{}).Execute(context.Background(), path)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(text, "合同金额") || !strings.Contains(text, "100 万元") {
		t.Fatalf("正文提取异常: %q", text)
	}
}

func TestScanOOXMLTextSharedStrings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "报表.xlsx")
	writeOOXMLZip(t, path, map[string]string{
		"xl/sharedStrings.xml": `<?xml version="1.0"?><sst><si><t>季度报表</t></si><si><t>销售额 &amp; 毛利</t></si></sst>`,
	})

	text, err := scanOOXMLText(context.Background(), path)
	if err != nil {
		t.Fatalf("scanOOXMLText: %v", err)
	}
	if !strings.Contains(text, "季度报表") || !strings.Contains(text, "销售额 & 毛利") {
		t.Fatalf("共享字符串提取异常: %q", text)
	}
}

func TestOfficeReadSkillMissingFile(t *testing.T) {
	_, err := (&OfficeReadSkill{}).Execute(context.Background(), filepath.Join(t.TempDir(), "none.docx"))
	if err == nil {
		t.Fatal("want error for missing file")
	}
}

func TestRegistryDefaultAndMissing(t *testing.T) {
	reg := Default()
	if _, ok := reg.Get(NameOfficeRead); !ok {
		t.Fatalf("内置技能 %s 未注册", NameOfficeRead)
	}
	if names := reg.Names(); len(names) != 1 || names[0] != NameOfficeRead {
		t.Fatalf("Names = %v", names)
	}
	if _, err := reg.Execute(context.Background(), "not_exists", "x"); err == nil {
		t.Fatal("未注册技能应返回错误")
	}
}
