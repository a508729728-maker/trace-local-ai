package service

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/a508729728-maker/trace-local-ai/internal/service/archassist"
)

// TestBuildBaseSystemPrompt 测试基础系统提示词构建
func TestBuildBaseSystemPrompt(t *testing.T) {
	s := &AIService{}
	prompt := s.buildBaseSystemPrompt("")

	if prompt == "" {
		t.Fatal("buildBaseSystemPrompt returned empty string")
	}

	// 验证关键内容存在
	checks := []string{
		"本地文件管理助手",
		"意图优先于字面",
		"拒绝盲目猜测",
		"高内聚低耦合操作",
		"零打扰原则",
		"能力认知",
		"search_files",
		"read_file",
		"create_file",
		"来源N",
		"参考素材",
		"通用建议",
	}

	for _, check := range checks {
		if !strings.Contains(prompt, check) {
			t.Errorf("prompt missing expected content: %q", check)
		}
	}

	// 门控改造：不得再强制「先声明本地未找到」或「主动告知选用了哪些文件」
	forbidden := []string{
		"回答的第一句必须明确写",
		"主动告知文件选用",
		"知识库优先原则",
	}
	for _, f := range forbidden {
		if strings.Contains(prompt, f) {
			t.Errorf("prompt should not contain legacy rule: %q", f)
		}
	}
}

// TestAppendMaterialEntry 验证参考素材注入格式：编号 + 展示名 + 独立路径行，不含相关度与行号
func TestAppendMaterialEntry(t *testing.T) {
	var sb strings.Builder
	// P3：调用方固定传空 lineInfo，行号不再进入模型可见文本
	appendMaterialEntry(&sb, 1, "", `D:\docs\架构设计.md`, "", "正文内容")
	got := sb.String()

	for _, want := range []string{
		"[来源1] 《架构设计.md》",
		"路径：D:\\docs\\架构设计.md",
		"正文内容",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("material entry missing %q, got:\n%s", want, got)
		}
	}
	if strings.Contains(got, "相关度") {
		t.Errorf("material entry should not expose relevance score, got:\n%s", got)
	}
	if strings.Contains(got, "行12-30") {
		t.Errorf("material entry should not expose line numbers, got:\n%s", got)
	}
}

// TestMaterialTitle 验证展示名优先级与截断
func TestMaterialTitle(t *testing.T) {
	longTitle := strings.Repeat("长", maxMaterialTitleRunes+5)
	tests := []struct {
		name     string
		docTitle string
		fullPath string
		want     string
	}{
		{"文档标题优先", "架构设计_v3", "D:/docs/raw.md", "架构设计_v3"},
		{"空标题回退文件名", "", "D:/docs/raw.md", "raw.md"},
		{"标题等于路径回退文件名", "D:/docs/raw.md", "D:/docs/raw.md", "raw.md"},
		{"超长标题截断", longTitle, "D:/docs/raw.md", string([]rune(longTitle)[:maxMaterialTitleRunes]) + "…"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := materialTitle(tt.docTitle, tt.fullPath); got != tt.want {
				t.Errorf("materialTitle(%q, %q) = %q, want %q", tt.docTitle, tt.fullPath, got, tt.want)
			}
		})
	}
}

// TestFormatExcerptSection 验证架构资料段使用统一注入头，且不再强制正文复述编号
func TestFormatExcerptSection(t *testing.T) {
	section := archassist.FormatExcerptSection([]archassist.DocExcerpt{
		{SourceID: "doc:docs/01-架构设计/整体架构.md", Content: "技术栈 Go 1.21"},
	})

	if !strings.Contains(section, archassist.ReferenceMaterialHeader) {
		t.Errorf("excerpt section missing reference material header, got:\n%s", section)
	}
	if strings.Contains(section, "必须使用对应编号") {
		t.Errorf("excerpt section should not force inline citation narration, got:\n%s", section)
	}
}

// TestRenderContextMarkdown_NoConfidence 验证架构上下文渲染不含置信度与证据链
func TestRenderContextMarkdown_NoConfidence(t *testing.T) {
	fields := []archassist.ArchContextField{
		{
			Field:      archassist.FieldHistoryDecision,
			Value:      "选择 Wails v2",
			Origin:     archassist.OriginExplicit,
			Confidence: 0.92,
			Evidence: []archassist.ArchEvidence{
				{SourceID: "doc:docs/01-架构设计/整体架构.md", LineHint: "L12-L30", Quote: "原文片段"},
			},
		},
		{
			Field:   archassist.FieldPendingConfirm,
			Value:   "增量改造还是重新选型",
			Missing: true,
		},
	}

	got := archassist.RenderContextMarkdown(fields)

	if strings.Contains(got, "置信度") || strings.Contains(got, "▸ 证据") {
		t.Errorf("rendered context should not expose confidence/evidence, got:\n%s", got)
	}
	pendingIdx := strings.Index(got, "待你确认")
	decisionIdx := strings.Index(got, "已做决策")
	if pendingIdx < 0 || decisionIdx < 0 {
		t.Fatalf("rendered context missing pending/decision sections, got:\n%s", got)
	}
	if pendingIdx > decisionIdx {
		t.Errorf("pending items should be placed before decisions, got:\n%s", got)
	}
}

// TestTruncateMaterialTitle 验证按 rune 截断不破坏多字节字符
func TestTruncateMaterialTitle(t *testing.T) {
	got := truncateMaterialTitle("架构设计说明文档", 4)
	if utf8.RuneCountInString(got) != 5 {
		t.Errorf("truncateMaterialTitle rune count = %d, want 5 (4 + ellipsis)", utf8.RuneCountInString(got))
	}
	if !strings.HasSuffix(got, "…") {
		t.Errorf("truncateMaterialTitle(%q) should end with ellipsis, got %q", "架构设计说明文档", got)
	}
}

// TestBuildSystemPromptNoLegacyJSONProtocol 旧版「正文 JSON 工具协议」必须从提示词中移除，
// 否则模型会把工具调用写成正文文本直接显示到聊天气泡里。
func TestBuildSystemPromptNoLegacyJSONProtocol(t *testing.T) {
	s := &AIService{}
	prompt := s.buildSystemPrompt(context.Background(), "测试查询")

	for _, legacy := range []string{
		`{"action":"search","query"`,
		`{"action":"read","target"`,
		`{"action":"create","target"`,
	} {
		if strings.Contains(prompt, legacy) {
			t.Errorf("prompt still instructs legacy JSON protocol: %q", legacy)
		}
	}
	if !strings.Contains(prompt, "工具使用说明") {
		t.Error("prompt missing tool usage section")
	}
}

// TestBuildBaseSystemPromptLocalIndexFirst 本地索引优先 + 禁止目录遍历 / 正文 JSON
func TestBuildBaseSystemPromptLocalIndexFirst(t *testing.T) {
	s := &AIService{}
	prompt := s.buildBaseSystemPrompt("帮我找一下上次的合同")

	for _, want := range []string{"search_files", "Get-ChildItem", "tool_calls"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("base prompt missing %q", want)
		}
	}
}

// TestBuildBaseSystemPrompt_ToolScopeBoundary 工具定位：粘贴小说/文案原文默认按待检索素材处理，
// 只有明确要求生成动作时才说明不承担创作（避免把产品带成通用创作助手，也避免误拒检索）。
func TestBuildBaseSystemPrompt_ToolScopeBoundary(t *testing.T) {
	s := &AIService{}
	prompt := s.buildBaseSystemPrompt("一名从荒野成长的少年")

	for _, want := range []string{
		"工具能力边界",
		"本地文件的检索、读取、整理与创建",
		"不等于要求你创作",
		"待检索素材",
		"不承担小说/故事/剧本/文案创作",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("base prompt missing tool scope rule %q", want)
		}
	}
	for _, forbidden := range []string{"以下内容为创作", "基于通用知识与想象力完成"} {
		if strings.Contains(prompt, forbidden) {
			t.Errorf("base prompt still instructs content creation: %q", forbidden)
		}
	}
}

// TestBuildSystemPrompt 测试完整系统提示词
func TestBuildSystemPrompt(t *testing.T) {
	s := &AIService{}
	prompt := s.buildSystemPrompt(context.Background(), "测试查询")

	if prompt == "" {
		t.Fatal("buildSystemPrompt returned empty string")
	}

	// 验证包含工具说明部分
	if !strings.Contains(prompt, "智能工坊AI助手") {
		t.Errorf("prompt missing agent identity")
	}

	if !strings.Contains(prompt, "工具使用说明") {
		t.Errorf("prompt missing tool usage instructions")
	}
}

// TestBuildBaseSystemPrompt_IntentHint 验证规则意图提示注入。
func TestBuildBaseSystemPrompt_IntentHint(t *testing.T) {
	s := &AIService{}

	tests := []struct {
		name  string
		query string
		want  string
	}{
		{"通用问题", "怎么学英语", "本轮是通用问题"},
		{"项目问题", "我们这个项目的架构怎么优化", "本轮针对本项目"},
		{"歧义问题", "怎么设计架构", "可能存在两种理解"},
		{"粘贴的长文本", strings.Repeat("一名从荒野成长的少年，在风沙里学会了辨认方向。", 5), "文本素材"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prompt := s.buildBaseSystemPrompt(tt.query)
			if !strings.Contains(prompt, tt.want) {
				t.Errorf("prompt for %q missing intent hint %q", tt.query, tt.want)
			}
		})
	}

	// 空查询不注入意图提示
	if strings.Contains(s.buildBaseSystemPrompt(""), "本轮意图") {
		t.Error("empty query should not inject intent hint")
	}
}
