package main

import (
	"context"
	"embed"
	"fmt"
	"os"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"

	"github.com/a508729728-maker/trace-local-ai/internal/pickup"
)

//go:embed all:assets
var assets embed.FS

// screenshotWindow 截图插件窗口尺寸（拾趣拆分：单功能窗口，仅截图 + 提取文字）
var screenshotWindow = struct{ w, h, minW, minH int }{880, 620, 640, 460}

func main() {
	// 解析主程序启动参数（--plugin-id / --plugins-dir / --resident）
	// 主程序按 screenshot-plugin.exe 约定拉起；独立运行缺省 plugin-id=screenshot、数据目录=exe同级
	rt, err := pickup.NewFromArgs(os.Args, "screenshot")
	if err != nil {
		fmt.Fprintln(os.Stderr, "[ScreenshotHost]", err)
		os.Exit(1)
	}
	// 防多开：托管模式下已有存活实例（快捷键常驻场景）时唤起其窗口并退出，
	// 避免新实例注册快捷键冲突 + 覆盖 mgmt.port 导致主程序失联
	if rt.ActivateExistingInstance() {
		os.Exit(0)
	}
	if err := rt.Init(); err != nil {
		fmt.Fprintln(os.Stderr, "[ScreenshotHost] Init failed:", err)
		os.Exit(1)
	}
	// 全局快捷键（启用后接管驻留：点 ✕ 隐藏到后台，快捷键随时唤起截图）
	rt.ApplyHotkeySettings()

	svc := pickup.NewHostService(rt)
	title := svc.GetPluginName()

	err = wails.Run(&options.App{
		Title:     title,
		Width:     screenshotWindow.w,
		Height:    screenshotWindow.h,
		MinWidth:  screenshotWindow.minW,
		MinHeight: screenshotWindow.minH,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		BackgroundColour: &options.RGBA{R: 28, G: 28, B: 34, A: 1},
		OnStartup: func(ctx context.Context) {
			rt.SetWailsCtx(ctx)
		},
		OnBeforeClose: func(ctx context.Context) (prevent bool) {
			return rt.ShouldBlockClose()
		},
		OnShutdown: func(ctx context.Context) {
			rt.Close()
		},
		Bind: []interface{}{
			svc,
		},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "[ScreenshotHost] Wails failed:", err)
		os.Exit(1)
	}
	os.Exit(0)
}
