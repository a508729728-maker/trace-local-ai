package pickup

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// notesMediaMaxBytes 前端 base64 粘贴/拖入媒体的单文件上限（超限提示改用"插入媒体"按钮）
const notesMediaMaxBytes = 64 << 20 // 64MB

// ==================== 桌面笔记插件（notes）Wails 绑定 ====================
// 前端通过 window.go.pickup.HostService.NotesXxx 调用。
// 所有方法都从 Runtime 惰性取笔记库；库未就绪时返回明确错误，不 panic。

func (s *HostService) notesStore() (*NotesStore, error) {
	st := s.rt.Notes()
	if st == nil {
		return nil, fmt.Errorf("笔记库未初始化")
	}
	return st, nil
}

// NotesList 列出笔记；scope: all（默认）/ archived / trash，keyword / tag 可空。
// 返回的是列表元数据（不含正文），正文由 NotesGet 按需读取，避免大笔记拖垮列表。
func (s *HostService) NotesList(keyword, tag, scope string) ([]*NoteItem, error) {
	st, err := s.notesStore()
	if err != nil {
		return nil, err
	}
	return st.ListMeta(keyword, tag, scope)
}

// NotesGet 读取单篇笔记（含正文）
func (s *HostService) NotesGet(id string) (*NoteItem, error) {
	st, err := s.notesStore()
	if err != nil {
		return nil, err
	}
	return st.Get(id)
}

// NotesGetMeta 只读元数据（不含正文）：超大笔记打开时先取它判断是否需要懒加载，
// 避免几 MB 正文整篇经 IPC 传给前端（那正是「一打开就卡」的来源）。
func (s *HostService) NotesGetMeta(id string) (*NoteItem, error) {
	st, err := s.notesStore()
	if err != nil {
		return nil, err
	}
	return st.GetMeta(id)
}

// NotesPage 读取超大笔记的第 index 页（懒加载，翻到哪页读哪页）
func (s *HostService) NotesPage(id string, index int) (*NotePage, error) {
	st, err := s.notesStore()
	if err != nil {
		return nil, err
	}
	return st.Page(id, index)
}

// NotesOutline 超大笔记的目录（章节标题 + 所在页），供 MD 源码模式下跳转
func (s *HostService) NotesOutline(id string) ([]NoteOutlineItem, error) {
	st, err := s.notesStore()
	if err != nil {
		return nil, err
	}
	return st.Outline(id)
}

// NotesSaveMeta 懒加载模式下只保存标题/标签（正文未加载，不能整篇覆盖）
func (s *HostService) NotesSaveMeta(id, title, tags string) error {
	st, err := s.notesStore()
	if err != nil {
		return err
	}
	return st.SaveMeta(id, title, tags)
}

// NotesFilePath 返回笔记的 md 镜像文件落盘路径（runtime_cache/notes/md/<id>.md）。
// 供「推荐到知识库」时作为文档来源路径（source_path）传递，知识库侧据此解析
// 正文中的相对媒体引用（media/ 引用由主程序媒体目录直接解析，其余相对引用用此目录兜底）。
func (s *HostService) NotesFilePath(id string) (string, error) {
	st, err := s.notesStore()
	if err != nil {
		return "", err
	}
	return st.MirrorPath(id), nil
}

// NotesCreate 新建空白笔记，默认标题"未命名笔记"
func (s *HostService) NotesCreate(title string) (*NoteItem, error) {
	st, err := s.notesStore()
	if err != nil {
		return nil, err
	}
	item, err := st.Create(title, "", "")
	if err != nil {
		return nil, err
	}
	s.rt.Logger.Infof("[Notes] Created note %s (%s)", item.ID, item.Title)
	return item, nil
}

// NotesQuickAdd 快速记录：首行作标题，整段作正文（全局快速捕获入口）
func (s *HostService) NotesQuickAdd(text string) (*NoteItem, error) {
	st, err := s.notesStore()
	if err != nil {
		return nil, err
	}
	text = strings.TrimRight(text, "\r\n")
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("内容为空")
	}
	title := deriveTitle(text, "")
	item, err := st.Create(title, text, "")
	if err != nil {
		return nil, err
	}
	s.rt.Logger.Infof("[Notes] Quick added note %s", item.ID)
	return item, nil
}

// NotesAddTodo 新建待办：以文本为标题，正文写入一条未勾选复选框
func (s *HostService) NotesAddTodo(text string) (*NoteItem, error) {
	st, err := s.notesStore()
	if err != nil {
		return nil, err
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, fmt.Errorf("待办内容为空")
	}
	item, err := st.Create(text, "- [ ] "+text+"\n", "")
	if err != nil {
		return nil, err
	}
	return item, nil
}

// NotesSave 保存标题/正文/标签（前端自动保存调用）。
// 已加入知识库的笔记保存后进入同步队列（doc_id 幂等 upsert），保证 RAG 内容与笔记一致；
// 失败按 2s/5s/10s 退避重试 3 次，耗尽后置 failed 并由前端提示手动重试。
// 队列对同一笔记只保留最新任务：重试等待期间再次保存会覆盖旧任务（见 notes_kb_sync.go）。
func (s *HostService) NotesSave(id, title, content, tags string) error {
	st, err := s.notesStore()
	if err != nil {
		return err
	}
	if err := st.Save(id, title, content, tags); err != nil {
		return err
	}
	// kb_state 不受 Save 影响，保存后读取授权状态
	if item, err := st.Get(id); err == nil && item.KBState {
		s.enqueueNotesKBSync(item)
	}
	return nil
}

// ==================== 知识库授权（状态机 private ↔ kb） ====================
// 流转约束（《插件数据推送与隐私保护规范》v1.0）：
//   加入：调 RAG 成功 → 落库保存 doc_id 映射并置 kb_state=1（一次 UPDATE 原子完成）；
//         RAG 失败不落状态，用户重试即可（doc_id 绑定 note_id，重试天然幂等）。
//   移出/删除：先调 rag.remove_documents 清理文档与向量 → 成功后再落库；
//         任何一步失败即中止且状态不变，防止向量残留。

// notesDocID 笔记的知识库文档 ID：确定性生成，绑定 note_id 保证幂等——
// 重复推送收敛为同一文档，无需读取旧映射即可推算。
func notesDocID(noteID string) string { return "notes-" + noteID }

// kbDocIDForNote 知识库推送所用文档 ID：优先复用落库 doc_id，仅无落库值（首次加库、
// 历史数据）时按笔记 ID 推导。加库与自动同步必须共用此规则——否则 doc_id 被自愈
// 重映射（<id>-<ts>）后，同步会推到另一份文档上，知识库出现重复文档，且移出只清理
// 落库那份，另一份连同向量永久残留（RAG 仍能检索到已移出的笔记）。
func kbDocIDForNote(item *NoteItem) string {
	if item == nil {
		return ""
	}
	if item.DocID != "" {
		return item.DocID
	}
	return notesDocID(item.ID)
}

// NotesJoinKB 将笔记加入知识库（显式授权推送 RAG 与主程序搜索）。
// 流程：调 RAG（幂等 upsert）成功 → 落库 kb_state=1 + kb_id + doc_id。
func (s *HostService) NotesJoinKB(id, kbID string) (*NoteItem, error) {
	st, err := s.notesStore()
	if err != nil {
		return nil, err
	}
	item, err := st.Get(id)
	if err != nil {
		return nil, err
	}
	kbID = strings.TrimSpace(kbID)
	if kbID == "" {
		return nil, fmt.Errorf("未指定知识库")
	}
	if strings.TrimSpace(item.Content) == "" {
		return nil, fmt.Errorf("笔记内容为空")
	}
	// md 镜像在每次 Save 时同步落盘，直接取该路径作来源（RAG 侧媒体引用解析依赖）。
	// 镜像可能因历史数据或外部清理缺失，先按当前内容补写一次，
	// 避免推过去的知识库文档带一个指向不存在文件的 origin_path（媒体引用会全部失效）。
	srcPath := st.MirrorPath(id)
	if _, statErr := os.Stat(srcPath); statErr != nil {
		if werr := st.Save(id, item.Title, item.Content, item.Tags); werr != nil {
			srcPath = "" // 补写失败：退化为不带来源路径推送，不阻断加库
		}
	}
	// 复用上一次加库落库的 doc_id：加入 → 移出 → 再加入 全程同一文档，幂等覆盖。
	docID := kbDocIDForNote(item)
	err = s.kbPushDocument(kbID, item.Title, item.Content, srcPath, docID)
	if err != nil && isKBDocMissingErr(err) {
		// 知识库侧同 ID 文档记录缺失（知识库被重建/迁移，或旧版智能工坊无 upsert 自愈）：
		// 换一个全新 doc_id 走「新建」分支，保证本次加库仍能成功；新 ID 随状态一起落库，
		// 后续保存沿用它继续走幂等更新。
		retryID := fmt.Sprintf("%s-%d", docID, time.Now().Unix())
		if retryErr := s.kbPushDocument(kbID, item.Title, item.Content, srcPath, retryID); retryErr == nil {
			docID, err = retryID, nil
		} else {
			err = retryErr
		}
	}
	if err != nil {
		return nil, fmt.Errorf("推送知识库失败：%w", err) // 不落状态，可重试
	}
	if err := st.SetKBState(id, true, kbID, docID); err != nil {
		return nil, fmt.Errorf("已推送到知识库但本地状态保存失败（重试会覆盖为同一文档）：%w", err)
	}
	s.markNotesKBSynced(id) // 首推已成功，前端状态直接显示「已同步」
	if s.rt.Logger != nil {
		s.rt.Logger.Infof("[Notes] note %s joined KB %s (doc_id=%s)", id, kbID, docID)
	}
	return st.Get(id)
}

// NotesMarkPrivate 将笔记移出知识库（收回授权）：先调 rag.remove_documents 清理文档与向量，
// 成功后落库 kb_state=0（kb_id 保留作下次默认目标）。失败时状态不变（仍为 kb），可重试。
func (s *HostService) NotesMarkPrivate(id string) (*NoteItem, error) {
	st, err := s.notesStore()
	if err != nil {
		return nil, err
	}
	item, err := st.Get(id)
	if err != nil {
		return nil, err
	}
	if item.KBState {
		// 与加库/自动同步共用 kbDocIDForNote：落库 doc_id 优先，空（历史数据）则按笔记 ID 推导。
		// 直接用 item.DocID 会让空 doc_id 笔记移出时传 "" 给向量库，向量侧 "not found, skipping"
		// 仍返回成功，本地状态变 private 但文档/向量永久残留（RAG 仍能检索到已移出笔记）。
		docID := kbDocIDForNote(item)
		if err := s.kbRemoveDocuments(item.KBID, []string{docID}); err != nil {
			return nil, fmt.Errorf("清理知识库文档失败（可重试）：%w", err)
		}
		if err := st.SetKBState(id, false, item.KBID, ""); err != nil {
			return nil, err
		}
		s.clearNotesKBSync(id) // 丢弃在途重试，防止把已移出的内容重新推回知识库
		if s.rt.Logger != nil {
			s.rt.Logger.Infof("[Notes] note %s marked private (doc_id=%s removed)", id, docID)
		}
	}
	return st.Get(id)
}

// removeNoteFromKB 单笔记授权清理：kb 状态时先移除 RAG 文档再落库 private；失败返回错误且状态不变。
func (s *HostService) removeNoteFromKB(st *NotesStore, item *NoteItem) error {
	if !item.KBState {
		return nil
	}
	docID := kbDocIDForNote(item) // 与加库同规则，防止历史空 doc_id 笔记删除后向量残留
	if err := s.kbRemoveDocuments(item.KBID, []string{docID}); err != nil {
		return fmt.Errorf("清理知识库文档失败，已中止操作（可重试）：%w", err)
	}
	if err := st.SetKBState(item.ID, false, item.KBID, ""); err != nil {
		return err
	}
	s.clearNotesKBSync(item.ID) // 丢弃在途重试，避免已删除笔记的内容被重新推送
	return nil
}

// NotesDelete 移入回收站（软删除）。已授权笔记先收回知识库授权（清理文档与向量），
// 防止回收站内容继续留在 RAG；恢复后如需继续参与知识库，重新「加入知识库」即可（幂等）。
func (s *HostService) NotesDelete(id string) error {
	st, err := s.notesStore()
	if err != nil {
		return err
	}
	item, err := st.Get(id)
	if err != nil {
		return err
	}
	if item.KBState && !item.Trashed {
		if err := s.removeNoteFromKB(st, item); err != nil {
			return err
		}
	}
	return st.SetTrashed(id, true)
}

// NotesRestore 从回收站恢复
func (s *HostService) NotesRestore(id string) error {
	st, err := s.notesStore()
	if err != nil {
		return err
	}
	return st.SetTrashed(id, false)
}

// NotesDeleteForever 彻底删除（先收回知识库授权防向量残留，并清理不再被引用的媒体文件）
func (s *HostService) NotesDeleteForever(id string) error {
	st, err := s.notesStore()
	if err != nil {
		return err
	}
	item, err := st.Get(id)
	if err != nil {
		return err
	}
	if err := s.removeNoteFromKB(st, item); err != nil {
		return err
	}
	if err := st.DeleteForever(id); err != nil {
		return err
	}
	st.GCMedia()
	return nil
}

// NotesEmptyTrash 清空回收站（先批量清理其中已授权笔记的 RAG 文档与向量，防内容残留，
// 并清理不再被引用的媒体文件）
func (s *HostService) NotesEmptyTrash() error {
	st, err := s.notesStore()
	if err != nil {
		return err
	}
	byKB, err := st.KBTrashDocIDs()
	if err != nil {
		return err
	}
	for kbID, docIDs := range byKB {
		if err := s.KBRemoveDocuments(kbID, docIDs); err != nil {
			return fmt.Errorf("清理知识库文档失败，已中止清空（可重试）：%w", err)
		}
	}
	if err := st.EmptyTrash(); err != nil {
		return err
	}
	st.GCMedia()
	return nil
}

// NotesSetPinned 置顶/取消置顶
func (s *HostService) NotesSetPinned(id string, pinned bool) error {
	st, err := s.notesStore()
	if err != nil {
		return err
	}
	return st.SetPinned(id, pinned)
}

// NotesSetArchived 归档/取消归档
func (s *HostService) NotesSetArchived(id string, archived bool) error {
	st, err := s.notesStore()
	if err != nil {
		return err
	}
	return st.SetArchived(id, archived)
}

// ==================== 批量管理 ====================
// 逐篇执行、逐篇计错：单篇失败不中断批次（内容为空 / 知识库不可达 / 不在回收站等），
// 结果以 {ok, total, failed:[{id,title,error}]} 返回给前端做汇总展示与失败重试。

// notesBatchFailure 批量操作中单篇失败明细
type notesBatchFailure struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Error string `json:"error"`
}

func notesBatchResult(ok, total int, failed []notesBatchFailure) map[string]interface{} {
	return map[string]interface{}{"ok": ok, "total": total, "failed": failed}
}

// notesBatchRun 去重后逐篇执行 action；返回汇总结果。未知笔记计入失败清单。
func (s *HostService) notesBatchRun(ids []string, action func(st *NotesStore, item *NoteItem) error) map[string]interface{} {
	st, err := s.notesStore()
	if err != nil {
		return notesBatchResult(0, 0, []notesBatchFailure{{Error: err.Error()}})
	}
	seen := make(map[string]bool, len(ids))
	ok, total := 0, 0
	failed := make([]notesBatchFailure, 0)
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		total++
		item, gerr := st.Get(id)
		if gerr != nil || item == nil {
			failed = append(failed, notesBatchFailure{ID: id, Error: "笔记不存在"})
			continue
		}
		if aerr := action(st, item); aerr != nil {
			failed = append(failed, notesBatchFailure{ID: id, Title: item.Title, Error: aerr.Error()})
		} else {
			ok++
		}
	}
	if s.rt.Logger != nil {
		s.rt.Logger.Infof("[Notes] batch done ok=%d total=%d failed=%d", ok, total, len(failed))
	}
	return notesBatchResult(ok, total, failed)
}

// NotesBatchJoinKB 批量加入知识库（统一目标库）：逐篇推送 RAG 成功后落库授权，
// 复用单篇 NotesJoinKB 的幂等逻辑（doc_id 复用，重试覆盖同一文档）。
func (s *HostService) NotesBatchJoinKB(ids []string, kbID string) map[string]interface{} {
	kbID = strings.TrimSpace(kbID)
	if kbID == "" {
		return notesBatchResult(0, 0, []notesBatchFailure{{Error: "未指定知识库"}})
	}
	return s.notesBatchRun(ids, func(st *NotesStore, item *NoteItem) error {
		if item.Trashed {
			return fmt.Errorf("笔记在回收站中")
		}
		_, err := s.NotesJoinKB(item.ID, kbID)
		return err
	})
}

// NotesBatchMarkPrivate 批量移出知识库（收回授权并清理文档与向量）
func (s *HostService) NotesBatchMarkPrivate(ids []string) map[string]interface{} {
	return s.notesBatchRun(ids, func(st *NotesStore, item *NoteItem) error {
		if !item.KBState {
			return fmt.Errorf("未加入知识库")
		}
		_, err := s.NotesMarkPrivate(item.ID)
		return err
	})
}

// NotesBatchDelete 批量移入回收站（软删除；已授权的先收回知识库授权）
func (s *HostService) NotesBatchDelete(ids []string) map[string]interface{} {
	return s.notesBatchRun(ids, func(st *NotesStore, item *NoteItem) error {
		return s.NotesDelete(item.ID)
	})
}

// NotesBatchRestore 批量从回收站恢复
func (s *HostService) NotesBatchRestore(ids []string) map[string]interface{} {
	return s.notesBatchRun(ids, func(st *NotesStore, item *NoteItem) error {
		if !item.Trashed {
			return fmt.Errorf("不在回收站中")
		}
		return st.SetTrashed(item.ID, false)
	})
}

// NotesBatchDeleteForever 批量彻底删除（先收回知识库授权防向量残留，并清理媒体）
func (s *HostService) NotesBatchDeleteForever(ids []string) map[string]interface{} {
	return s.notesBatchRun(ids, func(st *NotesStore, item *NoteItem) error {
		return s.NotesDeleteForever(item.ID)
	})
}

// NotesBatchSetArchived 批量归档 / 取消归档
func (s *HostService) NotesBatchSetArchived(ids []string, archived bool) map[string]interface{} {
	return s.notesBatchRun(ids, func(st *NotesStore, item *NoteItem) error {
		if archived && item.Trashed {
			return fmt.Errorf("笔记在回收站中")
		}
		return st.SetArchived(item.ID, archived)
	})
}

// NotesBatchSetPinned 批量置顶 / 取消置顶
func (s *HostService) NotesBatchSetPinned(ids []string, pinned bool) map[string]interface{} {
	return s.notesBatchRun(ids, func(st *NotesStore, item *NoteItem) error {
		if item.Trashed {
			return fmt.Errorf("笔记在回收站中")
		}
		return st.SetPinned(item.ID, pinned)
	})
}

// NotesTags 全部标签
func (s *HostService) NotesTags() ([]string, error) {
	st, err := s.notesStore()
	if err != nil {
		return nil, err
	}
	return st.Tags()
}

// NotesStats 统计信息（含数据目录路径）。
// standalone=true 表示独立运行（无知识库提交通道），前端据此隐藏知识库相关 UI。
func (s *HostService) NotesStats() (map[string]interface{}, error) {
	st, err := s.notesStore()
	if err != nil {
		return nil, err
	}
	out, err := st.Stats()
	if err != nil {
		return nil, err
	}
	out["standalone"] = s.rt != nil && s.rt.Standalone
	return out, nil
}

// NotesTodoList 聚合待办；includeDone=true 时含已完成项
func (s *HostService) NotesTodoList(includeDone bool) ([]*TodoItem, error) {
	st, err := s.notesStore()
	if err != nil {
		return nil, err
	}
	return st.TodoList(includeDone)
}

// NotesTodoToggle 翻转待办勾选状态（回写 Markdown 复选框）
func (s *HostService) NotesTodoToggle(noteID string, line int) error {
	st, err := s.notesStore()
	if err != nil {
		return err
	}
	return st.TodoToggle(noteID, line)
}

// NotesTodoSetDue 设置/清除待办到期提醒（due 空串=清除；格式 "2006-01-02 15:04"）。
// 到期时间写回待办行文本尾部 @token，随行编辑/移动保持一致
func (s *HostService) NotesTodoSetDue(noteID string, line int, due string) error {
	st, err := s.notesStore()
	if err != nil {
		return err
	}
	if err := st.TodoSetDue(noteID, line, due); err != nil {
		return err
	}
	if s.rt.Logger != nil {
		s.rt.Logger.Infof("[Notes] todo due set: note=%s line=%d due=%q", noteID, line, due)
	}
	return nil
}

// NotesAppVersion 返回插件版本号（前端品牌区显示用）
func (s *HostService) NotesAppVersion() string {
	return AppVersion
}

// NotesExport 导出单篇为 Markdown 文件（系统保存对话框）；用户取消返回空串
func (s *HostService) NotesExport(id string) (string, error) {
	st, err := s.notesStore()
	if err != nil {
		return "", err
	}
	item, err := st.Get(id)
	if err != nil {
		return "", err
	}
	ctx := s.rt.WailsCtx()
	if ctx == nil {
		return "", fmt.Errorf("窗口上下文未就绪")
	}
	dest, err := runtime.SaveFileDialog(ctx, runtime.SaveDialogOptions{
		Title:           "导出笔记为 Markdown",
		DefaultFilename: safeFilename(item.Title) + ".md",
		Filters:         []runtime.FileFilter{{DisplayName: "Markdown 文件", Pattern: "*.md"}},
	})
	if err != nil {
		return "", err
	}
	if dest == "" {
		return "", nil // 用户取消
	}
	if err := os.WriteFile(dest, []byte(MarkdownText(item.Title, item.Content)), 0644); err != nil {
		return "", err
	}
	s.rt.Logger.Infof("[Notes] Exported note %s -> %s", id, dest)
	return dest, nil
}

// NotesExportHTML 导出单篇为独立 HTML 文件（系统保存对话框）；用户取消返回空串。
// html 由前端用与阅读预览同一套渲染管线生成；正文里的 media/<文件> 引用在此改写为
// 绝对 file:// URL，脱离应用打开后图片/视频仍可显示。
func (s *HostService) NotesExportHTML(id, html string) (string, error) {
	st, err := s.notesStore()
	if err != nil {
		return "", err
	}
	item, err := st.Get(id)
	if err != nil {
		return "", err
	}
	ctx := s.rt.WailsCtx()
	if ctx == nil {
		return "", fmt.Errorf("窗口上下文未就绪")
	}
	dest, err := runtime.SaveFileDialog(ctx, runtime.SaveDialogOptions{
		Title:           "导出笔记为 HTML",
		DefaultFilename: safeFilename(item.Title) + ".html",
		Filters:         []runtime.FileFilter{{DisplayName: "HTML 文件", Pattern: "*.html"}},
	})
	if err != nil {
		return "", err
	}
	if dest == "" {
		return "", nil // 用户取消
	}
	if err := os.WriteFile(dest, []byte(st.absolutizeMediaRefs(html)), 0644); err != nil {
		return "", err
	}
	s.rt.Logger.Infof("[Notes] Exported note %s -> %s (html)", id, dest)
	return dest, nil
}

// notesExportPDFTimeout Edge 无头打印超时：常规 1-3s，留足冷启动余量
const notesExportPDFTimeout = 60 * time.Second

// NotesExportPDF 导出单篇为 PDF 文件（系统保存对话框）；用户取消返回空串。
// 实现：把前端生成的 HTML 落到临时文件，用本机 Edge 的 --headless --print-to-pdf
// 直出真实 .pdf；本机没有 Edge 时返回错误，前端据此回退到系统打印对话框（另存为 PDF）。
func (s *HostService) NotesExportPDF(id, html string) (string, error) {
	st, err := s.notesStore()
	if err != nil {
		return "", err
	}
	item, err := st.Get(id)
	if err != nil {
		return "", err
	}
	ctx := s.rt.WailsCtx()
	if ctx == nil {
		return "", fmt.Errorf("窗口上下文未就绪")
	}
	edge := findEdgeExe()
	if edge == "" {
		return "", fmt.Errorf("未找到 Microsoft Edge，无法直接生成 PDF")
	}
	dest, err := runtime.SaveFileDialog(ctx, runtime.SaveDialogOptions{
		Title:           "导出笔记为 PDF",
		DefaultFilename: safeFilename(item.Title) + ".pdf",
		Filters:         []runtime.FileFilter{{DisplayName: "PDF 文件", Pattern: "*.pdf"}},
	})
	if err != nil {
		return "", err
	}
	if dest == "" {
		return "", nil // 用户取消
	}
	if err := printHTMLToPDF(st.absolutizeMediaRefs(html), dest); err != nil {
		return "", err
	}
	s.rt.Logger.Infof("[Notes] Exported note %s -> %s (pdf)", id, dest)
	return dest, nil
}

// printHTMLToPDF 用本机 Edge 的无头模式把 HTML 打印成 PDF（调用方需先确认 findEdgeExe 可用）。
func printHTMLToPDF(html, dest string) error {
	edge := findEdgeExe()
	if edge == "" {
		return fmt.Errorf("未找到 Microsoft Edge，无法直接生成 PDF")
	}
	tmpDir, err := os.MkdirTemp("", "notes-pdf-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)
	tmpHTML := filepath.Join(tmpDir, "note.html")
	if err := os.WriteFile(tmpHTML, []byte(html), 0644); err != nil {
		return err
	}
	runCtx, cancel := context.WithTimeout(context.Background(), notesExportPDFTimeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, edge,
		"--headless=new",
		"--disable-gpu",
		"--allow-file-access-from-files",
		"--no-pdf-header-footer",
		"--no-first-run",
		"--no-default-browser-check",
		"--user-data-dir="+filepath.Join(tmpDir, "profile"),
		"--print-to-pdf="+dest,
		pathToFileURL(tmpHTML),
	)
	// 不用 CombinedOutput：Edge 会派生子进程并继承管道，父进程退出后管道不关闭会一直阻塞
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("PDF 生成失败：%v", err)
	}
	fi, err := os.Stat(dest)
	if err != nil || fi.Size() == 0 {
		return fmt.Errorf("PDF 生成失败：未产出文件")
	}
	return nil
}

// mediaAttrRefRe 匹配导出 HTML 中的媒体引用属性（src/href="media/<文件>"）
var mediaAttrRefRe = regexp.MustCompile(`(src|href)="media/([^"]+)"`)

// absolutizeMediaRefs 把导出 HTML 的媒体相对引用改写为绝对 file:// URL。
// 笔记正文以 media/<文件> 相对引用媒体（由插件 AssetServer 提供），导出后不再经过
// AssetServer，必须落到磁盘绝对路径，图片/视频才能在浏览器与 PDF 渲染中加载。
func (st *NotesStore) absolutizeMediaRefs(html string) string {
	return mediaAttrRefRe.ReplaceAllStringFunc(html, func(m string) string {
		sub := mediaAttrRefRe.FindStringSubmatch(m)
		return sub[1] + `="` + pathToFileURL(filepath.Join(st.mediaDir, sub[2])) + `"`
	})
}

// pathToFileURL 把本地绝对路径转成 file:// URL（空格等字符会被转义）
func pathToFileURL(p string) string {
	u := &url.URL{Scheme: "file", Path: "/" + filepath.ToSlash(p)}
	return u.String()
}

// findEdgeExe 定位本机 Microsoft Edge 可执行文件；未安装返回空串。
// 只查常见安装位置，不依赖注册表，避免给非 Windows 构建引入平台专用依赖。
func findEdgeExe() string {
	for _, p := range []string{
		filepath.Join(os.Getenv("ProgramFiles(x86)"), `Microsoft\Edge\Application\msedge.exe`),
		filepath.Join(os.Getenv("ProgramFiles"), `Microsoft\Edge\Application\msedge.exe`),
		filepath.Join(os.Getenv("LOCALAPPDATA"), `Microsoft\Edge\Application\msedge.exe`),
	} {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

// NotesPickExportDir 弹出目录选择框（「导出全部」用）；用户取消返回空串。
func (s *HostService) NotesPickExportDir() (string, error) {
	ctx := s.rt.WailsCtx()
	if ctx == nil {
		return "", fmt.Errorf("窗口上下文未就绪")
	}
	return runtime.OpenDirectoryDialog(ctx, runtime.OpenDialogOptions{Title: "选择导出目录"})
}

// NotesExportOneToDir 把单篇按 format（md/html/pdf）写入指定目录，返回写入的文件路径。
// 「导出全部」逐篇调用：前端逐篇渲染并上报进度，避免几十上百篇一次性渲染卡住界面。
func (s *HostService) NotesExportOneToDir(id, dir, format, html string) (string, error) {
	if dir == "" {
		return "", fmt.Errorf("导出目录为空")
	}
	st, err := s.notesStore()
	if err != nil {
		return "", err
	}
	item, err := st.Get(id)
	if err != nil {
		return "", err
	}
	switch format {
	case "md":
		dest := filepath.Join(dir, safeFilename(item.Title)+"-"+item.ID+".md")
		return dest, os.WriteFile(dest, []byte(MarkdownText(item.Title, item.Content)), 0644)
	case "html":
		dest := filepath.Join(dir, safeFilename(item.Title)+"-"+item.ID+".html")
		return dest, os.WriteFile(dest, []byte(st.absolutizeMediaRefs(html)), 0644)
	case "pdf":
		dest := filepath.Join(dir, safeFilename(item.Title)+"-"+item.ID+".pdf")
		return dest, printHTMLToPDF(st.absolutizeMediaRefs(html), dest)
	default:
		return "", fmt.Errorf("不支持的导出格式：%s", format)
	}
}

// NotesImport 从 Markdown / 文本文件导入（多选）；返回成功导入篇数。
// 编码识别不可信时返回 uncertain 列表，前端提示用户可在编辑页「修复乱码」里手动指定编码。
// 每个成功导入的文件都会把原始字节存档到 notes/imports/，后续任何编码问题都能在软件内重新转码，
// 不需要用户回头重新导入一次。
func (s *HostService) NotesImport() (map[string]interface{}, error) {
	ctx := s.rt.WailsCtx()
	if ctx == nil {
		return nil, fmt.Errorf("窗口上下文未就绪")
	}
	paths, err := runtime.OpenMultipleFilesDialog(ctx, runtime.OpenDialogOptions{
		Title: "选择要导入的文件（Markdown / 文本 / 办公文档）",
		Filters: []runtime.FileFilter{
			{DisplayName: "Markdown / 文本", Pattern: "*.md;*.markdown;*.txt"},
			{DisplayName: "办公文档", Pattern: "*.pdf;*.docx;*.xlsx;*.pptx;*.doc;*.xls;*.ppt;*.rtf;*.wps;*.et;*.dps;*.odt;*.ods;*.odp"},
			{DisplayName: "全部支持格式", Pattern: "*.md;*.markdown;*.txt;*.pdf;*.docx;*.xlsx;*.pptx;*.doc;*.xls;*.ppt;*.rtf;*.wps;*.et;*.dps;*.odt;*.ods;*.odp"},
		},
	})
	if err != nil {
		return nil, err
	}
	// 与文件夹导入共用单文件链路（文本转码/存档 + 办公文档 extract 提取 + 失败清单）
	return s.NotesImportPaths(paths)
}

// NotesEncodings 「修复乱码」面板可选编码列表
func (s *HostService) NotesEncodings() []string {
	return SupportedEncodings
}

// NotesImportInfo 读取笔记的导入存档信息（是否可重新转码 / 检测到的编码 / 当前乱码占比）
func (s *HostService) NotesImportInfo(id string) (*ImportInfo, error) {
	st, err := s.notesStore()
	if err != nil {
		return nil, err
	}
	return st.ImportInfo(id)
}

// NotesDecodePreview 用指定编码重新解码存档原文件，返回预览片段（不落库），供用户挑选正确编码
func (s *HostService) NotesDecodePreview(id, encoding string) (*DecodePreview, error) {
	st, err := s.notesStore()
	if err != nil {
		return nil, err
	}
	return st.PreviewImportDecode(id, encoding)
}

// NotesFixMojibake 就地逆转"UTF-8 被当成 GBK 解码"的乱码片段（无需原文件存档）。
// 用于混编码文件：GBK 正文里粘进了 UTF-8 段落，换任何单一编码都解不对，只能按片段还原。
func (s *HostService) NotesFixMojibake(id string) (map[string]interface{}, error) {
	st, err := s.notesStore()
	if err != nil {
		return nil, err
	}
	res, err := st.FixMojibake(id)
	if err != nil {
		return nil, err
	}
	if s.rt.Logger != nil {
		s.rt.Logger.Infof("[Notes] note %s demojibake: %v segments", id, res["changed"])
	}
	if item, gerr := st.Get(id); gerr == nil && item.KBState {
		s.enqueueNotesKBSync(item)
	}
	return res, nil
}

// NotesRepairEncoding 用指定编码重新转码并覆盖正文与 Markdown 镜像（软件内修复乱码，无需重新导入）
func (s *HostService) NotesRepairEncoding(id, encoding string) (map[string]interface{}, error) {
	st, err := s.notesStore()
	if err != nil {
		return nil, err
	}
	res, err := st.RepairImportEncoding(id, encoding)
	if err != nil {
		return nil, err
	}
	if s.rt.Logger != nil {
		s.rt.Logger.Infof("[Notes] note %s re-decoded as %s (bad %v -> %v)", id, res["encoding"], res["old_bad"], res["new_bad"])
	}
	// 已加入知识库的笔记，正文变了要重新同步（与保存后同步同一队列，幂等 upsert）
	if item, gerr := st.Get(id); gerr == nil && item.KBState {
		s.enqueueNotesKBSync(item)
	}
	return res, nil
}

// NotesPickMedia 通过系统对话框选择图片/视频并复制进笔记媒体库；返回正文引用 media/<文件名>，取消返回空串。
// kind: image（默认）/ video / audio / file
func (s *HostService) NotesPickMedia(kind string) (string, error) {
	st, err := s.notesStore()
	if err != nil {
		return "", err
	}
	ctx := s.rt.WailsCtx()
	if ctx == nil {
		return "", fmt.Errorf("窗口上下文未就绪")
	}
	opts := runtime.OpenDialogOptions{Title: "选择图片"}
	switch kind {
	case "video":
		opts.Title = "选择视频"
		opts.Filters = []runtime.FileFilter{{DisplayName: "视频文件", Pattern: "*.mp4;*.webm;*.mov;*.mkv;*.avi;*.m4v;*.wmv"}}
	case "audio":
		opts.Title = "选择音频"
		opts.Filters = []runtime.FileFilter{{DisplayName: "音频文件", Pattern: "*.mp3;*.wav;*.m4a;*.ogg;*.flac;*.aac"}}
	case "file":
		opts.Title = "选择文件"
	default: // image
		opts.Filters = []runtime.FileFilter{{DisplayName: "图片文件", Pattern: "*.png;*.jpg;*.jpeg;*.gif;*.webp;*.bmp;*.svg"}}
	}
	src, err := runtime.OpenFileDialog(ctx, opts)
	if err != nil {
		return "", err
	}
	if src == "" {
		return "", nil // 用户取消
	}
	ref, err := st.ImportMediaFile(src)
	if err != nil {
		return "", err
	}
	s.rt.Logger.Infof("[Notes] Imported media %s -> %s", src, ref)
	return ref, nil
}

// NotesImportMediaPath 导入磁盘上的媒体文件（拖拽入口，路径由前端文件拖放提供）
func (s *HostService) NotesImportMediaPath(srcPath string) (string, error) {
	st, err := s.notesStore()
	if err != nil {
		return "", err
	}
	ref, err := st.ImportMediaFile(srcPath)
	if err != nil {
		return "", err
	}
	return ref, nil
}

// NotesSaveMediaBytes 保存前端传入的 base64 媒体（粘贴图片等）；返回正文引用 media/<文件名>
func (s *HostService) NotesSaveMediaBytes(filename, dataBase64 string) (string, error) {
	st, err := s.notesStore()
	if err != nil {
		return "", err
	}
	data, err := base64.StdEncoding.DecodeString(dataBase64)
	if err != nil {
		return "", fmt.Errorf("媒体解码失败: %w", err)
	}
	if len(data) > notesMediaMaxBytes {
		return "", fmt.Errorf("媒体过大（超过 %dMB），请改用「插入媒体」按钮", notesMediaMaxBytes>>20)
	}
	return st.SaveMedia(filename, data)
}

// NotesCopyText 复制文本到剪贴板（复制正文/待办文本）
func (s *HostService) NotesCopyText(text string) error {
	return CopyText(text)
}

// NotesDataDir 返回数据目录路径（前端展示，便于用户定位）
func (s *HostService) NotesDataDir() string {
	if st := s.rt.Notes(); st != nil {
		return st.DataDir()
	}
	return ""
}

// NotesRevealDataDir 在资源管理器中打开数据目录
func (s *HostService) NotesRevealDataDir() error {
	st := s.rt.Notes()
	if st == nil {
		return fmt.Errorf("笔记库未初始化")
	}
	cmd := exec.Command("explorer", st.DataDir())
	cmd.SysProcAttr = utils.HiddenSysProcAttr()
	if err := cmd.Start(); err != nil {
		return err
	}
	return nil
}
