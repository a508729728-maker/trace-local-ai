package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/skills"
)

// skillCatalogTTL 技能清单缓存时长：避免每轮 FC 都跨进程拉取；
// 用户在插件面板启停技能后，最迟 30s 生效（新会话通常立即生效）。
const skillCatalogTTL = 30 * time.Second

// pluginSkillProvider 技能管理插件（skills）的 RemoteProvider 实现。
// 插件未安装/未启动时全部返回 error，由调用方静默降级（不暴露 use_skill）。
type pluginSkillProvider struct {
	pm plugin.HookGateway

	mu        sync.Mutex
	cached    []skills.RemoteSkillInfo
	fetchedAt time.Time
	hasCache  bool

	now func() time.Time // 测试可替换时钟
}

func newPluginSkillProvider(pm plugin.HookGateway) skills.RemoteProvider {
	if pm == nil {
		return nil
	}
	return &pluginSkillProvider{pm: pm, now: time.Now}
}

// List 返回已启用技能（带 30s 缓存）。
func (p *pluginSkillProvider) List(ctx context.Context) ([]skills.RemoteSkillInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.hasCache && p.now().Sub(p.fetchedAt) < skillCatalogTTL {
		return append([]skills.RemoteSkillInfo(nil), p.cached...), nil
	}

	if !p.pm.HasHooks(plugin.HookSkillList) {
		return nil, errSkillPluginAbsent
	}
	raw := p.pm.TriggerHook(plugin.HookSkillList, []byte("{}"))
	if err := hookError(raw); err != nil {
		return nil, err
	}
	var resp struct {
		Status string `json:"status"`
		Skills []struct {
			ID          string   `json:"id"`
			Name        string   `json:"name"`
			Description string   `json:"description"`
			Version     string   `json:"version"`
			Actions     []string `json:"actions"`
			Enabled     bool     `json:"enabled"`
		} `json:"skills"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("解析技能清单失败: %w", err)
	}
	entries := make([]skills.RemoteSkillInfo, 0, len(resp.Skills))
	for _, s := range resp.Skills {
		if !s.Enabled || strings.TrimSpace(s.ID) == "" {
			continue
		}
		// 白名单过滤在主程序侧完成：插件进程不硬编码主程序工具名，
		// 未知动作静默丢弃（不阻断技能使用），保证「技能只是说明书」的定位。
		actions, _ := skills.NormalizeSkillActions(s.Actions)
		entries = append(entries, skills.RemoteSkillInfo{
			ID:          s.ID,
			Name:        s.Name,
			Description: s.Description,
			Version:     s.Version,
			Actions:     actions,
		})
	}
	p.cached = entries
	p.fetchedAt = p.now()
	p.hasCache = true
	return append([]skills.RemoteSkillInfo(nil), entries...), nil
}

// Load 读取已启用技能正文（SKILL.md）。
func (p *pluginSkillProvider) Load(ctx context.Context, id string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return "", errors.New("技能 ID 不能为空")
	}
	if !p.pm.HasHooks(plugin.HookSkillContent) {
		return "", errSkillPluginAbsent
	}
	params, _ := json.Marshal(map[string]string{"id": id})
	raw := p.pm.TriggerHook(plugin.HookSkillContent, params)
	if err := hookError(raw); err != nil {
		return "", err
	}
	var resp struct {
		Status      string `json:"status"`
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Content     string `json:"content"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", fmt.Errorf("解析技能正文失败: %w", err)
	}
	if strings.TrimSpace(resp.Content) == "" {
		return "", fmt.Errorf("技能 %s 正文为空", id)
	}
	return resp.Content, nil
}

var errSkillPluginAbsent = errors.New("技能管理服务暂时不可用")

// hookError 识别插件 RPC 错误 JSON（{"error":...} / {"status":"error"}）。
func hookError(raw []byte) error {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return errors.New("插件无响应")
	}
	var probe struct {
		Status  string `json:"status"`
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil // 非错误结构，交给调用方按正常响应解析
	}
	if probe.Error != "" {
		return errors.New(probe.Error)
	}
	if strings.EqualFold(probe.Status, "error") {
		if probe.Message != "" {
			return errors.New(probe.Message)
		}
		return errors.New("技能插件返回错误")
	}
	return nil
}
