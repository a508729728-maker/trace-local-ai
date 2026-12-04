package feedback

import (
	"os"
	"path/filepath"
	"testing"
)

// TestStoreNeutralWithoutSamples 无样本/样本不足时倍率必须为 1（不影响既有检索行为）。
func TestStoreNeutralWithoutSamples(t *testing.T) {
	s := NewStore("")
	if got := s.ModalityBias("long"); got != 1.0 {
		t.Fatalf("empty bias = %v, want 1", got)
	}

	// 语义 3 赞 vs 关键词 5 踩，总点赞+点踩 = 8 才够样本；这里只有 3 条，仍应中性
	s.Record("long", "semantic", ActionLike)
	s.Record("long", "semantic", ActionLike)
	s.Record("long", "keyword", ActionDislike)
	if got := s.ModalityBias("long"); got != 1.0 {
		t.Fatalf("insufficient samples bias = %v, want 1", got)
	}
}

// TestStoreBiasFollowsFeedback 语义被持续点赞、关键词被持续点踩时，语义权重上调；
// 反之下调；倍率上限 ±15%。
func TestStoreBiasFollowsFeedback(t *testing.T) {
	s := NewStore("")
	for i := 0; i < 5; i++ {
		s.Record("long", "semantic", ActionLike)
		s.Record("long", "keyword", ActionDislike)
	}
	if got := s.ModalityBias("long"); got != maxBias {
		t.Fatalf("semantic-preferred bias = %v, want %v", got, maxBias)
	}

	s2 := NewStore("")
	for i := 0; i < 5; i++ {
		s2.Record("long", "semantic", ActionDislike)
		s2.Record("long", "keyword", ActionLike)
	}
	if got := s2.ModalityBias("long"); got != minBias {
		t.Fatalf("keyword-preferred bias = %v, want %v", got, minBias)
	}

	// 其它查询类型不受 long 的反馈影响
	if got := s2.ModalityBias("short"); got != 1.0 {
		t.Fatalf("unrelated kind bias = %v, want 1", got)
	}
}

// TestStorePersistsAcrossInstances 反馈必须落盘并在新实例中恢复。
func TestStorePersistsAcrossInstances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "search_feedback.json")
	s := NewStore(path)
	s.Record("long", "semantic", ActionLike)
	s.Record("long", "keyword", ActionClick)

	reloaded := NewStore(path)
	snap := reloaded.Snapshot()
	if snap["long|semantic"].Likes != 1 || snap["long|keyword"].Clicks != 1 {
		t.Fatalf("persisted snapshot = %+v", snap)
	}
}

// TestModalityFeedbackDoesNotAffectResultBias AI 赞踩只影响通道级调权，不影响文件级重排。
func TestModalityFeedbackDoesNotAffectResultBias(t *testing.T) {
	s := NewStore("")
	for i := 0; i < 10; i++ {
		s.Record("long", "semantic", ActionLike)
		s.Record("long", "keyword", ActionDislike)
	}
	if got := s.ResultBias("long", "架构设计", "k1"); got != 1.0 {
		t.Fatalf("like/dislike must not affect ResultBias, got %v", got)
	}
	if files := s.SnapshotFiles(); len(files) != 0 {
		t.Fatalf("like/dislike must not create file profiles: %+v", files)
	}
}

// TestStoreIgnoresInvalidInput 非法动作/空模态直接忽略，不产生脏计数。
func TestStoreIgnoresInvalidInput(t *testing.T) {
	s := NewStore("")
	s.Record("long", "semantic", "hack")
	s.Record("long", "", ActionLike)
	s.Record("", "semantic", ActionLike)
	if snap := s.Snapshot(); len(snap) != 0 {
		t.Fatalf("invalid input created counters: %+v", snap)
	}
}

// approxEqual 浮点比较（画像累加存在除法，避免直接 ==）。
func approxEqual(a, b float64) bool {
	d := a - b
	return d < 1e-9 && d > -1e-9
}

// TestResultBias_NeutralWithoutSamples 无事件或样本 <2 时不调权。
func TestResultBias_NeutralWithoutSamples(t *testing.T) {
	s := NewStore("")
	if got := s.ResultBias("long", "架构设计", "k1"); got != 1.0 {
		t.Fatalf("no events bias = %v, want 1", got)
	}
	s.RecordEvent(Event{QueryKind: "long", Query: "架构设计", Action: EventClick, FileKey: "k1", Rank: 1})
	if got := s.ResultBias("long", "架构设计", "k1"); got != 1.0 {
		t.Fatalf("single sample bias = %v, want 1", got)
	}
}

// TestResultBias_ClampedToThreePercent 正/负信号都不得突破 ±3%，且方向正确。
func TestResultBias_ClampedToThreePercent(t *testing.T) {
	s := NewStore("")
	for i := 0; i < 3; i++ {
		s.RecordEvent(Event{QueryKind: "long", Query: "架构设计", Action: EventCopy, FileKey: "pos", Rank: 1})
		s.RecordEvent(Event{QueryKind: "long", Query: "架构设计", Action: EventQuickClose, FileKey: "neg", Rank: 1})
	}
	if got := s.ResultBias("long", "架构设计", "pos"); !approxEqual(got, 1+ResultBiasMaxDelta) {
		t.Fatalf("positive bias = %v, want %v", got, 1+ResultBiasMaxDelta)
	}
	if got := s.ResultBias("long", "架构设计", "neg"); !approxEqual(got, 1-ResultBiasMaxDelta) {
		t.Fatalf("negative bias = %v, want %v", got, 1-ResultBiasMaxDelta)
	}
	// 其他文件/查询/分组不受影响
	if got := s.ResultBias("long", "架构设计", "other"); got != 1.0 {
		t.Fatalf("unrelated file bias = %v, want 1", got)
	}
	if got := s.ResultBias("short", "架构设计", "pos"); got != 1.0 {
		t.Fatalf("unrelated kind bias = %v, want 1", got)
	}
}

// TestResultBias_OpenCollectedButNotConsumed open 只累计 Opens，不参与重排（heat 独占）。
func TestResultBias_OpenCollectedButNotConsumed(t *testing.T) {
	s := NewStore("")
	for i := 0; i < 5; i++ {
		s.RecordEvent(Event{QueryKind: "long", Query: "架构设计", Action: EventOpen, FileKey: "k1", Rank: 1})
	}
	if got := s.ResultBias("long", "架构设计", "k1"); got != 1.0 {
		t.Fatalf("open must not change bias, got %v", got)
	}
	if p := s.SnapshotFiles()["long"]["k1"]; p.Opens != 5 || p.Samples != 0 {
		t.Fatalf("open profile = %+v, want opens=5 samples=0", p)
	}
}

// TestResultBias_IgnoresRankBeyondFront 名次超过前 10 位（或缺失）的事件不进入画像。
func TestResultBias_IgnoresRankBeyondFront(t *testing.T) {
	s := NewStore("")
	for i := 0; i < 3; i++ {
		s.RecordEvent(Event{QueryKind: "long", Query: "q", Action: EventCopy, FileKey: "k1", Rank: 11})
		s.RecordEvent(Event{QueryKind: "long", Query: "q", Action: EventCopy, FileKey: "k2", Rank: 0})
	}
	if files := s.SnapshotFiles(); len(files) != 0 {
		t.Fatalf("out-of-window events must be ignored: %+v", files)
	}
}

// TestRewritePenalizesPreviousQuery 改写查询对上一轮已曝光结果施加会话内负分。
func TestRewritePenalizesPreviousQuery(t *testing.T) {
	s := NewStore("")
	s.RecordEvent(Event{QueryKind: "long", Query: "架构设计", Action: EventExposure, FileKey: "k1", Rank: 1})
	s.RecordEvent(Event{QueryKind: "long", Action: EventRewrite, Query: "架构设计模式", PrevQuery: "架构设计"})

	if got := s.ResultBias("long", "架构设计", "k1"); !approxEqual(got, 1-ResultBiasMaxDelta) {
		t.Fatalf("rewrite penalty bias = %v, want %v", got, 1-ResultBiasMaxDelta)
	}
	// 新查询（本轮）不受影响：负分只作用于上一轮查询在本会话内的后续展示
	if got := s.ResultBias("long", "架构设计模式", "k1"); got != 1.0 {
		t.Fatalf("rewritten query must not be penalized, got %v", got)
	}
}

// TestSessionNegativeNotPersisted 负信号只在会话内存生效，不写长期画像。
func TestSessionNegativeNotPersisted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "search_feedback.json")
	s := NewStore(path)
	s.RecordEvent(Event{QueryKind: "long", Query: "q", Action: EventQuickClose, FileKey: "k1", Rank: 1})
	s.RecordEvent(Event{QueryKind: "long", Query: "q2", Action: EventExposure, FileKey: "k1", Rank: 1})
	s.RecordEvent(Event{QueryKind: "long", Query: "q3", Action: EventRewrite, PrevQuery: "q2"})

	reloaded := NewStore(path)
	if got := reloaded.ResultBias("long", "q", "k1"); got != 1.0 {
		t.Fatalf("session negative must not persist, got %v", got)
	}
	if got := reloaded.ResultBias("long", "q2", "k1"); got != 1.0 {
		t.Fatalf("session rewrite penalty must not persist, got %v", got)
	}
}

// TestStorePersistsFileProfiles 长期画像（含版本号）落盘并在新实例恢复。
func TestStorePersistsFileProfiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "search_feedback.json")
	s := NewStore(path)
	s.RecordEvent(Event{QueryKind: "long", Query: "q", Action: EventCopy, FileKey: "k1", Rank: 1})
	s.RecordEvent(Event{QueryKind: "long", Query: "q", Action: EventCopy, FileKey: "k1", Rank: 1})

	reloaded := NewStore(path)
	if got := reloaded.ResultBias("long", "q", "k1"); !approxEqual(got, 1+ResultBiasMaxDelta) {
		t.Fatalf("persisted bias = %v, want %v", got, 1+ResultBiasMaxDelta)
	}
	if p := reloaded.SnapshotFiles()["long"]["k1"]; p.Samples != 2 {
		t.Fatalf("persisted profile = %+v, want samples=2", p)
	}
}

// TestStoreReadsLegacyFlatFormat 旧版扁平 counters JSON 必须可读（升级不丢历史反馈）。
func TestStoreReadsLegacyFlatFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "search_feedback.json")
	legacy := `{"long|semantic":{"clicks":2,"likes":3,"dislikes":1}}`
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatalf("write legacy: %v", err)
	}
	s := NewStore(path)
	snap := s.Snapshot()
	if snap["long|semantic"].Clicks != 2 || snap["long|semantic"].Likes != 3 {
		t.Fatalf("legacy snapshot = %+v", snap)
	}
}
