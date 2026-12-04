package media

import "testing"

const sampleShowinfo = "[Parsed_showinfo_1 @ 000002] n:   0 pts:      0 pts_time:0 duration:512 duration_time:0.04\r\n" +
	"[Parsed_showinfo_1 @ 000002] n:  10 pts: 512000 pts_time:0.5 duration:512 duration_time:0.04\r\n" +
	"[Parsed_showinfo_1 @ 000002] n:  60 pts:1536000 pts_time:3.2 duration:512 duration_time:0.04\r\n" +
	"[Parsed_showinfo_1 @ 000002] n:  90 pts:2304000 pts_time:4.8 duration:512 duration_time:0.04\r\n" +
	"[Parsed_showinfo_1 @ 000002] n: 120 pts:3072000 pts_time:9.1 duration:512 duration_time:0.04\r\n" +
	"frame=  120 fps=0.0 q=-0.0 size=N/A time=00:00:09.60 bitrate=N/A speed=10x\r\n"

func TestParseSceneTimes(t *testing.T) {
	// minGap=2s：0.5 与 0 相差不足 2s 被合并，3.2/4.8 也被合并，9.1 保留
	times := ParseSceneTimes(sampleShowinfo, 2, 500)
	want := []float64{0, 3.2, 9.1}
	if len(times) != len(want) {
		t.Fatalf("times = %v, want %v", times, want)
	}
	for i := range want {
		if times[i] != want[i] {
			t.Fatalf("times = %v, want %v", times, want)
		}
	}
}

func TestParseSceneTimesBudget(t *testing.T) {
	times := ParseSceneTimes(sampleShowinfo, 0.1, 2)
	if len(times) != 2 {
		t.Fatalf("times = %v, want capped at 2", times)
	}
}

func TestFilterTimesOutside(t *testing.T) {
	times := []float64{1, 5, 9, 12}
	blocked := []TimeRange{{StartMs: 4000, EndMs: 6000}, {StartMs: 11000, EndMs: 13000}}
	got := FilterTimesOutside(times, blocked)
	want := []float64{1, 9}
	if len(got) != len(want) {
		t.Fatalf("got = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got = %v, want %v", got, want)
		}
	}
}

func TestMergeTimeRanges(t *testing.T) {
	in := []TimeRange{{StartMs: 10000, EndMs: 12000}, {StartMs: 0, EndMs: 3000}, {StartMs: 2900, EndMs: 4000}, {StartMs: 20000, EndMs: 21000}}
	got := MergeTimeRanges(in, 500)
	want := []TimeRange{{StartMs: 0, EndMs: 4000}, {StartMs: 10000, EndMs: 12000}, {StartMs: 20000, EndMs: 21000}}
	if len(got) != len(want) {
		t.Fatalf("got = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got = %+v, want %+v", got, want)
		}
	}
}

func TestIsTimeBlocked(t *testing.T) {
	ranges := []TimeRange{{StartMs: 1000, EndMs: 2000}}
	if !IsTimeBlocked(1500, ranges) || IsTimeBlocked(2001, ranges) {
		t.Fatal("IsTimeBlocked boundary check failed")
	}
}
