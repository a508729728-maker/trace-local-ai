package archassist

import "testing"

// TestIsArchQuery 验证架构辅助模式需同时命中架构关键词与项目信号。
func TestIsArchQuery(t *testing.T) {
	tests := []struct {
		name  string
		query string
		want  bool
	}{
		{"通用架构问法不进入", "怎么设计架构", false},
		{"项目信号 + 架构关键词", "我们这个项目的架构怎么优化", true},
		{"本项目 + 插件关键词", "本项目插件怎么设计", true},
		{"仅宽泛技术词", "性能优化", false},
		{"空查询", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsArchQuery(tt.query); got != tt.want {
				t.Errorf("IsArchQuery(%q) = %v, want %v", tt.query, got, tt.want)
			}
		})
	}
}

// TestHasProjectSignal 验证项目信号识别。
func TestHasProjectSignal(t *testing.T) {
	if !HasProjectSignal("我们这个项目怎么演进") {
		t.Error("expected project signal for 我们这个项目")
	}
	if HasProjectSignal("怎么设计架构") {
		t.Error("unexpected project signal for 怎么设计架构")
	}
}

// TestIsArchKeyword 验证架构关键词识别与项目信号解耦。
func TestIsArchKeyword(t *testing.T) {
	if !IsArchKeyword("怎么设计架构") {
		t.Error("expected arch keyword for 怎么设计架构")
	}
	if IsArchKeyword("怎么学英语") {
		t.Error("unexpected arch keyword for 怎么学英语")
	}
}
