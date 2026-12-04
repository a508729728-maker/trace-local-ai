package service

import "testing"

// TestKeepRelevantHit 验证规则相关性门的分数与关键词双条件。
func TestKeepRelevantHit(t *testing.T) {
	tests := []struct {
		name     string
		score    float64
		filePath string
		docTitle string
		query    string
		want     bool
	}{
		{"高分直接保留", 0.82, "D:/docs/任意文件.md", "", "怎么设计架构", true},
		{"地板分以下丢弃", 0.25, "D:/docs/架构设计.md", "", "怎么设计架构", false},
		{"地板分附近且路径含关键词", 0.35, "D:/docs/架构设计_v3.md", "", "怎么设计架构", true},
		{"地板分附近但路径无关", 0.35, "D:/docs/财务报表.xlsx", "", "怎么设计架构", false},
		{"英文关键词命中文件名", 0.35, "D:/docs/RAG_pipeline.md", "", "RAG pipeline", true},
		{"展示标题含关键词", 0.35, "runtime_cache/notes-1.txt", "架构复盘", "架构", true},
		{"路径与标题为空时保留", 0.35, "", "", "任意查询", true},
		{"空查询且低分丢弃", 0.35, "D:/docs/a.md", "", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := keepRelevantHit(tt.score, tt.filePath, tt.docTitle, tt.query)
			if got != tt.want {
				t.Errorf("keepRelevantHit(%.2f, %q, %q, %q) = %v, want %v",
					tt.score, tt.filePath, tt.docTitle, tt.query, got, tt.want)
			}
		})
	}
}

// TestBelowRelevanceGate 检索侧相关性熔断阈值边界。
// Top1 低于阈值判定「本地未命中」；topScore<=0（纯关键词路径/语义不可用）不做余弦熔断，
// 避免把文件名精确命中误杀；threshold<=0 回落默认 0.6。
func TestBelowRelevanceGate(t *testing.T) {
	tests := []struct {
		name      string
		topScore  float64
		threshold float64
		want      bool
	}{
		{"无语义分不熔断", 0, 0.45, false},
		{"低于阈值熔断", 0.44, 0.45, true},
		{"恰好等于阈值放行", 0.45, 0.45, false},
		{"明显高于阈值放行", 0.60, 0.45, false},
		{"阈值为0时回落默认并熔断", 0.59, 0, true},
		{"阈值为0时回落默认并放行", 0.61, 0, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := belowRelevanceGate(tt.topScore, tt.threshold); got != tt.want {
				t.Errorf("belowRelevanceGate(%.2f, %.2f) = %v, want %v",
					tt.topScore, tt.threshold, got, tt.want)
			}
		})
	}
}

// TestRelevanceKeywords 验证中文 2-gram 与英文分词。
func TestRelevanceKeywords(t *testing.T) {
	keywords := relevanceKeywords("怎么设计架构")
	wantSet := map[string]bool{"怎么": true, "设计": true, "架构": true}
	found := make(map[string]bool, len(keywords))
	for _, kw := range keywords {
		found[kw] = true
	}
	for want := range wantSet {
		if !found[want] {
			t.Errorf("relevanceKeywords(%q) missing %q, got %v", "怎么设计架构", want, keywords)
		}
	}
	for _, kw := range keywords {
		if len([]rune(kw)) < minRelevanceKeywordRunes {
			t.Errorf("keyword %q shorter than %d runes", kw, minRelevanceKeywordRunes)
		}
	}
}
