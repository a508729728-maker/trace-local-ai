package extract

// 办公文档内嵌图片 OCR：docx/xlsx/pptx/odt 的媒体目录里常放表格截图、流程图、
// 扫描插页——正文 XML 只有图占位符，文字全在图里。此处抽取这些图片走同一个
// OCR 引擎，识别结果追加到正文，使"文档里明明有这行字却搜不到"不再发生。
//
// 约束：只取常见位图（jpg/png/gif）、限制图片数量与总耗时；OCR 不可用或图不可解码时
// 静默跳过，绝不影响正文提取结果。

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image"
	_ "image/gif"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	xdraw "golang.org/x/image/draw"
)

const (
	// maxOfficeOCRImages 单文档最多识别图片数（超出不进入索引，控制耗时）
	maxOfficeOCRImages = 8
	// minOfficeOCRImageBytes 小于该体积的图片多为图标/项目符号，跳过
	minOfficeOCRImageBytes = 6 << 10
	// maxOfficeOCRImageBytes 单张图片解压上限
	maxOfficeOCRImageBytes = 20 << 20
	// minOfficeOCRImageSide 有效图片最短边（过滤小图标与装饰线）
	minOfficeOCRImageSide = 160
	// officeOCRTimeBudget 单文档 OCR 总耗时预算
	officeOCRTimeBudget = 20 * time.Second
)

// ocrOfficePackageImages 识别办公包内媒体图片的文字；无 OCR 或无可识别图片时返回空串。
func ocrOfficePackageImages(zr *zip.ReadCloser, ocr OCRFunc) string {
	if zr == nil || ocr == nil {
		return ""
	}
	deadline := time.Now().Add(officeOCRTimeBudget)
	var sb strings.Builder
	recognized := 0
	for _, f := range zr.File {
		if recognized >= maxOfficeOCRImages || time.Now().After(deadline) {
			break
		}
		if f.FileInfo().IsDir() || !isOfficeOCRImageEntry(f.Name) {
			continue
		}
		if f.UncompressedSize64 < minOfficeOCRImageBytes || f.UncompressedSize64 > maxOfficeOCRImageBytes {
			continue
		}
		data, err := readZipEntryLimited(f, maxOfficeOCRImageBytes)
		if err != nil {
			continue
		}
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width < minOfficeOCRImageSide || cfg.Height < minOfficeOCRImageSide {
			continue
		}
		img, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			continue
		}
		pngPath, err := writeOCRImageFromImage(img)
		if err != nil {
			continue
		}
		text, rerr := ocr(pngPath)
		_ = os.Remove(pngPath)
		if rerr != nil {
			continue
		}
		if s := strings.TrimSpace(text); s != "" {
			sb.WriteString(s)
			sb.WriteString("\n")
			recognized++
			if sb.Len() >= maxExtractedTextBytes {
				break
			}
		}
	}
	return strings.TrimSpace(sb.String())
}

// isOfficeOCRImageEntry 是否办公包媒体目录下的常见位图。
func isOfficeOCRImageEntry(name string) bool {
	n := strings.ToLower(name)
	if !IsOfficeMediaEntry(n) {
		return false
	}
	switch strings.ToLower(filepath.Ext(n)) {
	case ".jpg", ".jpeg", ".png", ".gif":
		return true
	default:
		return false
	}
}

// readZipEntryLimited 读取单 entry（带体积上限，防止头部声明与实际解压量不符）。
func readZipEntryLimited(f *zip.File, limit int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(io.LimitReader(rc, limit)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// writeOCRImageFromImage 把图片统一转成 PNG 临时文件（必要时缩小），返回路径。
func writeOCRImageFromImage(img image.Image) (string, error) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	maxSide := w
	if h > maxSide {
		maxSide = h
	}
	if maxSide > maxOCRImageSide {
		scale := float64(maxOCRImageSide) / float64(maxSide)
		nw, nh := int(float64(w)*scale), int(float64(h)*scale)
		if nw < 1 {
			nw = 1
		}
		if nh < 1 {
			nh = 1
		}
		dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, b, xdraw.Over, nil)
		img = dst
	}

	f, err := os.CreateTemp("", "hechugui-ocr-*.png")
	if err != nil {
		return "", err
	}
	name := f.Name()
	if err := png.Encode(f, img); err != nil {
		f.Close()
		_ = os.Remove(name)
		return "", fmt.Errorf("encode ocr image: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}
