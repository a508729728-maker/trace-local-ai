package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
)

// ============================================================================
// 阶段三·阶梯三：自然语言 → 主程序 UI 动作
//
// 方案要求「基于 FC 和 RequestMainUI，实现自然语言转动作」。RequestMainUI 是
// 插件→主程序的动作通道（plugin.UIAction* 常量 + Kernel.handlePluginUIAction 执行器）；
// 本文件让主程序自身的 FC 也能触发同一套界面动作，从而与插件侧共用一套动作语义
// 与执行器（而非另起一套 UI 控制逻辑）。
//
// 安全边界：
//   - 动作名走**白名单**（uiActionAllowlist），LLM 无法指定任意 action；
//   - 本类工具只做界面切换/打开弹窗，无文件读写副作用，故不进入动作确认闸门；
//   - 执行器未注入（app 层未接线）时返回明确不可用，不影响其它工具。
// ============================================================================

// toolNameOpenUI 打开主程序界面的 FC 工具名
const toolNameOpenUI = "open_ui"

// openUIActionKnowledgeCreate 打开知识库创建界面（与插件 RequestMainUI 同一动作常量）
const openUIActionKnowledgeCreate = plugin.UIActionKnowledgeCreate

// uiActionAllowlist FC 可触发的界面动作白名单。
// 仅收录「无破坏性副作用」的界面跳转类动作；写入型动作一律不放行（红线）。
var uiActionAllowlist = map[string]string{
	openUIActionKnowledgeCreate: "打开知识库创建界面",
}

// dispatchTool 工具分发入口：先处理界面动作类工具，其余全部委托 executeTool。
// 这样 AI 文件/搜索工具的路径安全校验链（ai_tool_exec.go）保持唯一权威、零改动。
// onStatus 透传给检索链路，用于软截止（15s 深度检索中）状态提示（P6）。
func (s *AIService) dispatchTool(ctx context.Context, name, argsJSON string, onStatus func(string)) string {
	if name == toolNameOpenUI {
		return s.executeOpenUITool(argsJSON)
	}
	return s.executeToolWithStatus(ctx, name, argsJSON, onStatus)
}

// executeOpenUITool 执行 open_ui 工具：校验动作白名单后请求主程序前端执行界面动作。
func (s *AIService) executeOpenUITool(argsJSON string) string {
	var args struct {
		Action string `json:"action"`
		Params string `json:"params"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf("参数解析失败: %v", err)
	}
	action := strings.TrimSpace(args.Action)
	if action == "" {
		return "错误：action 不能为空。当前支持的动作：" + supportedUIActionsText()
	}
	desc, ok := uiActionAllowlist[action]
	if !ok {
		return fmt.Sprintf("不支持的界面动作「%s」。当前支持的动作：%s", action, supportedUIActionsText())
	}
	if s.uiActionHandler == nil {
		return fmt.Sprintf("界面动作不可用（主程序未就绪），未能执行「%s」。", desc)
	}
	if !s.uiActionHandler(action, args.Params) {
		return fmt.Sprintf("界面动作「%s」执行失败或被拒绝。", desc)
	}
	return fmt.Sprintf("已执行界面动作：%s。", desc)
}

// supportedUIActionsText 汇总白名单动作，供错误提示与模型纠偏
func supportedUIActionsText() string {
	parts := make([]string, 0, len(uiActionAllowlist))
	for action, desc := range uiActionAllowlist {
		parts = append(parts, fmt.Sprintf("%s（%s）", action, desc))
	}
	return strings.Join(parts, "、")
}
