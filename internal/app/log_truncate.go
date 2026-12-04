package app

import (
	"bufio"
	"fmt"
	"io"
	"os"

	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
)

// ==================== 日志处理（过滤 + 脱敏 + 截断采样） ====================

// DefaultMaxLogLines 单文件默认保留的最大行数（超出触发截断采样）
const DefaultMaxLogLines = 20000

// logTruncateMarker 截断标记行（追加在被截断文件尾部，明确告知阅读者）
const logTruncateMarker = "[系统提示] 日志已截断，仅保留最近 %d 行及关键错误行"

// tailSeparator 截断输出中「较旧关键行」与「最近 N 行」之间的分隔
const tailSeparator = "---------- 以下为最近的日志尾部 ----------"

// ProcessStats 单文件处理统计（回填 manifest 与 log_file 表）
type ProcessStats struct {
	KeptLines  int  `json:"kept_lines"`  // 处理后行数（实际写入）
	ErrorCount int  `json:"error_count"` // 保留行中的 ERROR 数
	WarnCount  int  `json:"warn_count"`  // 保留行中的 WARN 数
	HasStack   bool `json:"has_stack"`   // 是否含堆栈/崩溃信息
	Truncated  bool `json:"truncated"`   // 是否触发截断
}

// ProcessLogFile 读取 srcPath，按时间/级别过滤 + 客户端脱敏，写入 dstPath。
// 单文件保留行超过 maxLines 时触发「截断采样」：保留较旧的关键行（ERROR/WARN/堆栈）
// + 最近 maxLines 行，并在文件尾追加醒目截断标记（不新增编号文件）。
// maxLines<=0 时使用 DefaultMaxLogLines。
// 全程流式处理（bufio.Scanner），避免大文件一次性读入内存。
func ProcessLogFile(srcPath, dstPath string, opts LogFilterOptions, maxLines int) (ProcessStats, error) {
	out, err := os.Create(dstPath)
	if err != nil {
		return ProcessStats{}, pkgerrors.WrapWithCode(fmt.Errorf("创建输出文件失败: %w", err), pkgerrors.ErrLogExportFail)
	}
	defer out.Close()

	w := bufio.NewWriter(out)
	stats, err := processLogFileTo(srcPath, w, opts, maxLines)
	if err != nil {
		return stats, err
	}
	if err := w.Flush(); err != nil {
		return stats, pkgerrors.WrapWithCode(fmt.Errorf("写出日志失败: %w", err), pkgerrors.ErrLogExportFail)
	}
	return stats, nil
}

// processLogFileTo 处理核心：读取 srcPath，按过滤 + 脱敏 + 截断采样后写入 dst。
// 抽离为「面向 io.Writer」的形态，供 ProcessLogFile（落盘）、体积预估（统计/压缩估算 writer）
// 与打包（zip entry writer）三处复用同一套逻辑，确保「预估体积」与「实际上传内容」严格一致。
func processLogFileTo(srcPath string, dst io.Writer, opts LogFilterOptions, maxLines int) (ProcessStats, error) {
	if maxLines <= 0 {
		maxLines = DefaultMaxLogLines
	}
	levelSet := buildLevelSet(opts.Levels)

	// ===== 第一遍：统计保留行数与关键行分布 =====
	total, errCount, warnCount, hasStack, err := countKeptLines(srcPath, opts, levelSet)
	if err != nil {
		return ProcessStats{}, err
	}
	stats := ProcessStats{ErrorCount: errCount, WarnCount: warnCount, HasStack: hasStack}
	if total == 0 {
		return stats, nil // 范围内无内容
	}

	tailStart := 0
	if total > maxLines {
		stats.Truncated = true
		tailStart = total - maxLines
	}

	// ===== 第二遍：过滤 + 脱敏 + 写出 =====
	nowFile, now, err := openScanner(srcPath)
	if err != nil {
		return stats, err
	}
	defer nowFile.Close()

	idx := 0
	tail := make([]string, 0, maxLines)
	for now.Scan() {
		line := now.Text()
		if !shouldKeepLine(line, opts, levelSet) {
			continue
		}
		red := redactLogText(line)
		if !stats.Truncated {
			if _, err := fmt.Fprintln(dst, red); err != nil {
				return stats, err
			}
			idx++
			continue
		}
		if idx < tailStart {
			// 较旧的「关键行」保留，其余丢弃
			if isKeyLine(line) {
				if _, err := fmt.Fprintln(dst, red); err != nil {
					return stats, err
				}
			}
		} else {
			tail = append(tail, red)
		}
		idx++
	}
	if err := now.Err(); err != nil {
		return stats, err
	}

	if stats.Truncated {
		if _, err := fmt.Fprintln(dst, tailSeparator); err != nil {
			return stats, err
		}
		for _, l := range tail {
			if _, err := fmt.Fprintln(dst, l); err != nil {
				return stats, err
			}
		}
		if _, err := fmt.Fprintf(dst, logTruncateMarker+"\n", maxLines); err != nil {
			return stats, err
		}
	}

	stats.KeptLines = total
	return stats, nil
}

// isKeyLine 是否为「关键行」（截断时必须保留：ERROR/WARN 或堆栈）
func isKeyLine(line string) bool {
	if levelRank(parseLineLevel(line)) >= levelRank("WARN") {
		return true
	}
	return lineHasStack(line)
}

// countKeptLines 第一遍统计：保留行总数 + ERROR/WARN 数 + 是否含堆栈
func countKeptLines(srcPath string, opts LogFilterOptions, levelSet map[string]bool) (int, int, int, bool, error) {
	fFile, f, err := openScanner(srcPath)
	if err != nil {
		return 0, 0, 0, false, err
	}
	defer fFile.Close()

	total, errCount, warnCount := 0, 0, 0
	hasStack := false
	for f.Scan() {
		line := f.Text()
		if !shouldKeepLine(line, opts, levelSet) {
			continue
		}
		total++
		switch parseLineLevel(line) {
		case "ERROR", "FATAL", "PANIC":
			errCount++
		case "WARN":
			warnCount++
		}
		if !hasStack && lineHasStack(line) {
			hasStack = true
		}
	}
	if err := f.Err(); err != nil {
		return 0, 0, 0, false, err
	}
	return total, errCount, warnCount, hasStack, nil
}

// openScanner 打开文件并返回文件句柄与放大缓冲的 Scanner（单行上限 8MB，防超长行 OOM）。
// 调用方负责关闭返回的 *os.File。
func openScanner(path string) (*os.File, *bufio.Scanner, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, pkgerrors.WrapWithCode(fmt.Errorf("打开日志文件失败: %w", err), pkgerrors.ErrLogExportFail)
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	return f, sc, nil
}
