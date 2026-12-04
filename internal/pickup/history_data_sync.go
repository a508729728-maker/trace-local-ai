package pickup

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/data"
)

// ==================== 历史记录 → 主程序统一数据面（P6） ====================
// 只同步文本类历史（text/ocr/color/bookmark）；图片/文件只传元数据摘要（路径、hash、名称），
// 二进制与落盘文件仍留在插件目录（B 类数据，可重建）。
//
// 链路：本地 history.db 写入 → outbox.jsonl（只存 id/op/rev）→ 在线批量 data.push；
//       data.pull 按游标增量回填（重装/换机可恢复文本历史）。
// 约束与 notes/nav 一致：先确认落库再清队列、单批 ≤100、失败 1s→60s 退避。

const (
	historyEntity         = data.EntityHistory
	historyOutboxFileName = "outbox.jsonl"
	historySyncFileName   = "history_sync.json"
	historyOutboxLineMax  = 8 << 20

	historyDataIdleInterval   = 30 * time.Second
	historyDataBootDelay      = 3 * time.Second
	historyDataMaxBackoff     = 60 * time.Second
	historyDataMaxFastRetries = 10
	historyDataBatchGap       = 60 * time.Millisecond
	historyDataPullGap        = 10 * time.Millisecond
	historyRemoteMaxPages     = 40
)

// historyOutboxEntry 一行待推送变更。
type historyOutboxEntry struct {
	ID        int64  `json:"id"`
	Op        string `json:"op"`
	LocalID   string `json:"local_id"`
	Rev       int64  `json:"rev"`
	UpdatedAt string `json:"updated_at,omitempty"`
	TS        string `json:"ts"`
}

// historySyncFile data.pull 的本地同步状态。
type historySyncFile struct {
	Cursor       string `json:"cursor,omitempty"`
	Bootstrapped bool   `json:"bootstrapped,omitempty"`
}

// SetChangeHook 注入本地写入后的同步唤醒。
func (h *HistoryStore) SetChangeHook(hook func()) {
	h.mu.Lock()
	h.onChange = hook
	h.mu.Unlock()
}

func (h *HistoryStore) initOutboxSeq() {
	entries, err := readHistoryOutbox(h.outboxPath)
	if err != nil || len(entries) == 0 {
		return
	}
	var maxID int64
	for _, e := range entries {
		if e.ID > maxID {
			maxID = e.ID
		}
	}
	h.outboxSeq = maxID
}

// markChangedLocked 在本地写入后登记一次待推送变更（调用方必须持有 h.mu）。
// deleted=true 时在删行前调用：先取版本入队，主库侧按 delete 处理。
// LocalID 使用 sync_id 而非自增 id：重装/多端时自增 id 会重复，sync_id 才跨安装稳定。
func (h *HistoryStore) markChangedLocked(id int64, deleted bool) {
	if id <= 0 {
		return
	}
	var rev, serverRev int64
	var createdAt, syncID string
	if err := h.db.QueryRow(`SELECT rev, server_rev, created_at, sync_id FROM history WHERE id=?`, id).
		Scan(&rev, &serverRev, &createdAt, &syncID); err != nil {
		return // 行不存在（重复删除等）
	}
	if strings.TrimSpace(syncID) == "" {
		if deleted {
			return // 从未同步过的旧行：主库没有对应记录
		}
		syncID = newHistorySyncID()
		if _, err := h.db.Exec(`UPDATE history SET sync_id=? WHERE id=?`, syncID, id); err != nil {
			return
		}
	}
	if serverRev > rev {
		rev = serverRev
	}
	rev++
	if !deleted {
		if _, err := h.db.Exec(`UPDATE history SET rev=? WHERE id=?`, rev, id); err != nil {
			return
		}
	}
	op := data.OpUpsert
	if deleted {
		op = data.OpDelete
	}
	h.outboxSeq++
	entry := historyOutboxEntry{
		ID: h.outboxSeq, Op: op, LocalID: syncID, Rev: rev,
		UpdatedAt: createdAt, TS: time.Now().Format(time.RFC3339Nano),
	}
	if err := appendHistoryOutbox(h.outboxPath, []historyOutboxEntry{entry}); err != nil {
		return
	}
	if h.onChange != nil {
		h.onChange()
	}
}

// markDeletedLocked 批量登记删除（调用方须持锁，且行仍未删除）。
// 一次追加 + 一次 fsync：批量清理/裁剪不会因逐条落盘卡住调用方。
func (h *HistoryStore) markDeletedLocked(ids []int64) {
	if len(ids) == 0 {
		return
	}
	now := time.Now().Format(time.RFC3339Nano)
	batch := make([]historyOutboxEntry, 0, len(ids))
	for _, id := range ids {
		var rev, serverRev int64
		var createdAt, syncID string
		if err := h.db.QueryRow(`SELECT rev, server_rev, created_at, sync_id FROM history WHERE id=?`, id).
			Scan(&rev, &serverRev, &createdAt, &syncID); err != nil {
			continue
		}
		if strings.TrimSpace(syncID) == "" {
			continue // 从未同步过的旧行：主库没有对应记录
		}
		if serverRev > rev {
			rev = serverRev
		}
		h.outboxSeq++
		batch = append(batch, historyOutboxEntry{
			ID: h.outboxSeq, Op: data.OpDelete, LocalID: syncID, Rev: rev + 1,
			UpdatedAt: createdAt, TS: now,
		})
	}
	if len(batch) == 0 {
		return
	}
	if err := appendHistoryOutbox(h.outboxPath, batch); err != nil {
		return
	}
	if h.onChange != nil {
		h.onChange()
	}
}

// newHistorySyncID 生成跨安装唯一的同步标识（不依赖自增 id）。
func newHistorySyncID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "h-" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("h-%d", time.Now().UnixNano())
}

// PendingOutbox 读取待推送行（跳过脏行/残缺末行）。
func (h *HistoryStore) PendingOutbox() ([]historyOutboxEntry, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return readHistoryOutbox(h.outboxPath)
}

// RemoveOutboxEntries 删除已确认落库的行（按行 id，保留并发期间新追加的行）。
func (h *HistoryStore) RemoveOutboxEntries(ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	drop := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		drop[id] = struct{}{}
	}
	entries, err := readHistoryOutbox(h.outboxPath)
	if err != nil {
		return err
	}
	kept := make([]historyOutboxEntry, 0, len(entries))
	for _, e := range entries {
		if _, ok := drop[e.ID]; ok {
			continue
		}
		kept = append(kept, e)
	}
	if len(kept) == len(entries) {
		return nil
	}
	return rewriteHistoryOutbox(h.outboxPath, kept)
}

// ApplyServerRevs 记录主库回执的 server_rev，并抬升本地 rev（避免下次推送被判旧）。
// 返回首个写入错误：回执丢失会导致本地 rev 落后、下次推送继续被判旧，调用方必须告警。
func (h *HistoryStore) ApplyServerRevs(revs map[string]int64) error {
	if len(revs) == 0 {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var firstErr error
	for syncID, rev := range revs {
		if syncID == "" || rev <= 0 {
			continue
		}
		if _, err := h.db.Exec(`UPDATE history SET server_rev=?,
			rev=CASE WHEN rev < ? THEN ? ELSE rev END WHERE sync_id=?`, rev, rev, rev, syncID); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// PullCursor 返回 data.pull 的增量游标（空串=全量拉取）。
func (h *HistoryStore) PullCursor() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.readSyncLocked().Cursor
}

func (h *HistoryStore) readSyncLocked() historySyncFile {
	raw, err := os.ReadFile(h.syncPath)
	if err != nil {
		return historySyncFile{}
	}
	var cf historySyncFile
	if json.Unmarshal(raw, &cf) != nil {
		return historySyncFile{}
	}
	cf.Cursor = strings.TrimSpace(cf.Cursor)
	return cf
}

func (h *HistoryStore) writeSyncLocked(cf historySyncFile) error {
	raw, err := json.Marshal(cf)
	if err != nil {
		return err
	}
	tmp := h.syncPath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, h.syncPath)
}

// EnqueueAllHistoryForBootstrap 首次接入统一存储时把既有历史登记为待推送。
func (h *HistoryStore) EnqueueAllHistoryForBootstrap() (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	cf := h.readSyncLocked()
	if cf.Bootstrapped {
		return 0, nil
	}
	pending := map[string]struct{}{}
	if entries, err := readHistoryOutbox(h.outboxPath); err == nil {
		for _, e := range entries {
			pending[e.LocalID] = struct{}{}
		}
	}
	rows, err := h.db.Query(`SELECT id, rev, server_rev, created_at, sync_id FROM history ORDER BY created_at`)
	if err != nil {
		return 0, err
	}
	type bootstrapRow struct {
		id             int64
		rev, serverRev int64
		createdAt      string
		syncID         string
	}
	var all []bootstrapRow
	for rows.Next() {
		var r bootstrapRow
		if err := rows.Scan(&r.id, &r.rev, &r.serverRev, &r.createdAt, &r.syncID); err != nil {
			rows.Close()
			return 0, err
		}
		all = append(all, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()

	now := time.Now().Format(time.RFC3339Nano)
	var batch []historyOutboxEntry
	for _, r := range all {
		syncID := strings.TrimSpace(r.syncID)
		if syncID == "" {
			syncID = newHistorySyncID()
			if _, err := h.db.Exec(`UPDATE history SET sync_id=? WHERE id=?`, syncID, r.id); err != nil {
				return 0, err
			}
		}
		if _, ok := pending[syncID]; ok {
			continue
		}
		rev := r.rev
		if r.serverRev > rev {
			rev = r.serverRev
		}
		h.outboxSeq++
		batch = append(batch, historyOutboxEntry{
			ID: h.outboxSeq, Op: data.OpUpsert, LocalID: syncID, Rev: rev + 1,
			UpdatedAt: r.createdAt, TS: now,
		})
	}
	if len(batch) > 0 {
		if err := appendHistoryOutbox(h.outboxPath, batch); err != nil {
			return 0, err
		}
	}
	cf.Bootstrapped = true
	if err := h.writeSyncLocked(cf); err != nil {
		return len(batch), err
	}
	return len(batch), nil
}

// historyContentKind 判断该 kind 的正文是否进入主库正文列。
// 图片/文件只同步 meta 摘要（B 类数据，可重建）。
func historyContentKind(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "text", "ocr", "color", "bookmark":
		return true
	}
	return false
}

// buildPushRecords 把 outbox 行转换为 data.Record（正文/元数据按当前库内值回查）。
// 返回 overflow：正文超过主库上限的条目 id（本次只同步元数据，避免整批被拒）。
func (h *HistoryStore) buildPushRecords(entries []historyOutboxEntry) ([]data.Record, []string) {
	h.mu.Lock()
	defer h.mu.Unlock()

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
			kind, content, metaJSON, createdAt string
			pinned                             int
			rev                                int64
		)
		err := h.db.QueryRow(`SELECT kind, content, meta, pinned, created_at, rev FROM history WHERE sync_id=?`,
			e.LocalID).Scan(&kind, &content, &metaJSON, &pinned, &createdAt, &rev)
		if err != nil {
			records = append(records, data.Record{
				LocalID: e.LocalID, Op: data.OpDelete, Rev: e.Rev, UpdatedAt: e.UpdatedAt,
			})
			continue
		}

		meta := map[string]string{}
		_ = json.Unmarshal([]byte(metaJSON), &meta)
		meta["kind"] = kind
		meta["pinned"] = strconv.Itoa(pinned)

		rec := data.Record{
			LocalID:   e.LocalID,
			Op:        data.OpUpsert,
			Tags:      truncateNavRunes(kind, data.MaxTagsRunes),
			Rev:       rev,
			CreatedAt: createdAt,
			UpdatedAt: createdAt, // 历史条目的 created_at 语义为「最后使用时间」
		}
		if historyContentKind(kind) {
			body := content
			if len(body) > data.MaxContentBytes {
				body = ""
				overflow = append(overflow, e.LocalID)
			}
			rec.Content = body
			rec.Title = truncateNavRunes(makeExcerpt(content, 80), data.MaxFieldRunes)
			rec.Body = truncateNavRunes(makeExcerpt(content, 400), data.MaxFieldRunes)
		} else {
			// 图片/文件：只传摘要，路径仅在主库 meta 中留痕。
			meta["path"] = content
			title := strings.TrimSpace(meta["name"])
			if title == "" {
				title = filepath.Base(strings.TrimSpace(content))
			}
			if title == "." || title == string(os.PathSeparator) {
				title = kind
			}
			rec.Title = truncateNavRunes(title, data.MaxFieldRunes)
		}
		if raw, err := json.Marshal(meta); err == nil {
			rec.Meta = raw
		}
		records = append(records, rec)
	}
	return records, overflow
}

// ApplyRemote 把 data.pull 返回的一页记录合并进本地 history.db。
// 合并规则与 notes 一致：outbox 优先、本地 rev 更高时忽略滞后远端记录。
func (h *HistoryStore) ApplyRemote(records []data.PullRecord, nextCursor string) (applied, removed int, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	pending := map[string]struct{}{}
	if entries, err := readHistoryOutbox(h.outboxPath); err == nil {
		for _, e := range entries {
			pending[e.LocalID] = struct{}{}
		}
	}

	now := time.Now().Format(time.RFC3339Nano)
	for i := range records {
		rec := &records[i]
		syncID := strings.TrimSpace(rec.LocalID)
		if syncID == "" {
			continue
		}
		if _, ok := pending[syncID]; ok {
			continue
		}

		var localRev int64
		localExists := h.db.QueryRow(`SELECT rev FROM history WHERE sync_id=?`, syncID).Scan(&localRev) == nil
		if localExists && localRev > rec.Rev {
			continue
		}

		if rec.Deleted {
			var path string
			if err := h.db.QueryRow(`SELECT content FROM history WHERE sync_id=? AND kind='image'`, syncID).Scan(&path); err == nil && path != "" {
				h.removeImageFiles([]string{path})
			}
			if _, execErr := h.db.Exec(`DELETE FROM history WHERE sync_id=?`, syncID); execErr != nil {
				return applied, removed, execErr
			}
			removed++
			continue
		}

		meta := map[string]string{}
		if len(rec.Meta) > 0 {
			_ = json.Unmarshal(rec.Meta, &meta)
		}
		kind := strings.TrimSpace(meta["kind"])
		if kind == "" {
			kind = "text"
		}
		content := rec.Content
		if !historyContentKind(kind) {
			content = meta["path"]
		}
		pinned := 0
		if meta["pinned"] == "1" || meta["pinned"] == "true" {
			pinned = 1
		}
		// 主库内部标记不写回本地 meta（本地历史只保留原始附加信息）。
		delete(meta, "kind")
		delete(meta, "pinned")
		delete(meta, "path")
		metaJSON := "{}"
		if len(meta) > 0 {
			if raw, err := json.Marshal(meta); err == nil {
				metaJSON = string(raw)
			}
		}

		created := strings.TrimSpace(rec.CreatedAt)
		if created == "" {
			created = strings.TrimSpace(rec.UpdatedAt)
		}
		if created == "" {
			created = now
		}
		if localExists {
			if _, execErr := h.db.Exec(`UPDATE history SET
				kind=?, content=?, meta=?, pinned=?, created_at=?, rev=?, server_rev=?
				WHERE sync_id=?`,
				kind, content, metaJSON, pinned, created, rec.Rev, rec.Rev, syncID,
			); execErr != nil {
				return applied, removed, execErr
			}
		} else if _, execErr := h.db.Exec(`INSERT INTO history
			(kind, content, meta, pinned, created_at, sync_id, rev, server_rev)
			VALUES(?,?,?,?,?,?,?,?)`,
			kind, content, metaJSON, pinned, created, syncID, rec.Rev, rec.Rev,
		); execErr != nil {
			return applied, removed, execErr
		}
		applied++
	}

	if strings.TrimSpace(nextCursor) != "" {
		cf := h.readSyncLocked()
		cf.Cursor = strings.TrimSpace(nextCursor)
		if err := h.writeSyncLocked(cf); err != nil {
			return applied, removed, err
		}
	}
	return applied, removed, nil
}

// ==================== HostService：推送 / 拉取循环 ====================

// StartHistoryDataSync 启动历史 outbox 推送循环（幂等；离线时静默退避）。
func (s *HostService) StartHistoryDataSync() {
	hs := s.rt.History()
	if hs == nil {
		return
	}
	s.historyDataMu.Lock()
	if s.historyDataStarted {
		s.historyDataMu.Unlock()
		return
	}
	s.historyDataStarted = true
	kick := make(chan struct{}, 1)
	stop := make(chan struct{})
	s.historyDataKick = kick
	s.historyDataStop = stop
	s.historyDataMu.Unlock()

	hs.SetChangeHook(func() { s.kickHistoryDataSync() })
	if n, err := hs.EnqueueAllHistoryForBootstrap(); err != nil {
		if s.rt.Logger != nil {
			s.rt.Logger.Warnf("[HistoryData] bootstrap enqueue failed: %v", err)
		}
	} else if n > 0 && s.rt.Logger != nil {
		s.rt.Logger.Infof("[HistoryData] bootstrap enqueued %d existing item(s)", n)
	}
	go s.historyDataLoop(kick, stop)
}

func (s *HostService) kickHistoryDataSync() {
	s.historyDataMu.Lock()
	kick := s.historyDataKick
	s.historyDataMu.Unlock()
	if kick == nil {
		return
	}
	select {
	case kick <- struct{}{}:
	default:
	}
}

func (s *HostService) stopHistoryDataSync() {
	s.historyDataMu.Lock()
	stop := s.historyDataStop
	s.historyDataStop = nil
	s.historyDataKick = nil
	s.historyDataStarted = false
	s.historyDataMu.Unlock()
	if stop != nil {
		close(stop)
	}
}

func (s *HostService) historyDataLoop(kick <-chan struct{}, stop <-chan struct{}) {
	failures := 0
	timer := time.NewTimer(historyDataBootDelay)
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

		pushed, err := s.historyDataFlush()
		if err != nil {
			failures++
			if failures == historyDataMaxFastRetries {
				s.rt.Emit("history:data-sync", map[string]interface{}{
					"status":   "degraded",
					"failures": failures,
					"message":  err.Error(),
				})
				if s.rt.Logger != nil {
					s.rt.Logger.Warnf("[HistoryData] push degraded after %d failures: %v", failures, err)
				}
			}
			timer.Reset(outboxBackoff(failures, historyDataMaxBackoff))
			continue
		}
		if failures > 0 && s.rt.Logger != nil {
			s.rt.Logger.Infof("[HistoryData] push recovered after %d failure(s)", failures)
		}
		failures = 0
		if pushed > 0 && s.rt.Logger != nil {
			s.rt.Logger.Infof("[HistoryData] pushed %d record(s) to main db", pushed)
		}
		if _, _, pullErr := s.historyDataPull(); pullErr != nil && s.rt.Logger != nil {
			s.rt.Logger.Debugf("[HistoryData] pull skipped: %v", pullErr)
		}
		timer.Reset(historyDataIdleInterval)
	}
}

// historyDataFlush 把 outbox 中每个 local_id 的最新状态推送到主库。
func (s *HostService) historyDataFlush() (int, error) {
	s.historyDataPushMu.Lock()
	defer s.historyDataPushMu.Unlock()

	hs := s.rt.History()
	if hs == nil {
		return 0, fmt.Errorf("历史库未初始化")
	}
	entries, err := hs.PendingOutbox()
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
		pluginID = "clipboard"
	}

	selected := historySelectLatest(entries)
	covered := historyCoveredIDs(entries, selected)
	records, overflow := hs.buildPushRecords(selected)
	if len(overflow) > 0 && s.rt.Logger != nil {
		s.rt.Logger.Warnf("[HistoryData] %d item(s) exceed %d bytes, syncing metadata only: %v",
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
		key := fmt.Sprintf("history-%d-%d", time.Now().UnixNano(), start)
		reply, err := client.PushPluginData(pluginID, historyEntity, key, part)
		if err != nil {
			s.rt.resetParentRPC()
			return pushed, err
		}
		if reply.Conflicts > 0 && s.rt.Logger != nil {
			s.rt.Logger.Warnf("[HistoryData] %d conflict(s), server kept", reply.Conflicts)
		}
		// 先确认落库，再删本地队列。
		if err := hs.RemoveOutboxEntries(ids); err != nil {
			return pushed, err
		}
		if err := hs.ApplyServerRevs(reply.ServerRev); err != nil && s.rt.Logger != nil {
			s.rt.Logger.Warnf("[HistoryData] apply server revs failed (local rev may fall behind): %v", err)
		}
		pushed += reply.Applied + reply.Skipped
		if _, ackErr := client.AckPluginData(pluginID, historyEntity, []string{key}, ""); ackErr != nil && s.rt.Logger != nil {
			s.rt.Logger.Debugf("[HistoryData] ack failed (non-fatal): %v", ackErr)
		}
		if end < len(records) {
			time.Sleep(historyDataBatchGap)
		}
	}
	return pushed, nil
}

// historyDataPull 按游标增量拉取主库历史并合并到本地（首次/重装为空游标全量）。
func (s *HostService) historyDataPull() (int, int, error) {
	hs := s.rt.History()
	if hs == nil {
		return 0, 0, fmt.Errorf("历史库未初始化")
	}
	client := s.rt.parentRPC()
	if client == nil {
		return 0, 0, fmt.Errorf("主程序未连接")
	}
	pluginID := s.rt.InternalID
	if pluginID == "" {
		pluginID = "clipboard"
	}

	applied, removed := 0, 0
	cursor := hs.PullCursor()
	for page := 0; page < historyRemoteMaxPages; page++ {
		reply, err := client.PullPluginData(pluginID, historyEntity, cursor, data.MaxPullPageSize)
		if err != nil {
			s.rt.resetParentRPC()
			return applied, removed, err
		}
		if len(reply.Records) > 0 {
			a, r, err := hs.ApplyRemote(reply.Records, reply.NextCursor)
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
		time.Sleep(historyDataPullGap)
	}
	return applied, removed, nil
}

// historySelectLatest 每个 local_id 只保留最后一条。
func historySelectLatest(entries []historyOutboxEntry) []historyOutboxEntry {
	latest := make(map[string]int, len(entries))
	for i := range entries {
		latest[entries[i].LocalID] = i
	}
	selected := make([]historyOutboxEntry, 0, len(latest))
	for i := range entries {
		if latest[entries[i].LocalID] == i {
			selected = append(selected, entries[i])
		}
	}
	return selected
}

// historyCoveredIDs 每条选中记录对应的全部历史行 id（推送成功后一并清理）。
func historyCoveredIDs(entries, selected []historyOutboxEntry) map[string][]int64 {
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

func appendHistoryOutbox(path string, entries []historyOutboxEntry) error {
	return appendOutboxRecords(path, entries)
}

func rewriteHistoryOutbox(path string, entries []historyOutboxEntry) error {
	return rewriteOutboxRecords(path, entries)
}

func readHistoryOutbox(path string) ([]historyOutboxEntry, error) {
	return readOutboxRecords(path, historyOutboxLineMax, func(e *historyOutboxEntry) bool {
		if e.ID <= 0 || strings.TrimSpace(e.LocalID) == "" {
			return false
		}
		if e.Op == "" {
			e.Op = data.OpUpsert
		}
		return true
	})
}
