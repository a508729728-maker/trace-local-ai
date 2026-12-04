package media

// scene.go 场景切换抽帧的时间点解析与区间筛选（P0 §3.4）。
//
// ffmpeg 的 showinfo 滤镜把每一帧信息打到 stderr，形如：
//   [Parsed_showinfo_1 @ 000002...] n:  23 pts: 920000 pts_time:23 ... mean:[..]
// 这里只依赖 pts_time，不解析其余字段，避免 ffmpeg 版本差异导致解析失败。

import (
	"sort"
	"strconv"
	"strings"
)

// TimeRange 毫秒时间区间（含首含尾）。
type TimeRange struct {
	StartMs int64
	EndMs   int64
}

// ParseSceneTimes 从 showinfo 的 stderr 文本提取场景切换时间点（秒）。
//
// minGapSeconds 用于合并高频切换（同一镜头内的微小抖动），maxFrames 是硬预算：
// 两个保护都不可省略，否则快切视频会抽出上千帧。
func ParseSceneTimes(stderr string, minGapSeconds float64, maxFrames int) []float64 {
	if minGapSeconds <= 0 {
		minGapSeconds = SceneMinGapSeconds
	}
	if maxFrames <= 0 {
		maxFrames = SceneMaxFrames
	}

	var times []float64
	for _, line := range strings.Split(stderr, "\n") {
		t, ok := parsePtsTime(line)
		if !ok {
			continue
		}
		if n := len(times); n > 0 && t-times[n-1] < minGapSeconds {
			continue
		}
		times = append(times, t)
		if len(times) >= maxFrames {
			break
		}
	}
	return times
}

// parsePtsTime 从单行 showinfo 日志取 pts_time 的数值。
func parsePtsTime(line string) (float64, bool) {
	const key = "pts_time:"
	pos := strings.Index(line, key)
	if pos < 0 {
		return 0, false
	}
	rest := strings.TrimSpace(line[pos+len(key):])
	if rest == "" {
		return 0, false
	}
	end := strings.IndexAny(rest, " \t,")
	if end >= 0 {
		rest = rest[:end]
	}
	v, err := strconv.ParseFloat(rest, 64)
	if err != nil || v < 0 {
		return 0, false
	}
	return v, true
}

// FilterTimesOutside 丢弃落在 blocked 区间内的时间点（用于「仅对无对白区间补帧」）。
func FilterTimesOutside(times []float64, blocked []TimeRange) []float64 {
	if len(blocked) == 0 || len(times) == 0 {
		return times
	}
	out := make([]float64, 0, len(times))
	for _, t := range times {
		ms := int64(t * 1000)
		if IsTimeBlocked(ms, blocked) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// IsTimeBlocked 判断某个毫秒时间点是否落在任一区间内。
func IsTimeBlocked(ms int64, blocked []TimeRange) bool {
	for _, r := range blocked {
		if ms >= r.StartMs && ms <= r.EndMs {
			return true
		}
	}
	return false
}

// MergeTimeRanges 合并重叠/相邻（间隙 ≤ gapMs）的区间，供对白区间压缩使用。
func MergeTimeRanges(ranges []TimeRange, gapMs int64) []TimeRange {
	if len(ranges) == 0 {
		return nil
	}
	sorted := make([]TimeRange, len(ranges))
	copy(sorted, ranges)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].StartMs < sorted[j].StartMs })

	out := []TimeRange{sorted[0]}
	for _, r := range sorted[1:] {
		last := &out[len(out)-1]
		if r.StartMs <= last.EndMs+gapMs {
			if r.EndMs > last.EndMs {
				last.EndMs = r.EndMs
			}
			continue
		}
		out = append(out, r)
	}
	return out
}
