package service

import (
	"strings"
	"testing"
)

// TestClassifyQueryIntent 验证规则版意图分类。
func TestClassifyQueryIntent(t *testing.T) {
	tests := []struct {
		name  string
		query string
		want  intentKind
	}{
		{"通用架构问法", "怎么设计架构", intentAmbiguous},
		{"项目信号优先于通用问法", "我们这个项目的架构怎么优化", intentProject},
		{"本项目信号", "本项目 RAG 链路怎么优化", intentProject},
		{"通用问题", "怎么学英语", intentGeneral},
		{"短词歧义", "架构", intentAmbiguous},
		{"粘贴的长文本按待检索处理", strings.Repeat("一名从荒野成长的少年，在风沙里学会了辨认方向。", 5), intentMaterial},
		{"空查询", "  ", intentUnknown},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := classifyQueryIntent(tt.query).Kind; got != tt.want {
				t.Errorf("classifyQueryIntent(%q).Kind = %q, want %q", tt.query, got, tt.want)
			}
		})
	}
}

// TestIntentPromptHint 验证意图提示注入内容。
func TestIntentPromptHint(t *testing.T) {
	tests := []struct {
		kind intentKind
		want string
	}{
		{intentGeneral, "先用 search_files"},
		{intentProject, "search_files"},
		{intentMaterial, "不是创作请求"},
		{intentAmbiguous, "两种理解"},
		{intentUnknown, ""},
	}

	for _, tt := range tests {
		hint := intentPromptHint(queryIntent{Kind: tt.kind})
		if tt.want == "" {
			if hint != "" {
				t.Errorf("intentPromptHint(%q) = %q, want empty", tt.kind, hint)
			}
			continue
		}
		if !strings.Contains(hint, tt.want) {
			t.Errorf("intentPromptHint(%q) missing %q, got %q", tt.kind, tt.want, hint)
		}
	}
}

// TestRetrievalQuery 验证短查询改写只影响检索入参。
func TestRetrievalQuery(t *testing.T) {
	tests := []struct {
		query string
		want  string
	}{
		{"怎么设计架构", "设计架构"},
		{"RAG 是什么", "RAG"},
		{"我们这个项目的架构怎么优化", "我们这个项目的架构怎么优化"},
		{"", ""},
	}

	for _, tt := range tests {
		if got := retrievalQuery(tt.query); got != tt.want {
			t.Errorf("retrievalQuery(%q) = %q, want %q", tt.query, got, tt.want)
		}
	}
}
