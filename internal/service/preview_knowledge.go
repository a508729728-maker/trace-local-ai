package service

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
)

// 非文件预览目标（知识库文档 / 笔记）的统一出口。
//
// 设计要点：
//   - 文件预览仍由 preview_registry 的注册表负责，这里只处理「数据不在本地文件」的目标；
//   - 知识库正文对 manual 推送文档是 KB 内部 docs/<id>.txt，直接按文件预览会丢格式，
//     因此统一以 category=markdown 返回，与知识库页查看使用同一套渲染；
//   - 原件只在「富类型」下使用（图片/PDF/Office/脑图/Adobe），文本类一律走正文，
//     避免同一份文档从搜索进入与从知识库页进入看到两种长相；
//   - 数据来源经接口注入（插件管理器实现），插件未运行/超时一律降级为可读错误，不阻断主程序。

// knowledgePreviewBudget 单次知识库 hook 预算：用户主动点击预览，允许比后台检索更宽松
const knowledgePreviewBudget = 5 * time.Second

// knowledgePreviewSource 知识库/笔记预览的数据来源（*plugin.Manager 实现；单测可注入替身）
type knowledgePreviewSource interface {
	HasHooks(event string) bool
	TriggerHook(event string, params []byte) []byte
	FetchAppPluginJSON(pluginID, path string, out any) error
}

// SetKnowledgePreviewSource 注入知识库/笔记数据来源（Kernel 接线时调用）
func (s *PreviewService) SetKnowledgePreviewSource(src knowledgePreviewSource) {
	if s == nil {
		return
	}
	s.knowledge = src
}

// knowledgeDoc 知识库文档元信息（只保留预览需要的字段）
type knowledgeDoc struct {
	ID         string `json:"id"`
	SourcePath string `json:"source_path"`
	FileName   string `json:"file_name"`
	FileType   string `json:"file_type"`
	OriginPath string `json:"origin_path"`
}

// GetKnowledgePreview 知识库文档预览：优先预览原件（富类型），否则返回 Markdown 正文。
func (s *PreviewService) GetKnowledgePreview(kbID, docID string) *model.PreviewData {
	if s == nil || s.knowledge == nil {
		return previewErrorData("知识库还没准备好，请稍后重试")
	}
	doc, err := s.knowledgeDoc(kbID, docID)
	if err != nil {
		return previewErrorData("暂时读不到这篇文档：" + err.Error())
	}
	title := knowledgeDocTitle(doc)

	if original := knowledgeOriginalPath(doc); original != "" {
		if info := s.GetPreviewInfo(original); info != nil && info.CanPreview && isRichPreviewCategory(info.Category) {
			if data := s.GetPreviewData(original); data != nil && data.CanPreview {
				data.Name = title
				return data
			}
		}
	}

	content, err := s.knowledgeContent(kbID, docID)
	if err != nil {
		return previewErrorData("暂时读不到文档内容：" + err.Error())
	}
	if strings.TrimSpace(content) == "" {
		return previewErrorData("文档正文为空，暂时没有可预览的内容")
	}
	return markdownPreviewData(title, content, knowledgeMediaBaseDir(doc))
}

// GetNotePreview 笔记预览：由 notes 插件按需返回单篇 Markdown 正文（主程序不直连笔记库）。
func (s *PreviewService) GetNotePreview(noteID string) *model.PreviewData {
	if s == nil || s.knowledge == nil {
		return previewErrorData("笔记暂时无法预览")
	}
	var resp struct {
		ID        string `json:"id"`
		Title     string `json:"title"`
		Content   string `json:"content"`
		UpdatedAt string `json:"updated_at"`
	}
	path := "/app/note?id=" + url.QueryEscape(strings.TrimSpace(noteID))
	if err := s.knowledge.FetchAppPluginJSON("notes", path, &resp); err != nil {
		return previewErrorData("笔记暂时无法预览，请确认笔记存在且知识库已启动")
	}
	title := strings.TrimSpace(resp.Title)
	if title == "" {
		title = "未命名笔记"
	}
	return markdownPreviewData(title, resp.Content, "")
}

// knowledgeDoc 拉取知识库文档列表并定位目标文档
func (s *PreviewService) knowledgeDoc(kbID, docID string) (*knowledgeDoc, error) {
	params, err := json.Marshal(map[string]string{"kb_id": kbID})
	if err != nil {
		return nil, err
	}
	raw, err := s.triggerHook(plugin.HookRAGGetDocuments, params)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Documents []knowledgeDoc `json:"documents"`
		Error     string         `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	if resp.Error != "" && len(resp.Documents) == 0 {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	for i := range resp.Documents {
		if resp.Documents[i].ID == docID {
			return &resp.Documents[i], nil
		}
	}
	return nil, fmt.Errorf("文档不存在: %s", docID)
}

// knowledgeContent 拉取知识库文档正文
func (s *PreviewService) knowledgeContent(kbID, docID string) (string, error) {
	params, err := json.Marshal(map[string]string{"kb_id": kbID, "doc_id": docID})
	if err != nil {
		return "", err
	}
	raw, err := s.triggerHook(plugin.HookRAGGetDocumentContent, params)
	if err != nil {
		return "", err
	}
	var resp struct {
		Content string `json:"content"`
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", err
	}
	if resp.Content == "" {
		if msg := firstNonEmpty(resp.Error, resp.Message); msg != "" {
			return "", fmt.Errorf("%s", msg)
		}
	}
	return resp.Content, nil
}

// triggerHook 带预算的同步 hook 调用：插件卡死不拖住预览入口
func (s *PreviewService) triggerHook(event string, params []byte) ([]byte, error) {
	if s.knowledge == nil || !s.knowledge.HasHooks(event) {
		return nil, fmt.Errorf("智能工坊未运行，无法读取知识库")
	}
	ch := make(chan []byte, 1)
	go func() { ch <- s.knowledge.TriggerHook(event, params) }()
	select {
	case raw := <-ch:
		if len(raw) == 0 {
			return nil, fmt.Errorf("知识库无响应")
		}
		return raw, nil
	case <-time.After(knowledgePreviewBudget):
		return nil, fmt.Errorf("知识库响应超时")
	}
}

// knowledgeOriginalPath 原件路径：manual 推送文档看 OriginPath，文件导入型看 SourcePath
func knowledgeOriginalPath(doc *knowledgeDoc) string {
	if doc == nil {
		return ""
	}
	if p := strings.TrimSpace(doc.OriginPath); p != "" {
		return p
	}
	return strings.TrimSpace(doc.SourcePath)
}

// knowledgeMediaBaseDir 正文相对媒体的基准目录：manual 文档以真实来源为准（无来源则无基准）
func knowledgeMediaBaseDir(doc *knowledgeDoc) string {
	if doc == nil {
		return ""
	}
	base := strings.TrimSpace(doc.SourcePath)
	if doc.FileType == "manual" {
		base = strings.TrimSpace(doc.OriginPath)
	}
	if base == "" {
		return ""
	}
	dir := filepath.Dir(base)
	if dir == "." || dir == string(filepath.Separator) {
		return ""
	}
	return dir
}

// knowledgeDocTitle 展示标题优先级：文档展示名 > 原件名 > KB 内部路径名 > 兜底
func knowledgeDocTitle(doc *knowledgeDoc) string {
	if doc == nil {
		return "知识库文档"
	}
	if name := strings.TrimSpace(doc.FileName); name != "" {
		return name
	}
	for _, candidate := range []string{doc.OriginPath, doc.SourcePath} {
		base := filepath.Base(strings.TrimSpace(candidate))
		if base != "" && base != "." && base != string(filepath.Separator) {
			return strings.TrimSuffix(base, filepath.Ext(base))
		}
	}
	return "知识库文档"
}

// isRichPreviewCategory 富类型可用原件预览；文本类统一走正文（保证与知识库页一致）
func isRichPreviewCategory(category string) bool {
	switch category {
	case "image", "pdf", "office", "mindmap", "adobe":
		return true
	default:
		return false
	}
}

// markdownPreviewData 构造 Markdown 正文预览数据
func markdownPreviewData(title, content, mediaBaseDir string) *model.PreviewData {
	return &model.PreviewData{
		CanPreview:   true,
		Category:     "markdown",
		MimeType:     "text/markdown;charset=utf-8",
		Content:      content,
		Name:         title,
		Size:         int64(len(content)),
		MediaBaseDir: mediaBaseDir,
	}
}

// previewErrorData 构造可读的错误预览数据
func previewErrorData(msg string) *model.PreviewData {
	return &model.PreviewData{CanPreview: false, Error: msg}
}

// firstNonEmpty 返回第一个非空字符串
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
