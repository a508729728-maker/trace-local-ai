package skills

import "context"

// RemoteSkillInfo 插件托管的技能元数据（主程序调度只需名称与描述）。
// Actions 为技能声明的「建议动作」：已按白名单过滤，仅用于提示模型，不改变工具可见性。
type RemoteSkillInfo struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Version     string   `json:"version"`
	Actions     []string `json:"actions,omitempty"`
}

// RemoteProvider 外部技能来源（由技能管理插件提供实现）。
// List 只返回已启用技能；Load 返回 SKILL.md 正文（作为模型执行指令）。
type RemoteProvider interface {
	List(ctx context.Context) ([]RemoteSkillInfo, error)
	Load(ctx context.Context, id string) (string, error)
}
