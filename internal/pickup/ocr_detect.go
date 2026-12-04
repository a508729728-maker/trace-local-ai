package pickup

import (
	"image"
	"math"
	"sort"

	"github.com/yalue/onnxruntime_go"
)

// detect 检测图像中的文本区域（DB 简化后处理：阈值 → 连通域 → 外接矩形）
func (o *OCRService) detect(img image.Image) ([]textBox, error) {
	bounds := img.Bounds()
	srcW, srcH := bounds.Dx(), bounds.Dy()

	// 1. 预处理：最长边缩放到 960（32 倍数对齐），归一化 → NCHW
	inW, inH := ocrDetMaxSide, ocrDetMaxSide
	if srcW >= srcH {
		inH = int(float64(srcH) * float64(ocrDetMaxSide) / float64(srcW))
		inH = (inH + 31) / 32 * 32
	} else {
		inW = int(float64(srcW) * float64(ocrDetMaxSide) / float64(srcH))
		inW = (inW + 31) / 32 * 32
	}
	if inH < 32 {
		inH = 32
	}
	if inW < 32 {
		inW = 32
	}

	input := make([]float32, 3*inH*inW)
	scaleX := float64(inW) / float64(srcW)
	scaleY := float64(inH) / float64(srcH)
	for y := 0; y < inH; y++ {
		sy := int(float64(y) / scaleY)
		if sy >= srcH {
			sy = srcH - 1
		}
		for x := 0; x < inW; x++ {
			sx := int(float64(x) / scaleX)
			if sx >= srcW {
				sx = srcW - 1
			}
			r, g, b, _ := img.At(bounds.Min.X+sx, bounds.Min.Y+sy).RGBA()
			rf, gf, bf := float32(r>>8)/255.0, float32(g>>8)/255.0, float32(b>>8)/255.0
			idx := y*inW + x
			input[idx] = (rf - 0.485) / 0.229
			input[inW*inH+idx] = (gf - 0.456) / 0.224
			input[2*inW*inH+idx] = (bf - 0.406) / 0.225
		}
	}

	o.mu.Lock()
	sess := o.detSess
	o.mu.Unlock()

	inTensor, err := onnxruntime_go.NewTensor([]int64{1, 3, int64(inH), int64(inW)}, input)
	if err != nil {
		return nil, err
	}
	defer inTensor.Destroy()
	outTensor, err := onnxruntime_go.NewEmptyTensor[float32]([]int64{1, 1, int64(inH), int64(inW)})
	if err != nil {
		return nil, err
	}
	defer outTensor.Destroy()

	if err := sess.Run([]onnxruntime_go.Value{inTensor}, []onnxruntime_go.Value{outTensor}); err != nil {
		return nil, err
	}
	prob := outTensor.GetData()

	// 2. 后处理：sigmoid → 阈值化 → 连通域（8 邻域）→ 外接矩形
	visited := make([]bool, inW*inH)
	scaleBackX := float64(srcW) / float64(inW)
	scaleBackY := float64(srcH) / float64(inH)

	// 可选：轻微膨胀（3x3 取 max），弥补简化后处理对细长文本的断裂
	dilated := make([]float32, inW*inH)
	for y := 1; y < inH-1; y++ {
		for x := 1; x < inW-1; x++ {
			best := float32(0)
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					v := 1 / (1 + float32(math.Exp(float64(-prob[(y+dy)*inW+(x+dx)]))))
					if v > best {
						best = v
					}
				}
			}
			dilated[y*inW+x] = best
		}
	}

	var boxes []textBox
	queue := make([]int, 0, 256)
	for y := 0; y < inH; y++ {
		for x := 0; x < inW; x++ {
			idx := y*inW + x
			if visited[idx] || dilated[idx] < ocrDetThresh {
				continue
			}
			// BFS 收集连通域
			minX, minY, maxX, maxY := x, y, x, y
			count := 0
			queue = queue[:0]
			queue = append(queue, idx)
			visited[idx] = true
			for len(queue) > 0 {
				cur := queue[len(queue)-1]
				queue = queue[:len(queue)-1]
				count++
				cx, cy := cur%inW, cur/inW
				if cx < minX {
					minX = cx
				}
				if cx > maxX {
					maxX = cx
				}
				if cy < minY {
					minY = cy
				}
				if cy > maxY {
					maxY = cy
				}
				for dy := -1; dy <= 1; dy++ {
					for dx := -1; dx <= 1; dx++ {
						nx, ny := cx+dx, cy+dy
						if nx < 0 || ny < 0 || nx >= inW || ny >= inH {
							continue
						}
						ni := ny*inW + nx
						if !visited[ni] && dilated[ni] >= ocrDetThresh {
							visited[ni] = true
							queue = append(queue, ni)
						}
					}
				}
			}
			area := (maxX - minX + 1) * (maxY - minY + 1)
			if area < ocrDetMinArea {
				continue
			}
			// 回映射到原图坐标
			px := int(float64(minX) * scaleBackX)
			py := int(float64(minY) * scaleBackY)
			pw := int(float64(maxX-minX+1) * scaleBackX)
			ph := int(float64(maxY-minY+1) * scaleBackY)
			if px < 0 {
				px = 0
			}
			if py < 0 {
				py = 0
			}
			if px+pw > srcW {
				pw = srcW - px
			}
			if py+ph > srcH {
				ph = srcH - py
			}
			if pw < 4 || ph < 4 {
				continue
			}
			boxes = append(boxes, textBox{X: px, Y: py, W: pw, H: ph})
		}
	}

	sort.Slice(boxes, func(i, j int) bool {
		if boxes[i].Y/20 != boxes[j].Y/20 { // 按行分组（行高 20px 容差）
			return boxes[i].Y < boxes[j].Y
		}
		return boxes[i].X < boxes[j].X
	})
	return boxes, nil
}
