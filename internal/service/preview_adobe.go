package service

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

const (
	maxPsdSize = 100 * 1024 * 1024
	maxAiSize  = 50 * 1024 * 1024
)

// init 注册 Adobe 设计稿预览（.psd / .ai）
func init() {
	registerSingle(".psd", "adobe", "image/jpeg", maxPsdSize, 0, (*PreviewService).previewAdobe)
	registerSingle(".ai", "adobe", "application/pdf", maxAiSize, 0, (*PreviewService).previewAdobe)
}

// previewAdobe 预览 Adobe 设计稿
// .psd：提取文件内嵌 JPEG 缩略图（图像资源 ID 1033/1037）
// .ai：PDF 兼容格式按 PDF 预览（旧版私有格式不支持）
func (s *PreviewService) previewAdobe(filePath string, data *model.PreviewData, partial bool) *model.PreviewData {
	var (
		content []byte
		err     error
	)

	switch strings.ToLower(filePathExt(filePath)) {
	case ".psd":
		content, err = extractPsdThumbnail(filePath)
	case ".ai":
		content, err = os.ReadFile(filePath)
		if err == nil && !bytes.HasPrefix(content, []byte("%PDF")) {
			err = fmt.Errorf("仅支持 PDF 兼容格式的 .ai 文件（旧版 Illustrator 私有格式暂不支持）")
		}
	default:
		err = fmt.Errorf("不支持的 Adobe 格式 %s", filePathExt(filePath))
	}

	if err != nil {
		s.logger.Warnf("[Preview] 解析Adobe文件失败: %s, err: %v", filePath, err)
		data.CanPreview = false
		data.Error = fmt.Sprintf("解析Adobe文件失败: %v", err)
		return data
	}

	data.CanPreview = true
	data.Content = base64.StdEncoding.EncodeToString(content)
	return data
}

// filePathExt 返回小写扩展名
func filePathExt(filePath string) string {
	idx := strings.LastIndexByte(filePath, '.')
	if idx < 0 {
		return ""
	}
	return strings.ToLower(filePath[idx:])
}

// extractPsdThumbnail 从 PSD 图像资源区提取内嵌 JPEG 缩略图
func extractPsdThumbnail(filePath string) ([]byte, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	// 文件头 26 字节：签名 "8BPS" + 版本等
	header := make([]byte, 26)
	if _, err := io.ReadFull(f, header); err != nil {
		return nil, fmt.Errorf("读取文件头失败: %w", err)
	}
	if !bytes.Equal(header[:4], []byte("8BPS")) {
		return nil, fmt.Errorf("不是有效的 PSD 文件")
	}

	// 跳过颜色模式数据区（4 字节大端长度 + 数据）
	var lenBuf [4]byte
	if _, err := io.ReadFull(f, lenBuf[:]); err != nil {
		return nil, err
	}
	if _, err := f.Seek(int64(binary.BigEndian.Uint32(lenBuf[:])), io.SeekCurrent); err != nil {
		return nil, err
	}

	// 图像资源区
	if _, err := io.ReadFull(f, lenBuf[:]); err != nil {
		return nil, err
	}
	res := make([]byte, binary.BigEndian.Uint32(lenBuf[:]))
	if _, err := io.ReadFull(f, res); err != nil {
		return nil, fmt.Errorf("读取图像资源区失败: %w", err)
	}

	return findPsdThumbnail(res)
}

// findPsdThumbnail 遍历图像资源块，定位缩略图资源（ID 1033/1037）并提取 JPEG
func findPsdThumbnail(res []byte) ([]byte, error) {
	pos := 0
	for pos+12 <= len(res) {
		if !bytes.Equal(res[pos:pos+4], []byte("8BIM")) {
			pos++ // 对齐异常容错：跳过 1 字节继续扫描
			continue
		}
		id := int(binary.BigEndian.Uint16(res[pos+4 : pos+6]))

		// Pascal 名称：1 字节长度 + 内容，整块填充到偶数字节
		nameSize := int(res[pos+6]) + 1
		if nameSize%2 != 0 {
			nameSize++
		}
		dataStart := pos + 6 + nameSize
		if dataStart+4 > len(res) {
			break
		}
		dataLen := int(binary.BigEndian.Uint32(res[dataStart : dataStart+4]))
		dataStart += 4
		if dataStart+dataLen > len(res) {
			break
		}

		if id == 1033 || id == 1037 {
			return extractJPEG(res[dataStart : dataStart+dataLen])
		}

		pos = dataStart + dataLen
		if dataLen%2 != 0 {
			pos++ // 数据区填充到偶数字节
		}
	}
	return nil, fmt.Errorf("PSD 中未找到内嵌缩略图")
}

// extractJPEG 在缩略图资源数据中定位 JPEG 流（FFD8FF 起始，FFD9 结束）
func extractJPEG(data []byte) ([]byte, error) {
	start := bytes.Index(data, []byte{0xFF, 0xD8, 0xFF})
	if start < 0 {
		return nil, fmt.Errorf("缩略图资源中未找到 JPEG 数据")
	}
	if end := bytes.LastIndex(data[start:], []byte{0xFF, 0xD9}); end >= 0 {
		return data[start : start+end+2], nil
	}
	return data[start:], nil
}
