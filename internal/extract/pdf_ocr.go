package extract

// 扫描版 PDF 的 OCR 兜底：PDF 无文本层时，从文件里抽取整页内嵌 JPEG
// （DCTDecode 流即原始 JPEG 字节），转成 PNG 后交给调用方注入的 OCR 引擎。
//
// 设计取舍：
//   - 不引入 PDF 渲染库（避免 15MB pdfium 与 cgo 绑定）：只支持整页图为 JPEG 的扫描件，
//     JPX/JBIG2/CCITT 等少见编码跳过并继续，抽不到可用图则维持文件名索引；
//   - OCR 引擎由调用方注入（插件侧走主程序本地 PaddleOCR，未就绪自动回退云端 vision）；
//   - 页数上限 8 页、总耗时预算 55s，避免单文件把异步队列的 90s 提取窗口吃满。

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	xdraw "golang.org/x/image/draw"
)

const (
	// minPdfTextLayerRunes 文本层少于该字符数视为扫描件，触发 OCR
	minPdfTextLayerRunes = 20
	// maxPdfOCRPages 单文件最多 OCR 页数（超出部分不进入索引）
	maxPdfOCRPages = 8
	// maxPdfOCRScanBytes 参与图像抽取扫描的 PDF 体积上限（扫描件通常远小于此）
	maxPdfOCRScanBytes = 64 << 20
	// minOCRImageSide 有效页面图的最短边（过滤图标/缩略图）
	minOCRImageSide = 400
	// maxOCRImageSide 送 OCR 前的最长边（限制 PNG 体积与推理耗时）
	maxOCRImageSide = 1600
	// pdfOCRTimeBudget 单文件 OCR 总耗时预算（异步队列窗口 90s 内的安全值）
	pdfOCRTimeBudget = 55 * time.Second
)

// pdfImage 抽取到的页面图（JPEG 原始字节 + 尺寸）
type pdfImage struct {
	data   []byte
	width  int
	height int
}

// extractPdfTextWithOCR 先取文本层；文本层过少时尝试页面图 OCR。
func extractPdfTextWithOCR(path string, ocr OCRFunc) (string, error) {
	text, textErr := extractPdfText(path)
	if utf8.RuneCountInString(strings.TrimSpace(text)) >= minPdfTextLayerRunes {
		return text, nil
	}
	ocrText, ocrErr := ocrScannedPdf(path, text, ocr)
	if strings.TrimSpace(ocrText) != "" {
		return ocrText, nil
	}
	if textErr != nil {
		return "", textErr
	}
	if ocrErr != nil {
		return "", ocrErr
	}
	return "", ErrDocNoText
}

// ocrScannedPdf 抽取页面图并逐张识别；不可用时返回 ErrDocNoText（维持文件名索引）。
func ocrScannedPdf(path, textLayer string, ocr OCRFunc) (string, error) {
	if ocr == nil {
		return "", ErrDocNoText
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.Size() > maxPdfOCRScanBytes {
		return "", ErrDocNoText
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	images := extractPdfPageImages(data, maxPdfOCRPages)
	if len(images) == 0 {
		return "", ErrDocNoText
	}

	var sb strings.Builder
	if t := strings.TrimSpace(textLayer); t != "" {
		sb.WriteString(t)
		sb.WriteString("\n")
	}
	deadline := time.Now().Add(pdfOCRTimeBudget)
	recognized := 0
	for _, im := range images {
		if time.Now().After(deadline) {
			break
		}
		pngPath, perr := writeOCRImagePNG(im.data, im.width, im.height)
		if perr != nil {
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
		}
		if sb.Len() >= maxExtractedTextBytes {
			break
		}
	}
	out := strings.TrimSpace(sb.String())
	if out == "" || recognized == 0 {
		return "", ErrDocNoText
	}
	if len(out) > maxExtractedTextBytes {
		out = trimTrailingPartialString(out[:maxExtractedTextBytes])
	}
	return out, nil
}

// extractPdfPageImages 在 PDF 字节流中定位内嵌 JPEG 页面图（按尺寸过滤 + 去重）。
func extractPdfPageImages(data []byte, maxImages int) []pdfImage {
	var out []pdfImage
	for i := 0; i+3 < len(data) && len(out) < maxImages; i++ {
		if data[i] != 0xFF || data[i+1] != 0xD8 || data[i+2] != 0xFF {
			continue
		}
		n := jpegExtent(data[i:])
		if n <= 0 {
			continue
		}
		extent := data[i : i+n]
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(extent))
		if err != nil || cfg.Width < minOCRImageSide || cfg.Height < minOCRImageSide {
			i += n - 1
			continue
		}
		if !isDuplicateImage(out, extent) {
			out = append(out, pdfImage{data: extent, width: cfg.Width, height: cfg.Height})
		}
		i += n - 1
	}
	return out
}

// isDuplicateImage 同一张图可能被多个页面对象引用：按长度 + 头部字节去重。
func isDuplicateImage(existing []pdfImage, data []byte) bool {
	head := 32
	if len(data) < head {
		head = len(data)
	}
	for _, e := range existing {
		if len(e.data) != len(data) {
			continue
		}
		if head == 0 || bytes.Equal(e.data[:head], data[:head]) {
			return true
		}
	}
	return false
}

// jpegExtent 从 SOI 开始按段推进定位 EOI，返回含 EOI 的完整长度（0 表示不完整/非法）。
// 不能简单搜索 FFD9：EXIF 缩略图内部也含 EOI，会截断主图。
func jpegExtent(b []byte) int {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return 0
	}
	pos := 2
	for pos+1 < len(b) {
		if b[pos] != 0xFF {
			return 0
		}
		for pos+1 < len(b) && b[pos+1] == 0xFF {
			pos++
		}
		if pos+1 >= len(b) {
			return 0
		}
		marker := b[pos+1]
		pos += 2
		switch {
		case marker == 0xD9:
			return pos
		case marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7):
			continue
		case marker == 0xDA:
			if pos+2 > len(b) {
				return 0
			}
			seglen := int(binary.BigEndian.Uint16(b[pos : pos+2]))
			if seglen < 2 || pos+seglen > len(b) {
				return 0
			}
			p := pos + seglen
			advanced := false
			for p+1 < len(b) {
				if b[p] != 0xFF {
					p++
					continue
				}
				m := b[p+1]
				if m == 0x00 || m == 0xFF || (m >= 0xD0 && m <= 0xD7) {
					p += 2
					continue
				}
				if m == 0xD9 {
					return p + 2
				}
				pos = p
				advanced = true
				break
			}
			if !advanced {
				return 0
			}
		default:
			if pos+2 > len(b) {
				return 0
			}
			seglen := int(binary.BigEndian.Uint16(b[pos : pos+2]))
			if seglen < 2 || pos+seglen > len(b) {
				return 0
			}
			pos += seglen
		}
	}
	return 0
}

// writeOCRImagePNG 把页面 JPEG 转成 PNG（必要时缩小），返回临时文件路径。
// 本地与云端 OCR 都以 PNG 为统一输入，避免各引擎对 JPEG 支持不一致。
func writeOCRImagePNG(jpegBytes []byte, width, height int) (string, error) {
	img, err := jpeg.Decode(bytes.NewReader(jpegBytes))
	if err != nil {
		return "", fmt.Errorf("decode page image: %w", err)
	}
	maxSide := width
	if height > maxSide {
		maxSide = height
	}
	if maxSide > maxOCRImageSide {
		scale := float64(maxOCRImageSide) / float64(maxSide)
		nw := int(float64(width) * scale)
		nh := int(float64(height) * scale)
		if nw < 1 {
			nw = 1
		}
		if nh < 1 {
			nh = 1
		}
		dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, img.Bounds(), xdraw.Over, nil)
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
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}
