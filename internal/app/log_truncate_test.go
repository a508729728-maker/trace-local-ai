package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeTempLog 写入临时日志文件，返回路径
func writeTempLog(t *testing.T, lines []string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "src.log")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("写入测试日志失败: %v", err)
	}
	return path
}

// logrusLine 构造一条 logrus 风格日志行
func logrusLine(ts, level, msg string) string {
	return fmt.Sprintf(`time="%s" level=%s msg="%s"`, ts, level, msg)
}

func TestProcessLogFile_NoTruncate(t *testing.T) {
	lines := []string{
		logrusLine("2026-10-15 09:00:00", "info", "启动完成"),
		logrusLine("2026-10-15 09:00:01", "warn", "磁盘空间偏低"),
		logrusLine("2026-10-15 09:00:02", "error", "读取配置失败"),
	}
	src := writeTempLog(t, lines)
	dst := filepath.Join(filepath.Dir(src), "out.log")

	stats, err := ProcessLogFile(src, dst, LogFilterOptions{}, 100)
	if err != nil {
		t.Fatalf("ProcessLogFile 失败: %v", err)
	}
	if stats.Truncated {
		t.Fatalf("不应触发截断: %+v", stats)
	}
	if stats.KeptLines != 3 || stats.ErrorCount != 1 || stats.WarnCount != 1 {
		t.Fatalf("统计不符: %+v", stats)
	}
	data, _ := os.ReadFile(dst)
	out := string(data)
	for _, msg := range []string{"启动完成", "磁盘空间偏低", "读取配置失败"} {
		if !strings.Contains(out, msg) {
			t.Fatalf("输出缺少行: %s\n%s", msg, out)
		}
	}
	if strings.Contains(out, tailSeparator) {
		t.Fatalf("未截断不应出现分隔标记")
	}
}

// TestProcessLogFile_TruncateKeepsKeyLines 验证截断采样：
// 保留「较旧的关键行（ERROR）」+「最近 N 行」，并在尾部追加醒目标记。
func TestProcessLogFile_TruncateKeepsKeyLines(t *testing.T) {
	const maxLines = 10
	lines := make([]string, 0, 50)
	for i := 1; i <= 50; i++ {
		lv := "info"
		switch i {
		case 5:
			lv = "error" // 属于「较旧」区段的关键行，必须保留
		case 20:
			lv = "error" // 同上
		}
		lines = append(lines, logrusLine(
			fmt.Sprintf("2026-10-15 09:%02d:%02d", i/60, i%60), lv, fmt.Sprintf("第%d行", i)))
	}
	src := writeTempLog(t, lines)
	dst := filepath.Join(filepath.Dir(src), "out.log")

	stats, err := ProcessLogFile(src, dst, LogFilterOptions{}, maxLines)
	if err != nil {
		t.Fatalf("ProcessLogFile 失败: %v", err)
	}
	if !stats.Truncated {
		t.Fatalf("应触发截断: %+v", stats)
	}
	if stats.ErrorCount != 2 {
		t.Fatalf("ERROR 计数应为 2: %+v", stats)
	}

	data, _ := os.ReadFile(dst)
	out := string(data)

	// 较旧的关键行被保留
	if !strings.Contains(out, "第5行") || !strings.Contains(out, "第20行") {
		t.Fatalf("较旧的关键 ERROR 行应被保留\n%s", out)
	}
	// 较旧的普通行被丢弃（第1行是 info，位于 tailStart 之前）
	if strings.Contains(out, `msg="第1行"`) {
		t.Fatalf("较旧的普通行不应保留\n%s", out)
	}
	// 最近 10 行完整保留
	if !strings.Contains(out, "第50行") || !strings.Contains(out, "第41行") {
		t.Fatalf("最近行应完整保留\n%s", out)
	}
	if strings.Contains(out, `msg="第40行"`) {
		t.Fatalf("最近行区间外的普通行不应保留\n%s", out)
	}
	// 尾部标记（分隔线 + 系统提示）
	if !strings.Contains(out, tailSeparator) {
		t.Fatalf("缺少截断分隔标记\n%s", out)
	}
	if !strings.Contains(out, "日志已截断") {
		t.Fatalf("缺少截断提示行\n%s", out)
	}
}

func TestProcessLogFile_LevelFilter(t *testing.T) {
	lines := []string{
		logrusLine("2026-10-15 09:00:00", "debug", "调试细节"),
		logrusLine("2026-10-15 09:00:01", "info", "普通信息"),
		logrusLine("2026-10-15 09:00:02", "error", "严重错误"),
	}
	src := writeTempLog(t, lines)
	dst := filepath.Join(filepath.Dir(src), "out.log")

	stats, err := ProcessLogFile(src, dst, LogFilterOptions{Levels: []string{"ERROR"}}, 100)
	if err != nil {
		t.Fatalf("ProcessLogFile 失败: %v", err)
	}
	if stats.KeptLines != 1 {
		t.Fatalf("仅应保留 1 行: %+v", stats)
	}
	data, _ := os.ReadFile(dst)
	out := string(data)
	if !strings.Contains(out, "严重错误") || strings.Contains(out, "普通信息") {
		t.Fatalf("级别过滤结果不符\n%s", out)
	}
}

func TestProcessLogFile_TimeRange(t *testing.T) {
	lines := []string{
		logrusLine("2026-10-13 09:00:00", "info", "三天前"),
		logrusLine("2026-10-15 09:00:00", "info", "今天"),
		logrusLine("2026-10-17 09:00:00", "info", "两天后"),
	}
	src := writeTempLog(t, lines)
	dst := filepath.Join(filepath.Dir(src), "out.log")

	since, _ := time.ParseInLocation("2006-01-02", "2026-10-14", time.Local)
	until, _ := time.ParseInLocation("2006-01-02", "2026-10-16", time.Local)
	until = until.Add(24*time.Hour - time.Second) // 含当日

	stats, err := ProcessLogFile(src, dst, LogFilterOptions{Since: since, Until: until}, 100)
	if err != nil {
		t.Fatalf("ProcessLogFile 失败: %v", err)
	}
	if stats.KeptLines != 1 {
		t.Fatalf("时间范围应仅保留 1 行: %+v", stats)
	}
	data, _ := os.ReadFile(dst)
	if !strings.Contains(string(data), "今天") {
		t.Fatalf("时间范围过滤结果不符\n%s", string(data))
	}
}

func TestProcessLogFile_EmptyRange(t *testing.T) {
	src := writeTempLog(t, []string{logrusLine("2026-10-15 09:00:00", "info", "x")})
	dst := filepath.Join(filepath.Dir(src), "out.log")
	since, _ := time.ParseInLocation("2006-01-02", "2030-01-01", time.Local)

	stats, err := ProcessLogFile(src, dst, LogFilterOptions{Since: since}, 100)
	if err != nil {
		t.Fatalf("ProcessLogFile 失败: %v", err)
	}
	if stats.KeptLines != 0 {
		t.Fatalf("范围内无内容应为 0 行: %+v", stats)
	}
	info, err := os.Stat(dst)
	if err != nil || info.Size() != 0 {
		t.Fatalf("输出应为空文件: %v", err)
	}
}

// TestSampleDeflateWriter_EstimatesCompression 验证体积预估 writer：
// 高重复日志应有明显压缩，且估算值不超过明文总量。
func TestSampleDeflateWriter_EstimatesCompression(t *testing.T) {
	w := newSampleDeflateWriter(estSampleLimitBytes)
	line := `time="2026-10-15 09:00:00" level=info msg="重复度很高的一行日志内容用于测试压缩率"` + "\n"
	for i := 0; i < 5000; i++ {
		if _, err := w.Write([]byte(line)); err != nil {
			t.Fatalf("写入失败: %v", err)
		}
	}
	est := w.EstimatedCompressed()
	if w.Total() <= 0 {
		t.Fatalf("应累计明文字节")
	}
	if est <= 0 || est >= w.Total() {
		t.Fatalf("高重复内容应被压缩: total=%d est=%d", w.Total(), est)
	}
}
