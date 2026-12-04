package kernel

import (
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// 安装进度事件名（前端 EventsOn 监听同名事件）。
const EventPluginInstallProgress = "plugin:install-progress"

// setupPluginInstallProgress 把插件安装/升级进度转发为 Wails 事件。
// 安装大包（13MB–800MB）时前端长期只有"安装中…"，用户无法区分"慢"与"卡死"；
// 后端按阶段与下载百分比推送，前端就地渲染进度条。
func (k *Kernel) setupPluginInstallProgress() {
	if k.pluginManager == nil {
		return
	}
	k.pluginManager.SetInstallProgressEmitter(func(p plugin.InstallProgress) {
		ctx := k.wailsCtx
		if ctx == nil {
			return
		}
		wailsRuntime.EventsEmit(ctx, EventPluginInstallProgress, p)
	})
}
