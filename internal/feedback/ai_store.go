package feedback

// ai_store.go —— AI 回答反馈（👍/👎）的本地聚合计数（RLHF 原始信号存储）。
//
// 与搜索反馈 Store 同一隐私口径：
//   - 只存赞/踩聚合计数，不存查询与回答原文，避免隐私与体积问题；
//   - 纯本地 JSON 落盘（data/ai_feedback.json），零网络、零大模型；
//   - 仅产出 RLHF 原始信号，后续如何用于回答质量调优由上层决定。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// AICounters AI 回答反馈聚合计数。
type AICounters struct {
	Likes    int64 `json:"likes"`
	Dislikes int64 `json:"dislikes"`
}

// AIStore AI 回答反馈存储（并发安全；path 为空时退化为纯内存，便于测试）。
type AIStore struct {
	mu     sync.Mutex
	path   string
	counts AICounters
	loaded bool
}

// NewAIStore 创建存储；path 为空表示不落盘。
func NewAIStore(path string) *AIStore {
	return &AIStore{path: path}
}

// Record 记录一次 AI 回答反馈；非法动作返回 false 且不落盘。
func (s *AIStore) Record(action string) bool {
	if s == nil {
		return false
	}
	switch action {
	case ActionLike:
	case ActionDislike:
	default:
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()

	if action == ActionLike {
		s.counts.Likes++
	} else {
		s.counts.Dislikes++
	}
	s.saveLocked()
	return true
}

// Snapshot 返回当前聚合计数副本。
func (s *AIStore) Snapshot() AICounters {
	if s == nil {
		return AICounters{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	return s.counts
}

// loadLocked 惰性加载（调用方必须已持 s.mu）。
func (s *AIStore) loadLocked() {
	if s.loaded || s.path == "" {
		s.loaded = true
		return
	}
	s.loaded = true
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return // 首次使用/文件不存在：从零计数开始
	}
	_ = json.Unmarshal(raw, &s.counts)
}

// saveLocked 落盘（调用方必须已持 s.mu）。目录不存在时自动创建；
// 落盘失败静默忽略——反馈是锦上添花信号，不值得为它阻塞主流程。
func (s *AIStore) saveLocked() {
	if s.path == "" {
		return
	}
	raw, err := json.Marshal(s.counts)
	if err != nil {
		return
	}
	if dir := filepath.Dir(s.path); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
	}
	_ = os.WriteFile(s.path, raw, 0o644)
}
