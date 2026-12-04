package extract

// 扫描版 PDF 的页面图抽取与 OCR 兜底测试。
// 不依赖真实 PDF 渲染库：夹具是把内存生成的 JPEG 直接嵌进 PDF 字节流，
// 模拟"整页为 JPEG"的扫描件。夹具实现见 extracttest 包（与 embed 侧共用）。

import (
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/extract/extracttest"
)

// TestJpegExtent 验证按 JPEG 段结构定位 EOI（不被尾随垃圾或内部缩略图误导）。
func TestJpegExtent(t *testing.T) {
	j := extracttest.MakeJPEG(t, 500, 600)
	if n := jpegExtent(j); n != len(j) {
		t.Fatalf("jpegExtent = %d, want %d", n, len(j))
	}
	if n := jpegExtent(append(append([]byte{}, j...), []byte("trailing garbage")...)); n != len(j) {
		t.Fatalf("jpegExtent with trailing bytes = %d, want %d", n, len(j))
	}
	if n := jpegExtent(j[:len(j)/2]); n != 0 {
		t.Fatalf("truncated jpeg extent = %d, want 0", n)
	}
}

// TestExtractPdfPageImages 验证页面图抽取、尺寸过滤与去重。
func TestExtractPdfPageImages(t *testing.T) {
	big := extracttest.MakeJPEG(t, 500, 600)
	small := extracttest.MakeJPEG(t, 100, 120) // 低于 minOCRImageSide，应被过滤

	pdf := extracttest.ScannedPDF(big, small, big) // 第三张与第一张重复
	images := extractPdfPageImages(pdf, maxPdfOCRPages)
	if len(images) != 1 {
		t.Fatalf("images = %d, want 1 (small filtered, duplicate merged)", len(images))
	}
	if images[0].width != 500 || images[0].height != 600 {
		t.Fatalf("image size = %dx%d, want 500x600", images[0].width, images[0].height)
	}
}

// TestWriteOCRImagePNG 验证页面图转 PNG：小图保持原尺寸，超长边缩到上限。
func TestWriteOCRImagePNG(t *testing.T) {
	j := extracttest.MakeJPEG(t, 500, 600)
	path, err := writeOCRImagePNG(j, 500, 600)
	if err != nil {
		t.Fatalf("writeOCRImagePNG: %v", err)
	}
	defer os.Remove(path)

	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open png: %v", err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatalf("decode png: %v", err)
	}
	if got := img.Bounds().Size(); got.X != 500 || got.Y != 600 {
		t.Fatalf("png size = %v, want 500x600", got)
	}
}

// TestWriteOCRImagePNGResize 验证超过 maxOCRImageSide 的页面图等比缩小。
func TestWriteOCRImagePNGResize(t *testing.T) {
	j := extracttest.MakeJPEG(t, 2000, 1000)
	path, err := writeOCRImagePNG(j, 2000, 1000)
	if err != nil {
		t.Fatalf("writeOCRImagePNG: %v", err)
	}
	defer os.Remove(path)

	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open png: %v", err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatalf("decode png: %v", err)
	}
	if got := img.Bounds().Size(); got.X != maxOCRImageSide || got.Y != maxOCRImageSide/2 {
		t.Fatalf("png size = %v, want %dx%d", got, maxOCRImageSide, maxOCRImageSide/2)
	}
}

// TestOCRScannedPdf 验证扫描件走注入的 OCR 引擎，且临时 PNG 用后即删。
func TestOCRScannedPdf(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "scan.pdf")
	if err := os.WriteFile(path, extracttest.ScannedPDF(extracttest.MakeJPEG(t, 500, 600)), 0644); err != nil {
		t.Fatalf("write pdf: %v", err)
	}

	var seen []string
	ocr := func(p string) (string, error) {
		seen = append(seen, p)
		f, err := os.Open(p)
		if err != nil {
			return "", err
		}
		defer f.Close()
		if _, err := png.Decode(f); err != nil {
			t.Errorf("ocr input must be a valid PNG: %v", err)
		}
		return "识别出的扫描文本", nil
	}

	text, err := ocrScannedPdf(path, "", ocr)
	if err != nil {
		t.Fatalf("ocrScannedPdf: %v", err)
	}
	if !strings.Contains(text, "识别出的扫描文本") {
		t.Fatalf("ocr text mismatch: %q", text)
	}
	if len(seen) != 1 {
		t.Fatalf("ocr called %d times, want 1", len(seen))
	}
	if _, err := os.Stat(seen[0]); !os.IsNotExist(err) {
		t.Errorf("temp png should be removed after OCR, stat err = %v", err)
	}
}

// TestOCRScannedPdfUnavailable 验证无 OCR 能力 / 识别为空时返回 ErrDocNoText。
func TestOCRScannedPdfUnavailable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "scan.pdf")
	if err := os.WriteFile(path, extracttest.ScannedPDF(extracttest.MakeJPEG(t, 500, 600)), 0644); err != nil {
		t.Fatalf("write pdf: %v", err)
	}

	if _, err := ocrScannedPdf(path, "", nil); !errors.Is(err, ErrDocNoText) {
		t.Fatalf("nil ocr: want ErrDocNoText, got %v", err)
	}
	empty := func(string) (string, error) { return "   ", nil }
	if _, err := ocrScannedPdf(path, "", empty); !errors.Is(err, ErrDocNoText) {
		t.Fatalf("empty ocr: want ErrDocNoText, got %v", err)
	}
}

// TestOCRScannedPdfNoPageImage 验证无内嵌 JPEG 的 PDF 维持文件名索引。
func TestOCRScannedPdfNoPageImage(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vector.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.4\n1 0 obj<<>>endobj\n%%EOF\n"), 0644); err != nil {
		t.Fatalf("write pdf: %v", err)
	}
	called := false
	ocr := func(string) (string, error) {
		called = true
		return "不应被调用", nil
	}
	if _, err := ocrScannedPdf(path, "", ocr); !errors.Is(err, ErrDocNoText) {
		t.Fatalf("want ErrDocNoText, got %v", err)
	}
	if called {
		t.Error("ocr should not be called when no page image found")
	}
}
