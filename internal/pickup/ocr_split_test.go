package pickup

import (
	"image"
	"image/color"
	"image/draw"
	"testing"
)

// newBarsImg 生成 bg 底色、按 (y0,y1) 画 fg 横条的测试图（横条模拟文字行）
func newBarsImg(w, h int, bg, fg color.Color, bars ...[2]int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), &image.Uniform{bg}, image.Point{}, draw.Src)
	for _, b := range bars {
		draw.Draw(img, image.Rect(0, b[0], w, b[1]), &image.Uniform{fg}, image.Point{}, draw.Src)
	}
	return img
}

// TestCopySubRGBA 拷贝子区必须为原点 (0,0) 的独立图且像素一一对应。
// 回归背景：曾用 SubImage 返回 Rect.Min.Y=s[0]≠0 的视图，下游 scaleImage 以
// 局部坐标采样时标准库判定坐标在 Rect 外 → 全部返回透明黑 → rec 收到全黑图全 blank。
func TestCopySubRGBA(t *testing.T) {
	src := newBarsImg(100, 60, color.Black, color.White, [2]int{10, 25}, [2]int{40, 55})

	line := copySubRGBA(src, image.Rect(0, 40, 100, 55))
	if line.Rect.Min != (image.Point{}) {
		t.Fatalf("拷贝图原点必须为 (0,0): got=%v", line.Rect.Min)
	}
	if line.Rect.Dx() != 100 || line.Rect.Dy() != 15 {
		t.Fatalf("拷贝图尺寸不符: got=%dx%d want=100x15", line.Rect.Dx(), line.Rect.Dy())
	}
	for y := 0; y < 15; y++ {
		for x := 0; x < 100; x++ {
			if got, want := line.RGBAAt(x, y), src.RGBAAt(x, y+40); got != want {
				t.Fatalf("像素错位 (%d,%d): got=%v want=%v", x, y, got, want)
			}
		}
	}
}

// TestSplitLinesNotAllBlack 端到端回归：切行拷贝后的行图经 scaleImage 必须含非黑像素。
// 若退回 SubImage 路径，此断言必然失败（全黑图）——锁死坐标 bug 不复发。
func TestSplitLinesNotAllBlack(t *testing.T) {
	// 模拟用户场景：深色主题日志区，黑底白字两行
	img := newBarsImg(289, 691, color.Black, color.White, [2]int{20, 45}, [2]int{120, 145})

	for _, s := range splitTextLines(img) {
		line := copySubRGBA(img, image.Rect(0, s[0], img.Rect.Dx(), s[1]))
		scaled := scaleImage(line, 320, 48)
		nonBlack := 0
		for y := 0; y < 48; y++ {
			for x := 0; x < 320; x++ {
				r, g, b, _ := scaled.RGBAAt(x, y).RGBA()
				if r|g|b > 0x2000 {
					nonBlack++
				}
			}
		}
		if nonBlack == 0 {
			t.Fatalf("行 y=%d..%d 缩放后全黑（SubImage 坐标 bug 复发）", s[0], s[1])
		}
	}
}

// TestSplitTextLines 多行文本块水平投影切行（v0.1.5 修复：竖长多行选区被压成单行条致全 blank）
func TestSplitTextLines(t *testing.T) {
	cases := []struct {
		name string
		img  *image.RGBA
		want [][2]int // nil 表示期望切不出多段（走单行路径）
	}{
		{"浅色主题两行", newBarsImg(200, 100, color.White, color.Black, [2]int{10, 30}, [2]int{50, 70}), [][2]int{{10, 30}, {50, 70}}},
		{"深色主题两行", newBarsImg(200, 100, color.Black, color.White, [2]int{10, 30}, [2]int{50, 70}), [][2]int{{10, 30}, {50, 70}}},
		{"单行不切", newBarsImg(200, 80, color.White, color.Black, [2]int{10, 40}), nil},
		{"行内小空隙不切断", newBarsImg(200, 120, color.White, color.Black, [2]int{10, 35}, [2]int{37, 62}), nil},
		{"细线噪声被过滤", newBarsImg(200, 100, color.White, color.Black, [2]int{0, 2}, [2]int{10, 30}, [2]int{50, 70}), [][2]int{{10, 30}, {50, 70}}},
		{"图太小不切", newBarsImg(50, 10, color.White, color.Black, [2]int{2, 8}), nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := splitTextLines(c.img)
			if len(got) != len(c.want) {
				t.Fatalf("段数不符: got=%v want=%v", got, c.want)
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Fatalf("第 %d 段不符: got=%v want=%v", i, got[i], c.want[i])
				}
			}
		})
	}
}

// TestRecNormalize rec 归一化必须为 (x-0.5)/0.5（即 x*2-1，值域 [-1,1]）且按 NCHW 布局。
// 回归背景：曾误用 det 的 ImageNet mean/std（0.485/0.229 等）致 rec 输入分布畸变、
// 识别恒空——这是 v0.1.6 修复的真正根因，此测试锁死不再复发。
func TestRecNormalize(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 4, ocrRecHeight))
	// 左半白右半黑（32 宽对齐用 4 宽即可，函数不关心对齐）
	for y := 0; y < ocrRecHeight; y++ {
		for x := 0; x < 4; x++ {
			if x < 2 {
				img.SetRGBA(x, y, color.RGBA{255, 255, 255, 255})
			} else {
				img.SetRGBA(x, y, color.RGBA{0, 0, 0, 255})
			}
		}
	}

	got := recNormalize(img, 4)
	if len(got) != 3*ocrRecHeight*4 {
		t.Fatalf("长度不符: got=%d want=%d", len(got), 3*ocrRecHeight*4)
	}
	idx := func(x, y int) int { return y*4 + x }
	// 白像素 → +1.0；黑像素 → -1.0
	if got[idx(0, 0)] != 1.0 || got[ocrRecHeight*4+idx(0, 0)] != 1.0 || got[2*ocrRecHeight*4+idx(0, 0)] != 1.0 {
		t.Fatalf("白像素应归一化为 +1: R=%v G=%v B=%v",
			got[idx(0, 0)], got[ocrRecHeight*4+idx(0, 0)], got[2*ocrRecHeight*4+idx(0, 0)])
	}
	if got[idx(2, 0)] != -1.0 || got[ocrRecHeight*4+idx(2, 0)] != -1.0 || got[2*ocrRecHeight*4+idx(2, 0)] != -1.0 {
		t.Fatalf("黑像素应归一化为 -1: R=%v G=%v B=%v",
			got[idx(2, 0)], got[ocrRecHeight*4+idx(2, 0)], got[2*ocrRecHeight*4+idx(2, 0)])
	}
	// 中间灰 → 0
	mid := color.RGBA{128, 128, 128, 255}
	img.SetRGBA(0, 0, mid)
	got = recNormalize(img, 4)
	expect := float32(128)/255.0*2 - 1
	if diff := got[0] - expect; diff > 1e-5 || diff < -1e-5 {
		t.Fatalf("灰度128应归一化为 %.5f: got=%v", expect, got[0])
	}
}

// TestRecTargetWidth 宽度换算：等比、向上 32 对齐、边界钳制。
func TestRecTargetWidth(t *testing.T) {
	cases := []struct {
		name       string
		boxW, boxH int
		maxW       int
		want       int
	}{
		{"等比对齐32", 320, 48, 320, 320},
		{"小图下限32", 10, 100, 320, 32},
		{"长行钳制上限", 2000, 48, 320, 320},
		{"宽图重试上限800", 2000, 48, 800, 800},
		{"自然宽对齐", 640, 48, 1 << 30, 640},
		{"竖条取下限", 20, 60, 320, 32},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := recTargetWidth(c.boxW, c.boxH, c.maxW); got != c.want {
				t.Fatalf("recTargetWidth(%d,%d,%d)=%d want=%d", c.boxW, c.boxH, c.maxW, got, c.want)
			}
		})
	}
}

// TestInvertRGBA 反色：RGB 取 255-x，Alpha 置 255（PP-OCR 深色底重试用）。
func TestInvertRGBA(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 2, 1))
	src.SetRGBA(0, 0, color.RGBA{10, 20, 30, 200})
	src.SetRGBA(1, 0, color.RGBA{255, 255, 255, 255})

	inv := invertRGBA(src)
	if inv.Rect.Dx() != 2 || inv.Rect.Dy() != 1 {
		t.Fatalf("尺寸不符: %v", inv.Rect)
	}
	if got := inv.RGBAAt(0, 0); got.R != 245 || got.G != 235 || got.B != 225 || got.A != 255 {
		t.Fatalf("反色错位: got=%v", got)
	}
	if got := inv.RGBAAt(1, 0); got.R != 0 || got.G != 0 || got.B != 0 || got.A != 255 {
		t.Fatalf("白反色应为黑: got=%v", got)
	}
}

// TestBgLuma 背景亮度 = 灰度直方图众数（大面积背景像素占主导）。
func TestBgLuma(t *testing.T) {
	// 100x100 白底 + 一条 20px 高黑条 → 众数应为白（255）
	img := newBarsImg(100, 100, color.White, color.Black, [2]int{0, 20})
	if got := bgLuma(img); got != 255 {
		t.Fatalf("白底众数应为 255: got=%d", got)
	}
	// 黑底 + 一条 20px 高白条 → 众数应为黑（0）
	img = newBarsImg(100, 100, color.Black, color.White, [2]int{0, 20})
	if got := bgLuma(img); got != 0 {
		t.Fatalf("黑底众数应为 0: got=%d", got)
	}
}

// TestIsNearFlat 近纯色判空：纯色或极低对比 → true；有文字内容 → false。
func TestIsNearFlat(t *testing.T) {
	flat := newBarsImg(50, 20, color.RGBA{128, 128, 128, 255}, color.RGBA{128, 128, 128, 255})
	if !isNearFlat(flat, 16) {
		t.Fatal("纯灰图应判为近纯色")
	}
	text := newBarsImg(50, 20, color.White, color.Black, [2]int{5, 15})
	if isNearFlat(text, 16) {
		t.Fatal("黑白对比图不应判为近纯色")
	}
}

// TestCtcDecode CTC 贪心解码：blank 去重、重复折叠、空格类映射。
// 回归背景：历史错误假设 ① blank 是最后一类 ② dict[bestIdx] 直接取字，均致乱码/恒空。
func TestCtcDecode(t *testing.T) {
	// 构造 3 类：0=blank、1='中'（dict[0]）、2=空格（len(dict)+1=2）
	dict := []string{"中"}
	numClasses := 3
	seqLen := 5
	data := make([]float32, seqLen*numClasses)
	// 时间步: blank, '中', '中'(重复应折叠), blank, '中'
	pattern := []int{0, 1, 1, 0, 1}
	for step, cls := range pattern {
		for c := 0; c < numClasses; c++ {
			if c == cls {
				data[step*numClasses+c] = 0.9
			} else {
				data[step*numClasses+c] = 0.1
			}
		}
	}

	text, st := ctcDecode(data, seqLen, numClasses, dict)
	if text != "中中" {
		t.Fatalf("解码结果不符: got=%q want=%q", text, "中中")
	}
	if st.nonBlankSteps != 3 {
		t.Fatalf("nonBlankSteps 不符: got=%d want=3", st.nonBlankSteps)
	}
	if st.seqLen != 5 || st.numClasses != 3 {
		t.Fatalf("统计不符: seqLen=%d numClasses=%d", st.seqLen, st.numClasses)
	}

	// 全 blank → 空文本
	allBlank := make([]float32, seqLen*numClasses)
	for step := 0; step < seqLen; step++ {
		allBlank[step*numClasses] = 0.9
	}
	text, _ = ctcDecode(allBlank, seqLen, numClasses, dict)
	if text != "" {
		t.Fatalf("全 blank 应解码为空: got=%q", text)
	}

	// 空格类（idx = len(dict)+1 = 2）→ 输出空格
	spaceData := make([]float32, 2*numClasses)
	spaceData[0*numClasses] = 0.9   // blank
	spaceData[1*numClasses+2] = 0.9 // 空格类
	text, _ = ctcDecode(spaceData, 2, numClasses, dict)
	if text != " " {
		t.Fatalf("空格类应输出空格: got=%q", text)
	}
}
