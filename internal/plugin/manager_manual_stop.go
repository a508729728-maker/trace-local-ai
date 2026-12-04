package plugin

import (
	"github.com/a508729728-maker/trace-local-ai/internal/config"
	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
)

// ===== 用户手动停止（Manual Stop）与异常崩溃（Crashed）的状态分离 =====
//
// 背景（2026-11-11 日志实证）：用户手动停止 vector 插件后，前端轮询
// （get_status/llm_health/download_eg2_model/index_status）持续触发 HookRecovery
// 自愈网关，插件被反复自动拉起（needsHookRecovery 对 StateLoaded 一律返回 true），
// 伴随 40 次/30s 熔断告警。手动停止与异常崩溃在旧状态机中共享 loaded/error 两态，
// 容灾逻辑无法区分「用户不想让它跑」和「系统该把它救活」。
//
// 本模块建立用户意图通道：
//   - StopPluginByUser：唯一置位 manualStopped 标记 + 进入 StateStopped 的入口；
//   - StartPluginByUser：唯一清除标记的入口（清标记 → StartLoadedPlugin）；
//   - Patrol / HookRecovery / 看门狗在自动拉起前强制检查标记，true 即静默。
//   - 标记同步持久化到 app_config.json（#1 整改）：应用重启后据此跳过自动拉起，
//     内存 map 只服务运行期自愈路径判定，持久层才是跨重启的用户意图权威源。
//
// 内部自愈路径（runHookRecovery 先停后启、崩溃重启、巡检重建）继续直接使用
// StopLoadedPlugin/StartLoadedPlugin，绝不触碰本标记，避免自愈流程误设标记、
// 永久静默崩溃自愈（2026-10-21 同类教训）。

// StopPluginByUser 用户手动停止插件（前端「停止」按钮唯一后端入口）。
// 前端停止按钮仅在 running 态可见：running → 停止 + 落 StateStopped + 置标记；
// stopped → 幂等（保持 StateStopped + 标记）。
// loaded/error 前态不做手动停止标记——这两个状态只会由内部管道流程
// （restartPlugin/autoRecover 的先停步骤）触达，保持原 StopLoadedPlugin 语义：
// loaded（安装后待启用）仍允许业务钩子拉起，error 仍走崩溃自愈，语义不被污染。
// StateStopped 与 StateError（崩溃）完全隔离：此后 Patrol/HookRecovery 一律静默。
func (m *Manager) StopPluginByUser(pluginID string) error {
	pluginID = m.resolvePluginID(pluginID)
	entry, ok := m.registry.Get(pluginID)
	if !ok {
		return m.errNotInstalled(pluginID)
	}
	wasRunning := entry.State == StateRunning
	wasStopped := entry.State == StateStopped

	// P2-1 同款「人工介入优先」：作废在途崩溃自愈任务（含退避等待中的重启协程），
	// 否则用户点停止后，backoff 中的 runCrashRestart 仍会把插件拉起
	m.cancelCrashRestart(pluginID)

	if err := m.StopLoadedPlugin(pluginID); err != nil {
		return err
	}
	if wasRunning || wasStopped {
		// 用户意图通道（schema v2）：点停止 = 明确的 stopped 意图，机器来源此后一律不得拉起。
		m.persistRunningIntent(pluginID, config.IntentStopped)
		m.persistPluginBlocked(pluginID, false, "")
		m.setUserManualStopped(pluginID, true)
		m.persistManualStop(pluginID, true)
		// 先落状态再置位标记：任何在途自愈判定（needsHookRecovery/Patrol）读到
		// StateStopped 或标记后都会静默，两步之间不存在「可被拉起」的窗口。
		m.registry.SetState(pluginID, StateStopped)
		m.logger.Infof("[ManualStop] %s stopped by user (state=stopped, intent=stopped)", pluginID)
	}
	return nil
}

// StartPluginByUser 用户手动启动插件（前端「启动」按钮唯一后端入口）。
// 写入规则（规范 §4，先写意图、后校验）：
//  1. 立即写 running_intent=running（表达用户要求，而非启动结果）；
//  2. 立即清除持久化 blocked（用户显式启动即视为要重新校验）与机器临时抑制；
//  3. 再执行启动校验：成功 running；缺配置失败落 blocked（保持 loaded）；
//     其他失败沿用既有 StateError + 冷却退避自愈。
func (m *Manager) StartPluginByUser(pluginID string) error {
	pluginID = m.resolvePluginID(pluginID)
	m.setUserManualStopped(pluginID, false)
	m.persistManualStop(pluginID, false)

	// 1/2. 意图与抑制位：先写意图、先清 blocked / 机器临时抑制，再校验
	m.persistRunningIntent(pluginID, config.IntentRunning)
	m.persistPluginBlocked(pluginID, false, "")
	m.clearMachineSuppress(pluginID)

	if err := m.StartLoadedPluginWithSource(pluginID, StartSourceUserStart); err != nil {
		if pkgerrors.GetCode(err) == pkgerrors.ErrVectorNeedsConfig {
			// 待配置不是故障：保持 loaded（配置页 / 下载 / 导入 RPC 可用），落 blocked 抑制重启后自动重试
			m.persistPluginBlocked(pluginID, true, err.Error())
			m.logger.Warnf("[ManualStop] %s start blocked by missing config: %v", pluginID, err)
		}
		return err
	}
	m.logger.Infof("[ManualStop] %s started by user (intent=running, blocked cleared)", pluginID)
	// 用户显式启动成功：补做后台待办（light/heavy），全量重建由本次启动覆盖
	m.dispatchPending(pluginID)
	return nil
}

// IsUserManualStopped 返回插件是否处于用户手动停止标记位。
// Patrol/HookRecovery/看门狗在执行自动拉起前必须强制检查本标记。
func (m *Manager) IsUserManualStopped(pluginID string) bool {
	if pluginID == "" {
		return false
	}
	m.manualStopMu.RLock()
	defer m.manualStopMu.RUnlock()
	return m.manualStopped[pluginID]
}

func (m *Manager) setUserManualStopped(pluginID string, stopped bool) {
	m.manualStopMu.Lock()
	defer m.manualStopMu.Unlock()
	if m.manualStopped == nil {
		m.manualStopped = make(map[string]bool)
	}
	if stopped {
		m.manualStopped[pluginID] = true
	} else {
		delete(m.manualStopped, pluginID)
	}
}

// persistManualStop 同步持久化手动停止标记到 app_config.json（configManager 缺省时静默跳过，
// 如部分测试环境未装配全局配置）。
func (m *Manager) persistManualStop(pluginID string, stopped bool) {
	if m.configManager == nil {
		return
	}
	m.configManager.SetPluginManualStop(pluginID, stopped)
}

// restorePersistedManualStop 启动期回灌：把持久化的「用户手动停止」标记灌回内存 map，
// 使 Patrol/HookRecovery/看门狗/崩溃自愈四条自动拉起路径的既有内存标记检查直接生效。
// 返回 true 表示该插件处于用户手动停止态（startup 通道据此跳过 loadAndStartPlugin）。
func (m *Manager) restorePersistedManualStop(pluginID string) bool {
	if m.configManager == nil {
		return false
	}
	flag := m.configManager.GetPluginManualStop(pluginID)
	if flag == nil || !*flag {
		return false
	}
	m.setUserManualStopped(pluginID, true)
	m.logger.Infof("[ManualStop] %s startup skipped: user manual stop persisted (user start/enable required to clear)", pluginID)
	return true
}
