package pickup

import (
	"image"
	"image/color"
)

// recognizeStrip 识别单条（已切段）文本条：依次尝试多组预处理
// （原图 / 反色 / 宽图 / 反色+宽图）直至解码非空。
// 切段后每段 naturalW ≤ 768，宽图尝试用近自然分辨率（≤1280），
// CTC 时间步充足，是长行日志场景识别率的关键。
func (o *OCRService) recognizeStrip(crop *image.RGBA) (string, error) {
	boxW, boxH := crop.Rect.Dx(), crop.Rect.Dy()
	dark := bgLuma(crop) < 128
	recW := recTargetWidth(boxW, boxH, ocrRecMaxWidth)
	naturalW := recTargetWidth(boxW, boxH, 1<<30)

	// 重试编排：原图 320 → （深色底）反色 320 → 宽图 → （深色底）反色宽图。
	// 首选与训练一致的 320 宽；长条压到 320 会字符糊化，故放宽到 1280 重试。
	type attempt struct {
		invert bool
		w      int
	}
	attempts := []attempt{{w: recW}}
	if dark {
		attempts = append(attempts, attempt{invert: true, w: recW})
	}
	if naturalW > recW {
		wide := min(naturalW, ocrRecRetryMaxWidth)
		attempts = append(attempts, attempt{w: wide})
		if dark {
			attempts = append(attempts, attempt{invert: true, w: wide})
		}
	}

	var st recStats
	for i, a := range attempts {
		in := crop
		if a.invert {
			in = invertRGBA(crop)
		}
		txt, s, err := o.runRec(in, a.w)
		if err != nil {
			return "", err
		}
		st = s
		if txt != "" {
			if i > 0 {
				o.rt.Logger.Infof("[OCR] rec retry #%d hit (invert=%v width=%d): strip %dx%d",
					i, a.invert, a.w, boxW, boxH)
			}
			return txt, nil
		}
	}
	// 所有尝试均解码为空：输出末次统计帮助定位（topClass==0 说明输入整体命中
	// blank；topClass 命中字典说明有内容但被去重吞掉，是解码 bug 信号）。
	//
	// 降噪：topClass==0 且置信度高（≥0.9）说明模型"确信这里没有文字"——
	// 绝大多数是非文字检测框（图标/分隔线/纯色块），属正常结果而非故障。
	// 这类只记 Debug；只有模型给出非 blank 类却被吞掉（真正的解码异常）才记 Warn。
	confidentBlank := st.maxClass == 0 && st.maxProb >= 0.9
	if confidentBlank {
		o.rt.Logger.Debugf(
			"[OCR] rec decode empty (non-text box): strip %dx%d recW=%d seqLen=%d nonBlankSteps=%d/%d topStep=%d topProb=%.3f",
			boxW, boxH, st.recW, st.seqLen, st.nonBlankSteps, st.seqLen, st.maxStep, st.maxProb)
	} else {
		o.rt.Logger.Warnf(
			"[OCR] rec decode empty after %d attempt(s): strip %dx%d recW=%d seqLen=%d classes=%d nonBlankSteps=%d/%d topStep=%d topClass=%d topProb=%.3f",
			len(attempts), boxW, boxH, st.recW, st.seqLen, st.numClasses, st.nonBlankSteps, st.seqLen, st.maxStep, st.maxClass, st.maxProb)
	}
	return "", nil
}

// recTargetWidth 按 ocrRecHeight 高等比换算 rec 输入宽度，向上对齐 32 并限制在 [32, maxW]。
func recTargetWidth(boxW, boxH, maxW int) int {
	w := int(float64(boxW) * float64(ocrRecHeight) / float64(boxH))
	w = (w + 31) / 32 * 32
	if w < 32 {
		w = 32
	}
	if w > maxW {
		w = maxW
	}
	return w
}

// invertRGBA 返回反色副本（RGB 取 255-x，Alpha 置 255）。
// PP-OCR 训练数据以深字浅底为主，深色底重试时反色可显著提升解码命中率。
func invertRGBA(src *image.RGBA) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, src.Rect.Dx(), src.Rect.Dy()))
	for y := 0; y < src.Rect.Dy(); y++ {
		for x := 0; x < src.Rect.Dx(); x++ {
			c := src.RGBAAt(x, y)
			dst.SetRGBA(x, y, color.RGBA{255 - c.R, 255 - c.G, 255 - c.B, 255})
		}
	}
	return dst
}

// bgLuma 返回灰度直方图众数（0-255）。截图背景大面积平坦，众数即背景亮度。
func bgLuma(src *image.RGBA) int {
	hist := grayscaleHist(src)
	bg, bgCount := 0, 0
	for v, n := range hist {
		if n > bgCount {
			bg, bgCount = v, n
		}
	}
	return bg
}
