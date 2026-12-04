package service

import (
	"reflect"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/feedback"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// TestRecordSearchFeedback 反馈入口：合法输入落聚合计数，非法模态/动作报错且不落库。
func TestRecordSearchFeedback(t *testing.T) {
	svc := &SearchService{feedbackStore: feedback.NewStore("")}

	if err := svc.RecordSearchFeedback(model.SearchFeedbackRequest{
		Query:    "电池均衡仪怎么校准",
		Modality: "semantic",
		Action:   "like",
	}); err != nil {
		t.Fatalf("valid feedback: %v", err)
	}

	snap := svc.feedbackStore.Snapshot()
	if len(snap) != 1 || snap["long|semantic"].Likes != 1 {
		t.Fatalf("snapshot = %+v", snap)
	}

	if err := svc.RecordSearchFeedback(model.SearchFeedbackRequest{
		Query:    "电池均衡仪怎么校准",
		Modality: "semantic",
		Action:   "oops",
	}); err == nil {
		t.Fatal("invalid action should fail")
	}
	if err := svc.RecordSearchFeedback(model.SearchFeedbackRequest{
		Query:    "电池均衡仪怎么校准",
		Modality: "unknown",
		Action:   "like",
	}); err == nil {
		t.Fatal("invalid modality should fail")
	}
	if len(svc.feedbackStore.Snapshot()) != 1 {
		t.Fatal("invalid feedback must not be recorded")
	}

	// 空 query 归入 short 分组，仍然有效（点击/点赞不依赖查询内容）
	if err := svc.RecordSearchFeedback(model.SearchFeedbackRequest{Modality: "keyword", Action: "click"}); err != nil {
		t.Fatalf("empty query feedback: %v", err)
	}
	if snap := svc.feedbackStore.Snapshot(); snap["short|keyword"].Clicks != 1 {
		t.Fatalf("short group snapshot = %+v", snap)
	}
}

// TestRecordSearchEvent 隐式事件入口：合法落库、非法拒绝、开关关闭后丢弃。
func TestRecordSearchEvent(t *testing.T) {
	key := "0123456789abcdef0123456789abcdef"
	svc := &SearchService{
		feedbackStore: feedback.NewStore(""),
		config:        &ConfigService{data: model.NewDefaultAppConfig()},
	}

	// 两次复制信号 → 样本达 2，按 +3% 上限生效
	for i := 0; i < 2; i++ {
		if err := svc.RecordSearchEvent(model.SearchEventRequest{
			Query: "架构设计", Action: feedback.EventCopy, FileKey: key, Rank: 1,
		}); err != nil {
			t.Fatalf("valid event: %v", err)
		}
	}
	if got := svc.feedbackStore.ResultBias("long", "架构设计", key); got <= 1.0 {
		t.Fatalf("copy events should raise bias, got %v", got)
	}

	// 非法动作 / 非法文件摘要直接报错，不落库
	if err := svc.RecordSearchEvent(model.SearchEventRequest{Query: "q", Action: "oops", FileKey: key, Rank: 1}); err == nil {
		t.Fatal("invalid action should fail")
	}
	if err := svc.RecordSearchEvent(model.SearchEventRequest{Query: "q", Action: feedback.EventClick, FileKey: "short", Rank: 1}); err == nil {
		t.Fatal("invalid file key should fail")
	}

	// 总开关关闭：事件丢弃，画像不再增长
	disabled := model.ResultBiasConfig{Enabled: false, QuickCloseMs: model.DefaultQuickCloseMs}
	svc.config.data.SearchResultBias = &disabled
	if err := svc.RecordSearchEvent(model.SearchEventRequest{
		Query: "架构设计", Action: feedback.EventCopy, FileKey: key, Rank: 1,
	}); err != nil {
		t.Fatalf("disabled event should be silently dropped: %v", err)
	}
	if p := svc.feedbackStore.SnapshotFiles()["long"][key]; p.Samples != 2 {
		t.Fatalf("disabled switch must not record, got %+v", p)
	}
}

// TestAttachResultMeta 结果增强字段：FileKey 稳定摘要 + 缺失通道归因兜底为关键词。
func TestAttachResultMeta(t *testing.T) {
	files := []model.FileInfo{
		{Path: `D:\Docs\Plan.MD`},
		{Path: `d:\docs\plan.md`, Sources: []string{model.SourceChannelSemantic}, SourceRanks: map[string]int{model.SourceChannelSemantic: 1}},
	}
	attachResultMeta(files, 10)

	// 同一文件的大小写/斜杠差异必须归一到相同 FileKey（画像键稳定性前提）
	if files[0].FileKey == "" || files[0].FileKey != files[1].FileKey {
		t.Fatalf("FileKey 未归一: %q vs %q", files[0].FileKey, files[1].FileKey)
	}
	if !reflect.DeepEqual(files[0].Sources, []string{model.SourceChannelKeyword}) {
		t.Fatalf("缺省通道应兜底为关键词: %v", files[0].Sources)
	}
	if files[0].SourceRanks[model.SourceChannelKeyword] != 11 {
		t.Fatalf("关键词名次应为 offset+i+1=11, got %v", files[0].SourceRanks)
	}
	// 已有通道归因不得被覆盖
	if !reflect.DeepEqual(files[1].Sources, []string{model.SourceChannelSemantic}) {
		t.Fatalf("已有归因被覆盖: %v", files[1].Sources)
	}
}
