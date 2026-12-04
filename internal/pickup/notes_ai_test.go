package pickup

import (
	"strings"
	"testing"
)

// newTestHost 构造只带笔记库的最小 HostService（不依赖主程序 RPC）
func newTestHost(t *testing.T) (*HostService, *NotesStore) {
	t.Helper()
	rt := &Runtime{PluginDir: t.TempDir()}
	svc := &HostService{rt: rt}
	st, err := svc.notesStore()
	if err != nil {
		t.Fatalf("notesStore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return svc, st
}

// TestParseNotesAIReply 覆盖代码围栏剥离与纯文本降级
func TestParseNotesAIReply(t *testing.T) {
	raw := "```json\n{\"reply\":\"好的\\n- 已安排\",\"actions\":[{\"type\":\"todo\",\"text\":\"交周报\",\"due\":\"2026-10-26 09:00\"}]}\n```"
	reply, actions, err := parseNotesAIReply(raw)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if !strings.Contains(reply, "已安排") {
		t.Fatalf("reply 不符: %q", reply)
	}
	if len(actions) != 1 || actions[0].Type != "todo" || actions[0].Text != "交周报" {
		t.Fatalf("actions 不符: %+v", actions)
	}

	// 无 actions 字段时补空数组，避免前端拿到 nil
	_, actions, err = parseNotesAIReply(`{"reply":"收到"}`)
	if err != nil || actions == nil || len(actions) != 0 {
		t.Fatalf("空 actions 处理不符: %+v err=%v", actions, err)
	}

	// 纯文本（非 JSON）应报错，由调用方降级为普通回复
	if _, _, err := parseNotesAIReply("我不知道怎么回答"); err == nil {
		t.Fatal("纯文本应返回解析错误")
	}
}

// TestNormalizeTodoDue 提醒时间归一化：日期补 09:00、非法格式报错
func TestNormalizeTodoDue(t *testing.T) {
	cases := []struct {
		in, want string
		bad      bool
	}{
		{"", "", false},
		{"2026-10-26 09:30", "2026-10-26 09:30", false},
		{"2026-10-26 09:30:15", "2026-10-26 09:30", false},
		{"2026-10-26", "2026-10-26 09:00", false},
		{"2026/10/26", "", true},
		{"明天上午", "", true},
	}
	for _, c := range cases {
		got, err := normalizeTodoDue(c.in)
		if c.bad {
			if err == nil {
				t.Errorf("%q 应报错，实际得到 %q", c.in, got)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%q → %q (err=%v), want %q", c.in, got, err, c.want)
		}
	}
}

// TestEventCRUD 日程增删改查 + 日期区间过滤 + 参数校验
func TestEventCRUD(t *testing.T) {
	_, st := newTestHost(t)

	e1, err := st.EventCreate("项目评审", "2026-11-02", "15:00", "16:00", "带材料", "")
	if err != nil {
		t.Fatalf("EventCreate: %v", err)
	}
	if e1.Time != "15:00" || e1.EndTime != "16:00" || e1.Date != "2026-11-02" {
		t.Fatalf("创建结果不符: %+v", e1)
	}
	// 空时间 = 全天
	if e2, err := st.EventCreate("写周报", "2026-11-10", "", "", "", ""); err != nil || e2.Time != "" {
		t.Fatalf("全天日程创建不符: %+v err=%v", e2, err)
	}

	// 区间过滤：只命中 11-02 那条
	list, err := st.EventList("2026-11-01", "2026-11-05")
	if err != nil || len(list) != 1 || list[0].Title != "项目评审" {
		t.Fatalf("区间查询不符: %+v err=%v", list, err)
	}
	// 不限区间：两条按日期升序
	list, _ = st.EventList("", "")
	if len(list) != 2 || list[0].Date > list[1].Date {
		t.Fatalf("全量查询排序不符: %+v", list)
	}

	// 更新
	if err := st.EventUpdate(e1.ID, "项目评审（改期）", "2026-11-03", "10:00", "", "", ""); err != nil {
		t.Fatalf("EventUpdate: %v", err)
	}
	got, err := st.EventGet(e1.ID)
	if err != nil || got.Date != "2026-11-03" || got.Time != "10:00" || got.EndTime != "" {
		t.Fatalf("更新结果不符: %+v err=%v", got, err)
	}

	// 删除：重复删除报"日程不存在"
	if err := st.EventDelete(e1.ID); err != nil {
		t.Fatalf("EventDelete: %v", err)
	}
	if err := st.EventDelete(e1.ID); err == nil {
		t.Fatal("重复删除应报错")
	}

	// 参数校验
	if _, err := st.EventCreate("", "2026-11-03", "", "", "", ""); err == nil {
		t.Error("空标题应报错")
	}
	if _, err := st.EventCreate("x", "2026/11/03", "", "", "", ""); err == nil {
		t.Error("非法日期应报错")
	}
	if _, err := st.EventCreate("x", "2026-11-03", "25:00", "", "", ""); err == nil {
		t.Error("非法时间应报错")
	}
}

// TestNotesAIApply 批量执行：无目标待办合并成一篇笔记、日程落库、改提醒、建笔记
func TestNotesAIApply(t *testing.T) {
	svc, st := newTestHost(t)

	// 已有一篇笔记，用于 update_due 定位
	src, err := st.Create("周计划", "- [ ] 交周报\n- [x] 已完成的旧事\n", "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	actions := []AIAction{
		{Type: "todo", Text: "打电话给客户", Due: "2026-10-26 10:00"},
		{Type: "todo", Text: "整理合同", Due: "2026-10-26"},
		{Type: "event", Title: "客户拜访", Date: "2026-10-27", Time: "14:00", Note: "带样册"},
		{Type: "update_due", Text: "交周报", Due: "2026-10-26 18:00", NoteTitle: "周计划"},
		{Type: "note", Title: "本周复盘", Content: "## 完成\n- 客户沟通", Tags: "复盘"},
		{Type: "todo", Text: "", Due: ""},              // 空文本：失败
		{Type: "todo", Text: "坏时间", Due: "2026/10/26"}, // 非法时间：失败
		{Type: "unknown", Text: "不支持的动作"},              // 未知类型：失败
	}
	r, err := svc.NotesAIApply(actions)
	if err != nil {
		t.Fatalf("NotesAIApply: %v", err)
	}
	if got := r["applied"]; got != 5 {
		t.Fatalf("applied = %v, want 5（results=%+v）", got, r["results"])
	}
	if got := r["failed"]; got != 3 {
		t.Fatalf("failed = %v, want 3（results=%+v）", got, r["results"])
	}

	// 两条无目标待办应合并进同一篇「待办清单」笔记
	list, _ := st.List("待办清单", "", "all")
	if len(list) != 1 {
		t.Fatalf("合并笔记数 = %d, want 1", len(list))
	}
	merged, _ := st.Get(list[0].ID)
	if !strings.Contains(merged.Content, "打电话给客户") || !strings.Contains(merged.Content, "整理合同") {
		t.Fatalf("合并内容不符:\n%s", merged.Content)
	}
	if !strings.Contains(merged.Content, "@2026-10-26 10:00") || !strings.Contains(merged.Content, "@2026-10-26 09:00") {
		t.Fatalf("到期 token 不符:\n%s", merged.Content)
	}

	// 日程落库
	evs, _ := st.EventList("2026-10-27", "2026-10-27")
	if len(evs) != 1 || evs[0].Title != "客户拜访" || evs[0].Time != "14:00" {
		t.Fatalf("日程未落库: %+v", evs)
	}

	// 改提醒：目标行 due 更新，已完成行不动
	updated, _ := st.Get(src.ID)
	if !strings.Contains(updated.Content, "交周报 @2026-10-26 18:00") {
		t.Fatalf("update_due 未生效:\n%s", updated.Content)
	}

	// 新建笔记带标签
	notes, _ := st.List("本周复盘", "", "all")
	if len(notes) != 1 || notes[0].Tags != "复盘" {
		t.Fatalf("新建笔记不符: %+v", notes)
	}
}

// TestNotesAIApplyPlanNoteFirst 拆解场景：todo 排在 note 之前也要归入计划笔记（先建 note 再执行）
func TestNotesAIApplyPlanNoteFirst(t *testing.T) {
	svc, st := newTestHost(t)

	actions := []AIAction{
		{Type: "todo", Text: "对比并预约搬家公司", Due: "2026-11-05 10:00", NoteTitle: "搬家计划"},
		{Type: "todo", Text: "预约宽带迁移", Due: "2026-11-08 09:00", NoteTitle: "搬家计划"},
		{Type: "note", Title: "搬家计划", Content: "## 时间线\n- D-14 断舍离\n", Tags: "计划"},
	}
	r, err := svc.NotesAIApply(actions)
	if err != nil {
		t.Fatalf("NotesAIApply: %v", err)
	}
	if r["applied"] != 3 || r["failed"] != 0 {
		t.Fatalf("applied=%v failed=%v（results=%+v）", r["applied"], r["failed"], r["results"])
	}
	// 结果顺序与输入一致，便于前端逐条回显
	rs := r["results"].([]notesAIActionResult)
	if len(rs) != 3 || rs[0].Type != "todo" || rs[2].Type != "note" {
		t.Fatalf("results 顺序不符: %+v", rs)
	}

	// 两条待办应追加进《搬家计划》，而不是落到「待办清单」
	list, _ := st.List("搬家计划", "", "all")
	if len(list) != 1 {
		t.Fatalf("计划笔记数 = %d, want 1", len(list))
	}
	plan, _ := st.Get(list[0].ID)
	if !strings.Contains(plan.Content, "对比并预约搬家公司") || !strings.Contains(plan.Content, "预约宽带迁移") {
		t.Fatalf("待办未归入计划笔记:\n%s", plan.Content)
	}
	if !strings.Contains(plan.Content, "@2026-11-05 10:00") {
		t.Fatalf("到期 token 缺失:\n%s", plan.Content)
	}
	if batch, _ := st.List("待办清单", "", "all"); len(batch) != 0 {
		t.Fatalf("不应再生成待办清单笔记: %+v", batch)
	}
}

// TestNotesAISystemPromptBigTaskRule 系统提示词必须包含大任务拆解规则（防止回退成「只记一条同名待办」）
func TestNotesAISystemPromptBigTaskRule(t *testing.T) {
	svc, _ := newTestHost(t)
	prompt, err := svc.buildNotesAISystemPrompt("")
	if err != nil {
		t.Fatalf("buildNotesAISystemPrompt: %v", err)
	}
	for _, want := range []string{"大任务", "禁止只生成一条与用户原话同名的待办", "搬家计划", "note_title"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("提示词缺少规则片段 %q", want)
		}
	}
}
