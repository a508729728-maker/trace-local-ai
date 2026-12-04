package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// AppConfig 全局应用配置（权威数据源）
// 存储于 data/app_config.json，与 pebble.db 同目录
type AppConfig struct {
	Version            int                     `json:"version"`
	Migrated           bool                    `json:"migrated"`                    // 是否已完成从 plugin.json 的迁移
	MarketplaceURL     string                  `json:"marketplace_url"`             // 插件商城地址
	MarketplaceStore   *StoreAuth              `json:"marketplace_store,omitempty"` // 商城登录态（1-10）
	Plugins            map[string]PluginEntry  `json:"plugins"`
	APIKeys            map[string]APIKeySet    `json:"api_keys"`
	LLMs               []*LLMSettings          `json:"llms,omitempty"`                 // 大模型配置列表（设置页多模型管理）
	DefaultLLMID       string                  `json:"default_llm_id,omitempty"`       // 默认大模型 ID（消费方兜底）
	AutoFailoverLLM    bool                    `json:"auto_failover_llm,omitempty"`    // 多模型自动容灾（网络优先）：请求失败或延迟过高时自动切换到可用模型
	LLM                *LLMSettings            `json:"llm,omitempty"`                  // 旧版单配置节点（仅供惰性迁移读取，迁移后置 nil 消失）
	OCRModel           *OCRModelSettings       `json:"ocr_model,omitempty"`            // 云端 OCR 配置（设置页单条节点，见 ocr_rerank_settings.go）
	RerankModel        *RerankModelSettings    `json:"rerank_model,omitempty"`         // 重排模型配置（设置页单条节点，见 ocr_rerank_settings.go）
	TextEmbeddingModel *EmbeddingModelSettings `json:"text_embedding_model,omitempty"` // 文本嵌入（向量）配置（设置页单条节点，见 embedding_settings.go）
	VLEmbeddingModel   *EmbeddingModelSettings `json:"vl_embedding_model,omitempty"`   // 多模态嵌入（向量）配置（设置页单条节点，见 embedding_settings.go）
	ResourceMode       string                  `json:"resource_mode,omitempty"`        // 全局资源调度模式：eco/balanced/performance（主程序与所有插件共用）
}

// StoreAuth 商城登录态（1-10）
// Token 使用 AES-GCM 加密后落盘，避免明文凭证
type StoreAuth struct {
	Username     string `json:"username"`                // 已登录的商城用户名
	Token        string `json:"token"`                   // access token（AES-GCM 加密）
	RefreshToken string `json:"refresh_token,omitempty"` // refresh token（AES-GCM 加密，用于 access token 过期后静默续期）
	LoggedAt     string `json:"logged_at"`               // 登录时间 RFC3339
}

// PluginEntry 插件安装注册信息
type PluginEntry struct {
	Enabled     bool   `json:"enabled"`
	Version     string `json:"version"`      // 插件版本号
	InstalledAt string `json:"installed_at"` // 安装时间 RFC3339
	PluginDir   string `json:"plugin_dir"`   // 插件目录路径（相对于 appDataRoot）
	Status      string `json:"status"`       // 状态: "installed" | "missing" | "error"
	// Resident 应用型插件（拾趣套件）常驻后台标记：用户手动覆盖默认值后持久化
	// 仅在应用型插件（ui_mode=window）上有效
	Resident *bool `json:"resident,omitempty"`
	// ManualStop 用户手动停止标记（#1 整改持久化）：独立于 Enabled 的用户意图通道。
	// Enabled 只表达"插件可用"，ManualStop 表达"用户明确要求它停"——最高优先级。
	// 应用重启后据此跳过自动拉起，直到用户再次点「启动/启用」才清除。
	// nil=无此标记（兼容历史数据/未手动停止过）；true=手动停止中。
	// 兼容字段：自配置 schema v2 起以 RunningIntent 为唯一权威，本字段仅保留读写兼容。
	ManualStop *bool `json:"manual_stop,omitempty"`
	// RunningIntent 运行意图（running / stopped / none）：描述「用户要求」而非「此刻状态」。
	// 只能由用户显式启动/启用（running）或停止/禁用（stopped）写入；安装/导入写 none；
	// 机器来源（应用启动恢复、崩溃自愈、钩子自愈）只读，不得写入或清除。
	RunningIntent string `json:"running_intent,omitempty"`
	// Blocked 待配置抑制位：缺模型 / API Key / 自定义 URL 且用户显式启动失败时置位。
	// 与生命周期正交，跨重启保留，直到用户显式点启动并校验通过。
	Blocked       bool   `json:"blocked,omitempty"`
	BlockedReason string `json:"blocked_reason,omitempty"`
	// LightModeAck 轻量模式缺点二次确认标记（默认文本向量=light，首次进配置页需确认）。
	LightModeAck bool `json:"light_mode_ack,omitempty"`
}

// 运行意图取值（PluginEntry.RunningIntent）
const (
	// IntentRunning 用户要求运行：允许机器来源（应用启动/崩溃/钩子）恢复。
	IntentRunning = "running"
	// IntentStopped 用户明确要求停止：机器来源一律不得拉起。
	IntentStopped = "stopped"
	// IntentNone 用户未表达意图（安装后未启用、卸载后重装）：机器来源不得新建启动。
	IntentNone = "none"
)

// configSchemaVersion 宿主配置 schema 版本（一次性迁移的幂等依据）。
// v2：引入 RunningIntent / Blocked / BlockedReason / LightModeAck。
const configSchemaVersion = 2

// SetPluginResident 设置应用型插件常驻后台标记（nil=回退到插件默认值）
func (m *AppConfigManager) SetPluginResident(pluginID string, resident *bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.config == nil {
		m.config = m.newDefaultConfig()
	}
	entry := m.config.Plugins[pluginID]
	entry.Resident = resident
	m.config.Plugins[pluginID] = entry
}

// GetPluginResident 读取应用型插件常驻后台标记（nil=未手动设置）
func (m *AppConfigManager) GetPluginResident(pluginID string) *bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.config == nil {
		return nil
	}
	entry, ok := m.config.Plugins[pluginID]
	if !ok {
		return nil
	}
	return entry.Resident
}

// SetPluginManualStop 设置用户手动停止标记（#1 整改持久化，与 Resident 同模式）
func (m *AppConfigManager) SetPluginManualStop(pluginID string, stopped bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.config == nil {
		m.config = m.newDefaultConfig()
	}
	entry := m.config.Plugins[pluginID]
	entry.ManualStop = &stopped
	m.config.Plugins[pluginID] = entry
}

// SetPluginRunningIntent 写入运行意图（只应由人来源调用：启动/启用写 running，停止/禁用写 stopped）。
func (m *AppConfigManager) SetPluginRunningIntent(pluginID, intent string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.config == nil {
		m.config = m.newDefaultConfig()
	}
	entry := m.config.Plugins[pluginID]
	entry.RunningIntent = intent
	m.config.Plugins[pluginID] = entry
}

// GetPluginRunningIntent 读取运行意图（无记录 / 旧数据未迁移时返回 IntentNone）。
func (m *AppConfigManager) GetPluginRunningIntent(pluginID string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.config == nil {
		return IntentNone
	}
	entry, ok := m.config.Plugins[pluginID]
	if !ok || entry.RunningIntent == "" {
		return IntentNone
	}
	return entry.RunningIntent
}

// SetPluginBlocked 写入待配置抑制位（blocked=false 时同步清空原因）。
func (m *AppConfigManager) SetPluginBlocked(pluginID string, blocked bool, reason string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.config == nil {
		m.config = m.newDefaultConfig()
	}
	entry := m.config.Plugins[pluginID]
	entry.Blocked = blocked
	if blocked {
		entry.BlockedReason = reason
	} else {
		entry.BlockedReason = ""
	}
	m.config.Plugins[pluginID] = entry
}

// GetPluginBlocked 读取待配置抑制位与原因。
func (m *AppConfigManager) GetPluginBlocked(pluginID string) (bool, string) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.config == nil {
		return false, ""
	}
	entry, ok := m.config.Plugins[pluginID]
	if !ok {
		return false, ""
	}
	return entry.Blocked, entry.BlockedReason
}

// SetPluginLightModeAck 写入轻量模式缺点二次确认标记。
func (m *AppConfigManager) SetPluginLightModeAck(pluginID string, ack bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.config == nil {
		m.config = m.newDefaultConfig()
	}
	entry := m.config.Plugins[pluginID]
	entry.LightModeAck = ack
	m.config.Plugins[pluginID] = entry
}

// GetPluginLightModeAck 读取轻量模式确认标记（未确认返回 false）。
func (m *AppConfigManager) GetPluginLightModeAck(pluginID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.config == nil {
		return false
	}
	entry, ok := m.config.Plugins[pluginID]
	return ok && entry.LightModeAck
}

// ClearPluginLifecycle 清除插件的意图 / 待配置 / 确认标记（卸载时调用，重装按首次安装处理）。
func (m *AppConfigManager) ClearPluginLifecycle(pluginID string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.config == nil {
		return
	}
	entry, ok := m.config.Plugins[pluginID]
	if !ok {
		return
	}
	entry.RunningIntent = ""
	entry.Blocked = false
	entry.BlockedReason = ""
	entry.LightModeAck = false
	entry.ManualStop = nil
	m.config.Plugins[pluginID] = entry
}

// GetPluginManualStop 读取用户手动停止标记（nil=未设置过；false=用户已重新启动/启用）
func (m *AppConfigManager) GetPluginManualStop(pluginID string) *bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.config == nil {
		return nil
	}
	entry, ok := m.config.Plugins[pluginID]
	if !ok {
		return nil
	}
	return entry.ManualStop
}

// APIKeySet 单个插件的 API Key 集合
type APIKeySet map[string]string // key名 → 加密后的值

// AppConfigManager 全局配置管理器
type AppConfigManager struct {
	configPath string
	config     *AppConfig
	mu         sync.RWMutex
	logger     *utils.Logger
}

// NewAppConfigManager 创建全局配置管理器
// dataDir 为 data/ 目录路径（与 pebble.db 同目录）
func NewAppConfigManager(dataDir string, logger *utils.Logger) *AppConfigManager {
	return &AppConfigManager{
		configPath: filepath.Join(dataDir, "app_config.json"),
		config:     nil,
		logger:     logger,
	}
}

// Load 加载全局配置，失败时自动尝试备份恢复
func (m *AppConfigManager) Load() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	cfg, err := m.loadFile(m.configPath)
	if err != nil {
		m.logger.Warnf("[AppConfig] Failed to load config, trying backup: %v", err)
		// 尝试从备份恢复
		bakPath := m.configPath + ".bak"
		cfg, err = m.loadFile(bakPath)
		if err != nil {
			m.logger.Warnf("[AppConfig] Backup also failed, creating empty config: %v", err)
			cfg = m.newDefaultConfig()
		} else {
			m.logger.Info("[AppConfig] Recovered from backup file")
			// 恢复后立即保存到主文件
			if saveErr := m.saveFileUnsafe(m.configPath, cfg); saveErr != nil {
				m.logger.Warnf("[AppConfig] Failed to restore main config from backup: %v", saveErr)
			}
		}
	}

	m.config = cfg
	// 一次性、幂等的配置迁移：旧 Enabled/ManualStop → RunningIntent（schema v2）。
	if m.migratePluginLifecycleLocked(cfg) {
		if saveErr := m.saveFileUnsafe(m.configPath, cfg); saveErr != nil {
			m.logger.Warnf("[AppConfig] Failed to persist lifecycle migration: %v", saveErr)
		} else {
			m.logger.Infof("[AppConfig] Lifecycle intent migration applied (schema v%d)", configSchemaVersion)
		}
	}
	m.logger.Infof("[AppConfig] Loaded: %d plugins, %d api_key sets", len(cfg.Plugins), len(cfg.APIKeys))
	return nil
}

// migratePluginLifecycleLocked 旧数据 → 运行意图的一次性迁移（调用方须持有写锁）。
// 映射：manual_stop=true → stopped（最高优先级）；enabled=true 且未手动停止 → running；
// enabled=false 且未手动停止 → none（旧数据无法区分「从未启用」与「用户禁用」，保守不自动启动）。
// 返回 true 表示发生了迁移。
func (m *AppConfigManager) migratePluginLifecycleLocked(cfg *AppConfig) bool {
	if cfg.Version >= configSchemaVersion {
		return false
	}
	for id, e := range cfg.Plugins {
		switch {
		case e.ManualStop != nil && *e.ManualStop:
			e.RunningIntent = IntentStopped
		case e.Enabled:
			e.RunningIntent = IntentRunning
		default:
			e.RunningIntent = IntentNone
		}
		cfg.Plugins[id] = e
	}
	cfg.Version = configSchemaVersion
	return true
}

// Save 原子写入全局配置（先写临时文件，再重命名，同时生成 .bak 备份）
func (m *AppConfigManager) Save() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.config == nil {
		return fmt.Errorf("config not loaded")
	}

	// 1. 先备份旧文件（如果存在）
	if _, err := os.Stat(m.configPath); err == nil {
		bakPath := m.configPath + ".bak"
		if err := copyFile(m.configPath, bakPath); err != nil {
			m.logger.Warnf("[AppConfig] Failed to create backup: %v", err)
		}
	}

	// 2. 原子写入
	if err := m.saveFileUnsafe(m.configPath, m.config); err != nil {
		return fmt.Errorf("save config: %w", err)
	}

	m.logger.Debug("[AppConfig] Config saved successfully")
	return nil
}

// GetConfig 获取当前配置的只读副本
func (m *AppConfigManager) GetConfig() *AppConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.config == nil {
		return m.newDefaultConfig()
	}
	// 返回副本防止外部修改
	cfg := *m.config
	cfg.Plugins = make(map[string]PluginEntry, len(m.config.Plugins))
	for k, v := range m.config.Plugins {
		cfg.Plugins[k] = v
	}
	cfg.APIKeys = make(map[string]APIKeySet, len(m.config.APIKeys))
	for k, v := range m.config.APIKeys {
		keysCopy := make(APIKeySet, len(v))
		for kk, vv := range v {
			keysCopy[kk] = vv
		}
		cfg.APIKeys[k] = keysCopy
	}
	if cfg.OCRModel != nil {
		om := *cfg.OCRModel
		cfg.OCRModel = &om
	}
	if cfg.RerankModel != nil {
		rm := *cfg.RerankModel
		cfg.RerankModel = &rm
	}
	return &cfg
}

// GetMarketplaceURL 获取插件商城地址
func (m *AppConfigManager) GetMarketplaceURL() string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.config == nil || m.config.MarketplaceURL == "" {
		return "https://chajian.hechugui.top"
	}
	return m.config.MarketplaceURL
}

// GetStoreToken 获取解密后的商城登录 token，未登录返回空串（1-10）
func (m *AppConfigManager) GetStoreToken() string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.config == nil || m.config.MarketplaceStore == nil {
		return ""
	}
	return utils.Decrypt(m.config.MarketplaceStore.Token)
}

// GetStoreUsername 获取已登录的商城用户名，未登录返回空串（1-10）
func (m *AppConfigManager) GetStoreUsername() string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.config == nil || m.config.MarketplaceStore == nil {
		return ""
	}
	return m.config.MarketplaceStore.Username
}

// GetStoreRefreshToken 获取商城 refresh token（解密），未登录/无 refresh token 返回空串。
// 与 access token 同样 fail-closed：解密失败不返回任何内容。
func (m *AppConfigManager) GetStoreRefreshToken() string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.config == nil || m.config.MarketplaceStore == nil {
		return ""
	}
	if m.config.MarketplaceStore.RefreshToken == "" {
		return ""
	}
	return utils.Decrypt(m.config.MarketplaceStore.RefreshToken)
}

// SetStoreAuth 保存商城登录态，token 与 refresh token 均加密后持久化（1-10）
func (m *AppConfigManager) SetStoreAuth(username, token, refreshToken string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.config == nil {
		m.config = m.newDefaultConfig()
	}
	m.config.MarketplaceStore = &StoreAuth{
		Username:     username,
		Token:        utils.Encrypt(token),
		RefreshToken: utils.Encrypt(refreshToken),
		LoggedAt:     time.Now().Format(time.RFC3339),
	}
	return m.saveFileUnsafe(m.configPath, m.config)
}

// ClearStoreAuth 登出商城，清空登录态并持久化（1-10）
func (m *AppConfigManager) ClearStoreAuth() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.config == nil {
		m.config = m.newDefaultConfig()
	}
	m.config.MarketplaceStore = nil
	return m.saveFileUnsafe(m.configPath, m.config)
}

// IsPluginEnabled 检查插件是否启用
func (m *AppConfigManager) IsPluginEnabled(pluginID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.config == nil {
		return false
	}
	entry, ok := m.config.Plugins[pluginID]
	return ok && entry.Enabled
}

// SetPluginEnabled 设置插件启用状态
func (m *AppConfigManager) SetPluginEnabled(pluginID string, enabled bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.config == nil {
		m.config = m.newDefaultConfig()
	}
	entry := m.config.Plugins[pluginID]
	entry.Enabled = enabled
	if entry.PluginDir == "" {
		entry.PluginDir = filepath.Join("plugins", pluginID)
	}
	if entry.InstalledAt == "" {
		entry.InstalledAt = time.Now().Format(time.RFC3339)
	}
	m.config.Plugins[pluginID] = entry
}

// RegisterPlugin 注册插件安装信息
func (m *AppConfigManager) RegisterPlugin(pluginID, pluginDir, version string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.config == nil {
		m.config = m.newDefaultConfig()
	}
	if pluginDir == "" {
		pluginDir = filepath.Join("plugins", pluginID)
	}
	m.config.Plugins[pluginID] = PluginEntry{
		Enabled:     false,
		Version:     version,
		InstalledAt: time.Now().Format(time.RFC3339),
		PluginDir:   pluginDir,
		Status:      "installed",
	}
}

// UnregisterPlugin 注销插件（删除 Plugins 注册与 API Key 并立即持久化，2-11）
func (m *AppConfigManager) UnregisterPlugin(pluginID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.config == nil {
		return nil
	}
	delete(m.config.Plugins, pluginID)
	delete(m.config.APIKeys, pluginID)
	return m.saveFileUnsafe(m.configPath, m.config)
}

// Reconcile 启动时自动修复：核对注册表与物理目录的一致性
// pluginsDir 为插件根目录（如 appDataRoot/plugins/）
// 返回修复报告
func (m *AppConfigManager) Reconcile(pluginsDir string) *ReconcileReport {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.config == nil {
		m.config = m.newDefaultConfig()
	}

	report := &ReconcileReport{
		Removed:  []string{},
		Added:    []string{},
		Marked:   []string{},
		Replayed: []string{},
	}

	// 1. 检查注册表中的插件：目录是否存在
	for pluginID, entry := range m.config.Plugins {
		pluginPath := filepath.Join(pluginsDir, pluginID)
		if _, err := os.Stat(pluginPath); os.IsNotExist(err) {
			// 物理目录不存在 → 标记为 missing
			if entry.Status == "installed" {
				entry.Status = "missing"
				m.config.Plugins[pluginID] = entry
				report.Marked = append(report.Marked, pluginID)
				m.logger.Warnf("[AppConfig] Plugin %s directory missing, marked as 'missing'", pluginID)
			}
		} else if _, err := os.Stat(filepath.Join(pluginPath, "plugin.json")); os.IsNotExist(err) {
			// 目录存在但无 plugin.json → 幽灵条目（如模板目录 pkg 被误补录），直接清理
			delete(m.config.Plugins, pluginID)
			delete(m.config.APIKeys, pluginID)
			report.Removed = append(report.Removed, pluginID)
			m.logger.Warnf("[AppConfig] Plugin %s has no plugin.json, removed ghost entry", pluginID)
		} else {
			// 物理目录存在 → 恢复状态
			if entry.Status == "missing" {
				entry.Status = "installed"
				m.config.Plugins[pluginID] = entry
				report.Replayed = append(report.Replayed, pluginID)
				m.logger.Infof("[AppConfig] Plugin %s directory restored, marked as 'installed'", pluginID)
			}
		}
	}

	// 2. 扫描物理目录：是否存在注册表中没有的插件
	entries, err := os.ReadDir(pluginsDir)
	if err == nil {
		for _, dirEntry := range entries {
			if !dirEntry.IsDir() {
				continue
			}
			pluginID := dirEntry.Name()
			// 仅将含 plugin.json 的目录识别为插件，避免把模板/临时目录误补录进注册表
			if _, err := os.Stat(filepath.Join(pluginsDir, pluginID, "plugin.json")); os.IsNotExist(err) {
				continue
			}
			if _, ok := m.config.Plugins[pluginID]; !ok {
				// 目录存在但注册表没有 → 补录
				m.config.Plugins[pluginID] = PluginEntry{
					Enabled:     false,
					Version:     "",
					InstalledAt: time.Now().Format(time.RFC3339),
					PluginDir:   filepath.Join("plugins", pluginID),
					Status:      "installed",
				}
				report.Added = append(report.Added, pluginID)
				m.logger.Infof("[AppConfig] Plugin %s found on disk, registered in app_config", pluginID)
			}
		}
	}

	// 3. 清理孤立的 API Key（插件已注销但 Key 残留）
	for pluginID := range m.config.APIKeys {
		if _, ok := m.config.Plugins[pluginID]; !ok {
			delete(m.config.APIKeys, pluginID)
			report.Removed = append(report.Removed, pluginID+"_api_keys")
			m.logger.Infof("[AppConfig] Cleaned orphan API keys for %s", pluginID)
		}
	}

	return report
}

// ReconcileReport 修复报告
type ReconcileReport struct {
	Removed  []string // 清理的孤立数据
	Added    []string // 补录的插件
	Marked   []string // 标记为 missing 的插件
	Replayed []string // 恢复为 installed 的插件
}

// IsEmpty 检查修复报告是否为空（无变化）
func (r *ReconcileReport) IsEmpty() bool {
	return len(r.Removed) == 0 && len(r.Added) == 0 && len(r.Marked) == 0 && len(r.Replayed) == 0
}

// Summary 返回修复报告摘要
func (r *ReconcileReport) Summary() string {
	if r.IsEmpty() {
		return "no changes"
	}
	parts := []string{}
	if len(r.Added) > 0 {
		parts = append(parts, fmt.Sprintf("+%d registered", len(r.Added)))
	}
	if len(r.Marked) > 0 {
		parts = append(parts, fmt.Sprintf("!%d missing", len(r.Marked)))
	}
	if len(r.Replayed) > 0 {
		parts = append(parts, fmt.Sprintf("~%d restored", len(r.Replayed)))
	}
	if len(r.Removed) > 0 {
		parts = append(parts, fmt.Sprintf("-%d cleaned", len(r.Removed)))
	}
	result := ""
	for i, p := range parts {
		if i > 0 {
			result += ", "
		}
		result += p
	}
	return result
}

// HasPlugin 检查插件是否已注册
func (m *AppConfigManager) HasPlugin(pluginID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.config == nil {
		return false
	}
	_, ok := m.config.Plugins[pluginID]
	return ok
}

// GetAPIKey 获取解密后的 API Key
func (m *AppConfigManager) GetAPIKey(pluginID, keyName string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.config == nil {
		return ""
	}
	keys, ok := m.config.APIKeys[pluginID]
	if !ok {
		return ""
	}
	encrypted, ok := keys[keyName]
	if !ok || encrypted == "" {
		return ""
	}
	return utils.Decrypt(encrypted)
}

// GetEncryptedAPIKey 获取加密后的 API Key（用于前端脱敏显示）
func (m *AppConfigManager) GetEncryptedAPIKey(pluginID, keyName string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.config == nil {
		return ""
	}
	keys, ok := m.config.APIKeys[pluginID]
	if !ok {
		return ""
	}
	return keys[keyName]
}

// SetAPIKey 加密存储 API Key（自动检测避免双重加密）
func (m *AppConfigManager) SetAPIKey(pluginID, keyName, value string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.config == nil {
		m.config = m.newDefaultConfig()
	}
	if m.config.APIKeys == nil {
		m.config.APIKeys = make(map[string]APIKeySet)
	}
	if m.config.APIKeys[pluginID] == nil {
		m.config.APIKeys[pluginID] = make(APIKeySet)
	}
	// 避免双重加密：如果值已经是加密格式，直接存储
	if utils.IsEncrypted(value) {
		m.config.APIKeys[pluginID][keyName] = value
	} else {
		m.config.APIKeys[pluginID][keyName] = utils.Encrypt(value)
	}
}

// HasAPIKey 检查是否已配置 API Key
func (m *AppConfigManager) HasAPIKey(pluginID, keyName string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.config == nil {
		return false
	}
	keys, ok := m.config.APIKeys[pluginID]
	if !ok {
		return false
	}
	v, ok := keys[keyName]
	return ok && v != ""
}

// IsMigrated 检查是否已完成迁移
func (m *AppConfigManager) IsMigrated() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.config != nil && m.config.Migrated
}

// SetMigrated 标记迁移完成
func (m *AppConfigManager) SetMigrated() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.config == nil {
		m.config = m.newDefaultConfig()
	}
	m.config.Migrated = true
}

// ==================== 内部方法 ====================

func (m *AppConfigManager) newDefaultConfig() *AppConfig {
	return &AppConfig{
		Version:        configSchemaVersion,
		Migrated:       false,
		MarketplaceURL: "https://chajian.hechugui.top",
		Plugins:        make(map[string]PluginEntry),
		APIKeys:        make(map[string]APIKeySet),
	}
}

func (m *AppConfigManager) loadFile(path string) (*AppConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read file: %w", err)
	}

	var cfg AppConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("unmarshal: %w", err)
	}

	// 确保 map 已初始化
	if cfg.Plugins == nil {
		cfg.Plugins = make(map[string]PluginEntry)
	}
	if cfg.APIKeys == nil {
		cfg.APIKeys = make(map[string]APIKeySet)
	}

	return &cfg, nil
}

func (m *AppConfigManager) saveFileUnsafe(path string, cfg *AppConfig) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}

	// 原子写入：先写临时文件，再重命名
	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0644); err != nil {
		return fmt.Errorf("write tmp: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		os.Remove(tmpPath) // 清理临时文件
		return fmt.Errorf("rename: %w", err)
	}
	return nil
}

func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0644)
}
