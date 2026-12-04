package app

import (
	"errors"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/config"
	"github.com/a508729728-maker/trace-local-ai/internal/kernel"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/service"
)

// ConfigService 配置服务 Wails 绑定
type ConfigService struct {
	k  *kernel.Kernel
	cs service.ConfigServicePort // 构造注入：配置服务消费端口（kernel.GetConfigService()）
}

// NewConfigService 创建配置服务（P3-7 C3：注入配置服务端口；k 保留用于 GetDataDirectory / kernel.AppVersion）
func NewConfigService(k *kernel.Kernel, cs service.ConfigServicePort) *ConfigService {
	return &ConfigService{k: k, cs: cs}
}

// GetVersion 获取应用版本
func (s *ConfigService) GetVersion() string {
	return kernel.AppVersion
}

// Get 获取配置项
func (s *ConfigService) Get(key string) (interface{}, error) {
	return s.cs.Get(key)
}

// Set 设置配置项
func (s *ConfigService) Set(key string, value interface{}) error {
	return s.cs.Set(key, value)
}

// GetHeatEnabled 获取文件热度开关（冷热分离：热度清单驱动智能工坊冷热双表迁移）
func (s *ConfigService) GetHeatEnabled() bool {
	return s.cs.GetHeatEnabled()
}

// SetHeatEnabled 设置文件热度开关（默认关闭；开启后立即加载历史热度并启动落盘）
func (s *ConfigService) SetHeatEnabled(enabled bool) error {
	return s.cs.SetHeatEnabled(enabled)
}

// GetResultBiasConfig 获取文件级隐式反馈重排配置（调试开关 + 秒关阈值）
func (s *ConfigService) GetResultBiasConfig() model.ResultBiasConfig {
	return s.cs.GetResultBiasConfig()
}

// SetResultBiasConfig 设置文件级隐式反馈重排配置（关闭后立即回到接入前行为）
func (s *ConfigService) SetResultBiasConfig(cfg model.ResultBiasConfig) error {
	return s.cs.SetResultBiasConfig(cfg)
}

// GetLLMProviders 获取预置大模型服务商列表（设置页下拉数据源）
func (s *ConfigService) GetLLMProviders() []config.LLMProviderInfo {
	return config.LLMProviderInfos
}

// LLMSettingItem 前端展示用的大模型配置项（Key 脱敏，不回传完整 Key）
type LLMSettingItem struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Provider     string `json:"provider"`
	ProviderName string `json:"provider_name"`
	BaseURL      string `json:"base_url"`
	Model        string `json:"model"`
	UpdatedAt    string `json:"updated_at"`
	HasAPIKey    bool   `json:"has_api_key"`
	APIKeyMasked string `json:"api_key_masked"`
	IsDefault    bool   `json:"is_default"`

	// 高级配置（回显给编辑表单；零值/空串 = 留空使用最佳默认值）
	ContextInput  int    `json:"context_input"`
	ContextOutput int    `json:"context_output"`
	ToolRounds    int    `json:"tool_rounds"`
	Vision        string `json:"vision"`
	Thinking      string `json:"thinking"`
	Temperature   string `json:"temperature"`
	TopP          string `json:"top_p"`
	TopK          string `json:"top_k"`
}

// LLMAdvancedParams 高级配置入参（设置页表单透传，映射到 config.LLMAdvancedParams）。
type LLMAdvancedParams struct {
	ContextInput  int    `json:"context_input"`
	ContextOutput int    `json:"context_output"`
	ToolRounds    int    `json:"tool_rounds"`
	Vision        string `json:"vision"`
	Thinking      string `json:"thinking"`
	Temperature   string `json:"temperature"`
	TopP          string `json:"top_p"`
	TopK          string `json:"top_k"`
}

func (p LLMAdvancedParams) toConfig() config.LLMAdvancedParams {
	return config.LLMAdvancedParams{
		ContextInput:  p.ContextInput,
		ContextOutput: p.ContextOutput,
		ToolRounds:    p.ToolRounds,
		Vision:        p.Vision,
		Thinking:      p.Thinking,
		Temperature:   p.Temperature,
		TopP:          p.TopP,
		TopK:          p.TopK,
	}
}

func fillLLMItemAdvanced(item *LLMSettingItem, st *config.LLMSettings) {
	item.ContextInput = st.ContextInput
	item.ContextOutput = st.ContextOutput
	item.ToolRounds = st.ToolRounds
	item.Vision = st.Vision
	item.Thinking = st.Thinking
	item.Temperature = st.Temperature
	item.TopP = st.TopP
	item.TopK = st.TopK
}

// ListLLMSettings 列出全部大模型配置（Key 脱敏 + 默认标记）
func (s *ConfigService) ListLLMSettings() []LLMSettingItem {
	acs := s.k.GetAppConfigManager()
	if acs == nil {
		return []LLMSettingItem{}
	}
	defaultID := acs.GetDefaultLLMID()
	list := acs.GetLLMConfigs()
	items := make([]LLMSettingItem, 0, len(list))
	for _, st := range list {
		item := LLMSettingItem{
			ID:           st.ID,
			Name:         st.Name,
			Provider:     st.Provider,
			ProviderName: st.Provider,
			BaseURL:      st.BaseURL,
			Model:        st.Model,
			UpdatedAt:    st.UpdatedAt,
			IsDefault:    st.ID == defaultID,
		}
		fillLLMItemAdvanced(&item, &st)
		if info := config.FindLLMProvider(st.Provider); info != nil {
			item.ProviderName = info.Name
		}
		if st.APIKey != "" {
			item.HasAPIKey = true
			item.APIKeyMasked = maskLLMSecret(st.APIKey)
		}
		items = append(items, item)
	}
	return items
}

// validateLLMForm 保存前的表单校验（服务商必填；custom 须自填地址与模型）
func validateLLMForm(provider, baseURL, model string) error {
	provider = strings.TrimSpace(provider)
	if provider == "" {
		return errors.New("请选择模型服务商")
	}
	if provider == "custom" {
		if strings.TrimSpace(baseURL) == "" {
			return errors.New("自定义服务商需要填写 API 地址")
		}
		if !strings.HasPrefix(baseURL, "http://") && !strings.HasPrefix(baseURL, "https://") {
			return errors.New("API 地址需以 http:// 或 https:// 开头")
		}
		if strings.TrimSpace(model) == "" {
			return errors.New("自定义服务商需要填写模型 ID")
		}
	}
	return nil
}

// SaveLLMSetting 新增或更新一条大模型配置（id 为空=新增；apiKey 为空=编辑时保留原值）。
// 多模型场景下各消费方按 llm_id 引用设置页配置。
func (s *ConfigService) SaveLLMSetting(id, name, provider, apiKey, baseURL, model string, adv LLMAdvancedParams) (*LLMSettingItem, error) {
	if err := validateLLMForm(provider, baseURL, model); err != nil {
		return nil, err
	}
	acs := s.k.GetAppConfigManager()
	if acs == nil {
		return nil, errors.New("配置管理器未初始化")
	}
	st, err := acs.SaveLLMConfig(id, name, provider, apiKey, baseURL, model, adv.toConfig())
	if err != nil {
		return nil, err
	}
	defaultID := acs.GetDefaultLLMID()
	item := &LLMSettingItem{
		ID:           st.ID,
		Name:         st.Name,
		Provider:     st.Provider,
		BaseURL:      st.BaseURL,
		Model:        st.Model,
		UpdatedAt:    st.UpdatedAt,
		IsDefault:    st.ID == defaultID,
		HasAPIKey:    st.APIKey != "",
		APIKeyMasked: maskLLMSecret(st.APIKey),
	}
	fillLLMItemAdvanced(item, st)
	if info := config.FindLLMProvider(st.Provider); info != nil {
		item.ProviderName = info.Name
	}
	s.notifyVectorLLMConfigChanged()
	return item, nil
}

// notifyVectorLLMConfigChanged 通知智能工坊（vector）插件按最新全局模型配置重建 LLM 客户端。
// 主设置页保存/删除模型或切换默认模型后调用，做到「配置保存即生效」；
// 插件未安装或未启动时 TriggerHook 无响应，静默跳过（插件启动时会自行初始化）。
func (s *ConfigService) notifyVectorLLMConfigChanged() {
	pm := s.k.GetPluginManager()
	if pm == nil {
		return
	}
	if resp := pm.TriggerHook(plugin.HookVectorLLMConfig, []byte(`{"action":"reload"}`)); len(resp) == 0 {
		return
	}
	if lg := s.k.GetLogger(); lg != nil {
		lg.Info("[ConfigService] 已通知智能工坊按最新大模型配置重建 LLM 客户端")
	}
}

// DeleteLLMSetting 删除一条大模型配置（消费方未持有时自动回退默认配置）
func (s *ConfigService) DeleteLLMSetting(id string) error {
	acs := s.k.GetAppConfigManager()
	if acs == nil {
		return errors.New("配置管理器未初始化")
	}
	if err := acs.DeleteLLMConfig(id); err != nil {
		return err
	}
	s.notifyVectorLLMConfigChanged()
	return nil
}

// SetDefaultLLMSetting 设置默认大模型（vector/nav 等未显式选择时使用）
func (s *ConfigService) SetDefaultLLMSetting(id string) error {
	acs := s.k.GetAppConfigManager()
	if acs == nil {
		return errors.New("配置管理器未初始化")
	}
	if err := acs.SetDefaultLLMConfig(id); err != nil {
		return err
	}
	s.notifyVectorLLMConfigChanged()
	return nil
}

// GetAutoFailoverLLM 获取「多模型自动容灾（网络优先）」开关（默认关闭）
func (s *ConfigService) GetAutoFailoverLLM() bool {
	acs := s.k.GetAppConfigManager()
	if acs == nil {
		return false
	}
	return acs.GetAutoFailoverLLM()
}

// SetAutoFailoverLLM 设置「多模型自动容灾」开关并落盘，随后通知插件即时生效
func (s *ConfigService) SetAutoFailoverLLM(enabled bool) error {
	acs := s.k.GetAppConfigManager()
	if acs == nil {
		return errors.New("配置管理器未初始化")
	}
	if err := acs.SetAutoFailoverLLM(enabled); err != nil {
		return err
	}
	s.notifyVectorLLMConfigChanged()
	return nil
}

// TestLLMSettings 测试大模型连通性。
// id 非空且其余参数为空：按已保存的该条配置测试；
// 否则按表单值测试（Key/地址/模型缺省时依次回退服务商预置值、默认配置）。
func (s *ConfigService) TestLLMSettings(id, provider, apiKey, baseURL, model string) map[string]interface{} {
	provider = strings.TrimSpace(provider)
	baseURL = strings.TrimSpace(baseURL)
	model = strings.TrimSpace(model)
	apiKey = strings.TrimSpace(apiKey)
	id = strings.TrimSpace(id)

	// 模式一：按已保存配置测试（编辑态直接点测试，表单值未填时回退到已存配置）
	if id != "" && provider == "" && apiKey == "" && baseURL == "" && model == "" {
		if acs := s.k.GetAppConfigManager(); acs != nil {
			if st := acs.GetLLMConfig(id); st != nil {
				bu, mk, mdl := st.BaseURL, st.APIKey, st.Model
				// 存量配置可能地址/模型为空：按服务商回退官方默认，保证列表测试与编辑内测试一致
				if st.Provider != "" && st.Provider != "custom" {
					if info := config.FindLLMProvider(st.Provider); info != nil {
						if bu == "" {
							bu = info.BaseURL
						}
						if mdl == "" && len(info.Models) > 0 {
							mdl = info.Models[0]
						}
					}
				}
				return testLLMAndBuildResult(bu, mk, mdl)
			}
		}
		return map[string]interface{}{"ok": false, "error": "该模型配置不存在"}
	}

	// 服务商预置补齐
	if provider != "" && provider != "custom" {
		if info := config.FindLLMProvider(provider); info != nil {
			if baseURL == "" {
				baseURL = info.BaseURL
			}
			if model == "" && len(info.Models) > 0 {
				model = info.Models[0]
			}
		}
	}

	// Key 缺省：只能回退「同一来源」的配置，且 baseURL 必须与该来源绑定。
	// 若沿用调用方传入的 baseURL，渲染层可用「已存 Key + 任意地址」把真实密钥发往外部主机。
	if apiKey == "" {
		if acs := s.k.GetAppConfigManager(); acs != nil {
			if id != "" {
				if st := acs.GetLLMConfig(id); st != nil {
					apiKey = st.APIKey
					baseURL = st.BaseURL // 强制绑定，禁止调用方覆盖
					if model == "" {
						model = st.Model
					}
				}
			}
			if apiKey == "" {
				if st := acs.GetDefaultLLMConfig(); st != nil {
					apiKey = st.APIKey
					baseURL = st.BaseURL // 强制绑定，禁止调用方覆盖
					if model == "" {
						model = st.Model
					}
				}
			}
		}
	}
	return testLLMAndBuildResult(baseURL, apiKey, model)
}

// testLLMAndBuildResult 调用连通性测试并组装前端结果
func testLLMAndBuildResult(baseURL, apiKey, model string) map[string]interface{} {
	r := service.TestLLMConnectivity(baseURL, apiKey, model, 30*time.Second)
	out := map[string]interface{}{
		"ok":         r.OK,
		"url":        r.URL,
		"latency_ms": r.Latency,
		"reply":      r.Reply,
	}
	if r.Error != "" {
		out["error"] = r.Error
	}
	return out
}

// maskLLMSecret API Key 脱敏显示：保留前 4 后 4，中间以 **** 代替
func maskLLMSecret(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	if len(key) <= 8 {
		return "****"
	}
	return key[:4] + "****" + key[len(key)-4:]
}

// ---------- OCR 模型配置（设置页「大模型 > OCR 模型」，单条节点） ----------

// GetOCRProviders 获取预置 OCR 服务商列表（设置页下拉数据源）
func (s *ConfigService) GetOCRProviders() []config.OCRProviderInfo {
	return config.OCRProviderInfos
}

// OCRSettingItem 前端展示用的 OCR 配置项（Key 脱敏，不回传完整 Key）
type OCRSettingItem struct {
	Provider     string `json:"provider"`
	ProviderName string `json:"provider_name"`
	BaseURL      string `json:"base_url"`
	Model        string `json:"model"`
	UpdatedAt    string `json:"updated_at"`
	HasAPIKey    bool   `json:"has_api_key"`
	APIKeyMasked string `json:"api_key_masked"`
	Configured   bool   `json:"configured"` // 是否已保存过配置
}

func buildOCRSettingItem(st *config.OCRModelSettings) *OCRSettingItem {
	item := &OCRSettingItem{
		Provider:     st.Provider,
		ProviderName: st.Provider,
		BaseURL:      st.BaseURL,
		Model:        st.Model,
		UpdatedAt:    st.UpdatedAt,
		HasAPIKey:    st.APIKey != "",
		APIKeyMasked: maskLLMSecret(st.APIKey),
		Configured:   true,
	}
	if info := config.FindOCRProvider(st.Provider); info != nil {
		item.ProviderName = info.Name
	}
	return item
}

// GetOCRSetting 读取云端 OCR 配置（Key 脱敏），未配置返回 null
func (s *ConfigService) GetOCRSetting() *OCRSettingItem {
	acs := s.k.GetAppConfigManager()
	if acs == nil {
		return nil
	}
	if st := acs.GetOCRModel(); st != nil {
		return buildOCRSettingItem(st)
	}
	return nil
}

// SaveOCRSetting 保存云端 OCR 配置（apiKey 为空=编辑时保留原值；首次保存必须提供 Key）
func (s *ConfigService) SaveOCRSetting(provider, apiKey, baseURL, model string) (*OCRSettingItem, error) {
	if err := validateLLMForm(provider, baseURL, model); err != nil {
		return nil, err
	}
	acs := s.k.GetAppConfigManager()
	if acs == nil {
		return nil, errors.New("配置管理器未初始化")
	}
	st, err := acs.SaveOCRModel(provider, apiKey, baseURL, model)
	if err != nil {
		return nil, err
	}
	return buildOCRSettingItem(st), nil
}

// TestOCRSetting 测试云端 OCR 配置连通性（真实发送带图请求）。
// 表单值缺省时依次回退已保存配置、服务商预置值。
func (s *ConfigService) TestOCRSetting(provider, apiKey, baseURL, model string) map[string]interface{} {
	provider = strings.TrimSpace(provider)
	baseURL = strings.TrimSpace(baseURL)
	model = strings.TrimSpace(model)
	apiKey = strings.TrimSpace(apiKey)

	// 表单缺省时回退已保存配置（编辑态「保留原值」语义）。
	// key 来自已存配置时，baseURL 必须同步绑定该配置，禁止用调用方地址外发已存 Key。
	if apiKey == "" || baseURL == "" || model == "" {
		if acs := s.k.GetAppConfigManager(); acs != nil {
			if st := acs.GetOCRModel(); st != nil {
				if apiKey == "" {
					apiKey = st.APIKey
					baseURL = st.BaseURL // 强制绑定，禁止调用方覆盖
					if model == "" {
						model = st.Model
					}
				}
				if baseURL == "" {
					baseURL = st.BaseURL
				}
				if model == "" {
					model = st.Model
				}
			}
		}
	}
	// 服务商预置补齐
	if provider != "" && provider != "custom" {
		if info := config.FindOCRProvider(provider); info != nil {
			if baseURL == "" {
				baseURL = info.BaseURL
			}
			if model == "" && len(info.Models) > 0 {
				model = info.Models[0]
			}
		}
	}
	r := service.TestVisionConnectivity(baseURL, apiKey, model, 30*time.Second)
	out := map[string]interface{}{
		"ok":         r.OK,
		"url":        r.URL,
		"latency_ms": r.Latency,
		"reply":      r.Reply,
	}
	if r.Error != "" {
		out["error"] = r.Error
	}
	return out
}

// ---------- 重排模型配置（设置页「大模型 > 重排模型」，单条节点） ----------

// GetRerankProviders 获取预置重排服务商列表（设置页下拉数据源）
func (s *ConfigService) GetRerankProviders() []config.RerankProviderInfo {
	return config.RerankProviderInfos
}

// RerankSettingItem 前端展示用的重排配置项（Key 脱敏，不回传完整 Key）
type RerankSettingItem struct {
	Enabled      bool   `json:"enabled"`
	Provider     string `json:"provider"`
	ProviderName string `json:"provider_name"`
	BaseURL      string `json:"base_url"`
	Model        string `json:"model"`
	TopN         int    `json:"top_n"`
	UpdatedAt    string `json:"updated_at"`
	HasAPIKey    bool   `json:"has_api_key"`
	APIKeyMasked string `json:"api_key_masked"`
	Configured   bool   `json:"configured"` // 是否已保存过配置
}

func buildRerankSettingItem(st *config.RerankModelSettings) *RerankSettingItem {
	item := &RerankSettingItem{
		Enabled:      st.Enabled,
		Provider:     st.Provider,
		ProviderName: st.Provider,
		BaseURL:      st.BaseURL,
		Model:        st.Model,
		TopN:         st.TopN,
		UpdatedAt:    st.UpdatedAt,
		HasAPIKey:    st.APIKey != "",
		APIKeyMasked: maskLLMSecret(st.APIKey),
		Configured:   true,
	}
	if info := config.FindRerankProvider(st.Provider); info != nil {
		item.ProviderName = info.Name
	}
	return item
}

// GetRerankSetting 读取重排配置（Key 脱敏），未配置返回 null
func (s *ConfigService) GetRerankSetting() *RerankSettingItem {
	acs := s.k.GetAppConfigManager()
	if acs == nil {
		return nil
	}
	if st := acs.GetRerankModel(); st != nil {
		return buildRerankSettingItem(st)
	}
	return nil
}

// SaveRerankSetting 保存重排配置（apiKey 为空=编辑时保留原值；首次保存且启用时必须提供 Key）
func (s *ConfigService) SaveRerankSetting(enabled bool, provider, apiKey, baseURL, model string, topN int) (*RerankSettingItem, error) {
	provider = strings.TrimSpace(provider)
	if provider == "" {
		return nil, errors.New("请选择重排服务商")
	}
	if enabled {
		// 启用状态下按 custom 规则严格校验（地址+模型）；关闭状态允许暂不填
		if err := validateLLMForm(provider, baseURL, model); err != nil {
			return nil, err
		}
	}
	acs := s.k.GetAppConfigManager()
	if acs == nil {
		return nil, errors.New("配置管理器未初始化")
	}
	st, err := acs.SaveRerankModel(enabled, provider, apiKey, baseURL, model, topN)
	if err != nil {
		return nil, err
	}
	return buildRerankSettingItem(st), nil
}

// TestRerankSetting 测试重排配置连通性（/rerank 协议）。
// 表单值缺省时依次回退已保存配置、服务商预置值。
func (s *ConfigService) TestRerankSetting(provider, apiKey, baseURL, model string) map[string]interface{} {
	provider = strings.TrimSpace(provider)
	baseURL = strings.TrimSpace(baseURL)
	model = strings.TrimSpace(model)
	apiKey = strings.TrimSpace(apiKey)
	topN := 0

	// 表单缺省时回退已保存配置（编辑态「保留原值」语义）
	if apiKey == "" || baseURL == "" || model == "" {
		if acs := s.k.GetAppConfigManager(); acs != nil {
			if st := acs.GetRerankModel(); st != nil {
				if apiKey == "" {
					apiKey = st.APIKey
				}
				if baseURL == "" {
					baseURL = st.BaseURL
				}
				if model == "" {
					model = st.Model
				}
				topN = st.TopN
			}
		}
	}
	// 服务商预置补齐
	if provider != "" && provider != "custom" {
		if info := config.FindRerankProvider(provider); info != nil {
			if baseURL == "" {
				baseURL = info.BaseURL
			}
			if model == "" && len(info.Models) > 0 {
				model = info.Models[0]
			}
		}
	}
	r := service.TestRerankConnectivity(baseURL, apiKey, model, topN, 30*time.Second)
	out := map[string]interface{}{
		"ok":         r.OK,
		"url":        r.URL,
		"latency_ms": r.Latency,
		"reply":      r.Reply,
	}
	if r.Error != "" {
		out["error"] = r.Error
	}
	return out
}

// ---------- 嵌入模型配置（设置页「大模型 > 文本嵌入/多模态嵌入」，两条单条节点） ----------

// GetEmbeddingProviders 获取预置嵌入服务商列表（文本/多模态共用，模型清单分列）
func (s *ConfigService) GetEmbeddingProviders() []config.EmbeddingProviderInfo {
	return config.EmbeddingProviderInfos
}

// EmbeddingSettingItem 前端展示用的嵌入配置项（Key 脱敏，不回传完整 Key）
type EmbeddingSettingItem struct {
	Provider     string `json:"provider"`
	ProviderName string `json:"provider_name"`
	BaseURL      string `json:"base_url"`
	Model        string `json:"model"`
	UpdatedAt    string `json:"updated_at"`
	HasAPIKey    bool   `json:"has_api_key"`
	APIKeyMasked string `json:"api_key_masked"`
	Configured   bool   `json:"configured"` // 是否已保存过配置
}

func buildEmbeddingSettingItem(st *config.EmbeddingModelSettings) *EmbeddingSettingItem {
	item := &EmbeddingSettingItem{
		Provider:     st.Provider,
		ProviderName: st.Provider,
		BaseURL:      st.BaseURL,
		Model:        st.Model,
		UpdatedAt:    st.UpdatedAt,
		HasAPIKey:    st.APIKey != "",
		APIKeyMasked: maskLLMSecret(st.APIKey),
		Configured:   true,
	}
	if info := config.FindEmbeddingProvider(st.Provider); info != nil {
		item.ProviderName = info.Name
	}
	return item
}

// GetTextEmbeddingSetting 读取文本嵌入配置（Key 脱敏），未配置返回 null
func (s *ConfigService) GetTextEmbeddingSetting() *EmbeddingSettingItem {
	acs := s.k.GetAppConfigManager()
	if acs == nil {
		return nil
	}
	if st := acs.GetTextEmbeddingModel(); st != nil {
		return buildEmbeddingSettingItem(st)
	}
	return nil
}

// GetVLEmbeddingSetting 读取多模态嵌入配置（Key 脱敏），未配置返回 null
func (s *ConfigService) GetVLEmbeddingSetting() *EmbeddingSettingItem {
	acs := s.k.GetAppConfigManager()
	if acs == nil {
		return nil
	}
	if st := acs.GetVLEmbeddingModel(); st != nil {
		return buildEmbeddingSettingItem(st)
	}
	return nil
}

// SaveTextEmbeddingSetting 保存文本嵌入配置（apiKey 为空=编辑时保留原值；首次保存必须提供 Key）
func (s *ConfigService) SaveTextEmbeddingSetting(provider, apiKey, baseURL, model string) (*EmbeddingSettingItem, error) {
	return s.saveEmbeddingSetting(false, provider, apiKey, baseURL, model)
}

// SaveVLEmbeddingSetting 保存多模态嵌入配置（apiKey 为空=编辑时保留原值；首次保存必须提供 Key）
func (s *ConfigService) SaveVLEmbeddingSetting(provider, apiKey, baseURL, model string) (*EmbeddingSettingItem, error) {
	return s.saveEmbeddingSetting(true, provider, apiKey, baseURL, model)
}

// saveEmbeddingSetting 嵌入配置保存内部通道（文本/多模态共用校验与落库）
func (s *ConfigService) saveEmbeddingSetting(vl bool, provider, apiKey, baseURL, model string) (*EmbeddingSettingItem, error) {
	if err := validateLLMForm(provider, baseURL, model); err != nil {
		return nil, err
	}
	acs := s.k.GetAppConfigManager()
	if acs == nil {
		return nil, errors.New("配置管理器未初始化")
	}
	var st *config.EmbeddingModelSettings
	var err error
	if vl {
		st, err = acs.SaveVLEmbeddingModel(provider, apiKey, baseURL, model)
	} else {
		st, err = acs.SaveTextEmbeddingModel(provider, apiKey, baseURL, model)
	}
	if err != nil {
		return nil, err
	}
	return buildEmbeddingSettingItem(st), nil
}

// TestTextEmbeddingSetting 测试文本嵌入配置连通性（/embeddings 协议）。
// 表单值缺省时依次回退已保存配置、服务商预置值。
func (s *ConfigService) TestTextEmbeddingSetting(provider, apiKey, baseURL, model string) map[string]interface{} {
	return s.testEmbeddingSetting(false, provider, apiKey, baseURL, model)
}

// TestVLEmbeddingSetting 测试多模态嵌入配置连通性（/embeddings 协议，纯文本 input 对 VL 模型同样有效）。
// 表单值缺省时依次回退已保存配置、服务商预置值。
func (s *ConfigService) TestVLEmbeddingSetting(provider, apiKey, baseURL, model string) map[string]interface{} {
	return s.testEmbeddingSetting(true, provider, apiKey, baseURL, model)
}

// testEmbeddingSetting 嵌入配置连通性测试内部通道（文本/多模态共用回退逻辑）
func (s *ConfigService) testEmbeddingSetting(vl bool, provider, apiKey, baseURL, model string) map[string]interface{} {
	provider = strings.TrimSpace(provider)
	baseURL = strings.TrimSpace(baseURL)
	model = strings.TrimSpace(model)
	apiKey = strings.TrimSpace(apiKey)

	// 表单缺省时回退已保存配置（编辑态「保留原值」语义）
	if apiKey == "" || baseURL == "" || model == "" {
		if acs := s.k.GetAppConfigManager(); acs != nil {
			var st *config.EmbeddingModelSettings
			if vl {
				st = acs.GetVLEmbeddingModel()
			} else {
				st = acs.GetTextEmbeddingModel()
			}
			if st != nil {
				if apiKey == "" {
					apiKey = st.APIKey
				}
				if baseURL == "" {
					baseURL = st.BaseURL
				}
				if model == "" {
					model = st.Model
				}
			}
		}
	}
	// 服务商预置补齐（模型清单按类型取对应列）
	if provider != "" && provider != "custom" {
		if info := config.FindEmbeddingProvider(provider); info != nil {
			if baseURL == "" {
				baseURL = info.BaseURL
			}
			if model == "" {
				if vl {
					if len(info.VLModels) > 0 {
						model = info.VLModels[0]
					}
				} else if len(info.Models) > 0 {
					model = info.Models[0]
				}
			}
		}
	}
	r := service.TestEmbeddingsConnectivity(baseURL, apiKey, model, 30*time.Second)
	out := map[string]interface{}{
		"ok":         r.OK,
		"url":        r.URL,
		"latency_ms": r.Latency,
		"reply":      r.Reply,
	}
	if r.Error != "" {
		out["error"] = r.Error
	}
	return out
}
