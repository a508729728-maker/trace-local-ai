package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ==================== 事件白名单（V2 整改：TriggerHook 防幽灵事件注入） ====================
// 系统已知事件域前缀（vector/rag/rerank 为 interface.go 常量域；qdrant_engine/holomedia 为内置插件域）。
// 通用配置契约后缀（第三方插件注册 {pluginID}.config_schema / get_config / set_config）。
// 白名单 = 系统已知事件域 ∪ 已注册事件（含第三方插件在 manifest 中声明的事件），
// 拒绝"从未注册且不在已知域"的幽灵事件，防止攻击者构造任意事件名触发未定义行为。
var allowedHookEventPrefixes = []string{
	"vector.", "rag.", "rerank.", "qdrant_engine.", "holomedia.", "skills.",
}

var allowedHookEventSuffixes = []string{
	".config_schema", ".get_config", ".set_config",
}

// IsAllowedHookEvent 判断事件名是否属于系统白名单事件域（导出，供前端 Wails 入口等复用）
func IsAllowedHookEvent(event string) bool {
	for _, p := range allowedHookEventPrefixes {
		if strings.HasPrefix(event, p) {
			return true
		}
	}
	for _, s := range allowedHookEventSuffixes {
		if strings.HasSuffix(event, s) {
			return true
		}
	}
	return false
}

// ==================== Hook 错误结构化类型（MAINT-002：魔法串→error_type） ====================
// 错误响应 JSON 中的 error_type 字段取值。主进程心跳/熔断判定与 holomedia 依赖
// 网关优先读结构化字段，错误文本 contains/prefix 匹配仅作兜底（兼容历史响应形态）。
const (
	HookErrTypeTimeout              = "hook_timeout"           // 35s 看门狗超时
	HookErrTypePanic                = "panic"                  // handler panic
	HookErrTypeCanceled             = "canceled"               // 调用方主动取消（非插件故障）
	HookErrTypeNotFound             = "hook_not_found"         // 事件未注册
	HookErrTypeRateLimited          = "rate_limited"           // 频率限制
	HookErrTypeEventRejected        = "event_rejected"         // 事件不在白名单
	HookErrTypeNotRunning           = "plugin_not_running"     // 插件进程未运行（RPC 通道断开）
	HookErrTypeNotInitialized       = "plugin_not_initialized" // 插件未初始化
	HookErrTypeComponentUnavailable = "component_unavailable"  // 组件不可用（自愈中/状态错误，Manager 层拦截）
	HookErrTypeCircuitBroken        = "circuit_broken"         // 熔断冷却中（Manager 层拦截）
)

// hookWatchdogTimeout hook 看门狗上限（防止 handler 卡死阻塞主线程）。
// 取值必须显著大于调用方预算：ai_search 的硬截止是 30s，若这里也恰好 30s，两者会
// "同拍"——上游主动取消与下游超时同时发生，日志只剩误导性的 Timeout，且会误计
// 插件故障/触发熔断。包级常量便于 dispatchHooks 与测试共用。
const hookWatchdogTimeout = 35 * time.Second

// hookErrorTypeOf 从 handler 错误文本中识别可结构化的错误类型（MAINT-002）。
// 判定集合与 isCallSideFailure 的文本前缀集合严格等价（plugin not running /
// plugin not initialized），保证结构化分支不引入熔断计数行为变化；不依赖 GetCode
// —— MapToCode 关键字表含 search/vector/index 等业务词，plain error 会被误猜。
// 其余业务错误不标注 error_type：语义归调用方，避免误分类。
func hookErrorTypeOf(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if strings.HasPrefix(msg, "plugin not running") {
		return HookErrTypeNotRunning
	}
	if strings.HasPrefix(msg, "plugin not initialized") {
		return HookErrTypeNotInitialized
	}
	return ""
}

// HookManager 钩子管理器
type HookManager struct {
	hooks       map[string][]*Hook
	mu          sync.RWMutex
	logger      *utils.Logger
	rateLimiter *HookRateLimiter // Hook 调用频率限制器

	// 超时日志限流：相同 hook 连续超时 >3 次后，每 60s 仅记录 1 条 warning
	timeoutLogMu    sync.Mutex
	timeoutLogCount map[string]int       // event → 连续超时计数
	timeoutLogLast  map[string]time.Time // event → 上次完整日志时间
}

// NewHookManager 创建钩子管理器实例
func NewHookManager(logger *utils.Logger) *HookManager {
	return &HookManager{
		hooks:           make(map[string][]*Hook),
		logger:          logger,
		rateLimiter:     NewHookRateLimiter(10), // 默认 QPS=10，状态查询类自动降为 2
		timeoutLogCount: make(map[string]int),
		timeoutLogLast:  make(map[string]time.Time),
	}
}

// RegisterHook 注册钩子（带优先级排序，按 event+pluginID 幂等去重）
// 同插件对同一事件的重复注册（升级重装 / 停止后重新加载 / 熔断重启等路径的
// LoadPlugin 都会再次 RegisterHooks）执行原地替换而非追加：追加会让旧实例的
// handler 残留在分发链上——旧 RemotePlugin 已停止，TriggerHook 链式分发命中它
// 报 "plugin not running"，且排序不稳定时其错误 JSON 还会覆盖新实例的正常结果，
// 表现为插件明明已启动、所有 hook 调用仍然失败，用户被迫卸载重装才能恢复。
func (h *HookManager) RegisterHook(event string, handler HookFunc, priority int, pluginID string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	hook := &Hook{
		Event:    event,
		Handler:  handler,
		Priority: priority,
		PluginID: pluginID,
	}

	replaced := false
	for i, old := range h.hooks[event] {
		if old.PluginID == pluginID {
			h.hooks[event][i] = hook
			replaced = true
			break
		}
	}
	if !replaced {
		h.hooks[event] = append(h.hooks[event], hook)
	}
	sort.Slice(h.hooks[event], func(i, j int) bool {
		return h.hooks[event][i].Priority > h.hooks[event][j].Priority
	})

	if replaced {
		h.logger.Infof("[Hook] Re-registered hook (replaced stale handler): event=%s plugin=%s priority=%d", event, pluginID, priority)
	} else {
		h.logger.Infof("[Hook] Registered hook: event=%s plugin=%s priority=%d", event, pluginID, priority)
	}
}

// UnregisterPluginHooks 注销指定插件的所有钩子
func (h *HookManager) UnregisterPluginHooks(pluginID string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	for event, hooks := range h.hooks {
		var remaining []*Hook
		for _, hook := range hooks {
			if hook.PluginID != pluginID {
				remaining = append(remaining, hook)
			}
		}
		if len(remaining) == 0 {
			delete(h.hooks, event)
		} else {
			h.hooks[event] = remaining
		}
	}

	h.logger.Infof("[Hook] Unregistered all hooks for plugin: %s", pluginID)
}

// TriggerHook 触发钩子（带错误隔离、recover 保护、频率限制和超时控制）
func (h *HookManager) TriggerHook(event string, params []byte) []byte {
	return h.TriggerHookContext(context.Background(), event, params)
}

// TriggerHookContext 同 TriggerHook，但以调用方 ctx 作为父上下文：
// RPC 层收到超时取消通知时，ctx 取消会传导到 hook handler（如 vector.search），
// 让重计算在可中断边界提前退出。未传 ctx 时按 Background 处理，语义与 TriggerHook 一致。
func (h *HookManager) TriggerHookContext(ctx context.Context, event string, params []byte) []byte {
	if ctx == nil {
		ctx = context.Background()
	}
	return h.dispatchHooks(ctx, event, params, hookWatchdogTimeout)
}

// dispatchHooks 事件分发主路径：白名单 → 频率限制 → 查表 → 链式执行。
// watchdog 抽为参数仅为测试可注入短超时（MAINT-001 超时计数回归验证），生产恒用 hookWatchdogTimeout。
func (h *HookManager) dispatchHooks(ctx context.Context, event string, params []byte, watchdog time.Duration) []byte {
	// 事件白名单（V2 整改）：拒绝未注册且不在系统已知事件域的幽灵事件；
	// 已注册事件（含第三方插件声明事件）视为可信，直接放行，不影响业务。
	if !IsAllowedHookEvent(event) && !h.hasRegisteredHook(event) {
		h.logger.Warnf("[Hook] Rejected hook event not in whitelist: %s", event)
		return wrapHookEventRejected(event)
	}

	// 频率限制：防止高频轮询导致消息风暴
	if !h.rateLimiter.Allow(event) {
		return wrapHookRateLimited(event)
	}

	h.mu.RLock()
	hooks, ok := h.hooks[event]
	h.mu.RUnlock()

	if !ok || len(hooks) == 0 {
		return wrapHookNotFound(event)
	}

	result := params
	for _, hook := range hooks {
		var timedOut bool
		result, timedOut = h.safeExecuteHookWithTimeoutContext(ctx, hook, result, watchdog)
		// MAINT-001：仅未超时才重置连续超时计数（按 event 聚合，见 logTimeoutRateLimited）。
		// 超时分支已在计数中 +1，旧实现无条件重置会把计数立即清零，
		// 「连续超时 >3 次后每 60s 限流」因此永不生效。
		if !timedOut {
			h.resetTimeoutLogCount(hook.Event)
		}
	}

	return result
}

// hasRegisteredHook 判断事件是否已注册（白名单兜底：已注册事件视为可信）
func (h *HookManager) hasRegisteredHook(event string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	hooks, ok := h.hooks[event]
	return ok && len(hooks) > 0
}

// safeExecuteHookWithTimeoutContext 以父 ctx 派生看门狗超时执行单个 hook handler：
// 父 ctx 被取消（RPC 超时通知）时立即返回，handler 在下一个可中断点自行退出。
// 返回值 timedOut 标记是否命中看门狗超时（供 dispatchHooks 决定是否重置连续超时
// 计数，MAINT-001）；panic/handler 错误/调用方取消均不算超时。
func (h *HookManager) safeExecuteHookWithTimeoutContext(parent context.Context, hook *Hook, params []byte, watchdog time.Duration) (result []byte, timedOut bool) {
	if parent == nil {
		parent = context.Background()
	}

	ctx, cancel := context.WithTimeout(parent, watchdog)
	defer cancel()

	// 使用 channel 实现超时控制
	type hookResult struct {
		data []byte
		err  error
	}
	resultCh := make(chan hookResult, 1)

	go func() {
		// recover 必须在 handler 所在 goroutine 内：handler 与本函数不同栈，
		// 外层 defer recover 捕获不到其 panic（未修复时 handler panic 会击穿进程）
		defer func() {
			if r := recover(); r != nil {
				h.logger.Errorf("[Hook] Panic in hook: event=%s plugin=%s panic=%v", hook.Event, hook.PluginID, r)
				errorResult := map[string]interface{}{
					"error":      fmt.Sprintf("panic: %v", r),
					"error_type": HookErrTypePanic,
					"event":      hook.Event,
					"plugin":     hook.PluginID,
				}
				if data, marshalErr := json.Marshal(errorResult); marshalErr == nil {
					resultCh <- hookResult{data: data}
				}
			}
		}()
		data, err := hook.Handler(ctx, params)
		resultCh <- hookResult{data: data, err: err}
	}()

	select {
	case res := <-resultCh:
		if res.err != nil {
			h.logger.Errorf("[Hook] Error in hook: event=%s plugin=%s error=%v", hook.Event, hook.PluginID, res.err)
			errorResult := map[string]interface{}{
				"error":  res.err.Error(),
				"event":  hook.Event,
				"plugin": hook.PluginID,
			}
			// MAINT-002：可结构化的错误（plugin not running/initialized）附加 error_type，
			// 供下游心跳/熔断判定优先读取；文本匹配保留作兜底
			if t := hookErrorTypeOf(res.err); t != "" {
				errorResult["error_type"] = t
			}
			if data, marshalErr := json.Marshal(errorResult); marshalErr == nil {
				return data, false
			}
			return params, false
		}
		return res.data, false
	case <-ctx.Done():
		// 区分「上游主动取消」与「35s 看门狗超时」：前者（如语义检索预算耗尽）
		// 是主进程自己的决策，不能计入插件故障，否则连续取消会误触发熔断。
		if parent.Err() != nil {
			return wrapHookCanceled(hook.Event, hook.PluginID), false
		}
		h.logTimeoutRateLimited(hook.Event)
		return wrapHookTimeout(hook.Event, hook.PluginID), true
	}
}

// logTimeoutRateLimited 限流记录超时日志（按 event 聚合，不按 pluginID）。
// 同一插件的两个别名（商城行 id "4" 与工厂 id "vector"）会各注册一次同名 hook，
// 按 event+pluginID 计数会把一次超时记成两条、次数被放大数倍。日志中列出该事件
// 的全部注册方，既去重又不丢"是谁注册的"信息。
// 相同 event 连续超时 >3 次后，每 60s 仅记录 1 条完整 warning（避免日志风暴）。
func (h *HookManager) logTimeoutRateLimited(event string) {
	key := event

	h.timeoutLogMu.Lock()
	defer h.timeoutLogMu.Unlock()

	h.timeoutLogCount[key]++
	count := h.timeoutLogCount[key]
	lastLog := h.timeoutLogLast[key]

	// 前 3 条正常记录，之后每 60s 记录 1 条
	if count <= 3 || time.Since(lastLog) > 60*time.Second {
		h.logger.Errorf("[Hook] Timeout in hook (35s): event=%s plugin=%s (consecutive #%d)",
			event, h.pluginAliases(event), count)
		h.timeoutLogLast[key] = time.Now()
	}
	// 连续超时计数在成功调用后由 resetTimeoutLogCount 重置
}

// pluginAliases 返回某事件当前的全部注册方 ID（去重保序），用于超时日志标注。
func (h *HookManager) pluginAliases(event string) string {
	h.mu.RLock()
	defer h.mu.RUnlock()

	ids := make([]string, 0, 2)
	seen := make(map[string]struct{}, 2)
	for _, hk := range h.hooks[event] {
		if _, dup := seen[hk.PluginID]; dup {
			continue
		}
		seen[hk.PluginID] = struct{}{}
		ids = append(ids, hk.PluginID)
	}
	if len(ids) == 0 {
		return "unknown"
	}
	return strings.Join(ids, ",")
}

// resetTimeoutLogCount 在 hook 成功执行后重置超时计数（由 TriggerHook 调用）
// 口径与 logTimeoutRateLimited 保持一致：按 event 聚合。
func (h *HookManager) resetTimeoutLogCount(event string) {
	key := event

	h.timeoutLogMu.Lock()
	defer h.timeoutLogMu.Unlock()

	if prev, ok := h.timeoutLogCount[key]; ok && prev > 0 {
		h.timeoutLogCount[key] = 0
	}
}

// HasHooks 检查是否有指定事件的钩子
func (h *HookManager) HasHooks(event string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()

	hooks, ok := h.hooks[event]
	return ok && len(hooks) > 0
}

// GetPluginIDForEvent 返回注册了指定事件的第一个插件的 ID
// 用于 rag.* 等事件名前缀与插件 ID 不一致的场景（如 rag.chat → vector）
func (h *HookManager) GetPluginIDForEvent(event string) string {
	h.mu.RLock()
	defer h.mu.RUnlock()

	hooks, ok := h.hooks[event]
	if !ok || len(hooks) == 0 {
		return ""
	}
	return hooks[0].PluginID
}

// HookCount 获取指定事件的钩子数量
func (h *HookManager) HookCount(event string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()

	return len(h.hooks[event])
}

// ListHooks 列出所有钩子
func (h *HookManager) ListHooks() map[string][]*Hook {
	h.mu.RLock()
	defer h.mu.RUnlock()

	result := make(map[string][]*Hook, len(h.hooks))
	for event, hooks := range h.hooks {
		copied := make([]*Hook, len(hooks))
		copy(copied, hooks)
		result[event] = copied
	}

	return result
}

// ==================== 标准错误响应包装（统一含 code/message） ====================

// wrapHookTimeout 返回超时标准响应（35s 看门狗）。保留 "hook execution timeout"
// 文本子串供历史下游文本兜底判定（manager_hooks/holomedia markers），
// 同步携带结构化 error_type（MAINT-002）。
func wrapHookTimeout(event, pluginID string) []byte {
	code := pkgerrors.ErrRPCTimeout
	msg := pkgerrors.ErrorMessage(code)

	resp, _ := json.Marshal(map[string]interface{}{
		"code":       code,
		"message":    msg,
		"error":      "hook execution timeout (35s)",
		"error_type": HookErrTypeTimeout,
		"event":      event,
		"plugin":     pluginID,
	})
	return resp
}

// wrapHookCanceled 返回「上游主动取消」标准响应（非插件故障，不参与调用侧熔断计数）
func wrapHookCanceled(event, pluginID string) []byte {
	code := pkgerrors.GetCode(context.Canceled)

	resp, _ := json.Marshal(map[string]interface{}{
		"code":       code,
		"message":    "调用已取消",
		"error":      "hook canceled by caller",
		"error_type": HookErrTypeCanceled,
		"event":      event,
		"plugin":     pluginID,
	})
	return resp
}

// wrapHookNotFound 返回钩子未注册标准响应
func wrapHookNotFound(event string) []byte {
	code := pkgerrors.ErrPluginNotLoaded
	msg := pkgerrors.ErrorMessage(code)

	resp, _ := json.Marshal(map[string]interface{}{
		"code":       code,
		"message":    msg,
		"error":      fmt.Sprintf("hook not found: %s (plugin may not be started)", event),
		"error_type": HookErrTypeNotFound,
		"event":      event,
	})
	return resp
}

// wrapHookEventRejected 返回事件不在白名单的标准响应（V2：幽灵事件直接拒绝）
func wrapHookEventRejected(event string) []byte {
	code := pkgerrors.ErrPluginNotLoaded
	msg := pkgerrors.ErrorMessage(code)

	resp, _ := json.Marshal(map[string]interface{}{
		"code":       code,
		"message":    msg,
		"error":      fmt.Sprintf("hook event not in whitelist: %s", event),
		"error_type": HookErrTypeEventRejected,
		"event":      event,
	})
	return resp
}

// wrapHookRateLimited 返回限流标准响应
func wrapHookRateLimited(event string) []byte {
	code := pkgerrors.ErrSearchRateLimited
	msg := pkgerrors.ErrorMessage(code)

	resp, _ := json.Marshal(map[string]interface{}{
		"code":       code,
		"message":    msg,
		"error":      "rate limited",
		"error_type": HookErrTypeRateLimited,
		"event":      event,
	})
	return resp
}
