package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// ============================================================================
// 阶段三·阶梯三：动作确认闸门单测
// 覆盖红线要求：写类动作必须弹窗二次确认；通道不可用/超时/拒绝一律 fail-closed。
// ============================================================================

// waitPlan 等待 emitter 捕获到一个计划（避免用固定 sleep 造成偶发失败）
func waitPlan(t *testing.T, ch <-chan ActionPlan) ActionPlan {
	t.Helper()
	select {
	case p := <-ch:
		return p
	case <-time.After(2 * time.Second):
		t.Fatal("等待动作计划超时：emit 未被调用")
		return ActionPlan{}
	}
}

func TestActionGateRequestApproved(t *testing.T) {
	g := NewActionGate(2 * time.Second)
	plans := make(chan ActionPlan, 1)
	g.SetEmitter(func(p ActionPlan) { plans <- p })

	type result struct {
		ok  bool
		err error
	}
	done := make(chan result, 1)
	go func() {
		ok, err := g.Request(context.Background(), ActionPlan{
			Query:   "帮我建个笔记",
			Actions: []PlannedAction{{ToolCallID: "c1", Tool: "create_file", Risk: ActionRiskMedium}},
		})
		done <- result{ok, err}
	}()

	plan := waitPlan(t, plans)
	if plan.ID == "" {
		t.Fatal("计划 ID 不应为空")
	}
	if plan.TimeoutSec != 2 {
		t.Fatalf("TimeoutSec 期望 2，实际 %d", plan.TimeoutSec)
	}
	if !g.Resolve(plan.ID, true) {
		t.Fatal("Resolve 应命中等待中的计划")
	}

	res := <-done
	if res.err != nil || !res.ok {
		t.Fatalf("批准后应返回 (true, nil)，实际 (%v, %v)", res.ok, res.err)
	}
	if g.pendingCount() != 0 {
		t.Fatalf("决策后 pending 应清空，实际 %d", g.pendingCount())
	}
}

func TestActionGateRequestRejected(t *testing.T) {
	g := NewActionGate(2 * time.Second)
	plans := make(chan ActionPlan, 1)
	g.SetEmitter(func(p ActionPlan) { plans <- p })

	done := make(chan bool, 1)
	go func() {
		ok, _ := g.Request(context.Background(), ActionPlan{
			Actions: []PlannedAction{{ToolCallID: "c1", Tool: "delete_file", Risk: ActionRiskHigh}},
		})
		done <- ok
	}()

	plan := waitPlan(t, plans)
	g.Resolve(plan.ID, false)

	if <-done {
		t.Fatal("用户拒绝后不得获批（fail-closed）")
	}
}

func TestActionGateTimeoutIsRejection(t *testing.T) {
	g := NewActionGate(80 * time.Millisecond)
	g.SetEmitter(func(ActionPlan) { /* 用户不响应 */ })

	start := time.Now()
	ok, err := g.Request(context.Background(), ActionPlan{
		Actions: []PlannedAction{{ToolCallID: "c1", Tool: "delete_file", Risk: ActionRiskHigh}},
	})
	if ok {
		t.Fatal("超时必须按拒绝处理")
	}
	if err == nil {
		t.Fatal("超时应返回错误以便上层记录")
	}
	if time.Since(start) > time.Second {
		t.Fatal("超时等待不应远超设定值")
	}
	if g.pendingCount() != 0 {
		t.Fatalf("超时后 pending 应清空，实际 %d", g.pendingCount())
	}
}

func TestActionGateFailClosedWhenEmitterMissing(t *testing.T) {
	g := NewActionGate(time.Second) // 未 SetEmitter：模拟 app 层未接线
	ok, err := g.Request(context.Background(), ActionPlan{
		Actions: []PlannedAction{{ToolCallID: "c1", Tool: "create_file", Risk: ActionRiskMedium}},
	})
	if ok {
		t.Fatal("确认通道不可用时必须 fail-closed（不执行写操作）")
	}
	if err == nil {
		t.Fatal("通道不可用应返回错误")
	}
}

func TestActionGateContextCanceled(t *testing.T) {
	g := NewActionGate(time.Minute)
	g.SetEmitter(func(ActionPlan) {})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	ok, err := g.Request(ctx, ActionPlan{
		Actions: []PlannedAction{{ToolCallID: "c1", Tool: "create_file", Risk: ActionRiskMedium}},
	})
	if ok {
		t.Fatal("上下文取消不得视为批准")
	}
	if err == nil {
		t.Fatal("上下文取消应返回错误")
	}
}

func TestActionGateEmptyPlanNeedsNoConfirm(t *testing.T) {
	g := NewActionGate(time.Second) // 未 SetEmitter 也应直接放行空计划
	ok, err := g.Request(context.Background(), ActionPlan{})
	if !ok || err != nil {
		t.Fatalf("空计划无需确认，期望 (true, nil)，实际 (%v, %v)", ok, err)
	}
}

func TestActionGateResolveUnknownPlan(t *testing.T) {
	g := NewActionGate(time.Second)
	if g.Resolve("not-exist", true) {
		t.Fatal("未知/过期计划的决策应返回 false")
	}
}

func TestActionGateResolveIsIdempotent(t *testing.T) {
	g := NewActionGate(2 * time.Second)
	plans := make(chan ActionPlan, 1)
	g.SetEmitter(func(p ActionPlan) { plans <- p })

	done := make(chan bool, 1)
	go func() {
		ok, _ := g.Request(context.Background(), ActionPlan{
			Actions: []PlannedAction{{ToolCallID: "c1", Tool: "create_file", Risk: ActionRiskMedium}},
		})
		done <- ok
	}()

	plan := waitPlan(t, plans)
	// 并发重复点击：首个决策生效，不得阻塞或 panic
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(approve bool) {
			defer wg.Done()
			g.Resolve(plan.ID, approve)
		}(i%2 == 0)
	}
	wg.Wait()

	<-done // 只要不挂死即可，最终结果取决于首个投递
}

// ============================================================================
// 动作计划构造（纯函数）
// ============================================================================

func TestDescribePlannedAction(t *testing.T) {
	cases := []struct {
		name         string
		tool         string
		args         string
		wantNeed     bool
		wantRisk     ActionRisk
		wantContains string
	}{
		{"create_file", "create_file", `{"file_path":"D:\\a\\note.md","content":"hello"}`, true, ActionRiskMedium, "创建文件：D:\\a\\note.md（内容 5 字符）"},
		{"delete_file", "delete_file", `{"file_path":"D:\\a\\note.md"}`, true, ActionRiskHigh, "删除文件：D:\\a\\note.md"},
		{"read_file_not_needed", "read_file", `{"file_path":"D:\\a\\note.md"}`, false, "", ""},
		{"search_files_not_needed", "search_files", `{"query":"日报"}`, false, "", ""},
		{"open_ui_not_needed", "open_ui", `{"action":"knowledge.create"}`, false, "", ""},
		{"create_file_bad_args", "create_file", `{bad json`, true, ActionRiskHigh, "参数异常"},
		{"create_file_empty_path", "create_file", `{"file_path":"  ","content":"x"}`, true, ActionRiskHigh, "参数异常"},
		{"delete_file_bad_args", "delete_file", ``, true, ActionRiskHigh, "参数异常"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			action, need := describePlannedAction("call-1", c.tool, c.args)
			if need != c.wantNeed {
				t.Fatalf("need 期望 %v，实际 %v", c.wantNeed, need)
			}
			if !c.wantNeed {
				return
			}
			if action.Risk != c.wantRisk {
				t.Fatalf("risk 期望 %s，实际 %s", c.wantRisk, action.Risk)
			}
			if action.ToolCallID != "call-1" || action.Tool != c.tool {
				t.Fatalf("动作元信息未透传：%+v", action)
			}
			if action.Args != c.args {
				t.Fatalf("原始参数应原样保留，实际 %q", action.Args)
			}
			if !strings.Contains(action.Summary, c.wantContains) {
				t.Fatalf("摘要期望包含 %q，实际 %q", c.wantContains, action.Summary)
			}
		})
	}
}

func TestDescribePlannedActionExistingFileUpgradesRisk(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "already.md")
	if err := os.WriteFile(existing, []byte("old"), 0o644); err != nil {
		t.Fatalf("准备测试文件失败：%v", err)
	}

	args := `{"file_path":` + strconvQuote(existing) + `,"content":"new"}`
	action, need := describePlannedAction("call-1", "create_file", args)
	if !need {
		t.Fatal("create_file 必须需要确认")
	}
	if action.Risk != ActionRiskHigh {
		t.Fatalf("同名文件已存在应升级为高危，实际 %s", action.Risk)
	}
	if !strings.Contains(action.Summary, "覆盖风险") {
		t.Fatalf("摘要应提示覆盖风险，实际 %q", action.Summary)
	}
}

func TestDescribePlannedActionLongTaskClipped(t *testing.T) {
	long := strings.Repeat("长", 200)
	// 非法 JSON 参数会原样作为摘要展示，需经 clipRunes 截断
	action, need := describePlannedAction("call-1", "create_file", long)
	if !need {
		t.Fatal("create_file 必须需要确认")
	}
	// 摘要 = 固定前缀 + 截断文本 + 省略号，不应原样带上 200 字
	if strings.Contains(action.Summary, long) {
		t.Fatalf("长任务描述应被截断，实际 %q", action.Summary)
	}
	if !strings.HasSuffix(action.Summary, "…") {
		t.Fatalf("截断后应带省略号，实际 %q", action.Summary)
	}
}

func TestIsConfirmRequiredTool(t *testing.T) {
	for _, name := range []string{"create_file", "delete_file"} {
		if !isConfirmRequiredTool(name) {
			t.Fatalf("%s 应需要用户确认", name)
		}
	}
	for _, name := range []string{"search_files", "read_file", "list_directory", "ask_user", "open_ui", "unknown_tool"} {
		if isConfirmRequiredTool(name) {
			t.Fatalf("%s 不应进入确认闸门", name)
		}
	}
}

// ============================================================================
// 自然语言 → UI 动作（open_ui 工具）
// ============================================================================

func TestExecuteOpenUIToolWhitelist(t *testing.T) {
	svc := &AIService{}

	// 1) 未注入执行器：明确不可用，不得 panic
	out := svc.executeOpenUITool(`{"action":"` + openUIActionKnowledgeCreate + `"}`)
	if !strings.Contains(out, "不可用") {
		t.Fatalf("未注入执行器应提示不可用，实际 %q", out)
	}

	// 2) 非白名单动作：拒绝
	out = svc.executeOpenUITool(`{"action":"file.delete_all"}`)
	if !strings.Contains(out, "不支持的界面动作") {
		t.Fatalf("白名单外动作应被拒绝，实际 %q", out)
	}

	// 3) 空动作
	out = svc.executeOpenUITool(`{"action":"  "}`)
	if !strings.Contains(out, "action 不能为空") {
		t.Fatalf("空 action 应提示，实际 %q", out)
	}

	// 4) 参数非法
	out = svc.executeOpenUITool(`{bad json`)
	if !strings.Contains(out, "参数解析失败") {
		t.Fatalf("非法 JSON 应提示解析失败，实际 %q", out)
	}
}

func TestExecuteOpenUIToolDispatchesToHandler(t *testing.T) {
	svc := &AIService{}
	var gotAction, gotParams string
	svc.SetUIActionHandler(func(action, params string) bool {
		gotAction, gotParams = action, params
		return true
	})

	out := svc.executeOpenUITool(`{"action":"` + openUIActionKnowledgeCreate + `","params":"{\"title\":\"周报\"}"}`)
	if gotAction != openUIActionKnowledgeCreate {
		t.Fatalf("执行器收到的 action 期望 %s，实际 %s", openUIActionKnowledgeCreate, gotAction)
	}
	if gotParams != `{"title":"周报"}` {
		t.Fatalf("params 应原样透传，实际 %s", gotParams)
	}
	if !strings.Contains(out, "已执行界面动作") {
		t.Fatalf("成功路径应返回已执行，实际 %q", out)
	}

	// 执行器拒绝 → 明确反馈失败
	svc.SetUIActionHandler(func(string, string) bool { return false })
	out = svc.executeOpenUITool(`{"action":"` + openUIActionKnowledgeCreate + `"}`)
	if !strings.Contains(out, "执行失败或被拒绝") {
		t.Fatalf("执行器拒绝应反馈失败，实际 %q", out)
	}
}

// strconvQuote 用最小实现构造 JSON 字符串（避免在测试里再引入一份转义逻辑）
func strconvQuote(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		return `""`
	}
	return string(b)
}
