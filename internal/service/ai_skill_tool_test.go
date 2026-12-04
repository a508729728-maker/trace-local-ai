package service

import (
	"context"
	"strings"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/skills"
)

func TestGetToolDefsWithoutSkillProvider(t *testing.T) {
	s := &AIService{}
	defs := s.getToolDefs()
	for _, d := range defs {
		if d.Function.Name == toolNameUseSkill {
			t.Fatal("use_skill should not be exposed without provider")
		}
	}
	if len(defs) != len(s.getBaseToolDefs()) {
		t.Fatal("tool list should equal base tools")
	}
}

func TestGetToolDefsWithRemoteSkills(t *testing.T) {
	s := &AIService{skillProvider: &fakeRemoteProvider{entries: []skills.RemoteSkillInfo{
		{ID: "weather", Name: "天气", Description: "查询天气"},
	}}}
	defs := s.getToolDefs()
	var found bool
	for _, d := range defs {
		if d.Function.Name == toolNameUseSkill {
			found = true
			if !strings.Contains(d.Function.Description, "weather") {
				t.Fatalf("tool description missing skill list: %q", d.Function.Description)
			}
		}
	}
	if !found {
		t.Fatal("use_skill tool should be exposed")
	}
}

func TestExecuteSkillToolInjectsInstruction(t *testing.T) {
	s := &AIService{skillProvider: &fakeRemoteProvider{body: "第一步：确认城市。\n第二步：查询天气。"}}
	out := s.executeSkillTool(context.Background(), `{"name":"weather","request":"明天北京天气"}`, nil)
	if !strings.Contains(out, "第一步：确认城市") || !strings.Contains(out, "明天北京天气") {
		t.Fatalf("unexpected output: %q", out)
	}
	if !strings.Contains(out, "请严格按上述技能说明完成本次任务") {
		t.Fatalf("missing execution guidance: %q", out)
	}
}

func TestExecuteSkillToolInjectsSuggestedActions(t *testing.T) {
	s := &AIService{skillProvider: &fakeRemoteProvider{
		body: "第一步：搜索相关文件。",
		entries: []skills.RemoteSkillInfo{
			{ID: "report", Name: "周报", Actions: []string{"search_files", "create_file"}},
		},
	}}
	out := s.executeSkillTool(context.Background(), `{"name":"report"}`, nil)
	if !strings.Contains(out, "【技能建议动作（仅供参考，是否调用由你判断）】search_files, create_file") {
		t.Fatalf("missing suggested actions: %q", out)
	}
}

func TestExecuteSkillToolWithoutActionsKeepsLegacyOutput(t *testing.T) {
	s := &AIService{skillProvider: &fakeRemoteProvider{body: "第一步：确认城市。"}}
	out := s.executeSkillTool(context.Background(), `{"name":"weather"}`, nil)
	if strings.Contains(out, "技能建议动作") {
		t.Fatalf("unexpected suggested-actions section: %q", out)
	}
	if !strings.Contains(out, "【技能 weather 执行说明】") || !strings.Contains(out, "请严格按上述技能说明完成本次任务") {
		t.Fatalf("legacy output changed: %q", out)
	}
}

func TestExecuteSkillToolUnknownSkill(t *testing.T) {
	s := &AIService{skillProvider: &fakeRemoteProvider{err: context.DeadlineExceeded}}
	out := s.executeSkillTool(context.Background(), `{"name":"missing"}`, nil)
	if !strings.Contains(out, "调用技能 missing 失败") {
		t.Fatalf("unexpected output: %q", out)
	}
}

func TestExecuteSkillToolMissingProvider(t *testing.T) {
	s := &AIService{}
	out := s.executeSkillTool(context.Background(), `{"name":"weather"}`, nil)
	if !strings.Contains(out, "技能管理插件未安装") {
		t.Fatalf("unexpected output: %q", out)
	}
}

func TestUseSkillToolDefTruncatesLongList(t *testing.T) {
	var entries []skills.RemoteSkillInfo
	for i := 0; i < 25; i++ {
		entries = append(entries, skills.RemoteSkillInfo{ID: "s", Name: "技能", Description: strings.Repeat("描", 200)})
	}
	def := useSkillToolDef(entries)
	if !strings.Contains(def.Function.Description, "其余 5 个技能未列出") {
		t.Fatalf("expected truncated list marker: %q", def.Function.Description)
	}
}

func TestTruncateUTF8Bytes(t *testing.T) {
	in := strings.Repeat("技", 20000) // 60000 字节
	out := truncateUTF8Bytes(in, maxSkillInstructionBytes)
	if len(out) > maxSkillInstructionBytes+64 {
		t.Fatalf("output too long: %d", len(out))
	}
	if !strings.Contains(out, "已截断") {
		t.Fatal("missing truncation marker")
	}
}
