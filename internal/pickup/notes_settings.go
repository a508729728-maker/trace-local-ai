package pickup

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/config"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ==================== 独立版设置（关于 / 模型配置） ====================
// 托管模式（主程序内打开）的大模型唯一权威源仍是主程序 app_config.json；
// 独立裸跑时没有主程序配置，改由插件本地 plugin_config/llm_local.json 提供，
// Key 经 Windows DPAPI 加密（与主程序同一套 utils.Encrypt/Decrypt）。

// notesLLMLocal 独立版本地模型配置
type notesLLMLocal struct {
	Provider string `json:"provider"`
	BaseURL  string `json:"base_url"`
	Model    string `json:"model"`
	APIKey   string `json:"api_key"` // DPAPI 密文
}

// notesLocalLLMPath 本地模型配置文件路径
func (r *Runtime) notesLocalLLMPath() string {
	return filepath.Join(r.ConfigDir(), "llm_local.json")
}

// notesLLMHint 无可用模型时的提示：独立版引导到插件内「设置 → 模型配置」
func (r *Runtime) notesLLMHint() string {
	if r.Standalone {
		return "未配置大模型：请点左下角「设置 → 模型配置」填写服务商与 API Key"
	}
	return "未检测到可用大模型，请先在主程序「设置 → 大模型」中配置"
}

// loadNotesLocalLLMFile 读取本地配置（文件不存在/损坏返回零值）
func (r *Runtime) loadNotesLocalLLMFile() notesLLMLocal {
	var st notesLLMLocal
	data, err := os.ReadFile(r.notesLocalLLMPath())
	if err != nil {
		return st
	}
	_ = json.Unmarshal(data, &st)
	return st
}

// loadNotesLocalLLM 本地配置 → 可用 NavLLMConfig；Key/地址/模型任一缺失返回 nil
func (r *Runtime) loadNotesLocalLLM() *NavLLMConfig {
	st := r.loadNotesLocalLLMFile()
	key := strings.TrimSpace(utils.Decrypt(st.APIKey))
	if key == "" {
		return nil
	}
	base, model := strings.TrimSpace(st.BaseURL), strings.TrimSpace(st.Model)
	if base == "" || model == "" {
		if info := config.FindLLMProvider(st.Provider); info != nil {
			if base == "" {
				base = info.BaseURL
			}
			if model == "" && len(info.Models) > 0 {
				model = info.Models[0]
			}
		}
	}
	if base == "" || model == "" {
		return nil
	}
	return &NavLLMConfig{APIURL: config.ChatCompletionsURL(base), APIKey: key, Model: model, Source: "local"}
}

// NotesSettingsInfo 设置面板数据：关于 + 模型配置（不含 Key 明文）
func (s *HostService) NotesSettingsInfo() map[string]interface{} {
	st := s.rt.loadNotesLocalLLMFile()
	hasKey := strings.TrimSpace(utils.Decrypt(st.APIKey)) != ""
	out := map[string]interface{}{
		"version":      AppVersion,
		"standalone":   s.rt.Standalone,
		"llm_provider": st.Provider,
		"llm_base_url": st.BaseURL,
		"llm_model":    st.Model,
		"has_key":      hasKey,
		"providers":    config.LLMProviderInfos,
		"data_dir":     s.NotesDataDir(),
	}
	return out
}

// NotesSettingsSaveLLM 保存独立版本地模型配置。
// api_key 留空表示保留已保存的 Key；保存后 AI 入口无需重启即可生效。
func (s *HostService) NotesSettingsSaveLLM(provider, baseURL, model, apiKey string) error {
	if !s.rt.Standalone {
		return fmt.Errorf("主程序内运行时请使用主程序「设置 → 大模型」配置模型")
	}
	provider = strings.TrimSpace(provider)
	base := strings.TrimSpace(baseURL)
	md := strings.TrimSpace(model)
	if info := config.FindLLMProvider(provider); info != nil {
		if base == "" {
			base = info.BaseURL
		}
		if md == "" && len(info.Models) > 0 {
			md = info.Models[0]
		}
	}
	if base == "" || md == "" {
		return fmt.Errorf("API 地址与模型不能为空")
	}

	old := s.rt.loadNotesLocalLLMFile()
	key := strings.TrimSpace(apiKey)
	if key == "" {
		key = utils.Decrypt(old.APIKey) // 留空沿用旧 Key
	}
	if key == "" {
		return fmt.Errorf("请填写 API Key")
	}
	enc := utils.Encrypt(key)
	if enc == "" {
		return fmt.Errorf("API Key 加密失败，未保存")
	}

	next := notesLLMLocal{Provider: provider, BaseURL: base, Model: md, APIKey: enc}
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	path := s.rt.notesLocalLLMPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}
	s.rt.logInfof("[NotesSettings] local LLM saved: provider=%s model=%s", provider, md)
	return nil
}
