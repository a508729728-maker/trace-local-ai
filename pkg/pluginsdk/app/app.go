// Package app 是「合橱瑰·寻迹（Trace）」应用型插件（独立 Wails 窗口）公开 SDK。
//
// 应用型插件由主程序以 <插件id>-plugin.exe 约定拉起，进程即插件窗口。
// 典型入口（参考 cmd/nav）：
//
//	rt, err := app.NewFromArgs(os.Args, "nav")
//	rt.Init()
//	svc := app.NewHostService(rt)
//	// 将 svc 绑定到 Wails，并在 OnShutdown 中调用 svc.Shutdown() + rt.Close()
//
// 本包只做门面（类型别名 + 函数转发），与主程序内部实现共享同一份代码。
package app

import "github.com/a508729728-maker/trace-local-ai/internal/pickup"

// Runtime 应用型插件宿主运行时：解析启动参数、准备目录/日志/数据存储与管理 HTTP。
type Runtime = pickup.Runtime

// HostService 可绑定到 Wails 的宿主服务（历史库、剪贴板、截图、OCR、导航、笔记等能力）。
type HostService = pickup.HostService

// NewFromArgs 解析插件启动参数并构建运行时（不做 IO）。
// 主程序托管时传 os.Args 与插件默认 ID；独立双击运行时缺参会回落到 exe 同级目录。
func NewFromArgs(args []string, defaultPluginID string) (*Runtime, error) {
	return pickup.NewFromArgs(args, defaultPluginID)
}

// NewHostService 创建宿主服务，并按插件 ID 按需启用剪贴板监听、OCR、导航同步等能力。
func NewHostService(rt *Runtime) *HostService { return pickup.NewHostService(rt) }

// 应用型宿主常用数据契约（HostService 方法返回值/入参）。
type (
	ClipboardSettings = pickup.ClipboardSettings
	HistoryItem       = pickup.HistoryItem
	NavDataStatus     = pickup.NavDataStatus
	NavCategory       = pickup.NavCategory
	NavSite           = pickup.NavSite
	NavSettings       = pickup.NavSettings
	NavLLMOption      = pickup.NavLLMOption
	NavLLMConfig      = pickup.NavLLMConfig
	NavAIResult       = pickup.NavAIResult
	HotItem           = pickup.HotItem
	HotBoard          = pickup.HotBoard
	HotConfig         = pickup.HotConfig
	HotCustomSource   = pickup.HotCustomSource
	NetscapeItem      = pickup.NetscapeItem
	NetscapeFolder    = pickup.NetscapeFolder
)
