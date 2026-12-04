package plugin

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// TestExitCodeVerdict NTSTATUS 退出码定罪翻译表
func TestExitCodeVerdict(t *testing.T) {
	// NTSTATUS 以 int32 有符号表示经 ExitCode() 传出（如 0xC0000005 = -1073741819）
	// 常量 > int32 上限，须经 uint32 中转再符号还原
	ntInt := func(v uint32) int { return int(int32(v)) }
	av := ntInt(0xC0000005)
	nm := ntInt(0xC0000017)
	so := ntInt(0xC00000FD)
	unknown := ntInt(0xC0000085)
	cases := []struct {
		code    int
		wantSub string
	}{
		{av, "ACCESS_VIOLATION"}, // 真实形态：ExitCode() 以 int32 补码负数传出 NTSTATUS
		{nm, "STATUS_NO_MEMORY"},
		{so, "STACK_OVERFLOW"},
		{ntInt(0xC0000409), "STACK_BUFFER_OVERRUN"},
		{ntInt(0xC0000142), "DLL_INITIALIZATION_FAILED"},
		{0, "正常退出"},
		{1, "应用退出码 1"},
		{2, "Go runtime fatal error"},
		{-1, "退出码未捕获"},
		{unknown, "NTSTATUS 0xC0000085"},
	}
	for _, c := range cases {
		got := exitCodeVerdict(c.code)
		if !strings.Contains(got, c.wantSub) {
			t.Errorf("exitCodeVerdict(%d) = %q, want contains %q", c.code, got, c.wantSub)
		}
	}
}

// TestForensicsStderrTailFIFO stderr 尾部留存窗口截断
func TestForensicsStderrTailFIFO(t *testing.T) {
	f := newPluginForensics()
	total := stderrTailCapacity + 30
	for i := 0; i < total; i++ {
		f.recordStderrLine("line-" + itoa(i))
	}
	if len(f.stderrTail) != stderrTailCapacity {
		t.Fatalf("stderrTail len = %d, want %d", len(f.stderrTail), stderrTailCapacity)
	}
	if f.stderrTail[0] != "line-"+itoa(total-stderrTailCapacity) {
		t.Errorf("first retained line = %q, want line-%d", f.stderrTail[0], total-stderrTailCapacity)
	}
	if last := f.stderrTail[len(f.stderrTail)-1]; last != "line-"+itoa(total-1) {
		t.Errorf("last retained line = %q, want line-%d", last, total-1)
	}
}

// TestForensicsReset 新世代重置
func TestForensicsReset(t *testing.T) {
	f := newPluginForensics()
	f.recordStderrLine("old")
	f.samples = append(f.samples, memSample{at: time.Now(), rssMB: 100})
	f.reportedAt = time.Now()

	f.reset()
	if len(f.samples) != 0 || len(f.stderrTail) != 0 || !f.reportedAt.IsZero() {
		t.Fatalf("reset failed: samples=%d stderr=%d reportedAt=%v", len(f.samples), len(f.stderrTail), f.reportedAt)
	}
}

// TestWriteCrashReportAndIdempotent 取证报告落盘内容 + 幂等
func TestWriteCrashReportAndIdempotent(t *testing.T) {
	dir := t.TempDir()
	logger := utils.NewLoggerWithDir(filepath.Join(dir, "hostlogs"))
	defer logger.Close() // 释放日志文件句柄，否则 t.TempDir 清理在 Windows 上失败
	p := &RemotePlugin{
		pluginID:  "testplug",
		pluginDir: dir,
		logger:    logger,
		forensics: newPluginForensics(),
	}
	now := time.Now()
	p.forensics.samples = []memSample{
		{at: now.Add(-120 * time.Second), rssMB: 120, peakMB: 130},
		{at: now.Add(-60 * time.Second), rssMB: 350, peakMB: 360},
		{at: now, rssMB: 800, peakMB: 810},
	}
	p.forensics.recordStderrLine("fatal error: out of memory")
	p.forensics.recordStderrLine("runtime: out of memory: cannot allocate 123456-byte block")

	accessViolation := -1073741819 // 0xC0000005 的有符号表示
	p.writeCrashReport(accessViolation, true, "unit-test")

	matches, err := filepath.Glob(filepath.Join(dir, "testplug", "logs", "crash-testplug-*-host.log"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("crash report glob = %v (err=%v), want exactly 1 file", matches, err)
	}
	content, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatalf("read report: %v", err)
	}
	text := string(content)
	for _, want := range []string{
		"0xC0000005",
		"ACCESS_VIOLATION",
		"unit-test",
		"fatal error: out of memory", // stderr 尾部留存
		"120.0 MB", "800.0 MB",       // 曲线首尾
		"持续快速攀升", // 攀升斜率判定（680MB/120s ≈ 340MB/min）
	} {
		if !strings.Contains(text, want) {
			t.Errorf("report missing %q\n--- report ---\n%s", want, text)
		}
	}

	// 幂等：cooldown 内第二次调用不得产生新文件
	p.writeCrashReport(2, true, "unit-test-dup")
	matches2, _ := filepath.Glob(filepath.Join(dir, "testplug", "logs", "crash-testplug-*-host.log"))
	if len(matches2) != 1 {
		t.Fatalf("second report within cooldown created extra files: %v", matches2)
	}
}

// TestWriteCrashReportNoSamples 存活不足 10s（无采样）时报告仍可用
func TestWriteCrashReportNoSamples(t *testing.T) {
	dir := t.TempDir()
	logger := utils.NewLoggerWithDir(filepath.Join(dir, "hostlogs"))
	defer logger.Close()
	p := &RemotePlugin{
		pluginID:  "nosample",
		pluginDir: dir,
		logger:    logger,
		forensics: newPluginForensics(),
	}
	p.writeCrashReport(0xC0000017, true, "unit-test-no-samples")
	matches, _ := filepath.Glob(filepath.Join(dir, "nosample", "logs", "crash-nosample-*-host.log"))
	if len(matches) != 1 {
		t.Fatalf("report not created: %v", matches)
	}
	content, _ := os.ReadFile(matches[0])
	if !strings.Contains(string(content), "STATUS_NO_MEMORY") || !strings.Contains(string(content), "无采样") {
		t.Errorf("report content unexpected:\n%s", content)
	}
}

func itoa(n int) string {
	return strconv.Itoa(n)
}
