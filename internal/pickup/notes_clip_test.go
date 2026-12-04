package pickup

import (
	"strings"
	"testing"
)

// TestClipNeedsFormat 覆盖"是否值得交给模型排版"的判断
func TestClipNeedsFormat(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{"空文本", "   ", false},
		{"一句话", "明天上午十点开会", false},
		{"短链接", "https://a.cn", false},
		{"刚过阈值", "这是一段超过十六个字的需要排版的长文本内容", true},
		{"多行文本", "第一段\n第二段", false},
		{"长多行文本", "这是第一段比较长的内容，需要重新排版。\n这是第二段内容，也应该被整理。", true},
	}
	for _, c := range cases {
		if got := clipNeedsFormat(c.text); got != c.want {
			t.Errorf("%s: clipNeedsFormat(%q) = %v, want %v", c.name, c.text, got, c.want)
		}
	}
}

// TestNotesClipFormatShortPassthrough 短文本原样返回，不触发模型（未配置模型也不会报错）
func TestNotesClipFormatShortPassthrough(t *testing.T) {
	s := &HostService{}
	got, err := s.NotesClipFormat("  明天十点开会  ")
	if err != nil {
		t.Fatalf("短文本不应报错: %v", err)
	}
	if got != "明天十点开会" {
		t.Fatalf("短文本应原样返回, got %q", got)
	}
}

// TestNotesClipFormatTooLong 超长文本不截断，直接报错让前端原样插入
func TestNotesClipFormatTooLong(t *testing.T) {
	s := &HostService{}
	long := strings.Repeat("很长的内容。", clipMaxChars) // rune 数远超上限
	if _, err := s.NotesClipFormat(long); err == nil {
		t.Fatal("超长文本应返回 error（前端回落原样插入）")
	}
	if clipNeedsFormat(long) != true {
		t.Fatal("超长文本本身应判定为需要排版")
	}
}

// TestStripClipFence 只剥包裹整篇的一层围栏，正文内部代码块保留
func TestStripClipFence(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"无围栏", "## 标题\n\n正文", "## 标题\n\n正文"},
		{"整篇 markdown 围栏", "```markdown\n## 标题\n\n正文\n```", "## 标题\n\n正文"},
		{"整篇无语言围栏", "```\n正文\n```", "正文"},
		{"内部代码块保留", "先看代码：\n\n```go\nfmt.Println(1)\n```\n\n结束", "先看代码：\n\n```go\nfmt.Println(1)\n```\n\n结束"},
		{"只有开围栏不处理", "```go\nfmt.Println(1)", "```go\nfmt.Println(1)"},
	}
	for _, c := range cases {
		if got := stripClipFence(c.in); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}
