package plugin

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ===== 后台待办（pending）与调度 =====
//
// 规范依据：插件生命周期技术规范_v1.0 §7。
// 后台任务遇到未运行 / 待配置插件时不得拉起，改为「跳过 + 记待办」；
// 待办按内容哈希去重、有尝试次数上限、有明确终态，长期未运行的待办不按时间删除。
//
// 存储：data/plugin_pending.json（宿主数据目录，与 app_config.json 同级）。
// 选择 JSON 文件而非 app.db 新表：待办只由插件层读写、体量小（每插件每事件去重后 ≤1 条），
// 且避免插件层反向依赖 app.db 与 schema 迁移；持久化语义与数据库表等价。

// BackgroundTaskLevel 待办级别
type BackgroundTaskLevel string

const (
	// BackgroundLight 轻量、幂等、可随时补：任意 running 来源都可补做
	BackgroundLight BackgroundTaskLevel = "light"
	// BackgroundHeavy 重活、需限流：用户来源 + 受限的启动/更新恢复可补做
	BackgroundHeavy BackgroundTaskLevel = "heavy"
	// BackgroundFullRebuild 全量重建：仅用户来源可触发（用户启动即视为已覆盖）
	BackgroundFullRebuild BackgroundTaskLevel = "full_rebuild"
)

const (
	pendingMaxAttempts = 5
	pendingFileName    = "plugin_pending.json"
)

// PendingTask 待办任务（payload 只存最小参数，禁止大对象）
type PendingTask struct {
	ID          string              `json:"id"`
	PluginID    string              `json:"plugin_id"`
	Level       BackgroundTaskLevel `json:"level"`
	Event       string              `json:"event"`
	Params      json.RawMessage     `json:"params,omitempty"`
	ContentHash string              `json:"content_hash"`
	Attempts    int                 `json:"attempts"`
	Status      string              `json:"status"` // pending / done / abandoned / superseded
	CreatedAt   string              `json:"created_at"`
	UpdatedAt   string              `json:"updated_at"`
}

type pendingFile struct {
	Tasks []*PendingTask `json:"tasks"`
}

type pendingStore struct {
	path   string
	logger *utils.Logger
	mu     sync.Mutex
}

func newPendingStore(dataDir string, logger *utils.Logger) *pendingStore {
	return &pendingStore{path: filepath.Join(dataDir, pendingFileName), logger: logger}
}

func (s *pendingStore) loadLocked() []*PendingTask {
	data, err := os.ReadFile(s.path)
	if err != nil {
		return nil
	}
	var f pendingFile
	if err := json.Unmarshal(data, &f); err != nil {
		s.logger.Warnf("[Pending] Failed to parse %s: %v", s.path, err)
		return nil
	}
	return f.Tasks
}

func (s *pendingStore) saveLocked(tasks []*PendingTask) {
	// 只保留未终结的待办，终态仅用于去重窗口（重复触发不会立刻重建）
	kept := make([]*PendingTask, 0, len(tasks))
	for _, t := range tasks {
		if t.Status == "pending" || t.Status == "done" {
			kept = append(kept, t)
		}
	}
	data, err := json.MarshalIndent(pendingFile{Tasks: kept}, "", "  ")
	if err != nil {
		s.logger.Warnf("[Pending] Failed to marshal pending tasks: %v", err)
		return
	}
	if err := os.WriteFile(s.path, data, 0644); err != nil {
		s.logger.Warnf("[Pending] Failed to persist pending tasks: %v", err)
	}
}

// add 登记待办：按 plugin+event+内容哈希去重；已存在且未终结时不重复登记。
func (s *pendingStore) add(task *PendingTask) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tasks := s.loadLocked()
	for _, t := range tasks {
		if t.PluginID == task.PluginID && t.Event == task.Event && t.ContentHash == task.ContentHash &&
			(t.Status == "pending" || t.Status == "done") {
			return
		}
	}
	now := time.Now().Format(time.RFC3339)
	task.ID = task.ContentHash
	task.Status = "pending"
	task.CreatedAt = now
	task.UpdatedAt = now
	tasks = append(tasks, task)
	s.saveLocked(tasks)
	s.logger.Infof("[Pending] Recorded task %s/%s (level=%s) for plugin %s", task.Event, task.ContentHash, task.Level, task.PluginID)
}

// listPending 读取某插件的未完成待办。
func (s *pendingStore) listPending(pluginID string) []*PendingTask {
	s.mu.Lock()
	defer s.mu.Unlock()

	var out []*PendingTask
	for _, t := range s.loadLocked() {
		if t.PluginID == pluginID && t.Status == "pending" {
			out = append(out, t)
		}
	}
	return out
}

// finish 标记待办终态（done / abandoned / superseded）。
func (s *pendingStore) finish(id, status string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tasks := s.loadLocked()
	for _, t := range tasks {
		if t.ID == id {
			t.Status = status
			t.UpdatedAt = time.Now().Format(time.RFC3339)
		}
	}
	s.saveLocked(tasks)
}

// attempt 记录一次补做尝试；达到上限返回 true（调用方应标记 abandoned）。
func (s *pendingStore) attempt(id string) (exhausted bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tasks := s.loadLocked()
	for _, t := range tasks {
		if t.ID != id {
			continue
		}
		t.Attempts++
		t.UpdatedAt = time.Now().Format(time.RFC3339)
		s.saveLocked(tasks)
		return t.Attempts >= pendingMaxAttempts
	}
	return false
}

// contentHash 计算待办内容哈希（plugin + event + params）。
func contentHash(pluginID, event string, params []byte) string {
	sum := sha256.Sum256(append([]byte(pluginID+"|"+event+"|"), params...))
	return hex.EncodeToString(sum[:8])
}

// pendingStoreFor 懒初始化待办存储（数据目录 = pluginsDir 的父目录）。
func (m *Manager) pendingStoreFor() *pendingStore {
	m.pendingMu.Lock()
	defer m.pendingMu.Unlock()
	if m.pending == nil {
		dataDir := filepath.Dir(m.configManager.pluginsDir)
		m.pending = newPendingStore(dataDir, m.logger)
	}
	return m.pending
}

// recordPending 登记待办。
func (m *Manager) recordPending(pluginID string, level BackgroundTaskLevel, event string, params []byte) {
	if m.configManager == nil {
		return
	}
	m.pendingStoreFor().add(&PendingTask{
		PluginID:    pluginID,
		Level:       level,
		Event:       event,
		Params:      json.RawMessage(params),
		ContentHash: contentHash(pluginID, event, params),
	})
}

// dispatchPending 用户显式启动成功后补做待办：
//   - full_rebuild：用户启动已触发全量重建，标记 superseded；
//   - light / heavy：异步补做（heavy 延迟执行，避免与启动初始化抢资源）。
func (m *Manager) dispatchPending(pluginID string) {
	if m.configManager == nil {
		return
	}
	store := m.pendingStoreFor()
	tasks := store.listPending(pluginID)
	if len(tasks) == 0 {
		return
	}
	m.logger.Infof("[Pending] Dispatching %d pending task(s) for %s after user start", len(tasks), pluginID)
	for _, task := range tasks {
		switch task.Level {
		case BackgroundFullRebuild:
			store.finish(task.ID, "superseded")
		case BackgroundHeavy:
			go func(t *PendingTask) {
				time.Sleep(15 * time.Second)
				m.runPendingTask(t)
			}(task)
		default:
			go m.runPendingTask(task)
		}
	}
}

// runPendingTask 补做单个待办：成功/被拒（插件未运行）结束，达尝试上限转 abandoned。
func (m *Manager) runPendingTask(task *PendingTask) {
	store := m.pendingStoreFor()
	if exhausted := store.attempt(task.ID); exhausted {
		store.finish(task.ID, "abandoned")
		m.logger.Warnf("[Pending] Task %s/%s abandoned after %d attempts", task.Event, task.ContentHash, pendingMaxAttempts)
		return
	}
	result := m.TriggerHook(task.Event, task.Params)
	var resp struct {
		Code   int    `json:"code"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(result, &resp); err != nil || resp.Code != 0 {
		m.logger.Infof("[Pending] Task %s/%s not completed yet (code=%d), will retry on next user start", task.Event, task.ContentHash, resp.Code)
		return
	}
	store.finish(task.ID, "done")
	m.logger.Infof("[Pending] Task %s/%s completed", task.Event, task.ContentHash)
}

// RunBackgroundHook 后台任务统一入口（规范 §7.1，INV-3）：
// 后台任务禁止直接调用 TriggerHook，必须先经本入口判断插件是否在运行。
// 未运行 / 待配置 / 心跳失活时一律「跳过 + 记待办」，绝不由后台任务改变生命周期。
// 返回 (result, ran)：ran=false 表示已跳过并登记待办。
func (m *Manager) RunBackgroundHook(pluginID string, level BackgroundTaskLevel, event string, params []byte) ([]byte, bool) {
	pluginID = m.resolvePluginID(pluginID)

	entry, ok := m.registry.Get(pluginID)
	if !ok || entry.Plugin == nil || entry.State != StateRunning {
		m.recordPending(pluginID, level, event, params)
		m.logger.Infof("[Background] Skip %s for %s: plugin not running (state=%s), task recorded", event, pluginID, pluginStateName(entry))
		return nil, false
	}
	if !m.isPluginQuickAlive(pluginID) {
		m.recordPending(pluginID, level, event, params)
		m.logger.Infof("[Background] Skip %s for %s: heartbeat stale, task recorded", event, pluginID)
		return nil, false
	}
	return m.TriggerHook(event, params), true
}

func pluginStateName(entry *PluginEntry) string {
	if entry == nil {
		return "unloaded"
	}
	return entry.State.String()
}
