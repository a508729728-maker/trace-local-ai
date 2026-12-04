package pickup

// 微信式截图（HTML 遮罩版）
//
// 与旧的原生 GDI 遮罩（shotoverlay.go：无消息循环 + 轮询鼠标，实测无法框选）不同，
// 本方案把「全屏抓屏 → 拖拽框选 → 保存 / 提取文字」全部交给插件自己的 Wails 窗口前端
// 用 DOM 实现：Go 侧只负责隐藏窗口抓屏、把全屏图交给前端、以及落盘 / OCR / 剪贴板 / 还原窗口。
//
// 为何弃用原生遮罩：Wails 窗口本身具备完整消息循环与命中测试，HTML 遮罩天然可靠，
// 不再依赖轮询鼠标与手写 Win32 绘制。

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image/png"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// 进入截图模式前的窗口几何与标题（退出时还原）。
// 用包级字段 + 互斥锁保存：进入（ShotBegin）与退出（exitShotOverlay）可能来自不同绑定调用线程。
var (
	shotWinMu    sync.Mutex
	shotWinSaved bool // 是否存在待还原的窗口状态
	shotWinW     int
	shotWinH     int
	shotWinX     int
	shotWinY     int
	shotWinTitle string
	shotSpanned  bool // 本次截图窗口是否为 user32 跨屏铺满（退出时需恢复窗口样式）
)

// ShotBegin 进入微信式截图模式：
//  1. 隐藏自身窗口并等待其真正消失，避免把插件窗口截进画面；
//  2. 抓取主显示器全屏 PNG；
//  3. 记录当前窗口尺寸/位置（退出时还原）；
//  4. 窗口置顶全屏显示，前端据返回的 dataURL 渲染遮罩并框选。
//
// 返回 {dataURL, width, height}：dataURL 为全屏 PNG，width/height 为图像原始像素尺寸。
func (s *HostService) ShotBegin() (map[string]interface{}, error) {
	ctx := s.rt.WailsCtx()
	if ctx == nil {
		return nil, fmt.Errorf("窗口上下文未就绪")
	}

	// 1) 隐藏窗口，等待其从屏幕上真正消失（隐藏是异步的，立即抓屏会截到自身）
	runtime.WindowHide(ctx)
	time.Sleep(320 * time.Millisecond)

	// 2) 抓取虚拟桌面（所有显示器拼合画面），多显示器时遮罩才能覆盖每一块屏幕
	data, err := s.rt.CaptureVirtualScreenPNG()
	if err != nil {
		runtime.WindowShow(ctx)
		return nil, fmt.Errorf("截取屏幕失败: %w", err)
	}

	// 3) 记录当前窗口尺寸与位置，供 exitShotOverlay 还原
	w, h := runtime.WindowGetSize(ctx)
	x, y := runtime.WindowGetPosition(ctx)
	title := s.GetPluginName()
	shotWinMu.Lock()
	shotWinW, shotWinH = w, h
	shotWinX, shotWinY = x, y
	shotWinSaved = true
	shotWinTitle = title
	shotWinMu.Unlock()

	// 4) 窗口铺满整个虚拟桌面（跨所有显示器）置顶显示，供前端铺满遮罩框选。
	//    Wails 的 WindowFullscreen 只覆盖单显示器，跨屏需 user32 剥边框 + SetWindowPos；
	//    任一步失败回退旧的单屏全屏路径。
	spanned := false
	if hwnd, herr := findWindowByTitle(title); herr == nil {
		if vx, vy, vw, vh, ok := virtualScreenRect(); ok {
			if serr := spanShotWindow(hwnd, vx, vy, vw, vh); serr == nil {
				spanned = true
			} else if s.rt.Logger != nil {
				s.rt.Logger.Warnf("[ShotWeChat] span window failed, fallback fullscreen: %v", serr)
			}
		}
	}
	if !spanned {
		runtime.WindowSetPosition(ctx, 0, 0)
		runtime.WindowFullscreen(ctx)
	}
	shotWinMu.Lock()
	shotSpanned = spanned
	shotWinMu.Unlock()
	runtime.WindowSetAlwaysOnTop(ctx, true)
	runtime.WindowShow(ctx)

	// 5) 解析图像原始像素尺寸并返回 dataURL
	imgW, imgH := 0, 0
	if cfg, cerr := png.DecodeConfig(bytes.NewReader(data)); cerr == nil {
		imgW, imgH = cfg.Width, cfg.Height
	}
	if s.rt.Logger != nil {
		s.rt.Logger.Infof("[ShotWeChat] begin: screen %dx%d, window %dx%d@(%d,%d)", imgW, imgH, w, h, x, y)
	}
	return map[string]interface{}{
		"dataURL": "data:image/png;base64," + base64.StdEncoding.EncodeToString(data),
		"width":   imgW,
		"height":  imgH,
	}, nil
}

// ShotSave 提交选区：dataURL 为前端 canvas 裁剪后的 PNG。
// 落盘到 history/shots/ 并记录 kind=screenshot 历史 → 复制到剪贴板 → 退出截图模式。
// 返回 {path, w, h}。
func (s *HostService) ShotSave(dataURL string) (map[string]interface{}, error) {
	// 复用 SaveScreenshotDataURL：落盘 + 记录历史（kind=screenshot）
	res, err := s.SaveScreenshotDataURL(dataURL)
	if err != nil {
		return nil, err
	}
	path, _ := res["path"].(string)

	// 复制到剪贴板（复用已有的图片复制逻辑；尽力而为，失败不影响已保存的图片）
	if err := CopyImageFromPath(path); err != nil && s.rt.Logger != nil {
		s.rt.Logger.Warnf("[ShotWeChat] copy image to clipboard failed: %v", err)
	}

	imgW, imgH := shotPNGSize(dataURL)
	s.exitShotOverlay()
	if s.rt.Logger != nil {
		s.rt.Logger.Infof("[ShotWeChat] save: %s (%dx%d)", path, imgW, imgH)
	}
	return map[string]interface{}{"path": path, "w": imgW, "h": imgH}, nil
}

// ShotOCR 提取选区文字：dataURL 为前端 canvas 裁剪后的 PNG。
// 落盘到临时文件 → 本地 OCR 识别 → 文本写入剪贴板 → 退出截图模式。
// 返回 {text, path}。
func (s *HostService) ShotOCR(dataURL string) (map[string]interface{}, error) {
	// 落盘为临时 PNG（RecognizeImage 需要文件路径；复用剪贴板图片落盘逻辑，写入 history/ocr/）
	path, err := s.SaveClipboardImage(dataURL)
	if err != nil {
		return nil, err
	}
	text, err := s.ocr.RecognizeImage(path)
	if err != nil {
		return nil, err
	}
	// 文本写入剪贴板：复用项目已有的 golang.design/x/clipboard 文本写入封装 CopyText（clipboard.go）
	if text != "" {
		if cerr := CopyText(text); cerr != nil && s.rt.Logger != nil {
			s.rt.Logger.Warnf("[ShotWeChat] copy text to clipboard failed: %v", cerr)
		}
	}
	s.exitShotOverlay()
	if s.rt.Logger != nil {
		s.rt.Logger.Infof("[ShotWeChat] ocr: %s -> %d chars", path, len([]rune(text)))
	}
	return map[string]interface{}{"text": text, "path": path}, nil
}

// ShotAbort 取消截图并退出截图模式（还原窗口）
func (s *HostService) ShotAbort() error {
	s.exitShotOverlay()
	return nil
}

// exitShotOverlay 退出截图模式并还原窗口：
// 先隐藏窗口，再在不可见态完成 取消全屏 → 取消置顶 → 恢复原尺寸/位置/标题 → 显示。
// ⚠️ 顺序敏感：若在可见态直接 Unfullscreen，窗口会先从全屏跳回左上角旧尺寸，
// 再被 SetPosition 移回原位置——可见的两次跳变即用户感知的「截图时窗口抖动/一闪一闪」。
// Wails 的窗口操作在主 UI 线程按调用序串行执行，Hide 先入队必然先于后续几何操作生效，无需额外等待。
func (s *HostService) exitShotOverlay() {
	ctx := s.rt.WailsCtx()
	if ctx == nil {
		return
	}

	shotWinMu.Lock()
	saved := shotWinSaved
	w, h := shotWinW, shotWinH
	x, y := shotWinX, shotWinY
	title := shotWinTitle
	spanned := shotSpanned
	shotWinSaved = false
	shotSpanned = false
	shotWinMu.Unlock()

	runtime.WindowHide(ctx)
	runtime.WindowUnfullscreen(ctx)
	if spanned && title != "" {
		// 跨屏模式下剥过窗口边框，先在隐藏态恢复样式（不移动窗口），几何由下方还原
		if hwnd, err := findWindowByTitle(title); err == nil {
			restoreShotWindowStyle(hwnd)
		}
	}
	runtime.WindowSetAlwaysOnTop(ctx, false)
	if saved {
		runtime.WindowSetSize(ctx, w, h)
		runtime.WindowSetPosition(ctx, x, y)
	}
	if title != "" {
		runtime.WindowSetTitle(ctx, title)
	}
	runtime.WindowShow(ctx)
	if s.rt.Logger != nil {
		s.rt.Logger.Infof("[ShotWeChat] exit: restored window %dx%d@(%d,%d)", w, h, x, y)
	}
}

// shotPNGSize 解析 PNG dataURL 的像素尺寸（失败返回 0,0）
func shotPNGSize(dataURL string) (int, int) {
	const prefix = "data:image/png;base64,"
	if !strings.HasPrefix(dataURL, prefix) {
		return 0, 0
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(dataURL, prefix))
	if err != nil {
		return 0, 0
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}
