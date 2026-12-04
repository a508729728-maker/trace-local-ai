package pickup

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/data"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
)

// ==================== 笔记 → 主程序统一数据面（data.push / data.pull） ====================
// 本地 notes.db 仍是笔记插件的写入真相源；主程序 app.db 是跨端/重装恢复的权威副本。
// 数据流：本地写入 → outbox.jsonl（只存 id/版本，不复制正文）→ 在线批量 data.push；
//         data.pull 按游标增量合并远端变更（outbox 优先，避免覆盖未推送的本地编辑）。
//
// 关键约束：
//   - 单批 ≤100 条、批间 60ms，与主库限流对齐；
//   - 先确认落库再删 outbox 行，失败保留待重试；
//   - 笔记正文走 data.Record.Content（plugin_bodies），元数据走 title/tags/meta；
//   - 离线时只影响主库副本，本地编辑与 UI 完全可用。

const (
	notesEntity         = "note"
	notesOutboxFileName = "outbox.jsonl"
	notesSyncFileName   = "sync.json"
	notesOutboxLineMax  = 8 << 20

	notesDataIdleInterval   = 30 * time.Second
	notesDataBootDelay      = 3 * time.Second
	notesDataMaxBackoff     = 60 * time.Second
	notesDataMaxFastRetries = 10
	notesDataBatchGap       = 60 * time.Millisecond
	notesDataPullGap        = 10 * time.Millisecond
	// notesRemoteMaxPages 单轮全量拉取上限：500 × 40 = 2 万条，与主库单实体容量上限一致。
	notesRemoteMaxPages = 40
)

// notesOutboxEntry 一行待推送变更（正文在 flush 时按 id 回查，避免 outbox 膨胀）。
type notesOutboxEntry struct {
	ID        int64  `json:"id"`
	Op        string `json:"op"`
	LocalID   string `json:"local_id"`
	Rev       int64  `json:"rev"`
	UpdatedAt string `json:"updated_at,omitempty"`
	TS        string `json:"ts"`
}

// notesRemoteMeta 主库 meta 中保存的笔记状态位（分类/置顶/回收站/KB 授权）。
type notesRemoteMeta struct {
	Pinned   bool   `json:"pinned,omitempty"`
	Archived bool   `json:"archived,omitempty"`
	Trashed  bool   `json:"trashed,omitempty"`
	KBState  bool   `json:"kb_state,omitempty"`
	KBID     string `json:"kb_id,omitempty"`
	DocID    string `json:"doc_id,omitempty"`
}

// notesSyncFile data.pull 的本地同步状态（游标必须持久化，重启后继续增量）。
type notesSyncFile struct {
	Cursor       string `json:"cursor,omitempty"`
	Bootstrapped bool   `json:"bootstrapped,omitempty"`
}

// SetChangeHook 注入本地写入后的同步唤醒（HostService 启动同步循环时调用）。
func (st *NotesStore) SetChangeHook(hook func()) {
	st.mu.Lock()
	st.onChange = hook
	st.mu.Unlock()
}

// initOutboxSeq 按已有 outbox 行校正自增序号，避免上次未落盘导致 id 复用误删。
func (st *NotesStore) initOutboxSeq() {
	entries, err := readNotesOutbox(st.outboxPath)
	if err != nil || len(entries) == 0 {
		return
	}
	var maxID int64
	for _, e := range entries {
		if e.ID > maxID {
			maxID = e.ID
		}
	}
	st.outboxSeq = maxID
}

// markChangedLocked 在本地写入成功后登记一次待推送变更（调用方必须持有 st.mu）。
// deleted=true 时在删行前调用：先取版本入队，主库侧按 delete 处理。
func (st *NotesStore) markChangedLocked(id string, deleted bool) {
	if strings.TrimSpace(id) == "" {
		return
	}
	var rev, serverRev int64
	var updated string
	if err := st.db.QueryRow(`SELECT rev, server_rev, updated_at FROM notes WHERE id=?`, id).
		Scan(&rev, &serverRev, &updated); err != nil {
		return // 行不存在（重复删除等）：没有可推送的变更
	}
	if serverRev > rev {
		rev = serverRev
	}
	rev++
	if !deleted {
		if _, err := st.db.Exec(`UPDATE notes SET rev=? WHERE id=?`, rev, id); err != nil {
			return
		}
	}
	op := data.OpUpsert
	if deleted {
		op = data.OpDelete
	}
	st.outboxSeq++
	entry := notesOutboxEntry{
		ID: st.outboxSeq, Op: op, LocalID: id, Rev: rev,
		UpdatedAt: updated, TS: time.Now().Format(time.RFC3339Nano),
	}
	if err := appendNotesOutbox(st.outboxPath, []notesOutboxEntry{entry}); err != nil {
		return // 落盘失败：不唤醒推送，下一次本地写入会重新登记
	}
	if st.onChange != nil {
		st.onChange()
	}
}

// PendingNotesOutbox 读取待推送行（跳过脏行/残缺末行）。
func (st *NotesStore) PendingNotesOutbox() ([]notesOutboxEntry, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	return readNotesOutbox(st.outboxPath)
}

// RemoveNotesOutboxEntries 删除已确认落库的行（按 id，保留并发期间新追加的行）。
func (st *NotesStore) RemoveNotesOutboxEntries(ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	drop := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		drop[id] = struct{}{}
	}
	entries, err := readNotesOutbox(st.outboxPath)
	if err != nil {
		return err
	}
	kept := make([]notesOutboxEntry, 0, len(entries))
	for _, e := range entries {
		if _, ok := drop[e.ID]; ok {
			continue
		}
		kept = append(kept, e)
	}
	if len(kept) == len(entries) {
		return nil
	}
	return rewriteNotesOutbox(st.outboxPath, kept)
}

// ApplyNotesServerRevs 记录主库回执的 server_rev，并抬升本地 rev（避免下次推送被判旧）。
func (st *NotesStore) ApplyNotesServerRevs(revs map[string]int64) {
	if len(revs) == 0 {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	for id, rev := range revs {
		if id == "" || rev <= 0 {
			continue
		}
		_, _ = st.db.Exec(`UPDATE notes SET server_rev=?,
			rev=CASE WHEN rev < ? THEN ? ELSE rev END WHERE id=?`, rev, rev, rev, id)
	}
}

// PullCursor 返回 data.pull 的增量游标（空串=全量拉取）。
func (st *NotesStore) PullCursor() string {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.readNotesSyncLocked().Cursor
}

func (st *NotesStore) readNotesSyncLocked() notesSyncFile {
	raw, err := os.ReadFile(st.syncPath)
	if err != nil {
		return notesSyncFile{}
	}
	var cf notesSyncFile
	if json.Unmarshal(raw, &cf) != nil {
		return notesSyncFile{}
	}
	cf.Cursor = strings.TrimSpace(cf.Cursor)
	return cf
}

// writeNotesSyncLocked 原子写入同步状态（调用方持有 st.mu）。
func (st *NotesStore) writeNotesSyncLocked(cf notesSyncFile) error {
	raw, err := json.Marshal(cf)
	if err != nil {
		return err
	}
	tmp := st.syncPath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, st.syncPath)
}

// EnqueueAllNotesForBootstrap 首次接入统一存储时把所有既有笔记登记为待推送。
//
// 触发条件：sync.json 不存在或未打 bootstrapped 标记（老用户升级/首次启用）。
// 目的：无需用户逐条编辑，既有笔记也能进入主库（重装恢复 + 搜索投影）。
// 已有 outbox 行的 id 不重复登记。
func (st *NotesStore) EnqueueAllNotesForBootstrap() (int, error) {
	st.mu.Lock()
	defer st.mu.Unlock()

	cf := st.readNotesSyncLocked()
	if cf.Bootstrapped {
		return 0, nil
	}
	pending := map[string]struct{}{}
	if entries, err := readNotesOutbox(st.outboxPath); err == nil {
		for _, e := range entries {
			pending[e.LocalID] = struct{}{}
		}
	}
	rows, err := st.db.Query(`SELECT id, rev, server_rev, updated_at FROM notes ORDER BY updated_at`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	now := time.Now().Format(time.RFC3339Nano)
	var batch []notesOutboxEntry
	for rows.Next() {
		var (
			id, updated string
			rev, server int64
		)
		if err := rows.Scan(&id, &rev, &server, &updated); err != nil {
			return 0, err
		}
		if _, ok := pending[id]; ok {
			continue
		}
		if server > rev {
			rev = server
		}
		st.outboxSeq++
		batch = append(batch, notesOutboxEntry{
			ID: st.outboxSeq, Op: data.OpUpsert, LocalID: id, Rev: rev + 1, UpdatedAt: updated, TS: now,
		})
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(batch) > 0 {
		if err := appendNotesOutbox(st.outboxPath, batch); err != nil {
			return 0, err
		}
	}
	cf.Bootstrapped = true
	if err := st.writeNotesSyncLocked(cf); err != nil {
		return len(batch), err
	}
	return len(batch), nil
}

// buildPushRecords 把 outbox 行转换成 data.Record（正文按当前库内值回查）。
// 返回 overflow：正文超过主库上限的笔记 id（本次只同步元数据，避免整批被拒）。
func (st *NotesStore) buildPushRecords(entries []notesOutboxEntry) ([]data.Record, []string) {
	st.mu.Lock()
	defer st.mu.Unlock()

	records := make([]data.Record, 0, len(entries))
	var overflow []string
	for _, e := range entries {
		if e.Op == data.OpDelete {
			records = append(records, data.Record{
				LocalID: e.LocalID, Op: data.OpDelete, Rev: e.Rev, UpdatedAt: e.UpdatedAt,
			})
			continue
		}
		var (
			title, content, tags, createdAt, updatedAt string
			pinned, archived, trashed, kbState         int
			kbID, docID                                string
			rev                                        int64
		)
		err := st.db.QueryRow(`SELECT title, content, tags, pinned, archived, trashed,
			created_at, updated_at, kb_state, kb_id, doc_id, rev FROM notes WHERE id=?`, e.LocalID).
			Scan(&title, &content, &tags, &pinned, &archived, &trashed,
				&createdAt, &updatedAt, &kbState, &kbID, &docID, &rev)
		if err != nil {
			// 行已不存在（彻底删除后再次入队）：按删除处理，保证主库副本一致。
			records = append(records, data.Record{
				LocalID: e.LocalID, Op: data.OpDelete, Rev: e.Rev, UpdatedAt: e.UpdatedAt,
			})
			continue
		}
		body := content
		if len(body) > data.MaxContentBytes {
			body = ""
			overflow = append(overflow, e.LocalID)
		}
		meta, _ := json.Marshal(notesRemoteMeta{
			Pinned: pinned == 1, Archived: archived == 1, Trashed: trashed == 1,
			KBState: kbState == 1, KBID: kbID, DocID: docID,
		})
		records = append(records, data.Record{
			LocalID:   e.LocalID,
			Op:        data.OpUpsert,
			Title:     truncateNavRunes(title, data.MaxFieldRunes),
			Body:      truncateNavRunes(makeExcerpt(content, 400), data.MaxFieldRunes),
			Content:   body,
			Tags:      truncateNavRunes(tags, data.MaxTagsRunes),
			Meta:      meta,
			Rev:       rev,
			CreatedAt: createdAt,
			UpdatedAt: updatedAt,
		})
	}
	return records, overflow
}

// ApplyNotesRemote 把 data.pull 返回的一页记录合并进本地 notes.db。
//
// 合并规则：
//   - outbox 仍有待推送变更的 id 以本地为准（远程值跳过，等 push 完成后再拉）；
//   - 本地 rev 高于远程 rev 时跳过（推送成功后游标滞后导致的回退保护）；
//   - 软删记录删除本地行与 Markdown 镜像；
//   - 其余按主库值覆盖（含状态位、KB 授权），并同步写入 md 镜像。
func (st *NotesStore) ApplyNotesRemote(records []data.PullRecord, nextCursor string) (applied, removed int, err error) {
	st.mu.Lock()
	defer st.mu.Unlock()

	pending := map[string]struct{}{}
	if entries, err := readNotesOutbox(st.outboxPath); err == nil {
		for _, e := range entries {
			pending[e.LocalID] = struct{}{}
		}
	}

	now := time.Now().Format(time.RFC3339)
	for i := range records {
		rec := &records[i]
		localID := strings.TrimSpace(rec.LocalID)
		if localID == "" {
			continue
		}
		if _, ok := pending[localID]; ok {
			continue // 本地有未推送变更：outbox 优先
		}

		var localRev int64
		localErr := st.db.QueryRow(`SELECT rev FROM notes WHERE id=?`, localID).Scan(&localRev)
		if localErr == nil && localRev > rec.Rev {
			continue // 本地已推进到更高版本，忽略滞后的远端记录
		}

		if rec.Deleted {
			if _, execErr := st.db.Exec(`DELETE FROM notes WHERE id=?`, localID); execErr != nil {
				return applied, removed, execErr
			}
			_ = os.Remove(st.MirrorPath(localID))
			st.removeImportArchive(localID)
			removed++
			continue
		}

		updated := strings.TrimSpace(rec.UpdatedAt)
		if updated == "" {
			updated = now
		}
		created := strings.TrimSpace(rec.CreatedAt)
		if created == "" {
			created = updated
		}
		var meta notesRemoteMeta
		if len(rec.Meta) > 0 {
			_ = json.Unmarshal(rec.Meta, &meta)
		}
		if _, execErr := st.db.Exec(`INSERT INTO notes
			(id,title,content,tags,pinned,archived,trashed,created_at,updated_at,kb_state,kb_id,doc_id,rev,server_rev)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(id) DO UPDATE SET
				title=excluded.title, content=excluded.content, tags=excluded.tags,
				pinned=excluded.pinned, archived=excluded.archived, trashed=excluded.trashed,
				created_at=excluded.created_at, updated_at=excluded.updated_at,
				kb_state=excluded.kb_state, kb_id=excluded.kb_id, doc_id=excluded.doc_id,
				rev=excluded.rev, server_rev=excluded.server_rev`,
			localID, rec.Title, rec.Content, rec.Tags,
			boolToInt(meta.Pinned), boolToInt(meta.Archived), boolToInt(meta.Trashed),
			created, updated, boolToInt(meta.KBState), meta.KBID, meta.DocID,
			rec.Rev, rec.Rev,
		); execErr != nil {
			return applied, removed, execErr
		}
		if err := st.writeMirror(localID, rec.Content); err != nil {
			return applied, removed, err
		}
		applied++
	}

	if strings.TrimSpace(nextCursor) != "" {
		cf := st.readNotesSyncLocked()
		cf.Cursor = strings.TrimSpace(nextCursor)
		if err := st.writeNotesSyncLocked(cf); err != nil {
			return applied, removed, err
		}
	}
	return applied, removed, nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// ==================== HostService：推送 / 拉取循环 ====================

// StartNotesDataSync 启动笔记 outbox 推送循环（幂等）。
func (s *HostService) StartNotesDataSync() {
	st, err := s.notesStore()
	if err != nil {
		s.rt.logInfof("[NotesData] skipped: %v", err)
		return
	}
	s.notesDataMu.Lock()
	if s.notesDataStarted {
		s.notesDataMu.Unlock()
		return
	}
	s.notesDataStarted = true
	kick := make(chan struct{}, 1)
	stop := make(chan struct{})
	s.notesDataKick = kick
	s.notesDataStop = stop
	s.notesDataMu.Unlock()

	st.SetChangeHook(func() { s.kickNotesDataSync() })
	// 首次接入统一存储：把既有笔记整体登记为待推送（无需逐条编辑）。
	if n, err := st.EnqueueAllNotesForBootstrap(); err != nil {
		if s.rt.Logger != nil {
			s.rt.Logger.Warnf("[NotesData] bootstrap enqueue failed: %v", err)
		}
	} else if n > 0 && s.rt.Logger != nil {
		s.rt.Logger.Infof("[NotesData] bootstrap enqueued %d existing note(s)", n)
	}
	go s.notesDataLoop(kick, stop)
}

// kickNotesDataSync 本地写入后唤醒一次即时推送（队列满则忽略，由循环兜底）。
func (s *HostService) kickNotesDataSync() {
	s.notesDataMu.Lock()
	kick := s.notesDataKick
	s.notesDataMu.Unlock()
	if kick == nil {
		return
	}
	select {
	case kick <- struct{}{}:
	default:
	}
}

func (s *HostService) stopNotesDataSync() {
	s.notesDataMu.Lock()
	stop := s.notesDataStop
	s.notesDataStop = nil
	s.notesDataKick = nil
	s.notesDataStarted = false
	s.notesDataMu.Unlock()
	if stop != nil {
		close(stop)
	}
}

func (s *HostService) notesDataLoop(kick <-chan struct{}, stop <-chan struct{}) {
	failures := 0
	timer := time.NewTimer(notesDataBootDelay)
	defer timer.Stop()
	for {
		select {
		case <-stop:
			return
		case <-kick:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(0)
			continue
		case <-timer.C:
		}

		pushed, err := s.notesDataFlush()
		if err != nil {
			failures++
			if failures == notesDataMaxFastRetries {
				s.rt.Emit("notes:data-sync", map[string]interface{}{
					"status":   "degraded",
					"failures": failures,
					"message":  err.Error(),
				})
				if s.rt.Logger != nil {
					s.rt.Logger.Warnf("[NotesData] push degraded after %d failures: %v", failures, err)
				}
			}
			timer.Reset(notesDataBackoff(failures))
			continue
		}
		if failures > 0 && s.rt.Logger != nil {
			s.rt.Logger.Infof("[NotesData] push recovered after %d failure(s)", failures)
		}
		failures = 0
		if pushed > 0 && s.rt.Logger != nil {
			s.rt.Logger.Infof("[NotesData] pushed %d record(s) to main db", pushed)
		}
		applied, removed, pullErr := s.notesDataPull()
		if pullErr != nil {
			if s.rt.Logger != nil {
				s.rt.Logger.Debugf("[NotesData] pull skipped: %v", pullErr)
			}
		} else if applied+removed > 0 {
			s.rt.Emit("notes:data-sync", map[string]interface{}{
				"status": "ok", "applied": applied, "removed": removed,
			})
			if s.rt.Logger != nil {
				s.rt.Logger.Infof("[NotesData] pulled %d applied / %d removed from main db", applied, removed)
			}
		}
		timer.Reset(notesDataIdleInterval)
	}
}

// notesDataFlush 把 outbox 中每个 local_id 的最新状态推送到主库。
func (s *HostService) notesDataFlush() (int, error) {
	s.notesDataPushMu.Lock()
	defer s.notesDataPushMu.Unlock()

	st, err := s.notesStore()
	if err != nil {
		return 0, err
	}
	entries, err := st.PendingNotesOutbox()
	if err != nil {
		return 0, err
	}
	if len(entries) == 0 {
		return 0, nil
	}
	client := s.rt.parentRPC()
	if client == nil {
		return 0, fmt.Errorf("主程序未连接")
	}
	pluginID := s.rt.InternalID
	if pluginID == "" {
		pluginID = "notes"
	}

	selected := notesSelectLatest(entries)
	covered := notesCoveredIDs(entries, selected)
	records, overflow := st.buildPushRecords(selected)
	if len(overflow) > 0 && s.rt.Logger != nil {
		s.rt.Logger.Warnf("[NotesData] %d note(s) exceed %d bytes, syncing metadata only: %v",
			len(overflow), data.MaxContentBytes, overflow)
	}

	pushed := 0
	for start := 0; start < len(records); start += data.MaxBatchRecords {
		end := start + data.MaxBatchRecords
		if end > len(records) {
			end = len(records)
		}
		part := records[start:end]
		var ids []int64
		for _, rec := range part {
			ids = append(ids, covered[rec.LocalID]...)
		}
		key := fmt.Sprintf("notes-%d-%d", time.Now().UnixNano(), start)
		reply, err := client.PushPluginData(pluginID, notesEntity, key, part)
		if err != nil {
			s.rt.resetParentRPC()
			return pushed, err
		}
		if reply.Conflicts > 0 && s.rt.Logger != nil {
			s.rt.Logger.Warnf("[NotesData] %d conflict(s), server kept", reply.Conflicts)
		}
		// 先确认落库，再删本地队列。
		if err := st.RemoveNotesOutboxEntries(ids); err != nil {
			return pushed, err
		}
		if reply.Conflicts > 0 {
			s.notesResolveConflicts(client, pluginID, part, reply.ConflictDetail)
		}
		st.ApplyNotesServerRevs(reply.ServerRev)
		pushed += reply.Applied + reply.Skipped
		if _, ackErr := client.AckPluginData(pluginID, notesEntity, []string{key}, ""); ackErr != nil && s.rt.Logger != nil {
			s.rt.Logger.Debugf("[NotesData] ack failed (non-fatal): %v", ackErr)
		}
		if end < len(records) {
			time.Sleep(notesDataBatchGap)
		}
	}
	return pushed, nil
}

// notesDataPull 按游标增量拉取主库笔记并合并到本地（首次启动/重装为空游标全量）。
func (s *HostService) notesDataPull() (int, int, error) {
	st, err := s.notesStore()
	if err != nil {
		return 0, 0, err
	}
	client := s.rt.parentRPC()
	if client == nil {
		return 0, 0, fmt.Errorf("主程序未连接")
	}
	pluginID := s.rt.InternalID
	if pluginID == "" {
		pluginID = "notes"
	}

	applied, removed := 0, 0
	cursor := st.PullCursor()
	for page := 0; page < notesRemoteMaxPages; page++ {
		reply, err := client.PullPluginData(pluginID, notesEntity, cursor, data.MaxPullPageSize)
		if err != nil {
			s.rt.resetParentRPC()
			return applied, removed, err
		}
		if len(reply.Records) > 0 {
			a, r, err := st.ApplyNotesRemote(reply.Records, reply.NextCursor)
			if err != nil {
				return applied, removed, err
			}
			applied += a
			removed += r
		}
		if !reply.HasMore || reply.NextCursor == "" || reply.NextCursor == cursor {
			break
		}
		cursor = reply.NextCursor
		time.Sleep(notesDataPullGap)
	}
	return applied, removed, nil
}

// notesResolveConflicts 冲突后按 local_id 精准回填主库版本，避免整库重拉。
func (s *HostService) notesResolveConflicts(client *plugin.ParentRPCClient, pluginID string, batch []data.Record, details []data.ConflictDetail) {
	ids := make([]string, 0, len(batch))
	if len(details) > 0 {
		for _, d := range details {
			if d.LocalID != "" {
				ids = append(ids, d.LocalID)
			}
		}
	}
	if len(ids) == 0 {
		for _, rec := range batch {
			ids = append(ids, rec.LocalID)
		}
	}
	if len(ids) == 0 {
		return
	}
	reply, err := client.PullPluginDataByIDs(pluginID, notesEntity, ids)
	if err != nil {
		if s.rt.Logger != nil {
			s.rt.Logger.Warnf("[NotesData] conflict refill failed: %v", err)
		}
		return
	}
	st, err := s.notesStore()
	if err != nil {
		return
	}
	if _, _, err := st.ApplyNotesRemote(reply.Records, ""); err != nil && s.rt.Logger != nil {
		s.rt.Logger.Warnf("[NotesData] conflict refill merge failed: %v", err)
	}
}

// notesDataBackoff 推送失败退避：1s 起指数增长，上限 60s。
func notesDataBackoff(failures int) time.Duration {
	return outboxBackoff(failures, notesDataMaxBackoff)
}

// notesSelectLatest 每个 local_id 只保留最后一条（后写覆盖前写）。
func notesSelectLatest(entries []notesOutboxEntry) []notesOutboxEntry {
	latest := make(map[string]int, len(entries))
	for i := range entries {
		latest[entries[i].LocalID] = i
	}
	selected := make([]notesOutboxEntry, 0, len(latest))
	for i := range entries {
		if latest[entries[i].LocalID] == i {
			selected = append(selected, entries[i])
		}
	}
	return selected
}

// notesCoveredIDs 每条选中记录对应的全部历史行 id（推送成功后一并清理）。
func notesCoveredIDs(entries, selected []notesOutboxEntry) map[string][]int64 {
	keep := make(map[string]struct{}, len(selected))
	for _, e := range selected {
		keep[e.LocalID] = struct{}{}
	}
	out := make(map[string][]int64, len(selected))
	for _, e := range entries {
		if _, ok := keep[e.LocalID]; ok {
			out[e.LocalID] = append(out[e.LocalID], e.ID)
		}
	}
	return out
}

// ==================== outbox 文件读写 ====================

func appendNotesOutbox(path string, entries []notesOutboxEntry) error {
	return appendOutboxRecords(path, entries)
}

func rewriteNotesOutbox(path string, entries []notesOutboxEntry) error {
	return rewriteOutboxRecords(path, entries)
}

// readNotesOutbox 读取 outbox：跳过空行、末行残缺 JSON 与超长脏行。
func readNotesOutbox(path string) ([]notesOutboxEntry, error) {
	return readOutboxRecords(path, notesOutboxLineMax, func(e *notesOutboxEntry) bool {
		if e.ID <= 0 || strings.TrimSpace(e.LocalID) == "" {
			return false
		}
		if e.Op == "" {
			e.Op = data.OpUpsert
		}
		return true
	})
}
