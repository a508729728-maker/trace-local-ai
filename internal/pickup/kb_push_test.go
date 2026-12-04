package pickup

import (
	"errors"
	"strings"
	"testing"
)

// TestIsKBDocMissingErr 校验只有「文档记录不存在」被识别为可自愈错误
func TestIsKBDocMissingErr(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"doc not found", errors.New("document notes-abc123: document not found"), true},
		{"doc not found upper", errors.New("Document not found"), true},
		{"other", errors.New("知识库服务不可用：connection refused"), false},
	}
	for _, c := range cases {
		if got := isKBDocMissingErr(c.err); got != c.want {
			t.Errorf("%s: isKBDocMissingErr = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestSanitizeKBError 校验错误文案里的本机绝对路径被替换，且非路径内容原样保留
func TestSanitizeKBError(t *testing.T) {
	in := `load document notes-a: open D:\Program Files\app\plugins\vector\runtime_cache_rag\kb_1\docs\notes-a.json: The system cannot find the file specified.`
	out := sanitizeKBError(in)
	if strings.Contains(out, `D:\`) {
		t.Fatalf("绝对路径未脱敏: %s", out)
	}
	if !strings.Contains(out, "document notes-a") || !strings.Contains(out, "cannot find the file specified") {
		t.Fatalf("脱敏误伤有效信息: %s", out)
	}
	if got := sanitizeKBError("无路径的普通错误"); got != "无路径的普通错误" {
		t.Fatalf("普通错误被改写: %s", got)
	}
}
