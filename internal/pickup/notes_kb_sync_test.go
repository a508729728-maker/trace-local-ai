package pickup

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// newTestSyncer 构造测试用同步队列：退避间隔缩短为 10ms，避免拖慢单测
func newTestSyncer(push func(*notesSyncTask) error) *notesKBSyncer {
	s := newNotesKBSyncer(push, nil)
	s.delays = []time.Duration{10 * time.Millisecond, 10 * time.Millisecond, 10 * time.Millisecond}
	return s
}

// waitSyncState 轮询等待目标状态（最多 2s）
func waitSyncState(t *testing.T, s *notesKBSyncer, noteID, want string) notesSyncStatus {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if st := s.Status(noteID); st.State == want {
			return st
		}
		time.Sleep(5 * time.Millisecond)
	}
	st := s.Status(noteID)
	t.Fatalf("等待状态 %q 超时，当前 state=%q attempt=%d err=%q", want, st.State, st.Attempt, st.Error)
	return st
}

// TestNotesKBSyncRetryThenSuccess 失败两次后第三次成功：状态 synced，重试计数 2
func TestNotesKBSyncRetryThenSuccess(t *testing.T) {
	var calls int32
	s := newTestSyncer(func(*notesSyncTask) error {
		if atomic.AddInt32(&calls, 1) < 3 {
			return errors.New("知识库服务不可用")
		}
		return nil
	})

	s.Enqueue(&notesSyncTask{noteID: "n1", kbID: "kb", title: "t", content: "c"})
	st := waitSyncState(t, s, "n1", notesKBStateSynced)

	if st.Attempt != 2 {
		t.Fatalf("同步成功时重试次数 = %d, want 2", st.Attempt)
	}
	if got := atomic.LoadInt32(&calls); got != 3 {
		t.Fatalf("推送调用次数 = %d, want 3", got)
	}
}

// TestNotesKBSyncRetryExhausted 连续失败：1 次首推 + 3 次重试后置 failed
func TestNotesKBSyncRetryExhausted(t *testing.T) {
	var calls int32
	s := newTestSyncer(func(*notesSyncTask) error {
		atomic.AddInt32(&calls, 1)
		return errors.New("网络不可达")
	})

	s.Enqueue(&notesSyncTask{noteID: "n1", kbID: "kb", title: "t", content: "c"})
	st := waitSyncState(t, s, "n1", notesKBStateFailed)

	if st.Attempt != len(s.delays) {
		t.Fatalf("失败时重试次数 = %d, want %d", st.Attempt, len(s.delays))
	}
	if st.Error == "" {
		t.Fatalf("失败状态应携带错误原因")
	}
	if got := atomic.LoadInt32(&calls); got != int32(1+len(s.delays)) {
		t.Fatalf("推送调用次数 = %d, want %d", got, 1+len(s.delays))
	}
}

// TestNotesKBSyncNewSaveOverrides 执行期间再次保存：旧任务结果被丢弃，最终状态来自新任务
func TestNotesKBSyncNewSaveOverrides(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var mu sync.Mutex
	var pushed []string

	s := newTestSyncer(func(task *notesSyncTask) error {
		mu.Lock()
		pushed = append(pushed, task.content)
		mu.Unlock()
		if task.content == "v1" {
			close(started)
			<-release // 卡住首次推送，制造「执行期间又保存」的窗口
		}
		return nil
	})

	s.Enqueue(&notesSyncTask{noteID: "n1", kbID: "kb", content: "v1"})
	<-started
	s.Enqueue(&notesSyncTask{noteID: "n1", kbID: "kb", content: "v2"}) // 覆盖
	close(release)

	waitSyncState(t, s, "n1", notesKBStateSynced)

	mu.Lock()
	defer mu.Unlock()
	if len(pushed) < 2 {
		t.Fatalf("推送次数 = %d, want >= 2（应先推 v1 再推 v2）", len(pushed))
	}
	if pushed[len(pushed)-1] != "v2" {
		t.Fatalf("最后一次推送内容 = %q, want v2", pushed[len(pushed)-1])
	}
}

// TestNotesKBSyncClearCancelsInFlight 移出知识库后清空：在途任务结果被丢弃且不再重试
func TestNotesKBSyncClearCancelsInFlight(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var calls int32

	s := newTestSyncer(func(*notesSyncTask) error {
		atomic.AddInt32(&calls, 1)
		close(started)
		<-release
		return errors.New("模拟失败")
	})

	s.Enqueue(&notesSyncTask{noteID: "n1", kbID: "kb", content: "v1"})
	<-started
	s.Clear("n1") // 用户移出知识库
	close(release)

	time.Sleep(80 * time.Millisecond)
	if st := s.Status("n1"); st.State != notesKBStateIdle {
		t.Fatalf("Clear 后状态 = %q, want idle", st.State)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("Clear 后不应继续重试，推送次数 = %d, want 1", got)
	}
}

// TestNotesKBSyncMarkSyncedClearsPending 首推成功标记已同步：丢弃排队任务，避免重复推送
func TestNotesKBSyncMarkSyncedClearsPending(t *testing.T) {
	var calls int32
	s := newTestSyncer(func(*notesSyncTask) error {
		atomic.AddInt32(&calls, 1)
		return nil
	})
	s.delays = []time.Duration{time.Hour} // 让任务停留在退避等待中

	// 先制造一次失败，使任务处于 1h 退避等待
	s.push = func(*notesSyncTask) error { return errors.New("不可用") }
	s.Enqueue(&notesSyncTask{noteID: "n1", kbID: "kb", content: "v1"})
	// 等第一次失败进入退避
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		_, queued := s.pending["n1"]
		s.mu.Unlock()
		if queued {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	s.MarkSynced("n1")
	if st := s.Status("n1"); st.State != notesKBStateSynced {
		t.Fatalf("MarkSynced 后状态 = %q, want synced", st.State)
	}
	time.Sleep(60 * time.Millisecond)
	s.mu.Lock()
	_, queued := s.pending["n1"]
	s.mu.Unlock()
	if queued {
		t.Fatalf("MarkSynced 后不应仍有排队任务")
	}
}

// ==================== 落盘与启动回灌 ====================

// waitSyncAttempt 轮询等待重试计数到达目标值（最多 2s）
func waitSyncAttempt(t *testing.T, s *notesKBSyncer, noteID string, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if s.Status(noteID).Attempt == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("等待 attempt=%d 超时，当前 attempt=%d state=%s", want, s.Status(noteID).Attempt, s.Status(noteID).State)
}

// readPendingFile 读取落盘文件；文件不存在返回 (nil, false)。
// Windows 上并发 rename 可能短暂占用文件，这里做少量重试避免测试抖动。
func readPendingFile(t *testing.T, path string) (*notesSyncPendingFile, bool) {
	t.Helper()
	var data []byte
	var err error
	for i := 0; i < 20; i++ {
		data, err = os.ReadFile(path)
		if err == nil || os.IsNotExist(err) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false
		}
		t.Fatalf("读取落盘文件失败: %v", err)
	}
	var file notesSyncPendingFile
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatalf("解析落盘文件失败: %v", err)
	}
	return &file, true
}

// waitPendingFile 等待落盘文件出现/消失（状态事件先于写盘，需要轮询避免竞态）
func waitPendingFile(t *testing.T, path string, wantExists bool) *notesSyncPendingFile {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if file, ok := readPendingFile(t, path); ok == wantExists {
			return file
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("等待落盘文件存在=%v 超时", wantExists)
	return nil
}

// waitPendingFileCond 等待落盘文件出现且内容满足条件（emit 先于 persist，需要按内容轮询避免竞态）
func waitPendingFileCond(t *testing.T, path, describe string, cond func(*notesSyncPendingFile) bool) *notesSyncPendingFile {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if file, ok := readPendingFile(t, path); ok && cond(file) {
			return file
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("等待落盘文件 %s 超时", describe)
	return nil
}

// waitPendingTaskState 等待指定任务落盘内容达到预期状态（emit 先于 persist，文件内容晚于内存态）
func waitPendingTaskState(t *testing.T, path, noteID, wantState string) *notesSyncPendingFile {
	t.Helper()
	return waitPendingFileCond(t, path, "任务 "+noteID+" 落盘为 "+wantState, func(f *notesSyncPendingFile) bool {
		for i := range f.Tasks {
			if f.Tasks[i].NoteID == noteID && f.Tasks[i].State == wantState {
				return true
			}
		}
		return false
	})
}

// TestNotesKBSyncPendingPersisted 重试等待中的任务必须落盘（进程被杀后可回灌）
func TestNotesKBSyncPendingPersisted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes", "pending_sync.json")
	s := newTestSyncer(func(*notesSyncTask) error { return errors.New("不可用") })
	s.delays = []time.Duration{time.Hour} // 让任务停在退避等待
	s.EnablePersistence(path, func(string) (*notesSyncTask, bool) { return nil, false }, nil)

	s.Enqueue(&notesSyncTask{noteID: "n1", kbID: "kb", docID: "notes-n1", content: "c"})
	waitSyncAttempt(t, s, "n1", 1)

	// 内存态 attempt=1 事件先于 persist 写盘，按内容轮询到 Attempt=1 快照
	file := waitPendingFileCond(t, path, "任务 n1 落盘 Attempt=1", func(f *notesSyncPendingFile) bool {
		return len(f.Tasks) == 1 && f.Tasks[0].NoteID == "n1" && f.Tasks[0].Attempt == 1
	})
	if file.Tasks[0].DocID != "notes-n1" || file.Tasks[0].KBID != "kb" {
		t.Fatalf("落盘任务坐标缺失: %+v", file.Tasks[0])
	}
}

// TestNotesKBSyncRestoreOnStartup 启动回灌：正文取笔记库最新内容，成功后清理落盘文件
func TestNotesKBSyncRestoreOnStartup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes", "pending_sync.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("创建目录失败: %v", err)
	}
	disk := notesSyncPendingFile{
		Version: notesSyncPendingVersion,
		Tasks: []notesSyncDiskTask{{
			NoteID: "n1", KBID: "kb", DocID: "notes-n1",
			Attempt: 1, ReadyAt: time.Now().Add(-time.Minute).UnixMilli(),
		}},
	}
	data, _ := json.Marshal(disk)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("写入落盘文件失败: %v", err)
	}

	var mu sync.Mutex
	var got string
	s := newTestSyncer(func(task *notesSyncTask) error {
		mu.Lock()
		got = task.content
		mu.Unlock()
		return nil
	})
	s.EnablePersistence(path, func(noteID string) (*notesSyncTask, bool) {
		if noteID != "n1" {
			return nil, false
		}
		return &notesSyncTask{noteID: "n1", kbID: "kb", docID: "notes-n1", content: "latest"}, true
	}, nil)

	st := waitSyncState(t, s, "n1", notesKBStateSynced)
	if st.Attempt != 1 {
		t.Fatalf("回灌后重试计数 = %d, want 1（应沿用落盘值）", st.Attempt)
	}
	mu.Lock()
	content := got
	mu.Unlock()
	if content != "latest" {
		t.Fatalf("回灌推送内容 = %q, want latest（应从笔记库重读）", content)
	}
	waitPendingFile(t, path, false) // 同步成功后应清理落盘文件
}

// TestNotesKBSyncRestoreDropsInvalid 回灌时笔记已删除/已移出：丢弃任务并清理文件
func TestNotesKBSyncRestoreDropsInvalid(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes", "pending_sync.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("创建目录失败: %v", err)
	}
	disk := notesSyncPendingFile{
		Version: notesSyncPendingVersion,
		Tasks:   []notesSyncDiskTask{{NoteID: "n_gone", KBID: "kb", Attempt: 1}},
	}
	data, _ := json.Marshal(disk)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("写入落盘文件失败: %v", err)
	}

	var calls int32
	s := newTestSyncer(func(*notesSyncTask) error {
		atomic.AddInt32(&calls, 1)
		return nil
	})
	s.EnablePersistence(path, func(string) (*notesSyncTask, bool) { return nil, false }, nil)

	time.Sleep(50 * time.Millisecond)
	if got := atomic.LoadInt32(&calls); got != 0 {
		t.Fatalf("失效任务不应推送，推送次数 = %d", got)
	}
	if _, ok := readPendingFile(t, path); ok {
		t.Fatalf("失效任务应被清理，落盘文件不应保留")
	}
}

// TestNotesKBSyncClearRemovesPersisted 移出知识库 Clear 后必须同步清理落盘文件
func TestNotesKBSyncClearRemovesPersisted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes", "pending_sync.json")
	s := newTestSyncer(func(*notesSyncTask) error { return errors.New("不可用") })
	s.delays = []time.Duration{time.Hour}
	s.EnablePersistence(path, func(string) (*notesSyncTask, bool) { return nil, false }, nil)

	s.Enqueue(&notesSyncTask{noteID: "n1", kbID: "kb", content: "v1"})
	waitSyncAttempt(t, s, "n1", 1)
	waitPendingFile(t, path, true) // 前置条件：任务已落盘

	s.Clear("n1")
	if _, ok := readPendingFile(t, path); ok {
		t.Fatalf("Clear 后应删除落盘任务")
	}
}

// TestNotesKBSyncFailedPersistedAndRestored 重试耗尽后仍落盘（state=failed），
// 下次启动回灌并重新给满额重试预算，推送成功即清理文件。
func TestNotesKBSyncFailedPersistedAndRestored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes", "pending_sync.json")
	var calls int32
	s1 := newTestSyncer(func(*notesSyncTask) error {
		atomic.AddInt32(&calls, 1)
		return errors.New("不可用")
	})
	s1.EnablePersistence(path, func(string) (*notesSyncTask, bool) { return nil, false }, nil)
	s1.Enqueue(&notesSyncTask{noteID: "n1", kbID: "kb", docID: "notes-n1", content: "v1"})
	waitSyncState(t, s1, "n1", notesKBStateFailed)

	// 内存态 failed 事件先于 persist 写盘，按内容轮询到 failed 快照
	file := waitPendingTaskState(t, path, "n1", notesSyncDiskStateFailed)
	if len(file.Tasks) != 1 {
		t.Fatalf("耗尽后落盘应只保留该任务: %+v", file.Tasks)
	}

	// 模拟重启：新队列回灌同一文件（正文取最新 v2），推送成功
	var pushed int32
	s2 := newTestSyncer(func(*notesSyncTask) error {
		atomic.AddInt32(&pushed, 1)
		return nil
	})
	s2.EnablePersistence(path, func(noteID string) (*notesSyncTask, bool) {
		if noteID != "n1" {
			return nil, false
		}
		return &notesSyncTask{noteID: "n1", kbID: "kb", docID: "notes-n1", content: "v2"}, true
	}, nil)

	st := waitSyncState(t, s2, "n1", notesKBStateSynced)
	if st.Attempt != 0 {
		t.Fatalf("回灌后应重置重试预算，attempt = %d, want 0", st.Attempt)
	}
	if got := atomic.LoadInt32(&pushed); got != 1 {
		t.Fatalf("回灌推送次数 = %d, want 1", got)
	}
	waitPendingFile(t, path, false)
}
