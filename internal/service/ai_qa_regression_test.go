package service

import (
	"context"
	"strings"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/service/archassist"
)

// ai_qa_regression_test.go 四类查询回归集（P3）。
//
// 每次调整提示词、意图门或相关性门后必须全绿，防止「改一处坏一处」：
//   - 通用问题：不该被灌项目资料；
//   - 项目问题：必须保留本地检索路径；
//   - 歧义问题：应先澄清或双答；
//   - 无命中：正常通用作答，不叙述检索失败。

// legacyPromptRules 旧提示词中的叙述型规则，任何一类查询都不应再出现。
var legacyPromptRules = []string{
	"回答的第一句必须明确写",
	"主动告知文件选用",
	"已自动选用以下文件",
	"文件路径必须完整保留",
}

// TestQARegression_PromptByIntent 验证三类意图的提示词分支。
func TestQARegression_PromptByIntent(t *testing.T) {
	s := &AIService{}

	tests := []struct {
		name         string
		query        string
		wantHint     string
		wantArchMode bool
	}{
		{
			name:         "通用问题不注入项目资料",
			query:        "怎么学英语",
			wantHint:     "本轮是通用问题",
			wantArchMode: false,
		},
		{
			name:         "通用架构问法不进入架构模式",
			query:        "怎么设计架构",
			wantHint:     "可能存在两种理解",
			wantArchMode: false,
		},
		{
			name:         "项目问题走本地检索",
			query:        "我们这个项目的架构怎么优化",
			wantHint:     "本轮针对本项目",
			wantArchMode: true,
		},
		{
			name:         "歧义问题先澄清",
			query:        "架构",
			wantHint:     "可能存在两种理解",
			wantArchMode: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := archassist.IsArchQuery(tt.query); got != tt.wantArchMode {
				t.Errorf("IsArchQuery(%q) = %v, want %v", tt.query, got, tt.wantArchMode)
			}

			prompt := s.buildBaseSystemPrompt(tt.query)
			if !strings.Contains(prompt, tt.wantHint) {
				t.Errorf("prompt for %q missing intent hint %q", tt.query, tt.wantHint)
			}
			if strings.Contains(prompt, "架构辅助模式") {
				t.Errorf("base prompt for %q should not include arch mode block", tt.query)
			}
			for _, legacy := range legacyPromptRules {
				if strings.Contains(prompt, legacy) {
					t.Errorf("prompt for %q still contains legacy rule %q", tt.query, legacy)
				}
			}
		})
	}
}

// TestQARegression_NoLocalMatch 验证无命中时返回结构化信号，
// 且提示词不再要求模型声明「本地未找到」。
func TestQARegression_NoLocalMatch(t *testing.T) {
	s := &AIService{}

	result := s.executeTool(context.Background(), "search_files", `{"query":"完全不存在的资料xyz"}`)
	if !strings.Contains(result, "[NO_LOCAL_MATCH]") {
		t.Errorf("no-match result should carry structured signal, got: %s", result)
	}
	for _, forbidden := range []string{"本地未找到", "可能的原因"} {
		if strings.Contains(result, forbidden) {
			t.Errorf("no-match result should not narrate failure (%q), got: %s", forbidden, result)
		}
	}
	if !strings.Contains(noLocalMatchSignal, "不要提及检索失败") {
		t.Errorf("no-match signal should instruct model not to mention retrieval failure, got: %s", noLocalMatchSignal)
	}
}

// TestQARegression_ArchPromptStillGuarded 验证架构模式即使被触发，
// 也保留「素材是素材」「先澄清」两条护栏。
func TestQARegression_ArchPromptStillGuarded(t *testing.T) {
	s := &AIService{}
	prompt := s.buildArchAssistPrompt(archassist.FormatExcerptSection(nil))

	for _, want := range []string{"参考素材", "先在开头", "不要声明「本地未找到」", "arch_context"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("arch prompt missing guard %q", want)
		}
	}
	for _, forbidden := range []string{"置信度 %.2f", "▸ 证据", "仅当缺失必要信息才澄清"} {
		if strings.Contains(prompt, forbidden) {
			t.Errorf("arch prompt still contains legacy content %q", forbidden)
		}
	}
}
