package plugin

import (
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/config"
)

// ===== 运行意图 / 待配置抑制位 的宿主侧读写 =====
//
// 数据全部存宿主配置（app_config.json，INV-8）；插件包内不保存任何用户意图。
// 机器来源只读，人来源才写（INV-1 / INV-6）。

// persistRunningIntent 写入运行意图（只允许人来源调用：启动/启用写 running，停止/禁用写 stopped）。
func (m *Manager) persistRunningIntent(pluginID, intent string) {
	if m.configManager == nil {
		return
	}
	if err := m.configManager.SetPluginRunningIntent(pluginID, intent); err != nil {
		m.logger.Warnf("[Lifecycle] Failed to persist running intent for %s: %v", pluginID, err)
	}
}

// getRunningIntent 读取运行意图（机器来源只读使用，缺省按 none 处理）。
// 未装配全局配置（测试 / 嵌入式）时回退旧语义：手动停止 → stopped，启用 → running。
func (m *Manager) getRunningIntent(pluginID string) string {
	if m.configManager != nil && m.configManager.appConfigMgr != nil {
		return m.configManager.GetPluginRunningIntent(pluginID)
	}
	if m.IsUserManualStopped(pluginID) {
		return config.IntentStopped
	}
	if entry, ok := m.registry.Get(pluginID); ok && entry.Info != nil && entry.Info.Enabled {
		return config.IntentRunning
	}
	return config.IntentNone
}

// persistPluginBlocked 写入/清除待配置抑制位（只允许人来源「启动」写 true）。
func (m *Manager) persistPluginBlocked(pluginID string, blocked bool, reason string) {
	if m.configManager == nil {
		return
	}
	if err := m.configManager.SetPluginBlocked(pluginID, blocked, reason); err != nil {
		m.logger.Warnf("[Lifecycle] Failed to persist blocked flag for %s: %v", pluginID, err)
	}
}

// isPluginBlocked 读取待配置抑制位（机器来源只读）。
func (m *Manager) isPluginBlocked(pluginID string) (bool, string) {
	if m.configManager == nil {
		return false, ""
	}
	return m.configManager.GetPluginBlocked(pluginID)
}

// clearPluginLifecycle 卸载时清除意图 / 待配置 / 确认标记（D9：重装按首次安装处理）。
func (m *Manager) clearPluginLifecycle(pluginID string) {
	if m.configManager == nil {
		return
	}
	if err := m.configManager.ClearPluginLifecycle(pluginID); err != nil {
		m.logger.Warnf("[Lifecycle] Failed to clear lifecycle state for %s: %v", pluginID, err)
	}
	m.clearMachineSuppress(pluginID)
}

// LightModeAck 读取轻量模式缺点二次确认标记。
func (m *Manager) LightModeAck(pluginID string) bool {
	pluginID = m.resolvePluginID(pluginID)
	if m.configManager == nil {
		return false
	}
	return m.configManager.GetPluginLightModeAck(pluginID)
}

// AckLightMode 写入轻量模式确认标记（用户确认「精度略低但可用」后调用）。
func (m *Manager) AckLightMode(pluginID string) error {
	pluginID = m.resolvePluginID(pluginID)
	if m.configManager == nil {
		return nil
	}
	return m.configManager.SetPluginLightModeAck(pluginID, true)
}

// PluginLifecycleSnapshot 返回插件生命周期判定的持久化视图（供状态接口 / UI 展示）。
// 机器来源只读；本方法只读取，不改变任何状态。
func (m *Manager) PluginLifecycleSnapshot(pluginID string) (intent string, blocked bool, reason string, lightAck bool) {
	pluginID = m.resolvePluginID(pluginID)
	blocked, reason = m.isPluginBlocked(pluginID)
	return m.getRunningIntent(pluginID), blocked, reason, m.LightModeAck(pluginID)
}

// ===== 机器来源临时抑制（machineSuppress） =====

// machineSuppressEntry 单条机器抑制记录
type machineSuppressEntry struct {
	fingerprint string    // 触发待配置时的配置指纹
	until       time.Time // 有效期截止
}

// machineSuppressTTL 机器抑制有效期：同配置 TTL 内不再反复尝试启动。
const machineSuppressTTL = 10 * time.Minute

// suppressMachineStart 登记机器来源临时抑制（仅内存）。
func (m *Manager) suppressMachineStart(pluginID, fingerprint string) {
	m.machineSuppressMu.Lock()
	defer m.machineSuppressMu.Unlock()
	if m.machineSuppress == nil {
		m.machineSuppress = make(map[string]machineSuppressEntry)
	}
	m.machineSuppress[pluginID] = machineSuppressEntry{
		fingerprint: fingerprint,
		until:       time.Now().Add(machineSuppressTTL),
	}
}

// isMachineStartSuppressed 判断插件当前是否处于机器抑制有效期内。
// fingerprint 为空（无法获取）时按抑制生效处理，保证不反复拉起。
func (m *Manager) isMachineStartSuppressed(pluginID, fingerprint string) bool {
	m.machineSuppressMu.Lock()
	defer m.machineSuppressMu.Unlock()
	entry, ok := m.machineSuppress[pluginID]
	if !ok {
		return false
	}
	if time.Now().After(entry.until) {
		delete(m.machineSuppress, pluginID)
		return false
	}
	if fingerprint != "" && entry.fingerprint != "" && entry.fingerprint != fingerprint {
		// 配置指纹变化（配置已修复）→ 立即解除
		delete(m.machineSuppress, pluginID)
		return false
	}
	return true
}

// clearMachineSuppress 清除机器抑制（用户显式启动 / 配置变更时调用）。
func (m *Manager) clearMachineSuppress(pluginID string) {
	m.machineSuppressMu.Lock()
	defer m.machineSuppressMu.Unlock()
	delete(m.machineSuppress, pluginID)
}

// clearAllMachineSuppress 清除全部机器抑制（管理类 hook 成功 = 配置可能已变更）。
func (m *Manager) clearAllMachineSuppress() {
	m.machineSuppressMu.Lock()
	defer m.machineSuppressMu.Unlock()
	m.machineSuppress = nil
}
