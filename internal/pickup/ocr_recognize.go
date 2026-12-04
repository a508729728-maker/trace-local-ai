package pickup

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"strings"
	"time"

	"github.com/yalue/onnxruntime_go"
)

// ocrCloudTimeout 云端识别超时（截图提取为交互操作，超时不宜过长）
const ocrCloudTimeout = 30 * time.Second

// RecognizeImage 识别图片中的文字：统一分发入口。
// cloud 引擎且主程序已配置 OCR 模型时走云端识别，
// 未配置或云端失败自动回退本地模型，保证识别不中断。
func (o *OCRService) RecognizeImage(path string) (string, error) {
	if o.effectiveEngine() == ocrEngineCloud {
		if cfg := o.rt.ResolveGlobalOCR(); cfg != nil {
			text, err := cloudOCRRecognize(cfg, path, ocrCloudTimeout)
			if err == nil {
				o.rt.Logger.Infof("[OCR] Cloud recognize ok (model=%s)", cfg.Model)
				return text, nil
			}
			o.rt.Logger.Warnf("[OCR] Cloud recognize failed, fallback to local: %v", err)
		} else {
			o.rt.Logger.Warnf("[OCR] Cloud engine selected but OCR model not configured, fallback to local")
		}
	}
	return o.recognizeLocal(path)
}

// recognizeLocal 本地 ONNX 模型识别（mobile/server 档位随引擎选择自动取用）
func (o *OCRService) recognizeLocal(path string) (string, error) {
	if err := o.ensureReady(); err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return "", fmt.Errorf("图片解码失败（仅支持 PNG）: %w", err)
	}
	return o.recognize(img)
}

// RecognizeImageLocal 仅走本地模型识别（不查引擎配置、不走云端）。
// 供主程序内部批量文档 OCR（扫描版 PDF）调用：离线、免费、隐私不出本机。
func (o *OCRService) RecognizeImageLocal(path string) (string, error) {
	return o.recognizeLocal(path)
}

// recognize 核心识别流程：检测文本框 → 逐框识别 → 合并结果
func (o *OCRService) recognize(img image.Image) (string, error) {
	start := time.Now()
	boxes, err := o.detect(img)
	if err != nil {
		return "", fmt.Errorf("文字检测失败: %w", err)
	}
	o.rt.Logger.Infof("[OCR] Detected %d text boxes in %v", len(boxes), time.Since(start))

	if len(boxes) == 0 {
		return "", nil
	}
	var lines []string
	for i, b := range boxes {
		txt, err := o.recognizeCrop(img, b)
		if err != nil {
			// 识别报错必须可见：曾因 Debug 级日志被 info 级文件吞掉，
			// 无法区分「单框识别报错被跳过」与「解码输出为空」两类故障。
			o.rt.Logger.Warnf("[OCR] rec crop #%d failed (box %dx%d@%d,%d): %v", i, b.W, b.H, b.X, b.Y, err)
			continue
		}
		o.rt.Logger.Infof("[OCR] rec crop #%d (box %dx%d@%d,%d) -> %d chars", i, b.W, b.H, b.X, b.Y, len([]rune(txt)))
		if txt != "" {
			lines = append(lines, txt)
		}
	}
	return strings.Join(lines, "\n"), nil
}

// recognizeCrop 识别单个文本框内容（多行块自动切行 + 逐行 CTC 解码）
func (o *OCRService) recognizeCrop(img image.Image, b textBox) (string, error) {
	// 1. 裁剪出检测框
	crop := image.NewRGBA(image.Rect(0, 0, b.W, b.H))
	for y := 0; y < b.H; y++ {
		for x := 0; x < b.W; x++ {
			crop.Set(x, y, img.At(b.X+x, b.Y+y))
		}
	}
	// 2. 多行文本块切行：rec 是单行识别器，输入固定压成 48 高的“文本条”，
	// 整块多行内容按单行预处理会被等比压扁（案例：255×499 竖条选区 → 32×48，
	// 字符糊成噪点 → 全部时间步命中 blank → 解码为空「未识别到文字」）。
	// 按水平投影切成单行条后逐行识别；单行内容切不出多段，仍走原路径。
	if strips := splitTextLines(crop); len(strips) > 1 {
		var lines []string
		for _, s := range strips {
			line := copySubRGBA(crop, image.Rect(0, s[0], b.W, s[1]))
			txt, err := o.recognizeLine(line)
			if err != nil {
				o.rt.Logger.Warnf("[OCR] rec line y=%d..%d failed: %v", s[0], s[1], err)
				continue
			}
			if txt != "" {
				lines = append(lines, txt)
			}
		}
		o.rt.Logger.Infof("[OCR] crop %dx%d split into %d line(s)", b.W, b.H, len(strips))
		return strings.Join(lines, "\n"), nil
	}
	return o.recognizeLine(crop)
}

// recognizeLine 识别单行文本条：坐标守卫 → 近纯色快速判空 →
// 长行按列投影切段 → 逐段重试识别 → 按词边界规则拼接。
//
// 长行切段（v0.1.7）：rec 模型训练输入固定 320 宽，CTC 时间步 = 输入宽/8；
// 90 字符日志行 naturalW≈1700，压到 320 宽仅剩 40 个时间步——物理装不下，
// 且字符在 resize 中糊化后换任何模型都救不回（表现为整行输出错乱/全「2」）。
// 解法：按列前景投影在字间/词间空隙切成 n 段，每段以近自然分辨率走重试链。
//
// 系统性加固背景（v0.1.6）：此前单行选区也频繁识别为空，根因有二——
// ① rec 归一化误用 det 的 ImageNet mean/std，rec 输入分布整体畸变；
// ② SubImage 视图坐标未归零导致全黑输入（copySubRGBA 已修）。
// 本函数在修正归一化的基础上保留自愈重试链，避免「测一次补一次」的点状修复。
func (o *OCRService) recognizeLine(crop *image.RGBA) (string, error) {
	// 坐标不变式守卫（防御性自愈）：无论调用方传视图还是拷贝，
	// 统一规范化为原点矩形，杜绝界外坐标取到全 0 透明黑。
	if crop.Rect.Min != (image.Point{}) {
		crop = copySubRGBA(crop, crop.Rect)
	}
	boxW, boxH := crop.Rect.Dx(), crop.Rect.Dy()
	if boxW <= 0 || boxH <= 0 {
		return "", fmt.Errorf("空文本条 %dx%d", boxW, boxH)
	}
	// 近纯色（无明显内容）快速判空：不浪费推理，也不产生误导性告警。
	if isNearFlat(crop, 16) {
		return "", nil
	}

	// naturalW：按 48 高等比不封顶的目标宽，度量行的真实「字符密度」。
	naturalW := recTargetWidth(boxW, boxH, 1<<30)
	if naturalW <= ocrRecSegMaxW {
		return o.recognizeStrip(crop)
	}
	segs := splitLineSegments(crop, naturalW)
	if len(segs) <= 1 {
		return o.recognizeStrip(crop)
	}
	o.rt.Logger.Infof("[OCR] long line %dx%d (naturalW=%d) split into %d segment(s)",
		boxW, boxH, naturalW, len(segs))

	// 逐段识别：单段失败不整体失败，其余段照常输出。
	parts := make([]string, 0, len(segs))
	for i, seg := range segs {
		txt, err := o.recognizeStrip(seg)
		if err != nil {
			o.rt.Logger.Warnf("[OCR] rec segment %d/%d failed: %v", i+1, len(segs), err)
			txt = ""
		}
		parts = append(parts, txt)
	}
	return joinSegments(parts), nil
}

// joinSegments 拼接切段识别结果：左右段边界字符均为字母/数字时补一个空格
// （切点大概率落在词间空格列，空格被切走后由拼接规则还原）；
// 中文/标点边界不补空格，空段不产生多余空格。
func joinSegments(parts []string) string {
	var b strings.Builder
	for i, p := range parts {
		if i > 0 && needSegSpace(parts[i-1], p) {
			b.WriteByte(' ')
		}
		b.WriteString(p)
	}
	return b.String()
}

// needSegSpace 判断两段拼接处是否需要补空格。
func needSegSpace(left, right string) bool {
	if left == "" || right == "" {
		return false
	}
	l := []rune(left)
	r := []rune(right)
	return isASCIILetterOrDigit(l[len(l)-1]) && isASCIILetterOrDigit(r[0])
}

// isASCIILetterOrDigit 是否 ASCII 字母或数字（拼接补空格判定用）。
func isASCIILetterOrDigit(r rune) bool {
	return (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
}

// runRec 单次识别推理：缩放到 48 高（宽 recW）→ recNormalize → ONNX → ctcDecode。
// outShape 动态维填充逻辑：[0]=1、[1]=recW/8（PP-OCR 宽度下采样 1/8，
// 必须与输入宽度一致，否则 ORT 形状校验失败——曾硬编码 64 致所有文本框被跳过）、
// [2]=len(dict)+2。
func (o *OCRService) runRec(crop *image.RGBA, recW int) (string, recStats, error) {
	var st recStats
	st.recW = recW

	scaled := scaleImage(crop, recW, ocrRecHeight)
	input := recNormalize(scaled, recW)

	o.mu.Lock()
	sess := o.recSess
	dict := o.dict
	outShape := make([]int64, len(o.recOutShape))
	copy(outShape, o.recOutShape)
	o.mu.Unlock()

	inTensor, err := onnxruntime_go.NewTensor([]int64{1, 3, ocrRecHeight, int64(recW)}, input)
	if err != nil {
		return "", st, err
	}
	defer inTensor.Destroy()

	for i, d := range outShape {
		if d <= 0 {
			switch i {
			case 0:
				outShape[i] = 1
			case 1:
				outShape[i] = int64(recW / 8)
			case 2:
				outShape[i] = int64(len(dict) + 2)
			}
		}
	}
	numClasses := int(outShape[2])
	if numClasses <= 0 {
		numClasses = len(dict) + 2
	}
	seqLen := int(outShape[1])
	if seqLen <= 0 {
		seqLen = recW / 8
	}

	outTensor, err := onnxruntime_go.NewEmptyTensor[float32](outShape)
	if err != nil {
		return "", st, err
	}
	defer outTensor.Destroy()

	if err := sess.Run([]onnxruntime_go.Value{inTensor}, []onnxruntime_go.Value{outTensor}); err != nil {
		return "", st, err
	}

	text, st := ctcDecode(outTensor.GetData(), seqLen, numClasses, dict)
	return text, st, nil
}

// recNormalize rec 输入归一化：x/255 → (x-0.5)/0.5（等价 x*2-1）→ NCHW，值域 [-1,1]。
// ⚠️ 必须与 PP-OCR rec 训练预处理一致（mean=std=127.5）。
// 曾误用 det 的 ImageNet mean/std（0.485/0.229 等），rec 输入分布整体畸变，
// 识别率大幅下降甚至恒空——这是「单行选区也识别不到」的真正根因。
// det 模型确实使用 ImageNet 归一化（两模型预处理不同），det 路径保持不动。
func recNormalize(scaled *image.RGBA, recW int) []float32 {
	input := make([]float32, 3*ocrRecHeight*recW)
	for y := 0; y < ocrRecHeight; y++ {
		for x := 0; x < recW; x++ {
			c := scaled.RGBAAt(x, y)
			rf, gf, bf := float32(c.R)/255.0, float32(c.G)/255.0, float32(c.B)/255.0
			idx := y*recW + x
			input[idx] = rf*2 - 1
			input[recW*ocrRecHeight+idx] = gf*2 - 1
			input[2*recW*ocrRecHeight+idx] = bf*2 - 1
		}
	}
	return input
}

// ctcDecode CTC 贪心解码：逐时间步 argmax → 去重 → 去 blank，附解码统计。
// PP-OCR 约定：第 0 类为 blank（占位与重复去重）；第 1..len(dict) 类依次对应
// dict[0..len(dict)-1]（字符 = dict[idx-1]）；末类 len(dict)+1 为空格。
// ⚠️ 历史错误假设（注释保留以防复发）：
//
//	① 误认为 blank 是最后一类 → 字符整体错位；
//	② 直接用 dict[bestIdx] 取字 → 每个字串到下一位。
func ctcDecode(data []float32, seqLen, numClasses int, dict []string) (string, recStats) {
	var st recStats
	st.seqLen = seqLen
	st.numClasses = numClasses
	st.maxProb = float32(math.SmallestNonzeroFloat32)

	const blankIdx = 0
	var text strings.Builder
	lastIdx := -1
	for step := 0; step < seqLen; step++ {
		base := step * numClasses
		bestIdx := 0
		bestVal := data[base]
		for c := 1; c < numClasses; c++ {
			if data[base+c] > bestVal {
				bestVal = data[base+c]
				bestIdx = c
			}
		}
		if bestIdx != blankIdx {
			st.nonBlankSteps++
		}
		if bestVal > st.maxProb {
			st.maxProb = bestVal
			st.maxStep, st.maxClass = step, bestIdx
		}
		if bestIdx == blankIdx { // blank：重置去重游标
			lastIdx = -1
			continue
		}
		if bestIdx != lastIdx { // 重复类别折叠
			switch {
			case bestIdx-1 >= 0 && bestIdx-1 < len(dict):
				text.WriteString(dict[bestIdx-1])
			case bestIdx == len(dict)+1:
				text.WriteString(" ") // 空格类
			}
		}
		lastIdx = bestIdx
	}
	return text.String(), st
}

// isNearFlat 判断近纯色：灰度最大最小差 < tol 视为无文字内容。
// 用于快速跳过空白选区，避免无效推理与误导性告警。
func isNearFlat(src *image.RGBA, tol int) bool {
	const (
		minV = 255
		maxV = 0
	)
	lo, hi := minV, maxV
	w, h := src.Rect.Dx(), src.Rect.Dy()
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := src.RGBAAt(x, y)
			g := (int(c.R)*299 + int(c.G)*587 + int(c.B)*114) / 1000
			if g < lo {
				lo = g
			}
			if g > hi {
				hi = g
			}
		}
	}
	return hi-lo < tol
}

// scaleImage 双线性缩放（输出尺寸固定）
func scaleImage(src *image.RGBA, w, h int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	srcW, srcH := src.Rect.Dx(), src.Rect.Dy()
	for y := 0; y < h; y++ {
		sy := float64(y) * float64(srcH) / float64(h)
		for x := 0; x < w; x++ {
			sx := float64(x) * float64(srcW) / float64(w)
			dst.Set(x, y, sampleBilinear(src, sx, sy))
		}
	}
	return dst
}

func sampleBilinear(img *image.RGBA, x, y float64) color.Color {
	x0, y0 := int(x), int(y)
	x1, y1 := x0+1, y0+1
	if x1 >= img.Rect.Dx() {
		x1 = img.Rect.Dx() - 1
	}
	if y1 >= img.Rect.Dy() {
		y1 = img.Rect.Dy() - 1
	}
	fx, fy := x-float64(x0), y-float64(y0)
	c00 := img.RGBAAt(x0, y0)
	c01 := img.RGBAAt(x0, y1)
	c10 := img.RGBAAt(x1, y0)
	c11 := img.RGBAAt(x1, y1)

	lerp := func(a, b uint8) uint8 { return uint8(float64(a) + (float64(b)-float64(a))*fx) }
	topR, topG, topB := lerp(c00.R, c10.R), lerp(c00.G, c10.G), lerp(c00.B, c10.B)
	botR, botG, botB := lerp(c01.R, c11.R), lerp(c01.G, c11.G), lerp(c01.B, c11.B)
	lerpV := func(a, b uint8) uint8 { return uint8(float64(a) + (float64(b)-float64(a))*fy) }
	return color.NRGBA{R: lerpV(topR, botR), G: lerpV(topG, botG), B: lerpV(topB, botB), A: 255}
}
