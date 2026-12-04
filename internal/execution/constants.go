package execution

import "time"

// ====== 搜索常量 ======
// 原 scheduler.go 中的互斥调度器（Scheduler/SearchContext）从未接线，已删除；
// 以下常量仍被 execution/search 各层引用，保留在此处。
const (
	// MaxSearchResults 单次搜索最大返回结果数
	MaxSearchResults = 10000
	// SearchTimeout 搜索超时时间
	SearchTimeout = 60 * time.Second
	// SemanticFailureThreshold 语义搜索连续失败触发熔断的阈值（容忍偶发超时）
	SemanticFailureThreshold = 3
	// SemanticCooldownDuration 语义搜索熔断冷却时间（30秒快速自愈）
	SemanticCooldownDuration = 30 * time.Second
	// HealthCheckTimeout 健康检查超时（给负载中的插件充分响应时间）
	HealthCheckTimeout = 5 * time.Second
)
