package service

import (
	"testing"

	execsearch "github.com/a508729728-maker/trace-local-ai/internal/execution/search"
)

// TestSearchService_ClassifyIntent_NilFallback 零值实例兜底：
// intentRouter 未初始化（旧测试构造路径）时必须回落 Unknown + 不跳语义，
// 保证 Search 主链路行为与意图路由接入前完全一致（失败回落铁律）。
func TestSearchService_ClassifyIntent_NilFallback(t *testing.T) {
	s := &SearchService{} // 零值：intentRouter == nil
	cases := []string{"https://baidu.com", `D:\报告\a.docx`, "周报", ""}
	for _, q := range cases {
		got := s.classifyIntent(q)
		if got.Intent != execsearch.IntentUnknown || got.SkipSemantic {
			t.Fatalf("nil router classify(%q)=%+v, want {Unknown SkipSemantic:false}", q, got)
		}
	}
}

// TestSearchService_ClassifyIntent_Wired 正常接线：构造期初始化的路由器在
// service 包装层返回与引擎一致的判定（编排门 skipSemantic 合成的依据）。
func TestSearchService_ClassifyIntent_Wired(t *testing.T) {
	s := &SearchService{intentRouter: execsearch.NewIntentRouter()}

	url := s.classifyIntent("https://www.baidu.com")
	if url.Intent != execsearch.IntentURL || !url.SkipSemantic {
		t.Fatalf("url classify=%+v, want URL+SkipSemantic", url)
	}

	path := s.classifyIntent(`D:\工作\周报.docx`)
	if path.Intent != execsearch.IntentPath || !path.SkipSemantic {
		t.Fatalf("path classify=%+v, want Path+SkipSemantic", path)
	}

	// 动作动词 / 普通关键词 / 自然语言 → 不跳语义（回落两路融合，现状默认）
	for _, q := range []string{"打开微信", "帮我找上周周报", "怎么写季度总结"} {
		got := s.classifyIntent(q)
		if got.SkipSemantic {
			t.Fatalf("classify(%q)=%+v, must not skip semantic (fallback to fusion)", q, got)
		}
	}
}
