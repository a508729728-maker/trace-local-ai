package config

// 全局资源调度模式（主程序与所有插件共用）。
// 取值与 internal/sysload.PowerMode 一致；config 包不反向依赖调度包，故此处使用字面量。
const (
	ResourceModeEco         = "eco"
	ResourceModeBalanced    = "balanced"
	ResourceModePerformance = "performance"
)

// GetResourceMode 读取全局资源调度模式；缺失/非法值回落均衡。
func (m *AppConfigManager) GetResourceMode() string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.config == nil {
		return ResourceModeBalanced
	}
	switch m.config.ResourceMode {
	case ResourceModeEco:
		return ResourceModeEco
	case ResourceModePerformance:
		return ResourceModePerformance
	default:
		return ResourceModeBalanced
	}
}

// SetResourceMode 保存全局资源调度模式并落盘。
func (m *AppConfigManager) SetResourceMode(mode string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.config == nil {
		m.config = m.newDefaultConfig()
	}
	m.config.ResourceMode = mode
	return m.saveFileUnsafe(m.configPath, m.config)
}
