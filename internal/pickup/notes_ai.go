package pickup

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ==================== 笔记 AI 助手（聊天 + 动作） ====================
// 大模型来源：主程序「设置 → 大模型」已配置的模型（RPC 优先、配置文件降级），
// 与网址导航 AI 分类同一条解析链（见 nav_ai.go），不额外要求用户配置 Key。
// 交互协议：单轮请求返回严格 JSON，reply 为自然语言回复、actions 为待执行动作；
// 动作一律先回给前端预览，用户点「确认应用」后才落库（不做静默写入）。

// AIAction AI 建议执行的一个动作
type AIAction struct {
	Type      string `json:"type"`       // todo | event | note | update_due
	Text      string `json:"text"`       // todo/update_due：待办文本
	Title     string `json:"title"`      // event/note：标题
	Content   string `json:"content"`    // note：正文
	Tags      string `json:"tags"`       // note：标签
	Due       string `json:"due"`        // todo/update_due：YYYY-MM-DD HH:MM
	Date      string `json:"date"`       // event：YYYY-MM-DD
	Time      string `json:"time"`       // event：HH:MM
	EndTime   string `json:"end_time"`   // event：HH:MM
	Note      string `json:"note"`       // event：备注
	NoteID    string `json:"note_id"`    // 目标笔记 ID（可空）
	NoteTitle string `json:"note_title"` // 目标笔记标题（按标题匹配，可空）
}

// notesAIActionResult 单个动作的执行结果
type notesAIActionResult struct {
	Type    string `json:"type"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

// notesAIMaxActions 单次最多接受的动作数（防模型失控生成上百条）
const notesAIMaxActions = 20

// ResolveNotesLLM 解析笔记可用的大模型配置；未配置返回 nil。
// 独立裸跑没有主程序配置，改读插件本地 plugin_config/llm_local.json（设置 → 模型配置）。
func (r *Runtime) ResolveNotesLLM() *NavLLMConfig {
	if r.Standalone {
		return r.loadNotesLocalLLM()
	}
	return r.resolveNavLLMConfig("")
}

// NotesAIStatus 查询 AI 可用性（前端决定是否展示 AI 入口/提示去主程序配置）
func (s *HostService) NotesAIStatus() map[string]interface{} {
	cfg := s.rt.ResolveNotesLLM()
	if cfg == nil {
		return map[string]interface{}{
			"available":  false,
			"message":    s.rt.notesLLMHint(),
			"standalone": s.rt.Standalone,
		}
	}
	return map[string]interface{}{
		"available":  true,
		"model":      cfg.Model,
		"source":     cfg.Source,
		"standalone": s.rt.Standalone,
	}
}

// NotesAIChat 发送一条消息，返回 {reply, actions}。
// note_id 非空时把当前笔记内容一并作为上下文（便于「把这篇文章拆成任务」类指令）。
func (s *HostService) NotesAIChat(message, noteID string) (map[string]interface{}, error) {
	message = strings.TrimSpace(message)
	if message == "" {
		return nil, fmt.Errorf("消息不能为空")
	}
	cfg := s.rt.ResolveNotesLLM()
	if cfg == nil {
		return nil, fmt.Errorf("%s", s.rt.notesLLMHint())
	}
	system, err := s.buildNotesAISystemPrompt(noteID)
	if err != nil {
		return nil, err
	}

	start := time.Now()
	raw, err := newNavAIClient(cfg).chatOnce(system, message)
	if err != nil {
		s.rt.logWarnf("[NotesAI] chat failed: model=%s err=%v", cfg.Model, err)
		return nil, fmt.Errorf("AI 请求失败：%w", err)
	}
	reply, actions, err := parseNotesAIReply(raw)
	if err != nil {
		s.rt.logWarnf("[NotesAI] parse reply failed: %v raw=%.300s", err, raw)
		// 解析失败时退化为纯文本回复，不阻断对话
		return map[string]interface{}{
			"reply":   strings.TrimSpace(raw),
			"actions": []AIAction{},
		}, nil
	}
	if len(actions) > notesAIMaxActions {
		actions = actions[:notesAIMaxActions]
	}
	s.rt.logInfof("[NotesAI] chat ok: model=%s took=%s actions=%d", cfg.Model, time.Since(start).Round(time.Millisecond), len(actions))
	return map[string]interface{}{"reply": reply, "actions": actions}, nil
}

// buildNotesAISystemPrompt 组装上下文 + 输出契约。
// 控制体积：待办最多 30 条、日程 14 天、当前笔记正文 1500 字。
func (s *HostService) buildNotesAISystemPrompt(noteID string) (string, error) {
	st, err := s.notesStore()
	if err != nil {
		return "", err
	}
	now := time.Now()
	var sb strings.Builder
	sb.WriteString("你是「合橱瑰·寻迹」桌面笔记插件里的 AI 助手，帮助用户管理待办、日程、备忘录与复盘。\n")
	fmt.Fprintf(&sb, "当前时间：%s（%s）\n\n", now.Format("2006-01-02 15:04"), weekdayCN(now))
	sb.WriteString("分工：单条计划录入更适合「快速录入」（Ctrl+Shift+Space）；用户已在对话里直接说出的录入需求照常执行，但回复保持简短，不额外展开建议。\n\n")

	// 未完成待办
	if todos, err := st.TodoList(false); err == nil && len(todos) > 0 {
		sb.WriteString("【当前未完成待办】\n")
		n := 0
		for _, t := range todos {
			if n >= 30 {
				sb.WriteString("…（其余省略）\n")
				break
			}
			due := "未设时间"
			if t.Due != "" {
				due = t.Due
			}
			fmt.Fprintf(&sb, "- [note_id=%s] %s（%s｜来自《%s》）\n", t.NoteID, t.Text, due, t.NoteTitle)
			n++
		}
		sb.WriteString("\n")
	}

	// 未来 14 天日程
	from := now.Format("2006-01-02")
	to := now.AddDate(0, 0, 14).Format("2006-01-02")
	if evs, err := st.EventList(from, to); err == nil && len(evs) > 0 {
		sb.WriteString("【近期日程】\n")
		for _, e := range evs {
			tm := "全天"
			if e.Time != "" {
				tm = e.Time
			}
			fmt.Fprintf(&sb, "- [id=%s] %s %s %s\n", e.ID, e.Date, tm, e.Title)
		}
		sb.WriteString("\n")
	}

	// 当前打开笔记
	if noteID != "" {
		if item, err := st.Get(noteID); err == nil && item != nil {
			body := item.Content
			if rs := []rune(body); len(rs) > 1500 {
				body = string(rs[:1500]) + "\n…（正文过长已截断）"
			}
			fmt.Fprintf(&sb, "【当前打开的笔记】id=%s\n标题：%s\n正文：\n%s\n\n", item.ID, item.Title, body)
		}
	}

	// 近期笔记标题：供模型定位「把上面那篇…」，同时避免重复建同名计划笔记
	if list, err := st.List("", "", "all"); err == nil && len(list) > 0 {
		sb.WriteString("【已有笔记标题】（追加待办时用 note_title 指向，勿重复创建同名笔记）\n")
		for i, item := range list {
			if i >= 20 {
				sb.WriteString("…（其余省略）\n")
				break
			}
			fmt.Fprintf(&sb, "- %s\n", item.Title)
		}
		sb.WriteString("\n")
	}

	sb.WriteString(`【输出要求】
只输出一个 JSON 对象（不要 markdown 代码围栏、不要额外文字），结构：
{"reply":"给用户看的中文回复","actions":[]}
reply 按纯文本换行排版（可用 1) 2) 3)），不要用 **加粗**、### 标题等 Markdown 标记。
actions 每项支持四种类型：
1) 创建待办：{"type":"todo","text":"待办内容","due":"2026-10-24 15:00","note_id":"","note_title":""}
   - note_id/note_title 都留空表示新建「待办清单」笔记；指定则追加到该笔记
2) 创建日程：{"type":"event","title":"日程标题","date":"2026-10-24","time":"15:00","end_time":"","note":"备注"}
3) 新建笔记：{"type":"note","title":"标题","content":"Markdown 正文","tags":"标签1,标签2"}
4) 调整已有待办时间：{"type":"update_due","note_id":"笔记ID","text":"待办原文片段","due":"2026-10-25 09:00"}

【先判断任务规模，再决定动作】
A. 大任务（搬家、装修、结婚、旅行、体检、考试、换工作、项目上线、办活动等——需要多天/多人/多物准备的目标）：
   禁止只生成一条与用户原话同名的待办（例如只说「要搬家」就只记「搬家」）。必须当成项目来拆：
   1) 一篇 note，标题「<项目>计划」，正文包含：目标与关键日期、阶段时间线（用 D-14 / D-7 / D-3 / D-1 节点）、准备物品清单（- [ ] 形式）、分阶段待办清单（- [ ] 形式）、注意事项与避坑；tags 用「计划」。
   2) 5~10 条 todo，动词开头（预约/购买/打包/通知/确认/办理/对比报价），每步应能在半天内完成或产出明确交付物；带相对当前时间推算的 due；note_title 统一写上面那篇计划笔记的标题，让它们归到同一篇里。
   3) 有明确时间点的事项（搬家当天、师傅上门、出发日、考试日）用 event；具体钟点不确定时 date 给当天、time 留空。
   4) 用户没说日期时：按常理排相对节点（如前两周开始断舍离、前 7 天预约搬家/宽带迁移、前 3 天清空冰箱、前 1 天打包贵重物品），并在 reply 末尾用一句话问 1~2 个关键问题（如搬出/搬入日期、是否请搬家公司），不要因缺信息就只回一条待办。
   5) 若【当前未完成待办】或【已有笔记标题】里已有该项目的计划笔记，不要再建新 note，直接补 todo 并把 note_title 指向已有笔记。
   示例（用户说「我要搬家」）：note「搬家计划」+ todo「对比并预约搬家公司」(D-10) + todo「预约宽带迁移」(D-7) + todo「断舍离并处理旧家具」(D-7) + todo「打包厨房与衣物」(D-3) + todo「清空冰箱并断水断电」(D-1) + todo「打包证件与贵重物品」(D-1) + event「搬家当天」+ event「旧房验房交接」。
B. 小任务（买菜、回邮件、交水费、给某人打电话）：只生成 1 条 todo，不要过度拆解。
C. 闲聊或提问：actions 留空数组。

其他规则：
- due/date/time 必须基于「当前时间」推算；无法确定时间就留空，不要编造年份或钟点。
- 复盘请求：把我的日程/待办与完成情况整理成结构化复盘，用 note 动作保存（tags 含「复盘」），reply 里给三行摘要。
- 不要创建与已有待办重复的条目；每条 todo 都要和项目相关，不要为凑数编造。
- reply 要有信息量：拆解时先说明你怎么拆的（分几个阶段/几件事），再给出下一步建议，不要只回「好的，已记录」。`)
	return sb.String(), nil
}

// weekdayCN 中文星期
func weekdayCN(t time.Time) string {
	return [...]string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}[int(t.Weekday())]
}

// parseNotesAIReply 解析模型输出：截取首个 { 到最后一个 }（不能全局剥围栏：
// note 动作的正文里可能含代码块）
func parseNotesAIReply(raw string) (string, []AIAction, error) {
	cleaned := strings.TrimSpace(raw)
	lo, hi := strings.Index(cleaned, "{"), strings.LastIndex(cleaned, "}")
	if lo < 0 || hi <= lo {
		return "", nil, fmt.Errorf("未找到 JSON 对象")
	}
	var out struct {
		Reply   string     `json:"reply"`
		Actions []AIAction `json:"actions"`
	}
	if err := json.Unmarshal([]byte(cleaned[lo:hi+1]), &out); err != nil {
		return "", nil, err
	}
	if out.Actions == nil {
		out.Actions = []AIAction{}
	}
	return strings.TrimSpace(out.Reply), out.Actions, nil
}

// NotesAIApply 批量执行用户在预览里确认过的动作；逐条执行并返回每条结果
func (s *HostService) NotesAIApply(actions []AIAction) (map[string]interface{}, error) {
	st, err := s.notesStore()
	if err != nil {
		return nil, err
	}
	if len(actions) == 0 {
		return map[string]interface{}{"applied": 0, "failed": 0, "results": []notesAIActionResult{}}, nil
	}
	if len(actions) > notesAIMaxActions {
		return nil, fmt.Errorf("单次最多执行 %d 个动作", notesAIMaxActions)
	}

	// 第一遍先建 note：拆解场景里 todo 用 note_title 指向计划笔记，
	// 若严格按确认顺序执行，todo 可能先于 note 落地而找不到目标、被迫落到「待办清单」。
	results := make([]notesAIActionResult, len(actions))
	done := make([]bool, len(actions))
	for i, a := range actions {
		if strings.TrimSpace(a.Type) != "note" {
			continue
		}
		res := notesAIActionResult{Type: a.Type}
		if _, err := st.Create(a.Title, a.Content, a.Tags); err != nil {
			res.Message = err.Error()
		} else {
			res.OK = true
			res.Message = "已创建笔记：" + a.Title
		}
		results[i] = res
		done[i] = true
	}

	// 第二遍处理其余动作；未指定目标的 todo 合并写到同一篇笔记，避免一次拆解生成十几篇笔记
	var batchNote *NoteItem
	applied, failed := 0, 0
	for i, a := range actions {
		if done[i] {
			if results[i].OK {
				applied++
			} else {
				failed++
			}
			continue
		}
		res := notesAIActionResult{Type: a.Type}
		var err error
		switch strings.TrimSpace(a.Type) {
		case "todo":
			batchNote, err = s.applyAITodo(st, a, batchNote)
			res.Message = "已创建待办：" + strings.TrimSpace(a.Text)
		case "event":
			_, err = st.EventCreate(a.Title, a.Date, a.Time, a.EndTime, a.Note, a.NoteID)
			res.Message = fmt.Sprintf("已创建日程：%s %s %s", a.Date, a.Time, a.Title)
		case "update_due":
			err = s.applyAIUpdateDue(st, a)
			res.Message = fmt.Sprintf("已调整提醒时间：%s → %s", a.Text, a.Due)
		default:
			err = fmt.Errorf("不支持的动作类型：%s", a.Type)
		}
		if err != nil {
			res.OK = false
			res.Message = err.Error()
			failed++
		} else {
			res.OK = true
			applied++
		}
		results[i] = res
	}
	s.rt.logInfof("[NotesAI] apply done: applied=%d failed=%d", applied, failed)
	return map[string]interface{}{"applied": applied, "failed": failed, "results": results}, nil
}

// applyAITodo 创建/追加待办；未指定目标时复用 batchNote（首条创建，后续追加）
func (s *HostService) applyAITodo(st *NotesStore, a AIAction, batchNote *NoteItem) (*NoteItem, error) {
	text := strings.TrimSpace(a.Text)
	if text == "" {
		return batchNote, fmt.Errorf("待办内容为空")
	}
	due, err := normalizeTodoDue(a.Due)
	if err != nil {
		return batchNote, err
	}
	line := "- [ ] " + text
	if due != "" {
		line += " @" + due
	}

	target, err := s.resolveAITargetNote(st, a)
	if err != nil {
		return batchNote, err
	}
	if target == nil {
		if batchNote == nil {
			item, cerr := st.Create("待办清单 "+time.Now().Format("01-02"), line+"\n", "AI整理")
			if cerr != nil {
				return batchNote, cerr
			}
			return item, nil
		}
		target = batchNote
	}

	content := strings.TrimRight(target.Content, "\n")
	if content != "" {
		content += "\n"
	}
	content += line + "\n"
	if err := s.NotesSave(target.ID, target.Title, content, target.Tags); err != nil {
		return batchNote, err
	}
	target.Content = content
	return target, nil
}

// applyAIUpdateDue 在目标笔记里按文本片段找到待办行并改到期时间
func (s *HostService) applyAIUpdateDue(st *NotesStore, a AIAction) error {
	due, err := normalizeTodoDue(a.Due)
	if err != nil {
		return err
	}
	if due == "" {
		return fmt.Errorf("未指定新的提醒时间")
	}
	target, err := s.resolveAITargetNote(st, a)
	if err != nil {
		return err
	}
	if target == nil {
		return fmt.Errorf("未找到目标笔记")
	}
	needle := strings.TrimSpace(a.Text)
	if needle == "" {
		return fmt.Errorf("未指定要调整的待办")
	}
	for i, line := range strings.Split(target.Content, "\n") {
		m := todoLineRe.FindStringSubmatch(line)
		if m == nil || strings.EqualFold(m[3], "x") {
			continue
		}
		if !strings.Contains(line, needle) {
			continue
		}
		return st.TodoSetDue(target.ID, i, due)
	}
	return fmt.Errorf("在《%s》里没找到待办：%s", target.Title, needle)
}

// resolveAITargetNote 按 note_id / note_title 定位目标笔记；都为空返回 nil（表示新建）
func (s *HostService) resolveAITargetNote(st *NotesStore, a AIAction) (*NoteItem, error) {
	if id := strings.TrimSpace(a.NoteID); id != "" {
		item, err := st.Get(id)
		if err != nil {
			return nil, fmt.Errorf("目标笔记不存在（%s）", id)
		}
		return item, nil
	}
	title := strings.TrimSpace(a.NoteTitle)
	if title == "" {
		return nil, nil
	}
	list, err := st.List("", "", "all")
	if err != nil {
		return nil, err
	}
	for _, item := range list {
		if item.Title == title {
			return item, nil
		}
	}
	// 精确未命中时按包含匹配（取标题最短者，避免误命中长标题）
	var best *NoteItem
	for _, item := range list {
		if strings.Contains(item.Title, title) || strings.Contains(title, item.Title) {
			if best == nil || len(item.Title) < len(best.Title) {
				best = item
			}
		}
	}
	return best, nil
}

// normalizeTodoDue 校验并归一化待办到期时间（空串=不设提醒）
func normalizeTodoDue(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04", s, time.Local); err == nil {
		return t.Format("2006-01-02 15:04"), nil
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04:05", s, time.Local); err == nil {
		return t.Format("2006-01-02 15:04"), nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return t.Format("2006-01-02") + " 09:00", nil
	}
	return "", fmt.Errorf("提醒时间格式应为 YYYY-MM-DD HH:MM：%s", s)
}

// NotesAIQuickPrompts 快捷指令（前端按钮文案；后端固定，避免前端硬编码散落）
func (s *HostService) NotesAIQuickPrompts() []string {
	return []string{
		"帮我整理一下现在的待办，按优先级排个序",
		"我要搬家，帮我拆解成任务、列好准备清单并排出时间",
		"把今天要做的事排成一条时间线，并创建提醒",
		"生成这周的复盘，重点写完成情况和拖延项",
	}
}
