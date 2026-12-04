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

// clipboardWindow 剪贴板插件窗口尺寸（拾趣拆分：单功能窗口，仅剪贴板历史）
var clipboardWindow = struct{ w, h, minW, minH int }{760, 560, 520, 380}

func main() {
	// 解析主程序启动参数（--plugin-id / --plugins-dir / --resident）
	// 主程序按 clipboard-plugin.exe 约定拉起；独立运行缺省 plugin-id=clipboard、数据目录=exe同级
	rt, err := pickup.NewFromArgs(os.Args, "clipboard")
	if err != nil {
		fmt.Fprintln(os.Stderr, "[ClipboardHost]", err)
		os.Exit(1)
	}
	// 防重：常驻后台时重复启动会造成多开——新实例会覆盖写 mgmt.port 导致主程序与
	// 旧实例失联，且两进程共写同一历史库（SQLite 锁竞争 → 历史不落库）、内存双份叠加。
	// 已有存活实例时唤起其窗口并退出（必须在 rt.Init 覆盖写 mgmt.port 之前探测）。
	if rt.ActivateExistingInstance() {
		os.Exit(0)
	}
	if err := rt.Init(); err != nil {
		fmt.Fprintln(os.Stderr, "[ClipboardHost] Init failed:", err)
		os.Exit(1)
	}

	svc := pickup.NewHostService(rt)
	title := svc.GetPluginName()

	err = wails.Run(&options.App{
		Title:     title,
		Width:     clipboardWindow.w,
		Height:    clipboardWindow.h,
		MinWidth:  clipboardWindow.minW,
		MinHeight: clipboardWindow.minH,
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
		fmt.Fprintln(os.Stderr, "[ClipboardHost] Wails failed:", err)
		os.Exit(1)
	}
	os.Exit(0)
}
