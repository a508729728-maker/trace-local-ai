package plugin

import (
	"context"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/config"
	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
)

// ===== 钩子触发侧故障自愈（HookRecovery） =====
//
// 背景：插件处于 StateError（启动失败/崩溃遗留）或运行中心跳过期时，TriggerHook
// 的冷却期/状态错误拦截会把业务调用一并拒绝，前端只能展示「启动失败或运行中崩溃
//（当前状态：error），请到插件管理页查看原因并重启」——用户被锁死在报错里。
//
// 本模块在拦截之前插入自愈网关：仅对「已启用且处于明确故障态」的插件后台执行一次
// 有界重启（复用 StartLoadedPlugin：error 自动重载、连接失效重载重建），等待就绪后
// 本次调用继续走正常流程；恢复未就绪才返回拒绝响应，且文案区分「恢复进行中」与
// 「恢复失败」，不再出现死锁式报错。
//
// 人机分离约束：loaded 不再视为可自愈态（无法区分「安装后待启用」与「用户要求运行」），
// 未启用插件一律不自动拉起——机器只恢复用户既有的运行意图。
//
// 安全边界：
//   - 冷却期内不自愈（熔断退避语义优先，防无限重启风暴）；冷却到期后下一次触发
//     自动恢复。
//   - singleflight：同插件并发触发共享同一次恢复流程（done channel 广播完成）。
//   - 限流：同插件两次恢复尝试最小间隔 hookRecoveryMinGap，防 UI 轮询反复拉起。
//   - 恢复失败计入调用侧熔断（recordCallFailure），连续失败进入冷却期保护。
//   - 未加载（StateUnloaded，用户禁用/未启用）不自愈：尊重显式启用流程。

const (
	// hookRecoveryWait 触发方等待恢复完成的同步上限。
	// 需小于 RPC 管道 30s hook watchdog：等待期间本次调用尚未发起 RPC，超时后
	// 返回「恢复中」响应让前端稍后重试，后台恢复继续执行不受影响。
	hookRecoveryWait = 20 * time.Second
	// hookRecoveryMinGap 同插件两次恢复尝试的最小间隔
	hookRecoveryMinGap = 10 * time.Second
)

// hookRecoveryState 单个插件的恢复流程状态（由 hookRecoveryMu 保护）
type hookRecoveryState struct {
	inFlight    bool
	done        chan struct{}
	lastAttempt time.Time
}

// needsHookRecovery 判定插件是否处于「钩子触发可自愈」的故障态
func (m *Manager) needsHookRecovery(pluginID string) bool {
	// 🔒 用户手动停止静默（最高优先级，双重检查）：
	// 标记位或 StateStopped 任一命中都不允许自动拉起。手动停止与异常崩溃完全
	// 独立（见 manager_manual_stop.go），用户点了「停止」就绝不自动重试/重连/拉起。
	if m.IsUserManualStopped(pluginID) {
		return false
	}
	entry, ok := m.registry.Get(pluginID)
	if !ok || entry.Plugin == nil {
		return false
	}
	// 机器只恢复既有运行意图（INV-2）：意图非 running 一律不得由业务 hook 拉起。
	// 旧数据经 schema v2 迁移后，running_intent 是唯一权威；Enabled 仅保留兼容判断。
	if m.getRunningIntent(pluginID) != config.IntentRunning {
		return false
	}
	if blocked, _ := m.isPluginBlocked(pluginID); blocked {
		// 待配置不是故障（INV-5）：不进入自愈、不置 error、不计熔断，等用户修配置后显式启动
		return false
	}
	if m.isMachineStartSuppressed(pluginID, "") {
		// 机器临时抑制有效期内不反复尝试（避免同配置日志风暴）
		return false
	}
	if entry.Info == nil || !entry.Info.Enabled {
		return false
	}
	switch entry.State {
	case StateError:
		// 冷却期内由熔断退避接管，不抢跑；到期后下一次触发自动恢复
		return !m.isInCooldown(pluginID)
	case StateLoaded:
		// loaded 不再视为可自愈态：它同时表示「安装后待启用」「启动中」与
		// 「崩溃后已重载未启动」，无法区分用户是否要求运行。自动启动只允许
		// 从明确故障态（error / 心跳过期）恢复，loaded 一律交给用户显式启动。
		return false
	case StateRunning:
		// 运行中但心跳过期（推理卡死/RPC 半挂）：重启自愈。
		// 心跳阈值大于在途 hook watchdog（35s），不会误杀正常慢调用。
		return !m.isPluginQuickAlive(pluginID)
	case StateStopped:
		// 用户手动停止：静默，绝不自动拉起（Manual Stop ≠ Crashed）
		return false
	case StateUnloaded:
		// 用户禁用/未启用：尊重显式启用流程
		return false
	}
	return false
}

// autoRecoverBeforeHook 钩子触发前的故障自愈网关。
// 返回 (attempted, recovered)：
//   - attempted=false：插件健康，无需恢复，调用方继续正常流程
//   - attempted=true && recovered=true：恢复完成且插件就绪，继续正常流程
//   - attempted=true && recovered=false：恢复未就绪（失败/等待超时/限流），
//     调用方返回 hookRecoveryPendingMessage 文案，替代原死锁式报错
func (m *Manager) autoRecoverBeforeHook(ctx context.Context, pluginID, event string) (attempted, recovered bool) {
	if !m.needsHookRecovery(pluginID) {
		return false, false
	}

	m.hookRecoveryMu.Lock()
	st, ok := m.hookRecoveryStates[pluginID]
	if !ok {
		st = &hookRecoveryState{}
		m.hookRecoveryStates[pluginID] = st
	}
	if st.inFlight {
		done := st.done
		m.hookRecoveryMu.Unlock()
		m.logger.Infof("[HookRecovery] %s recovery in flight, co-waiting (trigger=%s)", pluginID, event)
		return m.awaitHookRecovery(ctx, pluginID, done)
	}
	if !st.lastAttempt.IsZero() && time.Since(st.lastAttempt) < hookRecoveryMinGap {
		m.hookRecoveryMu.Unlock()
		m.logger.Infof("[HookRecovery] %s recovery rate-limited (last attempt %v ago, trigger=%s)",
			pluginID, time.Since(st.lastAttempt).Round(time.Second), event)
		return true, false
	}
	st.inFlight = true
	st.done = make(chan struct{})
	st.lastAttempt = time.Now()
	done := st.done
	m.hookRecoveryMu.Unlock()

	go m.runHookRecovery(pluginID, event, done)
	return m.awaitHookRecovery(ctx, pluginID, done)
}

// awaitHookRecovery 等待在途恢复完成（或等待预算耗尽/调用方取消）。
// 恢复 goroutine 不受等待超时影响——等待超时仅让本次调用尽早返回「恢复中」。
func (m *Manager) awaitHookRecovery(ctx context.Context, pluginID string, done chan struct{}) (attempted, recovered bool) {
	timer := time.NewTimer(hookRecoveryWait)
	defer timer.Stop()
	select {
	case <-done:
		return true, m.isHookRecoveryReady(pluginID)
	case <-ctx.Done():
		m.logger.Infof("[HookRecovery] %s caller canceled while waiting (recovery continues in background)", pluginID)
		return true, false
	case <-timer.C:
		m.logger.Warnf("[HookRecovery] %s recovery wait %v exceeded (recovery continues in background)",
			pluginID, hookRecoveryWait)
		return true, false
	}
}

// runHookRecovery 执行一次有界恢复，按故障态选择路径：
//   - StateRunning 但心跳过期（锁死/半挂）：先停后启（StopLoadedPlugin 幂等，
//     StartLoadedPlugin 对 loaded 直启），否则 StartLoadedPlugin 对 running 态
//     幂等直返，永远无法真正重启卡死的插件；
//   - StateError：直接 StartLoadedPlugin（内部自动重载、连接失效重载重建），
//     全程同步可判定成败。
//
// 恢复成功后 StartLoadedPlugin 已转 running、刷新心跳并 ResetCircuit，
// 调用方的冷却/状态错误拦截自然放行。失败计入调用侧熔断（连续失败进冷却）。
func (m *Manager) runHookRecovery(pluginID, event string, done chan struct{}) {
	defer close(done)
	if entry, ok := m.registry.Get(pluginID); ok && entry.State == StateRunning {
		// 运行中但判定不可用（心跳过期）→ 先停后启，强制重建进程/连接
		if stopErr := m.StopLoadedPlugin(pluginID); stopErr != nil {
			m.logger.Warnf("[HookRecovery] %s stop before restart failed (continuing): %v", pluginID, stopErr)
		}
	}
	if err := m.StartLoadedPluginWithSource(pluginID, StartSourceHookRecovery); err != nil {
		if pkgerrors.GetCode(err) == pkgerrors.ErrVectorNeedsConfig {
			// 机器来源遇待配置：只做内存临时抑制，不写 blocked、不置 error、不计熔断
			m.suppressMachineStart(pluginID, "")
			m.logger.Warnf("[HookRecovery] %s start skipped: needs config (trigger=%s, suppressed for %s): %v",
				pluginID, event, machineSuppressTTL, err)
			return
		}
		m.logger.Warnf("[HookRecovery] %s auto-restart failed (trigger=%s): %v", pluginID, event, err)
		m.recordCallFailure(pluginID)
		return
	}
	m.logger.Infof("[HookRecovery] %s auto-recovered (trigger=%s)", pluginID, event)
}

// isHookRecoveryReady 恢复完成后的就绪判定：
// running+心跳新鲜 → 完全就绪；loaded+子进程存活 → 管理事件可直达 RPC、
// 业务事件交由 waitPluginStartup 短暂等待，均视为可继续本次调用。
func (m *Manager) isHookRecoveryReady(pluginID string) bool {
	entry, ok := m.registry.Get(pluginID)
	if !ok || entry.Plugin == nil {
		return false
	}
	if entry.State == StateRunning && m.isPluginQuickAlive(pluginID) {
		return true
	}
	if entry.State == StateLoaded {
		if rp, isRemote := entry.Plugin.(*RemotePlugin); isRemote && rp.IsRunningFlag() {
			return true
		}
	}
	return false
}

// canServeManagementHook 判定管理/只读事件能否由当前子进程直接应答。
// loaded（已 Init、hooks 已注册、尚未 Start）与 error（Start 失败但进程仍在）
// 状态下 RPC 通道可用，配置查询、模型下载/导入必须照常放行；进程已退出
// （用户停止/崩溃清理）则返回 false，交回故障自愈或状态拦截处理。
func (m *Manager) canServeManagementHook(pluginID string) bool {
	entry, ok := m.registry.Get(pluginID)
	if !ok || entry.Plugin == nil {
		// 未注册：不存在可自愈的进程，保持「直达 RPC、由 hook 层自然返回未找到」的旧语义
		return true
	}
	if rp, isRemote := entry.Plugin.(*RemotePlugin); isRemote {
		return !rp.NeedsReinit()
	}
	return true
}

// hookRecoveryPendingMessage 自愈未就绪时的用户文案：区分「恢复进行中」与
// 「恢复失败」，替代原先「启动失败或运行中崩溃…请到插件管理页查看原因并重启」
// 的死锁式报错（用户切换模型被 20104 锁死的直接痛点）。
func (m *Manager) hookRecoveryPendingMessage(pluginID string) string {
	if entry, ok := m.registry.Get(pluginID); ok && entry.State == StateError {
		return "已尝试自动恢复但未成功，请稍后重试；若持续失败请到插件管理页查看原因并重启插件"
	}
	return "检测到插件未就绪，正在后台自动恢复（重启插件中），请稍候数秒后重试"
}
