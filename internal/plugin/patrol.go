package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// WatchdogConfig 看门狗与熔断全局默认配置
type WatchdogConfig struct {
	Interval             time.Duration // 健康检查间隔（默认 60s）
	MaxHealthFailures    int           // 触发重启的健康检查失败次数（默认 3）
	MaxRestartAttempts   int           // 最大重启尝试次数，超过则熔断（默认 2）
	CooldownDuration     time.Duration // 熔断冷却时间（默认 5min）
	RestartDelay         time.Duration // Stop 与 Start 之间的等待时间（默认 2s）
	CallFailureThreshold int           // 主程序调用侧连续失败触发熔断的阈值（默认 3）

	// 插件级配置覆盖（可选，为空的插件使用全局默认值）
	PluginOverrides map[string]PluginWatchdogConfig // pluginID → 插件专属配置
}

// PluginWatchdogConfig 单个插件的熔断配置（可覆盖全局默认值）
// 使用指针类型：nil 表示继承全局默认值
type PluginWatchdogConfig struct {
	MaxRestartAttempts *int           // nil = 继承全局
	CooldownDuration   *time.Duration // nil = 继承全局
	MaxHealthFailures  *int           // nil = 继承全局，健康检查失败触发重启的次数
}

// DefaultWatchdogConfig 返回默认的全局看门狗配置
func DefaultWatchdogConfig() WatchdogConfig {
	return WatchdogConfig{
		Interval:             60 * time.Second,
		MaxHealthFailures:    3,
		MaxRestartAttempts:   2,
		CooldownDuration:     5 * time.Minute,
		RestartDelay:         2 * time.Second,
		CallFailureThreshold: 3,
		PluginOverrides:      make(map[string]PluginWatchdogConfig),
	}
}

// getPluginConfig 合并全局默认 + 插件级覆盖，返回该插件的有效配置
func (cfg WatchdogConfig) getPluginConfig(pluginID string) (maxRestarts int, cooldown time.Duration, maxHealthFailures int) {
	maxRestarts = cfg.MaxRestartAttempts
	cooldown = cfg.CooldownDuration
	maxHealthFailures = cfg.MaxHealthFailures

	if override, ok := cfg.PluginOverrides[pluginID]; ok {
		if override.MaxRestartAttempts != nil {
			maxRestarts = *override.MaxRestartAttempts
		}
		if override.CooldownDuration != nil {
			cooldown = *override.CooldownDuration
		}
		if override.MaxHealthFailures != nil {
			maxHealthFailures = *override.MaxHealthFailures
		}
	}
	return
}

// ==================== 统一巡检协程（合并 QuickCheck + Watchdog） ====================

// StartWatchdog 启动统一巡检协程（合并 QuickCheck + Watchdog）
// 单一定时循环，按插件状态分支执行：
//   - StateLoaded:  readiness probe（进程存活 + HTTP 端口就绪）→ 升级 Running / 超时清理
//   - StateRunning: liveness probe（HTTP 优先 → RPC 回退）→ 失败则重启/熔断
//   - StateError/Unloaded: 跳过
func (m *Manager) StartWatchdog() {
	ctx, cancel := context.WithCancel(context.Background())
	m.patrolCancel = cancel

	m.patrolWg.Add(1)
	go func() {
		defer m.patrolWg.Done()
		ticker := time.NewTicker(patrolInterval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				m.runPatrolCycle()
			}
		}
	}()

	m.logger.Debugf("[Patrol] Unified plugin patrol started (readiness + liveness probes, interval=%v)", patrolInterval)
}

// runPatrolCycle 执行一次完整巡检周期
func (m *Manager) runPatrolCycle() {
	entries := m.registry.ListAll()
	for _, entry := range entries {
		pluginID := entry.Plugin.ID()

		// 应用型插件（拾趣套件）跳过巡检：窗口关闭即进程退出属正常行为，
		// 不能被巡检当作故障触发重启/熔断；其启停完全由抽屉/用户控制
		if isAppPluginEntry(entry) {
			continue
		}

		// 🔒 用户手动停止静默（最高优先级）：标记位或 StateStopped 任一命中
		// 都直接跳过所有探针与自愈，绝不自动重试/重连/拉起（Manual Stop ≠ Crashed）。
		// 仅用户再次点击「启动」（StartPluginByUser）清除标记后才恢复巡检。
		if m.IsUserManualStopped(pluginID) || entry.State == StateStopped {
			continue
		}

		// 熔断冷却期内跳过所有巡检
		if m.isInCooldown(pluginID) {
			continue
		}

		switch entry.State {
		case StateLoaded:
			m.runReadinessProbe(pluginID, entry)
		case StateRunning:
			m.runLivenessProbe(pluginID, entry)
		case StateError:
			// P1-9：不再跳过 Error 态——做重试窗口评估，尝试自愈重启。
			// 熔断冷却期由上方 isInCooldown 拦截；冷却已过后在此重新给插件一次机会。
			m.runErrorRecovery(pluginID)
		}
	}
}

// runErrorRecovery 对 StateError 插件做重试窗口评估（P1-9）
//   - 熔断冷却期内：由 runPatrolCycle 顶部 isInCooldown 拦截，不进入此处；
//   - 熔断冷却已过（CB 存在但 IsBroken=false）：重置重启计数，给插件一次全新机会；
//   - 普通 Error（进程崩溃/重启失败累计中）：直接再触发一次重启尝试，由 handlePluginFailure
//     内部累计 restartCount，达到阈值自动熔断（指数退避）。
//
// 重启尝试异步执行（tryHandlePluginFailure），不阻塞巡检协程（P2-2）。
func (m *Manager) runErrorRecovery(pluginID string) {
	m.restartMu.RLock()
	cb, hasCB := m.circuitBreaker[pluginID]
	m.restartMu.RUnlock()

	if hasCB && !cb.IsBroken {
		// 上一轮熔断冷却已耗尽：清零旧计数，允许新一轮重启尝试
		m.logger.Debugf("[Patrol/Recovery] %s cooldown expired, resetting restart count for fresh attempt", pluginID)
		m.resetRestartCount(pluginID)
	}

	m.logger.Warnf("[Patrol/Recovery] 插件 %s 运行异常，正在尝试自动恢复", pluginID)
	go m.tryHandlePluginFailure(pluginID)
}

// ==================== Readiness Probe（就绪探针） ====================

// runReadinessProbe 对 StateLoaded 插件执行就绪探测
// 双重条件：进程存活 + HTTP 健康端口就绪，满足则升级为 StateRunning。
// 注意：超时后**不终止探测**——长任务插件（如向量索引构建）可能耗时很久才就绪，
// 只要进程存活就继续复查，/ready 一旦变 200 立即升级 Running，避免永远卡在 loaded。
// 连续 maxReadinessFailures 次失败（进程已死）→ 标记异常
// 超过 loadedTimeout 且进程已死 → 判定为僵尸，自动卸载清理
func (m *Manager) runReadinessProbe(pluginID string, entry *PluginEntry) {
	// 记录首次进入 StateLoaded 的时间
	m.patrolMu.Lock()
	if _, exists := m.loadedSince[pluginID]; !exists {
		m.loadedSince[pluginID] = time.Now()
	}
	loadedAt := m.loadedSince[pluginID]
	m.patrolMu.Unlock()

	// 进程存活是判定「真僵尸」的前提：安装后默认不启动的插件停留在 loaded 状态，
	// 其子进程已随 LoadPlugin(Init) 启动（process=true），仅 HTTP 健康通道未就绪，
	// 这属于「等待用户手动启动」，不能被当作启动失败的僵尸清理（保留人工干预入口）。
	processAlive := m.checkProcessAlive(entry)

	loadedFor := time.Since(loadedAt)
	elapsed := loadedFor.Round(time.Second)
	timedOut := loadedFor > loadedTimeout

	// 超时且进程已死 → 真僵尸，自动卸载清理
	if timedOut && !processAlive {
		m.logger.Errorf("[Patrol/Readiness] %s: loaded timeout (%v) with dead process, auto-unloading zombie plugin",
			pluginID, loadedTimeout)
		m.patrolMu.Lock()
		delete(m.loadedSince, pluginID)
		delete(m.readinessFailCount, pluginID)
		delete(m.readinessWarnLast, pluginID)
		m.patrolMu.Unlock()
		m.registry.SetStateWithReason(pluginID, StateError, "startup timeout after "+loadedTimeout.String())
		// 异步卸载僵尸插件
		go func() {
			if err := m.UnloadPlugin(pluginID); err != nil {
				m.logger.Errorf("[Patrol/Readiness] %s: unload failed: %v", pluginID, err)
			}
		}()
		return
	}

	// 执行就绪探测：进程存活 + HTTP /live 端口 + /ready 就绪状态
	// 三重条件确保：进程在运行、HTTP 已监听、初始化已完成
	// 超时后依然执行本探测，就绪即升级（见函数头注释）
	ready, readyReason := m.checkHTTPReadyWithReason(entry)
	if processAlive && m.isHTTPPortReady(entry) && ready {
		// 就绪成功 → 升级为 Running
		m.patrolMu.Lock()
		delete(m.loadedSince, pluginID)
		delete(m.readinessFailCount, pluginID)
		delete(m.readinessWarnLast, pluginID)
		m.patrolHealth[pluginID] = true
		m.patrolBusy[pluginID] = false
		m.patrolMu.Unlock()

		m.registry.SetState(pluginID, StateRunning)
		m.updateHeartbeat(pluginID)
		m.logger.Infof("[Patrol/Readiness] 插件 %s 已就绪", pluginID)
		return
	}

	// 模型下载中（CLIP/EG2/BGE 数百 MB）：放宽就绪阈值，进程存活即保留，
	// 不再按普通启动超时误报"需手动启动"。
	if processAlive && readyReason == readinessReasonDownloading {
		m.patrolMu.Lock()
		m.patrolHealth[pluginID] = false
		m.patrolMu.Unlock()
		m.logger.Debugf("[Patrol/Readiness] %s: model downloading, readiness timeout extended (loaded %v, kept running)",
			pluginID, elapsed)
		return
	}

	if !processAlive {
		// 进程已死（未超时）：累计失败计数，达到阈值标记错误（真僵尸）
		liveOK := m.isHTTPPortReady(entry)
		readyOK := m.checkHTTPReady(entry)

		m.patrolMu.Lock()
		m.readinessFailCount[pluginID]++
		failCount := m.readinessFailCount[pluginID]
		m.patrolHealth[pluginID] = false
		m.patrolMu.Unlock()

		m.logger.Warnf("[Patrol/Readiness] %s: process dead (%d/%d), loaded for %v | process=%v live=%v ready=%v",
			pluginID, failCount, maxReadinessFailures, elapsed, processAlive, liveOK, readyOK)

		if failCount >= maxReadinessFailures {
			m.logger.Errorf("[Patrol/Readiness] %s: %d consecutive failures with dead process — marking error",
				pluginID, failCount)
			m.patrolMu.Lock()
			delete(m.loadedSince, pluginID)
			delete(m.readinessFailCount, pluginID)
			m.patrolMu.Unlock()
			m.registry.SetStateWithReason(pluginID, StateError,
				fmt.Sprintf("readiness probe failed %d times", failCount))
		}
		return
	}

	// 进程存活但 HTTP 未就绪：等待用户手动启动或启动完成，不累计失败、不惩罚
	m.patrolMu.Lock()
	m.patrolHealth[pluginID] = false
	m.patrolMu.Unlock()

	if timedOut {
		// 已超时但进程存活：保留插件（可能正在跑长任务，如向量索引构建），绝不自动卸载；
		// 提示按插件节流，避免每 60s 刷屏（实测累计 1108 条）
		m.warnReadinessAwaitingManualStart(pluginID, elapsed)
		return
	}
	m.logger.Debugf("[Patrol/Readiness] %s: process alive, HTTP not ready yet, loaded for %v — waiting (no failure escalation)",
		pluginID, elapsed)
}

// warnReadinessAwaitingManualStart 节流输出「等待用户手动启动」提示（同插件一条/readinessWarnInterval）。
// 场景：插件加载后长期停留在 loaded（长任务仍在构建，如向量索引），巡检每 60s 触发一次，
// 若不节流会逐小时刷屏（实测累计 1108 条），节流后保留告警语义但不淹没其余日志。
func (m *Manager) warnReadinessAwaitingManualStart(pluginID string, elapsed time.Duration) {
	m.patrolMu.Lock()
	if m.readinessWarnLast == nil {
		m.readinessWarnLast = make(map[string]time.Time)
	}
	if last, ok := m.readinessWarnLast[pluginID]; ok && time.Since(last) < readinessWarnInterval {
		m.patrolMu.Unlock()
		return
	}
	m.readinessWarnLast[pluginID] = time.Now()
	m.patrolMu.Unlock()

	m.logger.Warnf("[Patrol/Readiness] %s: loaded %v, process alive but not ready — awaiting manual start (kept, not auto-unloaded, throttled)",
		pluginID, elapsed)
}

// checkProcessAlive 检查插件进程是否存活（仅 RemotePlugin 有效）
// 通过 RPC 连通性 + cmd.ProcessState 双重判断
// 注意：用户手动停止的插件（running=false）进程消失是预期行为，
// 返回 true（视为"进程按预期不在运行"），避免 Patrol 误判为僵尸自动卸载，
// 保留用户手动停止后再启动的人工干预入口（人工操作优先级高于自动调度）。
func (m *Manager) checkProcessAlive(entry *PluginEntry) bool {
	rp, ok := entry.Plugin.(*RemotePlugin)
	if !ok {
		// 非远程插件，信任注册表状态
		return true
	}
	if !rp.IsRunningFlag() {
		return true
	}
	return rp.isRunning()
}

// isHTTPPortReady 检查插件的 HTTP 健康端口是否就绪（存活探针 /live）
// 通过 GET /live 端点判断，2s 超时
// 语义：进程存活 + HTTP 端口已监听 → 就绪探测的前提条件
func (m *Manager) isHTTPPortReady(entry *PluginEntry) bool {
	return m.checkHTTPEndpoint(entry.Plugin, "/live", 200)
}

// checkHTTPReady 检查插件是否完成初始化（就绪探针 /ready）
// 通过 GET /ready 端点判断，2s 超时，期望返回 200
// 语义：插件所有初始化完成，可对外提供服务
func (m *Manager) checkHTTPReady(entry *PluginEntry) bool {
	ready, _ := m.checkHTTPReadyWithReason(entry)
	return ready
}

// readinessReasonDownloading 插件 /ready 上报的"正在下载模型"原因
const readinessReasonDownloading = "downloading_model"

// checkHTTPReadyWithReason 探测 /ready 并解析未就绪原因（downloading_model / indexing / initializing）。
// 下载大模型时 Patrol 据此放宽超时，避免误报"需手动启动"。
func (m *Manager) checkHTTPReadyWithReason(entry *PluginEntry) (bool, string) {
	rp, ok := entry.Plugin.(*RemotePlugin)
	if !ok {
		return false, ""
	}
	port := rp.GetHealthPort()
	if port <= 0 {
		return false, ""
	}
	resp, err := m.httpClient.Get(fmt.Sprintf("http://127.0.0.1:%d/ready", port))
	if err != nil {
		return false, ""
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return true, ""
	}
	var body struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&body)
	return false, body.Reason
}

// checkHTTPEndpoint 通用 HTTP 端点检查
// 对指定路径发送 GET 请求，验证返回状态码是否匹配 expectedStatus
func (m *Manager) checkHTTPEndpoint(plugin Plugin, path string, expectedStatus int) bool {
	rp, ok := plugin.(*RemotePlugin)
	if !ok {
		return false
	}
	port := rp.GetHealthPort()
	if port <= 0 {
		return false
	}
	resp, err := m.httpClient.Get(fmt.Sprintf("http://127.0.0.1:%d%s", port, path))
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == expectedStatus
}

// ==================== Liveness Probe（存活探针） ====================

// runLivenessProbe 对 StateRunning 插件执行存活 + 业务健康巡检
// 优先 HTTP 直连健康检查，回退到 RPC 管道
// 连续失败超过阈值 → 触发重启/熔断
func (m *Manager) runLivenessProbe(pluginID string, entry *PluginEntry) {
	_, _, maxHealthFailures := m.watchdogCfg.getPluginConfig(pluginID)

	// ======== 优先 HTTP 健康检查 ========
	httpHealthy, httpBusy, httpHandled := m.tryHTTPHealthCheck(entry.Plugin)

	if httpHandled {
		if httpHealthy {
			// HTTP 健康通过 → 重置计数器
			m.resetLivenessFailCount(pluginID)
			m.updateHeartbeat(pluginID)
			m.setPatrolHealth(pluginID, true)
			m.setPatrolBusy(pluginID, httpBusy)
			if httpBusy {
				m.logger.Debugf("[Patrol/Liveness] %s: healthy (busy), skipping hook check", pluginID)
			}
			return
		}
		// HTTP 报告不健康 → 视为失败
		m.incrementLivenessFail(pluginID, maxHealthFailures, "HTTP unhealthy")
		return
	}

	// HTTP 健康检查不支持（handled=false）：检查该插件是否注册了 health hook。
	// 若未注册，说明插件不支持健康检查（如 holomedia），不应判为不健康触发重启循环。
	// 进程存活即视为健康，仅更新心跳。
	if !m.HasHooks(pluginID + ".health") {
		m.resetLivenessFailCount(pluginID)
		m.updateHeartbeat(pluginID)
		m.setPatrolHealth(pluginID, true)
		m.logger.Debugf("[Patrol/Liveness] %s: no HTTP /health and no health hook registered, assuming healthy", pluginID)
		return
	}

	// ======== 回退：RPC 管道健康检查 ========
	result := m.TriggerHook(pluginID+".health", nil)

	var healthResp map[string]interface{}
	if json.Unmarshal(result, &healthResp) != nil {
		m.incrementLivenessFail(pluginID, maxHealthFailures, "RPC parse failed")
		return
	}

	isHealthy := true
	if healthyVal, ok := healthResp["healthy"]; ok {
		if b, ok := healthyVal.(bool); ok {
			isHealthy = b
		}
	} else if _, hasError := healthResp["error"]; hasError {
		isHealthy = false
	}

	if !isHealthy {
		reason, _ := healthResp["reason"].(string)
		m.incrementLivenessFail(pluginID, maxHealthFailures, reason)
		return
	}

	// 健康通过 → 重置所有计数器
	m.resetLivenessFailCount(pluginID)
	m.resetRestartCount(pluginID)
	m.updateHeartbeat(pluginID)
	m.setPatrolHealth(pluginID, true)
}

// incrementLivenessFail 增加存活探测失败计数，达到阈值时触发故障处理
func (m *Manager) incrementLivenessFail(pluginID string, maxFailures int, reason string) {
	m.patrolMu.Lock()
	m.livenessFailCount[pluginID]++
	count := m.livenessFailCount[pluginID]
	m.patrolHealth[pluginID] = false
	m.patrolMu.Unlock()

	m.logger.Warnf("[Patrol/Liveness] %s: health failed (%d/%d): %s",
		pluginID, count, maxFailures, reason)

	if count >= maxFailures {
		// P2-2：重启/熔断流程异步执行（含 5s 排空 + 重启延迟），避免阻塞巡检协程
		go m.tryHandlePluginFailure(pluginID)
		m.patrolMu.Lock()
		m.livenessFailCount[pluginID] = 0 // 重置计数
		m.patrolMu.Unlock()
	}
}

// resetLivenessFailCount 重置存活探测失败计数
func (m *Manager) resetLivenessFailCount(pluginID string) {
	m.patrolMu.Lock()
	defer m.patrolMu.Unlock()
	if m.livenessFailCount[pluginID] > 0 {
		m.logger.Infof("[Patrol/Liveness] 插件 %s 健康状态已恢复（此前失败 %d 次）",
			pluginID, m.livenessFailCount[pluginID])
	}
	m.livenessFailCount[pluginID] = 0
}

// setPatrolHealth 设置巡检健康缓存
func (m *Manager) setPatrolHealth(pluginID string, healthy bool) {
	m.patrolMu.Lock()
	m.patrolHealth[pluginID] = healthy
	m.patrolMu.Unlock()
}

// setPatrolBusy 设置巡检 busy 状态缓存（供 IsPluginBusy 快速读取，避免搜索路径每次发 HTTP）
func (m *Manager) setPatrolBusy(pluginID string, busy bool) {
	m.patrolMu.Lock()
	m.patrolBusy[pluginID] = busy
	m.patrolMu.Unlock()
}

// getPatrolBusy 读取巡检 busy 缓存；ok=false 表示尚无缓存（巡检尚未覆盖该插件）
func (m *Manager) getPatrolBusy(pluginID string) (busy bool, ok bool) {
	m.patrolMu.RLock()
	busy, ok = m.patrolBusy[pluginID]
	m.patrolMu.RUnlock()
	return
}

// tryHTTPHealthCheck 尝试通过独立 HTTP 通道进行健康检查（方案二）
// 返回 (healthy, busy, handled)
//   - handled=false 表示该插件不支持 HTTP 健康检查，需回退到 RPC
func (m *Manager) tryHTTPHealthCheck(plugin Plugin) (healthy bool, busy bool, handled bool) {
	rp, ok := plugin.(*RemotePlugin)
	if !ok {
		return false, false, false
	}

	port := rp.GetHealthPort()
	if port <= 0 {
		return false, false, false
	}

	resp, err := m.httpClient.Get(fmt.Sprintf("http://127.0.0.1:%d/health", port))
	if err != nil {
		m.logger.Debugf("[Patrol] HTTP health check failed for %s (port %d): %v", plugin.ID(), port, err)
		rp.ResetHealthPortCache() // HTTP 失败时重置缓存，下次重新走 RPC 获取
		return false, false, false
	}
	defer resp.Body.Close()

	var result struct {
		Healthy bool `json:"healthy"`
		Busy    bool `json:"busy"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		m.logger.Debugf("[Patrol] HTTP health check JSON parse failed for %s: %v", plugin.ID(), err)
		rp.ResetHealthPortCache() // JSON 解析失败时重置缓存
		return false, false, false
	}

	m.logger.Debugf("[Patrol] %s HTTP health check: port=%d healthy=%v busy=%v", plugin.ID(), port, result.Healthy, result.Busy)
	return result.Healthy, result.Busy, true
}

// IsPluginBusy 检查插件是否繁忙（如正在进行向量索引）
// 优先读巡检 busy 缓存（巡检协程周期性 HTTP 探测已写入），避免搜索路径每次调用都发 HTTP；
// 缓存不存在时才回退到实时 HTTP 检测。不阻塞 RPC 管道。
// 用于 AI chat、搜索等操作前的预检，避免在插件繁忙时发起 RPC 调用导致 30s 超时
func (m *Manager) IsPluginBusy(pluginID string) bool {
	entry, err := m.GetPlugin(pluginID)
	if err != nil {
		return false
	}
	// 巡检缓存优先：O(1) 读取，零网络开销（搜索主路径热调用）
	if busy, ok := m.getPatrolBusy(pluginID); ok {
		return busy
	}
	_, busy, handled := m.tryHTTPHealthCheck(entry.Plugin)
	if !handled {
		return false // 不支持 HTTP 健康检查，假设不忙
	}
	return busy
}

// StopWatchdog 停止统一巡检协程
func (m *Manager) StopWatchdog() {
	if m.patrolCancel != nil {
		m.patrolCancel()
		m.patrolWg.Wait()
		m.patrolCancel = nil
		m.logger.Info("[Patrol] Unified plugin patrol stopped")
	}
}
