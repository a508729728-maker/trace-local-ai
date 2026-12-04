package pickup

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"time"

	"github.com/kbinani/screenshot"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ScreenshotCapture 截取主显示器全屏并保存为 PNG，返回文件路径。
// 截图统一落盘到 history/shots/，供截图插件预览与历史管理。
// 截屏前先隐藏自身窗口，避免把拾趣窗口截进画面。
func (r *Runtime) ScreenshotCapture() (string, error) {
	r.HideWindow()
	time.Sleep(300 * time.Millisecond)
	defer r.ShowWindow()

	bounds := screenshot.GetDisplayBounds(0)
	img, err := screenshot.CaptureRect(bounds)
	if err != nil {
		return "", fmt.Errorf("capture screen: %w", err)
	}
	name := "shot-" + utils.TimestampFilename() + ".png"
	dir := filepath.Join(r.HistoryDir(), "shots")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, name)
	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		return "", err
	}
	r.Logger.Infof("[Screenshot] Captured to %s (%dx%d)", path, img.Bounds().Dx(), img.Bounds().Dy())
	return path, nil
}

// CaptureScreenImage 截取全屏返回 image.Image（拾色器画布用，不落盘）
func (r *Runtime) CaptureScreenImage() (image.Image, error) {
	bounds := screenshot.GetDisplayBounds(0)
	return screenshot.CaptureRect(bounds)
}

// CaptureVirtualScreenPNG 截取整个虚拟桌面（所有显示器拼合画面）并返回 PNG 字节。
// 微信式截图跨屏框选用：多显示器时全屏图需覆盖每一块屏幕，窗口才能跨屏铺满遮罩。
// kbinani/screenshot 的 display bounds 为虚拟屏幕坐标（副屏可为负），CaptureRect 底层
// BitBlt 支持负坐标区域。
func (r *Runtime) CaptureVirtualScreenPNG() ([]byte, error) {
	n := screenshot.NumActiveDisplays()
	if n < 1 {
		return nil, fmt.Errorf("无可用显示器")
	}
	bounds := screenshot.GetDisplayBounds(0)
	for i := 1; i < n; i++ {
		bounds = bounds.Union(screenshot.GetDisplayBounds(i))
	}
	img, err := screenshot.CaptureRect(bounds)
	if err != nil {
		return nil, fmt.Errorf("capture virtual screen: %w", err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
