package config

import (
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// EmbeddingModelSettings 单条嵌入（Embedding/向量）模型配置（设置页「大模型」分区子项）。
// 文本嵌入与多模态嵌入各存一条：app_config.json 的 text_embedding_model / vl_embedding_model 节点，
// API Key 加密落盘。两类模型共用 OpenAI 兼容 /embeddings 端点，配置结构同构。
// 消费方：vector 插件（文本向量化检索）等多模态检索场景。
type EmbeddingModelSettings struct {
	Provider  string `json:"provider"`             // 服务商标识（EmbeddingProviderInfos 键或 "custom"）
	APIKey    string `json:"api_key"`              // API Key（AES-GCM 加密）
	BaseURL   string `json:"base_url,omitempty"`   // API 根地址（如 https://api.siliconflow.cn/v1）
	Model     string `json:"model,omitempty"`      // 嵌入模型 ID
	UpdatedAt string `json:"updated_at,omitempty"` // 更新时间 RFC3339
}

// EmbeddingProviderInfo 面向前端的嵌入服务商元数据（文本/多模态共用服务商列表，模型清单分列）
type EmbeddingProviderInfo struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	BaseURL  string   `json:"base_url"`  // 默认 API 根地址（custom 为空，用户自填）
	Models   []string `json:"models"`    // 常用文本嵌入模型 ID 建议
	VLModels []string `json:"vl_models"` // 常用多模态（VL）嵌入模型 ID 建议
}

// EmbeddingProviderInfos 预置嵌入服务商（OpenAI 兼容 /embeddings 端点，默认硅基流动）
var EmbeddingProviderInfos = []EmbeddingProviderInfo{
	{
		ID:      "siliconflow",
		Name:    "硅基流动 (SiliconFlow)",
		BaseURL: "https://api.siliconflow.cn/v1",
		Models: []string{
			"BAAI/bge-m3",
			"Pro/BAAI/bge-m3",
			"BAAI/bge-large-zh-v1.5",
			"BAAI/bge-large-en-v1.5",
			"netease-youdao/bce-embedding-base_v1",
			"Qwen/Qwen3-Embedding-0.6B",
			"Qwen/Qwen3-Embedding-4B",
			"Qwen/Qwen3-Embedding-8B",
		},
		VLModels: []string{"Qwen/Qwen3-VL-Embedding-8B"},
	},
	{ID: "custom", Name: "自定义 (OpenAI 兼容 embeddings)", BaseURL: "", Models: nil, VLModels: nil},
}

// FindEmbeddingProvider 根据 ID 查找嵌入服务商元数据
func FindEmbeddingProvider(id string) *EmbeddingProviderInfo {
	for i := range EmbeddingProviderInfos {
		if EmbeddingProviderInfos[i].ID == id {
			return &EmbeddingProviderInfos[i]
		}
	}
	return nil
}

// EmbeddingsURL 把 API 根地址规范化为 embeddings 完整端点
// 规则：已含 /embeddings 直接返回；末段为 /vN 形式（如 /v1、/v2）拼 /embeddings；其余拼 /v1/embeddings。
func EmbeddingsURL(base string) string {
	u := strings.TrimRight(strings.TrimSpace(base), "/")
	if u == "" {
		return ""
	}
	if strings.HasSuffix(strings.ToLower(u), "/embeddings") {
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
				return u + "/embeddings"
			}
		}
	}
	return u + "/v1/embeddings"
}

// GetTextEmbeddingModel 返回文本嵌入配置（API Key 已解密副本），未配置返回 nil
func (m *AppConfigManager) GetTextEmbeddingModel() *EmbeddingModelSettings {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.config == nil || m.config.TextEmbeddingModel == nil {
		return nil
	}
	c := *m.config.TextEmbeddingModel
	c.APIKey = utils.Decrypt(c.APIKey)
	return &c
}

// GetVLEmbeddingModel 返回多模态嵌入配置（API Key 已解密副本），未配置返回 nil
func (m *AppConfigManager) GetVLEmbeddingModel() *EmbeddingModelSettings {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.config == nil || m.config.VLEmbeddingModel == nil {
		return nil
	}
	c := *m.config.VLEmbeddingModel
	c.APIKey = utils.Decrypt(c.APIKey)
	return &c
}

// saveEmbeddingModel 嵌入配置保存内部通道（文本/多模态共用逻辑，单条覆盖式）。
// apiKey 为空 = 保留原值；首次保存必须提供 Key（空 Key 的云端嵌入无法工作）。
// provider/baseURL/model 留空时回填预置服务商默认值（模型清单按 vl 取对应列）。
// 注意：持锁期间直接 saveFileUnsafe，不调用 m.Save()（避免死锁）。
func (m *AppConfigManager) saveEmbeddingModel(vl bool, provider, apiKey, baseURL, model string) (*EmbeddingModelSettings, error) {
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

	dst := &m.config.TextEmbeddingModel
	if vl {
		dst = &m.config.VLEmbeddingModel
	}
	prev := *dst
	if prev == nil {
		if encKey == "" {
			// 首次保存必须带 Key
			return nil, errLLMKeyRequired
		}
		prev = &EmbeddingModelSettings{}
		*dst = prev
	}
	// 服务商/根地址/模型留空时回填预置默认值
	if info := FindEmbeddingProvider(provider); info != nil {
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

// SaveTextEmbeddingModel 保存文本嵌入配置（单条覆盖式）
func (m *AppConfigManager) SaveTextEmbeddingModel(provider, apiKey, baseURL, model string) (*EmbeddingModelSettings, error) {
	return m.saveEmbeddingModel(false, provider, apiKey, baseURL, model)
}

// SaveVLEmbeddingModel 保存多模态嵌入配置（单条覆盖式）
func (m *AppConfigManager) SaveVLEmbeddingModel(provider, apiKey, baseURL, model string) (*EmbeddingModelSettings, error) {
	return m.saveEmbeddingModel(true, provider, apiKey, baseURL, model)
}
