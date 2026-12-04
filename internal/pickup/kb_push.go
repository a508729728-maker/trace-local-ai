package pickup

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
)

// kbAbsPathRe 匹配 Windows 绝对路径（盘符 + 反斜杠目录）
var kbAbsPathRe = regexp.MustCompile(`[A-Za-z]:\\[^\s"']*`)

// sanitizeKBError 错误文案脱敏：把知识库侧返回的本机绝对路径替换为占位。
// 插件与知识库分属不同进程，盘符目录对最终用户无排查价值，也不应在界面上暴露。
func sanitizeKBError(msg string) string {
	return kbAbsPathRe.ReplaceAllString(msg, "<本地路径>")
}

// isKBDocMissingErr 判断是否为「知识库侧文档记录不存在」。
// 智能工坊 UpdateDocument 在 docs/<doc_id>.json 缺失时返回该错误；
// 新版插件会自行降级为按 doc_id 新建，旧版则把错误原样透出，调用方据此自愈。
func isKBDocMissingErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "document not found")
}

// 推送 hook 的超时：
//   - 手动推送（用户点「推荐到知识库」）沿用较宽松的 120s，兼容大文档向量化；
//   - 笔记自动同步由单 worker 串行执行，必须快速失败释放队列，与 hook 层 30s 超时对齐。
const (
	kbPushHookTimeout     = 120 * time.Second
	kbPushSyncHookTimeout = 30 * time.Second
)

// ==================== 推荐到知识库（剪贴板 / 笔记 → 智能工坊知识库） ====================
// 拾趣插件（clipboard / notes）与知识库插件（vector）分属不同进程，
// 唯一通道是主程序 ParentRPC 的 TriggerHook 转发（见 internal/plugin/parent_rpc.go）：
//
//	插件前端 → HostService.KBPushXxx → ParentRPCClient.TriggerHook('rag.*') → 主程序 → vector 插件
//
// 「没有知识库时传送用户到创建界面」需要主程序前置窗口并切页，走 RequestMainUI 动作通道。
// 独立裸跑（无主程序托管）时 parentRPC 为 nil，统一降级为可读提示，不影响插件本地功能。

// kbHookResponse 知识库 hook 的通用响应（成功为 code=0；失败含 error 或 detail）
type kbHookResponse struct {
	Code    int               `json:"code"`
	Message string            `json:"message"`
	Detail  string            `json:"detail"`
	Error   string            `json:"error"`
	KBs     []json.RawMessage `json:"kbs"`
}

// responseErr 提取 hook 响应中的可读错误（无错误返回空串）
func (r *kbHookResponse) responseErr() string {
	if r == nil {
		return ""
	}
	if r.Error != "" {
		return firstNonEmpty(r.Detail, r.Message, r.Error)
	}
	if r.Code != 0 {
		return firstNonEmpty(r.Detail, r.Message)
	}
	return ""
}

// KBPushCheck 查询知识库列表，供「推荐到知识库」前置判断。
// 返回 {available, reason, message, kbs:[{id, name, doc_count}]}
//   - available=false：插件未由主程序托管运行，或知识库能力不可用（智能工坊未启用）；
//   - available=true, reason="no_kb"：尚未创建任何知识库（前端应提示前往创建）；
//   - available=true, kbs 非空：可选择目标知识库后推送。
func (s *HostService) KBPushCheck() map[string]interface{} {
	out := map[string]interface{}{
		"available": false, "reason": "", "message": "", "kbs": []interface{}{},
	}
	client := s.rt.parentRPC()
	if client == nil {
		out["reason"] = "unavailable"
		out["message"] = "知识库功能需在主程序中打开插件后使用"
		return out
	}
	raw, err := client.TriggerHook(plugin.HookRAGListKB, []byte("{}"))
	if err != nil {
		out["reason"] = "unavailable"
		out["message"] = "知识库服务不可用：" + err.Error()
		return out
	}
	var resp kbHookResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		out["reason"] = "unavailable"
		out["message"] = "知识库返回数据异常"
		return out
	}
	if msg := resp.responseErr(); msg != "" {
		out["reason"] = "unavailable"
		out["message"] = "知识库服务不可用（请确认智能工坊插件已启用）：" + msg
		return out
	}

	kbs := make([]map[string]interface{}, 0, len(resp.KBs))
	for _, rawKB := range resp.KBs {
		var kb struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			DocCount int    `json:"doc_count"`
		}
		if err := json.Unmarshal(rawKB, &kb); err != nil || kb.ID == "" {
			continue
		}
		kbs = append(kbs, map[string]interface{}{
			"id": kb.ID, "name": kb.Name, "doc_count": kb.DocCount,
		})
	}
	out["available"] = true
	out["kbs"] = kbs
	if len(kbs) == 0 {
		out["reason"] = "no_kb"
	}
	return out
}

// KBPushDocument 将文本内容作为文档推送到指定知识库（rag.create_document）。
// 剪贴板文本、剪贴板图片的 OCR 文字、笔记正文均复用此入口。
// 保留 3 参签名以兼容已安装旧版插件前端；新代码请用 KBPushDocumentWithSource。
func (s *HostService) KBPushDocument(kbID, title, content string) error {
	return s.KBPushDocumentWithSource(kbID, title, content, "")
}

// KBPushDocumentWithSource 在 KBPushDocument 基础上携带真实来源文件路径（sourcePath）。
// vector 插件会将其存为文档 origin_path，知识库页面与 AI 面板据此解析正文中的
// 相对媒体引用（如 ![](media/x.png)）；sourcePath 为空时退化为旧行为。
func (s *HostService) KBPushDocumentWithSource(kbID, title, content, sourcePath string) error {
	return s.KBPushDocumentWithID(kbID, title, content, sourcePath, "")
}

// KBPushDocumentWithID 在 KBPushDocumentWithSource 基础上携带幂等文档 ID（docID）。
// docID 非空时 vector 侧按外部 ID upsert：已存在则更新、不存在则创建，
// 重复推送总是收敛为同一文档（笔记等需要持久映射的场景使用，
// doc_id 绑定业务主键生成，见 notes_service.go 的 notesDocID）。
//
// 本函数只负责"一次推送"的 RPC 转发，不持有同步状态、不做重试（保持纯能力）。
// 需要重试与状态上报的调用方（如笔记自动同步）在 HostService 层组合：
//   - 重试队列：notes_kb_sync.go 的 notesKBSyncer（push 注入本函数）；
//   - 状态暴露：NotesKBSyncStatus(noteID) 供前端拉取，
//     notes:kb-sync 事件（{note_id, state, attempt, error, updated_at}）供前端订阅，
//     NotesKBSyncRetry(noteID) 供失败后手动重推。
func (s *HostService) KBPushDocumentWithID(kbID, title, content, sourcePath, docID string) error {
	return s.kbPushDocumentWithID(kbID, title, content, sourcePath, docID, kbPushHookTimeout)
}

// kbPushDocumentWithID 推送实现；timeout 控制单次 hook 调用上限（<=0 时用默认值）。
// 笔记同步队列使用更短的超时，避免一次挂起的调用长期占住单 worker。
func (s *HostService) kbPushDocumentWithID(kbID, title, content, sourcePath, docID string, timeout time.Duration) error {
	kbID = strings.TrimSpace(kbID)
	content = strings.TrimSpace(content)
	if kbID == "" {
		return fmt.Errorf("未指定知识库")
	}
	if content == "" {
		return fmt.Errorf("没有可推荐的内容")
	}
	if strings.TrimSpace(title) == "" {
		title = "未命名文档"
	}
	client := s.rt.parentRPC()
	if client == nil {
		return fmt.Errorf("知识库功能需在主程序中打开插件后使用")
	}
	params, _ := json.Marshal(map[string]interface{}{
		"kb_id": kbID, "title": title, "content": content,
		"source_path": strings.TrimSpace(sourcePath), "doc_id": strings.TrimSpace(docID),
	})
	if timeout <= 0 {
		timeout = kbPushHookTimeout
	}
	raw, err := client.TriggerHookWithTimeout(timeout, plugin.HookRAGCreateDocument, params)
	if err != nil {
		return fmt.Errorf("知识库服务不可用：%w", err)
	}
	var resp kbHookResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return fmt.Errorf("知识库返回数据异常")
	}
	if msg := resp.responseErr(); msg != "" {
		if s.rt.Logger != nil {
			s.rt.Logger.Warnf("[KBPush] push rejected: kb=%s doc_id=%q detail=%s",
				kbID, strings.TrimSpace(docID), msg) // 日志保留原文便于定位
		}
		return fmt.Errorf("%s", sanitizeKBError(msg))
	}
	if s.rt.Logger != nil {
		s.rt.Logger.Infof("[KBPush] pushed document to kb=%s title=%q content_len=%d doc_id=%q",
			kbID, title, len([]rune(content)), strings.TrimSpace(docID))
	}
	return nil
}

// KBRemoveDocuments 从指定知识库移除文档（rag.remove_documents）。
// 用于笔记改回隐私/删除时清理 RAG 文档与向量，防止内容残留。
func (s *HostService) KBRemoveDocuments(kbID string, docIDs []string) error {
	kbID = strings.TrimSpace(kbID)
	if kbID == "" {
		return fmt.Errorf("未指定知识库")
	}
	if len(docIDs) == 0 {
		return nil
	}
	client := s.rt.parentRPC()
	if client == nil {
		return fmt.Errorf("知识库功能需在主程序中打开插件后使用")
	}
	params, _ := json.Marshal(map[string]interface{}{"kb_id": kbID, "doc_ids": docIDs})
	raw, err := client.TriggerHook(plugin.HookRAGRemoveDocuments, params)
	if err != nil {
		return fmt.Errorf("知识库服务不可用：%w", err)
	}
	var resp kbHookResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return fmt.Errorf("知识库返回数据异常")
	}
	if msg := resp.responseErr(); msg != "" {
		return fmt.Errorf("%s", msg)
	}
	if s.rt.Logger != nil {
		s.rt.Logger.Infof("[KBPush] removed %d document(s) from kb=%s", len(docIDs), kbID)
	}
	return nil
}

// kbPushDocument 测试可注入的推送入口：生产等价于 KBPushDocumentWithID。
// 抽出这一层是为了让加库链路（NotesJoinKB）能在单测里模拟知识库通道，
// 验证加库↔移出往返时 push / remove 使用同一个 doc_id，避免重复文档与向量残留。
func (s *HostService) kbPushDocument(kbID, title, content, sourcePath, docID string) error {
	if s.kbPushDocFn != nil {
		return s.kbPushDocFn(kbID, title, content, sourcePath, docID)
	}
	return s.KBPushDocumentWithID(kbID, title, content, sourcePath, docID)
}

// kbRemoveDocuments 测试可注入的移除入口：生产等价于 KBRemoveDocuments。
// 抽出这一层是为了让移出/删除链路（NotesMarkPrivate / removeNoteFromKB）能在单测里
// 捕获实际传给向量库的 doc_ids，验证空 doc_id 历史数据也能被推导清理。
func (s *HostService) kbRemoveDocuments(kbID string, docIDs []string) error {
	if s.kbRemoveDocFn != nil {
		return s.kbRemoveDocFn(kbID, docIDs)
	}
	return s.KBRemoveDocuments(kbID, docIDs)
}

// KBOpenCreatePage 请求主程序前置窗口并跳转到「知识库创建」界面。
// 用于"尚未创建知识库 → 用户同意创建"后的传送动作。
func (s *HostService) KBOpenCreatePage() error {
	client := s.rt.parentRPC()
	if client == nil {
		return fmt.Errorf("请通过主程序打开的插件使用该功能")
	}
	ok, err := client.RequestMainUI(plugin.UIActionKnowledgeCreate, "")
	if err != nil {
		return fmt.Errorf("请求主程序失败：%w", err)
	}
	if !ok {
		return fmt.Errorf("主程序未响应，请手动切换到知识库页面创建")
	}
	if s.rt.Logger != nil {
		s.rt.Logger.Info("[KBPush] requested main app to open knowledge create page")
	}
	return nil
}

// firstNonEmpty 返回首个非空字符串（错误信息兜底拼接用）
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
