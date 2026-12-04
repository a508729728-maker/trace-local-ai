package media

// subtitle.go 字幕轨解析与切片合并（P0 §3.4）。
//
// 有字幕轨的视频走「零 ASR 成本」通道：ffmpeg 把字幕流转成 SRT（stdout），
// 这里只做纯文本解析与合并，便于单测且不依赖任何外部进程。

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// SubtitleCue 单条字幕及其时间区间（毫秒）。
type SubtitleCue struct {
	StartMs int64
	EndMs   int64
	Text    string
}

// SubtitleStream 字幕流元数据（来自 ffprobe）。
type SubtitleStream struct {
	Index int
	Codec string
}

// textSubtitleCodecs 可直接转成 SRT 的文本字幕编码。
// 位图字幕（PGS/DVD/DVB）需要 OCR，P0 不做，遇到时按「无字幕轨」处理走 ASR。
var textSubtitleCodecs = map[string]struct{}{
	"subrip": {}, "srt": {}, "ass": {}, "ssa": {}, "mov_text": {},
	"webvtt": {}, "text": {}, "microdvd": {}, "subviewer": {},
	"sami": {}, "realtext": {}, "subviewer1": {},
}

// PickSubtitleStream 在字幕流中选一条可转文本的（按出现顺序取第一条）。
// 只有位图字幕时返回 ok=false，由调用方回退 ASR。
func PickSubtitleStream(streams []SubtitleStream) (SubtitleStream, bool) {
	for _, s := range streams {
		if _, ok := textSubtitleCodecs[strings.ToLower(s.Codec)]; ok {
			return s, true
		}
	}
	return SubtitleStream{}, false
}

// ParseSRT 解析 SRT 文本；畸形段直接跳过，不返回错误（字幕是增强信息，不值得让整条链路失败）。
func ParseSRT(data string) []SubtitleCue {
	data = strings.TrimPrefix(data, "\ufeff") // Windows 工具常见 BOM
	data = strings.ReplaceAll(data, "\r\n", "\n")
	data = strings.ReplaceAll(data, "\r", "\n")

	var cues []SubtitleCue
	for _, block := range strings.Split(data, "\n\n") {
		if cue, ok := parseSRTBlock(block); ok {
			cues = append(cues, cue)
		}
	}
	return cues
}

// parseSRTBlock 解析单个字幕块：可选序号行 + 时间行 + 若干正文行。
func parseSRTBlock(block string) (SubtitleCue, bool) {
	lines := strings.Split(strings.TrimSpace(block), "\n")
	if len(lines) < 2 {
		return SubtitleCue{}, false
	}
	// 序号行可省略：首行不是时间行时向下找
	timeLine := -1
	for i, line := range lines {
		if strings.Contains(line, "-->") {
			timeLine = i
			break
		}
	}
	if timeLine < 0 || timeLine == len(lines)-1 {
		return SubtitleCue{}, false
	}

	startMs, endMs, ok := parseSRTTimestampLine(lines[timeLine])
	if !ok || endMs < startMs {
		return SubtitleCue{}, false
	}
	text := strings.TrimSpace(strings.Join(lines[timeLine+1:], "\n"))
	if text == "" {
		return SubtitleCue{}, false
	}
	return SubtitleCue{StartMs: startMs, EndMs: endMs, Text: text}, true
}

// parseSRTTimestampLine 解析 "00:00:01,000 --> 00:00:04,000"（容忍 "." 分隔毫秒与尾部定位参数）。
func parseSRTTimestampLine(line string) (int64, int64, bool) {
	left, right, ok := strings.Cut(line, "-->")
	if !ok {
		return 0, 0, false
	}
	// 时间行右侧可能带 "X1:.. Y1:.." 定位参数，只取第一个字段
	fields := strings.Fields(strings.TrimSpace(right))
	if len(fields) == 0 {
		return 0, 0, false
	}
	right = fields[0]
	start, ok := ParseTimestampMs(strings.TrimSpace(left))
	if !ok {
		return 0, 0, false
	}
	end, ok := ParseTimestampMs(right)
	if !ok {
		return 0, 0, false
	}
	return start, end, true
}

// ParseTimestampMs 解析 [HH:]MM:SS[.,mmm] 形式的时间戳。
func ParseTimestampMs(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	s = strings.Replace(s, ",", ".", 1)

	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	// 补全为 时:分:秒
	if len(parts) == 2 {
		parts = append([]string{"0"}, parts...)
	}
	hours, err := strconv.Atoi(parts[0])
	if err != nil || hours < 0 {
		return 0, false
	}
	minutes, err := strconv.Atoi(parts[1])
	if err != nil || minutes < 0 {
		return 0, false
	}
	secPart, fracPart, _ := strings.Cut(parts[2], ".")
	seconds, err := strconv.Atoi(secPart)
	if err != nil || seconds < 0 {
		return 0, false
	}
	ms := int64(0)
	if fracPart != "" {
		// 毫秒位补齐/截断到 3 位
		if len(fracPart) > 3 {
			fracPart = fracPart[:3]
		}
		for len(fracPart) < 3 {
			fracPart += "0"
		}
		v, err := strconv.Atoi(fracPart)
		if err != nil {
			return 0, false
		}
		ms = int64(v)
	}
	total := (int64(hours)*3600+int64(minutes)*60+int64(seconds))*1000 + ms
	return total, true
}

// GroupCues 把逐句字幕合并为切片：单段不超过 maxSeconds 秒 / maxChars 字，
// 不把单句拆开（一条字幕自身超限时独占一段）。
func GroupCues(cues []SubtitleCue, maxSeconds, maxChars int) []SubtitleCue {
	if maxSeconds <= 0 {
		maxSeconds = SubtitleChunkSeconds
	}
	if maxChars <= 0 {
		maxChars = SubtitleChunkMaxChars
	}
	maxMs := int64(maxSeconds) * 1000

	sorted := make([]SubtitleCue, 0, len(cues))
	for _, c := range cues {
		if strings.TrimSpace(c.Text) == "" || c.EndMs < c.StartMs {
			continue
		}
		sorted = append(sorted, SubtitleCue{StartMs: c.StartMs, EndMs: c.EndMs, Text: strings.TrimSpace(c.Text)})
	}
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].StartMs < sorted[j].StartMs })

	var out []SubtitleCue
	var cur SubtitleCue
	curChars := 0
	flush := func() {
		if curChars == 0 {
			return
		}
		out = append(out, cur)
		cur = SubtitleCue{}
		curChars = 0
	}

	for _, c := range sorted {
		tooLong := curChars > 0 && (c.EndMs-cur.StartMs > maxMs || curChars+len([]rune(c.Text)) > maxChars)
		if tooLong {
			flush()
		}
		if curChars == 0 {
			cur.StartMs = c.StartMs
			cur.Text = c.Text
		} else {
			cur.Text += "\n" + c.Text
		}
		cur.EndMs = c.EndMs
		curChars += len([]rune(c.Text))
		if c.EndMs-c.StartMs > maxMs {
			flush() // 单句超限：独占一段
		}
	}
	flush()
	return out
}

// FormatClock 把毫秒时间格式化为 HH:MM:SS（用于帧切片占位正文与提示文案）。
func FormatClock(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	total := ms / 1000
	return fmt.Sprintf("%02d:%02d:%02d", total/3600, (total%3600)/60, total%60)
}
