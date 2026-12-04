package media

import "testing"

const sampleSRT = "\ufeff1\r\n00:00:01,000 --> 00:00:03,500\r\n第一句\r\n第二行\r\n\r\n" +
	"2\r\n00:00:03,600 --> 00:00:05,000\r\n第二句\r\n\r\n" +
	"3\r\n00:00:05,000 --> 00:00:06,000\r\n\r\n" + // 空正文应被跳过
	"4\r\n00:00:07,000 --> 00:00:08,000 X1:0 X2:100\r\n带定位参数\r\n\r\n" +
	"garbage block without arrow\r\n"

func TestParseSRT(t *testing.T) {
	cues := ParseSRT(sampleSRT)
	if len(cues) != 3 {
		t.Fatalf("cues = %d, want 3: %+v", len(cues), cues)
	}
	if cues[0].StartMs != 1000 || cues[0].EndMs != 3500 {
		t.Errorf("cue0 = %d-%d, want 1000-3500", cues[0].StartMs, cues[0].EndMs)
	}
	if cues[0].Text != "第一句\n第二行" {
		t.Errorf("cue0 text = %q", cues[0].Text)
	}
	if cues[2].StartMs != 7000 || cues[2].Text != "带定位参数" {
		t.Errorf("cue2 = %+v", cues[2])
	}
}

func TestParseTimestampMs(t *testing.T) {
	cases := []struct {
		in   string
		want int64
		ok   bool
	}{
		{"00:00:01,500", 1500, true},
		{"00:00:01.5", 1500, true},
		{"01:02:03,004", 3723004, true},
		{"02:03", 123000, true}, // 两段按 MM:SS 处理
		{"", 0, false},
		{"bad", 0, false},
		{"-1:00:00", 0, false},
	}
	for _, c := range cases {
		got, ok := ParseTimestampMs(c.in)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("ParseTimestampMs(%q) = %d,%v want %d,%v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestGroupCues(t *testing.T) {
	cues := []SubtitleCue{
		{StartMs: 1000, EndMs: 2000, Text: "a"},
		{StartMs: 2100, EndMs: 3000, Text: "b"},
		{StartMs: 4000, EndMs: 5000, Text: "c"},
	}
	groups := GroupCues(cues, 60, 500)
	if len(groups) != 1 {
		t.Fatalf("groups = %d, want 1", len(groups))
	}
	if groups[0].StartMs != 1000 || groups[0].EndMs != 5000 || groups[0].Text != "a\nb\nc" {
		t.Errorf("group = %+v", groups[0])
	}

	// 字数上限触发切分（maxChars=2）
	groups = GroupCues(cues, 60, 2)
	if len(groups) != 2 {
		t.Fatalf("maxChars groups = %d, want 2", len(groups))
	}

	// 单句超时长：独占一段，不与其他句拼接
	long := []SubtitleCue{
		{StartMs: 0, EndMs: 120000, Text: "长句"},
		{StartMs: 121000, EndMs: 122000, Text: "短句"},
	}
	groups = GroupCues(long, 60, 500)
	if len(groups) != 2 || groups[0].Text != "长句" || groups[1].Text != "短句" {
		t.Fatalf("long cue groups = %+v", groups)
	}
}

func TestPickSubtitleStream(t *testing.T) {
	streams := []SubtitleStream{
		{Index: 2, Codec: "hdmv_pgs_subtitle"}, // 位图字幕跳过
		{Index: 5, Codec: "subrip"},
	}
	picked, ok := PickSubtitleStream(streams)
	if !ok || picked.Index != 5 {
		t.Fatalf("picked = %+v, ok = %v", picked, ok)
	}

	if _, ok := PickSubtitleStream([]SubtitleStream{{Index: 1, Codec: "dvd_subtitle"}}); ok {
		t.Fatal("bitmap-only subtitles should not be picked")
	}
}

func TestFormatClock(t *testing.T) {
	if got := FormatClock(3723004); got != "01:02:03" {
		t.Errorf("FormatClock = %q", got)
	}
}
