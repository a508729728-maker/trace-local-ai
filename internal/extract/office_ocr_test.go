package extract

import (
	"archive/zip"
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestExtractDocxEmbeddedImageOCR 验证文档内嵌图片的文字会追加到正文：
// 表格截图/流程图里的型号只能靠 OCR 获得，正文 XML 里只有图片占位符。
func TestExtractDocxEmbeddedImageOCR(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "report.docx")

	imgBytes := makeNoisePNG(t, 240, 240)
	writeZipWithBinary(t, path, map[string][]byte{
		"word/document.xml":     []byte(`<w:document xmlns:w="w"><w:body><w:p><w:r><w:t>年度运维报告</w:t></w:r></w:p></w:body></w:document>`),
		"word/media/image1.png": imgBytes,
	})

	var called int
	content, err := ExtractDocumentTextWithOCR(path, func(imagePath string) (string, error) {
		called++
		if strings.ToLower(filepath.Ext(imagePath)) != ".png" {
			t.Fatalf("OCR input should be normalized PNG, got %s", imagePath)
		}
		return "图内型号 FBVi-2026", nil
	})
	if err != nil {
		t.Fatalf("ExtractDocumentTextWithOCR failed: %v", err)
	}
	if called == 0 {
		t.Fatal("embedded image was not sent to OCR")
	}
	for _, want := range []string{"年度运维报告", "图内型号 FBVi-2026"} {
		if !strings.Contains(content, want) {
			t.Errorf("content missing %q: %q", want, content)
		}
	}
}

// TestExtractDocxEmbeddedImageWithoutOCR 无 OCR 能力时行为与旧版一致（只取正文）。
func TestExtractDocxEmbeddedImageWithoutOCR(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plain.docx")
	writeZipWithBinary(t, path, map[string][]byte{
		"word/document.xml":     []byte(`<w:document xmlns:w="w"><w:body><w:p><w:r><w:t>只有正文</w:t></w:r></w:p></w:body></w:document>`),
		"word/media/image1.png": makeNoisePNG(t, 240, 240),
	})

	content, err := ExtractDocumentTextWithOCR(path, nil)
	if err != nil {
		t.Fatalf("extract without OCR failed: %v", err)
	}
	if !strings.Contains(content, "只有正文") {
		t.Errorf("content missing body text: %q", content)
	}
}

// makeNoisePNG 生成噪声图（避免纯色被 PNG 高度压缩后低于最小体积阈值）。
func makeNoisePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	seed := uint32(2463534242)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			seed ^= seed << 13
			seed ^= seed >> 17
			seed ^= seed << 5
			img.Set(x, y, color.RGBA{R: uint8(seed), G: uint8(seed >> 8), B: uint8(seed >> 16), A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode test png: %v", err)
	}
	return buf.Bytes()
}

// writeZipWithBinary 写一个含二进制条目的 zip（extracttest.WriteZip 只支持文本）。
func writeZipWithBinary(t *testing.T, path string, entries map[string][]byte) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	zw := zip.NewWriter(f)
	for name, data := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create zip entry %s: %v", name, err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatalf("write zip entry %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close file: %v", err)
	}
}
