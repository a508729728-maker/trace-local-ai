package skills

import (
	"sort"
	"strings"
)

// 技能「建议动作」白名单。
//
// 定位：SKILL.md 仍然只是给模型看的操作说明书。技能可以在 frontmatter 里用
// actions 声明「我建议调用哪个内置动作」，主程序只把它作为提示注入给模型，
// 不改变工具可见性、不构成任何执行通道；真正执行仍由模型的工具调用 +
// ActionGate 用户确认闸门完成。此表刻意只包含主程序内置工具名，不含插件 hook、
// 不含 shell/Python/Node/外部 API 等任意执行能力。
var allowedSkillActions = map[string]struct{}{
	"search_files":   {},
	"search_media":   {},
	"read_file":      {},
	"create_file":    {},
	"delete_file":    {},
	"list_directory": {},
	"open_ui":        {},
	"ask_user":       {},
}

// MaxSkillActions 单个技能注入模型的建议动作上限（防止说明过长挤占上下文）。
const MaxSkillActions = 8

// AllowedSkillActions 返回白名单动作名（排序后，便于展示与测试）。
func AllowedSkillActions() []string {
	out := make([]string, 0, len(allowedSkillActions))
	for name := range allowedSkillActions {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// IsAllowedSkillAction 判断动作名是否在白名单内（大小写不敏感）。
func IsAllowedSkillAction(name string) bool {
	_, ok := allowedSkillActions[strings.ToLower(strings.TrimSpace(name))]
	return ok
}

// NormalizeSkillActions 规范化技能动作声明：去空白、去重、丢弃非白名单项，并按上限截断。
// 返回保留项与被丢弃项（调用方可据此记录日志，但不阻断技能使用）。
func NormalizeSkillActions(in []string) (allowed, dropped []string) {
	seen := make(map[string]struct{}, len(in))
	for _, raw := range in {
		name := strings.ToLower(strings.TrimSpace(raw))
		if name == "" {
			continue
		}
		if !IsAllowedSkillAction(name) {
			dropped = append(dropped, name)
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		if len(allowed) >= MaxSkillActions {
			dropped = append(dropped, name)
			continue
		}
		allowed = append(allowed, name)
	}
	return allowed, dropped
}
