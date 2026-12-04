package utils

import "testing"

// SEC-008：交给系统浏览器打开的网址只允许 http/https 且必须有主机名。
func TestNormalizeHTTPURL(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"https://example.com/a?b=1", "https://example.com/a?b=1"},
		{"http://127.0.0.1:8080/store", "http://127.0.0.1:8080/store"},
		{"baidu.com", "https://baidu.com"},
		{"  taobao.com/search  ", "https://taobao.com/search"},
	}
	for _, c := range valid {
		got, err := NormalizeHTTPURL(c.in)
		if err != nil {
			t.Errorf("NormalizeHTTPURL(%q) unexpected error: %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("NormalizeHTTPURL(%q) = %q, want %q", c.in, got, c.want)
		}
	}

	invalid := []string{
		"",
		"   ",
		"file:///C:/Windows/System32/calc.exe",
		"javascript:alert(1)",
		"javascript://alert(1)",
		"mailto:a@b.c",
		"ftp://example.com/a",
		"http://",
		`C:\Windows\System32\calc.exe`,
	}
	for _, in := range invalid {
		if got, err := NormalizeHTTPURL(in); err == nil {
			t.Errorf("NormalizeHTTPURL(%q) = %q, want error", in, got)
		}
	}
}
