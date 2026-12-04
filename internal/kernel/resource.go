package kernel

import (
	"fmt"

	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/sysload"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// sysloadLogger 把主程序日志器适配为 sysload 的最小日志接口。
type sysloadLogger struct {
	l *utils.Logger
}

func (s sysloadLogger) Info(msg string, args ...any) {
	s.l.Infof(msg, args...)
}

func (s sysloadLogger) Warn(msg string, args ...any) {
	s.l.Warnf(msg, args...)
}

// initResourceGovernor 初始化全局资源调度中心（主程序与所有插件共用）。
//
// 该中心由主程序持有，生命周期独立于任何插件：插件未安装/未运行/启动中，
// 资源模式与档位状态依然可用。职责：
//   - 读取持久化的全局资源模式并下发 CPU 水位；
//   - 采样系统状态驱动档位机（前台让路 / 闲时加速 / 红线暂停）；
//   - 模式变更时广播给注册了资源钩子的插件；
//   - 为主程序索引任务提供暂停闸门与节奏限速。
func (k *Kernel) initResourceGovernor() {
	mode := sysload.PowerModeBalanced
	if k.appConfigMgr != nil {
		mode = sysload.ParsePowerMode(k.appConfigMgr.GetResourceMode())
	}

	g := sysload.NewGovernor(sysload.Options{Logger: sysloadLogger{l: k.logger}})
	g.SetMode(mode)
	g.OnModeChange(func(m sysload.PowerMode) {
		k.broadcastPowerMode(m)
	})
	// 采样循环在隐私同意后随其他后台任务一起启动（见 runPrivacySensitiveBackground）：
	// 模式与档位读取不依赖它，未启动时前端显示"初始化中"。
	k.governor = g

	if k.indexService != nil {
		k.indexService.SetResourceGovernor(g)
	}
	if k.pluginManager != nil {
		// 插件启动后立即同步全局模式，避免插件沿用自身旧配置造成"主机与插件不一致"
		k.pluginManager.SetOnPluginStarted(func(string) {
			k.broadcastPowerMode(g.Mode())
		})
	}

	k.logger.Infof("[Resource] Global governor initialized: mode=%s ceiling=%.2f", g.Mode(), g.EffectiveCeiling())
}

// broadcastPowerMode 把全局资源模式下发到插件（异步，不阻塞调用方）。
// 目前仅智能工坊注册了资源钩子；后续插件注册同一事件即可自动接入。
func (k *Kernel) broadcastPowerMode(mode sysload.PowerMode) {
	pm := k.pluginManager
	if pm == nil {
		return
	}
	event := plugin.HookVectorSetPowerMode
	if !pm.HasHooks(event) {
		return
	}
	payload := []byte(fmt.Sprintf(`{"power_mode":%q}`, string(mode)))
	go func() {
		defer func() {
			if r := recover(); r != nil {
				k.logger.Warnf("[Resource] Broadcast power mode panic: %v", r)
			}
		}()
		pm.TriggerHook(event, payload)
	}()
}

// GetResourceGovernor 返回全局资源调度中心（可能为 nil，调用方需判空）。
func (k *Kernel) GetResourceGovernor() *sysload.Governor {
	return k.governor
}
