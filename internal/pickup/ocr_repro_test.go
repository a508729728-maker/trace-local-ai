package pickup

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// TestOCRRepro 本地复现：下载模型 → 渲染含文字图片 → 走完整识别链路。
// 默认跳过（联网 + 下载模型），用 OCR_REPRO=1 开启；需设 ONNXRUNTIME_DLL 指向本机 dll。
func TestOCRRepro(t *testing.T) {
	if os.Getenv("OCR_REPRO") != "1" {
		t.Skip("set OCR_REPRO=1 to run (network + model download)")
	}
	dir := t.TempDir()
	rt := &Runtime{PluginDir: dir, Logger: utils.NewLoggerWithDir(filepath.Join(dir, "logs"))}
	defer rt.Logger.Close()
	o := NewOCRService(rt)

	var lastErr error
	for i := 0; i < 2; i++ {
		if lastErr = o.DownloadModel(); lastErr == nil {
			break
		}
	}
	if lastErr != nil {
		t.Fatalf("下载模型失败: %v", lastErr)
	}
	t.Logf("Status=%v", o.Status())

	if err := o.ensureReady(); err != nil {
		t.Fatalf("ensureReady: %v", err)
	}
	t.Logf("recOutShape=%v dictLen=%d", o.recOutShape, len(o.dict))

	img := renderText(t, "你好世界 Hello 123", `C:\Windows\Fonts\simhei.ttf`)
	p := filepath.Join(dir, "sample.png")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	f.Close()

	text, err := o.RecognizeImage(p)
	t.Logf("RECOGNIZED=%q err=%v", text, err)
	if err != nil {
		t.Fatalf("识别出错: %v", err)
	}
	if text == "" {
		t.Fatalf("识别结果为空 —— 已复现「识别不到数据」")
	}
}

// renderText 用系统字体渲染一行文字到白底 RGBA
func renderText(t *testing.T, s, fontPath string) image.Image {
	data, err := os.ReadFile(fontPath)
	if err != nil {
		t.Fatal(err)
	}
	ft, err := opentype.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	face, err := opentype.NewFace(ft, &opentype.FaceOptions{Size: 36, DPI: 72})
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 720, 110))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.White}, image.Point{}, draw.Src)
	d := &font.Drawer{Dst: img, Src: image.Black, Face: face, Dot: fixed.P(20, 70)}
	d.DrawString(s)
	return img
}

// TestOCRLogLineRepro 复现日志场景（Notepad++ 深色主题小字长行）：
// 修复前 90 字符行压进 320 宽，CTC 仅 40 时间步且字符糊化，整行输出错乱（全「2」）；
// 修复后 naturalW > 768 触发切段，逐段以近自然分辨率识别再拼接，
// 输出应包含日志关键 token。OCR_REPRO=1 开启（联网下载模型 + 需 ONNXRUNTIME_DLL）。
func TestOCRLogLineRepro(t *testing.T) {
	if os.Getenv("OCR_REPRO") != "1" {
		t.Skip("set OCR_REPRO=1 to run (network + model download)")
	}
	dir := t.TempDir()
	rt := &Runtime{PluginDir: dir, Logger: utils.NewLoggerWithDir(filepath.Join(dir, "logs"))}
	defer rt.Logger.Close()
	o := NewOCRService(rt)

	var lastErr error
	for i := 0; i < 2; i++ {
		if lastErr = o.DownloadModel(); lastErr == nil {
			break
		}
	}
	if lastErr != nil {
		t.Fatalf("下载模型失败: %v", lastErr)
	}
	if err := o.ensureReady(); err != nil {
		t.Fatalf("ensureReady: %v", err)
	}

	const logLine = `time="2026-10-13 19:28:27" level=info msg="plugin import completed"`
	img := renderDarkText(t, logLine, 16)
	p := filepath.Join(dir, "logline.png")
	writePNG(t, p, img)

	text, err := o.RecognizeImage(p)
	t.Logf("RECOGNIZED=%q err=%v", text, err)
	if err != nil {
		t.Fatalf("识别出错: %v", err)
	}
	for _, want := range []string{"2026-10-13", "level", "msg"} {
		if !strings.Contains(text, want) {
			t.Fatalf("识别结果缺少关键 token %q（日志场景未修复）: %q", want, text)
		}
	}
}

// renderDarkText 渲染深色背景浅色文字的单行日志图（模拟 Notepad++ 深色主题），
// 等宽字体（Consolas，缺省回退 simhei），宽按文本实测自动计算。
func renderDarkText(t *testing.T, s string, fontSize int) image.Image {
	data, err := os.ReadFile(`C:\Windows\Fonts\consola.ttf`)
	if err != nil {
		if data, err = os.ReadFile(`C:\Windows\Fonts\simhei.ttf`); err != nil {
			t.Fatal(err)
		}
	}
	ft, err := opentype.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	face, err := opentype.NewFace(ft, &opentype.FaceOptions{Size: float64(fontSize), DPI: 72})
	if err != nil {
		t.Fatal(err)
	}
	d := &font.Drawer{Face: face}
	w := int(d.MeasureString(s)>>6) + 2*fontSize
	h := fontSize * 2
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	bg := color.RGBA{R: 0x1e, G: 0x1e, B: 0x1e, A: 0xff}
	fg := color.RGBA{R: 0xd4, G: 0xd4, B: 0xd4, A: 0xff}
	draw.Draw(img, img.Bounds(), &image.Uniform{bg}, image.Point{}, draw.Src)
	d.Dst = img
	d.Src = &image.Uniform{fg}
	d.Dot = fixed.P(fontSize/2, h*3/4)
	d.DrawString(s)
	return img
}

// writePNG 把图像编码为 PNG 文件（复现测试用）。
func writePNG(t *testing.T, p string, img image.Image) {
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()
}
