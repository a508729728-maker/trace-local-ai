package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	// toolNameUseSkill 主程序技能调度入口（指令注入式，不执行任何命令）。
	toolNameUseSkill = "use_skill"
	// maxSkillInstructionBytes 注入模型的技能说明上限，防止超长 SKILL.md 挤占上下文。
	maxSkillInstructionBytes = 32 * 1024
)

// executeSkillTool 调度技能管理插件中的已启用技能：
// 读取 SKILL.md 正文并作为「执行说明」返回给模型，由模型按说明完成任务。
func (s *AIService) executeSkillTool(ctx context.Context, argsJSON string, onStatus func(string)) string {
	if s.skillProvider == nil {
		return "错误：技能管理插件未安装或未启用，无法调用技能。"
	}
	var args struct {
		Name    string `json:"name"`
		Request string `json:"request"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf("参数解析失败: %v", err)
	}
	name := strings.TrimSpace(args.Name)
	if name == "" {
		return "错误：缺少技能 ID（name）。"
	}

	// 先上报状态再读取正文：前端「🛠 调用技能 xxx」在 RPC 等待期间即可见。
	reportSkillStatus(ctx, name, "正在加载技能说明", onStatus)

	content, err := s.skillProvider.Load(ctx, name)
	if err != nil {
		return fmt.Sprintf("调用技能 %s 失败: %v", name, err)
	}
	content = truncateUTF8Bytes(content, maxSkillInstructionBytes)

	var b strings.Builder
	fmt.Fprintf(&b, "【技能 %s 执行说明】\n", name)
	b.WriteString(content)
	if req := strings.TrimSpace(args.Request); req != "" {
		b.WriteString("\n\n【用户本次请求】\n")
		b.WriteString(req)
	}
	// 建议动作只是提示：不改变工具可见性，也不代表技能自带任何执行能力。
	if actions := s.skillSuggestedActions(ctx, name); len(actions) > 0 {
		b.WriteString("\n\n【技能建议动作（仅供参考，是否调用由你判断）】")
		b.WriteString(strings.Join(actions, ", "))
	}
	b.WriteString("\n\n请严格按上述技能说明完成本次任务；说明中要求的脚本/文件若未随技能提供，请如实告知用户。")
	return b.String()
}

// skillSuggestedActions 查询技能声明的建议动作（已由 skillProvider 按白名单过滤）。
// 清单查询失败或无声明时返回空，调用方据此不追加任何内容（无声明技能输出与旧版一致）。
func (s *AIService) skillSuggestedActions(ctx context.Context, name string) []string {
	if s == nil || s.skillProvider == nil {
		return nil
	}
	entries, err := s.skillProvider.List(ctx)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		if e.ID == name || e.Name == name {
			return e.Actions
		}
	}
	return nil
}

// truncateUTF8Bytes 按字节截断且保证 UTF-8 完整（避免切坏中文）。
func truncateUTF8Bytes(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	cut := s[:max]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut + "\n…（技能说明过长，已截断）"
}
