package plugin

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/a508729728-maker/trace-local-ai/internal/config"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// PluginConfigFile 插件配置文件结构（./plugins/<id>/plugin.json）
// 注意：API Key 和 Enabled 状态已迁移到 data/app_config.json 作为权威数据源
// 此文件仅保留插件元数据和业务私有配置
type PluginConfigFile struct {
	ID string `json:"id"`
	// InternalID 插件内置（工厂）id：商城包内 plugin.json 的原始 id（如 preview）。
	// 当与商城行 id（如 2）不一致时，桌面端以行 id 作为注册键/目录名，此字段保留工厂 id，
	// 供子进程 PluginHost 依据它查找插件工厂（BuiltinFactoryLookup）。
	InternalID   string                 `json:"internal_id,omitempty"`
	Name         string                 `json:"name"`
	Version      string                 `json:"version"`
	Description  string                 `json:"description"`
	Author       string                 `json:"author"`
	Category     string                 `json:"category"`
	Dependencies []string               `json:"dependencies"`
	UIConfig     string                 `json:"ui_component"`
	Binary       string                 `json:"binary"` // 商城包契约：zip 内可执行文件相对路径（定位插件二进制）
	Config       map[string]interface{} `json:"config"`
	Enabled      bool                   `json:"enabled"` // 已迁移到 app_config.json，此处仅作兼容

	// Variant 分发包变体：full=全量版（模型随包内置）；lite=轻量版（模型按需下载）。
	// 缺省视为 full，兼容未声明该字段的历史插件包。
	Variant string `json:"variant,omitempty"`

	// ===== 插件 SDK 契约（P3-9c：安装/升级前 SDK 版本协商） =====
	// MinSDKVersion 插件声明所需的宿主插件 SDK 最低版本（缺省=不限，兼容旧包，值由 compareAPIVersion 比较）
	MinSDKVersion string `json:"min_sdk_version,omitempty"`
	// SDKVersion 构建该插件时使用的宿主 SDK 版本（审计/展示用）
	SDKVersion string `json:"sdk_version,omitempty"`

	// DataScopes 插件数据面能力声明（data.push/data.ack 的准入条件）。
	// 例：["notes:rw", "links:r"]；未声明视为无权访问任何实体（42905）。
	// 规范见 docs/04-技术规范/插件数据统一存储规范_v1.1.md §4.2。
	DataScopes []string `json:"data_scopes,omitempty"`

	// ===== 应用型插件（拾趣套件，独立窗口）字段 =====
	UIMode          string           `json:"ui_mode"`          // "window"=独立窗口应用型；""(缺省)=服务型
	AutoStart       bool             `json:"auto_start"`       // 应用型：是否随主程序启动
	DefaultResident bool             `json:"default_resident"` // 应用型：默认是否常驻后台
	Window          *AppWindowConfig `json:"window,omitempty"` // 应用型：窗口规格
	Icon            string           `json:"icon,omitempty"`   // 抽屉展示图标（emoji 兜底）
}

// APIKeyFields 需要迁移到全局配置的 API Key 字段名
var APIKeyFields = []string{
	"api_key",
	"custom_api_key",
	"llm_api_key",
	"image_online_api_key",
	"rerank_api_key",
}

// PluginConfigManager 插件配置管理器
type PluginConfigManager struct {
	pluginsDir   string
	configs      map[string]*PluginConfigFile
	appConfigMgr *config.AppConfigManager // 全局配置管理器（权威数据源）
	mu           sync.RWMutex
	logger       *utils.Logger
}

// NewPluginConfigManager 创建插件配置管理器实例
func NewPluginConfigManager(pluginsDir string, logger *utils.Logger) *PluginConfigManager {
	return &PluginConfigManager{
		pluginsDir:   pluginsDir,
		configs:      make(map[string]*PluginConfigFile),
		appConfigMgr: nil,
		logger:       logger,
	}
}

// SetAppConfigManager 注入全局配置管理器（由 Kernel 在初始化时调用）
func (m *PluginConfigManager) SetAppConfigManager(mgr *config.AppConfigManager) {
	m.appConfigMgr = mgr
}

// GetAppConfigManager 获取全局配置管理器
func (m *PluginConfigManager) GetAppConfigManager() *config.AppConfigManager {
	return m.appConfigMgr
}

// LoadAll 加载插件目录下所有配置，并执行迁移（如需要）
func (m *PluginConfigManager) LoadAll() ([]*PluginConfigFile, error) {
	m.mu.Lock()

	if err := os.MkdirAll(m.pluginsDir, 0755); err != nil {
		m.mu.Unlock()
		return nil, fmt.Errorf("create plugins directory: %w", err)
	}

	entries, err := os.ReadDir(m.pluginsDir)
	if err != nil {
		m.mu.Unlock()
		return nil, fmt.Errorf("read plugins directory: %w", err)
	}

	var configs []*PluginConfigFile
	var heal []*PluginConfigFile // 与权威源不一致、需回写 plugin.json 收敛的插件（P3-9d）
	for _, entry := range entries {
		// 跳过非目录与系统暂存目录（_ 前缀约定，如 _retired 卸载留存暂存，非插件目录）
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), "_") {
			continue
		}

		configPath := filepath.Join(m.pluginsDir, entry.Name(), "plugin.json")
		config, explicitEnabled, err := m.loadConfigFile(configPath)
		if err != nil {
			// 残留目录（如迁移后的 plugins/vector/ 无 plugin.json）不影响功能，
			// 降为 debug 避免每次启动刷 warning；真正损坏的 plugin.json 仍在此暴露
			m.logger.Debugf("[PluginConfig] Skipping config for %s: %v", entry.Name(), err)
			continue
		}

		// 优先级规则：全局配置中 Enabled 状态为权威数据源；
		// 不一致不再静默覆盖——打日志并标记回写（P3-9d 单源化收敛）。
		if m.applyAuthoritativeEnabled(config, explicitEnabled) {
			heal = append(heal, config)
		}

		m.configs[config.ID] = config
		configs = append(configs, config)
	}

	// 执行迁移：从 plugin.json 迁移 API Key 到全局配置（须持锁遍历 m.configs）
	m.migrateAPIKeysToAppConfig()
	m.mu.Unlock()

	m.logger.Infof("[PluginConfig] Loaded %d plugin configs", len(configs))
	// Enabled 状态回写收敛（Save 内部会重新加锁，须在释放 m.mu 后执行）
	m.saveHealed(heal)

	return configs, nil
}

// LoadConfig 加载单个插件配置
func (m *PluginConfigManager) LoadConfig(pluginID string) (*PluginConfigFile, error) {
	m.mu.Lock()

	configPath := filepath.Join(m.pluginsDir, pluginID, "plugin.json")
	config, explicitEnabled, err := m.loadConfigFile(configPath)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}

	// 全局配置为权威数据源；不一致时打日志并回写收敛（P3-9d）
	needHeal := m.applyAuthoritativeEnabled(config, explicitEnabled)

	m.configs[pluginID] = config
	m.mu.Unlock()

	if needHeal {
		if err := m.Save(config); err != nil {
			m.logger.Warnf("[PluginConfig] Failed to persist converged enabled state for %s: %v", pluginID, err)
		}
	}
	return config, nil
}

// applyAuthoritativeEnabled 以 app_config.json 为唯一权威源覆盖插件 Enabled（P3-9d 单源化收敛）。
// 仅当 plugin.json 显式声明的 enabled 与权威值不一致时返回 true（需回写 plugin.json），
// 并打警告日志——历史遗留的"静默漂移"在此显性暴露并自愈，收敛完成后启动不再产生冲突日志。
// 调用方须已持有 m.mu。
func (m *PluginConfigManager) applyAuthoritativeEnabled(config *PluginConfigFile, explicitEnabled bool) bool {
	if m.appConfigMgr == nil || !m.appConfigMgr.HasPlugin(config.ID) {
		return false
	}
	authoritative := m.appConfigMgr.IsPluginEnabled(config.ID)
	fileValue := config.Enabled
	config.Enabled = authoritative
	if explicitEnabled && fileValue != authoritative {
		m.logger.Warnf("[PluginConfig] Enabled state conflict for %s: plugin.json=%v, app_config.json=%v; app_config.json 为权威源，plugin.json 将回写收敛",
			config.ID, fileValue, authoritative)
		return true
	}
	return false
}

// saveHealed 把与权威源不一致的插件配置回写落盘，并汇总打日志（P3-9d）。
// 调用方须已释放 m.mu（Save 内部会重新加锁）。
func (m *PluginConfigManager) saveHealed(heal []*PluginConfigFile) {
	for _, cfg := range heal {
		if err := m.Save(cfg); err != nil {
			m.logger.Warnf("[PluginConfig] Failed to persist converged enabled state for %s: %v", cfg.ID, err)
		}
	}
	if len(heal) > 0 {
		m.logger.Warnf("[PluginConfig] Enabled state converged for %d plugin(s): plugin.json 与 app_config.json 不一致，已按 app_config.json 权威回写", len(heal))
	}
}

// GetConfig 获取已加载的插件配置
func (m *PluginConfigManager) GetConfig(pluginID string) (*PluginConfigFile, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	config, ok := m.configs[pluginID]
	return config, ok
}

// GetConfigByInternalID 按插件工厂 id（plugin.json.internal_id）查找配置。
// 商城安装后的插件目录名是数字注册键（如 "5"），而数据面的 plugin_id 统一使用工厂 id
// （如 "nav"），因此 data_scopes 校验必须支持按 internal_id 反查。
func (m *PluginConfigManager) GetConfigByInternalID(internalID string) (*PluginConfigFile, bool) {
	if internalID == "" {
		return nil, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	if config, ok := m.configs[internalID]; ok {
		return config, true
	}
	for _, config := range m.configs {
		if config.InternalID == internalID {
			return config, true
		}
	}
	return nil, false
}

// SetPluginEnabled 同步更新 app_config.json 的插件启用状态（与 plugin.json 保持一致）
func (m *PluginConfigManager) SetPluginEnabled(pluginID string, enabled bool) {
	if m.appConfigMgr != nil {
		m.appConfigMgr.SetPluginEnabled(pluginID, enabled)
		if err := m.appConfigMgr.Save(); err != nil {
			// 日志由 Manager 层处理
		}
	}
}

// SetPluginResident 设置应用型插件常驻后台标记（nil=回退到插件默认值）
func (m *PluginConfigManager) SetPluginResident(pluginID string, resident *bool) {
	if m.appConfigMgr != nil {
		m.appConfigMgr.SetPluginResident(pluginID, resident)
		if err := m.appConfigMgr.Save(); err != nil {
			// 日志由 Manager 层处理
		}
	}
}

// GetPluginResident 读取应用型插件常驻后台标记（nil=未手动设置）
func (m *PluginConfigManager) GetPluginResident(pluginID string) *bool {
	if m.appConfigMgr == nil {
		return nil
	}
	return m.appConfigMgr.GetPluginResident(pluginID)
}

// SetPluginManualStop 设置用户手动停止标记（#1 整改持久化）：
// 写入 app_config.json（用户意图通道，独立于 Enabled），并立即落盘。
func (m *PluginConfigManager) SetPluginManualStop(pluginID string, stopped bool) error {
	if m.appConfigMgr == nil {
		return nil
	}
	m.appConfigMgr.SetPluginManualStop(pluginID, stopped)
	return m.appConfigMgr.Save()
}

// GetPluginManualStop 读取用户手动停止标记（nil=未设置过）
func (m *PluginConfigManager) GetPluginManualStop(pluginID string) *bool {
	if m.appConfigMgr == nil {
		return nil
	}
	return m.appConfigMgr.GetPluginManualStop(pluginID)
}

// ---- 运行意图 / 待配置抑制位（schema v2）：宿主侧持久化，供启动判定与 UI 展示 ----

// SetPluginRunningIntent 写入运行意图并立即落盘（只允许人来源调用）。
func (m *PluginConfigManager) SetPluginRunningIntent(pluginID, intent string) error {
	if m.appConfigMgr == nil {
		return nil
	}
	m.appConfigMgr.SetPluginRunningIntent(pluginID, intent)
	return m.appConfigMgr.Save()
}

// GetPluginRunningIntent 读取运行意图（无记录返回 IntentNone）。
func (m *PluginConfigManager) GetPluginRunningIntent(pluginID string) string {
	if m.appConfigMgr == nil {
		return config.IntentNone
	}
	return m.appConfigMgr.GetPluginRunningIntent(pluginID)
}

// SetPluginBlocked 写入/清除待配置抑制位并立即落盘。
func (m *PluginConfigManager) SetPluginBlocked(pluginID string, blocked bool, reason string) error {
	if m.appConfigMgr == nil {
		return nil
	}
	m.appConfigMgr.SetPluginBlocked(pluginID, blocked, reason)
	return m.appConfigMgr.Save()
}

// GetPluginBlocked 读取待配置抑制位与原因。
func (m *PluginConfigManager) GetPluginBlocked(pluginID string) (bool, string) {
	if m.appConfigMgr == nil {
		return false, ""
	}
	return m.appConfigMgr.GetPluginBlocked(pluginID)
}

// ClearPluginLifecycle 清除意图 / 待配置 / 确认标记（卸载时调用）。
func (m *PluginConfigManager) ClearPluginLifecycle(pluginID string) error {
	if m.appConfigMgr == nil {
		return nil
	}
	m.appConfigMgr.ClearPluginLifecycle(pluginID)
	return m.appConfigMgr.Save()
}

// GetPluginLightModeAck 读取轻量模式缺点二次确认标记。
func (m *PluginConfigManager) GetPluginLightModeAck(pluginID string) bool {
	if m.appConfigMgr == nil {
		return false
	}
	return m.appConfigMgr.GetPluginLightModeAck(pluginID)
}

// SetPluginLightModeAck 写入轻量模式确认标记并落盘。
func (m *PluginConfigManager) SetPluginLightModeAck(pluginID string, ack bool) error {
	if m.appConfigMgr == nil {
		return nil
	}
	m.appConfigMgr.SetPluginLightModeAck(pluginID, ack)
	return m.appConfigMgr.Save()
}

// loadConfigFile 从文件加载配置
// 返回值 explicitEnabled 表示文件是否显式声明了 enabled 字段（区别于缺省零值 false），
// 供 applyAuthoritativeEnabled 判断是否构成"真实冲突"（P3-9d）。
func (m *PluginConfigManager) loadConfigFile(path string) (*PluginConfigFile, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false, fmt.Errorf("read config file: %w", err)
	}

	// 剥离 UTF-8 BOM：防止外部工具写入 BOM 导致 JSON 解析失败
	data = stripBOM(data)

	var config PluginConfigFile
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, false, fmt.Errorf("unmarshal config: %w", err)
	}

	// 探测 enabled 是否显式存在（数据已通过上方校验，二次解析不会失败）
	var probe struct {
		Enabled *bool `json:"enabled"`
	}
	_ = json.Unmarshal(data, &probe)

	return &config, probe.Enabled != nil, nil
}

// Save 保存插件配置（原子写入：tmp + rename）
func (m *PluginConfigManager) Save(config *PluginConfigFile) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	configDir := filepath.Join(m.pluginsDir, config.ID)
	if err := os.MkdirAll(configDir, 0755); err != nil {
		return fmt.Errorf("create plugin config directory: %w", err)
	}

	configPath := filepath.Join(configDir, "plugin.json")
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}

	// 原子写入：先写 .tmp，再 rename
	tmpPath := configPath + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0644); err != nil {
		return fmt.Errorf("write tmp config: %w", err)
	}
	if err := os.Rename(tmpPath, configPath); err != nil {
		return fmt.Errorf("rename tmp to config: %w", err)
	}

	m.configs[config.ID] = config
	return nil
}

// Delete 删除插件配置和目录
func (m *PluginConfigManager) Delete(pluginID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	delete(m.configs, pluginID)

	pluginDir := filepath.Join(m.pluginsDir, pluginID)
	if err := os.RemoveAll(pluginDir); err != nil {
		return fmt.Errorf("remove plugin directory: %w", err)
	}

	return nil
}

// migrateAPIKeysToAppConfig 从 plugin.json 迁移 API Key 到全局配置
// 仅在首次启动（未迁移）时执行，迁移完成后标记 migrated=true
func (m *PluginConfigManager) migrateAPIKeysToAppConfig() {
	if m.appConfigMgr == nil {
		m.logger.Warn("[PluginConfig] AppConfigManager not set, skipping migration")
		return
	}
	if m.appConfigMgr.IsMigrated() {
		m.logger.Debug("[PluginConfig] Migration already completed, skipping")
		return
	}

	m.logger.Info("[PluginConfig] Starting migration: extracting API keys from plugin.json to app_config.json...")
	migratedCount := 0

	for pluginID, cfg := range m.configs {
		if cfg.Config == nil {
			continue
		}

		// 注册插件到全局配置
		if !m.appConfigMgr.HasPlugin(pluginID) {
			m.appConfigMgr.RegisterPlugin(pluginID, filepath.Join("plugins", pluginID), cfg.Version)
		}

		// 同步启用状态
		m.appConfigMgr.SetPluginEnabled(pluginID, cfg.Enabled)
		// 旧 plugin.json 已启用 = 用户既有运行意图，迁移时补写 running（否则 intent=none 会丢失重启恢复）
		if cfg.Enabled {
			m.appConfigMgr.SetPluginRunningIntent(pluginID, config.IntentRunning)
		}

		// 迁移 API Key
		for _, keyName := range APIKeyFields {
			if val, ok := cfg.Config[keyName].(string); ok && val != "" {
				// 值可能已经是加密的（enc: 前缀），直接存储
				m.appConfigMgr.SetAPIKey(pluginID, keyName, val)
				migratedCount++
				m.logger.Debugf("[PluginConfig] Migrated %s.%s", pluginID, keyName)
			}
		}
	}

	// 标记迁移完成
	m.appConfigMgr.SetMigrated()
	if err := m.appConfigMgr.Save(); err != nil {
		m.logger.Errorf("[PluginConfig] Failed to save app_config after migration: %v", err)
	} else {
		m.logger.Infof("[PluginConfig] Migration completed: %d API keys migrated to app_config.json", migratedCount)
	}
}

// StripAPIKeys 从配置中移除 API Key 字段（返回不含敏感信息的配置副本）
func StripAPIKeys(config map[string]interface{}) map[string]interface{} {
	if config == nil {
		return make(map[string]interface{})
	}
	result := make(map[string]interface{}, len(config))
	for k, v := range config {
		isAPIKey := false
		for _, keyField := range APIKeyFields {
			if k == keyField {
				isAPIKey = true
				break
			}
		}
		if !isAPIKey {
			result[k] = v
		}
	}
	return result
}
