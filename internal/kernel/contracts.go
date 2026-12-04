package kernel

// 本文件承载 P3-7 C3（kernel 依赖注入收敛）的编译期断言。
// kernel 通过 GetXxx() 对外暴露的「消费侧接口」（定义于各实现包：service / plugin / theme / metrics，
// 见 internal/{service,plugin,theme,metrics}/contracts.go），必须由对应具体实现满足；
// 接口方法集若有缺漏，此处编译直接失败，从而保证 kernel.go Getter 以接口类型返回的收口完整可靠。
// 沿用 interface_check.go 的「接口实现验证」先例（P3-6），不改任何运行行为。

import (
	"github.com/a508729728-maker/trace-local-ai/internal/metrics"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/service"
	"github.com/a508729728-maker/trace-local-ai/internal/theme"
)

// KernelConsumerContract 编译期断言：具体实现均满足 kernel 暴露的消费侧接口
func KernelConsumerContract() {
	var (
		_ service.SearchServicePort  = (*service.SearchService)(nil)
		_ service.IndexServicePort   = (*service.IndexService)(nil)
		_ service.ConfigServicePort  = (*service.ConfigService)(nil)
		_ service.WatcherServicePort = (*service.WatcherService)(nil)
		_ service.PreviewServicePort = (*service.PreviewService)(nil)

		_ plugin.PluginManagerPort = (*plugin.Manager)(nil)

		_ theme.ThemeManagerPort = (*theme.Manager)(nil)

		_ metrics.MetricsPort = (*metrics.Collector)(nil)
	)
}
