package main

import (
	"context"
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/a508729728-maker/trace-local-ai/internal/app"
	"github.com/a508729728-maker/trace-local-ai/internal/kernel"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/tray"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed build/windows/icon.ico
var trayIconBytes []byte

func main() {
	// 崩溃取证（必须在一切其他逻辑之前部署）：
	// GUI 模式（-ldflags -H windowsgui）下 stderr 被系统丢弃，Go runtime 的
	// unrecovered panic / fatal error（如并发 map 读写、send on closed channel）
	// 输出无处可去，进程静默 exit(2) 且不产生 WER 记录——表现为"运行一段时间后
	// 无任何日志地消失"。debug.SetCrashOutput（Go 1.23+）把完整崩溃堆栈写入
	// logs\crash-<启动时间>-<pid>.log，下次崩溃即可拿到真凶堆栈。
	setupCrashOutput()
	// 正常退出时清理本次运行的空崩溃取证文件（覆盖 --test / 单实例冲突等提前返回路径）
	defer removeCrashLogIfEmpty()

	// 检查是否为命令行测试模式
	if len(os.Args) > 1 && os.Args[1] == "--test" {
		runTestMode()
		return
	}

	// ===== 进程锁文件：防止多实例冲突 + 清理残留进程 =====
	lockFilePath := getLockFilePath()
	handedOff, err := ensureSingleInstance(lockFilePath)
	if err != nil {
		println("Failed to ensure single instance:", err.Error())
		return
	}
	if handedOff {
		// 已有实例被唤起（二次双击）：本进程只负责通知，不初始化内核、不写/不删锁文件
		return
	}
	defer removeLockFile(lockFilePath)

	// 初始化内核
	k := kernel.NewKernel()
	if err := k.Initialize(); err != nil {
		return
	}

	// 窗口服务（关闭弹窗、托盘管理）—— P3-7 C3：构造注入配置服务端口（不再持有 kernel）
	windowSvc := app.NewWindowService(k.GetConfigService())
	// P3-7 C3 组合根：索引服务实例复用于 Bind 与 StatusNoticeService（GetIndexStatus 状态聚合）
	indexSvc := app.NewIndexService(k, k.GetIndexService(), k.GetSearchService(), k.GetPluginManager())
	// 系统托盘（最小化到托盘后的恢复/退出入口）
	traySvc := tray.New(trayIconBytes)
	// 托盘日志：图标创建失败、事件到达与否都落日志，避免"点了没反应"无法排查
	if lg := k.GetLogger(); lg != nil {
		traySvc.SetLogger(lg)
	}
	// 内建自更新服务（检查/下载/解压/换装重启），Bind 与 OnStartup 复用同一实例。
	// D-SEC-001：构造期注入更新包验签器——复用商城客户端的 TOFU 公钥固定与 Ed25519 验签能力，
	// 更新响应携带签名时强校验，防止更新包被中间人替换
	updateSvc := app.NewUpdateService(k, k.GetUpdatePackageVerifier())

	// f3 语义后台回填接线：语义结果超过宽限期后在后台完成时，经 Wails 事件推送前端
	//（前端仅在同 query 未变时增量合并，防止冲掉用户新查询的结果）。
	// wailsCtx 在 OnStartup 才就绪，故 ctx 取用延迟到回调时刻。
	k.SetSemanticBackfillHook(func(query string, files []model.FileInfo) {
		if ctx := k.GetWailsContext(); ctx != nil {
			runtime.EventsEmit(ctx, "search:results-augment", map[string]interface{}{
				"query":  query,
				"source": "semantic",
				"files":  files,
			})
		}
	})

	// f5 普通搜索知识库回填：智能工坊 RAG 命中在后台完成，经同一事件推送前端；
	// 前端仅在 query 未变时把 items 合并进「知识库」分类，不影响文件结果的即时呈现。
	k.SetKnowledgeAugmentHook(func(query string, items []model.SearchItem) {
		if ctx := k.GetWailsContext(); ctx != nil {
			runtime.EventsEmit(ctx, "search:results-augment", map[string]interface{}{
				"query":  query,
				"source": "knowledge",
				"items":  items,
			})
		}
	})

	// Create application with options
	err = wails.Run(&options.App{
		Title:  "合橱瑰・寻迹",
		Width:  1024,
		Height: 768,
		AssetServer: &assetserver.Options{
			Assets: assets,
			// embed 资源未命中时回落：/localmedia/<base64url(路径)> 流式提供本地图片/音视频
			//（插件 UI 受 http://wails.localhost/ 同源限制，无法用 file:// 预览，详见 local_media.go）
			// SEC-004：仅放行数据根/监听目录/已索引文件，渲染层不能拿它当任意媒体读取原语
			Handler: app.LocalMediaHandler(k.IsAuthorizedLocalPath),
		},
		BackgroundColour: &options.RGBA{R: 27, G: 38, B: 54, A: 1},
		OnStartup: func(ctx context.Context) {
			k.SetWailsContext(ctx)
			windowSvc.SetContext(ctx)
			// 系统托盘：启动即常驻，最小化到托盘后可从托盘恢复/退出
			traySvc.SetContext(ctx)
			// 托盘"退出"统一走 WindowService.QuitApp：置位强制退出标志，避免 OnBeforeClose 二次拦截
			traySvc.SetQuitFunc(func() { windowSvc.QuitApp() })
			traySvc.Start()
			// 自更新服务：注入 wails ctx（进度事件推送）与退出函数（换装前优雅退出）
			updateSvc.SetContext(ctx)
			updateSvc.SetQuitTarget(windowSvc)
			// 单实例优雅退出监听（4-2）：新实例启动时通知本实例退出
			startExitListener(ctx)
			// 二次双击启动：唤起并还原已有窗口（新进程随即退出），不再重启整个应用
			startActivateListener(ctx, func() {
				if lg := k.GetLogger(); lg != nil {
					lg.Info("[Startup] Second instance detected, restoring existing window")
				}
				runtime.WindowShow(ctx)
				runtime.WindowUnminimise(ctx)
			})
			// 智能应用控制（SAC）强制模式一次性提醒：后台延迟弹窗，不打断启动
			go app.WarnIfSmartAppControlEnforced(ctx, utils.GetDataDirectory())
		},
		OnBeforeClose: func(ctx context.Context) (prevent bool) {
			// 用户已确认"直接退出"（QuitApp 置位）或外部（新实例）请求退出 → 直接放行，走 OnShutdown 完整清理
			if windowSvc.IsQuitRequested() || externalExitRequested.Load() {
				return false
			}
			// 拦截关闭事件，询问用户意图
			// 注意：Wails OnBeforeClose 返回 true 表示"阻止关闭"，false 表示"允许关闭"
			behavior := windowSvc.GetCloseBehavior()
			if behavior == "exit" {
				// 用户已记住选择"直接退出" → 允许关闭
				return false
			}
			if behavior == "tray" {
				// 用户已记住选择"最小化托盘" → 隐藏到托盘并阻止关闭（C-5 修复：原返回 false 导致直接退出）
				runtime.WindowHide(ctx)
				return true
			}
			// 未记住选择 → 弹窗询问前端（阻止默认关闭，等待用户选择；C-5 修复：原返回 false 导致窗口直接关闭）
			// 页面失联兜底：前端收到询问后应先回执；若前端已被错误页顶掉/渲染卡死，
			// 回执永远不来，此时必须放行退出，否则点 X 会永久卡住（曾出现：页面被 404 顶掉后软件关不掉）。
			begin := windowSvc.BeginCloseConfirm()
			go func() {
				<-time.After(app.CloseConfirmTimeout)
				if windowSvc.HasAckSince(begin) {
					// 页面存活：前端已弹出关闭询问框，等待用户选择（取消/最小化到托盘/直接退出）
					return
				}
				if lg := k.GetLogger(); lg != nil {
					lg.Warnf("[OnBeforeClose] 前端 %s 内未回执关闭询问，判定页面已失效，强制退出", app.CloseConfirmTimeout)
				}
				windowSvc.QuitApp()
			}()
			return true
		},
		OnShutdown: func(ctx context.Context) {
			// 系统托盘退出（释放托盘图标资源）
			traySvc.Stop()
			// 完整清理：内核关闭 + 子进程杀除 + WebView2清理
			k.Shutdown()
		},
		Bind: []interface{}{
			// P3-7 C3 组合根接线：除 AIService / PrivacyService / UpdateService（仍需 kernel
			// 运行时状态）与无依赖的 FAQService 外，其余服务一律「构造注入」消费侧端口，
			// 端口来自 kernel Getter（GetSearchService/GetIndexService/GetConfigService/
			// GetWatcherService/GetPluginManager/GetThemeManager/GetPreviewService/
			// GetMetrics），kernel 本身仅按需透传（ctx/扫描标记等）。
			indexSvc, // NewIndexService(k, GetIndexService(), GetSearchService(), GetPluginManager())
			app.NewSearchService(k.GetSearchService(), k.EventBus()),
			app.NewConfigService(k, k.GetConfigService()),
			app.NewWatcherService(k, k.GetWatcherService()),
			app.NewPluginService(k, k.GetPluginManager()),
			app.NewResourceService(k),
			app.NewPluginInstallService(k, k.GetPluginManager()),
			app.NewPluginConfigService(k.GetPluginManager()),
			app.NewPluginStoreService(k, k.GetPluginManager()),
			app.NewDataMaintenanceService(k.GetPluginDataMaintenance(), k.GetNotificationService()),
			app.NewStatusNoticeService(k, k.GetPluginManager(), indexSvc),
			app.NewBriefingService(k.GetBriefingService()),
			app.NewNotificationService(k, k.GetNotificationService(), k.GetConfigService()),
			app.NewThemeService(k, k.GetThemeManager()),
			app.NewAIService(k),
			app.NewPreviewService(k.GetPreviewService()),
			app.NewPrivacyService(k),
			updateSvc,
			app.NewFAQService(),
			app.NewLogUploadService(k, k.GetPluginManager()),
			windowSvc,
		},
	})

	if err != nil {
		println("Wails application failed to run:", err.Error())
		removeCrashLogIfEmpty() // os.Exit 跳过 defer，需显式清理
		os.Exit(1)
	}

	println("Wails application exited normally")
	removeCrashLogIfEmpty() // os.Exit 跳过 defer，需显式清理
	os.Exit(0)
}

// setupCrashOutput 部署崩溃取证：将 Go runtime 崩溃报告（完整 goroutine 堆栈）
// 重定向到 logs 目录下的 crash-<启动时间>-<pid>.log。文件名带启动时间便于区分
// 是哪一次运行的进程崩溃的（文件 mtime 即崩溃时刻）。
// 路径规则与 app 日志一致（utils.GetAppDataRoot()/logs，MSIX/portable 均适配）。
// 失败时静默放弃：取证设施绝不能阻塞或影响正常启动。
func setupCrashOutput() {
	logDir := filepath.Join(utils.GetAppDataRoot(), "logs")
	if err := os.MkdirAll(logDir, 0755); err != nil {
		return
	}
	// 主进程启动时清扫历史遗留的空 crash 取证文件（强杀/断电等异常退出
	// 来不及自删，由下一次启动兜底）。
	utils.CleanEmptyCrashLogs(logDir)
	name := filepath.Join(logDir, fmt.Sprintf("crash-%s-%d.log",
		time.Now().Format("20060102-150405"), os.Getpid()))
	f, err := os.Create(name)
	if err != nil {
		return
	}
	crashLogPath = name
	crashLogFile = f
	debug.SetCrashOutput(f, debug.CrashOptions{})
}

var (
	crashLogPath string // 本次运行的崩溃取证文件路径
	crashLogFile *os.File
)

// removeCrashLogIfEmpty 正常退出路径清理本次运行的空崩溃取证文件。
// debug.SetCrashOutput 仅在 unrecovered panic / fatal error 时写入，
// 能走到正常退出说明进程未崩溃，空文件无保留价值（有报错的堆栈文件不受影响，
// 超 1 周归档、超 3 个月删除的策略由 Logger 的日志维护统一处理）。
// 先 Close 再 Remove：句柄未关闭时 Windows 拒绝删除打开中的文件；
// 正常退出后 runtime 不再需要写崩溃报告，此时关闭句柄是安全的。
func removeCrashLogIfEmpty() {
	if crashLogFile == nil {
		return
	}
	info, err := crashLogFile.Stat()
	if err == nil && info.Size() == 0 {
		crashLogFile.Close()
		os.Remove(crashLogPath)
	}
	crashLogFile = nil
}
