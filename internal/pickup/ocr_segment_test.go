package pickup

import (
	"image"
	"image/color"
	"image/draw"
	"path/filepath"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// drawLongLine 构造长行测试图：白底、黑色字符块（模拟等宽字符），
// skip 返回 true 时跳过该字符位（制造比字间空隙更宽的「词间空格」）。
// 返回图与全部字符块矩形（用于断言切点未切断字符）。
func drawLongLine(w, h, pitch, cw int, skip func(x0 int) bool) (*image.RGBA, []image.Rectangle) {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.White}, image.Point{}, draw.Src)
	var rects []image.Rectangle
	top, bot := h/4, h*3/4
	for x0 := 0; x0+cw <= w; x0 += pitch {
		if skip != nil && skip(x0) {
			continue
		}
		r := image.Rect(x0, top, x0+cw, bot)
		draw.Draw(img, r, &image.Uniform{color.Black}, image.Point{}, draw.Src)
		rects = append(rects, r)
	}
	return img, rects
}

// TestSplitLineSegments_LongLineCutsAtGaps 长行切段主路径：
// naturalW=1920 → 切 3 段；段无缝覆盖整行；切点落在宽空隙内（不切断字符）；
// 每段 naturalW ≤ 768（保证 CTC 时间步充足）。
func TestSplitLineSegments_LongLineCutsAtGaps(t *testing.T) {
	const w, h = 1600, 40
	// 字符块 pitch=20 宽 12；两处 40px 宽空隙（词间空格放大版）供切点落入
	img, rects := drawLongLine(w, h, 20, 12, func(x0 int) bool {
		return (x0+12 > 520 && x0 < 560) || (x0+12 > 1050 && x0 < 1090)
	})
	naturalW := w * 48 / h // 1920
	segs := splitLineSegments(img, naturalW)
	if len(segs) != 3 {
		t.Fatalf("期望切 3 段，得到 %d 段", len(segs))
	}
	// 段为归一化副本（Min=原点），用累计宽度断言无缝覆盖整行
	cov, ranges := 0, make([][2]int, 0, len(segs))
	for i, s := range segs {
		if s.Rect.Min != (image.Point{}) {
			t.Fatalf("段 %d 未归一化: Min=%v", i, s.Rect.Min)
		}
		if s.Rect.Dy() != h {
			t.Fatalf("段 %d 高度改变: %d", i, s.Rect.Dy())
		}
		ranges = append(ranges, [2]int{cov, cov + s.Rect.Dx()})
		cov += s.Rect.Dx()
	}
	if cov != w {
		t.Fatalf("段未覆盖到行尾: %d != %d", cov, w)
	}
	// 每个字符块必须完整落在某一段内（切点未切断字符）
	for _, r := range rects {
		inside := false
		for _, rg := range ranges {
			if r.Min.X >= rg[0] && r.Max.X <= rg[1] {
				inside = true
				break
			}
		}
		if !inside {
			t.Fatalf("字符块 %v 被切点切断", r)
		}
	}
	// 每段 naturalW ≤ 768
	for i, s := range segs {
		if nw := recTargetWidth(s.Rect.Dx(), s.Rect.Dy(), 1<<30); nw > ocrRecSegMaxW {
			t.Fatalf("段 %d naturalW=%d 超过 %d", i, nw, ocrRecSegMaxW)
		}
	}
}

// TestSplitLineSegments_ShortLineNotSplit 短行不切段；恰越阈值触发切段。
func TestSplitLineSegments_ShortLineNotSplit(t *testing.T) {
	const w, h = 300, 40
	img, _ := drawLongLine(w, h, 20, 12, nil)
	if segs := splitLineSegments(img, w*48/h); len(segs) != 1 {
		t.Fatalf("短行 naturalW=%d 不应切段，得到 %d 段", w*48/h, len(segs))
	}
	if segs := splitLineSegments(img, 768); len(segs) != 1 {
		t.Fatalf("naturalW=768（阈值处）不应切段，得到 %d 段", len(segs))
	}
	if segs := splitLineSegments(img, 769); len(segs) != 2 {
		t.Fatalf("naturalW=769 应切 2 段，得到 %d 段", len(segs))
	}
}

// TestJoinSegments 拼接规则：字母数字边界补空格（还原被切走的词间空格），
// 中文/标点边界不补，空段不产生多余空格。
func TestJoinSegments(t *testing.T) {
	cases := []struct {
		parts []string
		want  string
	}{
		{[]string{"ab", "cd"}, "ab cd"},
		{[]string{"你好", "世界"}, "你好世界"},
		{[]string{"ab", "，"}, "ab，"},
		{[]string{"time=1", "9:28"}, "time=1 9:28"},
		{[]string{"a", "", "b"}, "ab"},
		{[]string{"", "def"}, "def"},
		{[]string{"def", ""}, "def"},
		{[]string{`19:28:27"`, "level=info"}, `19:28:27"level=info`},
	}
	for _, c := range cases {
		if got := joinSegments(c.parts); got != c.want {
			t.Errorf("joinSegments(%q) = %q, want %q", c.parts, got, c.want)
		}
	}
}

// TestRecognizeLineGuards recognizeLine 入口守卫回归（重构后仍生效）：
// 空文本条报错、近纯色判空不触发推理、非原点 Rect 视图自动归零不 panic。
func TestRecognizeLineGuards(t *testing.T) {
	dir := t.TempDir()
	rt := &Runtime{PluginDir: dir, Logger: utils.NewLoggerWithDir(filepath.Join(dir, "logs"))}
	defer rt.Logger.Close()
	o := NewOCRService(rt)

	if _, err := o.recognizeLine(image.NewRGBA(image.Rect(0, 0, 0, 0))); err == nil {
		t.Fatal("空文本条应返回错误")
	}
	flat := image.NewRGBA(image.Rect(0, 0, 100, 40))
	if txt, err := o.recognizeLine(flat); err != nil || txt != "" {
		t.Fatalf("近纯色应返回空: txt=%q err=%v", txt, err)
	}
	// SubImage 视图（Min.Y=10 ≠ 原点）必须被守卫归零处理
	view := flat.SubImage(image.Rect(0, 10, 100, 40)).(*image.RGBA)
	if _, err := o.recognizeLine(view); err != nil {
		t.Fatalf("SubImage 视图守卫失败: %v", err)
	}
}
