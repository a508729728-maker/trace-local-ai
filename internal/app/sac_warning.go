package app

import (
	"context"
	"time"

	wailsv2 "github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// WarnIfSmartAppControlEnforced 智能应用控制（SAC）强制模式一次性提醒。
// 后台延迟执行：等主窗口渲染完成后再弹，避免与启动流程抢焦点；
// 强制模式下未签名的主程序/插件随时可能被拦，提前告知用户原因与关闭路径；
// 弹过一次后写标记文件，之后不再打扰（用户重装/换数据目录会再提醒一次）。
func WarnIfSmartAppControlEnforced(ctx context.Context, dataDir string) {
	if ctx == nil {
		return
	}
	// 等待窗口就绪；检测本身是注册表读取，开销可忽略
	time.Sleep(4 * time.Second)
	if utils.GetSmartAppControlState() != utils.SACEnforcement {
		return
	}
	if utils.SACWarnedBefore(dataDir) {
		return
	}
	utils.MarkSACWarned(dataDir)
	_, _ = wailsv2.MessageDialog(ctx, wailsv2.MessageDialogOptions{
		Type:  wailsv2.WarningDialog,
		Title: "检测到智能应用控制（Smart App Control）已开启",
		Message: "当前 Windows 智能应用控制处于「强制拦截」模式，本软件及插件未购买商业代码签名，" +
			"主程序或插件可能被系统拦截而无法启动（提示「智能应用控制已阻止」）。\n\n" +
			utils.SACBlockHint(),
		Buttons: []string{"我知道了"},
	})
}
