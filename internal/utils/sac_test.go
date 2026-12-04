package utils

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// TestIsSACBlockError 校验智能应用控制拦截错误特征识别（错误码 > NTSTATUS/HRESULT > 文本）
func TestIsSACBlockError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"普通失败", errors.New("start plugin process: access is denied."), false},
		{"ERROR_VIRUS_INFECTED(225)", fmt.Errorf("create process: %w", syscall.Errno(225)), true},
		{"ERROR_VIRUS_DELETE_FAILED(226)", fmt.Errorf("create process: %w", syscall.Errno(226)), true},
		{"HRESULT 0x800700E1", errors.New("exec: \"nav-plugin.exe\": 0x800700E1"), true},
		{"NTSTATUS 0xC0000490", errors.New("CreateProcess failed 0xC0000490"), true},
		{"英文拦截文案", errors.New("This app has been blocked by your system administrator"), true},
		{"中文拦截文案", errors.New("智能应用控制已阻止此应用"), true},
	}
	for _, c := range cases {
		if got := IsSACBlockError(c.err); got != c.want {
			t.Errorf("%s: IsSACBlockError = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestSACWarnedFlag 校验一次性提示标记的写读闭环（跨平台桩在非 Windows 下返回空路径即跳过）
func TestSACWarnedFlag(t *testing.T) {
	dir := t.TempDir()
	if SACWarnedBefore(dir) {
		t.Fatal("fresh dataDir should not be marked")
	}
	MarkSACWarned(dir)
	if !SACWarnedBefore(dir) {
		t.Fatal("flag file should exist after MarkSACWarned")
	}
	p := SACWarnedFlagPath(dir)
	if p == "" {
		t.Skip("non-windows stub")
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("flag stat: %v", err)
	}
	if SACWarnedFlagPath("") != "" {
		t.Fatal("empty dataDir should yield empty path")
	}
	if filepath.Base(SACWarnedFlagPath(dir)) != "sac_warned.flag" {
		t.Fatalf("unexpected flag name: %s", p)
	}
}
