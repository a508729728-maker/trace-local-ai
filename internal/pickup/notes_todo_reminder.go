package pickup

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ==================== 待办到期提醒（notes 插件） ====================
// 设计取舍：
//   - 到期数据来自 todoListLocked 的行内 @token 解析（"Markdown 即数据"，不建独立表）；
//   - 触发引擎是进程内 goroutine 定时扫描：待办量级小（每次全量重扫 ≤2000 篇笔记的复选框行，
//     单次毫秒级），无需增量索引；
//   - 已触发状态记内存 map（key=noteID|text|due）：重启后对已过期项静默标记，避免每次开机轰炸；
//     不持久化触发历史——同一待办改文字/改时间后再次到期会重新提醒，符合直觉；
//   - 提醒仅在笔记应用运行期间生效：独立版关窗即退进程（无托盘常驻），系统级兜底提醒
//     由 Windows Toast 承担，应用内 toast 由前端 notes:todo-reminder 事件承担。

const (
	todoReminderEvent   = "notes:todo-reminder"
	todoReminderScanGap = 20 * time.Second
)

// startTodoReminder 启动待办提醒扫描 goroutine（随 HostService 生命周期，进程退出即止）
func startTodoReminder(rt *Runtime) {
	if rt.Notes() == nil {
		if rt.Logger != nil {
			rt.Logger.Warnf("[NotesReminder] store unavailable, reminder disabled")
		}
		return
	}
	go func() {
		tick := time.NewTicker(todoReminderScanGap)
		defer tick.Stop()
		scanTodoDue(rt, true)  // 启动首扫：把启动前已过期的项静默标记，防重启轰炸
		scanEventDue(rt, true) // 日程提醒同理
		for range tick.C {
			scanTodoDue(rt, false)
			scanEventDue(rt, false)
		}
	}()
	if rt.Logger != nil {
		rt.Logger.Infof("[NotesReminder] scheduler started (interval=%s)", todoReminderScanGap)
	}
}

// scanTodoDue 扫描全部未完成待办：到期且未触发 → 弹系统 Toast + 推前端事件。
// silent=true 只标记不提醒（启动首扫防轰炸）
func scanTodoDue(rt *Runtime, silent bool) {
	st := rt.Notes()
	if st == nil {
		return
	}
	items, err := st.TodoList(false) // 仅未完成；勾掉即不再提醒
	if err != nil {
		if rt.Logger != nil {
			rt.Logger.Warnf("[NotesReminder] scan failed: %v", err)
		}
		return
	}
	now := time.Now()
	for _, it := range items {
		if it.Due == "" || it.Done {
			continue
		}
		due, err := time.ParseInLocation("2006-01-02 15:04", it.Due, time.Local)
		if err != nil || due.After(now) {
			continue
		}
		key := it.NoteID + "|" + it.Text + "|" + it.Due
		if !todoFiredOnce(key) {
			todoMarkFired(key)
			if silent {
				continue
			}
			fireTodoReminder(rt, it)
		}
	}
}

// scanEventDue 扫描今天的日程提醒（events 表，time 为空=全天不提醒）。
// 只扫当天：跨天补发没有意义，还会在启动时集中轰炸。
func scanEventDue(rt *Runtime, silent bool) {
	st := rt.Notes()
	if st == nil {
		return
	}
	today := time.Now().Format("2006-01-02")
	items, err := st.EventList(today, today)
	if err != nil {
		if rt.Logger != nil {
			rt.Logger.Warnf("[NotesReminder] event scan failed: %v", err)
		}
		return
	}
	now := time.Now()
	for _, ev := range items {
		if ev.Time == "" {
			continue
		}
		tm := ev.Time
		if len(tm) > 5 {
			tm = tm[:5]
		}
		due, err := time.ParseInLocation("2006-01-02 15:04", ev.Date+" "+tm, time.Local)
		if err != nil || due.After(now) {
			continue
		}
		key := "ev|" + ev.ID + "|" + ev.Date + "|" + tm
		if todoFiredOnce(key) {
			continue
		}
		todoMarkFired(key)
		if silent {
			continue
		}
		fireEventReminder(rt, ev, tm)
	}
}

// fireEventReminder 日程到点提醒：系统 Toast + 应用内事件（有绑定笔记时可跳转）
func fireEventReminder(rt *Runtime, ev *EventItem, tm string) {
	due := ev.Date + " " + tm
	rt.Emit(todoReminderEvent, map[string]interface{}{
		"kind":       "event",
		"event_id":   ev.ID,
		"note_id":    ev.NoteID,
		"note_title": "日程",
		"line":       -1,
		"ordinal":    -1,
		"text":       ev.Title,
		"due":        due,
	})
	if err := showWindowsToast("⏰ 日程提醒："+due, ev.Title); err != nil && rt.Logger != nil {
		rt.Logger.Warnf("[NotesReminder] windows toast failed: %v", err)
	}
	if rt.Logger != nil {
		rt.Logger.Infof("[NotesReminder] fired event: id=%s due=%s", ev.ID, due)
	}
}

// todoFiredKeys 已触发登记表（key=noteID|text|due）。进程内驻留即可：
// 重启后首扫会把仍过期的项重新登记为已触发（静默），不会重复轰炸。
var todoFiredKeys = map[string]struct{}{}

func todoFiredOnce(key string) bool {
	_, ok := todoFiredKeys[key]
	return ok
}

func todoMarkFired(key string) { todoFiredKeys[key] = struct{}{} }

// fireTodoReminder 触发一次提醒：系统 Toast（右下角）+ 应用内事件（点击可跳转定位）
func fireTodoReminder(rt *Runtime, it *TodoItem) {
	text := stripTodoTokens(it.Text)
	rt.Emit(todoReminderEvent, map[string]interface{}{
		"note_id":    it.NoteID,
		"note_title": it.NoteTitle,
		"line":       it.Line,
		"ordinal":    it.Ordinal,
		"text":       text,
		"due":        it.Due,
	})
	title := "⏰ 待办提醒：" + it.NoteTitle
	body := fmt.Sprintf("%s（到期 %s）", text, it.Due)
	if err := showWindowsToast(title, body); err != nil && rt.Logger != nil {
		rt.Logger.Warnf("[NotesReminder] windows toast failed: %v", err)
	}
	if rt.Logger != nil {
		rt.Logger.Infof("[NotesReminder] fired: note=%s line=%d due=%s", it.NoteID, it.Line, it.Due)
	}
}

// showWindowsToast 通过 PowerShell 调 Windows.UI.Notifications 弹系统级 Toast（Win10/11 右下角）。
// 不引入第三方依赖：模板由 GetTemplateContent 生成；AppUserModelID 复用系统已注册的
// "PowerShell"（免注册快捷键/Start Menu，代价是通知来源显示为 PowerShell）。
// 脚本写临时 .ps1（UTF-8 BOM，保证中文不乱码）再 -File 执行，规避命令行引号转义问题。
func showWindowsToast(title, body string) error {
	dir, err := os.MkdirTemp("", "hcj-toast-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	esc := func(s string) string { return strings.ReplaceAll(s, "'", "''") }
	script := `
$ErrorActionPreference = 'Stop'
try {
  [Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
  $xml = [Windows.UI.Notifications.ToastNotificationManager]::GetTemplateContent([Windows.UI.Notifications.ToastTemplateType]::ToastText02)
  $texts = $xml.GetElementsByTagName('text')
  $texts.Item(0).AppendChild($xml.CreateTextNode('` + esc(title) + `')) | Out-Null
  $texts.Item(1).AppendChild($xml.CreateTextNode('` + esc(body) + `')) | Out-Null
  $toast = New-Object Windows.UI.Notifications.ToastNotification($xml)
  [Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('PowerShell').Show($toast)
} catch {
  exit 1
}
`
	ps1 := dir + `\toast.ps1`
	// UTF-8 BOM：PowerShell 5.1 无 BOM 时按 ANSI 读取，中文会乱码
	if err := os.WriteFile(ps1, append([]byte{0xEF, 0xBB, 0xBF}, []byte(script)...), 0644); err != nil {
		return err
	}
	cmd := exec.Command("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-WindowStyle", "Hidden", "-File", ps1)
	cmd.SysProcAttr = utils.HiddenSysProcAttr()
	return cmd.Run()
}
