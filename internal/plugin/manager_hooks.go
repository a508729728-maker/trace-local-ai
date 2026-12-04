package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ——— 钩子事件路由策略表 ———

// hookRouteKind 钩子事件的目标通道类别
type hookRouteKind int

const (
	// routeRPC 默认通道：未命中任何特殊通道，走 RPC 管道（hookManager.TriggerHook）
	routeRPC hookRouteKind = iota
	// routeChat 聊天通道：HTTP 直连子进程 /chat（130s 长超时），失败降级 RPC
	routeChat
)

// hookRouteRule 路由规则：事件匹配器 + 目标通道
type hookRouteRule struct {
	kind  hookRouteKind
	match func(event string) bool
}

// routeTable 钩子事件路由策略表（表序即尝试顺序，命中一条即计入 routed）。
// 将 TriggerHook 原先的 if 分支决策收敛为声明式路由表：
// 新增特殊通道（如流式专用通道）时，只需追加一行规则并在 TriggerHook 的
// switch 中补一个 case，无需改动路由判定逻辑。
var routeTable = []hookRouteRule{
	{kind: routeChat, match: isChatEvent}, // .chat / .chat_stream 直连子进程 HTTP
}

// matchRoutes 查表返回事件命中的所有通道路由（按表序）。
// 返回 nil 表示走默认 RPC 管道。
func matchRoutes(event string) []hookRouteKind {
	var kinds []hookRouteKind
	for _, rule := range routeTable {
		if rule.match(event) {
			kinds = append(kinds, rule.kind)
		}
	}
	return kinds
}

// TriggerHook 触发钩子（统一 RPC 入口，含前置快速检测 + 路由策略表 + 主程序主动熔断检查）
// 路由策略表（routeTable）决定事件走哪条通道：
//
//	Chat 事件 → HTTP 直连子进程 /chat 端点（绕开 RPC 管道，130s 长超时），失败降级 RPC
//
// 未命中任何特殊通道的业务事件 → 前置快速检测（进程存活 + 心跳）后走 RPC 管道
// 前置检测（检测A）：进程存活 + 心跳 1s 阈值，纯内存判断，微秒级，不发起任何 RPC
// 熔断检查（检测B）：冷却期拦截 + 状态错误拦截
// 成功后自动更新心跳时间戳，供下次前置检测使用
func (m *Manager) TriggerHook(event string, params []byte) []byte {
	return m.TriggerHookContext(context.Background(), event, params)
}

// TriggerHookContext 同 TriggerHook，但把调用方 ctx 透传到底层 hook/RPC：
// 上游取消（如语义检索 2s 预算耗尽）时会向插件发送 cancel 通知并提前返回，
// 让 ONNX 推理在可中断边界退出，避免主进程已放弃结果、插件仍在白烧算力。
func (m *Manager) TriggerHookContext(ctx context.Context, event string, params []byte) []byte {
	if ctx == nil {
		ctx = context.Background()
	}
	pluginID := extractPluginIDFromEvent(event)
	// 事件名前缀可能与插件 ID 不一致（如 rag.chat → vector），
	// 当从事件名提取的 pluginID 在注册表中找不到时，通过 hookManager 查找实际注册插件
	if pluginID != "" {
		if _, ok := m.registry.Get(pluginID); !ok {
			if realID := m.hookManager.GetPluginIDForEvent(event); realID != "" {
				pluginID = realID
			}
		}
	}
	if pluginID != "" {
		// 停止态多模态配置接管（假保存修复，见 manager_multimodal_stopped.go）：
		// set_multimodal_mode 是管理类事件（下方绕过 QuickCheck），插件停止时 RPC 不可达，
		// hook 层错误包装为 {"error":...}（无 code 字段），前端 resolveHookError 误判成功 →
		// UI"已保存"但配置未写。state=loaded 且进程已死时由主程序直接写配置并持久化
		// plugin.json；state=loaded 但进程存活（导入后未启动等）时放行给插件 handler 双写，
		// 避免主机写盘/插件内存不一致的配置脑裂（开关弹回）；
		// 运行态走插件自身守卫（10115/10114/recreate），StateError 已被上方熔断拦截。
		// 前置于自愈网关：主程序直写配置不需要进程活着，若先走自愈会把
		// 「停止后改配置」放大成「重启整个插件」。
		if entry, ok := m.registry.Get(pluginID); ok && m.shouldTakeoverMultimodalStopped(event, entry) {
			return m.takeoverMultimodalStopped(pluginID, params)
		}

		// 管理/只读事件（状态查询、配置读写、模型下载/导入等）：
		// 不触发故障自愈，也不被熔断冷却/error 状态拦截——只要子进程仍在（RPC 可达）
		// 就直接放行。否则「模型未下载 → 启动失败 → 状态 error → 配置页被拦截 →
		// 永远无法下载模型」会形成死锁；同时只读轮询也不该把未启动的插件反复拉起。
		managementEvent := isManagementEvent(event)
		if managementEvent && !m.canServeManagementHook(pluginID) {
			// 管理事件永不启动：进程不可达时直接返回未运行（10101），
			// 不得回落自愈 / 冷却 / 状态拦截，否则只读调用会把插件拉起。
			m.logCircuitReject(pluginID, "management hook unreachable", event)
			return componentUnavailableResponse(event, m.notAliveMessage(pluginID))
		}

		if !managementEvent {
			// 故障自愈网关（HookRecovery）：仅对「已启用且在 error / 心跳过期」的插件
			// 后台有界重启（loaded 不再自动拉起）；就绪后本次调用继续正常流程，
			// 未就绪则返回「恢复中/恢复失败」文案。
			// 成功后冷却已由 StartLoadedPlugin→ResetCircuit 解除、状态已转 running，
			// 下方冷却/状态错误拦截自然放行（见 manager_hook_recovery.go）。
			if attempted, recovered := m.autoRecoverBeforeHook(ctx, pluginID, event); attempted && !recovered {
				m.logCircuitReject(pluginID, "auto-recovery not ready", event)
				return componentUnavailableResponse(event, m.hookRecoveryPendingMessage(pluginID))
			}

			// 冷却期硬拦截（附带真实原因：熔断冷却中 + 剩余恢复时间）
			// 自愈网关已在冷却期跳过恢复（熔断退避优先），到达此处的即真实冷却拦截。
			if m.isInCooldown(pluginID) {
				m.logCircuitReject(pluginID, "in cooldown period", event)
				return circuitBrokenResponse(event, m.cooldownMessage(pluginID))
			}
			// 状态错误拦截（自愈失败/冷却期内的兜底出口；正常路径已被自愈网关接管）
			if entry, ok := m.registry.Get(pluginID); ok && entry.State == StateError {
				m.logCircuitReject(pluginID, "plugin state=error", event)
				return componentUnavailableResponse(event, m.stateErrorMessage(pluginID))
			}
		}

		// 路由策略表：按表序尝试特殊通道，命中即尝试，全部失败落到默认 RPC 管道
		routed := false
		for _, kind := range matchRoutes(event) {
			switch kind {
			case routeChat:
				// Chat 事件：优先尝试 HTTP 直连子进程 /chat 端点（绕过 RPC 管道）
				// ONNX 推理占满 CPU 时 RPC 管道响应缓慢，但子进程 HTTP 服务器在独立 goroutine 中运行，
				// 硅基流动 API 调用不依赖 ONNX，因此可以正常响应
				if resp, callErr := m.callPluginHTTPChat(ctx, pluginID, params); callErr == nil {
					m.updateHeartbeat(pluginID)
					m.recordCallSuccess(pluginID) // P1-10：Chat 通道成功同样重置调用侧失败计数
					return resp
				} else {
					m.logger.Warnf("[HttpChat] Call failed for %s, falling back to RPC: %v", event, callErr)
				}
				// 降级到 RPC 管道
				routed = true
			}
		}

		// 前置快速检测：进程存活 + 心跳（仅未走特殊通道的业务事件需要）。
		// 管理/状态类事件必须绕过：插件"半坏"（心跳过期）时仍需能查询状态、
		// 切换模式以自愈，否则形成"死锁"（心跳过期 → 无法查询 → 无法恢复）。
		if !routed && !managementEvent {
			if !m.isPluginQuickAlive(pluginID) {
				// 启动窗口宽限：插件正在 Start（加载大模型，状态仍为 loaded）时，
				// 不直接拒绝，最多等待 quickCheckStartupWait 让其转入 running。
				if m.waitPluginStartup(ctx, pluginID, quickCheckStartupWait) {
					// 已就绪，继续走正常 RPC 调用
				} else {
					m.warnQuickCheckReject(pluginID, event)
					return componentUnavailableResponse(event, m.notAliveMessage(pluginID))
				}
			}
		}
	}

	result := m.hookManager.TriggerHookContext(ctx, event, params)

	// P1-10：调用侧熔断计数接线——按最终调用结果累计失败/成功，
	// 让"能应答心跳但业务调用持续失败"的半坏插件可被调用侧熔断。
	// 前置拒绝（冷却期/状态错误/QuickCheck 拦截）在上方提前返回，不计数，
	// 避免与巡检/看门狗的失败计数形成双重惩罚。
	if pluginID != "" {
		if isManagementEvent(event) && !isCallSideFailure(result) {
			// 管理类事件（状态查询 / 配置读写 / 模型下载导入）成功 = 配置可能已修复，
			// 立即解除机器来源临时抑制，使下一次机器恢复可以重新尝试启动（规范 §7.3）。
			m.clearAllMachineSuppress()
		}
		if isCallSideFailure(result) {
			// 管理/状态类事件（get_status/llm_health 等前端 3s 轮询）失败不计入调用侧熔断：
			// 它们是「插件半坏时仍可查询修复」的通道，且手动停止插件的瞬间在途轮询必然失败，
			// 计数会导致「手动停止动作本身触发熔断」，冷却期内插件被重新拉起也调不动
			// （2026-10-21 事故：停止瞬间 get_status/llm_health/sync 三连击熔断 5 分钟）。
			// 业务故障仍由业务事件计数与巡检/崩溃自愈熔断兜底。
			if !isManagementEvent(event) && !isBackgroundSyncEvent(event) {
				m.recordCallFailure(pluginID)
			}
		} else {
			m.recordCallSuccess(pluginID)
		}
		// 成功后更新心跳（排除超时响应）：结构化 error_type 优先，文本子串兜底
		if !isHookTimeoutResult(result) {
			m.updateHeartbeat(pluginID)
		}
	}

	return result
}

// isCallSideFailure 判定 hook 调用结果是否为"调用侧失败"（传输级/进程级故障）。
// 只统计真实调用故障：
//   - panic（error_type=panic 或 "panic: ..." 前缀）：插件 handler 崩溃
//   - plugin_not_running / plugin_not_initialized（error_type 或同文本前缀）：RPC 通道已断
//
// 不统计（避免瞬态/状态噪音污染调用侧熔断计数）：
//   - "hook execution timeout (35s)"：慢请求（索引维护/写入排队）不等于进程故障。
//     历史行为把它计入熔断，3 次即停插件、2 次重启失败再熔断 5 分钟，
//     把"搜索变慢"放大成"AI 问答完全不可用"（日志实证 17:32~17:39）。
//     慢查询由调用方超时降级 + logTimeoutRateLimited 限流告警处理。
//   - "rate limited"：限流是瞬态保护
//   - "hook not found"：插件尚未注册 handler，属状态问题（巡检负责）
//   - 业务错误（插件 RPC 往返成功、data 内含 error 字段）：由调用方按业务语义
//     自行处理（如语义搜索 SemanticSearcher.RecordFailure）
//
// MAINT-002：优先读结构化 error_type 字段；错误文本前缀匹配保留作兜底
// （兼容未携带 error_type 的历史响应形态），两个集合严格等价。
func isCallSideFailure(result []byte) bool {
	if len(result) == 0 {
		return false
	}
	var resp struct {
		ErrorType string `json:"error_type"`
		Error     string `json:"error"`
	}
	if err := json.Unmarshal(result, &resp); err != nil || resp.Error == "" {
		return false // 无 error 字段 = 调用成功
	}
	switch resp.ErrorType {
	case HookErrTypePanic, HookErrTypeNotRunning, HookErrTypeNotInitialized:
		return true
	}
	e := resp.Error
	switch {
	case strings.HasPrefix(e, "panic:"):
		return true
	case strings.HasPrefix(e, "plugin not running"), strings.HasPrefix(e, "plugin not initialized"):
		return true
	}
	return false
}

// isHookTimeoutResult 判定 hook 响应是否为看门狗超时结果（供心跳更新排除使用）。
// 结构化 error_type 优先；"hook execution timeout" 全文子串兜底与旧实现等价
// （旧实现即 strings.Contains 扫描整条 JSON 字符串）。
func isHookTimeoutResult(result []byte) bool {
	if len(result) == 0 {
		return false
	}
	var resp struct {
		ErrorType string `json:"error_type"`
	}
	if err := json.Unmarshal(result, &resp); err == nil && resp.ErrorType == HookErrTypeTimeout {
		return true
	}
	return strings.Contains(string(result), "hook execution timeout")
}

// updateHeartbeat 更新插件心跳时间戳（RPC 成功应答后调用）
func (m *Manager) updateHeartbeat(pluginID string) {
	m.heartbeatMu.Lock()
	m.lastHeartbeat[pluginID] = time.Now()
	m.heartbeatMu.Unlock()
}

// quickCheckWarnInterval QuickCheck 拒绝告警的节流间隔（同插件一条/30s）
const quickCheckWarnInterval = 30 * time.Second

// warnQuickCheckReject 节流记录 QuickCheck 拒绝告警（按插件 ID 去重）。
// 场景：插件死亡/心跳过期期间业务侧每秒重试，逐条告警会刷屏数小时
// （实测 5 分钟约 300 条），节流后保留告警语义但不淹没其余日志。
func (m *Manager) warnQuickCheckReject(pluginID, event string) {
	m.quickCheckWarnMu.Lock()
	defer m.quickCheckWarnMu.Unlock()
	if m.quickCheckLastWarn == nil {
		m.quickCheckLastWarn = make(map[string]time.Time)
	}
	if last, ok := m.quickCheckLastWarn[pluginID]; ok && time.Since(last) < quickCheckWarnInterval {
		return
	}
	m.quickCheckLastWarn[pluginID] = time.Now()
	m.logger.Warnf("[QuickCheck] %s call rejected: plugin not alive or heartbeat expired (plugin=%s, throttled)", event, pluginID)
}

// IsPluginQuickAlive 公开的前置快速检测方法（供搜索服务等外部调用者使用）
// 返回 true 表示插件存活性检查通过，可以安全调用
func (m *Manager) IsPluginQuickAlive(pluginID string) bool {
	return m.isPluginQuickAlive(pluginID)
}

// ——— 启动窗口宽限（QuickCheck 启动期等待） ———

const (
	// quickCheckStartupWait QuickCheck 在插件启动窗口内等待就绪的最长时间。
	// 覆盖「子进程已启动、大模型仍在加载」的数秒空窗，超时后仍按原逻辑拒绝，
	// 避免耗时异常时把搜索请求无限拖住。
	quickCheckStartupWait = 5 * time.Second
	// quickCheckStartupPoll 启动窗口内的就绪轮询间隔
	quickCheckStartupPoll = 250 * time.Millisecond
)

// beginPluginStartup 标记插件进入启动窗口（StartLoadedPlugin 入口调用）
func (m *Manager) beginPluginStartup(pluginID string) {
	if pluginID == "" {
		return
	}
	m.startupMu.Lock()
	if m.startupSince == nil {
		m.startupSince = make(map[string]time.Time)
	}
	m.startupSince[pluginID] = time.Now()
	m.startupMu.Unlock()
}

// endPluginStartup 清除插件启动窗口标记（StartLoadedPlugin 退出时调用）
func (m *Manager) endPluginStartup(pluginID string) {
	if pluginID == "" {
		return
	}
	m.startupMu.Lock()
	delete(m.startupSince, pluginID)
	m.startupMu.Unlock()
}

// pluginStartupElapsed 返回插件已处于启动窗口的时长；ok=false 表示当前不在启动窗口。
func (m *Manager) pluginStartupElapsed(pluginID string) (time.Duration, bool) {
	m.startupMu.RLock()
	since, ok := m.startupSince[pluginID]
	m.startupMu.RUnlock()
	if !ok {
		return 0, false
	}
	return time.Since(since), true
}

// waitPluginStartup 在插件「正在启动」窗口内等待其转入 running。
// 返回 true 表示已就绪可继续调用；false 表示不在启动窗口或等待超时。
// 判定依据：注册表状态仍为 loaded 且存在启动时间戳（beginPluginStartup 写入），
// 避免把「已加载但用户未启用」的插件误判为启动中而白等。
func (m *Manager) waitPluginStartup(ctx context.Context, pluginID string, timeout time.Duration) bool {
	if _, starting := m.pluginStartupElapsed(pluginID); !starting {
		return false
	}
	entry, ok := m.registry.Get(pluginID)
	if !ok || entry.State != StateLoaded {
		// 已不在「loaded 且启动中」窗口（可能启动失败转 error，或已转 running 但心跳未落）
		return m.isPluginQuickAlive(pluginID)
	}

	m.logger.Infof("[QuickCheck] plugin %s is starting (models loading), waiting up to %v for readiness before rejecting", pluginID, timeout)
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(quickCheckStartupPoll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			m.logger.Warnf("[QuickCheck] canceled while waiting for plugin %s startup: %v", pluginID, ctx.Err())
			return false
		case <-ticker.C:
		}
		if m.isPluginQuickAlive(pluginID) {
			m.logger.Infof("[QuickCheck] plugin %s became ready after startup wait", pluginID)
			return true
		}
		if _, stillStarting := m.pluginStartupElapsed(pluginID); !stillStarting {
			// 启动流程已结束（成功转 running 或失败转 error）：按真实状态判定
			return m.isPluginQuickAlive(pluginID)
		}
		if time.Now().After(deadline) {
			m.logger.Warnf("[QuickCheck] plugin %s still not ready after %v startup wait, rejecting call", pluginID, timeout)
			return false
		}
	}
}

// ——— HookGateway 只读探测薄转发（P3-1：业务层不直连 *HookManager） ———

// HasHooks 检查指定事件是否已注册钩子（nil 安全，P3-1）
func (m *Manager) HasHooks(event string) bool {
	if m.hookManager == nil {
		return false
	}
	return m.hookManager.HasHooks(event)
}

// ListHooks 列出所有已注册钩子（nil 安全，P3-1）
func (m *Manager) ListHooks() map[string][]*Hook {
	if m.hookManager == nil {
		return nil
	}
	return m.hookManager.ListHooks()
}

// GetPluginIDForEvent 返回注册了指定事件的第一个插件 ID（nil 安全，P3-1）
// 用于 rag.* 等事件名前缀与插件 ID 不一致的场景（如 rag.chat → vector）
func (m *Manager) GetPluginIDForEvent(event string) string {
	if m.hookManager == nil {
		return ""
	}
	return m.hookManager.GetPluginIDForEvent(event)
}

// RegisterHook 注册钩子处理函数（nil 安全，P3-1 薄转发）
// 与 HasHooks/TriggerHook 等薄转发保持一致：业务层与测试不直连 *HookManager。
// 测试场景用于注入伪 vector 插件响应（不启动子进程即可验证 Hook 编排链路）。
func (m *Manager) RegisterHook(event string, handler HookFunc, priority int, pluginID string) {
	if m.hookManager == nil {
		return
	}
	m.hookManager.RegisterHook(event, handler, priority, pluginID)
}

// isPluginQuickAlive 前置快速检测（基于巡检缓存，O(1) 无 RPC/HTTP 开销）
// 巡检协程周期性更新 patrolHealth 和 heartbeat，QuickCheck 仅读取缓存
// 返回 false 表示插件不可用，调用方应立即降级
func (m *Manager) isPluginQuickAlive(pluginID string) bool {
	// 1. 进程存活检查（注册表状态；registry.Get 支持内部工厂 id 别名解析）
	entry, ok := m.registry.Get(pluginID)
	if !ok {
		return false
	}

	// 仅接受 StateRunning（StateLoaded 由巡检协程的 readiness probe 负责升级）
	if entry.State != StateRunning {
		return false
	}

	// 注册表权威键（如 4）：巡检/心跳可能同时以请求 id（如 vector，来自 hook 事件前缀）
	// 与权威键（来自注册表）写入，两种都检查，取任一满足即视为存活。
	canonicalID := entry.Plugin.ID()

	// 2. 心跳检查（45s 阈值，容忍插件长时间繁忙 + CPU密集型推理）
	heartbeatThreshold := m.getHeartbeatThreshold(pluginID)
	m.heartbeatMu.RLock()
	lastHBReq, hasReq := m.lastHeartbeat[pluginID]
	lastHBCanon, hasCanon := m.lastHeartbeat[canonicalID]
	m.heartbeatMu.RUnlock()

	hbFresh := (hasReq && time.Since(lastHBReq) <= heartbeatThreshold) ||
		(hasCanon && time.Since(lastHBCanon) <= heartbeatThreshold)
	if hbFresh {
		return true
	}
	if !hasReq && !hasCanon {
		// 首次调用，允许通过（给插件建立心跳的机会）
		return true
	}

	// 3. 心跳过期 → 回退检查巡检缓存（同样双键）
	m.patrolMu.RLock()
	healthyReq, hasReqResult := m.patrolHealth[pluginID]
	healthyCanon, hasCanonResult := m.patrolHealth[canonicalID]
	m.patrolMu.RUnlock()

	if (hasReqResult && healthyReq) || (hasCanonResult && healthyCanon) {
		// 巡检最近通过 → 插件存活（心跳过期但 HTTP 健康检查正常）
		m.updateHeartbeat(canonicalID) // 刷新心跳，避免后续 QuickCheck 重复查询
		m.logger.Debugf("[QuickCheck] %s heartbeat expired but patrol health OK → alive", pluginID)
		return true
	}

	// 巡检未通过或无结果 → 不可用
	return false
}

// ——— 聊天通道 HTTP 公共实现（DUP-002 去重）———

// chatHTTPTimeout 聊天通道 HTTP 端到端超时：回答生成上限 180s，
// 与检索 30s 硬截止互不混淆（P6 口径）。
const chatHTTPTimeout = 180 * time.Second

// chatEndpointSpec 聊天通道端点差异描述。
// 错误文案经 ai_service 错误链外传（ai_service.go 还会对文案做子串匹配，
// 如 "Function call is not supported"/"20037"），各端点模板必须与历史
// 实现逐字对应，不可顺手统一。
type chatEndpointSpec struct {
	path     string // 子进程 HTTP 路径（不含主机与端口）
	errBuild string // 请求构建失败文案标签
	errCall  string // HTTP 发送失败文案标签
}

var (
	chatSpecChat   = chatEndpointSpec{path: "chat", errBuild: "build chat request", errCall: "http chat call failed"}
	chatSpecTools  = chatEndpointSpec{path: "chat/tools", errBuild: "chat/tools request build", errCall: "chat/tools request"}
	chatSpecStream = chatEndpointSpec{path: "chat/stream", errBuild: "chat/stream request build", errCall: "chat/stream request"}
)

// chatHTTPRequest 聊天通道 HTTP 请求公共实现：解析插件健康端口 → 构造带鉴权头的
// POST 请求 → Manager 共享的 180s 长超时客户端发送（未设自定义 Transport，
// 与历史每次新建 Client 同样走 DefaultTransport，连接池行为一致）。
// 返回健康端口供 /chat 成功日志使用；返回原始 *http.Response 交由调用方按端点语义处置 body：
//   - /chat、/chat/tools：调用方读完 body 后自行关闭
//   - /chat/stream：调用方持有 body 持续读取（SSE），生命周期归调用方
//
// 非 200 响应在本函数内读尽 body 并关闭后转错误返回。
func (m *Manager) chatHTTPRequest(ctx context.Context, pluginID string, spec chatEndpointSpec, params []byte) (*http.Response, int, error) {
	entry, err := m.GetPlugin(pluginID)
	if err != nil {
		return nil, 0, fmt.Errorf("plugin %s not found: %w", pluginID, err)
	}

	rp, ok := entry.Plugin.(*RemotePlugin)
	if !ok {
		return nil, 0, fmt.Errorf("plugin %s is not a remote plugin", pluginID)
	}

	port := rp.GetHealthPort()
	if port <= 0 {
		return nil, 0, fmt.Errorf("plugin %s health port unknown", pluginID)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/%s", port, spec.path), bytes.NewReader(params))
	if err != nil {
		return nil, 0, fmt.Errorf("%s: %w", spec.errBuild, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token := rp.GetHealthAuthToken(); token != "" {
		req.Header.Set("X-Auth-Token", token)
	}
	resp, err := m.chatClient.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("%s: %w", spec.errCall, err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, 0, fmt.Errorf("%s http status %d: %s", spec.path, resp.StatusCode, string(body))
	}
	return resp, port, nil
}

// callPluginHTTPChat 通过 HTTP 直连子进程的 /chat 端点发送聊天请求
// 绕开 RPC 管道，避免 ONNX 推理期间 RPC 超时导致 LLM 不可用
// 返回 JSON 响应（与 RPC 触发 hook 格式一致）和错误
func (m *Manager) callPluginHTTPChat(ctx context.Context, pluginID string, params []byte) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	resp, port, err := m.chatHTTPRequest(ctx, pluginID, chatSpecChat, params)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read chat response: %w", err)
	}

	// 解析响应，检查业务层错误
	var chatResp struct {
		Code   int    `json:"code"`
		Reply  string `json:"reply"`
		Error  string `json:"error"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &chatResp); err != nil {
		return nil, fmt.Errorf("parse chat response: %w", err)
	}
	if chatResp.Error != "" {
		return nil, fmt.Errorf("chat error: %s", chatResp.Error)
	}

	m.logger.Infof("[HttpChat] Chat succeeded via HTTP for %s (port %d)", pluginID, port)
	return body, nil
}

// CallPluginHTTPChatToolsContext 同 CallPluginHTTPChatTools，但支持调用方取消。
// 用户切换搜索词时，取消在途的 LLM 请求，避免旧回答继续占用带宽与 token。
func (m *Manager) CallPluginHTTPChatToolsContext(ctx context.Context, pluginID string, params []byte) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return m.callPluginHTTPChatTools(ctx, pluginID, params)
}

func (m *Manager) callPluginHTTPChatTools(ctx context.Context, pluginID string, params []byte) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	resp, _, err := m.chatHTTPRequest(ctx, pluginID, chatSpecTools, params)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read chat/tools response: %w", err)
	}
	return body, nil
}

// CallPluginHTTPChatStreamContext 同 CallPluginHTTPChatStream，但支持调用方取消：
// 取消时底层 HTTP 连接被关闭，Read 立即返回，逐 token 循环随之退出。
func (m *Manager) CallPluginHTTPChatStreamContext(ctx context.Context, pluginID string, params []byte) (io.ReadCloser, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return m.callPluginHTTPChatStream(ctx, pluginID, params)
}

func (m *Manager) callPluginHTTPChatStream(ctx context.Context, pluginID string, params []byte) (io.ReadCloser, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	resp, _, err := m.chatHTTPRequest(ctx, pluginID, chatSpecStream, params)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}
