package utils

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGenerateTraceID(t *testing.T) {
	// 生成100个trace_id，确保没有重复且格式正确
	ids := make(map[string]bool)
	for i := 0; i < 100; i++ {
		id := GenerateTraceID()
		// 检查长度（8字节hex = 16字符）
		if len(id) != 16 {
			t.Errorf("trace_id length should be 16, got %d: %s", len(id), id)
		}
		// 检查只包含hex字符
		for _, c := range id {
			if !strings.ContainsRune("0123456789abcdef", c) {
				t.Errorf("trace_id contains non-hex character: %c in %s", c, id)
			}
		}
		// 检查无重复
		if ids[id] {
			t.Errorf("duplicate trace_id generated: %s", id)
		}
		ids[id] = true
	}
}

func TestWithTraceID(t *testing.T) {
	logger := NewLogger()
	traceID := GenerateTraceID()
	entry := logger.WithTraceID(traceID)

	if entry == nil {
		t.Fatal("WithTraceID returned nil entry")
	}

	// 检查 entry.Data 包含 trace_id
	data := entry.Data
	if tid, ok := data["trace_id"]; !ok {
		t.Error("entry.Data should contain trace_id")
	} else if tid != traceID {
		t.Errorf("trace_id mismatch: expected %s, got %v", traceID, tid)
	}
}

func TestLoggerMethods(t *testing.T) {
	logger := NewLogger()
	// 确保所有方法不 panic
	logger.Info("test info")
	logger.Infof("test info %d", 1)
	logger.Warn("test warn")
	logger.Warnf("test warn %d", 2)
	logger.Error("test error")
	logger.Errorf("test error %d", 3)
	logger.Debug("test debug")
	logger.Debugf("test debug %d", 4)
}

// ==================== 全局日志脱敏测试（4-7） ====================

func TestRedactSensitiveJWT(t *testing.T) {
	token := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"
	got := RedactSensitive("Authorization: Bearer " + token)
	if got != "Authorization: [****]" {
		t.Errorf("Authorization JWT 应整段脱敏，got: %s", got)
	}
	if strings.Contains(got, "eyJ") {
		t.Errorf("JWT 明文泄漏: %s", got)
	}
	// 独立 token= 形态应命中 JWT 规则
	got2 := RedactSensitive("token=" + token)
	if !strings.Contains(got2, "[JWT_****]") {
		t.Errorf("独立 JWT 应命中 JWT 规则，got: %s", got2)
	}
}

func TestRedactSensitiveKV(t *testing.T) {
	cases := map[string]string{
		`{"client_secret":"s3cr3tvalue"}`: `{"client_secret":"[****]"}`,
		`api_key=abc123def456`:            `api_key=[****]`,
		`api_key = abc123def456`:          `api_key = [****]`,
		"password: hunter2secret":         "password: [****]",
	}
	for in, want := range cases {
		if got := RedactSensitive(in); got != want {
			t.Errorf("RedactSensitive(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRedactSensitiveIDCard(t *testing.T) {
	got := RedactSensitive("证件号 110101199003077771 已提交")
	if !strings.Contains(got, "[IDCARD_****]") {
		t.Errorf("身份证应被脱敏，got: %s", got)
	}
	if strings.Contains(got, "110101199003077771") {
		t.Errorf("身份证明文泄漏: %s", got)
	}
}

func TestRedactSensitiveKeepsNormalLog(t *testing.T) {
	in := "订单 #10086 已支付 ¥99.00"
	if got := RedactSensitive(in); got != in {
		t.Errorf("正常日志不应被改动，got: %s", got)
	}
}

// ==================== 日志生命周期策略测试 ====================

func TestLogMaintenancePolicy(t *testing.T) {
	dir := t.TempDir()

	// 构造四类文件：空 crash / 非空 crash / 8 天前 app 日志 / 91 天前归档
	emptyCrash := filepath.Join(dir, "crash-20260901-000000-111.log")
	if err := os.WriteFile(emptyCrash, nil, 0644); err != nil {
		t.Fatal(err)
	}
	realCrash := filepath.Join(dir, "crash-20260902-000000-222.log")
	if err := os.WriteFile(realCrash, []byte("panic: goroutine stack"), 0644); err != nil {
		t.Fatal(err)
	}
	oldApp := filepath.Join(dir, "app-2026-08-20.log")
	if err := os.WriteFile(oldApp, []byte("old app log"), 0644); err != nil {
		t.Fatal(err)
	}
	eightDaysAgo := time.Now().AddDate(0, 0, -8)
	os.Chtimes(oldApp, eightDaysAgo, eightDaysAgo)

	archiveDir := filepath.Join(dir, "archive")
	os.MkdirAll(archiveDir, 0755)
	staleArchive := filepath.Join(archiveDir, "app-2026-05-01.log")
	if err := os.WriteFile(staleArchive, []byte("very old"), 0644); err != nil {
		t.Fatal(err)
	}
	ninetyOneDaysAgo := time.Now().AddDate(0, 0, -91)
	os.Chtimes(staleArchive, ninetyOneDaysAgo, ninetyOneDaysAgo)
	freshArchive := filepath.Join(archiveDir, "crash-20260801-000000-333.log")
	if err := os.WriteFile(freshArchive, []byte("kept crash"), 0644); err != nil {
		t.Fatal(err)
	}

	CleanEmptyCrashLogs(dir)
	ArchiveOldLogs(dir)

	if _, err := os.Stat(emptyCrash); !os.IsNotExist(err) {
		t.Error("空 crash 日志应被立即删除")
	}
	if _, err := os.Stat(realCrash); err != nil {
		t.Error("有报错的 crash 日志应保留在原目录")
	}
	if _, err := os.Stat(oldApp); !os.IsNotExist(err) {
		t.Error("超过 1 周的 app 日志应被移出主目录")
	}
	if _, err := os.Stat(filepath.Join(archiveDir, "app-2026-08-20.log")); err != nil {
		t.Error("超过 1 周的 app 日志应归档到 archive/ 目录")
	}
	if _, err := os.Stat(staleArchive); !os.IsNotExist(err) {
		t.Error("归档内超过 3 个月的文件应被删除")
	}
	if _, err := os.Stat(freshArchive); err != nil {
		t.Error("归档内未过期的文件应保留")
	}
}