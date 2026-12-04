package pickup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/config"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ==================== 网址导航 AI 智能分类（v0.3.0） ====================
// LLM 配置统一来自主程序设置页「大模型」（data/app_config.json llms 数组）：
//   1. ref     —— 导航持有 llm_id 引用（nav/plugin_config/llm.json），按 ID 选取
//   2. default —— 引用为空/失效时回退设置页默认模型（default_llm_id）
//   3. 无 LLM  —— 回退内置域名规则分类，导入永不中断
// Key 解密依赖 Windows DPAPI（当前用户级），导航插件进程与主程序同用户可直接解密。

// NavClassifyAI AI 智能分类模式
const NavClassifyAI = "ai"

// navAIBatchSize 每批送入 LLM 的书签条数（平衡上下文长度与单批失败重试成本）
const navAIBatchSize = 40

// NavLLMConfig 解析后的可用大模型配置
type NavLLMConfig struct {
	APIURL string `json:"api_url"`
	APIKey string `json:"-"`
	Model  string `json:"model"`
	Source string `json:"source"` // ref（按引用选取）| default（默认模型）
}

// navLLMSettings 导航大模型选择（nav/plugin_config/llm.json）
type navLLMSettings struct {
	LLMID string `json:"llm_id"` // 设置页大模型配置 ID（空 = 跟随默认）
}

// ResolveNavLLM 解析可用 LLM 配置；设置页无任何可用模型返回 nil
func (r *Runtime) ResolveNavLLM() *NavLLMConfig {
	ref := r.loadNavLLMSettings()
	if cfg := r.resolveNavLLMConfig(ref.LLMID); cfg != nil {
		r.logInfof("[NavAI] LLM resolved: source=%s id=%q model=%s", cfg.Source, ref.LLMID, cfg.Model)
		return cfg
	}
	r.logInfof("[NavAI] no LLM config available, rule fallback")
	return nil
}

// resolveNavLLMConfig 解析生效大模型配置：主程序 RPC 优先（主程序为唯一权威数据源），
// RPC 不可用时降级直读主程序配置文件（独立裸跑 / 旧版主程序），仍无可用配置返回 nil。
func (r *Runtime) resolveNavLLMConfig(byID string) *NavLLMConfig {
	if c := r.parentRPC(); c != nil {
		if items, defaultID, err := pullNavLLMItems(c); err == nil && len(items) > 0 {
			return pickNavLLM(items, defaultID, byID)
		}
	}
	return loadGlobalLLMConfig(r.PluginsDir, byID)
}

// loadNavLLMSettings 读取大模型选择（文件不存在返回零值）
func (r *Runtime) loadNavLLMSettings() navLLMSettings {
	var st navLLMSettings
	data, err := os.ReadFile(filepath.Join(r.ConfigDir(), "llm.json"))
	if err != nil {
		return navLLMSettings{}
	}
	_ = json.Unmarshal(data, &st)
	return st
}

// SaveNavLLMSettings 保存大模型选择（llm_id 为空 = 跟随默认模型）
func (r *Runtime) SaveNavLLMSettings(llmID string) error {
	st := navLLMSettings{LLMID: strings.TrimSpace(llmID)}
	data, err := json.MarshalIndent(&st, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(r.ConfigDir(), "llm.json")
	if err := os.MkdirAll(r.ConfigDir(), 0755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}

// ==================== 全局大模型配置来源（RPC 优先 / 文件降级） ====================

// navLLMItem 归一化后的大模型条目（RPC 与文件直读两条来源共用；APIKey 均为已解密明文）
type navLLMItem struct {
	ID       string
	Name     string
	Provider string
	APIKey   string
	BaseURL  string
	Model    string
}

// pullNavLLMItems 经父进程 RPC 拉取主程序权威大模型配置（Key 已由主进程解密）
func pullNavLLMItems(c *plugin.ParentRPCClient) ([]navLLMItem, string, error) {
	entries, defaultID, err := c.GetLLMConfigs()
	if err != nil {
		return nil, "", err
	}
	items := make([]navLLMItem, 0, len(entries))
	for _, e := range entries {
		items = append(items, navLLMItem{
			ID: e.ID, Name: e.Name, Provider: e.Provider,
			APIKey: e.APIKey, BaseURL: e.BaseURL, Model: e.Model,
		})
	}
	return items, defaultID, nil
}

// navGlobalLLMFile app_config.json 大模型相关节点（仅解析所需字段）
type navGlobalLLMFile struct {
	LLMs         []navGlobalLLMItem `json:"llms"`
	DefaultLLMID string             `json:"default_llm_id"`
}

// navGlobalLLMItem llms 数组单项
type navGlobalLLMItem struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Provider string `json:"provider"`
	APIKey   string `json:"api_key"`
	BaseURL  string `json:"base_url"`
	Model    string `json:"model"`
}

// navLLMItemsFromFile 直读主程序 app_config.json（降级路径；Key 为 DPAPI 密文，此处解密）
func navLLMItemsFromFile(pluginsDir string) ([]navLLMItem, string, error) {
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(pluginsDir), "data", "app_config.json"))
	if err != nil {
		return nil, "", err
	}
	var cfg navGlobalLLMFile
	if err := json.Unmarshal(stripBOM(raw), &cfg); err != nil {
		return nil, "", err
	}
	items := make([]navLLMItem, 0, len(cfg.LLMs))
	for _, it := range cfg.LLMs {
		items = append(items, navLLMItem{
			ID: it.ID, Name: it.Name, Provider: it.Provider,
			APIKey: utils.Decrypt(it.APIKey), BaseURL: it.BaseURL, Model: it.Model,
		})
	}
	return items, cfg.DefaultLLMID, nil
}

// loadGlobalLLMConfig 直读设置页「大模型」配置（降级路径）。
// byID 非空时优先按 ID 选取，未命中回退默认模型（default_llm_id，再退第一条）。
func loadGlobalLLMConfig(pluginsDir, byID string) *NavLLMConfig {
	items, defaultID, err := navLLMItemsFromFile(pluginsDir)
	if err != nil || len(items) == 0 {
		return nil
	}
	return pickNavLLM(items, defaultID, byID)
}

// pickNavLLM 按 引用 → 默认 → 首条 选择模型并补齐地址与模型名：
// 地址/模型缺省时按服务商预置值补齐；Key 为空或要素不齐返回 nil。
func pickNavLLM(items []navLLMItem, defaultID, byID string) *NavLLMConfig {
	if len(items) == 0 {
		return nil
	}
	byID = strings.TrimSpace(byID)
	sel := -1
	if byID != "" {
		for i := range items {
			if items[i].ID == byID {
				sel = i
				break
			}
		}
	}
	if sel < 0 && defaultID != "" {
		for i := range items {
			if items[i].ID == defaultID {
				sel = i
				break
			}
		}
	}
	if sel < 0 {
		sel = 0
	}
	it := items[sel]
	key := strings.TrimSpace(it.APIKey)
	if key == "" {
		return nil
	}
	base, model := strings.TrimSpace(it.BaseURL), strings.TrimSpace(it.Model)
	if base == "" || model == "" {
		if info := config.FindLLMProvider(it.Provider); info != nil {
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
	source := "default"
	if byID != "" && it.ID == byID {
		source = "ref"
	}
	return &NavLLMConfig{APIURL: config.ChatCompletionsURL(base), APIKey: key, Model: model, Source: source}
}

// NavLLMOption 设置页大模型选项（导航「选择大模型」下拉框数据源，不含敏感信息）
type NavLLMOption struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Model     string `json:"model"`
	IsDefault bool   `json:"is_default"`
}

// ListNavLLMOptions 返回设置页已配置的大模型选项列表。
// 主程序 RPC 优先（主程序为唯一权威数据源），不可用时降级直读配置文件。
func (r *Runtime) ListNavLLMOptions() []NavLLMOption {
	if c := r.parentRPC(); c != nil {
		if items, defaultID, err := pullNavLLMItems(c); err == nil && len(items) > 0 {
			return buildNavLLMOptions(items, defaultID)
		}
	}
	return listNavLLMOptionsFromFile(r.PluginsDir)
}

// listNavLLMOptionsFromFile 直读配置文件的选项列表（降级路径）
func listNavLLMOptionsFromFile(pluginsDir string) []NavLLMOption {
	items, defaultID, err := navLLMItemsFromFile(pluginsDir)
	if err != nil {
		return nil
	}
	return buildNavLLMOptions(items, defaultID)
}

// buildNavLLMOptions 归一化选项：Model 为空按服务商预置补齐；未显式指定默认时第一条视为默认。
func buildNavLLMOptions(items []navLLMItem, defaultID string) []NavLLMOption {
	if len(items) == 0 {
		return nil
	}
	opts := make([]NavLLMOption, 0, len(items))
	for i := range items {
		model := strings.TrimSpace(items[i].Model)
		if model == "" {
			if info := config.FindLLMProvider(items[i].Provider); info != nil && len(info.Models) > 0 {
				model = info.Models[0]
			}
		}
		opts = append(opts, NavLLMOption{
			ID:        items[i].ID,
			Name:      items[i].Name,
			Model:     model,
			IsDefault: items[i].ID == defaultID,
		})
	}
	if defaultID == "" && len(opts) > 0 {
		opts[0].IsDefault = true
	}
	return opts
}

// stripBOM 去除 UTF-8 BOM（部分编辑器写配置文件会带 BOM，json.Unmarshal 不容错）
func stripBOM(b []byte) []byte {
	return bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
}

// ==================== AI 分类执行 ====================

// navAIClient 极简 OpenAI 兼容 chat/completions 客户端（无历史、独立短超时，仅服务导入分类）
type navAIClient struct {
	cfg    *NavLLMConfig
	client *http.Client
}

func newNavAIClient(cfg *NavLLMConfig) *navAIClient {
	return &navAIClient{cfg: cfg, client: &http.Client{Timeout: 60 * time.Second}}
}

// chatOnce 单轮非流式对话
func (c *navAIClient) chatOnce(system, user string) (string, error) {
	body, err := json.Marshal(map[string]interface{}{
		"model":    c.cfg.Model,
		"messages": []map[string]string{{"role": "system", "content": system}, {"role": "user", "content": user}},
		"stream":   false,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequest(http.MethodPost, c.cfg.APIURL, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	resp, err := c.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("网络请求失败: %w", err)
	}
	defer resp.Body.Close()
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("解析响应失败(HTTP %d): %w", resp.StatusCode, err)
	}
	if resp.StatusCode != http.StatusOK {
		msg := "unknown"
		if out.Error != nil {
			msg = out.Error.Message
		}
		return "", fmt.Errorf("API 错误(HTTP %d): %s", resp.StatusCode, msg)
	}
	if len(out.Choices) == 0 || strings.TrimSpace(out.Choices[0].Message.Content) == "" {
		return "", fmt.Errorf("空响应")
	}
	return out.Choices[0].Message.Content, nil
}

// NavAIResult AI 分类结果
type NavAIResult struct {
	Categories []string // 与传入条目一一对应的目标分类名（失败条目已按域名规则兜底）
	Fallback   bool     // 是否发生过批级回退
	AICount    int      // AI 成功分类的条数
}

// navAIJSONStrip 剥离 LLM 输出中的 markdown 代码围栏与前后杂讯
var navAIJSONStrip = regexp.MustCompile("(?s)```(?:json)?|```")

// NavClassifyWithAI 用 LLM 为书签批次分配分类名。
// 分批请求；单批失败自动按域名规则兜底该批（导入不中断）；
// onProgress(done, total) 为空安全。folders 为全量待分类书签（含原文件夹名）。
func (r *Runtime) NavClassifyWithAI(cfg *NavLLMConfig, folders []NetscapeFolder, onProgress func(done, total int)) (*NavAIResult, error) {
	type item struct {
		folder, title, url string
	}
	var items []item
	for _, f := range folders {
		for _, it := range f.Items {
			items = append(items, item{folder: f.Name, title: it.Title, url: it.URL})
		}
	}
	if len(items) == 0 {
		return &NavAIResult{}, nil
	}
	res := &NavAIResult{Categories: make([]string, len(items))}
	client := newNavAIClient(cfg)
	const systemPrompt = "你是书签分类助手。为每个网址给出一个简短的中文分类名（2~6个字，如：代码托管、AI工具、视频、购物、学术、新闻、设计）。" +
		"只输出 JSON 数组，格式：[{\"i\":序号,\"c\":\"分类名\"}]，不要输出任何其他文字。"

	total := len(items)
	for start := 0; start < total; start += navAIBatchSize {
		end := start + navAIBatchSize
		if end > total {
			end = total
		}
		var sb strings.Builder
		for i := start; i < end; i++ {
			it := items[i]
			fmt.Fprintf(&sb, "%d. %s | %s | %s\n", i-start+1, it.title, it.url, it.folder)
		}
		cats := map[int]string{}
		if out, err := client.chatOnce(systemPrompt, sb.String()); err == nil {
			cats = parseNavAICategories(out)
		} else {
			r.logWarnf("[NavAI] batch %d-%d LLM failed: %v", start, end, err)
		}
		for i := start; i < end; i++ {
			name, ok := cats[i-start+1]
			if !ok || !validNavAICategory(name) {
				res.Categories[i] = navDomainCategory(items[i].url)
				if res.Categories[i] == "" {
					res.Categories[i] = uncategorizedFolderName
				}
				res.Fallback = true
				continue
			}
			res.Categories[i] = name
			res.AICount++
		}
		if onProgress != nil {
			onProgress(end, total)
		}
	}
	return res, nil
}

// parseNavAICategories 从 LLM 输出解析 [{"i":1,"c":"分类"}]；容错围栏/前后缀杂讯
func parseNavAICategories(out string) map[int]string {
	out = navAIJSONStrip.ReplaceAllString(out, "")
	lo, hi := strings.Index(out, "["), strings.LastIndex(out, "]")
	if lo < 0 || hi <= lo {
		return nil
	}
	var arr []struct {
		I int    `json:"i"`
		C string `json:"c"`
	}
	if json.Unmarshal([]byte(out[lo:hi+1]), &arr) != nil {
		return nil
	}
	m := make(map[int]string, len(arr))
	for _, e := range arr {
		if e.I > 0 {
			m[e.I] = strings.TrimSpace(e.C)
		}
	}
	return m
}

// validNavAICategory 校验 AI 返回的分类名可用（防注入/超长/换行）
func validNavAICategory(name string) bool {
	if name == "" || len(name) > 24 || strings.ContainsAny(name, "\n\r\"\\") {
		return false
	}
	return !strings.Contains(name, "未分类") // AI 不应把条目推回未分类，未分类只由兜底逻辑产生
}

// logInfof/logWarnf 日志输出（Logger 未初始化时静默，测试环境安全）
func (r *Runtime) logInfof(format string, args ...interface{}) {
	if r.Logger != nil {
		r.Logger.Infof(format, args...)
	}
}

func (r *Runtime) logWarnf(format string, args ...interface{}) {
	if r.Logger != nil {
		r.Logger.Warnf(format, args...)
	}
}
