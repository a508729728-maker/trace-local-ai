package service

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// 预览规模预算（各类别注册时引用）
const (
	maxImageSize = 20 * 1024 * 1024
	maxTextSize  = 2 * 1024 * 1024
	maxPdfSize   = 50 * 1024 * 1024

	maxTextPreviewLines        = 5000
	maxOfficeSize              = 10 * 1024 * 1024
	maxOfficePartialSize       = 50 * 1024 * 1024
	maxOfficePartialParagraphs = 150
	maxOfficePartialRows       = 300
	maxOfficePartialSlides     = 5
)

// previewRenderFunc 预览渲染函数签名（partial=true 表示文件超过全量上限、需截取部分内容）
type previewRenderFunc func(s *PreviewService, filePath string, data *model.PreviewData, partial bool) *model.PreviewData

// previewHandler 单一文件类别的预览处理器（表驱动注册，新增类别只需注册新 handler，无需改动分发逻辑）
type previewHandler struct {
	category    string            // 分类名（image/text/pdf/office/mindmap/adobe）
	defaultMime string            // 默认 MIME
	mimeByExt   map[string]string // 扩展名 -> MIME（优先于 defaultMime）
	maxFull     int64             // 全量预览大小上限
	maxPartial  int64             // 部分预览大小上限（0=不支持部分预览）
	render      previewRenderFunc
}

// mime 返回扩展名对应的 MIME 类型
func (h *previewHandler) mime(ext string) string {
	if m, ok := h.mimeByExt[ext]; ok {
		return m
	}
	return h.defaultMime
}

// previewRegistry 扩展名 -> 处理器注册表（SSOT：预览能力唯一判定来源）
var previewRegistry = map[string]*previewHandler{}

// registerPreview 注册扩展名处理器（重复注册视为编码错误）
func registerPreview(ext string, h *previewHandler) {
	if _, dup := previewRegistry[ext]; dup {
		panic("preview: duplicate handler for " + ext)
	}
	previewRegistry[ext] = h
}

// lookupPreview 查找扩展名对应的处理器
func lookupPreview(ext string) *previewHandler { return previewRegistry[ext] }

// registerCategory 按扩展名表批量注册同一类别
func registerCategory(category, defaultMime string, mimeByExt map[string]string, maxFull, maxPartial int64, render previewRenderFunc) {
	for ext := range mimeByExt {
		registerPreview(ext, &previewHandler{
			category:    category,
			defaultMime: defaultMime,
			mimeByExt:   mimeByExt,
			maxFull:     maxFull,
			maxPartial:  maxPartial,
			render:      render,
		})
	}
}

// registerSingle 注册单一扩展名
func registerSingle(ext, category, mime string, maxFull, maxPartial int64, render previewRenderFunc) {
	registerPreview(ext, &previewHandler{
		category:    category,
		defaultMime: mime,
		maxFull:     maxFull,
		maxPartial:  maxPartial,
		render:      render,
	})
}

// GetPreviewInfo 获取文件预览信息（判断是否可预览）
func (s *PreviewService) GetPreviewInfo(filePath string) *model.PreviewInfo {
	ext := strings.ToLower(filepath.Ext(filePath))
	info := &model.PreviewInfo{
		Path: filePath,
		Name: filepath.Base(filePath),
	}

	// SEC-003：渲染层传入的路径必须属于应用已知根，避免预览通道被当成任意文件探测原语
	if s.isPathDenied(filePath) {
		info.CanPreview = false
		return info
	}

	stat, err := os.Stat(filePath)
	if err != nil {
		info.CanPreview = false
		return info
	}
	info.Size = stat.Size()
	info.FileType = ext

	h := lookupPreview(ext)
	if h == nil {
		return info
	}
	info.Category = h.category
	info.MimeType = h.mime(ext)
	// 支持部分预览的类别，可预览上限取全量/部分两者较大值（与 GetPreviewData 判定保持一致）
	limit := h.maxFull
	if h.maxPartial > limit {
		limit = h.maxPartial
	}
	info.CanPreview = info.Size <= limit
	return info
}

// GetPreviewData 获取文件预览数据
func (s *PreviewService) GetPreviewData(filePath string) *model.PreviewData {
	ext := strings.ToLower(filepath.Ext(filePath))
	data := &model.PreviewData{
		Name: filepath.Base(filePath),
	}

	// SEC-003：越权路径不进入 os.Stat，避免通过错误差异探测文件是否存在
	if s.isPathDenied(filePath) {
		s.logger.Warnf("[Preview] 拒绝预览未授权路径: %s", filePath)
		data.CanPreview = false
		data.Error = "不允许访问该路径"
		return data
	}

	stat, err := os.Stat(filePath)
	if err != nil {
		s.logger.Warnf("[Preview] 文件不存在或无法访问: %s, err: %v", filePath, err)
		data.CanPreview = false
		data.Error = fmt.Sprintf("文件不存在或无法访问: %v", err)
		return data
	}
	data.Size = stat.Size()

	h := lookupPreview(ext)
	if h == nil {
		data.CanPreview = false
		data.Error = "不支持的文件类型"
		return data
	}
	data.Category = h.category
	data.MimeType = h.mime(ext)

	partial := data.Size > h.maxFull
	if partial && (h.maxPartial == 0 || data.Size > h.maxPartial) {
		limit := h.maxFull
		if h.maxPartial > 0 {
			limit = h.maxPartial
		}
		data.CanPreview = false
		data.Error = fmt.Sprintf("文件过大（%s），最大支持 %s", formatSize(data.Size), formatSize(limit))
		return data
	}

	return h.render(s, filePath, data, partial)
}

// CanPreview 判断文件是否可预览
func (s *PreviewService) CanPreview(filePath string) bool {
	if s.isPathDenied(filePath) {
		return false
	}
	return lookupPreview(strings.ToLower(filepath.Ext(filePath))) != nil
}

// formatSize 人类可读大小（保留 1 位小数，避免 <1MB 显示为 0MB）
func formatSize(size int64) string {
	switch {
	case size < 1024:
		return fmt.Sprintf("%dB", size)
	case size < 1024*1024:
		return fmt.Sprintf("%.1fKB", float64(size)/1024)
	default:
		return fmt.Sprintf("%.1fMB", float64(size)/(1024*1024))
	}
}
