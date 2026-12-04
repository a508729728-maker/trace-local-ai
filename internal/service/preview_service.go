package service

import (
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// PreviewService 文件预览服务
// 职责单一：仅承载日志依赖与对外入口；预览能力按类别拆分在 preview_*.go 中，
// 通过 preview_registry.go 的注册表统一判定与分发（新增类别只需新建文件并注册）。
// 知识库/笔记等「非文件」预览目标的数据来源经 SetKnowledgePreviewSource 注入（见 preview_knowledge.go）。
type PreviewService struct {
	logger    *utils.Logger
	knowledge knowledgePreviewSource
	// pathAuthorizer 判定渲染层传入的本地路径是否允许服务端读取（SEC-003）。
	// 由 kernel 组合根注入；未注入时保持历史行为（便于单测与独立使用）。
	pathAuthorizer func(string) bool
}

// NewPreviewService 创建文件预览服务
func NewPreviewService(logger *utils.Logger) *PreviewService {
	return &PreviewService{logger: logger}
}

// SetPathAuthorizer 注入本地路径授权判定（应用数据目录 / 监听目录 / 已索引文件）。
func (s *PreviewService) SetPathAuthorizer(fn func(string) bool) {
	s.pathAuthorizer = fn
}

// isPathDenied 判定请求路径是否越权（空路径留给后续逻辑给出具体错误）。
func (s *PreviewService) isPathDenied(filePath string) bool {
	if filePath == "" || s.pathAuthorizer == nil {
		return false
	}
	return !s.pathAuthorizer(filePath)
}
