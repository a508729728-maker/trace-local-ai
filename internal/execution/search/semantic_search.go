package search

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/execution"
	"github.com/a508729728-maker/trace-local-ai/internal/infra/health"
	"github.com/a508729728-maker/trace-local-ai/internal/media"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// SemanticMinScoreFloor 语义检索地板阈值（全链路统一：主程序混合搜索 / AI 检索 / 插件 RAG 同值）。
// 只承担"挡跨主题噪声"职责，不做实质精排——混合融合层默认 RRF（FusionMode=rrf）只按
// 各自榜单的相对排名贡献、不比较绝对分，地板值以下的低分文档不会扰乱排序。
// 历史：V4 曾全链路统一为 0.7，但 bge-small-zh-v1.5 短查询 vs 整篇文档的余弦分布
// 天然在 0.3~0.7、天花板普遍仅 0.50~0.68（实测日志 top score 0.59~0.68 全落选 → 0 hits），
// 绝对阈值 0.7 等于永远全砍（插件侧 embed_text.go 已实证"语义分系统性偏低"根因）。
// 现抬到 0.42：0.3 会放进"同主题泛化"的弱相关文档（与短查询无关的章节），
// 再叠加 RRF 后挤占关键词席位；0.42 仍低于 bge-small-zh 的天花板区间（0.50~0.68），
// 不会重演 0.7 全砍的问题，只切掉 0.30~0.42 的长尾噪声。
const SemanticMinScoreFloor = 0.42

// SemanticSearcher 语义搜索引擎
// 负责向量搜索、熔断管理、健康检查。
// 熔断策略：3次连续失败 → 30秒冷却 → 半开探测，1次成功恢复。
type SemanticSearcher struct {
	pluginManager *plugin.Manager
	logger        *utils.Logger

	// 熔断状态（2-16：复用通用熔断器 infra/health.CircuitBreaker，消除手写实现）
	circuitBreaker *health.CircuitBreaker

	// 可用性状态缓存（避免每次搜索重复打日志）
	lastAvailable bool
	lastReason    string
	stateMu       sync.Mutex
}

// NewSemanticSearcher 创建语义搜索引擎实例
func NewSemanticSearcher(pm *plugin.Manager, logger *utils.Logger) *SemanticSearcher {
	return &SemanticSearcher{
		pluginManager:  pm,
		logger:         logger,
		circuitBreaker: health.NewCircuitBreaker(execution.SemanticFailureThreshold, execution.SemanticCooldownDuration),
	}
}

// IsAvailable 检查语义搜索是否可用（含熔断+健康检查+插件状态）。
// 返回 (available, reason)。
func (ss *SemanticSearcher) IsAvailable() (bool, string) {
	// 1. 检查熔断器状态（优先级最高）
	if ok, reason := ss.circuitBreaker.Allow(); !ok {
		return false, "语义搜索已熔断（" + reason + "）"
	}
	// 冷却期结束，进入半开探测状态：不立即重置计数器，先通过健康检查验证
	if ss.circuitBreaker.FailureCount() >= execution.SemanticFailureThreshold {
		ss.logger.Info("[Search] 语义搜索熔断冷却期结束，进入半开探测状态")
	}

	if ss.pluginManager == nil {
		return false, "plugin manager not initialized"
	}

	// 2. 检查向量插件是否已安装且启用（未启用直接跳过，绝不发起 HTTP/RPC 健康检查）
	entry, err := ss.pluginManager.GetPlugin(plugin.PluginIDVector)
	if err != nil {
		return false, "vector plugin not installed"
	}
	if !entry.Info.Enabled {
		return false, "vector plugin disabled"
	}
	if entry.State != plugin.StateRunning && entry.State != plugin.StateLoaded {
		return false, "vector plugin not running (state: " + entry.State.String() + ")"
	}
	// loaded 状态：尝试 HTTP 健康检查自动治愈（进程在 Init 阶段已启动，可能只是 Start RPC 超时）
	if entry.State == plugin.StateLoaded {
		ss.logger.Infof("[Search] 智能工坊状态为 loaded，尝试 HTTP 健康检查自动触发...")
		if ss.pluginManager.IsPluginQuickAlive(plugin.PluginIDVector) {
			ss.logger.Info("[Search] 智能工坊 loaded→running 治愈成功")
			// 重新获取状态
			entry, err = ss.pluginManager.GetPlugin(plugin.PluginIDVector)
			if err != nil || (entry.State != plugin.StateRunning && entry.State != plugin.StateLoaded) {
				return false, "vector plugin state not recovered"
			}
		} else {
			return false, "vector plugin loaded but HTTP health check failed"
		}
	}

	// 3. StateRunning 快速路径：基于巡检缓存（O(1)），避免每次搜索发实时 HTTP/RPC 健康检查拖慢主链路
	//    巡检协程每 60s 对 Running 插件做 HTTP 探测并更新缓存，心跳阈值 45s 兜底感知插件失联；
	//    IsPluginBusy 内部同样优先读巡检 busy 缓存（零网络开销）。
	//    P0 优化：插件正常时搜索不再发任何健康检查请求，仅依赖缓存状态。
	if entry.State == plugin.StateRunning && ss.pluginManager.IsPluginQuickAlive(plugin.PluginIDVector) {
		if ss.pluginManager.IsPluginBusy(plugin.PluginIDVector) {
			ss.logger.Infof("[Search] 智能工坊忙碌中（巡检缓存检测），降级至关键词搜索")
			return false, "vector plugin busy (building index)"
		}
		if wasBroken := ss.circuitBreaker.RecordSuccess(); wasBroken {
			ss.logger.Info("[Search] 半开探测成功，语义搜索熔断已恢复")
		}
		return true, "ok"
	}

	// 4. 快速路径未通过（插件状态存疑/熔断冷却后验证）：走完整健康检查链路
	//    4.1 HTTP 健康检查前置：快速检测 busy 状态，避免 RPC 健康检查超时
	//    索引构建期间 ONNX CGO 可能阻塞 OS 线程导致 RPC 管道超时，
	//    HTTP 直连健康服务器在独立 goroutine 中运行，不受 ONNX 影响
	if ss.pluginManager.IsPluginBusy(plugin.PluginIDVector) {
		ss.logger.Infof("[Search] 智能工坊忙碌中（HTTP 健康检测），降级至关键词搜索")
		return false, "vector plugin busy (building index)"
	}

	// 4.2 检查 health hook 是否注册
	// P3-1：走 Manager 薄转发（HasHooks，nil 安全），不直连 hookManager
	if !ss.pluginManager.HasHooks(plugin.HookVectorHealth) {
		return false, "vector health hook not registered"
	}

	// 4.3 调用健康检查（带超时保护，防止插件卡死阻塞搜索）
	healthCh := make(chan []byte, 1)
	go func() {
		healthCh <- ss.pluginManager.TriggerHook(plugin.HookVectorHealth, []byte("{}"))
	}()

	var healthResult []byte
	select {
	case healthResult = <-healthCh:
		// 正常返回
	case <-time.After(execution.HealthCheckTimeout):
		ss.logger.Warnf("[Search] 智能工坊健康检查超时 (%v)，已降级至普通搜索并触发熔断", execution.HealthCheckTimeout)
		ss.RecordFailure("health check timeout")
		return false, "vector health check timeout"
	}

	// 前置检查：响应是否包含 error 字段（限流/超时/panic 等瞬态错误）
	// 瞬态错误不应触发熔断，只有真实的健康故障才需要熔断保护
	var healthCheckError struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(healthResult, &healthCheckError); err == nil && healthCheckError.Error != "" {
		if IsTransientError(healthCheckError.Error) {
			ss.logger.Warnf("[Search] 健康检查瞬态错误（不触发熔断）: %s", healthCheckError.Error)
			return false, "transient: " + healthCheckError.Error
		}
		// 非瞬态错误（如 plugin not started）-> 正常触发熔断
		ss.logger.Warnf("[Search] 智能工坊健康检查返回错误，已降级并触发熔断: %s", healthCheckError.Error)
		ss.RecordFailure("health check error: " + healthCheckError.Error)
		return false, "health check error: " + healthCheckError.Error
	}

	var health struct {
		Healthy bool   `json:"healthy"`
		Busy    bool   `json:"busy"`
		Reason  string `json:"reason"`
		Status  string `json:"status"`
	}
	if err := json.Unmarshal(healthResult, &health); err != nil {
		ss.logger.Warnf("[Search] 智能工坊健康检查返回异常数据，已降级并触发熔断: %v", err)
		ss.RecordFailure("health check parse error")
		return false, "health check parse error"
	}
	if !health.Healthy {
		ss.logger.Warnf("[Search] 智能工坊报告不健康状态，已降级并触发熔断: %s", health.Reason)
		ss.RecordFailure("plugin unhealthy: " + health.Reason)
		return false, "vector plugin unhealthy: " + health.Reason
	}
	// 插件忙（如正在构建索引）：语义搜索不可用，降级至关键词搜索
	// 不触发熔断（这是正常状态，不是故障），但记录日志
	if health.Busy {
		ss.logger.Infof("[Search] 智能工坊忙碌中（%s），已降级至普通搜索模式", health.Reason)
		return false, "vector plugin busy: " + health.Reason
	}

	// 增量可用：构建中但已有向量数据入库，允许检索
	if health.Status == "building" {
		ss.logger.Infof("[Search] 智能工坊索引构建中（增量可用模式），已有向量数据可检索")
	}

	// 健康检查通过，重置连续失败计数（半开探测成功 / 正常运行恢复）
	if wasBroken := ss.circuitBreaker.RecordSuccess(); wasBroken {
		ss.logger.Info("[Search] 半开探测成功，语义搜索熔断已恢复")
	}

	return true, "ok"
}

// SemanticSearchOutcome 语义检索结果。
// Chunks 只对音视频切片命中填充：文件路径 → 该文件最高分切片的「起始/结束毫秒」，
// 普通文档命中不出现。独立成结构（而非塞进 Hits）是为了让不关心时间轴的调用方
// 继续使用 Search() 的 map 契约。
type SemanticSearchOutcome struct {
	Hits   map[string]float64
	Chunks map[string]model.MediaChunkRange
	Info   string
}

// Search 执行语义搜索，返回命中的文件路径 -> 分数映射。
// query: 搜索查询文本
// topK: 返回的最大命中数
// cancelCh: 可选的取消通道（nil 表示不取消）
// 返回 (hits, info, error)：hits 为路径 -> 分数映射, info 为插件返回的附加信息
func (ss *SemanticSearcher) Search(ctx context.Context, query string, topK int, cancelCh <-chan struct{}) (map[string]float64, string, error) {
	out, err := ss.SearchWithChunks(ctx, query, topK, cancelCh)
	if err != nil {
		return nil, "", err
	}
	return out.Hits, out.Info, nil
}

// SearchWithChunks 与 Search 等价，但额外返回音视频切片的命中时间区间。
func (ss *SemanticSearcher) SearchWithChunks(ctx context.Context, query string, topK int, cancelCh <-chan struct{}) (*SemanticSearchOutcome, error) {
	// P3-1：走 Manager 薄转发（HasHooks，nil 安全），不直连 hookManager
	if !ss.pluginManager.HasHooks(plugin.HookVectorSearch) {
		return nil, fmt.Errorf("vector search hook not registered")
	}

	searchParams, _ := json.Marshal(map[string]interface{}{
		"query":     query,
		"top_k":     topK,
		"min_score": SemanticMinScoreFloor, // 地板阈值（只挡噪声），召回交给 top_k + RRF 排名融合
	})

	// 将 TriggerHook 包装为可取消的调用：ctx 取消时 Manager 会向插件发送 cancel 通知，
	// 让插件侧 ONNX 推理提前退出（否则主进程已放弃等待，插件仍跑完推理白烧算力）。
	resultCh := make(chan []byte, 1)
	go func() {
		resultCh <- ss.pluginManager.TriggerHookContext(ctx, plugin.HookVectorSearch, searchParams)
	}()

	var result []byte
	select {
	case result = <-resultCh:
		// 正常返回
	case <-ctx.Done():
		ss.logger.Warnf("[Search] Semantic search cancelled by context")
		// N-1：取消不计失败（P0-3 契约：调用方 errors.Is 判定取消，与 cancelCh 分支语义一致）
		return nil, ctx.Err()
	case <-cancelCh:
		ss.logger.Warnf("[Search] Semantic search cancelled by cancel channel")
		// P0-3：统一返回 context.Canceled，调用方用 errors.Is 判定取消，避免误计失败
		return nil, context.Canceled
	}

	if result == nil {
		// N-1：空结果属真实调用失败（插件无应答且无错误返回），熔断计数收口到本函数内部
		ss.RecordFailure("empty result from semantic search")
		return nil, fmt.Errorf("empty result from semantic search")
	}

	var resp struct {
		Hits []struct {
			FileID string  `json:"file_id"`
			Score  float64 `json:"score"`
		} `json:"hits"`
		Info  string `json:"info"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(result, &resp); err != nil {
		ss.logger.Warnf("[Search] Semantic search: parse error: %v", err)
		// N-1：解析失败属真实调用失败，熔断计数收口到本函数内部
		ss.RecordFailure("parse error: " + err.Error())
		return nil, fmt.Errorf("parse error: %w", err)
	}
	// N-1：插件/传输层错误响应（如 hook execution timeout / plugin not running）此前被
	// 当空 hits 静默吞掉——显式检出并计数；瞬态错误（限流/超时/忙/panic）不触发熔断。
	if resp.Error != "" {
		if IsTransientError(resp.Error) {
			ss.logger.Warnf("[Search] Semantic search transient error（不触发熔断）: %s", resp.Error)
			return nil, fmt.Errorf("transient: %s", resp.Error)
		}
		ss.RecordFailure("search error: " + resp.Error)
		return nil, fmt.Errorf("semantic search error: %s", resp.Error)
	}

	out := &SemanticSearchOutcome{
		Hits:   make(map[string]float64, len(resp.Hits)),
		Chunks: make(map[string]model.MediaChunkRange),
		Info:   resp.Info,
	}
	for _, hit := range resp.Hits {
		// 音视频切片以复合 ID（<路径>#av#kind#idx#start-end）入库：还原真实路径。
		// 同一文件的多个切片会重复命中，只保留最高分那次的时间区间。
		fileID := hit.FileID
		var chunk *model.MediaChunkRange
		if ref, ok := media.DecodeChunkID(hit.FileID); ok {
			fileID = ref.FileID
			chunk = &model.MediaChunkRange{StartMs: ref.StartMs, EndMs: ref.EndMs}
		}
		if old, exists := out.Hits[fileID]; exists && old >= hit.Score {
			continue
		}
		out.Hits[fileID] = hit.Score
		if chunk != nil {
			out.Chunks[fileID] = *chunk
		}
	}
	return out, nil
}

// RecordSuccess 记录语义搜索成功，重置失败计数。
func (ss *SemanticSearcher) RecordSuccess() {
	prev := ss.circuitBreaker.FailureCount()
	if ss.circuitBreaker.RecordSuccess() && prev > 0 {
		ss.logger.Infof("[Search] 语义搜索恢复成功，重置失败计数（之前: %d）", prev)
	}
}

// RecordFailure 记录语义搜索失败，连续失败达到阈值时触发熔断。
func (ss *SemanticSearcher) RecordFailure(reason string) {
	count := ss.circuitBreaker.FailureCount() + 1
	if ss.circuitBreaker.RecordFailure() {
		ss.logger.Warnf("[Search] 语义搜索连续失败 %d 次，触发熔断（冷却 %v），原因: %s",
			count, execution.SemanticCooldownDuration, reason)
	} else {
		ss.logger.Warnf("[Search] 语义搜索失败 (%d/%d): %s",
			count, execution.SemanticFailureThreshold, reason)
	}
}

// ResetCircuit 重置熔断状态（用于手动恢复）。
func (ss *SemanticSearcher) ResetCircuit() {
	ss.circuitBreaker.Reset()
	ss.logger.Info("[Search] 语义搜索熔断状态已手动重置")
}

// UpdateStateCache 更新可用性状态缓存（避免每次搜索重复打日志）。
// 调用方在判断 IsAvailable 后，使用此方法缓存结果。
// 返回 true 表示状态发生了变化。
func (ss *SemanticSearcher) UpdateStateCache(available bool, reason string) bool {
	ss.stateMu.Lock()
	defer ss.stateMu.Unlock()
	if available != ss.lastAvailable || reason != ss.lastReason {
		ss.lastAvailable = available
		ss.lastReason = reason
		return true
	}
	return false
}

// IsTransientError 判断是否为瞬态错误（不应触发熔断的临时性错误）。
// 限流/超时/panic/忙状态 等临时性错误不应计入熔断计数，避免误判。
// 唯一实现点（§4.4 重复逻辑合并）：service 层通过 execsearch.IsTransientError 复用。
func IsTransientError(errMsg string) bool {
	transientKeywords := []string{
		"rate limited",
		"timeout",
		"busy",
		"panic",
		"circuit broken",                // Manager 级熔断由 Manager 独立管理冷却，搜索侧不应重复熔断
		"service currently unavailable", // 组件暂时不可用，非持续性故障
	}
	for _, kw := range transientKeywords {
		if strings.Contains(errMsg, kw) {
			return true
		}
	}
	return false
}
