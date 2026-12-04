package service

import (
	"encoding/base64"
	"fmt"
	"os"
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

var imageExts = map[string]string{
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".gif":  "image/gif",
	".bmp":  "image/bmp",
	".svg":  "image/svg+xml",
	".webp": "image/webp",
	".ico":  "image/x-icon",
	".tiff": "image/tiff",
	".tif":  "image/tiff",
}

var textExts = map[string]string{
	".txt":  "text/plain",
	".csv":  "text/csv",
	".json": "application/json",
	".xml":  "text/xml",
	".html": "text/html",
	".htm":  "text/html",
	".css":  "text/css",
	".js":   "text/javascript",
	".ts":   "text/typescript",
	".md":   "text/markdown",
	".log":  "text/plain",
	".ini":  "text/plain",
	".cfg":  "text/plain",
	".conf": "text/plain",
	".yaml": "text/yaml",
	".yml":  "text/yaml",
	".toml": "text/plain",
	".sh":   "text/x-shellscript",
	".bat":  "text/x-bat",
	".ps1":  "text/x-powershell",
	".py":   "text/x-python",
	".go":   "text/x-go",
	".java": "text/x-java",
	".c":    "text/x-c",
	".cpp":  "text/x-c++",
	".h":    "text/x-c",
	".rs":   "text/x-rust",
	".sql":  "text/x-sql",
}

// init 注册图片/文本/PDF 三类基础预览
func init() {
	registerCategory("image", "", imageExts, maxImageSize, 0, (*PreviewService).previewImage)
	registerCategory("text", "text/plain", textExts, maxTextSize, 0, (*PreviewService).previewText)
	registerSingle(".pdf", "pdf", "application/pdf", maxPdfSize, 0, (*PreviewService).previewPdf)
}

// previewImage 预览图片文件
func (s *PreviewService) previewImage(filePath string, data *model.PreviewData, partial bool) *model.PreviewData {
	fileBytes, err := os.ReadFile(filePath)
	if err != nil {
		s.logger.Warnf("[Preview] 读取图片失败: %s, err: %v", filePath, err)
		data.CanPreview = false
		data.Error = fmt.Sprintf("读取图片失败: %v", err)
		return data
	}

	data.CanPreview = true
	data.Content = base64.StdEncoding.EncodeToString(fileBytes)
	return data
}

// previewText 预览文本文件
func (s *PreviewService) previewText(filePath string, data *model.PreviewData, partial bool) *model.PreviewData {
	fileBytes, err := os.ReadFile(filePath)
	if err != nil {
		s.logger.Warnf("[Preview] 读取文件失败: %s, err: %v", filePath, err)
		data.CanPreview = false
		data.Error = fmt.Sprintf("读取文件失败: %v", err)
		return data
	}

	content := string(fileBytes)
	lineCount := strings.Count(content, "\n") + 1

	if lineCount > maxTextPreviewLines {
		lines := strings.SplitN(content, "\n", maxTextPreviewLines+1)
		content = strings.Join(lines[:maxTextPreviewLines], "\n")
		content += fmt.Sprintf("\n\n... 文件共 %d 行，仅显示前 %d 行 ...", lineCount, maxTextPreviewLines)
		lineCount = maxTextPreviewLines
	}

	data.CanPreview = true
	data.Content = content
	data.TextLines = lineCount
	return data
}

// previewPdf 预览PDF文件
func (s *PreviewService) previewPdf(filePath string, data *model.PreviewData, partial bool) *model.PreviewData {
	fileBytes, err := os.ReadFile(filePath)
	if err != nil {
		s.logger.Warnf("[Preview] 读取PDF失败: %s, err: %v", filePath, err)
		data.CanPreview = false
		data.Error = fmt.Sprintf("读取PDF失败: %v", err)
		return data
	}

	data.CanPreview = true
	data.Content = base64.StdEncoding.EncodeToString(fileBytes)
	return data
}
