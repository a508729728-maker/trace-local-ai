package plugin

import (
	"sync"
	"time"
)

// HookRateLimiter Hook 调用频率限制器（令牌桶算法）
// 按 event 维度限制调用 QPS，防止高频轮询导致消息风暴
type HookRateLimiter struct {
	mu         sync.Mutex
	buckets    map[string]*tokenBucket
	defaultQPS int // 默认每秒允许调用次数
}

// tokenBucket 令牌桶
type tokenBucket struct {
	tokens     float64
	maxTokens  float64
	lastRefill time.Time
	qps        float64
}

// NewHookRateLimiter 创建频率限制器
// defaultQPS: 默认 QPS（大多数 hook 使用此值）
func NewHookRateLimiter(defaultQPS int) *HookRateLimiter {
	return &HookRateLimiter{
		buckets:    make(map[string]*tokenBucket),
		defaultQPS: defaultQPS,
	}
}

// Allow 检查是否允许调用（消耗一个令牌）
// 返回 true 表示允许，false 表示被限流
func (rl *HookRateLimiter) Allow(event string) bool {
	// 健康检查和监控类事件直通，不受限流（避免 heart 心跳无法更新导致误判插件不健康）
	if isHealthEvent(event) {
		return true
	}

	rl.mu.Lock()
	defer rl.mu.Unlock()

	b, ok := rl.buckets[event]
	if !ok {
		// 状态查询类 hook 降低频率
		qps := float64(rl.defaultQPS)
		if isStatusQueryEvent(event) {
			qps = 2 // 状态查询类每秒最多 2 次
		}
		b = &tokenBucket{
			tokens:     qps,
			maxTokens:  qps,
			lastRefill: time.Now(),
			qps:        qps,
		}
		rl.buckets[event] = b
	}

	// 补充令牌
	now := time.Now()
	elapsed := now.Sub(b.lastRefill).Seconds()
	b.tokens += elapsed * b.qps
	if b.tokens > b.maxTokens {
		b.tokens = b.maxTokens
	}
	b.lastRefill = now

	if b.tokens >= 1 {
		b.tokens--
		return true
	}
	return false
}

// isHealthEvent 判断是否为健康检查类事件（应直通，不受限流）
func isHealthEvent(event string) bool {
	// 所有 .health 后缀的事件均视为健康检查
	return len(event) > 7 && event[len(event)-7:] == ".health"
}

// isStatusQueryEvent 判断是否为状态查询类事件（降低频率）
func isStatusQueryEvent(event string) bool {
	switch event {
	case "vector.get_status", "vector.index_status",
		"vector.image_index_status", "vector.llm_config",
		"holomedia.get_status":
		return true
	}
	return false
}
