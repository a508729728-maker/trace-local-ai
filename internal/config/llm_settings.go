package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// 大模型配置哨兵错误（供上层 ConfigService 映射为可读提示）
var (
	errLLMKeyEncrypt  = errors.New("API Key 加密失败")
	errLLMKeyRequired = errors.New("新增模型配置必须提供 API Key")
	errLLMNotFound    = errors.New("大模型配置不存在")
)

// LLMSettings 单条大模型配置（设置页「大模型」分区，支持多条）
// 存储于 app_config.json 的 llms 数组，API Key 加密落盘。
// 消费方（智能工坊插件/网址导航/AI 助手）持有 llm_id 引用，未持有时回退默认配置。
type LLMSettings struct {
	ID        string `json:"id"`                   // 唯一标识（随机 hex）
	Name      string `json:"name"`                 // 显示名称（消费方下拉展示）
	Provider  string `json:"provider"`             // 服务商标识（LLMProviderInfos 键或 "custom"）
	APIKey    string `json:"api_key"`              // API Key（AES-GCM 加密）
	BaseURL   string `json:"base_url,omitempty"`   // API 根地址（如 https://api.deepseek.com/v1）
	Model     string `json:"model,omitempty"`      // 聊天模型 ID
	UpdatedAt string `json:"updated_at,omitempty"` // 更新时间 RFC3339

	// 高级配置（设置页表单「高级配置」分区；零值/空串 = 留空，使用最佳默认值）
	ContextInput  int    `json:"context_input,omitempty"`  // 上下文输入窗口（Token）
	ContextOutput int    `json:"context_output,omitempty"` // 最大输出 Token
	ToolRounds    int    `json:"tool_rounds,omitempty"`    // 工具调用轮数
	Vision        string `json:"vision,omitempty"`         // 图片输入：yes | no
	Thinking      string `json:"thinking,omitempty"`       // 思考模式：auto | on | off
	Temperature   string `json:"temperature,omitempty"`    // 采样温度（0~2，空串=默认）
	TopP          string `json:"top_p,omitempty"`          // Top P（0~1）
	TopK          string `json:"top_k,omitempty"`          // Top K（1~100）
}

// LLMAdvancedParams 高级配置入参（由上层 app.ConfigService 透传至 SaveLLMConfig）。
// 数值类字段 <=0 视为留空；枚举类字段非法值在 normalizeLLMAdvanced 中归一。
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

// normalizeLLMAdvanced 保存前归一高级参数：枚举非法值回退默认，字符串去空白。
func normalizeLLMAdvanced(p LLMAdvancedParams) LLMAdvancedParams {
	p.Vision = strings.TrimSpace(p.Vision)
	if p.Vision != "yes" && p.Vision != "no" {
		p.Vision = "yes"
	}
	p.Thinking = strings.TrimSpace(p.Thinking)
	if p.Thinking != "auto" && p.Thinking != "on" && p.Thinking != "off" {
		p.Thinking = "auto"
	}
	if p.ContextInput < 0 {
		p.ContextInput = 0
	}
	if p.ContextOutput < 0 {
		p.ContextOutput = 0
	}
	if p.ToolRounds < 0 {
		p.ToolRounds = 0
	}
	p.Temperature = strings.TrimSpace(p.Temperature)
	p.TopP = strings.TrimSpace(p.TopP)
	p.TopK = strings.TrimSpace(p.TopK)
	return p
}

// applyLLMAdvanced 把归一后的高级参数写入配置项
func applyLLMAdvanced(st *LLMSettings, p LLMAdvancedParams) {
	st.ContextInput = p.ContextInput
	st.ContextOutput = p.ContextOutput
	st.ToolRounds = p.ToolRounds
	st.Vision = p.Vision
	st.Thinking = p.Thinking
	st.Temperature = p.Temperature
	st.TopP = p.TopP
	st.TopK = p.TopK
}

// LLMProviderInfo 面向前端的服务商元数据
type LLMProviderInfo struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	BaseURL string   `json:"base_url"` // 默认 API 根地址（custom 为空，用户自填）
	Models  []string `json:"models"`   // 常用模型 ID 建议
}

// LLMProviderInfos 预置服务商列表（设置页下拉）。
// 模型清单核对于 2026-11-11：过期模型名会被服务端以 404「model does not exist or
// you do not have access」拒绝（如火山方舟 doubao-seed-1-6 系列已进入下线名单）。
var LLMProviderInfos = []LLMProviderInfo{
	{ID: "deepseek", Name: "DeepSeek", BaseURL: "https://api.deepseek.com/v1", Models: []string{"deepseek-flash", "deepseek-v4-pro", "deepseek-v4-flash"}},
	{ID: "zhipu", Name: "智谱AI (ZhipuAI)", BaseURL: "https://open.bigmodel.cn/api/paas/v4", Models: []string{"GLM-5.3-Flash", "GLM-5.3", "GLM-5.3-FlashX", "GLM-4.7-Flash", "GLM-4.6V-Flash"}},
	{ID: "siliconflow", Name: "硅基流动 (SiliconFlow)", BaseURL: "https://api.siliconflow.cn/v1", Models: []string{"moonshotai/Kimi-K2.6", "zai-org/GLM-5.2", "deepseek-ai/DeepSeek-V4.1-Flash", "Pro/deepseek-ai/DeepSeek-V3.2", "Pro/moonshotai/Kimi-K2.6"}},
	{ID: "zai", Name: "Z.ai（智谱海外）", BaseURL: "https://api.z.ai/api/paas/v4", Models: []string{"glm-5", "glm-4.7", "glm-4.7-flashx"}},
	{ID: "moonshot", Name: "月之暗面 (Moonshot)", BaseURL: "https://api.moonshot.cn/v1", Models: []string{"kimi-k3", "kimi-k3.1-pro", "kimi-k3.1-pro-highspeed", "kimi-k2.6", "moonshot-v1-128k"}},
	{ID: "qwen", Name: "通义千问 (Qwen)", BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", Models: []string{"qwen3.8-max", "qwen3.7-plus", "qwen3.7-flash", "qwen-flash", "qwen3.7-max-2026-06-08"}},
	{ID: "minimax", Name: "MiniMax", BaseURL: "https://api.minimaxi.com/v1", Models: []string{"MiniMax-M3", "MiniMax-M3.1-Flash", "MiniMax-M2"}},
	{ID: "volcengine", Name: "火山方舟 (Volcengine)", BaseURL: "https://ark.cn-beijing.volces.com/api/v3", Models: []string{
		"doubao-seed-2-1-pro-260915",      // 旗舰：最强推理与 Agent 能力
		"doubao-seed-2-1-turbo-260628",    // 均衡：响应快、成本低于 Pro
		"doubao-seed-2-1-flash",           // 高性价比：日常对话与轻量任务
		"doubao-seed-2-1-lite",            // 轻量：速度优先
		"doubao-seed-2-0-lite-260215",     // 上代轻量（存量可用）
		"doubao-1.5-thinking-vision-pro",  // 视觉思考：图像理解 + 深度推理
		"doubao-pro-32k",                  // 经典旗舰（稳定版）
		"doubao-pro-128k",                 // 经典长上下文
		"doubao-lite-32k",                 // 经典轻量（低成本）
	}},
	{ID: "openai", Name: "OpenAI", BaseURL: "https://api.openai.com/v1", Models: []string{"gpt-5.5", "gpt-5.4", "gpt-5.4-mini", "gpt-5.2", "gpt-4.1"}},
	{ID: "anthropic", Name: "Anthropic", BaseURL: "https://api.anthropic.com/v1", Models: []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5", "claude-sonnet-4-6"}},
	{ID: "gemini", Name: "Google Gemini", BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai", Models: []string{"gemini-4-argon", "gemini-3.8-flash", "gemini-3.1-pro-preview", "gemini-3-flash-preview"}},
	{ID: "openrouter", Name: "OpenRouter", BaseURL: "https://openrouter.ai/api/v1", Models: []string{"openrouter/auto", "anthropic/claude-sonnet-4.6", "deepseek/deepseek-v4-pro-0813", "anthropic/claude-haiku-5.5", "deepseek/deepseek-v4.1-flash"}},
	{ID: "groq", Name: "Groq", BaseURL: "https://api.groq.com/openai/v1", Models: []string{"openai/gpt-oss-120b", "moonshotai/kimi-k2-instruct", "llama-3.3-70b-versatile", "openai/gpt-oss-20b", "llama-3.1-8b-instant"}},
	{ID: "xai", Name: "xAI", BaseURL: "https://api.x.ai/v1", Models: []string{"grok-4.7", "grok-4.3", "grok-4.1-fast-non-reasoning", "grok-code-fast-1"}},
	{ID: "mistral", Name: "Mistral", BaseURL: "https://api.mistral.ai/v1", Models: []string{"mistral-large-latest", "mistral-medium-latest", "mistral-small-latest"}},
	{ID: "custom", Name: "自定义 (OpenAI 兼容)", BaseURL: "", Models: nil},
}

// FindLLMProvider 根据ID查找服务商元数据
func FindLLMProvider(id string) *LLMProviderInfo {
	for i := range LLMProviderInfos {
		if LLMProviderInfos[i].ID == id {
			return &LLMProviderInfos[i]
		}
	}
	return nil
}

// ChatCompletionsURL 把 API 根地址规范化为 chat/completions 完整端点
// 规则：已含 /chat/completions 直接返回；已带版本类尾缀（/v1、/v4、/v1beta、/openai 等）拼 /chat/completions；
// 其余拼 /v1/chat/completions。
func ChatCompletionsURL(base string) string {
	u := strings.TrimRight(strings.TrimSpace(base), "/")
	if u == "" {
		return ""
	}
	if strings.Contains(strings.ToLower(u), "/chat/completions") {
		return u
	}
	// 显式兼容端点尾缀
	lower := strings.ToLower(u)
	for _, suffix := range []string{"/openai", "/v1beta"} {
		if strings.HasSuffix(lower, suffix) {
			return u + "/chat/completions"
		}
	}
	// 末段形如 /vN 或 /vN小写字母（如 /v1、/v3、/v4、/v1compatible）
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
				return u + "/chat/completions"
			}
		}
	}
	return u + "/v1/chat/completions"
}

// newLLMID 生成 16 字节随机 hex 作为模型配置 ID
func newLLMID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return time.Now().Format("20060102150405") // 极端退化：时间戳兜底
	}
	return hex.EncodeToString(b)
}

// normalizeLLMConfig 保存前补齐派生字段：ID 为空生成；Name 为空取服务商名+模型
func normalizeLLMConfig(st *LLMSettings) *LLMSettings {
	if st.ID == "" {
		st.ID = newLLMID()
	}
	if strings.TrimSpace(st.Name) == "" {
		name := st.Provider
		if info := FindLLMProvider(st.Provider); info != nil {
			name = info.Name
		}
		if st.Model != "" {
			name += " · " + st.Model
		}
		st.Name = name
	}
	return st
}

// GetLLMConfigs 返回全部大模型配置（API Key 已解密副本），未配置返回空列表
func (m *AppConfigManager) GetLLMConfigs() []LLMSettings {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]LLMSettings, 0, len(m.config.LLMs))
	for _, st := range m.config.LLMs {
		c := *st
		c.APIKey = utils.Decrypt(c.APIKey)
		out = append(out, c)
	}
	return out
}

// GetLLMConfig 按 ID 读取单条配置（API Key 已解密），不存在返回 nil
func (m *AppConfigManager) GetLLMConfig(id string) *LLMSettings {
	if strings.TrimSpace(id) == "" {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, st := range m.config.LLMs {
		if st.ID == id {
			c := *st
			c.APIKey = utils.Decrypt(c.APIKey)
			return &c
		}
	}
	return nil
}

// GetDefaultLLMConfig 返回默认大模型配置（DefaultLLMID 失效时回退第一条），无任何配置返回 nil
func (m *AppConfigManager) GetDefaultLLMConfig() *LLMSettings {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if len(m.config.LLMs) == 0 {
		return nil
	}
	for _, st := range m.config.LLMs {
		if st.ID == m.config.DefaultLLMID {
			c := *st
			c.APIKey = utils.Decrypt(c.APIKey)
			return &c
		}
	}
	c := *m.config.LLMs[0]
	c.APIKey = utils.Decrypt(c.APIKey)
	return &c
}

// GetDefaultLLMID 返回当前默认模型 ID（未显式设置时为第一条的 ID，空列表返回空串）
func (m *AppConfigManager) GetDefaultLLMID() string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if len(m.config.LLMs) == 0 {
		return ""
	}
	for _, st := range m.config.LLMs {
		if st.ID == m.config.DefaultLLMID {
			return st.ID
		}
	}
	return m.config.LLMs[0].ID
}

// GetAutoFailoverLLM 多模型自动容灾开关（默认关闭：不改变用户既有模型选择）
func (m *AppConfigManager) GetAutoFailoverLLM() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.config == nil {
		return false
	}
	return m.config.AutoFailoverLLM
}

// SetAutoFailoverLLM 设置多模型自动容灾开关并立即落盘
func (m *AppConfigManager) SetAutoFailoverLLM(enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.config == nil {
		m.config = m.newDefaultConfig()
	}
	m.config.AutoFailoverLLM = enabled
	return m.saveFileUnsafe(m.configPath, m.config)
}

// SaveLLMConfig 新增或更新一条大模型配置并立即落盘。
// id 为空 = 新增；apiKey 为空 = 保留原值。返回保存后的配置（Key 已解密）。
// 注意：持锁期间直接 saveFileUnsafe，不调用 m.Save()（避免死锁）。
func (m *AppConfigManager) SaveLLMConfig(id, name, provider, apiKey, baseURL, model string, adv LLMAdvancedParams) (*LLMSettings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.config == nil {
		m.config = m.newDefaultConfig()
	}
	m.ensureLegacyLLMMigratedLocked()

	provider = strings.TrimSpace(provider)
	baseURL = strings.TrimSpace(baseURL)
	model = strings.TrimSpace(model)
	now := time.Now().Format(time.RFC3339)
	adv = normalizeLLMAdvanced(adv)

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

	if id != "" {
		for _, st := range m.config.LLMs {
			if st.ID != id {
				continue
			}
			st.Name = strings.TrimSpace(name)
			st.Provider = provider
			st.BaseURL = baseURL
			st.Model = model
			st.UpdatedAt = now
			if encKey != "" {
				st.APIKey = encKey
			}
			applyLLMAdvanced(st, adv)
			normalizeLLMConfig(st)
			out := *st
			out.APIKey = utils.Decrypt(out.APIKey)
			return &out, m.saveFileUnsafe(m.configPath, m.config)
		}
	}

	// 新增
	st := &LLMSettings{
		Name:      strings.TrimSpace(name),
		Provider:  provider,
		APIKey:    encKey,
		BaseURL:   baseURL,
		Model:     model,
		UpdatedAt: now,
	}
	applyLLMAdvanced(st, adv)
	normalizeLLMConfig(st)
	if encKey == "" && !utils.IsEncrypted(st.APIKey) {
		// 新增时必须带 Key（空 Key 配置无法工作）
		return nil, errLLMKeyRequired
	}
	m.config.LLMs = append(m.config.LLMs, st)
	// 首条自动成为默认
	if m.config.DefaultLLMID == "" || len(m.config.LLMs) == 1 {
		m.config.DefaultLLMID = st.ID
	}
	out := *st
	out.APIKey = utils.Decrypt(out.APIKey)
	return &out, m.saveFileUnsafe(m.configPath, m.config)
}

// DeleteLLMConfig 删除指定模型配置；删除默认项时默认回退到第一条。
func (m *AppConfigManager) DeleteLLMConfig(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.config == nil || id == "" {
		return nil
	}
	idx := -1
	for i, st := range m.config.LLMs {
		if st.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil
	}
	m.config.LLMs = append(m.config.LLMs[:idx], m.config.LLMs[idx+1:]...)
	if m.config.DefaultLLMID == id {
		if len(m.config.LLMs) > 0 {
			m.config.DefaultLLMID = m.config.LLMs[0].ID
		} else {
			m.config.DefaultLLMID = ""
		}
	}
	return m.saveFileUnsafe(m.configPath, m.config)
}

// SetDefaultLLMConfig 设置默认大模型配置
func (m *AppConfigManager) SetDefaultLLMConfig(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.config == nil || id == "" {
		return nil
	}
	for _, st := range m.config.LLMs {
		if st.ID == id {
			m.config.DefaultLLMID = id
			return m.saveFileUnsafe(m.configPath, m.config)
		}
	}
	return errLLMNotFound
}

// ensureLegacyLLMMigratedLocked 将旧版单配置 llm 节迁移为 llms 列表第一条（须持写锁）。
// 由写操作触发；只改内存，随当次写操作一并落盘。
func (m *AppConfigManager) ensureLegacyLLMMigratedLocked() {
	if m.config == nil || m.config.LLM == nil {
		return
	}
	old := *m.config.LLM
	old.ID = newLLMID()
	if strings.TrimSpace(old.Name) == "" {
		old.Name = "默认大模型"
	}
	m.config.LLMs = append(m.config.LLMs, &old)
	if m.config.DefaultLLMID == "" {
		m.config.DefaultLLMID = old.ID
	}
	m.config.LLM = nil // 旧节点清空（saveFileUnsafe 序列化时 llm 键随 omitempty 消失）
}
