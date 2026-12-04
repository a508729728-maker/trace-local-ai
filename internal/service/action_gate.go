package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// ============================================================================
// 阶段三·阶梯三：跨插件动作编排的「用户确认闸门」
//
// 红线（最终方案.txt 阶梯三）：必须内置用户确认机制，高危操作（删除、覆盖）
// 弹窗二次确认，执行前整体预览动作序列。
//
// 本文件只做「授权确认」，不参与任何路径安全校验——AI 文件工具的路径校验链
// （ai_tool_exec.go 的 resolveSafePath 等）是该模块唯一权威堡垒，本闸门位于其
// 之前，仅决定「这批动作是否获得用户当面授权」；确认通过后仍完整走原校验链。
//
// 失败姿势：**fail-closed**。确认通道不可用（emit 未注入）时一律不执行写操作；
// 用户超时未响应同样按拒绝处理。读类工具（search/read/list/ask_user）不进入本闸门。
// ============================================================================

// ActionRisk 动作风险等级
type ActionRisk string

const (
	// ActionRiskMedium 写类动作（新建文件）——需确认，展示为一般风险
	ActionRiskMedium ActionRisk = "medium"
	// ActionRiskHigh 高危动作（删除 / 覆盖 / 命令执行）——需确认，展示为高危强调
	ActionRiskHigh ActionRisk = "high"
)

// defaultActionConfirmTimeout 确认等待超时：用户长时间未响应时按拒绝处理，
// 避免 FC 循环协程被永久挂起（注意须大于用户阅读+决策的合理时长）。
const defaultActionConfirmTimeout = 3 * time.Minute

// maxActionSummaryRunes 动作摘要中内嵌文本（如文件内容、任务描述）的展示上限
const maxActionSummaryRunes = 60

// PlannedAction 动作计划中的单个待执行动作
type PlannedAction struct {
	ToolCallID string     `json:"tool_call_id"`
	Tool       string     `json:"tool"`
	Summary    string     `json:"summary"` // 人类可读的动作描述（前端直接展示）
	Risk       ActionRisk `json:"risk"`
	Args       string     `json:"args"` // 原始参数 JSON（前端展开查看细节）
}

// ActionPlan 一次待确认的动作序列（一轮 FC 返回中的所有写类动作合并为一个计划，
// 满足「执行前整体预览动作序列」；用户一次决策覆盖整批）。
type ActionPlan struct {
	ID         string          `json:"id"`
	Query      string          `json:"query"` // 触发本轮动作的用户原始请求
	Actions    []PlannedAction `json:"actions"`
	TimeoutSec int             `json:"timeout_sec"`
}

// ActionGate 高危动作确认闸门
type ActionGate struct {
	mu      sync.Mutex
	pending map[string]chan bool
	emit    func(ActionPlan)
	timeout time.Duration
	seq     uint64
}

// NewActionGate 创建确认闸门；timeout<=0 时使用 defaultActionConfirmTimeout
func NewActionGate(timeout time.Duration) *ActionGate {
	if timeout <= 0 {
		timeout = defaultActionConfirmTimeout
	}
	return &ActionGate{
		pending: make(map[string]chan bool),
		timeout: timeout,
	}
}

// SetEmitter 注入确认请求发射器（由 app 层接 Wails EventsEmit 推送前端弹窗）。
// 未注入时所有确认请求 fail-closed 拒绝（绝不放行未授权写操作）。
func (g *ActionGate) SetEmitter(fn func(ActionPlan)) {
	g.mu.Lock()
	g.emit = fn
	g.mu.Unlock()
}

// Request 请求用户确认一批动作，阻塞直到用户决策 / 超时 / ctx 取消。
// 返回 true 表示用户批准本次动作序列。
func (g *ActionGate) Request(ctx context.Context, plan ActionPlan) (bool, error) {
	if len(plan.Actions) == 0 {
		return true, nil
	}

	g.mu.Lock()
	emit := g.emit
	if plan.ID == "" {
		g.seq++
		plan.ID = fmt.Sprintf("plan-%d-%d", time.Now().UnixNano(), g.seq)
	}
	plan.TimeoutSec = int(g.timeout / time.Second)
	if emit == nil {
		g.mu.Unlock()
		return false, fmt.Errorf("action confirmation channel unavailable")
	}
	ch := make(chan bool, 1)
	g.pending[plan.ID] = ch
	g.mu.Unlock()

	defer func() {
		g.mu.Lock()
		delete(g.pending, plan.ID)
		g.mu.Unlock()
	}()

	emit(plan)

	timer := time.NewTimer(g.timeout)
	defer timer.Stop()
	select {
	case approved := <-ch:
		return approved, nil
	case <-timer.C:
		return false, fmt.Errorf("action confirmation timeout after %v", g.timeout)
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// Resolve 由前端回传用户决策；返回 false 表示该计划不存在或已过期（可能已超时）。
func (g *ActionGate) Resolve(planID string, approved bool) bool {
	g.mu.Lock()
	ch, ok := g.pending[planID]
	g.mu.Unlock()
	if !ok {
		return false
	}
	// 非阻塞投递：重复点击确认/拒绝不会阻塞调用方（首个决策生效）
	select {
	case ch <- approved:
	default:
	}
	return true
}

// pendingCount 当前等待确认的计划数（测试/诊断用）
func (g *ActionGate) pendingCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.pending)
}

// ============================================================================
// 动作计划构造（纯函数，便于单测）
// ============================================================================

// actionConfirmRisk 需要用户确认的写类工具 → 风险等级。
// 读类工具（search_files/search_media/read_file/list_directory/ask_user）
// 与只读 UI 动作（open_ui）不在表内，直接执行。
var actionConfirmRisk = map[string]ActionRisk{
	"create_file": ActionRiskMedium,
	"delete_file": ActionRiskHigh,
}

// isConfirmRequiredTool 判断工具是否需要用户当面确认
func isConfirmRequiredTool(name string) bool {
	_, ok := actionConfirmRisk[name]
	return ok
}

// describePlannedAction 把一次工具调用转换为可预览的动作项。
// 需要确认的工具返回 ok=true（无论参数是否完备）；不需要确认的工具返回 ok=false。
// 参数解析失败不阻止确认流程——把原始参数作为摘要展示，让用户看到异常以便拒绝。
func describePlannedAction(toolCallID, name, argsJSON string) (PlannedAction, bool) {
	risk, need := actionConfirmRisk[name]
	if !need {
		return PlannedAction{}, false
	}
	action := PlannedAction{
		ToolCallID: toolCallID,
		Tool:       name,
		Risk:       risk,
		Args:       argsJSON,
	}

	switch name {
	case "create_file":
		var args struct {
			FilePath string `json:"file_path"`
			Content  string `json:"content"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil || strings.TrimSpace(args.FilePath) == "" {
			action.Summary = fmt.Sprintf("创建文件（参数异常，请拒绝并检查）：%s", clipRunes(argsJSON, maxActionSummaryRunes))
			action.Risk = ActionRiskHigh
			return action, true
		}
		action.Summary = fmt.Sprintf("创建文件：%s（内容 %d 字符）", args.FilePath, utf8.RuneCountInString(args.Content))
		// 目标已存在 → 提示覆盖风险并升级为高危（正常流程下 create_file 会拒绝覆盖，
		// 此处前置提示是纵深防御：让用户在确认阶段就看到「同名文件已存在」）
		if _, err := os.Stat(args.FilePath); err == nil {
			action.Summary += "，⚠️ 同名文件已存在（覆盖风险）"
			action.Risk = ActionRiskHigh
		}

	case "delete_file":
		var args struct {
			FilePath string `json:"file_path"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil || strings.TrimSpace(args.FilePath) == "" {
			action.Summary = fmt.Sprintf("删除文件（参数异常，请拒绝并检查）：%s", clipRunes(argsJSON, maxActionSummaryRunes))
			return action, true
		}
		action.Summary = fmt.Sprintf("删除文件：%s", args.FilePath)
	}

	return action, true
}

// clipRunes 按 rune 截断并追加省略号（不切断多字节字符）
func clipRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max]) + "…"
}
