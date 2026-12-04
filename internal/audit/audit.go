// Package audit 轻量技能/文件操作审计日志（JSONL 追加写）。
// Phase 6 可审计性要求：记录「哪个用户 / 哪个技能 / 哪个时间 / 操作了什么」。
// 采用独立文件、单行原子追加，多进程（主程序 + 插件宿主）可安全并发写；
// 按本地日期分文件（audit-YYYYMMDD.jsonl），避免单文件无限增长；
// 审计写入失败不阻断业务主流程，但会限频上报给组合根注入的日志器，不再静默吞错。
package audit

import (
	"encoding/json"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"sync"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

const (
	fileNamePrefix    = "audit-"
	fileNameLayout    = "20060102"
	fileNameSuffix    = ".jsonl"
	errReportInterval = time.Minute
	// maxSnapshotRunes 单条 old/new 摘要的长度上限（字符数），防止审计文件被大文本撑爆
	maxSnapshotRunes = 256
)

// 包级可变依赖：生产走默认实现，单测可替换以避免写入真实数据目录/真实时间。
var (
	logDirFunc = func() string {
		return filepath.Join(utils.GetDataDirectory(), "logs")
	}
	nowFunc = time.Now
)

// Entry 一条审计记录
type Entry struct {
	Time       string `json:"time"`                  // RFC3339，事件发生时间
	User       string `json:"user"`                  // 触发用户（本地用户名）
	Category   string `json:"category"`              // skill=技能执行 / file_op=文件操作 / security=安全拦截
	Skill      string `json:"skill,omitempty"`       // 技能名称
	Action     string `json:"action,omitempty"`      // 操作类型（rename/copy/delete... 或 create_file/read_file...）
	Path       string `json:"path,omitempty"`        // 操作路径
	Detail     string `json:"detail,omitempty"`      // 补充说明
	Old        string `json:"old,omitempty"`         // 变更前摘要（如 size/sha256，脱敏+截断后落盘）
	New        string `json:"new,omitempty"`         // 变更后摘要（同上）
	Result     string `json:"result"`                // ok / denied / error / canceled
	DurationMs int64  `json:"duration_ms,omitempty"` // 耗时（毫秒）
}

// sanitizeSnapshot 对 old/new 摘要做脱敏与长度收敛：
// 审计要能回溯「变了什么」，但不能把密钥/令牌或超大内容带进日志。
func sanitizeSnapshot(s string) string {
	if s == "" {
		return ""
	}
	s = utils.RedactSensitive(s)
	if runes := []rune(s); len(runes) > maxSnapshotRunes {
		return string(runes[:maxSnapshotRunes]) + "…"
	}
	return s
}

// fileNameFor 返回某时刻对应的审计文件名（本地日期）。
func fileNameFor(t time.Time) string {
	return fileNamePrefix + t.Format(fileNameLayout) + fileNameSuffix
}

// LogPath 当前本地日期对应的审计日志文件路径（<数据目录>/logs/audit-YYYYMMDD.jsonl）。
func LogPath() string {
	return filepath.Join(logDirFunc(), fileNameFor(nowFunc()))
}

// Append 追加一条审计记录。
// 单行 JSON + O_APPEND 原子追加；目录自动创建；任何失败只上报，不阻断业务。
func Append(e Entry) {
	now := nowFunc()
	if e.Time == "" {
		e.Time = now.Format(time.RFC3339)
	}
	if e.User == "" {
		e.User = currentUser()
	}
	e.Old = sanitizeSnapshot(e.Old)
	e.New = sanitizeSnapshot(e.New)
	data, err := json.Marshal(e)
	if err != nil {
		report(err)
		return
	}
	if err := appendLine(filepath.Join(logDirFunc(), fileNameFor(now)), data); err != nil {
		report(err)
	}
}

func appendLine(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(data, '\n'))
	return err
}

func currentUser() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return "unknown"
}

// ==================== 写失败上报（限频，避免日志风暴） ====================

var (
	errMu         sync.Mutex
	errHandler    func(error) // 组合根注入的日志器回调；nil 表示未注入（静默计数）
	errLastReport time.Time
	errSuppressed int64
	errTotal      int64
)

// SetErrorHandler 注入审计写失败的上报回调（由组合根传入现有 logger）。
// 传入 nil 可撤销注入。未注入时保持静默，仅内部计数，保证审计永远不阻断业务。
func SetErrorHandler(fn func(error)) {
	errMu.Lock()
	errHandler = fn
	errMu.Unlock()
}

// report 记录一次审计写入失败。
// 有回调时按分钟限频上报，并合并窗口内被抑制的次数；无回调时只累加计数。
func report(err error) {
	errMu.Lock()
	errTotal++
	h := errHandler
	if h == nil {
		errMu.Unlock()
		return
	}
	now := nowFunc()
	if !errLastReport.IsZero() && now.Sub(errLastReport) < errReportInterval {
		errSuppressed++
		errMu.Unlock()
		return
	}
	suppressed := errSuppressed
	errSuppressed = 0
	errLastReport = now
	errMu.Unlock()

	if suppressed > 0 {
		h(fmt.Errorf("审计日志写入失败（另有 %d 次同类失败被限频合并）: %w", suppressed, err))
		return
	}
	h(fmt.Errorf("审计日志写入失败: %w", err))
}

// errorCount 失败累计次数（供热日志/单测观察；无注入时也能确认失败不是静默丢失）。
func errorCount() int64 {
	errMu.Lock()
	defer errMu.Unlock()
	return errTotal
}
