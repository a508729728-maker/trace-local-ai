package archassist

import "testing"

// TestCalculateScore 评分公式自检（方案 §4.1 核算表，开发时单测断言）
func TestCalculateScore(t *testing.T) {
	cases := []struct {
		name              string
		impact, cost, rsk float64
		wantScore         float64
		wantHighImpact    bool
	}{
		{"全满分=5.0 无二次反向", 5, 5, 5, 5.0, false},
		{"方案A 高影响动核心 2.8", 4, 3, 1, 2.8, true},
		{"方案B 低成本低风险 4.2", 3, 5, 5, 4.2, false},
		{"I=4 总分3.4 触发高影响提示", 4, 5, 1, 3.4, true},
		{"I=3 低分不触发高影响提示", 3, 1, 1, 1.8, false},
		{"I=4 总分恰3.5 不触发", 4, 5, 1.3333333333333333, 3.5, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			score, high := CalculateScore(c.impact, c.cost, c.rsk)
			if diff := score - c.wantScore; diff > 1e-9 || diff < -1e-9 {
				t.Fatalf("score = %v, want %v", score, c.wantScore)
			}
			if high != c.wantHighImpact {
				t.Fatalf("highImpact = %v, want %v", high, c.wantHighImpact)
			}
		})
	}
}

func TestEstimateTokens(t *testing.T) {
	if got := EstimateTokens(""); got != 0 {
		t.Fatalf("empty = %d, want 0", got)
	}
	if got := EstimateTokens("abc"); got != 1 { // 3 个 ASCII 字符 ≈ 1 token
		t.Fatalf("ascii = %d, want 1", got)
	}
	if got := EstimateTokens("中文"); got != 2 { // CJK 字符 ≈ 1 token/字
		t.Fatalf("cjk = %d, want 2", got)
	}
}

// TestBuildArchReferences CitedIDs（新编号序）→ Reference 列表组装与摘要兜底
func TestBuildArchReferences(t *testing.T) {
	excerpts := []DocExcerpt{
		{SourceID: "doc:docs/01-架构设计/a.md", Path: `X:\proj\docs\01-架构设计\a.md`, Title: "", Content: "# A 文档\n\n正文第一段。", Score: 0.9},
		{SourceID: "doc:docs/01-架构设计/b.md", Path: `X:\proj\docs\01-架构设计\b.md`, Title: "B 标题", Content: "正文", Score: 0.8},
		{SourceID: "repo:CHANGELOG.md", Title: "C 标题", Content: "正文", Score: 0.7}, // Path 缺失 → 回退 SourceID
	}
	refs := BuildArchReferences(excerpts, []string{excerpts[1].SourceID, excerpts[0].SourceID, excerpts[2].SourceID})
	if len(refs) != 3 {
		t.Fatalf("refs = %v", refs)
	}
	// 下标 i 对应新编号 [i+1]：b（Title 摘要）、a（首行兜底且跳过标题行）、c（Path 缺失回退 SourceID）
	if refs[0].Index != 1 || refs[0].SourceFile != excerpts[1].Path || refs[0].Content != "B 标题" {
		t.Fatalf("refs[0] = %+v", refs[0])
	}
	if refs[1].Index != 2 || refs[1].SourceFile != excerpts[0].Path || refs[1].Content != "# A 文档" {
		t.Fatalf("refs[1] = %+v", refs[1])
	}
	if refs[2].Index != 3 || refs[2].SourceFile != excerpts[2].SourceID || refs[2].Content != "C 标题" {
		t.Fatalf("refs[2] = %+v", refs[2])
	}
	if BuildArchReferences(excerpts, nil) != nil {
		t.Fatalf("empty citedIDs must return nil")
	}
}
