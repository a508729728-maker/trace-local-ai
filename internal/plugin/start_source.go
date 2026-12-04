package plugin

// ===== 启动来源（StartSource）与启动副作用 =====
//
// 规范依据：docs/04-技术规范/插件生命周期技术规范_v1.0.md §6。
// 所有启动入口必须显式声明来源；只有用户来源允许全量重建类副作用，
// 机器来源（应用启动恢复 / 更新恢复 / 崩溃自愈 / 钩子自愈）只做最小恢复。

// StartSource 启动来源
type StartSource string

const (
	// StartSourceUserStart 用户点「启动」
	StartSourceUserStart StartSource = "user_start"
	// StartSourceUserEnable 用户点「启用」
	StartSourceUserEnable StartSource = "user_enable"
	// StartSourceAppStartup 应用启动恢复既有意图
	StartSourceAppStartup StartSource = "app_startup_restore"
	// StartSourceUpdateRestore 更新/重装后恢复既有意图
	StartSourceUpdateRestore StartSource = "update_restore"
	// StartSourceCrashRecovery 崩溃自愈 / 熔断恢复
	StartSourceCrashRecovery StartSource = "crash_recovery"
	// StartSourceHookRecovery 业务钩子触发侧自愈
	StartSourceHookRecovery StartSource = "hook_recovery"
)

// IsUser 是否用户来源（唯一允许全量重建副作用的来源集合）。
func (s StartSource) IsUser() bool {
	return s == StartSourceUserStart || s == StartSourceUserEnable
}

func (s StartSource) String() string {
	if s == "" {
		return "unknown"
	}
	return string(s)
}

// StartOptions 启动选项
type StartOptions struct {
	Source StartSource
}

// StartSourceAware 支持声明启动来源的插件（同进程插件 / 插件宿主侧转发）。
// 未实现该接口的第三方插件按「机器恢复」处理，不得按用户来源放行重活。
type StartSourceAware interface {
	SetStartSource(source string)
}

// startPluginInstanceWithSource 按来源启动插件实例：
//   - 远程插件：经 RPC 把来源透传给子进程（start 方法 params，旧插件忽略该参数）；
//   - 同进程插件：实现 StartSourceAware 时先注入来源，Start 返回后复位；
//   - 未声明来源能力的第三方插件：按机器来源的最小副作用处理。
func (m *Manager) startPluginInstanceWithSource(p Plugin, source StartSource) error {
	if rp, ok := p.(*RemotePlugin); ok {
		return rp.StartWithSource(source)
	}
	if sa, ok := p.(StartSourceAware); ok {
		sa.SetStartSource(source.String())
		defer sa.SetStartSource("")
	}
	return p.Start()
}
