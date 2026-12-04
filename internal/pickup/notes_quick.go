package pickup

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ==================== 模式B：沉浸式一句话快速录入 ====================
// 与侧边 AI 助手（notes_ai.go）共用同一个大模型解析链，但协议不同：
//   - 输入是一句话，输出是「待办计划卡片」（plan），1 张卡 = 1 个主任务 + 可选子任务/提醒/备忘；
//   - 卡片由前端就地编辑，用户点「确认添加」后才调用 NotesAIQuickApply 落库（不做静默写入）；
//   - 不累积对话历史：每次解析都是独立请求，仅通过 prev 参数携带当前卡片做「追加指令」。
// 落库映射：
//   - 主任务 / 子任务 → 待办复选框行（行内 !优先级 与 @到期 token，见 notes.go）
//   - 提醒节点 → events 表 + 提醒调度器扫描（notes_todo_reminder.go）
//   - 注意事项 → 追加到绑定笔记的「注意事项」小节（静态备忘，不参与提醒）

// AIQuickSub 子任务（复合任务自动拆解出的前置事项）
type AIQuickSub struct {
	Text string `json:"text"`
	Due  string `json:"due"`
	Skip bool   `json:"skip"` // 前端取消勾选后置 true，落库时跳过
}

// AIQuickReminder 定时提醒节点（落库为日程）
type AIQuickReminder struct {
	Text string `json:"text"`
	Due  string `json:"due"` // YYYY-MM-DD HH:MM
}

// AIQuickPlan 一张待办计划卡片
type AIQuickPlan struct {
	Kind        string            `json:"kind"`     // atomic | compound
	Title       string            `json:"title"`    // 主任务
	Due         string            `json:"due"`      // YYYY-MM-DD HH:MM；空=时间待定
	Priority    string            `json:"priority"` // 高/中/低；空=不设
	Memo        string            `json:"memo"`     // 静态注意事项（换行分隔）
	Subtasks    []AIQuickSub      `json:"subtasks"`
	Reminders   []AIQuickReminder `json:"reminders"`
	NoteID      string            `json:"note_id"` // 绑定笔记；空=不绑定（落到待办清单）
	NoteTitle   string            `json:"note_title"`
	Suggestions []string          `json:"suggestions"` // 前端动态推荐指令
	Collapsed   bool              `json:"collapsed"`   // 收起子任务，仅保存主任务
}

const (
	quickMaxPlans    = 3
	quickMaxSubtasks = 10
	quickMaxRemind   = 6
	quickMaxSuggest  = 4
)

// NotesAIQuickParse 解析一句话 → 待办计划卡片。
// prevJSON 为当前卡片 JSON（继续调整时传入），模型在此基础上修改；为空表示首次解析。
func (s *HostService) NotesAIQuickParse(text, noteID, prevJSON string) (map[string]interface{}, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, fmt.Errorf("请输入内容")
	}
	cfg := s.rt.ResolveNotesLLM()
	if cfg == nil {
		return nil, fmt.Errorf("%s", s.rt.notesLLMHint())
	}
	system, err := s.buildQuickParsePrompt(noteID)
	if err != nil {
		return nil, err
	}

	userMsg := text
	if strings.TrimSpace(prevJSON) != "" {
		userMsg = "【当前卡片】\n" + strings.TrimSpace(prevJSON) +
			"\n\n【用户的新要求】\n" + text + "\n\n请在此基础上修改，并输出完整的 plans。"
	}

	start := time.Now()
	raw, err := newNavAIClient(cfg).chatOnce(system, userMsg)
	if err != nil {
		s.rt.logWarnf("[NotesQuick] parse failed: model=%s err=%v", cfg.Model, err)
		return nil, fmt.Errorf("AI 请求失败：%w", err)
	}
	reply, plans, err := parseQuickReply(raw)
	if err != nil {
		s.rt.logWarnf("[NotesQuick] parse json failed: %v raw=%.300s", err, raw)
		return map[string]interface{}{
			"reply":  strings.TrimSpace(raw),
			"plans":  []AIQuickPlan{},
			"model":  cfg.Model,
			"parsed": false,
		}, nil
	}

	// 绑定笔记标题由系统补充（模型不输出），供前端卡片展示
	boundTitle := ""
	if noteID != "" {
		if st, err := s.notesStore(); err == nil {
			if item, err := st.Get(noteID); err == nil && item != nil {
				boundTitle = item.Title
			}
		}
	}
	plans = sanitizeQuickPlans(plans, noteID, boundTitle)
	if reply == "" {
		if len(plans) == 0 {
			reply = "当前仅支持录入计划待办，请前往 AI 助手面板进行提问"
		} else {
			reply = "已整理成 " + fmt.Sprint(len(plans)) + " 张卡片，确认后才会写入。"
		}
	}
	s.rt.logInfof("[NotesQuick] parse ok: model=%s took=%s plans=%d", cfg.Model, time.Since(start).Round(time.Millisecond), len(plans))
	return map[string]interface{}{
		"reply":  reply,
		"plans":  plans,
		"model":  cfg.Model,
		"parsed": true,
	}, nil
}

// buildQuickParsePrompt 模式B 专用提示词：只做解析，不闲聊；含原子/复合判定与拆解边界
func (s *HostService) buildQuickParsePrompt(noteID string) (string, error) {
	st, err := s.notesStore()
	if err != nil {
		return "", err
	}
	now := time.Now()
	var sb strings.Builder
	sb.WriteString("你是桌面笔记插件的「快速待办录入」解析器：把用户的一句话解析成待办计划卡片。\n")
	fmt.Fprintf(&sb, "当前时间：%s（%s）\n\n", now.Format("2006-01-02 15:04"), weekdayCN(now))

	if noteID != "" {
		if item, err := st.Get(noteID); err == nil && item != nil {
			fmt.Fprintf(&sb, "【当前打开的笔记】%s（待办默认会写入这里）\n\n", item.Title)
		}
	}
	if todos, err := st.TodoList(false); err == nil && len(todos) > 0 {
		sb.WriteString("【已有未完成待办】（避免重复创建）\n")
		for i, t := range todos {
			if i >= 15 {
				sb.WriteString("…（其余省略）\n")
				break
			}
			fmt.Fprintf(&sb, "- %s\n", stripTodoTokens(t.Text))
		}
		sb.WriteString("\n")
	}
	from := now.Format("2006-01-02")
	to := now.AddDate(0, 0, 7).Format("2006-01-02")
	if evs, err := st.EventList(from, to); err == nil && len(evs) > 0 {
		sb.WriteString("【近期日程】\n")
		for _, e := range evs {
			tm := "全天"
			if e.Time != "" {
				tm = e.Time
			}
			fmt.Fprintf(&sb, "- %s %s %s\n", e.Date, tm, e.Title)
		}
		sb.WriteString("\n")
	}

	sb.WriteString(`【你的角色】
你是「快速录入弹窗」的专属待办结构化助手：只把用户输入的自然语言计划，整理成下面固定结构的待办预览。
不闲聊、不解释、不输出 Markdown 标题、不输出表情符号，只产出结构化内容。

【用户期望】
1. 自动区分任务类型：原子任务 / 复合任务；复合任务才拆解有管理价值的前置子任务，原子任务默认不拆。
2. 两种备注严格分开：
   - 注意事项（memo）：纯静态备忘文本，写入笔记，不生成定时提醒；
   - 提醒节点（reminders）：必须绑定明确时间，会进入日程提醒队列。
3. 子任务也支持独立时间；识别原文里隐含的前置准备、风险与需要跟进的事项。
4. 时间模糊时标记为待定（due 留空），禁止编造时间。
5. 输出贴合卡片展示：分组明确、字段不串、方便用户二次编辑。

【输出要求】
只输出一个 JSON 对象（不要代码围栏、不要 JSON 以外的任何文字）：
{"reply":"一句话说明你怎么理解（≤40 字）","plans":[]}
plans 每项字段：
- kind: "atomic"（原子任务）| "compound"（复合任务）
- title: 主任务，动词开头，去掉时间与语气词
- due: "YYYY-MM-DD HH:MM"；时间不明确就留空（前端显示【时间待定】），禁止编造
- priority: "高" | "中" | "低"（按紧急与重要程度推断）
- memo: 静态注意事项，一行一条；需要到点提醒的内容不要放这里
- subtasks: [{"text":"","due":""}]，仅 compound 且确实需要前置准备时给出
- reminders: [{"text":"","due":"YYYY-MM-DD HH:MM"}]，需要到点提醒的节点，必须有时间
- suggestions: 针对本任务建议用户下一步可点的短指令（≤4 条），例如「追加前置提醒」「拆成多天任务」「增加预算备注」「取消绑定笔记」

【原子 / 复合判定】
- 原子任务：单一动作、短时、无前置准备链（取快递、交电费、给客户打电话、提交报表）→ 不生成 subtasks。
- 复合任务：满足以下任意 2 条 → 自动拆解：
  1) 出行类（旅行、自驾、出差、去外地办事）
  2) 项目类（搬家、装修、活动筹备、面试、拍摄）
  3) 隐含多件前置准备（收拾东西、预约、采购、确认证件）
  4) 跨时段 / 跨多天
  5) 动词是一个大事件而不是单一动作
- 拆解边界：只拆【需要单独提醒、容易遗忘、有风险】的前置事项（核对证件车票、收拾行李、确认预订、预约上门），
  不拆刷牙、吃饭、起床这类本能微动作；子任务 3~8 条为宜。

【边界与禁忌（强制）】
- 禁止输出额外闲聊、总结、推荐话术；
- 禁止无限拆解细碎动作，子任务只保留需要跟踪、容易遗忘的事项；
- 不要把手动备忘塞进 reminders，也不要给 memo 带上触发时间；
- 不要脑补无关的子任务或提醒，拆解只能基于用户原文合理延伸；
- 原子任务允许 subtasks 为空数组；
- 一句话里有多个互不相关的事 → 多条 plans（最多 3 条）；同一件大事的前置准备不要拆成多张卡；
- 复合任务的时间线用 reminders 表达（例如出发前一晚提醒收拾行李、出发前 1 小时提醒出门）；
- 用户不是要录入计划（闲聊、提问、感慨）→ plans 为空数组，reply 固定为「当前仅支持录入计划待办，请前往 AI 助手面板进行提问」；
- 用户在已有卡片上追加要求（增加提醒、增加备注、改时间）→ 只在原有结构上修改，结构保持不变，不要新增无关卡片；
- 不要输出 note_id / note_title，绑定笔记由系统处理；
- reply 用纯文本，不用 Markdown 标记。`)
	return sb.String(), nil
}

// parseQuickReply 解析模型输出（剥围栏 + 取首尾花括号），失败返回 error 由调用方降级
func parseQuickReply(raw string) (string, []AIQuickPlan, error) {
	cleaned := strings.TrimSpace(raw)
	lo, hi := strings.Index(cleaned, "{"), strings.LastIndex(cleaned, "}")
	if lo < 0 || hi <= lo {
		return "", nil, fmt.Errorf("未找到 JSON 对象")
	}
	var out struct {
		Reply string        `json:"reply"`
		Plans []AIQuickPlan `json:"plans"`
	}
	if err := json.Unmarshal([]byte(cleaned[lo:hi+1]), &out); err != nil {
		return "", nil, err
	}
	return strings.TrimSpace(out.Reply), out.Plans, nil
}

// sanitizeQuickPlans 收敛模型输出：数量上限、字段校验、时间归一化、补齐绑定笔记与推荐指令
func sanitizeQuickPlans(in []AIQuickPlan, noteID, noteTitle string) []AIQuickPlan {
	out := make([]AIQuickPlan, 0, len(in))
	for _, p := range in {
		p.Title = cleanQuickText(p.Title)
		if p.Title == "" {
			continue
		}
		if len(out) >= quickMaxPlans {
			break
		}
		kind := strings.ToLower(strings.TrimSpace(p.Kind))
		p.Kind = "atomic"
		if kind == "compound" {
			p.Kind = "compound"
		}
		p.Priority = normalizeQuickPriority(p.Priority)
		p.Due = normalizeQuickDue(p.Due)
		p.Memo = strings.TrimSpace(p.Memo)
		if rs := []rune(p.Memo); len(rs) > 500 {
			p.Memo = string(rs[:500])
		}

		// 原子任务不展示子任务（模型偶尔仍会给）
		if p.Kind == "atomic" {
			p.Subtasks = nil
		} else {
			subs := make([]AIQuickSub, 0, len(p.Subtasks))
			for _, sub := range p.Subtasks {
				sub.Text = cleanQuickText(sub.Text)
				if sub.Text == "" {
					continue
				}
				sub.Due = normalizeQuickDue(sub.Due)
				subs = append(subs, sub)
				if len(subs) >= quickMaxSubtasks {
					break
				}
			}
			p.Subtasks = subs
		}

		rems := make([]AIQuickReminder, 0, len(p.Reminders))
		for _, r := range p.Reminders {
			r.Text = cleanQuickText(r.Text)
			r.Due = normalizeQuickDue(r.Due)
			if r.Text == "" || r.Due == "" { // 提醒必须有明确时间，否则丢弃
				continue
			}
			rems = append(rems, r)
			if len(rems) >= quickMaxRemind {
				break
			}
		}
		p.Reminders = rems

		su := make([]string, 0, quickMaxSuggest)
		for _, x := range p.Suggestions {
			x = strings.TrimSpace(x)
			if x == "" {
				continue
			}
			su = append(su, x)
			if len(su) >= quickMaxSuggest {
				break
			}
		}
		if len(su) == 0 {
			if p.Kind == "compound" {
				su = []string{"追加前置提醒", "拆成多天任务", "增加预算备注", "取消绑定笔记"}
			} else {
				su = []string{"手动拆解任务", "追加前置提醒", "设置循环", "取消绑定笔记"}
			}
		}
		p.Suggestions = su

		// 绑定笔记由系统填写（前端可切换），模型不输出
		p.NoteID, p.NoteTitle = "", ""
		if noteID != "" {
			p.NoteID, p.NoteTitle = noteID, noteTitle
		}
		out = append(out, p)
	}
	return out
}

// cleanQuickText 去掉文本里残留的 @到期 / !优先级 token 与多余空白
func cleanQuickText(s string) string {
	s = todoPriorityRe.ReplaceAllString(s, "")
	s = todoDueRe.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

// normalizeQuickPriority 只接受 高/中/低；其他值（含 P0/P1）返回空
func normalizeQuickPriority(s string) string {
	switch strings.TrimSpace(s) {
	case "高", "中", "低":
		return strings.TrimSpace(s)
	}
	return ""
}

// normalizeQuickDue 归一化时间；非法或模糊（"明天上午"）一律返回空串=待定，不阻断落库
func normalizeQuickDue(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	// 兼容 datetime-local 的 "YYYY-MM-DDTHH:MM"
	s = strings.Replace(s, "T", " ", 1)
	if v, err := normalizeTodoDue(s); err == nil {
		return v
	}
	return ""
}

// AIQuickApplyResult 单张卡片的落库结果
type AIQuickApplyResult struct {
	Index     int    `json:"index"`
	OK        bool   `json:"ok"`
	Message   string `json:"message"`
	NoteID    string `json:"note_id"`
	NoteTitle string `json:"note_title"`
	Todos     int    `json:"todos"`
	Events    int    `json:"events"`
}

// NotesAIQuickApply 把用户确认后的卡片批量落库：
// 主任务/子任务 → 待办行；提醒 → 日程；注意事项 → 绑定笔记的注意事项小节。
func (s *HostService) NotesAIQuickApply(plans []AIQuickPlan) (map[string]interface{}, error) {
	st, err := s.notesStore()
	if err != nil {
		return nil, err
	}
	if len(plans) == 0 {
		return nil, fmt.Errorf("没有要添加的内容")
	}
	if len(plans) > quickMaxPlans {
		return nil, fmt.Errorf("单次最多添加 %d 张卡片", quickMaxPlans)
	}

	var batch *NoteItem // 未绑定笔记时共用的「待办清单」笔记
	results := make([]AIQuickApplyResult, 0, len(plans))
	applied, failed, totalTodos, totalEvents := 0, 0, 0, 0
	firstNoteID := ""

	for i, p := range plans {
		res := AIQuickApplyResult{Index: i}
		target, terr := s.resolveAITargetNote(st, AIAction{NoteID: p.NoteID, NoteTitle: p.NoteTitle})
		if terr != nil {
			res.Message = terr.Error()
			failed++
			results = append(results, res)
			continue
		}
		if target == nil {
			if batch == nil {
				item, cerr := st.Create("待办清单 "+time.Now().Format("01-02"), "", "AI整理")
				if cerr != nil {
					res.Message = cerr.Error()
					failed++
					results = append(results, res)
					continue
				}
				batch = item
			}
			target = batch
		}

		title := cleanQuickText(p.Title)
		if title == "" {
			res.Message = "主任务为空"
			failed++
			results = append(results, res)
			continue
		}
		due := normalizeQuickDue(p.Due)
		title = title + priorityToken(p.Priority)
		if due != "" {
			title += " @" + due
		}

		lines := []string{"- [ ] " + title}
		if p.Kind == "compound" && !p.Collapsed {
			for _, sub := range p.Subtasks {
				if sub.Skip {
					continue
				}
				text := cleanQuickText(sub.Text)
				if text == "" {
					continue
				}
				if d := normalizeQuickDue(sub.Due); d != "" {
					text += " @" + d
				}
				lines = append(lines, "- [ ] "+text)
			}
		}
		if memo := quickMemoBlock(p.Title, p.Memo); memo != "" && !strings.Contains(target.Content, memo) {
			if len(lines) > 0 {
				lines = append(lines, "")
			}
			lines = append(lines, memo)
		}

		if err := s.appendNoteLines(target, lines); err != nil {
			res.Message = err.Error()
			failed++
			results = append(results, res)
			continue
		}
		res.OK = true
		res.NoteID, res.NoteTitle = target.ID, target.Title
		res.Todos = countTodoLines(lines)
		totalTodos += res.Todos
		if firstNoteID == "" {
			firstNoteID = target.ID
		}

		// 提醒节点 → 日程（提醒调度器会扫描 events，见 notes_todo_reminder.go）
		for _, r := range p.Reminders {
			d := normalizeQuickDue(r.Due)
			if d == "" {
				continue
			}
			date, tm := splitDueDateTime(d)
			if _, err := st.EventCreate(cleanQuickText(r.Text), date, tm, "", p.Title, target.ID); err != nil {
				res.Message = "部分提醒创建失败：" + err.Error()
				continue
			}
			res.Events++
			totalEvents++
		}
		res.Message = fmt.Sprintf("已添加 %d 条待办、%d 个提醒 → 《%s》", res.Todos, res.Events, target.Title)
		applied++
		results = append(results, res)
	}

	s.rt.logInfof("[NotesQuick] apply done: plans=%d applied=%d failed=%d todos=%d events=%d",
		len(plans), applied, failed, totalTodos, totalEvents)
	return map[string]interface{}{
		"applied":       applied,
		"failed":        failed,
		"todos":         totalTodos,
		"events":        totalEvents,
		"results":       results,
		"first_note_id": firstNoteID,
	}, nil
}

// appendNoteLines 把若干行追加到笔记末尾并落盘（一次保存，避免多次触发知识库同步）
func (s *HostService) appendNoteLines(target *NoteItem, lines []string) error {
	if target == nil || len(lines) == 0 {
		return fmt.Errorf("目标笔记为空")
	}
	content := strings.TrimRight(target.Content, "\n")
	if content != "" {
		content += "\n"
	}
	content += strings.Join(lines, "\n") + "\n"
	if err := s.NotesSave(target.ID, target.Title, content, target.Tags); err != nil {
		return err
	}
	target.Content = content
	return nil
}

// priorityToken 把优先级转成行内 token；空优先级返回空串
func priorityToken(p string) string {
	if p = normalizeQuickPriority(p); p == "" {
		return ""
	}
	return " !" + p
}

// quickMemoBlock 生成注意事项小节；memo 为空返回空串
func quickMemoBlock(title, memo string) string {
	memo = strings.TrimSpace(memo)
	if memo == "" {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "### 注意事项 · %s\n", cleanQuickText(title))
	for _, line := range strings.Split(memo, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "- ") {
			line = "- " + line
		}
		sb.WriteString(line + "\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

// countTodoLines 统计新增的待办行数（不含备忘与空行）
func countTodoLines(lines []string) int {
	n := 0
	for _, line := range lines {
		if strings.HasPrefix(line, "- [ ] ") {
			n++
		}
	}
	return n
}

// splitDueDateTime 拆分 "YYYY-MM-DD HH:MM" → ("YYYY-MM-DD","HH:MM")
func splitDueDateTime(due string) (string, string) {
	parts := strings.SplitN(due, " ", 2)
	if len(parts) == 2 {
		return parts[0], parts[1]
	}
	return due, ""
}
