// Package extracttest 提供办公文档与扫描件提取测试的共享夹具。
//
// 非测试包：extract 与 embed 两侧测试都要用这几份夹具，集中一份避免重复实现。
package extracttest

import (
	"archive/zip"
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

// BuildDocx 构造一个最小 .docx（word/document.xml 含两段中文文本）
func BuildDocx(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "test_doc.docx")

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("word/document.xml")
	if err != nil {
		t.Fatalf("create document.xml: %v", err)
	}
	xml := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>
    <w:p><w:r><w:t>自动混合搜索方案文档</w:t></w:r></w:p>
    <w:p><w:r><w:t>该文档描述混合检索与向量检索的权重配置</w:t></w:r></w:p>
  </w:body>
</w:document>`
	if _, err := w.Write([]byte(xml)); err != nil {
		t.Fatalf("write document.xml: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0644); err != nil {
		t.Fatalf("write docx: %v", err)
	}
	return path
}

// WriteZip 按 entry→content 构造 zip 文件（测试夹具）。
func WriteZip(t *testing.T, path string, entries map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

// MakeJPEG 生成指定尺寸的 JPEG（带棋盘格纹理，便于验证解码与缩放）。
func MakeJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y += 16 {
		for x := 0; x < w; x += 16 {
			c := color.RGBA{R: uint8(x), G: uint8(y), B: 128, A: 255}
			for dy := 0; dy < 8 && y+dy < h; dy++ {
				for dx := 0; dx < 8 && x+dx < w; dx++ {
					img.Set(x+dx, y+dy, c)
				}
			}
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	return buf.Bytes()
}

// ScannedPDF 把 JPEG 原始字节裹进最小 PDF 外壳。
func ScannedPDF(jpegs ...[]byte) []byte {
	out := []byte("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	for _, j := range jpegs {
		out = append(out, []byte("4 0 obj\n<< /Type /XObject /Subtype /Image /Filter /DCTDecode >>\nstream\n")...)
		out = append(out, j...)
		out = append(out, []byte("\nendstream\nendobj\n")...)
	}
	return append(out, []byte("trailer\n<< /Root 1 0 R >>\n%%EOF\n")...)
}
