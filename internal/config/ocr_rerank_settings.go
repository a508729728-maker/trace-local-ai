package config

import (
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// OCRModelSettings 单条云端 OCR 配置（设置页「大模型」分区的「OCR 模型」子项）
// 存储于 app_config.json 的 ocr_model 节点，API Key 加密落盘。
// 消费方：截图/剪贴板插件的云端识别引擎（经 ParentRPC 下发，Key 主进程解密后明文下发）。
type OCRModelSettings struct {
	Provider  string `json:"provider"`             // 服务商标识（OCRProviderInfos 键或 "custom"）
	APIKey    string `json:"api_key"`              // API Key（AES-GCM 加密）
	BaseURL   string `json:"base_url,omitempty"`   // API 根地址（如 https://api.siliconflow.cn/v1）
	Model     string `json:"model,omitempty"`      // OCR 模型 ID
	UpdatedAt string `json:"updated_at,omitempty"` // 更新时间 RFC3339
}

// RerankModelSettings 单条重排（Rerank）配置（设置页「大模型」分区的「重排模型」子项）
// 存储于 app_config.json 的 rerank_model 节点。启用开关随配置上移主程序，
// 智能工坊插件只保留「开关+引用」；旧 vector_config.json 的 rerank_api_key 首次升级时自动迁移。
type RerankModelSettings struct {
	Enabled   bool   `json:"enabled"`              // 重排总开关
	Provider  string `json:"provider"`             // 服务商标识（RerankProviderInfos 键或 "custom"）
	APIKey    string `json:"api_key"`              // API Key（AES-GCM 加密）
	BaseURL   string `json:"base_url,omitempty"`   // 重排端点根地址（如 https://api.siliconflow.cn/v1）
	Model     string `json:"model,omitempty"`      // 重排模型 ID
	TopN      int    `json:"top_n,omitempty"`      // 重排返回条数（0=默认 5，上限 20）
	UpdatedAt string `json:"updated_at,omitempty"` // 更新时间 RFC3339
}

// OCRProviderInfo 面向前端的 OCR 服务商元数据
type OCRProviderInfo struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	BaseURL string   `json:"base_url"` // 默认 API 根地址（custom 为空，用户自填）
	Models  []string `json:"models"`   // 常用 OCR 模型 ID 建议
}

// OCRProviderInfos 预置 OCR 服务商（云端图片文字识别，OpenAI 兼容 chat/completions 视觉问答形态）
var OCRProviderInfos = []OCRProviderInfo{
	{ID: "siliconflow", Name: "硅基流动 (SiliconFlow)", BaseURL: "https://api.siliconflow.cn/v1", Models: []string{"PaddlePaddle/PaddleOCR-VL-1.5", "deepseek-ai/DeepSeek-OCR"}},
	{ID: "custom", Name: "自定义 (OpenAI 兼容视觉)", BaseURL: "", Models: nil},
}

// FindOCRProvider 根据 ID 查找 OCR 服务商元数据
func FindOCRProvider(id string) *OCRProviderInfo {
	for i := range OCRProviderInfos {
		if OCRProviderInfos[i].ID == id {
			return &OCRProviderInfos[i]
		}
	}
	return nil
}

// RerankProviderInfo 面向前端的重排服务商元数据
type RerankProviderInfo struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	BaseURL string   `json:"base_url"` // 默认重排端点根地址（custom 为空，用户自填）
	Models  []string `json:"models"`   // 常用重排模型 ID 建议
}

// RerankProviderInfos 预置重排服务商（/rerank 协议，Cohere/Jina 兼容形态）
var RerankProviderInfos = []RerankProviderInfo{
	{ID: "siliconflow", Name: "硅基流动 (SiliconFlow)", BaseURL: "https://api.siliconflow.cn/v1", Models: []string{"BAAI/bge-reranker-v2-m3", "Pro/BAAI/bge-reranker-v2-m3"}},
	{ID: "custom", Name: "自定义 (rerank 协议)", BaseURL: "", Models: nil},
}

// FindRerankProvider 根据 ID 查找重排服务商元数据
func FindRerankProvider(id string) *RerankProviderInfo {
	for i := range RerankProviderInfos {
		if RerankProviderInfos[i].ID == id {
			return &RerankProviderInfos[i]
		}
	}
	return nil
}

// 重排 TopN 取值约定
const (
	rerankDefaultTopN = 5
	rerankMaxTopN     = 20
)

// RerankURL 把 API 根地址规范化为 rerank 完整端点
// 规则：已含 /rerank 直接返回；末段为 /vN 形式（如 /v1、/v2）拼 /rerank；其余拼 /v1/rerank。
func RerankURL(base string) string {
	u := strings.TrimRight(strings.TrimSpace(base), "/")
	if u == "" {
		return ""
	}
	if strings.HasSuffix(strings.ToLower(u), "/rerank") {
		return u
	}
	lower := strings.ToLower(u)
	if i := strings.LastIndex(lower, "/v"); i >= 0 && i+2 < len(lower) {
		rest := lower[i+2:]
		if rest[0] >= '1' && rest[0] <= '9' {
			isVersionSeg := true
			for j := 1; j < len(rest); j++ {
				c := rest[j]
				if (c < 'a' || c > 'z') && (c < '0' || c > '9') {
					isVersionSeg = false
					break
				}
			}
			if isVersionSeg {
				return u + "/rerank"
			}
		}
	}
	return u + "/v1/rerank"
}

// GetOCRModel 返回云端 OCR 配置（API Key 已解密副本），未配置返回 nil
func (m *AppConfigManager) GetOCRModel() *OCRModelSettings {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.config == nil || m.config.OCRModel == nil {
		return nil
	}
	c := *m.config.OCRModel
	c.APIKey = utils.Decrypt(c.APIKey)
	return &c
}

// SaveOCRModel 保存云端 OCR 配置（单条覆盖式）并立即落盘。
// apiKey 为空 = 保留原值；首次保存必须提供 Key（空 Key 的云端 OCR 无法工作）。
// provider/baseURL/model 留空时回填预置服务商默认值。
// 注意：持锁期间直接 saveFileUnsafe，不调用 m.Save()（避免死锁）。
func (m *AppConfigManager) SaveOCRModel(provider, apiKey, baseURL, model string) (*OCRModelSettings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.config == nil {
		m.config = m.newDefaultConfig()
	}

	provider = strings.TrimSpace(provider)
	baseURL = strings.TrimSpace(baseURL)
	model = strings.TrimSpace(model)
	now := time.Now().Format(time.RFC3339)

	encKey := ""
	if apiKey != "" {
		if utils.IsEncrypted(apiKey) {
			encKey = apiKey
		} else {
			encKey = utils.Encrypt(apiKey)
		}
		if encKey == "" {
			return nil, errLLMKeyEncrypt
		}
	}

	prev := m.config.OCRModel
	if prev == nil {
		if encKey == "" {
			// 首次保存必须带 Key
			return nil, errLLMKeyRequired
		}
		prev = &OCRModelSettings{}
		m.config.OCRModel = prev
	}
	// 服务商/根地址/模型留空时回填预置默认值
	if info := FindOCRProvider(provider); info != nil {
		if baseURL == "" {
			baseURL = info.BaseURL
		}
		if model == "" && len(info.Models) > 0 {
			model = info.Models[0]
		}
	}
	prev.Provider = provider
	prev.BaseURL = baseURL
	prev.Model = model
	prev.UpdatedAt = now
	if encKey != "" {
		prev.APIKey = encKey
	}
	out := *prev
	out.APIKey = utils.Decrypt(out.APIKey)
	return &out, m.saveFileUnsafe(m.configPath, m.config)
}

// GetRerankModel 返回重排配置（API Key 已解密副本），未配置返回 nil
func (m *AppConfigManager) GetRerankModel() *RerankModelSettings {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.config == nil || m.config.RerankModel == nil {
		return nil
	}
	c := *m.config.RerankModel
	c.APIKey = utils.Decrypt(c.APIKey)
	return &c
}

// SaveRerankModel 保存重排配置（单条覆盖式）并立即落盘。
// apiKey 为空 = 保留原值；首次保存且启用时必须提供 Key（关闭状态允许暂不填 Key）。
// topN <=0 表示使用默认值 5，上限 20。
// 注意：持锁期间直接 saveFileUnsafe，不调用 m.Save()（避免死锁）。
func (m *AppConfigManager) SaveRerankModel(enabled bool, provider, apiKey, baseURL, model string, topN int) (*RerankModelSettings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.config == nil {
		m.config = m.newDefaultConfig()
	}

	provider = strings.TrimSpace(provider)
	baseURL = strings.TrimSpace(baseURL)
	model = strings.TrimSpace(model)
	now := time.Now().Format(time.RFC3339)
	if topN < 0 {
		topN = 0
	}
	if topN > rerankMaxTopN {
		topN = rerankMaxTopN
	}

	encKey := ""
	if apiKey != "" {
		if utils.IsEncrypted(apiKey) {
			encKey = apiKey
		} else {
			encKey = utils.Encrypt(apiKey)
		}
		if encKey == "" {
			return nil, errLLMKeyEncrypt
		}
	}

	prev := m.config.RerankModel
	if prev == nil {
		if enabled && encKey == "" {
			// 首次保存且启用时必须带 Key
			return nil, errLLMKeyRequired
		}
		prev = &RerankModelSettings{}
		m.config.RerankModel = prev
	}
	// 服务商/根地址/模型留空时回填预置默认值
	if info := FindRerankProvider(provider); info != nil {
		if baseURL == "" {
			baseURL = info.BaseURL
		}
		if model == "" && len(info.Models) > 0 {
			model = info.Models[0]
		}
	}
	prev.Enabled = enabled
	prev.Provider = provider
	prev.BaseURL = baseURL
	prev.Model = model
	prev.TopN = topN
	prev.UpdatedAt = now
	if encKey != "" {
		prev.APIKey = encKey
	}
	out := *prev
	out.APIKey = utils.Decrypt(out.APIKey)
	return &out, m.saveFileUnsafe(m.configPath, m.config)
}
