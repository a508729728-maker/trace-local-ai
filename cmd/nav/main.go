package main

import (
	"context"
	"embed"
	"fmt"
	"os"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"

	"github.com/a508729728-maker/trace-local-ai/pkg/pluginsdk/app"
)

//go:embed all:assets
var assets embed.FS

// navWindow 网址导航插件窗口尺寸（v0.2.0 三栏：分类 + 站点 + 热点）
var navWindow = struct{ w, h, minW, minH int }{1240, 760, 1000, 600}

func main() {
	// 解析启动参数（--plugin-id / --plugins-dir / --resident）
	// 主程序按 nav-plugin.exe 约定拉起；独立运行（双击裸跑）缺省 plugin-id=nav、数据目录=exe同级
	rt, err := app.NewFromArgs(os.Args, "nav")
	if err != nil {
		fmt.Fprintln(os.Stderr, "[NavHost]", err)
		os.Exit(1)
	}
	if err := rt.Init(); err != nil {
		fmt.Fprintln(os.Stderr, "[NavHost] Init failed:", err)
		os.Exit(1)
	}

	svc := app.NewHostService(rt)
	title := svc.GetPluginName()

	err = wails.Run(&options.App{
		Title:     title,
		Width:     navWindow.w,
		Height:    navWindow.h,
		MinWidth:  navWindow.minW,
		MinHeight: navWindow.minH,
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
			svc.Shutdown()
			rt.Close()
		},
		Bind: []interface{}{
			svc,
		},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "[NavHost] Wails failed:", err)
		os.Exit(1)
	}
	os.Exit(0)
}
