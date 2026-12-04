package metrics

// 本文件定义 kernel 暴露的指标聚合器「消费侧接口 MetricsPort」（P3-7 C3：kernel 依赖注入收敛）。
// 遵循 P3-6「接口与实现同包」先例：接口就近放在具体实现所在包（metrics），
// 由 internal/kernel.GetMetrics() 以接口类型返回，供 internal/app.MetricsService /
// internal/app.AIService（TTFT 记录器）构造注入消费。
// 方法集 = app 层实际调用方法并集；编译期断言见 internal/kernel/contracts.go。

// MetricsPort 指标聚合器消费侧接口
type MetricsPort interface {
	Snapshot() Summary
	ExportPrometheusText() string
	RecordTTFT(durationMs int64)
}
