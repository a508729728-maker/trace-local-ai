package service

import (
	"strings"
	"testing"
)

// TestStripLeakedToolCalls 正文中的工具调用 JSON 必须被剥离，普通 JSON 代码块保留
func TestStripLeakedToolCalls(t *testing.T) {
	cases := []struct {
		name   string
		in     string
		leaked bool
		want   string
	}{
		{"裸 JSON", `{"action":"execute","source":"powershell -NoProfile -Command Get-ChildItem","timeout":60}`, true, ""},
		{"带正文", "我先找一下。\n" + `{"action":"execute","source":"dir"}` + "\n马上回来", true, "我先找一下。\n\n马上回来"},
		{"json 围栏", "```json\n{\"action\":\"search\",\"query\":\"合同\"}\n```", true, ""},
		{"tool_calls", `{"tool_calls":[{"id":"1"}]}`, true, ""},
		{"普通 JSON 保留", "```json\n{\"name\":\"张三\",\"age\":18}\n```", false, "```json\n{\"name\":\"张三\",\"age\":18}\n```"},
		{"普通文本", "今天天气不错，{} 表示空对象", false, "今天天气不错，{} 表示空对象"},
	}
	for _, c := range cases {
		got, leaked := stripLeakedToolCalls(c.in)
		if leaked != c.leaked {
			t.Errorf("%s: leaked=%v, want %v", c.name, leaked, c.leaked)
		}
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// TestToolCallFilterStreaming 工具调用 JSON 被拆成多个分片时同样要拦截
func TestToolCallFilterStreaming(t *testing.T) {
	f := newToolCallFilter()
	parts := []string{"我先", "在电脑里找一下。\n", `{"action": "exec`, `ute", "sou`, `rce": "powershell -c Get-ChildItem", "timeout": 60}`, "\n稍等"}
	var sb strings.Builder
	for _, p := range parts {
		sb.WriteString(f.Write(p))
	}
	sb.WriteString(f.Flush())

	if !f.Leaked() {
		t.Fatal("流式分片的工具调用 JSON 未被拦截")
	}
	got := sb.String()
	if strings.Contains(got, "action") || strings.Contains(got, "powershell") {
		t.Fatalf("工具调用 JSON 泄漏到正文: %q", got)
	}
	if !strings.Contains(got, "我先") || !strings.Contains(got, "稍等") {
		t.Fatalf("正常正文被误伤: %q", got)
	}
}

// TestToolCallFilterKeepsNormalJSON 正常 JSON 代码块分片透传
func TestToolCallFilterKeepsNormalJSON(t *testing.T) {
	f := newToolCallFilter()
	in := "结果如下：\n```json\n{\"total\": 3}\n```\n完"
	var sb strings.Builder
	for _, r := range in {
		sb.WriteString(f.Write(string(r)))
	}
	sb.WriteString(f.Flush())
	if f.Leaked() {
		t.Fatal("普通 JSON 被误判为工具调用")
	}
	if sb.String() != in {
		t.Fatalf("普通文本被改写: got %q, want %q", sb.String(), in)
	}
}
