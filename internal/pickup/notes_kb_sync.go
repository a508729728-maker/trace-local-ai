package pickup

// 笔记 → 知识库「保存后自动同步」的可靠性层：
//   - 内存重试队列（channel 唤醒 + 单 worker）：失败最多重试 3 次，间隔 2s / 5s / 10s；
//   - 同一笔记只保留最新任务：重试等待期间再次保存，旧任务被直接覆盖（含正在执行的任务，
//     其返回结果会被丢弃，避免旧内容把状态改回"已同步"）；
//   - 状态表 + Wails 事件（notes:kb-sync），供前端渲染「正在同步 / 已同步 / 同步失败」。
//
// 待同步任务落盘到 runtime_cache/notes/pending_sync.json：进程退出（含强制结束）后
// 下次启动自动回灌，内容在回灌时从笔记库重新读取（以最新正文为准），
// 因此「改完立刻关软件」不会丢同步。
//
// 落盘只记录任务坐标（note_id / kb_id / doc_id / attempt / ready_at），不存正文：
// 回灌时若笔记已删除或已移出知识库，该条直接丢弃，自然收敛。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	// notesKBStateSyncing 正在推送（含等待重试）
	notesKBStateSyncing = "syncing"
	// notesKBStateSynced 已同步到知识库
	notesKBStateSynced = "synced"
	// notesKBStateFailed 重试耗尽，需用户手动重试
	notesKBStateFailed = "failed"
	// notesKBStateIdle 尚未发生过同步（未加入知识库 / 刚启动）
	notesKBStateIdle = "idle"

	// notesKBSyncEvent 同步状态变化事件：{note_id, state, attempt, error, updated_at}
	notesKBSyncEvent = "notes:kb-sync"
)

// notesKBSyncRetryDelays 失败重试间隔（最多 3 次）
var notesKBSyncRetryDelays = []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second}

// notesSyncTask 一次待推送任务（内容为入队时的快照；新保存会整体替换）
type notesSyncTask struct {
	noteID  string
	kbID    string
	title   string
	content string
	srcPath string
	docID   string

	attempt int       // 已重试次数（0 表示尚未重试）
	readyAt time.Time // 最早可执行时间（重试退避用）
	gen     uint64    // 任务代次：用于识别是否已被新保存覆盖
}

// notesSyncStatus 暴露给前端的同步状态快照
type notesSyncStatus struct {
	State     string `json:"state"`
	Attempt   int    `json:"attempt"`
	Error     string `json:"error,omitempty"`
	UpdatedAt int64  `json:"updated_at"`
}

// notesSyncDiskTask 落盘的任务坐标（正文不落盘，回灌时从笔记库重读最新内容）
type notesSyncDiskTask struct {
	NoteID  string `json:"note_id"`
	KBID    string `json:"kb_id"`
	DocID   string `json:"doc_id"`
	Attempt int    `json:"attempt"`
	ReadyAt int64  `json:"ready_at"`        // 毫秒时间戳，早于当前时间则立即执行
	State   string `json:"state,omitempty"` // pending（待执行）/ failed（重试耗尽，等下次启动或用户手动重试）
}

// notesSyncPendingFile 落盘文件结构（version 便于后续格式演进）
type notesSyncPendingFile struct {
	Version int                 `json:"version"`
	Tasks   []notesSyncDiskTask `json:"tasks"`
}

const notesSyncPendingVersion = 1

// 落盘任务状态：failed 表示本进程内重试已耗尽，仍保留在磁盘等待下次启动回灌
const (
	notesSyncDiskStatePending = "pending"
	notesSyncDiskStateFailed  = "failed"
)

// notesKBSyncer 内存重试队列（每个笔记最多一条待执行任务）
type notesKBSyncer struct {
	mu      sync.Mutex
	pending map[string]*notesSyncTask
	failed  map[string]*notesSyncDiskTask // 重试耗尽的任务：只存坐标不存正文，等待手动重试或下次启动回灌
	status  map[string]*notesSyncStatus
	// gens 每个笔记的任务代次：入队/成功标记/清除都会自增，
	// 用于识别「执行期间状态已被新保存或移出操作覆盖」，从而丢弃过期结果。
	gens map[string]uint64
	wake chan struct{}

	push   func(*notesSyncTask) error
	notify func(noteID string, st notesSyncStatus)
	delays []time.Duration

	// 落盘（persistPath 为空表示不落盘，单测默认走纯内存）
	persistPath string
	persistMu   sync.Mutex // 串行化写盘，保证文件内容不因并发写入而回退
	reload      func(noteID string) (*notesSyncTask, bool)
	warnf       func(format string, args ...interface{})
}

func newNotesKBSyncer(push func(*notesSyncTask) error, notify func(string, notesSyncStatus)) *notesKBSyncer {
	s := &notesKBSyncer{
		pending: make(map[string]*notesSyncTask),
		failed:  make(map[string]*notesSyncDiskTask),
		status:  make(map[string]*notesSyncStatus),
		gens:    make(map[string]uint64),
		wake:    make(chan struct{}, 1),
		push:    push,
		notify:  notify,
		delays:  notesKBSyncRetryDelays,
	}
	go s.run()
	return s
}

// nextGenLocked 递增并返回某笔记的任务代次（调用方必须持锁）
func (s *notesKBSyncer) nextGenLocked(noteID string) uint64 {
	s.gens[noteID]++
	return s.gens[noteID]
}

// Enqueue 入队（或覆盖）某笔记的同步任务，并立即广播 syncing 状态。
func (s *notesKBSyncer) Enqueue(task *notesSyncTask) {
	if task == nil || task.noteID == "" {
		return
	}
	s.mu.Lock()
	task.gen = s.nextGenLocked(task.noteID)
	task.attempt = 0
	task.readyAt = time.Now()
	s.pending[task.noteID] = task
	delete(s.failed, task.noteID) // 新一轮推送覆盖此前耗尽态
	st := notesSyncStatus{State: notesKBStateSyncing, UpdatedAt: time.Now().UnixMilli()}
	s.status[task.noteID] = &st
	s.emit(task.noteID, st) // 状态与事件在同一临界区内，保证事件顺序与新任务一致
	s.mu.Unlock()

	s.persist()
	s.signal()
}

// Status 返回某笔记当前同步状态（无记录时视为 idle）。
func (s *notesKBSyncer) Status(noteID string) notesSyncStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, ok := s.status[noteID]; ok {
		return *st
	}
	return notesSyncStatus{State: notesKBStateIdle}
}

// MarkSynced 外部流程已确认推送成功（如「加入知识库」首推），直接置为已同步并清空待执行任务。
func (s *notesKBSyncer) MarkSynced(noteID string) {
	s.mu.Lock()
	delete(s.pending, noteID)
	delete(s.failed, noteID)
	s.nextGenLocked(noteID) // 使在途任务的返回结果失效
	st := notesSyncStatus{State: notesKBStateSynced, UpdatedAt: time.Now().UnixMilli()}
	s.status[noteID] = &st
	s.emit(noteID, st)
	s.mu.Unlock()
	s.persist()
}

// Clear 丢弃待执行任务并清除状态（笔记移出知识库 / 删除时调用）。
// 必须让在途任务失效：否则重试成功后会把已移出的内容重新推回知识库。
func (s *notesKBSyncer) Clear(noteID string) {
	s.mu.Lock()
	delete(s.pending, noteID)
	delete(s.failed, noteID)
	delete(s.status, noteID)
	s.nextGenLocked(noteID) // 使在途任务的返回结果失效，不再重试
	s.emit(noteID, notesSyncStatus{State: notesKBStateIdle, UpdatedAt: time.Now().UnixMilli()})
	s.mu.Unlock()
	s.persist()
}

// run 单 worker：取最早到期任务执行；无任务时等待唤醒（30s 兜底防止唤醒丢失）。
func (s *notesKBSyncer) run() {
	for {
		task, wait := s.pickReady(time.Now())
		if task == nil {
			select {
			case <-s.wake:
			case <-time.After(30 * time.Second):
			}
			continue
		}
		if wait > 0 {
			select {
			case <-time.After(wait):
			case <-s.wake:
			}
			continue
		}
		s.execute(task)
	}
}

// pickReady 选出最早到期的任务；未到期返回 (task, 剩余等待)
func (s *notesKBSyncer) pickReady(now time.Time) (*notesSyncTask, time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var best *notesSyncTask
	var bestWait time.Duration
	for _, task := range s.pending {
		wait := task.readyAt.Sub(now)
		if wait < 0 {
			wait = 0
		}
		if best == nil || wait < bestWait {
			best, bestWait = task, wait
		}
	}
	return best, bestWait
}

// execute 执行一次推送：成功/失败都会更新状态；失败且未耗尽重试次数则按退避重新入队。
//
// 注意：开始执行时只从内存队列摘除任务，不立即重写落盘文件——
// 若推送途中进程被杀，磁盘上仍保留该任务，重启后会重新推送（doc_id 幂等，重复推送安全）。
func (s *notesKBSyncer) execute(task *notesSyncTask) {
	s.mu.Lock()
	cur, ok := s.pending[task.noteID]
	if !ok || cur.gen != task.gen {
		s.mu.Unlock()
		return // 已被新保存覆盖
	}
	delete(s.pending, task.noteID)
	s.mu.Unlock()

	err := s.push(task)

	s.mu.Lock()
	// 执行期间发生新的保存或移出/清除：代次已变化，丢弃本次结果（不写状态、不再重试）
	if s.gens[task.noteID] != task.gen {
		s.mu.Unlock()
		return
	}
	if err == nil {
		st := notesSyncStatus{State: notesKBStateSynced, Attempt: task.attempt, UpdatedAt: time.Now().UnixMilli()}
		s.status[task.noteID] = &st
		s.emit(task.noteID, st)
		s.mu.Unlock()
		s.persist()
		return
	}
	if task.attempt < len(s.delays) {
		task.attempt++
		task.readyAt = time.Now().Add(s.delays[task.attempt-1])
		s.pending[task.noteID] = task
		st := notesSyncStatus{
			State: notesKBStateSyncing, Attempt: task.attempt,
			Error: err.Error(), UpdatedAt: time.Now().UnixMilli(),
		}
		s.status[task.noteID] = &st
		s.emit(task.noteID, st)
		s.mu.Unlock()
		s.persist()
		s.signal()
		return
	}

	st := notesSyncStatus{
		State: notesKBStateFailed, Attempt: task.attempt,
		Error: err.Error(), UpdatedAt: time.Now().UnixMilli(),
	}
	s.status[task.noteID] = &st
	// 耗尽态只保留任务坐标（不含正文），避免失败笔记的正文长期驻留内存
	s.failed[task.noteID] = &notesSyncDiskTask{
		NoteID: task.noteID, KBID: task.kbID, DocID: task.docID,
		Attempt: task.attempt, ReadyAt: task.readyAt.UnixMilli(), State: notesSyncDiskStateFailed,
	}
	s.emit(task.noteID, st)
	s.mu.Unlock()
	s.persist()
}

func (s *notesKBSyncer) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *notesKBSyncer) emit(noteID string, st notesSyncStatus) {
	if s.notify == nil {
		return
	}
	s.notify(noteID, st)
}

// ==================== 落盘与启动回灌 ====================

// EnablePersistence 挂载待同步任务落盘，并立即回灌上次未完成的任务。
//   - path：落盘文件绝对路径（如 runtime_cache/notes/pending_sync.json）；
//   - reload：按 note_id 从笔记库重建任务快照（内容以最新正文为准）；
//     返回 false 表示笔记已删除/已移出知识库，该条直接丢弃；
//   - warnf：落盘失败等告警日志出口（可空）。
//
// 必须在首次 Enqueue 之前调用（HostService 在创建队列后立即挂载）。
func (s *notesKBSyncer) EnablePersistence(path string, reload func(string) (*notesSyncTask, bool), warnf func(string, ...interface{})) {
	if path == "" {
		return
	}
	s.mu.Lock()
	s.persistPath = path
	s.reload = reload
	s.warnf = warnf
	s.mu.Unlock()
	s.restore()
}

// restore 读取落盘文件并回灌队列；失效条目（笔记已删/已移出）直接丢弃。
func (s *notesKBSyncer) restore() {
	s.mu.Lock()
	path, reload := s.persistPath, s.reload
	s.mu.Unlock()
	if path == "" || reload == nil {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			s.warn("[Notes] 读取待同步任务失败：%v", err)
		}
		return
	}
	var file notesSyncPendingFile
	if err := json.Unmarshal(data, &file); err != nil {
		s.warn("[Notes] 待同步任务文件损坏，已丢弃：%v", err)
		_ = removeFileWithRetry(path)
		return
	}

	type restoredStatus struct {
		noteID string
		st     notesSyncStatus
	}
	events := make([]restoredStatus, 0, len(file.Tasks))
	dropped := 0
	now := time.Now()

	s.mu.Lock()
	for _, d := range file.Tasks {
		if d.NoteID == "" {
			dropped++
			continue
		}
		task, ok := reload(d.NoteID)
		if !ok || task == nil {
			dropped++
			continue
		}
		if task.kbID == "" {
			task.kbID = d.KBID
		}
		if task.docID == "" {
			task.docID = d.DocID
		}
		task.attempt = d.Attempt
		if d.State == notesSyncDiskStateFailed {
			// 上一进程已耗尽重试：新进程重新给满额预算，立刻重试一次
			task.attempt = 0
		}
		if task.attempt < 0 {
			task.attempt = 0
		}
		if task.attempt > len(s.delays) {
			task.attempt = len(s.delays)
		}
		task.readyAt = time.UnixMilli(d.ReadyAt)
		if d.State == notesSyncDiskStateFailed || task.readyAt.Before(now) {
			task.readyAt = now // 停机期间已过退避期/上次已失败：立即重试
		}
		task.gen = s.nextGenLocked(task.noteID)
		s.pending[task.noteID] = task
		st := notesSyncStatus{State: notesKBStateSyncing, Attempt: task.attempt, UpdatedAt: now.UnixMilli()}
		s.status[task.noteID] = &st
		events = append(events, restoredStatus{noteID: task.noteID, st: st})
	}
	s.mu.Unlock()

	// 事件在解锁后统一广播（回灌场景无并发覆盖风险）
	for _, ev := range events {
		s.emit(ev.noteID, ev.st)
	}
	restored := len(events)
	if restored > 0 {
		s.persist() // 规范化文件（丢弃失效条目、清理过期 readyAt）
		s.signal()
		s.warn("[Notes] 已恢复 %d 个待同步任务（丢弃失效 %d 个）", restored, dropped)
	} else if dropped > 0 {
		s.persist()
	}
}

// persist 把当前待执行任务原子写盘（tmp + rename）；队列为空时删除文件。
// 写盘由 persistMu 串行化，避免并发写导致旧快照覆盖新快照。
func (s *notesKBSyncer) persist() {
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	s.mu.Lock()
	path := s.persistPath
	file := notesSyncPendingFile{
		Version: notesSyncPendingVersion,
		Tasks:   make([]notesSyncDiskTask, 0, len(s.pending)+len(s.failed)),
	}
	for noteID, task := range s.pending {
		file.Tasks = append(file.Tasks, notesSyncDiskTask{
			NoteID:  noteID,
			KBID:    task.kbID,
			DocID:   task.docID,
			Attempt: task.attempt,
			ReadyAt: task.readyAt.UnixMilli(),
			State:   notesSyncDiskStatePending,
		})
	}
	for noteID, task := range s.failed {
		file.Tasks = append(file.Tasks, notesSyncDiskTask{
			NoteID:  noteID,
			KBID:    task.KBID,
			DocID:   task.DocID,
			Attempt: task.Attempt,
			ReadyAt: task.ReadyAt,
			State:   notesSyncDiskStateFailed,
		})
	}
	s.mu.Unlock()

	if path == "" {
		return
	}
	if len(file.Tasks) == 0 {
		if err := removeFileWithRetry(path); err != nil && !os.IsNotExist(err) {
			s.warn("[Notes] 清理待同步任务文件失败：%v", err)
		}
		return
	}
	data, err := json.Marshal(file)
	if err != nil {
		s.warn("[Notes] 序列化待同步任务失败：%v", err)
		return
	}
	if err := writeFileAtomicWithRetry(path, data); err != nil {
		s.warn("[Notes] 写入待同步任务失败：%v", err)
	}
}

// Windows 上 os.Rename / os.Remove 可能被防病毒、Everything 等索引服务短暂占用
// 返回 "Access is denied"；做 3 次 × 100ms 的有限重试，仍失败才告警。
const (
	notesSyncPersistRetries  = 3
	notesSyncPersistInterval = 100 * time.Millisecond
)

// writeFileAtomicWithRetry 先写 .tmp 再 rename，保证文件要么是旧快照要么是新快照（不会读到半截 JSON）。
// 与 ocr_engine.go 的 writeFileAtomic 区别：带目录创建 + Windows 占用有限重试。
// 注意：调用方不得持有 s.mu（写盘只在 persistMu 下串行，不阻塞入队/状态更新）。
func writeFileAtomicWithRetry(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	var err error
	for i := 0; i < notesSyncPersistRetries; i++ {
		if i > 0 {
			time.Sleep(notesSyncPersistInterval)
		}
		if err = os.Rename(tmp, path); err == nil {
			return nil
		}
	}
	_ = os.Remove(tmp)
	return err
}

// removeFileWithRetry 删除文件，同样对 Windows 文件占用做有限重试
func removeFileWithRetry(path string) error {
	var err error
	for i := 0; i < notesSyncPersistRetries; i++ {
		if i > 0 {
			time.Sleep(notesSyncPersistInterval)
		}
		if err = os.Remove(path); err == nil || os.IsNotExist(err) {
			return err
		}
	}
	return err
}

// warn 输出告警（未注入 warnf 时静默）
func (s *notesKBSyncer) warn(format string, args ...interface{}) {
	s.mu.Lock()
	w := s.warnf
	s.mu.Unlock()
	if w != nil {
		w(format, args...)
	}
}

// ==================== HostService 接线与 Wails 绑定 ====================

// notesSyncer 惰性创建同步队列（推送实现复用 kb_push.go 的 KBPushDocumentWithID）。
// 创建时即挂载落盘并回灌上次未完成的任务。
// 独立运行（双击 exe 裸跑）没有知识库提交通道：不创建队列、不落盘待同步任务，
// 各调用方需容忍 nil 返回（见下方 enqueue/status/retry/clear 等委托点）。
func (s *HostService) notesSyncer() *notesKBSyncer {
	if s.rt != nil && s.rt.Standalone {
		return nil
	}
	s.notesSyncOnce.Do(func() {
		s.notesSync = newNotesKBSyncer(
			func(task *notesSyncTask) error {
				// 单 worker 串行：用较短的 hook 超时快速失败，避免一次挂起把后续笔记全部堵住
				return s.kbPushDocumentWithID(task.kbID, task.title, task.content, task.srcPath, task.docID, kbPushSyncHookTimeout)
			},
			func(noteID string, st notesSyncStatus) {
				if s.rt == nil {
					return
				}
				s.rt.Emit(notesKBSyncEvent, map[string]interface{}{
					"note_id":    noteID,
					"state":      st.State,
					"attempt":    st.Attempt,
					"error":      st.Error,
					"updated_at": st.UpdatedAt,
				})
				if lg := s.rt.Logger; lg != nil {
					switch st.State {
					case notesKBStateFailed:
						lg.Warnf("[Notes] KB sync failed after %d retries: note=%s err=%s", st.Attempt, noteID, st.Error)
					case notesKBStateSyncing:
						if st.Attempt > 0 {
							lg.Warnf("[Notes] KB sync retry %d/%d: note=%s err=%s", st.Attempt, len(notesKBSyncRetryDelays), noteID, st.Error)
						}
					case notesKBStateSynced:
						lg.Infof("[Notes] KB synced note %s", noteID)
					}
				}
			},
		)
		s.notesSync.EnablePersistence(
			filepath.Join(s.rt.CacheDir(), "notes", "pending_sync.json"),
			s.reloadNotesKBSyncTask,
			func(format string, args ...interface{}) {
				if s.rt.Logger != nil {
					s.rt.Logger.Warnf(format, args...)
				}
			},
		)
	})
	return s.notesSync
}

// reloadNotesKBSyncTask 回灌用：按 note_id 从笔记库重建任务快照（正文取最新）。
// 笔记已删除或已移出知识库时返回 false，回灌时该条丢弃。
func (s *HostService) reloadNotesKBSyncTask(noteID string) (*notesSyncTask, bool) {
	st := s.rt.Notes()
	if st == nil {
		return nil, false
	}
	item, err := st.Get(noteID)
	if err != nil || item == nil || !item.KBState || item.KBID == "" {
		return nil, false
	}
	// doc_id 与加库共用 kbDocIDForNote 规则：落库值优先，历史数据回退按笔记 ID 推导
	return &notesSyncTask{
		noteID:  item.ID,
		kbID:    item.KBID,
		title:   item.Title,
		content: item.Content,
		srcPath: st.MirrorPath(item.ID),
		docID:   kbDocIDForNote(item),
	}, true
}

// enqueueNotesKBSync 把当前笔记内容加入同步队列（内容快照，重试沿用同一份内容）
func (s *HostService) enqueueNotesKBSync(item *NoteItem) {
	if item == nil || !item.KBState || item.KBID == "" {
		return
	}
	task, ok := s.reloadNotesKBSyncTask(item.ID)
	if !ok {
		return
	}
	if sync := s.notesSyncer(); sync != nil {
		sync.Enqueue(task)
	}
}

// NotesKBSyncStatus 查询笔记的知识库同步状态（前端进入编辑页或收到事件后补拉）。
// 返回 {note_id, state, attempt, error, updated_at, max_retry}；
// state: idle / syncing / synced / failed。独立运行恒为 idle（无同步队列）。
func (s *HostService) NotesKBSyncStatus(noteID string) map[string]interface{} {
	if sync := s.notesSyncer(); sync != nil {
		st := sync.Status(noteID)
		return map[string]interface{}{
			"note_id":    noteID,
			"state":      st.State,
			"attempt":    st.Attempt,
			"error":      st.Error,
			"updated_at": st.UpdatedAt,
			"max_retry":  len(notesKBSyncRetryDelays),
		}
	}
	return map[string]interface{}{
		"note_id":    noteID,
		"state":      notesKBStateIdle,
		"standalone": true,
	}
}

// NotesKBSyncRetry 手动重推（前端「同步失败，点击重试」调用）。
// 读取笔记最新内容重新入队，重试计数归零，仍走同一退避策略。
func (s *HostService) NotesKBSyncRetry(noteID string) error {
	if s.notesSyncer() == nil {
		return fmt.Errorf("独立版暂不支持知识库同步，请在主程序中打开笔记插件使用")
	}
	st, err := s.notesStore()
	if err != nil {
		return err
	}
	item, err := st.Get(noteID)
	if err != nil {
		return err
	}
	if !item.KBState {
		return fmt.Errorf("该笔记未加入知识库")
	}
	s.enqueueNotesKBSync(item)
	return nil
}

// markNotesKBSynced 首推成功（NotesJoinKB）后直接置为已同步
func (s *HostService) markNotesKBSynced(noteID string) {
	if sync := s.notesSyncer(); sync != nil {
		sync.MarkSynced(noteID)
	}
}

// clearNotesKBSync 移出知识库/删除后清空状态与在途任务，防止重试把内容重新推回
func (s *HostService) clearNotesKBSync(noteID string) {
	if sync := s.notesSyncer(); sync != nil {
		sync.Clear(noteID)
	}
}
