package app

import (
	"regexp"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ==================== 日志行解析与过滤 ====================
//
// 支持两类日志格式：
//   1. 诊断版（logrus text）：time="2026-10-15 09:12:33" level=error msg="..."
//   2. 交付版（用户友好）：[2026-10-15 09:12:33] [错误] ...
//   3. 崩溃取证（crash-*.log）：原生 goroutine 堆栈，无时间/级别（按 INFO 处理，默认保留）

// LogFilterOptions 日志过滤条件
type LogFilterOptions struct {
	Since  time.Time // 起始时间（零值=不限）
	Until  time.Time // 结束时间（零值=不限）
	Levels []string  // 保留的级别集合（空=全部保留），取值 DEBUG/INFO/WARN/ERROR
}

var lineTimestampRe = regexp.MustCompile(`(\d{4})-(\d{2})-(\d{2})[ T](\d{2}):(\d{2}):(\d{2})`)

// levelRank 日志级别优先级（数值越大越严重）
func levelRank(level string) int {
	switch strings.ToUpper(level) {
	case "DEBUG", "TRACE":
		return 10
	case "INFO":
		return 20
	case "WARN", "WARNING":
		return 30
	case "ERROR":
		return 40
	case "FATAL", "PANIC":
		return 50
	}
	return 20 // 无法识别（含崩溃堆栈行）按 INFO 处理，默认过滤下保留
}

// parseLineTimestamp 从行首附近解析时间戳；解析失败返回 ok=false
func parseLineTimestamp(line string) (time.Time, bool) {
	m := lineTimestampRe.FindStringSubmatch(line)
	if m == nil {
		return time.Time{}, false
	}
	ts, err := time.ParseInLocation("2006-01-02 15:04:05",
		m[1]+"-"+m[2]+"-"+m[3]+" "+m[4]+":"+m[5]+":"+m[6], time.Local)
	if err != nil {
		return time.Time{}, false
	}
	return ts, true
}

// parseLineLevel 解析行级别（返回大写规范名，如 ERROR/WARN/INFO/DEBUG）
func parseLineLevel(line string) string {
	// 1. logrus 结构化格式
	if lv, ok := utils.ParseLogrusLevel(line); ok {
		switch lv.String() {
		case "warning":
			return "WARN"
		case "trace":
			return "DEBUG"
		default:
			return strings.ToUpper(lv.String())
		}
	}
	// 2. 交付版中文标记
	switch {
	case strings.Contains(line, "[错误]"):
		return "ERROR"
	case strings.Contains(line, "[警告]"):
		return "WARN"
	case strings.Contains(line, "[信息]"):
		return "INFO"
	}
	// 3. 崩溃堆栈关键字（视为 ERROR，便于排障）
	if lineHasStack(line) || strings.Contains(line, "panic") {
		return "ERROR"
	}
	// 4. 通用英文级别词（整词匹配）
	upper := strings.ToUpper(line)
	for _, lv := range []string{"FATAL", "PANIC", "ERROR", "WARN", "INFO", "DEBUG"} {
		if strings.Contains(upper, lv) {
			return lv
		}
	}
	return "INFO"
}

// lineHasStack 判断行是否属于堆栈/崩溃信息
func lineHasStack(line string) bool {
	if strings.HasPrefix(line, "goroutine ") || strings.HasPrefix(line, "\t") {
		return true
	}
	return strings.Contains(line, ".go:") ||
		strings.Contains(line, "runtime.") ||
		strings.Contains(line, "created by ")
}

// shouldKeepLine 按时间/级别过滤判断是否保留
func shouldKeepLine(line string, opts LogFilterOptions, levelSet map[string]bool) bool {
	// 时间范围：有明确时间戳才判定；无时间戳（崩溃堆栈等）一律保留
	if !opts.Since.IsZero() || !opts.Until.IsZero() {
		if ts, ok := parseLineTimestamp(line); ok {
			if !opts.Since.IsZero() && ts.Before(opts.Since) {
				return false
			}
			if !opts.Until.IsZero() && ts.After(opts.Until) {
				return false
			}
		}
	}
	// 级别集合：空集合表示不过滤
	if len(levelSet) > 0 && !levelSet[parseLineLevel(line)] {
		return false
	}
	return true
}

// buildLevelSet 将前端传入的级别列表规范化为集合
func buildLevelSet(levels []string) map[string]bool {
	if len(levels) == 0 {
		return nil
	}
	set := make(map[string]bool, len(levels))
	for _, lv := range levels {
		set[strings.ToUpper(strings.TrimSpace(lv))] = true
	}
	return set
}
