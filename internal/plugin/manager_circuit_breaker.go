package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/errors"
)

// ==================== 熔断与自愈配置 ====================

// CircuitBreakerState 插件熔断状态（每个插件独立实例）
type CircuitBreakerState struct {
	IsBroken         bool               `json:"isBroken"`         // 是否已熔断
	BrokenAt         time.Time          `json:"brokenAt"`         // 熔断时间点
	CooldownDuration time.Duration      `json:"cooldownDuration"` // 冷却时间（纳秒，使用该插件自身的配置）
	TotalRestarts    int                `json:"totalRestarts"`    // 累计重启次数（本次运行周期）
	cancelFunc       context.CancelFunc // 冷却计时器取消函数，防止 goroutine 泄漏
}

// ==================== 统一巡检配置 ====================

const (
	// 就绪探针（readiness）配置
	maxReadinessFailures  = 3                 // 连续就绪探测失败次数阈值
	loadedTimeout         = 120 * time.Second // StateLoaded 最大等待超时，超时自动卸载
	readinessWarnInterval = 10 * time.Minute  // 「等待手动启动」提示节流间隔（同插件一条/10min）

	// 存活探针（liveness）配置
	patrolInterval = 60 * time.Second // 巡检间隔
)

// Shutdown 关闭插件管理器
func (m *Manager) Shutdown() error {
	// P2-1：先置关闭标志，终止在途崩溃自愈等待，避免退出过程中又拉起插件
	m.shuttingDown.Store(true)
	m.logger.Info("[Plugin] Shutting down plugin manager...")

	// 1. 停止巡检协程
	m.logger.Info("[Plugin] Step 1/5: Stopping patrol...")
	m.StopWatchdog()
	m.logger.Info("[Plugin] Step 1/5: Patrol stopped")

	// 2. 关闭父进程 RPC 服务端（双向 RPC）
	m.logger.Info("[Plugin] Step 2/5: Closing parent RPC server...")
	if m.parentRPCServer != nil {
		m.parentRPCServer.Close()
		m.logger.Info("[Plugin] Step 2/5: Parent RPC server closed")
	} else {
		m.logger.Info("[Plugin] Step 2/5: Parent RPC server is nil, skipping")
	}

	// 3. 取消所有冷却计时器 goroutine，防止泄漏
	m.logger.Info("[Plugin] Step 3/5: Cancelling all cooldown timers...")
	m.cancelAllCooldowns()
	m.logger.Info("[Plugin] Step 3/5: All cooldown timers cancelled")

	// 4. 清理 ping 缓存
	m.pingCacheMu.Lock()
	m.pingCache = make(map[string]time.Time)
	m.pingCacheMu.Unlock()

	// 5. 清理巡检状态追踪
	m.patrolMu.Lock()
	m.loadedSince = make(map[string]time.Time)
	m.readinessFailCount = make(map[string]int)
	m.livenessFailCount = make(map[string]int)
	m.patrolHealth = make(map[string]bool)
	m.readinessWarnLast = make(map[string]time.Time)
	m.patrolMu.Unlock()

	// 6. 卸载所有插件
	entries := m.registry.ListAll()
	m.logger.Infof("[Plugin] Step 4/5: Unloading %d plugins...", len(entries))
	for _, entry := range entries {
		if entry.State == StateRunning || entry.State == StateLoaded {
			m.logger.Infof("[Plugin] Unloading plugin: %s (state: %s)", entry.Plugin.ID(), entry.State)
			if err := m.UnloadPlugin(entry.Plugin.ID()); err != nil {
				m.logger.Errorf("[Plugin] Failed to unload plugin %s: %v", entry.Plugin.ID(), err)
			}
		}
	}
	// 兜底：释放所有插件上下文（覆盖未处于 Running/Loaded 状态的插件，防止日志文件句柄泄漏）
	for _, entry := range entries {
		if ctx := m.registry.TakeCtx(entry.Plugin.ID()); ctx != nil {
			ctx.Close()
		}
	}
	m.logger.Infof("[Plugin] Step 5/5: All %d plugins unloaded", len(entries))

	m.logger.Info("[Plugin] Plugin manager shutdown completed")
	return nil
}

// ==================== 熔断与自愈核心方法 ====================

// tryHandlePluginFailure 异步故障处理入口（P1-9/P2-2）
// 用 restarting 标志防止异步调用下两个巡检周期并发触发重复重启
// （handlePluginFailure 内部会释放 restartMu 执行卸载/加载，存在重叠窗口）。
func (m *Manager) tryHandlePluginFailure(pluginID string) {
	// 🔒 用户手动停止静默（最高优先级）：手动停止后业务调用失败会累计调用侧
	// 熔断并走到本入口，绝不自动重启（Manual Stop ≠ Crashed，v0.9.57）
	if m.IsUserManualStopped(pluginID) {
		return
	}
	m.restartMu.Lock()
	if m.restarting[pluginID] {
		m.restartMu.Unlock()
		m.logger.Debugf("[Patrol] %s restart already in progress, skipping", pluginID)
		return
	}
	m.restarting[pluginID] = true
	m.restartMu.Unlock()

	defer func() {
		m.restartMu.Lock()
		m.restarting[pluginID] = false
		m.restartMu.Unlock()
	}()

	m.handlePluginFailure(pluginID)
}

// handlePluginFailure 处理插件故障：尝试重启，失败达到阈值则熔断
// 每个插件独立计数、独立配置、独立熔断
// 重建前先注销 hooks 拒绝新请求，等待现有请求完成，防止积压请求污染新实例
func (m *Manager) handlePluginFailure(pluginID string) {
	m.restartMu.Lock()
	defer m.restartMu.Unlock()

	// 🔒 用户手动停止静默：双重检查（与 tryHandlePluginFailure 入口一致），
	// 手动停止的插件绝不允许被巡逻兵/熔断自愈自动重启
	if m.IsUserManualStopped(pluginID) {
		m.logger.Infof("[Patrol] %s user manually stopped, auto restart silenced", pluginID)
		return
	}

	// 1. 检查是否已熔断（防止重复触发）
	if cb, ok := m.circuitBreaker[pluginID]; ok && cb.IsBroken {
		m.logger.Warnf("[Patrol] %s already in circuit break, skipping", pluginID)
		return
	}

	// 2. 读取当前重启次数（每插件独立计数）
	attempts := m.restartCount[pluginID]

	// 3. 获取该插件的有效配置（全局默认 + 插件级覆盖合并）
	// 注意：getPluginConfig 第二个返回值是熔断冷却时间（cooldown），不是重启延迟；
	// 重启延迟统一取全局 watchdogCfg.RestartDelay（见下方 5c 步骤），冷却时间在 triggerCircuitBreakLocked 内单独获取
	maxAttempts, _, _ := m.watchdogCfg.getPluginConfig(pluginID)

	// 4. 判断是否已达该插件的重启上限
	if attempts >= maxAttempts {
		// ======== 触发熔断 ========
		m.triggerCircuitBreakLocked(pluginID)
		return
	}

	// 5. 尝试重启
	m.logger.Warnf("[Patrol] %s attempting restart (%d/%d)...",
		pluginID, attempts+1, maxAttempts)

	// 5a. 重建前清理：先注销 hooks 拒绝新请求，再等待现有请求完成
	m.logger.Infof("[Patrol] %s unregistering hooks to reject new requests before restart", pluginID)
	m.restartMu.Unlock()
	m.hookManager.UnregisterPluginHooks(pluginID)
	m.restartMu.Lock()

	// 等待现有请求完成（Hook 层有 30s 超时，这里等待 5s 给大部分请求足够时间自然结束）
	const drainTimeout = 5 * time.Second
	m.logger.Infof("[Patrol] %s waiting %v for pending requests to drain", pluginID, drainTimeout)
	m.restartMu.Unlock()
	time.Sleep(drainTimeout)
	m.restartMu.Lock()

	// 5b. 卸载插件（停止 + 注销 hooks，回到 StateUnloaded 以便重新 LoadPlugin）
	m.restartMu.Unlock()
	err := m.UnloadPlugin(pluginID)
	m.restartMu.Lock()

	if err != nil {
		m.logger.Errorf("[Patrol] %s unload failed: %v", pluginID, err)
	}

	// 5c. 短暂等待（Stop 与 Start 之间的间隔）：使用全局 RestartDelay（默认 2s）
	// 修复：此前误用 getPluginConfig 返回的 cooldown（5min）作为延迟，导致一次 restart 内
	// unload 后空等 5 分钟，插件长时间不可用（日志表现为 restart 与成功之间约 5 分钟空洞）
	delay := m.watchdogCfg.RestartDelay
	if delay == 0 {
		delay = 2 * time.Second
	}
	m.restartMu.Unlock()
	time.Sleep(delay)
	m.restartMu.Lock()

	// 5d. 重新加载（Init + RegisterHooks）并启动
	m.restartMu.Unlock()
	loadErr := m.LoadPlugin(pluginID)
	if loadErr != nil {
		m.restartMu.Lock()
		m.logger.Errorf("[Patrol] %s reload failed: %v", pluginID, loadErr)
		m.restartCount[pluginID] = attempts + 1
		// P1-9：重启失败后立即评估是否达到熔断阈值，不再等待下一轮巡检（Error 态不再被跳过）
		if m.restartCount[pluginID] >= maxAttempts {
			m.triggerCircuitBreakLocked(pluginID)
		}
		return
	}
	startErr := m.StartLoadedPluginWithSource(pluginID, StartSourceCrashRecovery)
	m.restartMu.Lock()

	if startErr != nil {
		m.logger.Errorf("[Patrol] %s restart failed: %v", pluginID, startErr)
		m.restartCount[pluginID] = attempts + 1 // 重启失败，计数+1
		// P1-9：达到阈值立即熔断（含指数退避），不再等待下一轮 watchdog
		if m.restartCount[pluginID] >= maxAttempts {
			m.triggerCircuitBreakLocked(pluginID)
		}
		return
	}

	// 5e. 重启成功！重置计数器
	m.logger.Infof("[Patrol] %s restarted successfully", pluginID)
	m.restartCount[pluginID] = 0
}

// triggerCircuitBreakLocked 对插件执行熔断（调用方必须持有 m.restartMu 写锁）
func (m *Manager) triggerCircuitBreakLocked(pluginID string) {
	now := time.Now()
	_, cooldown, _ := m.watchdogCfg.getPluginConfig(pluginID)
	if cooldown == 0 {
		cooldown = 5 * time.Minute // 兜底默认值
	}

	// 使用可取消 context 防止 goroutine 泄漏
	cooldownCtx, cooldownCancel := context.WithCancel(context.Background())

	// 指数退避：冷却时间 = baseCooldown * 2^(重试次数)
	// 例：5min → 10min → 20min → 40min（上限 30min）
	multiplier := 1 << uint(m.restartCount[pluginID]) // 2^restartCount
	if multiplier < 1 {
		multiplier = 1
	}
	effectiveCooldown := cooldown * time.Duration(multiplier)
	const maxCooldown = 30 * time.Minute
	if effectiveCooldown > maxCooldown {
		effectiveCooldown = maxCooldown
	}

	m.circuitBreaker[pluginID] = &CircuitBreakerState{
		IsBroken:         true,
		BrokenAt:         now,
		CooldownDuration: effectiveCooldown,
		TotalRestarts:    m.restartCount[pluginID],
		cancelFunc:       cooldownCancel,
	}

	// P2-12：熔断进入 Error 态前同步清理子进程（杀进程树 + 注销 hooks），
	// 防止熔断后插件进程成为孤儿长期驻留、抢占端口。
	// UnloadPlugin 内部 stop RPC 最多等待 5s，需释放 restartMu 后再执行，
	// 避免长时间阻塞调用侧（TriggerHook 的 isInCooldown 读锁）。
	m.restartMu.Unlock()
	if err := m.UnloadPlugin(pluginID); err != nil {
		m.logger.Warnf("[Patrol] %s process cleanup on circuit break failed: %v", pluginID, err)
	}
	m.restartMu.Lock()

	maxAttempts, _, _ := m.watchdogCfg.getPluginConfig(pluginID)
	m.registry.SetStateWithReason(pluginID, StateError,
		fmt.Sprintf("circuit broken after %d restart failures, cooldown until %s",
			maxAttempts, now.Add(effectiveCooldown).Format("15:04:05")))

	m.logger.Errorf("[Patrol] CIRCUIT BROKEN: %s (restarts=%d, cooldown=%v)",
		pluginID, maxAttempts, effectiveCooldown)

	// 启动冷却到期清理 goroutine（可取消）
	go func() {
		select {
		case <-time.After(effectiveCooldown):
			m.restartMu.Lock()
			if cb, ok := m.circuitBreaker[pluginID]; ok && cb.IsBroken {
				cb.IsBroken = false
				m.logger.Infof("[Patrol] %s cooldown expired, manual re-enable allowed",
					pluginID)
			}
			m.restartMu.Unlock()
		case <-cooldownCtx.Done():
			m.logger.Debugf("[Patrol] %s cooldown timer cancelled (shutdown)", pluginID)
		}
	}()
}

// cancelAllCooldowns 取消所有冷却计时器，必须在 Shutdown 中调用
func (m *Manager) cancelAllCooldowns() {
	m.restartMu.Lock()
	defer m.restartMu.Unlock()

	count := 0
	for pluginID, cb := range m.circuitBreaker {
		if cb.cancelFunc != nil {
			cb.cancelFunc()
			count++
		}
		delete(m.circuitBreaker, pluginID)
	}
	if count > 0 {
		m.logger.Infof("[Patrol] Cancelled %d cooldown timers", count)
	}
}

// isInCooldown 检查插件是否处于熔断冷却期
func (m *Manager) isInCooldown(pluginID string) bool {
	m.restartMu.RLock()
	defer m.restartMu.RUnlock()

	cb, ok := m.circuitBreaker[pluginID]
	if !ok || !cb.IsBroken {
		return false
	}
	if time.Since(cb.BrokenAt) > cb.CooldownDuration {
		return false // 冷却已过
	}
	return true
}

// ResetCircuit 手动复位插件熔断状态（2-10：人工手动操作优先于系统自动化调度）
// 用户可在冷却期内主动清除熔断记录并重新启用插件
func (m *Manager) ResetCircuit(pluginID string) {
	// P2-1：人工复位同样作废在途崩溃自愈任务，避免自动流程与人工操作互相覆盖
	m.cancelCrashRestart(pluginID)

	m.restartMu.Lock()
	defer m.restartMu.Unlock()

	if cb, ok := m.circuitBreaker[pluginID]; ok {
		if cb.cancelFunc != nil {
			cb.cancelFunc() // 取消冷却到期清理 goroutine
		}
		delete(m.circuitBreaker, pluginID)
	}
	m.restartCount[pluginID] = 0
	m.logger.Infof("[Plugin] Circuit breaker manually reset for %s", pluginID)
}

// ForceEnablePlugin 强制启用插件（跳过熔断冷却期，2-10）
// 先手动复位熔断状态，再走正常启用流程
func (m *Manager) ForceEnablePlugin(pluginID string) error {
	m.ResetCircuit(pluginID)
	m.logger.Infof("[Plugin] User forced enable plugin (cooldown bypassed): %s", pluginID)
	return m.EnablePlugin(pluginID)
}

// resetRestartCount 重置指定插件的重启计数
func (m *Manager) resetRestartCount(pluginID string) {
	m.restartMu.Lock()
	defer m.restartMu.Unlock()
	m.restartCount[pluginID] = 0
}

// ==================== 崩溃自愈（P2-1） ====================

const (
	// maxCrashAutoRestarts 单次崩溃连击允许的自动重启次数上限
	maxCrashAutoRestarts = 3
	// crashStablePeriod 重启成功后运行满该时长才清零崩溃计数，防止"启动即崩"无限循环
	crashStablePeriod = 60 * time.Second
)

// crashRestartBackoff 第 1/2/3 次自动重启前的等待时间（指数退避）
var crashRestartBackoff = [maxCrashAutoRestarts]time.Duration{
	5 * time.Second,
	15 * time.Second,
	30 * time.Second,
}

// handlePluginCrashExit 子进程致命崩溃（exit code 2）后的自愈入口。
// 由 RemotePlugin.monitorProcess 在 onCrash 回调中触发，异步执行，不阻塞进程监控协程。
func (m *Manager) handlePluginCrashExit(pluginID string, exitCode int) {
	if exitCode != 2 || m.shuttingDown.Load() {
		return
	}

	// 🔒 用户手动停止静默：停止动作引发的进程退出（或停止后遗留崩溃上报）
	// 绝不触发崩溃自愈（Manual Stop ≠ Crashed，v0.9.57）
	if m.IsUserManualStopped(pluginID) {
		m.logger.Infof("[CrashRecovery] %s user manually stopped, crash auto restart silenced", pluginID)
		return
	}

	m.restartMu.Lock()
	if m.crashRestarting[pluginID] {
		m.restartMu.Unlock()
		m.logger.Debugf("[CrashRecovery] %s auto restart already in progress, skip", pluginID)
		return
	}
	// 熔断冷却期内不自动重启（与巡检一致，保留人工 ForceEnable 入口）
	if cb, ok := m.circuitBreaker[pluginID]; ok && cb.IsBroken {
		m.restartMu.Unlock()
		m.logger.Warnf("[CrashRecovery] %s is in circuit break, auto restart skipped", pluginID)
		return
	}
	m.crashRestarting[pluginID] = true
	// 复用巡检重启标志：整个自愈窗口内阻止 60s 巡检重复发起重启
	m.restarting[pluginID] = true
	epoch := m.crashRestartEpoch[pluginID]
	m.restartMu.Unlock()

	go m.runCrashRestart(pluginID, epoch)
}

// runCrashRestart 按退避序列执行自动重启；成功即返回，失败继续下一档。
// epoch 用于「人工介入优先」：Enable/Disable/ResetCircuit 递增 epoch 后，在途任务立即作废。
func (m *Manager) runCrashRestart(pluginID string, epoch int64) {
	defer func() {
		if r := recover(); r != nil {
			m.logger.Errorf("[CrashRecovery] %s panic during auto restart: %v", pluginID, r)
		}
		m.restartMu.Lock()
		m.crashRestarting[pluginID] = false
		m.restarting[pluginID] = false
		m.restartMu.Unlock()
	}()

	for {
		if m.shuttingDown.Load() {
			m.logger.Infof("[CrashRecovery] %s auto restart aborted (shutting down)", pluginID)
			return
		}

		m.restartMu.Lock()
		if m.crashRestartEpoch[pluginID] != epoch {
			m.restartMu.Unlock()
			m.logger.Infof("[CrashRecovery] %s auto restart cancelled by manual operation", pluginID)
			return
		}
		// 🔒 用户手动停止静默：退避等待期间用户点了「停止」（cancelCrashRestart
		// 已作废 epoch，此处标记检查为双保险）
		if m.IsUserManualStopped(pluginID) {
			m.restartMu.Unlock()
			m.logger.Infof("[CrashRecovery] %s auto restart aborted (user manually stopped)", pluginID)
			return
		}
		attempt := m.crashRestartCount[pluginID]
		if attempt >= maxCrashAutoRestarts {
			m.restartMu.Unlock()
			m.registry.SetStateWithReason(pluginID, StateError,
				fmt.Sprintf("auto restart exhausted after %d fatal crashes", maxCrashAutoRestarts))
			m.logger.Errorf("[CrashRecovery] %s auto restart exhausted (%d/%d), manual restart required",
				pluginID, attempt, maxCrashAutoRestarts)
			if m.crashReporter != nil {
				m.crashReporter(pluginID)
			}
			return
		}
		m.crashRestartCount[pluginID] = attempt + 1
		delay := crashRestartBackoff[attempt]
		m.restartMu.Unlock()

		m.logger.Warnf("[CrashRecovery] %s fatal crash (exit code 2), restart %d/%d in %v",
			pluginID, attempt+1, maxCrashAutoRestarts, delay)
		if !m.waitOrShutdown(delay) || m.crashEpochChanged(pluginID, epoch) {
			return
		}

		// 清理旧进程/上下文后重建
		if err := m.UnloadPlugin(pluginID); err != nil {
			m.logger.Warnf("[CrashRecovery] %s unload before restart failed: %v", pluginID, err)
		}
		delay = m.watchdogCfg.RestartDelay
		if delay <= 0 {
			delay = 2 * time.Second
		}
		if !m.waitOrShutdown(delay) || m.crashEpochChanged(pluginID, epoch) {
			return
		}

		if err := m.LoadPlugin(pluginID); err != nil {
			m.logger.Errorf("[CrashRecovery] %s reload failed (%d/%d): %v",
				pluginID, attempt+1, maxCrashAutoRestarts, err)
			continue
		}
		if err := m.StartLoadedPluginWithSource(pluginID, StartSourceCrashRecovery); err != nil {
			if errors.GetCode(err) == errors.ErrVectorNeedsConfig {
				// 机器来源遇待配置：临时抑制后停止重试，等用户修配置并显式启动
				m.suppressMachineStart(pluginID, "")
				m.logger.Warnf("[CrashRecovery] %s restart skipped: needs config (%v)", pluginID, err)
				return
			}
			m.logger.Errorf("[CrashRecovery] %s restart failed (%d/%d): %v",
				pluginID, attempt+1, maxCrashAutoRestarts, err)
			continue
		}

		m.logger.Infof("[CrashRecovery] %s restarted successfully (%d/%d)",
			pluginID, attempt+1, maxCrashAutoRestarts)
		m.resetRestartCount(pluginID)
		m.armCrashCounterReset(pluginID, attempt+1)
		return
	}
}

// armCrashCounterReset 插件稳定运行 crashStablePeriod 后清零崩溃计数。
// 若期间再次崩溃（计数已增长），本次计时器不生效，保证"启动即崩"仍受 3 次上限约束。
func (m *Manager) armCrashCounterReset(pluginID string, snapshot int) {
	go func() {
		if !m.waitOrShutdown(crashStablePeriod) {
			return
		}
		m.restartMu.Lock()
		defer m.restartMu.Unlock()
		if m.crashRestartCount[pluginID] != snapshot || m.crashRestarting[pluginID] {
			return
		}
		if entry, ok := m.registry.Get(pluginID); !ok || entry.State != StateRunning {
			return
		}
		m.crashRestartCount[pluginID] = 0
		m.logger.Infof("[CrashRecovery] %s stable for %v, crash counter reset", pluginID, crashStablePeriod)
	}()
}

// cancelCrashRestart 人工介入时作废在途自愈任务并清零计数。
func (m *Manager) cancelCrashRestart(pluginID string) {
	m.restartMu.Lock()
	defer m.restartMu.Unlock()
	m.crashRestartEpoch[pluginID]++
	m.crashRestartCount[pluginID] = 0
}

// crashEpochChanged 人工操作是否已作废当前自愈任务
func (m *Manager) crashEpochChanged(pluginID string, epoch int64) bool {
	m.restartMu.RLock()
	defer m.restartMu.RUnlock()
	return m.crashRestartEpoch[pluginID] != epoch
}

// waitOrShutdown 等待 d 后返回 true；等待期间进入关闭流程则返回 false（200ms 粒度响应退出）。
func (m *Manager) waitOrShutdown(d time.Duration) bool {
	const tick = 200 * time.Millisecond
	deadline := time.Now().Add(d)
	for {
		if m.shuttingDown.Load() {
			return false
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return true
		}
		if remaining > tick {
			remaining = tick
		}
		time.Sleep(remaining)
	}
}

// ==================== 熔断拒绝日志聚合（P2-1） ====================

// cbRejectAccum 单个插件的熔断拒绝日志聚合窗口
type cbRejectAccum struct {
	count       int
	windowStart time.Time
	reason      string
	lastEvent   string
}

// logCircuitReject 熔断拒绝日志按 30s 聚合：窗口内首条立即打印，其余静默计数，
// 窗口结束后的首条拒绝先输出上一窗口汇总，避免插件故障期每秒刷屏。
func (m *Manager) logCircuitReject(pluginID, reason, event string) {
	const window = 30 * time.Second
	now := time.Now()

	m.cbRejectMu.Lock()
	acc, ok := m.cbRejectLog[pluginID]
	if !ok || now.Sub(acc.windowStart) >= window {
		if ok && acc.count > 1 {
			m.logger.Warnf("[CircuitBreak] %s rejected %d calls in last %v (reason: %s, last event: %s)",
				pluginID, acc.count, now.Sub(acc.windowStart).Truncate(time.Second), acc.reason, acc.lastEvent)
		}
		m.cbRejectLog[pluginID] = &cbRejectAccum{
			count:       1,
			windowStart: now,
			reason:      reason,
			lastEvent:   event,
		}
		m.cbRejectMu.Unlock()
		m.logger.Warnf("[CircuitBreak] %s call rejected: %s (event: %s)", pluginID, reason, event)
		return
	}
	acc.count++
	acc.lastEvent = event
	m.cbRejectMu.Unlock()
}

// GetCircuitStatus 返回插件的熔断状态（供前端展示），返回副本避免外部修改
func (m *Manager) GetCircuitStatus(pluginID string) *CircuitBreakerState {
	m.restartMu.RLock()
	defer m.restartMu.RUnlock()

	if cb, ok := m.circuitBreaker[pluginID]; ok {
		copy := *cb
		copy.cancelFunc = nil // 不暴露内部取消函数
		return &copy
	}
	return nil
}

// ==================== 主程序主动熔断（调用侧） ====================

// extractPluginIDFromEvent 从钩子事件名中提取插件 ID
// 事件名格式为 "{pluginID}.{action}"，如 "vector.search" → "vector"
func extractPluginIDFromEvent(event string) string {
	for i := 0; i < len(event); i++ {
		if event[i] == '.' {
			return event[:i]
		}
	}
	return ""
}

// unavailableMessage 返回插件不可用的基础兜底文案（无状态信息时使用）。
// 管理类事件（模式切换/配置查询等）并不是搜索请求，不能提示「已切换到本地搜索」，
// 否则用户会误以为切换已成功降级，看不到真实原因（插件未运行或熔断冷却中）。
func unavailableMessage(event string) string {
	if isManagementEvent(event) || !isSearchEvent(event) {
		return pluginUnavailableHint
	}
	return errors.ErrorMessage(errors.ErrSearchPluginDown)
}

// isSearchEvent 是否为搜索类业务事件（只有这类事件才谈得上「切换到本地搜索」）
func isSearchEvent(event string) bool {
	return strings.Contains(event, "search")
}

// pluginUnavailableHint 管理类事件的通用兜底文案
const pluginUnavailableHint = "服务暂时不可用，请稍后重试；若持续失败，请在插件管理中重新启动"

// pluginDisplayName 插件 ID → 用户可读名称（错误文案里不再只写「向量插件」这种笼统称呼）
func pluginDisplayName(pluginID string) string {
	switch pluginID {
	case PluginIDVector:
		return "智能工坊"
	case "holomedia":
		return "全息媒体库插件"
	case "rag":
		return "知识库插件"
	case "rerank":
		return "重排插件"
	default:
		if pluginID == "" || isNumericID(pluginID) {
			// 商城安装后注册表键可能是商店行 id（如 4），对用户没有意义，统一称「插件」
			return "插件"
		}
		return pluginID + " 插件"
	}
}

// isNumericID 注册键是否为纯数字（商城行 id）
func isNumericID(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// decorateUnavailable 把具体原因拼成最终展示文案：
// 业务事件补充「已切换到本地搜索」，管理事件补充恢复建议，避免只有一句笼统的「暂时不可用」。
func decorateUnavailable(pluginID, event, reason string) string {
	if reason == "" {
		return unavailableMessage(event)
	}
	name := pluginDisplayName(pluginID)
	if isSearchEvent(event) && !isManagementEvent(event) {
		return name + reason + "；本次已改用本地搜索"
	}
	return name + reason
}

// cooldownMessage 熔断冷却期的具体原因（含剩余时间）
func (m *Manager) cooldownMessage(pluginID string) string {
	m.restartMu.RLock()
	cb, ok := m.circuitBreaker[pluginID]
	m.restartMu.RUnlock()
	if !ok || !cb.IsBroken {
		return "暂时不可用"
	}
	remain := cb.CooldownDuration - time.Since(cb.BrokenAt)
	if remain < 0 {
		remain = 0
	}
	return fmt.Sprintf("正在自动恢复，约 %d 秒后即可使用", int(remain.Seconds()+0.5))
}

// stateErrorMessage 注册表状态为 error 时的具体原因
func (m *Manager) stateErrorMessage(pluginID string) string {
	if entry, ok := m.registry.Get(pluginID); ok && entry.State == StateError {
		return "启动时遇到问题，请到插件管理页重新启动"
	}
	return "暂时不可用"
}

// notAliveMessage 前置存活检测失败时的具体原因：未注册 / 未启动 / 加载中 / 心跳超时
func (m *Manager) notAliveMessage(pluginID string) string {
	entry, ok := m.registry.Get(pluginID)
	if !ok {
		return "尚未安装，请先在插件管理中安装并启用"
	}
	switch entry.State {
	case StateUnloaded:
		return "尚未启用，请先在插件管理中启用"
	case StateStopped:
		return "已停止，点「启动」即可继续使用"
	case StateLoaded:
		return "正在启动，请稍候"
	case StateError:
		return "启动时遇到问题，请到插件管理页重新启动"
	default:
		return "暂时没有响应，请稍后重试"
	}
}

// circuitBrokenResponse 返回熔断期的标准错误响应（含 code/message）。
// reason 为具体原因（为空时回落到通用文案），前端会原样展示 message。
func circuitBrokenResponse(event string, reason ...string) []byte {
	pluginID := extractPluginIDFromEvent(event)
	msg := decorateUnavailable(pluginID, event, firstReason(reason))
	data, _ := json.Marshal(map[string]interface{}{
		"code":       errors.ErrSearchPluginDown,
		"message":    msg,
		"error":      "circuit broken",
		"error_type": HookErrTypeCircuitBroken,
		"event":      event,
	})
	return data
}

// firstReason 取第一个非空原因
func firstReason(reason []string) string {
	if len(reason) > 0 {
		return reason[0]
	}
	return ""
}

// isManagementEvent 判断事件是否为管理/配置/状态类操作（应绕过前置快速检测）
// 管理类事件（配置、状态查询、模式切换等）不应被心跳检测拦截，否则会形成死锁：
// 插件心跳过期 → 用户尝试切换模式/获取配置 → 前置检测拦截 → 永远无法修复
// 只有业务类事件（搜索、聊天、索引、嵌入等重量级操作）才需要心跳保护
func isManagementEvent(event string) bool {
	// 后缀匹配（适用于 vector.* 等以插件 ID 为前缀的事件，如 vector.set_mode）
	managementSuffixes := []string{
		".health",
		".set_mode",
		".get_config",
		".set_config",
		".config_schema",
		".get_status",
		".llm_config",
		".llm_providers",
		".validate",
		".consent_get",
		".consent_set",
		".get_model_info",
		".scan_models",
		".analyze_import",
		".download_model",
		".import_model",
		".download_clip_model",
		".import_clip_model",
		".clip_model_info",
		".download_onnxruntime",
		".fix_cgo_env",
		".index_status",
		".index_params_get",
		".index_params_set",
		".index_scope_get",
		".index_scope_set",
		".hot_cold_get",
		".hot_cold_set",
		".set_power_mode",
		".set_multimodal_mode",
		".download_eg2_model",
		".import_eg2_model",
		".llm_health",
		".image_index_status",
		".backup_list",
		".backup_create",
		".backup_restore",
		".backup_delete",
		".backup_status",
		".chunk_params_info",
		".skill_list",
		".skill_import",
		".skill_import_file",
		".skill_enable",
		".skill_disable",
		".skill_delete",
		".skill_export",
		".skill_import_url",
		".skill_import_zip",
	}
	for _, s := range managementSuffixes {
		if strings.HasSuffix(event, s) {
			return true
		}
	}
	// 精确匹配（适用于 rerank.* / rag.* 等事件名即是完整标识的事件）
	managementFullEvents := map[string]bool{
		"rerank.configure":         true,
		"rerank.status":            true,
		"rag.list_kb":              true,
		"rag.create_kb":            true,
		"rag.delete_kb":            true,
		"rag.get_kb_stats":         true,
		"rag.remove_documents":     true,
		"rag.get_documents":        true,
		"rag.get_document_content": true,
		"rag.create_document":      true,
	}
	return managementFullEvents[event]
}

// isBackgroundSyncEvent 判断事件是否为文件监控驱动的后台同步任务（vector.sync / vector.sync_delete）。
// 这类事件不应计入调用侧熔断（手动停止瞬间在途任务必然失败，与前端轮询同性质），
// 但必须保留前置存活检测——不能并入 isManagementEvent，否则会走管理通道绕过检测，
// 插件已停止时 hook 仍会被执行。
func isBackgroundSyncEvent(event string) bool {
	return strings.HasSuffix(event, ".sync") || strings.HasSuffix(event, ".sync_delete")
}

// isChatEvent 判断事件是否为 Chat 类操作（应走 HTTP 直连子进程，绕过 RPC 管道）
// Chat 类事件（LLM 对话）不依赖 ONNX 推理，但 ONNX 推理会阻塞 RPC 管道，
// 因此需要通过子进程 HTTP 服务器的 /chat 端点绕开 RPC 管道
func isChatEvent(event string) bool {
	// 后缀匹配 .chat 和 .chat_stream
	return strings.HasSuffix(event, ".chat") || strings.HasSuffix(event, ".chat_stream")
}

// componentUnavailableResponse 返回组件不可用的标准错误响应（含 code/message）。
// reason 为具体原因（为空时回落到通用文案），前端会原样展示 message。
func componentUnavailableResponse(event string, reason ...string) []byte {
	pluginID := extractPluginIDFromEvent(event)
	msg := decorateUnavailable(pluginID, event, firstReason(reason))
	data, _ := json.Marshal(map[string]interface{}{
		"code":       errors.ErrSearchPluginDown,
		"message":    msg,
		"error":      "component unavailable",
		"error_type": HookErrTypeComponentUnavailable,
		"event":      event,
	})
	return data
}

// recordCallFailure 记录主程序调用插件的一次失败（调用侧独立计数）
func (m *Manager) recordCallFailure(pluginID string) {
	m.callFailureMu.Lock()
	defer m.callFailureMu.Unlock()

	m.callFailureCount[pluginID]++
	count := m.callFailureCount[pluginID]
	threshold := m.watchdogCfg.CallFailureThreshold
	if threshold <= 0 {
		threshold = 3 // 兜底默认值
	}

	m.logger.Warnf("[CircuitBreak] %s call failure recorded (%d/%d)",
		pluginID, count, threshold)

	if count >= threshold {
		// 达到阈值 → 触发熔断（需要获取 restartMu 写锁）
		m.callFailureMu.Unlock()
		m.restartMu.Lock()
		m.triggerCircuitBreakLocked(pluginID)
		m.restartMu.Unlock()
		m.callFailureMu.Lock()
		// 熔断后重置调用侧计数
		m.callFailureCount[pluginID] = 0
	}
}

// recordCallSuccess 记录主程序调用插件的一次成功，重置失败计数
func (m *Manager) recordCallSuccess(pluginID string) {
	m.callFailureMu.Lock()
	defer m.callFailureMu.Unlock()

	if prev, ok := m.callFailureCount[pluginID]; ok && prev > 0 {
		m.callFailureCount[pluginID] = 0
		m.logger.Infof("[CircuitBreak] %s call success, failure count reset (was %d)",
			pluginID, prev)
	}
}

// GetCallFailureCount 获取指定插件的调用侧连续失败次数（用于监控和调试）
func (m *Manager) GetCallFailureCount(pluginID string) int {
	m.callFailureMu.RLock()
	defer m.callFailureMu.RUnlock()
	return m.callFailureCount[pluginID]
}

// GetPluginHealthPort 获取指定插件的健康检查 HTTP 端口
// 返回 0 表示该插件不支持独立健康检查
func (m *Manager) GetPluginHealthPort(pluginID string) int {
	entry, err := m.GetPlugin(pluginID)
	if err != nil {
		return 0
	}
	if rp, ok := entry.Plugin.(*RemotePlugin); ok {
		return rp.GetHealthPort()
	}
	return 0
}

// ==================== Ping 探活（含缓存） ====================

// IsPluginReady 快速探活插件是否可用（含 10 秒缓存窗口）
// 缓存命中时直接返回 true（零延迟），避免每次调用前都发起实际探测
func (m *Manager) IsPluginReady(pluginID string) bool {
	// 1. 检查缓存：10秒内刚成功过，认为仍可用，跳过实际探测
	m.pingCacheMu.RLock()
	if lastPing, ok := m.pingCache[pluginID]; ok && time.Since(lastPing) < 10*time.Second {
		m.pingCacheMu.RUnlock()
		return true
	}
	m.pingCacheMu.RUnlock()

	// 2. 实际探测：调用 health hook（HookManager 内部已有 30s 超时保护）
	result := m.hookManager.TriggerHook(pluginID+".health", nil)

	// 3. 解析健康响应
	var healthResp map[string]interface{}
	if json.Unmarshal(result, &healthResp) == nil {
		if healthyVal, ok := healthResp["healthy"]; ok {
			if b, ok := healthyVal.(bool); ok && !b {
				return false // 明确返回不健康
			}
		} else if _, hasError := healthResp["error"]; hasError {
			return false // 有 error 字段视为不健康
		}
	}

	// 4. 探测成功（或无法判断时默认健康）→ 刷新缓存
	m.pingCacheMu.Lock()
	m.pingCache[pluginID] = time.Now()
	m.pingCacheMu.Unlock()

	return true
}

// ClearPingCache 清除指定插件的 ping 缓存（下次调用将重新探测）
func (m *Manager) ClearPingCache(pluginID string) {
	m.pingCacheMu.Lock()
	delete(m.pingCache, pluginID)
	m.pingCacheMu.Unlock()
}

// ==================== 统一熔断包装器 ====================

// ExecuteWithCircuitBreak 统一的熔断包装器
// 所有服务层调用插件时应走此入口，自动完成：冷却期检查 → 状态检查 → 执行 → 失败计数/成功重置
// 返回值为 (result, error)，error 为 errors.ErrCircuitBroken 或 errors.ErrComponentUnavailable 或 fn 本身的错误
func (m *Manager) ExecuteWithCircuitBreak(componentID string, fn func() ([]byte, error)) ([]byte, error) {
	// 1. 冷却期硬拦截
	if m.isInCooldown(componentID) {
		return nil, errors.ErrCircuitBroken
	}

	// 2. 状态检查
	if entry, ok := m.registry.Get(componentID); ok && entry.State == StateError {
		return nil, errors.ErrComponentUnavailable
	}

	// 3. 执行调用
	result, err := fn()
	if err != nil {
		m.recordCallFailure(componentID)
		return nil, err
	}

	// 4. 成功 → 重置失败计数
	m.recordCallSuccess(componentID)
	return result, nil
}
