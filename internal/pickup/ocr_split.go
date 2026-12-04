package pickup

import (
	"image"
	"math"
)

// copySubRGBA 拷贝 src 的子区域为原点 (0,0) 的独立紧凑 RGBA。
// ⚠️ 必须拷贝而非 SubImage：下游 recognizeLine → scaleImage/sampleBilinear 以
// 「从 0 起算的局部坐标」调用 RGBAAt，而 SubImage 返回的图像 Rect.Min.Y = s[0] ≠ 0，
// 标准库判定坐标落在 Rect 外 → 全部采样返回透明黑 (0,0,0,0) → rec 收到全黑图，
// 所有时间步恒定命中 blank（案例：11 行解码输出一字不差 topProb=0.927）→ 解码为空。
func copySubRGBA(src *image.RGBA, r image.Rectangle) *image.RGBA {
	r = r.Intersect(src.Rect)
	dst := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			dst.Set(x-r.Min.X, y-r.Min.Y, src.RGBAAt(x, y))
		}
	}
	return dst
}

// splitLineSegments 把过长的单行文本条按列前景投影切成 n 段（原点矩形副本）。
// n = ceil(naturalW / ocrRecSegMaxW)，保证每段 naturalW ≤ 768（CTC 时间步充足）。
// 切点选择：在均分位置 ±h/2 搜索窗口内，优先取「最宽低前景连续区段」的中点
// （大概率是词间空格），无低前景区段时退化为平滑前景最小值列（字间空隙），
// 尽量避免切断字符；两侧前景判定与 splitTextLines 保持一致。
func splitLineSegments(crop *image.RGBA, naturalW int) []*image.RGBA {
	w, h := crop.Rect.Dx(), crop.Rect.Dy()
	if w <= 0 || h <= 0 || naturalW <= ocrRecSegMaxW {
		return []*image.RGBA{crop}
	}
	n := (naturalW + ocrRecSegMaxW - 1) / ocrRecSegMaxW
	if n < 2 {
		return []*image.RGBA{crop}
	}

	// 列前景计数（前景 = |灰度 − 背景| > 60，与 splitTextLines 同一套判定）
	hist := grayscaleHist(crop)
	bg, bgCount := 0, 0
	for v, c := range hist {
		if c > bgCount {
			bg, bgCount = v, c
		}
	}
	const fgDelta = 60
	colFg := make([]int, w)
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			c := crop.RGBAAt(x, y)
			gray := (int(c.R)*299 + int(c.G)*587 + int(c.B)*114) / 1000
			d := gray - bg
			if d < 0 {
				d = -d
			}
			if d > fgDelta {
				colFg[x]++
			}
		}
	}

	// 低前景列阈值：字间空隙在抗锯齿下可能残留 1~2 个弱前景像素，
	// 词间空格列通常为 0；取 h/10 兼顾两种情况。
	gapTol := h / 10
	if gapTol < 1 {
		gapTol = 1
	}

	// 搜索窗口：±h/2（约 ±1~2 个字符宽），窗口过宽易把切点吸到远处标点。
	win := h / 2
	if win < 4 {
		win = 4
	}

	cuts := make([]int, 0, n-1)
	prev := 0
	for k := 1; k < n; k++ {
		center := k * w / n
		lo, hi := center-win, center+win
		if lo < prev+1 {
			lo = prev + 1 // 切点必须严格递增，保证段非空
		}
		if hi > w-1 {
			hi = w - 1
		}
		if lo > hi {
			continue
		}

		// 优先：窗口内最宽低前景连续区段的中点（词间空格）
		best, bestLen := -1, 0
		runStart := -1
		for x := lo; x <= hi+1; x++ {
			isGap := x <= hi && colFg[x] <= gapTol
			if isGap {
				if runStart < 0 {
					runStart = x
				}
				continue
			}
			if runStart >= 0 {
				if l := x - runStart; l > bestLen {
					bestLen, best = l, (runStart+x-1)/2
				}
				runStart = -1
			}
		}
		// 退化：无低前景区段 → 平滑前景最小值列（字间空隙）
		if best < 0 {
			minFg := math.MaxInt
			for x := lo; x <= hi; x++ {
				s := colFg[x]
				if x > lo {
					s += colFg[x-1]
				}
				if x < hi {
					s += colFg[x+1]
				}
				if s < minFg {
					minFg, best = s, x
				}
			}
		}
		cuts = append(cuts, best)
		prev = best
	}
	if len(cuts) == 0 {
		return []*image.RGBA{crop}
	}

	// 按切点生成段副本（必须 copySubRGBA 而非 SubImage，理由见其注释）
	segs := make([]*image.RGBA, 0, len(cuts)+1)
	start := 0
	for _, c := range cuts {
		if c-start < 4 {
			continue // 防御：极扁图切出过窄段则丢弃该切点
		}
		segs = append(segs, copySubRGBA(crop, image.Rect(start, 0, c, h)))
		start = c
	}
	if w-start >= 4 {
		segs = append(segs, copySubRGBA(crop, image.Rect(start, 0, w, h)))
	}
	if len(segs) <= 1 {
		return []*image.RGBA{crop}
	}
	return segs
}

// grayscaleHist 计算灰度直方图（ITU-R BT.601 加权）。
func grayscaleHist(src *image.RGBA) [256]int {
	var hist [256]int
	w, h := src.Rect.Dx(), src.Rect.Dy()
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := src.RGBAAt(x, y)
			hist[(int(c.R)*299+int(c.G)*587+int(c.B)*114)/1000]++
		}
	}
	return hist
}

// splitTextLines 按水平投影把文本块切成单行条，返回各行区间 [yStart, yEnd)。
// 背景亮度取灰度直方图众数（截图背景大面积平坦，众数即背景色，深色/浅色主题通用），
// 前景 = |灰度 − 背景| > 60；行前景像素阈值约 2% 宽度（滤单像素噪声）；
// 连续 3 行弱前景判定行间空隙；过滤高度 < 8px 的段（窗口边框/噪点）。
// 切不出 ≥2 段返回 nil，调用方走单行路径。
func splitTextLines(crop *image.RGBA) [][2]int {
	const minLineH = 8
	w, h := crop.Rect.Dx(), crop.Rect.Dy()
	if w <= 0 || h < 2*minLineH {
		return nil
	}

	// 背景亮度 = 灰度直方图众数
	hist := grayscaleHist(crop)
	bg, bgCount := 0, 0
	for v, n := range hist {
		if n > bgCount {
			bg, bgCount = v, n
		}
	}

	rowThresh := w / 50
	if rowThresh < 1 {
		rowThresh = 1
	}
	const fgDelta = 60
	const minGap = 3
	var strips [][2]int
	start, weak := -1, 0
	for y := 0; y < h; y++ {
		fg := 0
		for x := 0; x < w; x++ {
			c := crop.RGBAAt(x, y)
			gray := (int(c.R)*299 + int(c.G)*587 + int(c.B)*114) / 1000
			d := gray - bg
			if d < 0 {
				d = -d
			}
			if d > fgDelta {
				fg++
			}
		}
		if fg >= rowThresh {
			if start < 0 {
				start = y
			}
			weak = 0
		} else if start >= 0 {
			weak++
			if weak >= minGap {
				if y-weak+1-start >= minLineH {
					strips = append(strips, [2]int{start, y - weak + 1})
				}
				start, weak = -1, 0
			}
		}
	}
	if start >= 0 && h-start >= minLineH {
		strips = append(strips, [2]int{start, h})
	}
	if len(strips) < 2 {
		return nil
	}
	return strips
}
