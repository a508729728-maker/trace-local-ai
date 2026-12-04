// Package skills 定义可插拔技能的统一接口与注册表。
//
// 阶段一只内置「本地文档读取」技能；后续版本把技能拆成独立插件（技能商城）时，
// 只需通过同一接口 Register，调用方（检索链路）无需任何改动。
package skills

import (
	"context"
	"fmt"
	"sort"
	"sync"
)

// Skill 通用技能接口：输入一段文本（通常为文件路径或用户指令），返回纯文本结果。
// 技能实现必须自行保证：不依赖网络时也能工作、错误可读、不做超范围副作用。
type Skill interface {
	Name() string
	Execute(ctx context.Context, input string) (string, error)
}

// Registry 技能注册表（并发安全）。
type Registry struct {
	mu     sync.RWMutex
	skills map[string]Skill
}

// NewRegistry 创建空注册表。
func NewRegistry() *Registry {
	return &Registry{skills: make(map[string]Skill)}
}

// Register 注册技能；同一名称后注册的覆盖先注册的（插件热更新语义）。
func (r *Registry) Register(s Skill) {
	if s == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.skills[s.Name()] = s
}

// Get 按名称取技能。
func (r *Registry) Get(name string) (Skill, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, ok := r.skills[name]
	return s, ok
}

// Execute 按名称调度技能。
func (r *Registry) Execute(ctx context.Context, name, input string) (string, error) {
	s, ok := r.Get(name)
	if !ok {
		return "", fmt.Errorf("skill not found: %s", name)
	}
	return s.Execute(ctx, input)
}

// Names 返回已注册技能名（排序后，便于状态展示与排查）。
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.skills))
	for name := range r.skills {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// 内置技能名。
const (
	// NameOfficeRead 本地办公文档读取技能（PDF/Docx/Xlsx/Pptx 文本提取，纯本地）。
	NameOfficeRead = "office_read"
)

var (
	defaultOnce     sync.Once
	defaultRegistry *Registry
)

// Default 返回内置技能注册表（首次调用时注册内置技能）。
func Default() *Registry {
	defaultOnce.Do(func() {
		defaultRegistry = NewRegistry()
		defaultRegistry.Register(&OfficeReadSkill{})
	})
	return defaultRegistry
}
