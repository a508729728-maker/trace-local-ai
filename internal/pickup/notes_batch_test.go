package pickup

import (
	"fmt"
	"strings"
	"testing"
)

// ==================== doc_id 选择规则（加库 / 自动同步共用） ====================

// TestKBDocIDForNote 落库 doc_id 优先：曾自愈重映射的笔记（<id>-<ts>）全程沿用新 ID，
// 首次加库与历史数据回退到按笔记 ID 推导的确定性 ID。
func TestKBDocIDForNote(t *testing.T) {
	if got := kbDocIDForNote(&NoteItem{ID: "n1"}); got != "notes-n1" {
		t.Fatalf("无落库 doc_id 时 = %q, want notes-n1", got)
	}
	if got := kbDocIDForNote(&NoteItem{ID: "n1", DocID: "notes-n1-1770000000"}); got != "notes-n1-1770000000" {
		t.Fatalf("有落库 doc_id 时 = %q, want notes-n1-1770000000（不得回退原始 ID）", got)
	}
	if got := kbDocIDForNote(nil); got != "" {
		t.Fatalf("nil item = %q, want 空串", got)
	}
}

// TestReloadNotesKBSyncTaskUsesStoredDocID 启动回灌重建任务时必须复用落库 doc_id：
// 否则自愈重映射后自动同步会把内容推到另一份文档上（重复文档 + 移出清理不到 → RAG 残留）。
func TestReloadNotesKBSyncTaskUsesStoredDocID(t *testing.T) {
	svc, st := newTestHost(t)

	n, err := st.Create("回灌", "正文", "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// 模拟 doc_id 被自愈重映射后落库的形态
	if err := st.SetKBState(n.ID, true, "kb1", "notes-"+n.ID+"-1770000000"); err != nil {
		t.Fatalf("SetKBState: %v", err)
	}

	task, ok := svc.reloadNotesKBSyncTask(n.ID)
	if !ok {
		t.Fatal("已加库笔记回灌应成功")
	}
	if task.docID != "notes-"+n.ID+"-1770000000" {
		t.Fatalf("回灌 doc_id = %q, want 落库值 notes-%s-1770000000", task.docID, n.ID)
	}
	if task.kbID != "kb1" || task.content != "正文" {
		t.Fatalf("回灌任务快照不符: %+v", task)
	}

	// 历史数据无 doc_id：回退按笔记 ID 推导
	if err := st.SetKBState(n.ID, true, "kb1", ""); err != nil {
		t.Fatalf("SetKBState: %v", err)
	}
	task, ok = svc.reloadNotesKBSyncTask(n.ID)
	if !ok || task.docID != "notes-"+n.ID {
		t.Fatalf("空 doc_id 应回退 notesDocID, got ok=%v docID=%q", ok, task.docID)
	}

	// 已移出知识库的笔记不回灌
	if err := st.SetKBState(n.ID, false, "kb1", ""); err != nil {
		t.Fatalf("SetKBState: %v", err)
	}
	if _, ok := svc.reloadNotesKBSyncTask(n.ID); ok {
		t.Fatal("未加库笔记不应回灌任务")
	}
}

// ==================== 批量管理接口 ====================

// batchResultOf 从批量接口返回的 map 中取汇总（ok/total/failed）
func batchResultOf(t *testing.T, r map[string]interface{}) (ok, total int, failed []notesBatchFailure) {
	t.Helper()
	if r == nil {
		t.Fatal("批量结果为 nil")
	}
	okv, _ := r["ok"].(int)
	totalv, _ := r["total"].(int)
	ok, total = okv, totalv
	if fs, exists := r["failed"].([]notesBatchFailure); exists {
		failed = fs
	}
	return ok, total, failed
}

// TestNotesBatchStateOps 批量置顶/取消置顶、归档/取消归档、删除/恢复/彻底删除；
// 同批次重复 ID 只执行一次，未标注进回收站/归档的流转互不干扰。
func TestNotesBatchStateOps(t *testing.T) {
	svc, st := newTestHost(t)

	ids := []string{}
	for i := 0; i < 3; i++ {
		n, err := st.Create("笔记"+string(rune('A'+i)), "内容", "")
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		ids = append(ids, n.ID)
	}

	// 批量置顶：重复 ID 去重后只算一篇
	ok, total, failed := batchResultOf(t, svc.NotesBatchSetPinned([]string{ids[0], ids[1], ids[0], ""}, true))
	if ok != 2 || total != 2 || len(failed) != 0 {
		t.Fatalf("批量置顶汇总不符: ok=%d total=%d failed=%v", ok, total, failed)
	}
	for i := 0; i < 2; i++ {
		item, _ := st.Get(ids[i])
		if !item.Pinned {
			t.Fatalf("笔记 %s 应已置顶", ids[i])
		}
	}

	// 批量取消置顶
	ok, _, failed = batchResultOf(t, svc.NotesBatchSetPinned(ids[:2], false))
	if ok != 2 || len(failed) != 0 {
		t.Fatalf("批量取消置顶不符: ok=%d failed=%v", ok, failed)
	}
	item, _ := st.Get(ids[0])
	if item.Pinned {
		t.Fatal("取消置顶后 Pinned 应为 false")
	}

	// 批量归档 + 取消归档
	ok, _, failed = batchResultOf(t, svc.NotesBatchSetArchived(ids[1:], true))
	if ok != 2 || len(failed) != 0 {
		t.Fatalf("批量归档不符: ok=%d failed=%v", ok, failed)
	}
	item, _ = st.Get(ids[2])
	if !item.Archived {
		t.Fatal("笔记应已归档")
	}
	ok, _, failed = batchResultOf(t, svc.NotesBatchSetArchived(ids[1:], false))
	if ok != 2 || len(failed) != 0 {
		t.Fatalf("批量取消归档不符: ok=%d failed=%v", ok, failed)
	}

	// 批量删除（软删除）→ 回收站恢复 → 不在回收站时报错
	ok, _, failed = batchResultOf(t, svc.NotesBatchDelete([]string{ids[1]}))
	if ok != 1 || len(failed) != 0 {
		t.Fatalf("批量删除不符: ok=%d failed=%v", ok, failed)
	}
	item, _ = st.Get(ids[1])
	if !item.Trashed {
		t.Fatal("删除后应在回收站")
	}
	if _, _, failed = batchResultOf(t, svc.NotesBatchRestore([]string{ids[1]})); len(failed) != 0 {
		t.Fatalf("批量恢复失败: %v", failed)
	}
	item, _ = st.Get(ids[1])
	if item.Trashed {
		t.Fatal("恢复后不应在回收站")
	}
	ok, total, failed = batchResultOf(t, svc.NotesBatchRestore([]string{ids[1]}))
	if ok != 0 || total != 1 || len(failed) != 1 || failed[0].Error != "不在回收站中" {
		t.Fatalf("重复恢复应逐篇报错: ok=%d total=%d failed=%v", ok, total, failed)
	}

	// 批量彻底删除后笔记不存在
	if _, _, failed = batchResultOf(t, svc.NotesBatchDeleteForever([]string{ids[1]})); len(failed) != 0 {
		t.Fatalf("批量彻底删除失败: %v", failed)
	}
	if _, err := st.Get(ids[1]); err == nil {
		t.Fatal("彻底删除后 Get 应报错")
	}

	// 混入不存在的 id：计入失败清单，不影响其余
	ok, total, failed = batchResultOf(t, svc.NotesBatchSetPinned([]string{ids[0], "ghost-id"}, true))
	if ok != 1 || total != 2 || len(failed) != 1 || failed[0].ID != "ghost-id" || failed[0].Error != "笔记不存在" {
		t.Fatalf("未知 id 应进失败清单: ok=%d total=%d failed=%v", ok, total, failed)
	}
}

// TestNotesBatchKBFailuresCaptured 批量加库/移出在独立裸跑（无主程序托管）下逐篇计错，
// 单篇失败不中断批次，失败清单带可读原因；未指定知识库直接整体拒绝。
func TestNotesBatchKBFailuresCaptured(t *testing.T) {
	svc, st := newTestHost(t)

	n1, _ := st.Create("甲", "内容甲", "")
	n2, _ := st.Create("乙", "内容乙", "")
	nTrash, _ := st.Create("回收站笔记", "内容", "")
	_ = st.SetTrashed(nTrash.ID, true)

	// 未指定知识库：整体拒绝
	ok, total, failed := batchResultOf(t, svc.NotesBatchJoinKB([]string{n1.ID}, "  "))
	if ok != 0 || total != 0 || len(failed) != 1 || failed[0].Error != "未指定知识库" {
		t.Fatalf("空 kbID 应整体拒绝: ok=%d total=%d failed=%v", ok, total, failed)
	}

	// 独立裸跑无 KB 通道：逐篇失败但批次继续
	ok, total, failed = batchResultOf(t, svc.NotesBatchJoinKB([]string{n1.ID, n2.ID}, "kb1"))
	if ok != 0 || total != 2 || len(failed) != 2 {
		t.Fatalf("无 KB 通道应逐篇失败: ok=%d total=%d failed=%v", ok, total, failed)
	}
	for _, f := range failed {
		if !strings.Contains(f.Error, "知识库") {
			t.Fatalf("失败原因应可读: %+v", f)
		}
	}

	// 未加入知识库的笔记批量移出：逐篇报「未加入知识库」
	ok, total, failed = batchResultOf(t, svc.NotesBatchMarkPrivate([]string{n1.ID, n2.ID}))
	if ok != 0 || total != 2 || len(failed) != 2 {
		t.Fatalf("批量移出应逐篇报错: ok=%d total=%d failed=%v", ok, total, failed)
	}
	if failed[0].Error != "未加入知识库" {
		t.Fatalf("移出失败原因不符: %q", failed[0].Error)
	}

	// 回收站中的笔记不允许批量加库
	ok, total, failed = batchResultOf(t, svc.NotesBatchJoinKB([]string{nTrash.ID}, "kb1"))
	if ok != 0 || total != 1 || len(failed) != 1 || failed[0].Error != "笔记在回收站中" {
		t.Fatalf("回收站笔记加库应拒绝: ok=%d total=%d failed=%v", ok, total, failed)
	}
}

// ==================== 移出/删除：空 doc_id 历史笔记必须用推导 ID 清理 ====================

// captureKbRemove 注入 HostService.kbRemoveDocFn，返回实际收到的 (kbID, docIDs) 捕获器。
// 多次调用（批量场景）会累加到 docs，gotKB 取最后一次。
func captureKbRemove(svc *HostService) (called *bool, gotKB *string, gotDocs *[]string) {
	c := false
	var kb string
	var docs []string
	svc.kbRemoveDocFn = func(kbID string, docIDs []string) error {
		c = true
		kb = kbID
		docs = append(docs, docIDs...) // 累加，不得覆盖（批量逐篇调用）
		return nil
	}
	return &c, &kb, &docs
}

// TestNotesMarkPrivateDerivesDocID 历史数据 kb_state=1 但 doc_id 为空时，
// 移出知识库必须把推导向量用的确定性 ID（notes-<id>）传给移除接口，否则向量侧对 "" 直接
// "not found, skipping" 返回成功，本地变 private 但文档/向量永久残留。
func TestNotesMarkPrivateDerivesDocID(t *testing.T) {
	svc, st := newTestHost(t)
	svc.rt.Standalone = true // 避免触发同步队列/Emit（仅测移除传参与状态落库）

	n, err := st.Create("历史笔记", "正文", "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := st.SetKBState(n.ID, true, "kb1", ""); err != nil { // 模拟无 doc_id 的历史数据
		t.Fatalf("SetKBState: %v", err)
	}

	called, gotKB, gotDocs := captureKbRemove(svc)
	updated, err := svc.NotesMarkPrivate(n.ID)
	if err != nil {
		t.Fatalf("NotesMarkPrivate: %v", err)
	}
	if !*called {
		t.Fatal("应调用向量移除接口")
	}
	if *gotKB != "kb1" {
		t.Fatalf("移除 kbID = %q, want kb1", *gotKB)
	}
	if len(*gotDocs) != 1 || (*gotDocs)[0] != "notes-"+n.ID {
		t.Fatalf("移除 doc_ids = %v, want [notes-%s]（空 doc_id 必须推导）", *gotDocs, n.ID)
	}
	if updated == nil || updated.KBState {
		t.Fatal("移出后本地 kb_state 应为 false")
	}

	// 有落库 doc_id 时沿用落库值，不得回退
	remapped := "notes-" + n.ID + "-1770000000"
	if err := st.SetKBState(n.ID, true, "kb1", remapped); err != nil {
		t.Fatalf("SetKBState remap: %v", err)
	}
	called, gotKB, gotDocs = captureKbRemove(svc)
	if _, err := svc.NotesMarkPrivate(n.ID); err != nil {
		t.Fatalf("NotesMarkPrivate remap: %v", err)
	}
	if !*called || len(*gotDocs) != 1 || (*gotDocs)[0] != remapped {
		t.Fatalf("有落库 doc_id 时移除应沿用落库值, got %v", *gotDocs)
	}
}

// TestRemoveNoteFromKBDerivesDocID 删除/彻底删除链路同样要用推导 doc_id 清理向量。
func TestRemoveNoteFromKBDerivesDocID(t *testing.T) {
	svc, st := newTestHost(t)
	svc.rt.Standalone = true

	n, err := st.Create("待删", "正文", "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := st.SetKBState(n.ID, true, "kb1", ""); err != nil {
		t.Fatalf("SetKBState: %v", err)
	}
	item, _ := st.Get(n.ID)

	called, _, gotDocs := captureKbRemove(svc)
	if err := svc.removeNoteFromKB(st, item); err != nil {
		t.Fatalf("removeNoteFromKB: %v", err)
	}
	if !*called || len(*gotDocs) != 1 || (*gotDocs)[0] != "notes-"+n.ID {
		t.Fatalf("删除链路移除 doc_ids = %v, want [notes-%s]", *gotDocs, n.ID)
	}
	after, _ := st.Get(n.ID)
	if after.KBState {
		t.Fatal("removeNoteFromKB 后 kb_state 应为 false")
	}
}

// TestKBTrashDocIDsDerivesFallback 清空回收站时，空 doc_id 的已授权笔记也必须出现在
// 待清理映射中（推导为 notes-<id>），否则这批文档与向量永远清理不掉。
func TestKBTrashDocIDsDerivesFallback(t *testing.T) {
	svc, st := newTestHost(t)

	nEmpty, _ := st.Create("无doc_id", "正文", "")
	nNormal, _ := st.Create("有doc_id", "正文", "")
	_ = st.SetKBState(nEmpty.ID, true, "kb1", "")
	_ = st.SetKBState(nNormal.ID, true, "kb1", "notes-"+nNormal.ID+"-1770000000")
	_ = st.SetTrashed(nEmpty.ID, true)
	_ = st.SetTrashed(nNormal.ID, true)

	m, err := st.KBTrashDocIDs()
	if err != nil {
		t.Fatalf("KBTrashDocIDs: %v", err)
	}
	docs := m["kb1"]
	if len(docs) != 2 {
		t.Fatalf("应返回 2 篇待清理文档, got %v", docs)
	}
	want := map[string]bool{
		"notes-" + nEmpty.ID:                  true, // 空 doc_id 推导
		"notes-" + nNormal.ID + "-1770000000": true, // 落库值沿用
	}
	for _, d := range docs {
		if !want[d] {
			t.Fatalf("返回了非预期 doc_id %q, 集合 %v", d, docs)
		}
	}
	_ = svc // 保留宿主引用，避免未使用告警（本测只依赖 store）
}

// ==================== 批量加库 ↔ 批量移出：KB 可用时的端到端往返 ====================

type kbPushCall struct {
	KBID, Title, Content, SrcPath, DocID string
}

// captureKbPush 注入 HostService.kbPushDocFn，返回每次推送收到的参数切片。
func captureKbPush(svc *HostService) *[]kbPushCall {
	var calls []kbPushCall
	svc.kbPushDocFn = func(kbID, title, content, sourcePath, docID string) error {
		calls = append(calls, kbPushCall{kbID, title, content, sourcePath, docID})
		return nil
	}
	return &calls
}

// TestNotesBatchKBJoinLeaveRoundTrip 模拟知识库通道可用，端到端验证：
//   - 批量加库：逐篇幂等推送，doc_id 推导为 notes-<id>，状态落库 kb_state=1；
//   - 批量移出：逐篇用与推送相同的 doc_id 清理向量，状态落库 kb_state=0；
//   - 再加入：复用同一 doc_id（不产生重复文档）。
//
// 这是用户反馈「批量推送/批量取消推送异常」修复后的主链路回归。
func TestNotesBatchKBJoinLeaveRoundTrip(t *testing.T) {
	svc, st := newTestHost(t)
	svc.rt.Standalone = true // 不触发同步队列，仅测批量编排 + KB 传参 + 状态落库

	n1, err := st.Create("笔记甲", "内容甲", "")
	if err != nil {
		t.Fatalf("Create n1: %v", err)
	}
	n2, err := st.Create("笔记乙", "内容乙", "")
	if err != nil {
		t.Fatalf("Create n2: %v", err)
	}

	// ---- 1) 批量加库（含重复 id 去重） ----
	pushCalls := captureKbPush(svc)
	ok, total, failed := batchResultOf(t, svc.NotesBatchJoinKB([]string{n1.ID, n2.ID, n1.ID}, "kb1"))
	if ok != 2 || total != 2 || len(failed) != 0 {
		t.Fatalf("批量加库汇总不符: ok=%d total=%d failed=%v", ok, total, failed)
	}
	wantPush := map[string]bool{"notes-" + n1.ID: true, "notes-" + n2.ID: true}
	if len(*pushCalls) != 2 {
		t.Fatalf("应推送 2 次（去重）, got %d 次: %+v", len(*pushCalls), *pushCalls)
	}
	for _, c := range *pushCalls {
		if c.KBID != "kb1" {
			t.Fatalf("推送 kbID = %q, want kb1", c.KBID)
		}
		if !wantPush[c.DocID] {
			t.Fatalf("推送 doc_id = %q 非预期, 期望集合 %v", c.DocID, wantPush)
		}
		delete(wantPush, c.DocID)
	}
	for _, id := range []string{n1.ID, n2.ID} {
		item, _ := st.Get(id)
		if !item.KBState || item.KBID != "kb1" || item.DocID != "notes-"+id {
			t.Fatalf("加库后状态不符 id=%s item=%+v", id, item)
		}
	}

	// ---- 2) 批量移出：移除 doc_id 必须与推送一致 ----
	calledR, _, gotDocsR := captureKbRemove(svc)
	ok, total, failed = batchResultOf(t, svc.NotesBatchMarkPrivate([]string{n1.ID, n2.ID}))
	if ok != 2 || total != 2 || len(failed) != 0 {
		t.Fatalf("批量移出汇总不符: ok=%d total=%d failed=%v", ok, total, failed)
	}
	if !*calledR || len(*gotDocsR) != 2 {
		t.Fatalf("应移除 2 个文档, called=%v docs=%v", *calledR, *gotDocsR)
	}
	wantRemove := map[string]bool{"notes-" + n1.ID: true, "notes-" + n2.ID: true}
	for _, d := range *gotDocsR {
		if !wantRemove[d] {
			t.Fatalf("移除 doc_id = %q 非预期, 期望集合 %v", d, wantRemove)
		}
		delete(wantRemove, d)
	}
	for _, id := range []string{n1.ID, n2.ID} {
		item, _ := st.Get(id)
		if item.KBState {
			t.Fatalf("移出后 kb_state 应为 false, id=%s", id)
		}
	}

	// ---- 3) 再加入：复用同一 doc_id，不产生重复文档 ----
	pushCalls = captureKbPush(svc)
	ok, _, failed = batchResultOf(t, svc.NotesBatchJoinKB([]string{n1.ID}, "kb1"))
	if ok != 1 || len(failed) != 0 {
		t.Fatalf("再加入汇总不符: ok=%d failed=%v", ok, failed)
	}
	if len(*pushCalls) != 1 || (*pushCalls)[0].DocID != "notes-"+n1.ID {
		t.Fatalf("再加入应复用 doc_id notes-%s, got %+v", n1.ID, *pushCalls)
	}
}

// TestNotesBatchJoinKBRetryOnMissingDoc 首推返回「document not found」时，
// 应换用带时间戳的新 doc_id 重试并成功落库（知识库重建/迁移场景的自愈）。
func TestNotesBatchJoinKBRetryOnMissingDoc(t *testing.T) {
	svc, st := newTestHost(t)
	svc.rt.Standalone = true

	n, _ := st.Create("笔记", "内容", "")

	var calls []kbPushCall
	svc.kbPushDocFn = func(kbID, title, content, sourcePath, docID string) error {
		calls = append(calls, kbPushCall{kbID, title, content, sourcePath, docID})
		if len(calls) == 1 {
			return fmt.Errorf("document not found") // 模拟首次缺失
		}
		return nil
	}

	ok, _, failed := batchResultOf(t, svc.NotesBatchJoinKB([]string{n.ID}, "kb1"))
	if ok != 1 || len(failed) != 0 {
		t.Fatalf("自愈重试应成功: ok=%d failed=%v", ok, failed)
	}
	if len(calls) != 2 {
		t.Fatalf("应先失败重试一次, 共推送 2 次, got %d", len(calls))
	}
	if calls[0].DocID != "notes-"+n.ID || calls[1].DocID == calls[0].DocID {
		t.Fatalf("重试应换用新 doc_id: first=%s second=%s", calls[0].DocID, calls[1].DocID)
	}
	item, _ := st.Get(n.ID)
	if !item.KBState || item.DocID != calls[1].DocID {
		t.Fatalf("落库 doc_id 应为重试后的新 ID, got %+v", item)
	}
}
