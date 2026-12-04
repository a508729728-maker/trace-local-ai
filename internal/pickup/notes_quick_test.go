package pickup

import (
	"strings"
	"testing"
)

// TestParseQuickReplyAndSanitize 覆盖模型输出解析、字段清洗与数量上限
func TestParseQuickReplyAndSanitize(t *testing.T) {
	raw := "```json\n" + `{"reply":"拆成几件小事","plans":[
		{"kind":"compound","title":"@2026-11-01 明天搬家 !高","due":"2026-11-01T09:00","priority":"P0",
		 "memo":"带钥匙","subtasks":[{"text":"预约搬家公司","due":"2026-10-28"},{"text":"","due":""}],
		 "reminders":[{"text":"前一晚打包","due":"2026-10-31 20:00"},{"text":"无时间提醒","due":"明天"}],
		 "suggestions":[]},
		{"kind":"atomic","title":"取快递","subtasks":[{"text":"不该保留"}]}
	]}` + "\n```"

	reply, plans, err := parseQuickReply(raw)
	if err != nil {
		t.Fatalf("parseQuickReply: %v", err)
	}
	if reply != "拆成几件小事" || len(plans) != 2 {
		t.Fatalf("reply/plans 不符: %q %d", reply, len(plans))
	}

	got := sanitizeQuickPlans(plans, "n1", "当前笔记")
	if len(got) != 2 {
		t.Fatalf("sanitize 后卡片数 = %d, want 2", len(got))
	}
	c := got[0]
	if c.Kind != "compound" || c.Title != "明天搬家" {
		t.Fatalf("复合卡片清理不符: kind=%q title=%q", c.Kind, c.Title)
	}
	if c.Due != "2026-11-01 09:00" {
		t.Fatalf("due 归一化不符: %q", c.Due)
	}
	if c.Priority != "" { // P0 不在允许范围，应丢弃而不是瞎映射
		t.Fatalf("非法优先级应被丢弃, got %q", c.Priority)
	}
	if len(c.Subtasks) != 1 || c.Subtasks[0].Due != "2026-10-28 09:00" {
		t.Fatalf("子任务清洗不符: %+v", c.Subtasks)
	}
	if len(c.Reminders) != 1 || c.Reminders[0].Due != "2026-10-31 20:00" {
		t.Fatalf("无时间的提醒应被丢弃: %+v", c.Reminders)
	}
	if len(c.Suggestions) != 4 {
		t.Fatalf("空 suggestions 应补默认值, got %+v", c.Suggestions)
	}
	if c.NoteID != "n1" || c.NoteTitle != "当前笔记" {
		t.Fatalf("绑定笔记未补齐: %q %q", c.NoteID, c.NoteTitle)
	}
	if len(got[1].Subtasks) != 0 {
		t.Fatalf("原子任务不应保留子任务: %+v", got[1].Subtasks)
	}
}

// TestNotesAIQuickApplyCompound 复合任务落库：主任务+子任务+注意事项进笔记，提醒进日程
func TestNotesAIQuickApplyCompound(t *testing.T) {
	svc, st := newTestHost(t)
	note, err := st.Create("生活", "- [ ] 已有事项\n", "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	plans := []AIQuickPlan{{
		Kind:     "compound",
		Title:    "搬家",
		Due:      "2026-11-01 09:00",
		Priority: "高",
		Memo:     "带钥匙\n提前断水断电",
		Subtasks: []AIQuickSub{
			{Text: "预约搬家公司", Due: "2026-10-28 10:00"},
			{Text: "跳过项", Skip: true},
		},
		Reminders: []AIQuickReminder{{Text: "前一晚打包", Due: "2026-10-31 20:00"}},
		NoteID:    note.ID,
	}}

	r, err := svc.NotesAIQuickApply(plans)
	if err != nil {
		t.Fatalf("NotesAIQuickApply: %v", err)
	}
	if r["applied"] != 1 || r["failed"] != 0 || r["todos"] != 2 || r["events"] != 1 {
		t.Fatalf("统计不符: applied=%v failed=%v todos=%v events=%v",
			r["applied"], r["failed"], r["todos"], r["events"])
	}
	if r["first_note_id"] != note.ID {
		t.Fatalf("first_note_id = %v, want %s", r["first_note_id"], note.ID)
	}

	got, _ := st.Get(note.ID)
	for _, want := range []string{
		"- [ ] 搬家 !高 @2026-11-01 09:00",
		"- [ ] 预约搬家公司 @2026-10-28 10:00",
		"### 注意事项 · 搬家",
		"- 带钥匙",
		"- 提前断水断电",
	} {
		if !strings.Contains(got.Content, want) {
			t.Fatalf("笔记缺少片段 %q:\n%s", want, got.Content)
		}
	}
	if strings.Contains(got.Content, "跳过项") {
		t.Fatalf("skip 的子任务不应落库:\n%s", got.Content)
	}

	evs, err := st.EventList("2026-10-31", "2026-10-31")
	if err != nil || len(evs) != 1 {
		t.Fatalf("日程未创建: %v %+v", err, evs)
	}
	if evs[0].Title != "前一晚打包" || evs[0].Time != "20:00" || evs[0].NoteID != note.ID {
		t.Fatalf("日程字段不符: %+v", evs[0])
	}

	// 优先级与到期 token 也要能被待办聚合解析出来
	todos, _ := st.TodoList(false)
	var found bool
	for _, it := range todos {
		if stripTodoTokens(it.Text) == "搬家" {
			found = true
			if it.Priority != "高" || it.Due != "2026-11-01 09:00" {
				t.Fatalf("待办 token 解析不符: priority=%q due=%q", it.Priority, it.Due)
			}
		}
	}
	if !found {
		t.Fatalf("待办聚合里找不到新任务")
	}
}

// TestNotesAIQuickApplyCollapsedAndBatch 收起子任务只存主任务；未绑定笔记时合并到同一篇待办清单
func TestNotesAIQuickApplyCollapsedAndBatch(t *testing.T) {
	svc, st := newTestHost(t)

	plans := []AIQuickPlan{
		{Kind: "compound", Title: "旅行", Collapsed: true, Subtasks: []AIQuickSub{{Text: "收拾行李"}}},
		{Kind: "atomic", Title: "取快递", Due: "2026-11-02"},
	}
	r, err := svc.NotesAIQuickApply(plans)
	if err != nil {
		t.Fatalf("NotesAIQuickApply: %v", err)
	}
	if r["applied"] != 2 || r["todos"] != 2 {
		t.Fatalf("统计不符: applied=%v todos=%v", r["applied"], r["todos"])
	}

	list, _ := st.List("待办清单", "", "all")
	if len(list) != 1 {
		t.Fatalf("未绑定笔记应只生成一篇待办清单, got %d", len(list))
	}
	content := list[0].Content
	if !strings.Contains(content, "- [ ] 旅行") || !strings.Contains(content, "- [ ] 取快递 @2026-11-02 09:00") {
		t.Fatalf("待办清单内容不符:\n%s", content)
	}
	if strings.Contains(content, "收拾行李") {
		t.Fatalf("collapsed 后不应写入子任务:\n%s", content)
	}
}
