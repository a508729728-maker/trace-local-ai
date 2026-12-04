package app

import (
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/service"
)

// PreviewService 预览服务 Wails 绑定
type PreviewService struct {
	ps service.PreviewServicePort // 构造注入：预览服务消费端口（kernel.GetPreviewService()）
}

// NewPreviewService 创建预览服务（P3-7 C3：构造注入预览服务端口，不再经 kernel Getter 取子系统）
func NewPreviewService(ps service.PreviewServicePort) *PreviewService {
	return &PreviewService{ps: ps}
}

// GetPreviewData 获取文件预览数据
func (s *PreviewService) GetPreviewData(filePath string) (*model.PreviewData, error) {
	return s.ps.GetPreviewData(filePath), nil
}

// CanPreview 判断文件是否可预览
func (s *PreviewService) CanPreview(filePath string) bool {
	return s.ps.CanPreview(filePath)
}

// GetKnowledgePreview 知识库文档预览：优先原件（富类型），否则返回 Markdown 正文
func (s *PreviewService) GetKnowledgePreview(kbID, docID string) (*model.PreviewData, error) {
	return s.ps.GetKnowledgePreview(kbID, docID), nil
}

// GetNotePreview 笔记预览：由 notes 插件按需返回 Markdown 正文
func (s *PreviewService) GetNotePreview(noteID string) (*model.PreviewData, error) {
	return s.ps.GetNotePreview(noteID), nil
}
