package plugin

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/config"
	"github.com/a508729728-maker/trace-local-ai/internal/event"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin/embedrules"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// PluginContext 插件统一中间层上下文
type PluginContext struct {
	pluginID        string
	pluginsDir      string
	manager         *Manager
	logger          *utils.Logger
	ownsLogger      bool // 标记 logger 是否由本上下文创建持有（Close 时关闭文件句柄）
	modelDir        string
	configDir       string
	cacheDir        string
	logDir          string
	configMu        sync.RWMutex             // 保护配置并发写入，防止 plugin.json 被截断或写坏
	cacheMu         sync.RWMutex             // 保护向量数据缓存（Phase 1 消费与 RPC 回填可能并发）
	appCfgMgr       *config.AppConfigManager // 全局配置管理器（权威数据源，仅主进程侧注入）
	vectorFiles     []VectorFileEntry        // 向量索引文件列表（缓存，由 GetVectorData 填充）
	searchKeywords  []string                 // 搜索关键词（缓存，由 GetVectorData 填充）
	indexScope      []string                 // 索引范围（目录白名单；空=不限制，由插件按配置注入）
	parentRPCClient *ParentRPCClient         // 父进程 RPC 客户端（远程模式下子进程主动拉取数据）
}

// PluginContextDTO 用于 RPC 序列化的上下文数据传输对象。
// 仅承载静态身份/目录信息；动态数据（向量文件、媒体清单、全局配置）一律由
// 子进程经双向 RPC 向主进程按需拉取，避免时序依赖与 DTO 膨胀。
type PluginContextDTO struct {
	PluginID   string `json:"plugin_id"`
	PluginsDir string `json:"plugins_dir"`
	ModelDir   string `json:"model_dir"`
	ConfigDir  string `json:"config_dir"`
	CacheDir   string `json:"cache_dir"`
	LogDir     string `json:"log_dir"`
}

// VectorFileEntry 向量索引文件条目（用于主进程→子进程传递文件列表）。
// Name/Priority 带 omitempty：主进程侧恒不填（Name 可由 Path 推导、Priority 恒 0
// 且插件侧会立即重算），序列化时跳过这两个字段可省 ~25% 传输字节（86 万条场景显著）。
type VectorFileEntry struct {
	Path     string `json:"path"`
	Name     string `json:"name,omitempty"`
	Priority int    `json:"priority,omitempty"`
}

// NewPluginContext 在 Manager 侧创建插件上下文（自动创建标准子目录 + 注入 Logger）
func NewPluginContext(pluginsDir, pluginID string, manager *Manager) *PluginContext {
	configDir := filepath.Join(pluginsDir, pluginID, "plugin_config")
	cacheDir := filepath.Join(pluginsDir, pluginID, "runtime_cache")
	logDir := filepath.Join(cacheDir, "logs")

	os.MkdirAll(configDir, 0755)
	os.MkdirAll(logDir, 0755)

	logger := utils.NewLoggerWithDirAndRetention(logDir, 90)

	// 模型目录外置（阶段 3）：放在应用数据区，插件升级/卸载不会把已下载模型一起删掉；
	// 旧版本的 <plugins>/<id>/model[_clip] 首次启动自动迁移，迁移失败则回退旧目录。
	modelDir := resolveModelDir(utils.GetAppDataRoot(), pluginsDir, pluginID, logger)
	os.MkdirAll(modelDir, 0755)

	// 从 Manager 获取全局配置管理器
	var appCfgMgr *config.AppConfigManager
	if manager != nil {
		cfgMgr := manager.GetConfigManager()
		if cfgMgr != nil {
			appCfgMgr = cfgMgr.GetAppConfigManager()
		}
	}

	return &PluginContext{
		pluginID:   pluginID,
		pluginsDir: pluginsDir,
		manager:    manager,
		logger:     logger,
		ownsLogger: true,
		modelDir:   modelDir,
		configDir:  configDir,
		cacheDir:   cacheDir,
		logDir:     logDir,
		appCfgMgr:  appCfgMgr,
	}
}

// resolveModelDir 解析模型目录：优先 <root>/models/<pluginID>（外置、跨插件升级保留）。
// 旧路径 <pluginsDir>/<pluginID>/model[_clip] 有模型时搬迁过去；任一步失败即回退旧路径，
// 保证"绝不因外置导致已下载模型失效"。
func resolveModelDir(root, pluginsDir, pluginID string, logger *utils.Logger) string {
	legacyModel := filepath.Join(pluginsDir, pluginID, "model")
	externalModel := filepath.Join(root, "models", pluginID)
	legacyClip := legacyModel + "_clip"
	externalClip := externalModel + "_clip"

	pairs := []struct{ src, dst string }{
		{legacyModel, externalModel},
		{legacyClip, externalClip},
	}
	if !dirHasEntries(legacyModel) && !dirHasEntries(legacyClip) {
		return externalModel // 旧目录无模型（或从未下载）：直接用外置目录
	}
	if dirHasEntries(externalModel) {
		return externalModel // 已迁移过：外置目录为准，旧目录仅残留
	}
	for _, p := range pairs {
		if !dirHasEntries(p.src) {
			continue
		}
		if err := moveDir(p.src, p.dst); err != nil {
			logger.Warnf("[PluginContext] Model dir migration %s -> %s failed, keep legacy path: %v", p.src, p.dst, err)
			return legacyModel
		}
		logger.Infof("[PluginContext] Model dir migrated: %s -> %s", p.src, p.dst)
	}
	if err := os.MkdirAll(externalModel, 0755); err != nil {
		logger.Warnf("[PluginContext] Create model dir %s failed, keep legacy path: %v", externalModel, err)
		return legacyModel
	}
	return externalModel
}

// dirHasEntries 目录存在且含至少一个条目（空目录视为"无内容"，避免旧代码预建的空 model 目录阻止外置）
func dirHasEntries(dir string) bool {
	entries, err := os.ReadDir(dir)
	return err == nil && len(entries) > 0
}

// moveDir 整目录搬迁：先尝试 rename（同卷零拷贝），跨卷/占用时退化为递归复制 + 删源。
func moveDir(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	if err := copyDirTree(src, dst); err != nil {
		return err
	}
	os.RemoveAll(src) // 删源失败不影响结果（下次启动以外置目录为准）
	return nil
}

// copyDirTree 递归复制目录（rename 跨卷失败时的兜底）。
func copyDirTree(src, dst string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0755); err != nil {
		return err
	}
	for _, e := range entries {
		s := filepath.Join(src, e.Name())
		d := filepath.Join(dst, e.Name())
		if e.IsDir() {
			if err := copyDirTree(s, d); err != nil {
				return err
			}
			continue
		}
		data, err := os.ReadFile(s)
		if err != nil {
			return err
		}
		if err := os.WriteFile(d, data, 0644); err != nil {
			return err
		}
	}
	return nil
}

// NewPluginContextFromDTO 在 Host 子进程侧从 DTO 重建上下文（目录已由 Manager 侧创建，此处仅重建对象）。
// 注意：子进程侧 manager/appCfgMgr 均为 nil，全局配置须经 ParentRPCClient 向主进程拉取
// （见 GetGlobalLLMConfig）；不得让子进程直读主程序配置文件，以维持单一权威数据源。
func NewPluginContextFromDTO(dto *PluginContextDTO) *PluginContext {
	logger := utils.NewLoggerWithDirAndRetention(dto.LogDir, 90)

	return &PluginContext{
		pluginID:   dto.PluginID,
		pluginsDir: dto.PluginsDir,
		manager:    nil,
		logger:     logger,
		ownsLogger: true,
		modelDir:   dto.ModelDir,
		configDir:  dto.ConfigDir,
		cacheDir:   dto.CacheDir,
		logDir:     dto.LogDir,
	}
}

// ToDTO 将上下文转换为 DTO（用于 RPC 序列化）
func (c *PluginContext) ToDTO() *PluginContextDTO {
	return &PluginContextDTO{
		PluginID:   c.pluginID,
		PluginsDir: c.pluginsDir,
		ModelDir:   c.modelDir,
		ConfigDir:  c.configDir,
		CacheDir:   c.cacheDir,
		LogDir:     c.logDir,
	}
}

// PluginID 返回插件 ID
func (c *PluginContext) PluginID() string {
	return c.pluginID
}

// Logger 返回框架注入的日志器
func (c *PluginContext) Logger() *utils.Logger {
	return c.logger
}

// SetLogger 设置共享日志器（用于将插件日志桥接到主程序日志）
// 若原 logger 由本上下文创建持有，先关闭其文件句柄，避免 Windows 文件锁泄漏
func (c *PluginContext) SetLogger(logger *utils.Logger) {
	if c.ownsLogger && c.logger != nil && c.logger != logger {
		c.logger.Close()
	}
	c.logger = logger
	c.ownsLogger = false // 外部注入的 logger 生命周期由外部管理
}

// Close 释放上下文持有的资源（关闭日志文件句柄，防止 Windows 文件锁）
// 在插件卸载路径中调用；外部注入的 logger（SetLogger）不受影响
func (c *PluginContext) Close() {
	if c.ownsLogger && c.logger != nil {
		c.logger.Close()
	}
	c.ownsLogger = false
}

// Manager 返回插件管理器
func (c *PluginContext) Manager() *Manager {
	return c.manager
}

// GetPluginsDir 返回插件根目录路径（用于读取/写入独立配置文件）
func (c *PluginContext) GetPluginsDir() string {
	return c.pluginsDir
}

// GetPluginDir 返回当前插件自身目录（pluginsDir/<注册ID>）。
// 商城安装后注册 ID 是商店行 id（如 "4"），不能再按工厂 id（如 "vector"）拼路径，
// 否则会命中历史残留目录，读不到本插件的内置模型/运行时文件。
func (c *PluginContext) GetPluginDir() string {
	return filepath.Join(c.pluginsDir, c.pluginID)
}

// GetModelDir 返回模型文件目录
func (c *PluginContext) GetModelDir() string {
	return c.modelDir
}

// GetConfigDir 返回插件私有配置目录
func (c *PluginContext) GetConfigDir() string {
	return c.configDir
}

// GetCacheDir 返回运行时缓存目录
func (c *PluginContext) GetCacheDir() string {
	return c.cacheDir
}

// GetLogDir 返回日志目录
func (c *PluginContext) GetLogDir() string {
	return c.logDir
}

// EnsureDir 确保指定子目录存在
func (c *PluginContext) EnsureDir(subDir string) (string, error) {
	path := filepath.Join(c.pluginsDir, c.pluginID, subDir)
	if err := os.MkdirAll(path, 0755); err != nil {
		return "", fmt.Errorf("ensure directory %s: %w", subDir, err)
	}
	return path, nil
}

// ErrorResponse 生成标准错误响应 JSON
func (c *PluginContext) ErrorResponse(err error, event string) []byte {
	response := map[string]interface{}{
		"error":     err.Error(),
		"event":     event,
		"plugin_id": c.pluginID,
		"timestamp": time.Now().Format(time.RFC3339),
	}
	data, _ := json.Marshal(response)
	return data
}

// SavePluginConfig 持久化插件运行时配置到 plugin.json（写锁保护，防止并发竞态）
// 同时将 API Key 同步到全局配置 data/app_config.json
// 远程插件模式（manager==nil）时自动回退到直接文件 I/O，确保配置不丢失
func (c *PluginContext) SavePluginConfig(config map[string]interface{}) error {
	c.configMu.Lock()
	defer c.configMu.Unlock()

	// 远程插件模式：manager 不可用，直接操作 plugin.json 文件
	if c.manager == nil {
		return c.savePluginConfigDirect(config)
	}

	cfgMgr := c.manager.GetConfigManager()
	if cfgMgr == nil {
		return fmt.Errorf("config manager not available")
	}
	cfg, ok := cfgMgr.GetConfig(c.pluginID)
	if !ok {
		loaded, loadErr := cfgMgr.LoadConfig(c.pluginID)
		if loadErr == nil && loaded != nil {
			cfg = loaded
		} else {
			c.Logger().Warnf("[PluginContext] Config not found in memory for %s, creating new (this may indicate a persistence issue)", c.pluginID)
			cfg = &PluginConfigFile{
				ID:     c.pluginID,
				Config: make(map[string]interface{}),
			}
		}
	}

	// 分离 API Key 和普通配置
	for k, v := range config {
		cfg.Config[k] = v
		// 如果是 API Key 字段，同步到全局配置
		for _, keyField := range APIKeyFields {
			if k == keyField {
				if strVal, ok := v.(string); ok && strVal != "" {
					// 值可能已经是加密的（enc: 前缀），全局配置中直接存储
					if c.appCfgMgr != nil {
						c.appCfgMgr.SetAPIKey(c.pluginID, keyField, strVal)
						c.Logger().Debugf("[PluginContext] Synced %s.%s to app_config.json", c.pluginID, keyField)
					}
				}
				break
			}
		}
	}

	// 保存 plugin.json（2-16：API Key 已同步至 data/app_config.json 权威数据源，
	// 从 plugin.json 中剥离 API Key 字段实现单一数据源收敛，避免密钥冗余落盘；
	// 若全局配置管理器不可用则保留原样，防止密钥丢失）
	if c.appCfgMgr != nil {
		toSave := *cfg
		toSave.Config = StripAPIKeys(cfg.Config)
		if err := cfgMgr.Save(&toSave); err != nil {
			return err
		}
	} else {
		if err := cfgMgr.Save(cfg); err != nil {
			return err
		}
	}

	// 保存全局配置
	if c.appCfgMgr != nil {
		if err := c.appCfgMgr.Save(); err != nil {
			c.Logger().Warnf("[PluginContext] Failed to save app_config: %v", err)
		}
	}

	return nil
}

// savePluginConfigDirect 远程插件模式下直接读写 plugin.json 文件
// 无需 Manager，直接操作文件系统，确保配置不丢失
func (c *PluginContext) savePluginConfigDirect(config map[string]interface{}) error {
	configPath := filepath.Join(c.pluginsDir, c.pluginID, "plugin.json")

	// 读取现有配置
	var cfg PluginConfigFile
	data, err := os.ReadFile(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			// 文件不存在，创建新配置
			cfg = PluginConfigFile{
				ID:     c.pluginID,
				Config: make(map[string]interface{}),
			}
		} else {
			return fmt.Errorf("read plugin.json: %w", err)
		}
	} else {
		// 剥离 UTF-8 BOM
		data = stripBOM(data)
		if err := json.Unmarshal(data, &cfg); err != nil {
			c.Logger().Warnf("[PluginContext] Failed to unmarshal plugin.json, creating new: %v", err)
			cfg = PluginConfigFile{
				ID:     c.pluginID,
				Config: make(map[string]interface{}),
			}
		}
	}

	// 确保 Config map 已初始化
	if cfg.Config == nil {
		cfg.Config = make(map[string]interface{})
	}

	// 合并配置
	for k, v := range config {
		cfg.Config[k] = v
	}

	// 写入文件（原子写入：tmp + rename，防止进程崩溃导致文件损坏）
	newData, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal plugin.json: %w", err)
	}

	tmpPath := configPath + ".tmp"
	if err := os.WriteFile(tmpPath, newData, 0644); err != nil {
		return fmt.Errorf("write tmp plugin.json: %w", err)
	}
	if err := os.Rename(tmpPath, configPath); err != nil {
		return fmt.Errorf("rename tmp to plugin.json: %w", err)
	}

	c.Logger().Info("[PluginContext] Config saved directly to plugin.json (remote mode)")
	return nil
}

// GetAPIKey 从全局配置获取解密后的 API Key（本地模式；远程模式读不到全局 Key，
// 由插件自身的 plugin.json 配置兜底，见 vector.getAPIKey）
func (c *PluginContext) GetAPIKey(keyName string) string {
	if c.appCfgMgr == nil {
		return ""
	}
	return c.appCfgMgr.GetAPIKey(c.pluginID, keyName)
}

// GetEncryptedAPIKey 从全局配置获取加密后的 API Key（用于前端脱敏显示）
func (c *PluginContext) GetEncryptedAPIKey(keyName string) string {
	if c.appCfgMgr == nil {
		return ""
	}
	return c.appCfgMgr.GetEncryptedAPIKey(c.pluginID, keyName)
}

// HasAPIKey 检查全局配置中是否已配置指定 API Key
func (c *PluginContext) HasAPIKey(keyName string) bool {
	if c.appCfgMgr == nil {
		return false
	}
	return c.appCfgMgr.HasAPIKey(c.pluginID, keyName)
}

// GetAppConfigManager 获取全局配置管理器（仅主进程侧可用；远程子进程返回 nil）
func (c *PluginContext) GetAppConfigManager() *config.AppConfigManager {
	return c.appCfgMgr
}

// ListGlobalLLMConfigs 获取设置页「大模型」配置列表与默认模型 ID。
// 远程模式经父进程 RPC 拉取（主进程为唯一权威数据源，设置页保存后插件即时可见）；
// 本地模式直读 AppConfigManager。失败/未配置返回 (nil, "")，由调用方降级处理，
// 绝不影响插件其它功能。
func (c *PluginContext) ListGlobalLLMConfigs() ([]LLMConfigEntry, string) {
	if c.parentRPCClient != nil {
		configs, defaultID, err := c.parentRPCClient.GetLLMConfigs()
		if err != nil {
			c.logger.Warnf("[PluginContext] Failed to pull LLM configs from parent RPC: %v", err)
			return nil, ""
		}
		return configs, defaultID
	}
	if c.appCfgMgr == nil {
		return nil, ""
	}
	settings := c.appCfgMgr.GetLLMConfigs()
	configs := make([]LLMConfigEntry, 0, len(settings))
	for _, st := range settings {
		configs = append(configs, LLMConfigEntry{
			ID:       st.ID,
			Name:     st.Name,
			Provider: st.Provider,
			APIKey:   st.APIKey,
			BaseURL:  st.BaseURL,
			Model:    st.Model,
		})
	}
	return configs, c.appCfgMgr.GetDefaultLLMID()
}

// FindGlobalLLMConfig 按 ID 精确查找全局大模型配置（无回退，用于校验用户所选引用是否有效）
func (c *PluginContext) FindGlobalLLMConfig(id string) *LLMConfigEntry {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	configs, _ := c.ListGlobalLLMConfigs()
	for i := range configs {
		if configs[i].ID == id {
			return &configs[i]
		}
	}
	return nil
}

// GetGlobalLLMConfig 按 ID 解析全局大模型配置：未命中时回退默认模型，再回退首条。
// 与设置页「大模型」的选择语义一致（消费方持有 llm_id 引用，失效即回退默认）。
func (c *PluginContext) GetGlobalLLMConfig(id string) *LLMConfigEntry {
	configs, defaultID := c.ListGlobalLLMConfigs()
	if len(configs) == 0 {
		return nil
	}
	if id = strings.TrimSpace(id); id != "" {
		for i := range configs {
			if configs[i].ID == id {
				return &configs[i]
			}
		}
	}
	if defaultID != "" {
		for i := range configs {
			if configs[i].ID == defaultID {
				return &configs[i]
			}
		}
	}
	return &configs[0]
}

// GetLLMFailoverEnabled 读取设置页「多模型自动容灾」开关。
// 远程模式经父进程 RPC 拉取，本地模式直读 AppConfigManager；
// 读取失败按关闭处理（容灾属增强能力，不可影响既有单模型对话）。
func (c *PluginContext) GetLLMFailoverEnabled() bool {
	if c.parentRPCClient != nil {
		enabled, err := c.parentRPCClient.GetLLMFailoverSettings()
		if err != nil {
			c.logger.Warnf("[PluginContext] Failed to pull LLM failover settings from parent RPC: %v", err)
			return false
		}
		return enabled
	}
	if c.appCfgMgr == nil {
		return false
	}
	return c.appCfgMgr.GetAutoFailoverLLM()
}

// OCRImageLocal 请求主进程识别本机图片文字：本地 PaddleOCR 优先，未就绪自动回退云端。
// 用于扫描版 PDF 正文提取（离线免费；主程序未注入本地 OCR 时由 RPC 层回退云端）。
func (c *PluginContext) OCRImageLocal(imagePath string) (string, error) {
	if c.parentRPCClient == nil {
		return "", fmt.Errorf("parent rpc unavailable")
	}
	return c.parentRPCClient.AIOCRImageLocal(imagePath)
}

// GetGlobalOCRModel 获取设置页「OCR 模型」配置（云端图片文字识别）。
// 远程模式经父进程 RPC 拉取，本地模式直读 AppConfigManager；
// 失败/未配置返回 nil，由调用方降级处理（如回退本地 OCR），绝不 panic。
func (c *PluginContext) GetGlobalOCRModel() *OCRModelConfig {
	if c.parentRPCClient != nil {
		ocr, _, err := c.parentRPCClient.GetOCRModelSettings()
		if err != nil {
			c.logger.Warnf("[PluginContext] Failed to pull OCR/Rerank settings from parent RPC: %v", err)
			return nil
		}
		return ocr
	}
	if c.appCfgMgr == nil {
		return nil
	}
	st := c.appCfgMgr.GetOCRModel()
	if st == nil {
		return nil
	}
	return &OCRModelConfig{
		Provider: st.Provider,
		APIKey:   st.APIKey,
		BaseURL:  st.BaseURL,
		Model:    st.Model,
	}
}

// GetGlobalRerankModel 获取设置页「重排模型」配置。
// 远程模式经父进程 RPC 拉取，本地模式直读 AppConfigManager；
// 失败/未配置返回 nil，由调用方降级为原始相似度排序。
func (c *PluginContext) GetGlobalRerankModel() *RerankModelConfig {
	if c.parentRPCClient != nil {
		_, rerank, err := c.parentRPCClient.GetOCRModelSettings()
		if err != nil {
			c.logger.Warnf("[PluginContext] Failed to pull OCR/Rerank settings from parent RPC: %v", err)
			return nil
		}
		return rerank
	}
	if c.appCfgMgr == nil {
		return nil
	}
	st := c.appCfgMgr.GetRerankModel()
	if st == nil {
		return nil
	}
	return &RerankModelConfig{
		Enabled:  st.Enabled,
		Provider: st.Provider,
		APIKey:   st.APIKey,
		BaseURL:  st.BaseURL,
		Model:    st.Model,
		TopN:     st.TopN,
	}
}

// SetVectorData 设置向量索引文件列表和搜索关键词（兼容旧测试，新代码请使用 GetVectorData 拉取模式）
func (c *PluginContext) SetVectorData(files []VectorFileEntry, keywords []string) {
	c.cacheMu.Lock()
	c.vectorFiles = files
	c.searchKeywords = keywords
	c.cacheMu.Unlock()
}

// SetParentRPCClient 设置父进程 RPC 客户端（子进程侧，用于主动拉取数据）
func (c *PluginContext) SetParentRPCClient(client *ParentRPCClient) {
	c.parentRPCClient = client
}

// SetIndexScope 设置索引范围（目录白名单）。由插件在配置加载/变更时注入；
// 远程模式下随 RPC 请求下发，主进程据此在遍历阶段前置过滤；本地模式直接过滤遍历结果。
// 传 nil / 空表示不限制（保持既有全量索引行为）。
func (c *PluginContext) SetIndexScope(dirs []string) {
	c.cacheMu.Lock()
	c.indexScope = dirs
	c.cacheMu.Unlock()
}

// IndexScope 返回当前索引范围（目录白名单；空表示不限制）。
func (c *PluginContext) IndexScope() []string {
	c.cacheMu.RLock()
	defer c.cacheMu.RUnlock()
	if len(c.indexScope) == 0 {
		return nil
	}
	out := make([]string, len(c.indexScope))
	copy(out, c.indexScope)
	return out
}

// GetVectorData 获取向量索引文件列表和搜索关键词（核心拉取逻辑）
// 远程模式：通过 ParentRPCClient 从主进程拉取最新数据
// 本地模式：直接通过 Manager 遍历文件
// 降级：返回缓存数据
func (c *PluginContext) GetVectorData() ([]VectorFileEntry, []string) {
	// 远程模式：通过父进程 RPC 拉取（索引范围随请求下发，主进程侧前置过滤）
	if c.parentRPCClient != nil {
		files, keywords, err := c.parentRPCClient.GetVectorData(c.IndexScope())
		if err != nil {
			c.logger.Warnf("[PluginContext] Failed to pull vector data from parent RPC: %v", err)
			c.cacheMu.RLock()
			defer c.cacheMu.RUnlock()
			return c.vectorFiles, c.searchKeywords
		}
		c.cacheMu.Lock()
		c.vectorFiles = files
		c.searchKeywords = keywords
		c.cacheMu.Unlock()
		return files, keywords
	}
	// 本地模式：直接通过 Manager 遍历（索引范围在此先行过滤，插件侧仍有兜底复核）
	if c.manager != nil {
		var files []VectorFileEntry
		scope := embedrules.CompileScope(c.IndexScope())
		if err := c.manager.IterateAllFiles(func(path string, name string) error {
			if !scope.Contains(path) {
				return nil
			}
			files = append(files, VectorFileEntry{Path: path, Name: name, Priority: 0})
			return nil
		}); err != nil {
			c.logger.Warnf("[PluginContext] Failed to iterate files: %v", err)
		}
		keywords, _ := c.manager.GetSearchHistory(50)
		c.cacheMu.Lock()
		c.vectorFiles = files
		c.searchKeywords = keywords
		c.cacheMu.Unlock()
		return files, keywords
	}
	// 降级：返回缓存
	c.cacheMu.RLock()
	defer c.cacheMu.RUnlock()
	return c.vectorFiles, c.searchKeywords
}

// GetVectorDataPair 一次性拉取"文件列表 + 搜索关键词"（P0-2）。
// Phase 1 必须用它替代 GetVectorFiles()+GetSearchKeywords()：后者各自触发一次
// 全量拉取，7.7 万条清单会被重复 RPC 拉取两遍（多一次内存峰值与数据时序不一致）。
func (c *PluginContext) GetVectorDataPair() ([]VectorFileEntry, []string) {
	return c.GetVectorData()
}

// GetHotFiles 拉取主程序权威热清单（冷热分离阶段一）。
// 远程模式走父进程 RPC；本地模式直接走 Manager；失败/未启用返回 nil，
// 调用方按旧的 mtime + 搜索历史逻辑判定热区，功能不因热度不可用而受影响。
func (c *PluginContext) GetHotFiles(limit int, quantile float64) []HotFileItem {
	if c.parentRPCClient != nil {
		items, err := c.parentRPCClient.GetHotFiles(limit, quantile)
		if err != nil {
			c.logger.Warnf("[PluginContext] Failed to pull hot files from parent RPC: %v", err)
			return nil
		}
		return items
	}
	if c.manager != nil {
		return c.manager.GetHotFiles(limit, quantile)
	}
	return nil
}

// GetVectorFiles 获取向量索引文件列表（触发 GetVectorData 拉取）
func (c *PluginContext) GetVectorFiles() []VectorFileEntry {
	files, _ := c.GetVectorData()
	return files
}

// SetVectorFiles 注入向量索引文件列表（远程模式由主进程 RPC 设置；测试直接调用）
func (c *PluginContext) SetVectorFiles(files []VectorFileEntry) {
	c.cacheMu.Lock()
	c.vectorFiles = files
	c.cacheMu.Unlock()
}

// GetSearchKeywords 获取搜索关键词（触发 GetVectorData 拉取，已缓存）
func (c *PluginContext) GetSearchKeywords() []string {
	_, keywords := c.GetVectorData()
	return keywords
}

// ClearVectorCache 释放向量文件列表缓存（86 万条路径常驻可达 200MB+）。
// 插件侧 Phase 1 消费完毕后调用，避免大列表在整个插件生命周期内驻留内存。
// 下次 GetVectorFiles 会重新拉取（远程模式本就每次全量重拉，无语义差异）。
func (c *PluginContext) ClearVectorCache() {
	c.cacheMu.Lock()
	c.vectorFiles = nil
	c.cacheMu.Unlock()
}

// GetMediaFiles 拉取主程序权威媒体文件清单（全息媒体库冷启动数据源）。
// 远程模式走父进程 RPC（主进程侧完成媒体过滤）；本地模式直接遍历 Manager。
func (c *PluginContext) GetMediaFiles() ([]MediaFileEntry, error) {
	if c.parentRPCClient != nil {
		return c.parentRPCClient.GetMediaFiles()
	}
	if c.manager != nil {
		var files []MediaFileEntry
		err := c.manager.IterateAllFileInfo(func(fi model.FileInfo) error {
			if fi.IsDirectory {
				return nil
			}
			kind := MediaKindOf(fi.Extension)
			if kind == "" {
				return nil
			}
			files = append(files, MediaFileEntry{
				Path:    fi.Path,
				Name:    fi.Name,
				Size:    fi.Size,
				ModTime: fi.ModifiedTime,
				Ext:     fi.Extension,
				Kind:    string(kind),
			})
			return nil
		})
		if err != nil {
			return nil, err
		}
		return files, nil
	}
	return nil, fmt.Errorf("no media file source available")
}

// TriggerHook 触发兄弟插件钩子。进程隔离下经父进程 RPC 转发（主进程 HookManager 统一路由、
// 复用白名单与熔断）；同进程模式下直接走 Manager。
func (c *PluginContext) TriggerHook(event string, params []byte) ([]byte, error) {
	if c.parentRPCClient != nil {
		return c.parentRPCClient.TriggerHook(event, params)
	}
	if c.manager != nil {
		return c.manager.TriggerHook(event, params), nil
	}
	return nil, fmt.Errorf("no hook transport available for event %s", event)
}

// PushFileChunks 上报切片正文到主程序切片库（大文件流水线 P0 §3.2）。
// 远程模式走 ParentRPC（插件进程不直写主程序 SQLite）；同进程模式经 Manager 注入的写入端。
// 两条通道都不可用时返回错误，由调用方按「可选能力缺失」只告警，不阻断向量索引。
func (c *PluginContext) PushFileChunks(fileID, path string, chunks []model.ChunkRecord) error {
	if len(chunks) == 0 {
		return nil
	}
	if c.parentRPCClient != nil {
		return c.parentRPCClient.PushFileChunks(fileID, path, chunks)
	}
	if c.manager != nil {
		return c.manager.PublishFileChunks(event.VectorChunksEvent{
			FileID: fileID,
			Path:   path,
			Chunks: chunks,
		})
	}
	return fmt.Errorf("chunk sink unavailable")
}

// PushIndexProgress 上报单文件索引进度（大文件流水线 P0 §3.6）。
// 远程模式走 ParentRPC（插件进程 → 主程序 → Wails 事件）；同进程模式经 Manager 注入的写入端。
// 进度只是可视化通道，不可用时返回错误，由调用方按「可选能力缺失」只告警。
func (c *PluginContext) PushIndexProgress(ev event.IndexProgressEvent) error {
	if c.parentRPCClient != nil {
		return c.parentRPCClient.PushIndexProgress(ev)
	}
	if c.manager != nil {
		return c.manager.PublishIndexProgress(ev)
	}
	return fmt.Errorf("index progress sink unavailable")
}

// ExportIndexSnapshot 请求主程序导出主索引 SQLite 一致性快照（VACUUM INTO）。
// 远程模式走 ParentRPC；同进程模式经 Manager 注入的快照导出端。
// 返回快照时刻的 files_fts / file_chunks 行数与主程序版本号（供备份 manifest）。
// 快照为分钟级长操作，调用方须在后台协程中执行。
func (c *PluginContext) ExportIndexSnapshot(destPath string) (ftsRows, chunkRows int64, appVersion string, err error) {
	if c.parentRPCClient != nil {
		return c.parentRPCClient.ExportIndexSnapshot(destPath)
	}
	if c.manager != nil {
		return c.manager.ExportIndexSnapshot(destPath)
	}
	return 0, 0, "", fmt.Errorf("index snapshotter unavailable")
}
