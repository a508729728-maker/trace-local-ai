package app

import (
	"fmt"

	"github.com/a508729728-maker/trace-local-ai/internal/kernel"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
)

// pluginBase 插件域服务共享基座（P3-2：PluginService 按域拆分）。
// 嵌入到各插件域 Wails 服务中，提供 kernel 引用与插件管理器访问；
// 仅含私有字段/方法，不会成为 Wails 绑定面。
// P3-7 C3：pm 由构造注入（kernel.GetPluginManager() 返回 plugin.PluginManagerPort），不再经 kernel Getter 取值。
type pluginBase struct {
	k  *kernel.Kernel
	pm plugin.PluginManagerPort
}

// getPluginManager 获取插件管理器消费端口，nil 时按需向 kernel 回补。
// 组合根在 wails.Run 的 Bind 阶段求值一次 GetPluginManager()，若此刻管理器尚未就绪，
// 注入值会永久为 nil；惰性回补可避免单次时序问题导致整域服务不可用。
func (b *pluginBase) getPluginManager() (plugin.PluginManagerPort, error) {
	if b.pm == nil && b.k != nil {
		b.pm = b.k.GetPluginManager()
	}
	if b.pm == nil {
		return nil, fmt.Errorf("插件管理器未初始化")
	}
	return b.pm, nil
}

// warnf / debugf 记录插件域服务日志（kernel/logger 缺失时静默跳过）。
func (b *pluginBase) warnf(format string, args ...interface{}) {
	if b.k != nil && b.k.GetLogger() != nil {
		b.k.GetLogger().Warnf(format, args...)
	}
}

func (b *pluginBase) debugf(format string, args ...interface{}) {
	if b.k != nil && b.k.GetLogger() != nil {
		b.k.GetLogger().Debugf(format, args...)
	}
}
