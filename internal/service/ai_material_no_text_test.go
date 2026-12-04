package service

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/skills"
)

// writeOOXMLZip 生成最小 OOXML 压缩包（仅指定部件）。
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

// writeZeroPagePDF 生成结构合法、但页面数为 0 的 PDF（等价于扫描件无文字层）。
// 手写 PDF 必须带正确的 xref 偏移，否则解析库会报 malformed。
func writeZeroPagePDF(t *testing.T, path string) {
	t.Helper()
	var buf []byte
	buf = append(buf, "%PDF-1.4\n"...)

	obj1Off := len(buf)
	buf = append(buf, "1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n"...)

	obj2Off := len(buf)
	buf = append(buf, "2 0 obj\n<< /Type /Pages /Kids [] /Count 0 >>\nendobj\n"...)

	xrefOff := len(buf)
	buf = append(buf, fmt.Sprintf(
		"xref\n0 3\n0000000000 65535 f \n%010d 00000 n \n%010d 00000 n \n", obj1Off, obj2Off)...)
	buf = append(buf, fmt.Sprintf(
		"trailer\n<< /Size 3 /Root 1 0 R >>\nstartxref\n%010d\n%%%%EOF\n", xrefOff)...)

	if err := os.WriteFile(path, buf, 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
}

// TestLoadDocumentTextNoTextLayer 扫描件/空文字层 PDF 必须归类为 errNoTextLayer，
// 而不是普通读取失败——调用方据此回诚实说明且不把提示文案写入切片库。
func TestLoadDocumentTextNoTextLayer(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "scan.pdf")
	writeZeroPagePDF(t, path)

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat fixture: %v", err)
	}

	_, err = loadDocumentText(context.Background(), path, info, nil)
	if !errors.Is(err, errNoTextLayer) {
		t.Fatalf("want errNoTextLayer, got %v", err)
	}
}

// TestLoadDocumentTextFallsBackToOfficeSkill 验证基础路由拦截：
// 统一提取层取不到正文（正文部件缺失/为空）时，调度本地读取技能抢救文字，
// 并通过 context 注入的 Handler 上报「调用了哪个技能、正在做什么」。
func TestLoadDocumentTextFallsBackToOfficeSkill(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "合同.docx")
	// 正文部件缺失、文字只存在于页眉：extract 层读不到，技能的 OOXML 容错扫描可抢救。
	writeOOXMLZip(t, path, map[string]string{
		"word/header1.xml": `<?xml version="1.0"?><w:hdr xmlns:w="x"><w:p><w:r><w:t>合同编号 HT-2026-001</w:t></w:r></w:p></w:hdr>`,
	})

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat fixture: %v", err)
	}

	var statuses []string
	ctx := withSkillStatusHandler(context.Background(), func(skillName, detail string) {
		statuses = append(statuses, skillName+"|"+detail)
	})

	text, err := loadDocumentText(ctx, path, info, nil)
	if err != nil {
		t.Fatalf("loadDocumentText: %v", err)
	}
	if !strings.Contains(text, "HT-2026-001") {
		t.Fatalf("技能未读回正文: %q", text)
	}
	if len(statuses) == 0 {
		t.Fatal("技能调用状态未上报")
	}
	want := skills.NameOfficeRead + "|正在本地解析 " + filepath.Base(path)
	if statuses[0] != want {
		t.Fatalf("技能状态 = %q, want %q", statuses[0], want)
	}
}
