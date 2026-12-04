package service

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

var officeExts = map[string]string{
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
}

// init 注册 Office 文档预览
func init() {
	registerCategory("office", "", officeExts, maxOfficeSize, maxOfficePartialSize, (*PreviewService).previewOffice)
}

// previewOffice 预览 Office 文档（提取文本内容，大文件截取部分内容）
func (s *PreviewService) previewOffice(filePath string, data *model.PreviewData, partial bool) *model.PreviewData {
	ext := strings.ToLower(filepath.Ext(filePath))

	var text string
	var err error
	switch ext {
	case ".docx":
		text, err = extractDocxText(filePath, partial)
	case ".xlsx":
		text, err = extractXlsxText(filePath, partial)
	case ".pptx":
		text, err = extractPptxText(filePath, partial)
	default:
		data.CanPreview = false
		data.Error = "不支持的Office格式"
		return data
	}

	if err != nil {
		s.logger.Warnf("[Preview] 解析Office文件失败: %s, err: %v", filePath, err)
		data.CanPreview = false
		data.Error = fmt.Sprintf("解析Office文件失败: %v", err)
		return data
	}

	if text == "" {
		text = "（文档中未提取到文本内容，可能仅包含图片或格式化内容）"
	}

	if partial {
		text = fmt.Sprintf("⚠️ 文件较大（%s），已截取部分内容\n\n%s", formatSize(data.Size), text)
	}

	data.CanPreview = true
	data.Content = text
	data.TextLines = strings.Count(text, "\n") + 1
	return data
}

// extractDocxText 提取 docx 文本（word/document.xml 中的 w:t，含文本框 a:t）
func extractDocxText(filePath string, partial bool) (string, error) {
	data, err := readZipEntry(filePath, "word/document.xml")
	if err != nil {
		if errors.Is(err, errZipEntryNotFound) {
			return "", nil
		}
		return "", err
	}

	max := 0
	if partial {
		max = maxOfficePartialParagraphs
	}
	texts, truncated := collectXMLTexts(data, "t", max)
	if truncated {
		texts = append(texts, fmt.Sprintf("... 内容较多，仅显示前 %d 段 ...", max))
	}
	return strings.Join(texts, " "), nil
}

// extractXlsxText 提取 xlsx 文本（工作表单元格驱动，正确解析共享字符串/内联字符串/数字）
func extractXlsxText(filePath string, partial bool) (string, error) {
	shared, err := readSharedStrings(filePath)
	if err != nil {
		return "", err
	}

	names, err := zipEntryPrefixSuffix(filePath, "xl/worksheets/sheet", ".xml")
	if err != nil {
		return "", err
	}

	max := 0
	if partial {
		max = maxOfficePartialRows
	}

	var sb strings.Builder
	for _, name := range names {
		data, err := readZipEntry(filePath, name)
		if err != nil {
			continue
		}
		text, truncated := parseSheetCells(data, shared, max)
		if text != "" {
			if sb.Len() > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString(text)
		}
		if truncated {
			break
		}
	}
	return sb.String(), nil
}

// readSharedStrings 读取 xlsx 共享字符串表（不存在时返回空表）
func readSharedStrings(filePath string) ([]string, error) {
	data, err := readZipEntry(filePath, "xl/sharedStrings.xml")
	if err != nil {
		if errors.Is(err, errZipEntryNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return parseSharedStrings(data), nil
}

// extractPptxText 提取 pptx 文本（ppt/slides/slideN.xml 中的 a:t，按幻灯片编号排序）
func extractPptxText(filePath string, partial bool) (string, error) {
	names, err := zipEntryPrefixSuffix(filePath, "ppt/slides/slide", ".xml")
	if err != nil {
		return "", err
	}

	total := len(names)
	shown := total
	if partial && shown > maxOfficePartialSlides {
		shown = maxOfficePartialSlides
	}

	var sb strings.Builder
	for i := 0; i < shown; i++ {
		data, err := readZipEntry(filePath, names[i])
		if err != nil {
			continue
		}
		texts, _ := collectXMLTexts(data, "t", 0)
		if text := strings.Join(texts, " "); text != "" {
			sb.WriteString(fmt.Sprintf("=== 幻灯片 %d ===\n", i+1))
			sb.WriteString(text)
			sb.WriteString("\n\n")
		}
	}
	if shown < total {
		sb.WriteString(fmt.Sprintf("... 共 %d 张幻灯片，仅显示前 %d 张 ...", total, shown))
	}
	return strings.TrimSpace(sb.String()), nil
}
