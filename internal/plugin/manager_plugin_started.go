package plugin

// SetOnPluginStarted 注册插件启动成功回调（由主程序组合根注入，单消费者）。
// 用于在插件就绪后同步主程序掌握的全局状态，例如全局资源模式。
func (m *Manager) SetOnPluginStarted(fn func(pluginID string)) {
	m.pluginStartedHookMu.Lock()
	m.pluginStartedHook = fn
	m.pluginStartedHookMu.Unlock()
}

func (m *Manager) notifyPluginStarted(pluginID string) {
	m.pluginStartedHookMu.RLock()
	fn := m.pluginStartedHook
	m.pluginStartedHookMu.RUnlock()
	if fn != nil {
		fn(pluginID)
	}
}
