package feedback

import (
	"path/filepath"
	"testing"
)

// TestAIStore_RecordAndPersist 记录赞/踩后聚合计数正确，且重启（重开存储）后计数可恢复。
func TestAIStore_RecordAndPersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ai_feedback.json")
	s := NewAIStore(path)

	if !s.Record(ActionLike) {
		t.Fatal("like 应记录成功")
	}
	s.Record(ActionLike)
	if !s.Record(ActionDislike) {
		t.Fatal("dislike 应记录成功")
	}
	if s.Record("meh") {
		t.Fatal("非法动作应被拒绝")
	}

	got := s.Snapshot()
	if got.Likes != 2 || got.Dislikes != 1 {
		t.Fatalf("聚合计数不符: %+v（期望 likes=2 dislikes=1）", got)
	}

	// 模拟进程重启：重新加载落盘数据
	reloaded := NewAIStore(path).Snapshot()
	if reloaded.Likes != 2 || reloaded.Dislikes != 1 {
		t.Fatalf("重启后计数未恢复: %+v", reloaded)
	}
}

// TestAIStore_MemoryOnly path 为空时退化为纯内存模式，不落盘也不报错。
func TestAIStore_MemoryOnly(t *testing.T) {
	s := NewAIStore("")
	s.Record(ActionLike)
	if got := s.Snapshot(); got.Likes != 1 {
		t.Fatalf("内存模式计数不符: %+v", got)
	}
}
