package service

import (
	"context"
	"testing"
	"time"
)

// ===== 阶梯四：晨报 + 关联推荐单测 =====

func TestBriefingGetNilLedgerReturnsEmptyShell(t *testing.T) {
	var s *BriefingService
	b := s.Get()
	if b == nil {
		t.Fatal("nil 服务应返回空壳而不是 nil")
	}
	if b.Dirs == nil || b.Exts == nil {
		t.Errorf("分组切片应初始化为空数组（避免前端 null 判定）：%+v", b)
	}
	if b.HasData {
		t.Error("无台账时 HasData 应为 false")
	}
}

func TestBriefingGetTodayAggregation(t *testing.T) {
	l := NewFileActivityLedger("", nil)
	l.Record("created", `D:\工作\项目A\a.go`)
	l.Record("modified", `D:\工作\项目A\b.go`)
	l.Record("deleted", `D:\工作\项目B\c.txt`)

	s := NewBriefingService(l, nil, nil, nil)
	b := s.Get()

	if b.Date != time.Now().Format(activityDateLayout) {
		t.Errorf("Date 应为今天：%s", b.Date)
	}
	if b.TodayCreated != 1 || b.TodayModified != 1 || b.TodayDeleted != 1 {
		t.Fatalf("今日计数不符：%+v", b)
	}
	if !b.HasData {
		t.Error("有活动记录时 HasData 应为 true")
	}
	if len(b.Dirs) == 0 || len(b.Exts) == 0 {
		t.Fatalf("主体应使用今日分布：%+v", b)
	}
	if b.Dirs[0].Label != `D:\工作\项目A` || b.Dirs[0].Count != 2 {
		t.Errorf("目录分布首位应为 D:\\工作\\项目A=2：%+v", b.Dirs)
	}
	// 未注入监控状态提供者时按「未知」处理（不假设运行中）
	if b.Monitoring {
		t.Error("未注入 provider 时 Monitoring 应保持 false")
	}
}

func TestBriefingGetFallsBackToYesterdayWhenTodayEmpty(t *testing.T) {
	now := time.Now()
	l := NewFileActivityLedger("", nil)

	// 昨日活动（用注入时钟把事件落到昨天）
	l.now = func() time.Time { return now.AddDate(0, 0, -1) }
	l.Record("created", `D:\旧项目\x.go`)
	l.Record("modified", `D:\旧项目\y.go`)

	s := NewBriefingService(l, nil, nil, nil)
	b := s.Get()

	if b.TodayCreated != 0 || b.TodayModified != 0 {
		t.Fatalf("今日应无活动：%+v", b)
	}
	if b.YesterCreated != 1 || b.YesterModified != 1 {
		t.Fatalf("昨日计数不符：%+v", b)
	}
	if len(b.Dirs) == 0 || b.Dirs[0].Label != `D:\旧项目` {
		t.Errorf("今日无活动时主体分布应回落昨日：%+v", b.Dirs)
	}
	if !b.HasData {
		t.Error("仅有昨日记录时 HasData 也应为 true")
	}
}

func TestBriefingMonitoringProvider(t *testing.T) {
	l := NewFileActivityLedger("", nil)
	s := NewBriefingService(l, nil, nil, nil)
	s.SetMonitoringProvider(func() bool { return true })

	if !s.Get().Monitoring {
		t.Error("注入 provider 返回 true 时 Monitoring 应为 true")
	}
}

func TestBriefingRelatedDegradesGracefully(t *testing.T) {
	// FTS / 仓储缺失（未就绪）→ 返回 nil，绝不报错、绝不影响搜索
	s := NewBriefingService(NewFileActivityLedger("", nil), nil, nil, nil)
	if got := s.Related(context.Background(), "周报", nil, 5); got != nil {
		t.Errorf("依赖缺失时应返回 nil，实际 %+v", got)
	}

	// 空关键词 → 不检索
	empty := &BriefingService{}
	if got := empty.Related(context.Background(), "   ", nil, 5); got != nil {
		t.Errorf("空关键词应返回 nil，实际 %+v", got)
	}
}

func TestBriefingPositionWeight(t *testing.T) {
	cases := []struct {
		rank, total int
		want        float64
	}{
		{0, 1, 1.0},
		{0, 10, 1.0},
		{9, 10, 0.55},
		{5, 10, 0.75},
		{10, 10, 0.5}, // 回表顺序未知时的兜底（rank==total）
	}
	for _, c := range cases {
		if got := briefingPositionWeight(c.rank, c.total); got != c.want {
			t.Errorf("briefingPositionWeight(%d,%d)=%v，期望 %v", c.rank, c.total, got, c.want)
		}
	}
}

func TestBriefingFreshness(t *testing.T) {
	const day = int64(86400000)
	now := int64(1_700_000_000_000)

	cases := []struct {
		modified int64
		weight   float64
		reason   string
	}{
		{now - day, 1.3, "recent7"},     // 1 天前
		{now - 10*day, 1.1, "recent30"}, // 10 天前
		{now - 100*day, 1.0, "normal"},  // 100 天前
		{now + day, 1.3, "recent7"},     // 未来时间（时钟漂移）按最新计
	}
	for _, c := range cases {
		w, r := briefingFreshness(c.modified, now)
		if w != c.weight || r != c.reason {
			t.Errorf("briefingFreshness(modified=%d) = (%v,%s)，期望 (%v,%s)", c.modified, w, r, c.weight, c.reason)
		}
	}
}

func TestToBriefingGroups(t *testing.T) {
	got := toBriefingGroups([]groupCount{{Key: ".go", Count: 2}, {Key: ".md", Count: 1}})
	if len(got) != 2 || got[0].Label != ".go" || got[0].Count != 2 {
		t.Fatalf("转换不符：%+v", got)
	}
	if out := toBriefingGroups(nil); out == nil || len(out) != 0 {
		t.Errorf("空输入应返回空数组：%+v", out)
	}
}
