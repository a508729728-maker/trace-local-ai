package pickup

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ==================== OCR 引擎选择（截图/剪贴板共用） ====================
// 引擎三档：mobile（本地轻量）/ server（本地高精度）/ cloud（云端，主程序配置）。
// cloud 引擎识别失败自动回退本地模型（回退档位见 localTierForEngine），保证识别不中断。

const (
	ocrEngineFile   = "ocr.json"
	ocrEngineMobile = "mobile"
	ocrEngineServer = "server"
	ocrEngineCloud  = "cloud"
)

// ocrEngineSettings 引擎选择持久化（plugin_config/ocr.json）
type ocrEngineSettings struct {
	Engine string `json:"engine"`
}

// NormalizeOCREngine 引擎值规范化（空/非法回退 mobile）
func NormalizeOCREngine(e string) string {
	switch strings.TrimSpace(strings.ToLower(e)) {
	case ocrEngineServer:
		return ocrEngineServer
	case ocrEngineCloud:
		return ocrEngineCloud
	default:
		return ocrEngineMobile
	}
}

// localTierForEngine 引擎对应的本地模型档位：server 引擎用 server 档，
// mobile/cloud 引擎用 mobile 档（cloud 的本地保底固定轻量档，避免双档并存心智负担）。
func localTierForEngine(engine string) string {
	if NormalizeOCREngine(engine) == ocrEngineServer {
		return ocrEngineServer
	}
	return ocrEngineMobile
}

// sharedOCREnginePath 共享引擎选择文件：<共享根>/ocr.json，所有插件读写同一份
func (r *Runtime) sharedOCREnginePath() string {
	return filepath.Join(r.sharedOCRDir(), ocrEngineFile)
}

// legacyOCREnginePath 旧版插件级引擎选择文件（plugin_config/ocr.json），仅用于迁移与降级
func (r *Runtime) legacyOCREnginePath() string {
	return filepath.Join(r.ConfigDir(), ocrEngineFile)
}

// readOCREngineFile 读取并解析引擎配置；文件缺失/损坏/字段为空时返回 ok=false
func readOCREngineFile(path string) (ocrEngineSettings, bool) {
	var st ocrEngineSettings
	data, err := os.ReadFile(path)
	if err != nil {
		return st, false
	}
	if err := json.Unmarshal(data, &st); err != nil || strings.TrimSpace(st.Engine) == "" {
		return st, false
	}
	return st, true
}

// LoadOCREngine 读取引擎选择：共享配置优先；缺失时读取旧版插件级配置并迁移到共享目录。
func (r *Runtime) LoadOCREngine() string {
	if st, ok := readOCREngineFile(r.sharedOCREnginePath()); ok {
		return NormalizeOCREngine(st.Engine)
	}
	if st, ok := readOCREngineFile(r.legacyOCREnginePath()); ok {
		engine := NormalizeOCREngine(st.Engine)
		_ = r.SaveOCREngine(engine) // 迁移失败下次读取会再试，不影响本次结果
		return engine
	}
	return ocrEngineMobile
}

// EngineExplicitlySet 用户是否显式选择过引擎。
// 剪贴板插件没有引擎切换 UI，默认走「有云配置优先云端」；但用户一旦在截图插件
// 显式选择了 mobile，剪贴板应尊重同一份共享配置，不再自动升级云端。
func (r *Runtime) EngineExplicitlySet() bool {
	if _, ok := readOCREngineFile(r.sharedOCREnginePath()); ok {
		return true
	}
	if _, ok := readOCREngineFile(r.legacyOCREnginePath()); ok {
		return true
	}
	return false
}

// SaveOCREngine 保存引擎选择（写共享目录；共享目录不可写时回退旧版插件级配置）。
func (r *Runtime) SaveOCREngine(engine string) error {
	st := ocrEngineSettings{Engine: NormalizeOCREngine(engine)}
	data, err := json.MarshalIndent(&st, "", "  ")
	if err != nil {
		return err
	}
	shared := r.sharedOCREnginePath()
	if err := os.MkdirAll(filepath.Dir(shared), 0755); err == nil {
		if err := writeFileAtomic(shared, data); err == nil {
			return nil
		}
	}
	legacy := r.legacyOCREnginePath()
	if err := os.MkdirAll(filepath.Dir(legacy), 0755); err != nil {
		return err
	}
	return writeFileAtomic(legacy, data)
}

// writeFileAtomic 先写进程级临时文件再原子改名，避免多插件并发写产生半截 JSON。
func writeFileAtomic(path string, data []byte) error {
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// SetEngine 切换 OCR 引擎（截图插件 UI 调用，持久化记住选择）。
// 本地档位变化时销毁已加载会话，下次识别按新档位重新加载。
func (o *OCRService) SetEngine(engine string) error {
	prev := o.rt.LoadOCREngine()
	if err := o.rt.SaveOCREngine(engine); err != nil {
		return err
	}
	if localTierForEngine(prev) != localTierForEngine(engine) {
		o.closeSessions()
	}
	o.rt.Logger.Infof("[OCR] Engine switched: %s -> %s", prev, engine)
	return nil
}

// ==================== 云端 OCR 配置解析（RPC 优先 / 文件降级） ====================

// ResolveGlobalOCR 解析主程序「大模型设置 → OCR 模型」配置：
// 1. 父进程 RPC（主程序为唯一权威数据源，Key 已由主进程解密）；
// 2. RPC 不可用（独立裸跑/旧版主程序）时直读 data/app_config.json 的 ocr_model 节点并本地解密。
// 未配置或要素不齐返回 nil。
func (r *Runtime) ResolveGlobalOCR() *plugin.OCRModelConfig {
	if c := r.parentRPC(); c != nil {
		if ocr, _, err := c.GetOCRModelSettings(); err == nil && ocr != nil {
			if cloudOCRUsable(ocr.APIKey, ocr.BaseURL, ocr.Model) {
				return ocr
			}
			return nil
		}
	}
	return globalOCRFromFile(r.PluginsDir)
}

// cloudOCRUsable 云端识别三要素齐备（Key/BaseURL/Model）
func cloudOCRUsable(key, baseURL, model string) bool {
	return strings.TrimSpace(key) != "" &&
		strings.TrimSpace(baseURL) != "" &&
		strings.TrimSpace(model) != ""
}

// globalOCRFile app_config.json 的 ocr_model 节点（仅解析所需字段）
type globalOCRFile struct {
	OCRModel *struct {
		Provider string `json:"provider"`
		APIKey   string `json:"api_key"`
		BaseURL  string `json:"base_url"`
		Model    string `json:"model"`
	} `json:"ocr_model"`
}

// globalOCRFromFile 直读主程序配置（降级路径；Key 为 DPAPI 密文，此处解密）
func globalOCRFromFile(pluginsDir string) *plugin.OCRModelConfig {
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(pluginsDir), "data", "app_config.json"))
	if err != nil {
		return nil
	}
	var cfg globalOCRFile
	if err := json.Unmarshal(stripBOM(raw), &cfg); err != nil || cfg.OCRModel == nil {
		return nil
	}
	m := cfg.OCRModel
	key := utils.Decrypt(m.APIKey)
	if !cloudOCRUsable(key, m.BaseURL, m.Model) {
		return nil
	}
	return &plugin.OCRModelConfig{
		Provider: m.Provider,
		APIKey:   key,
		BaseURL:  m.BaseURL,
		Model:    m.Model,
	}
}

// ==================== 云端 OCR 客户端（OpenAI 兼容 vision） ====================

// ocrCloudPrompt 云端识别提示词：要求按原始行序输出纯文本，便于直接落剪贴板
const ocrCloudPrompt = "请识别图片中的全部文字，按原始阅读顺序逐行输出纯文本，不要添加任何解释、标注或多余符号。"

// RecognizeCloudImage 云端图片 OCR 的导出包装：供主进程 ai.ocr_image 公共服务复用，
// 避免在 service 层重复实现一套 OpenAI 兼容 vision 客户端。
// cfg 须为已解密配置（主进程 AppConfigManager.GetOCRModel 返回值即解密副本）。
func RecognizeCloudImage(cfg *plugin.OCRModelConfig, pngPath string, timeout time.Duration) (string, error) {
	return cloudOCRRecognize(cfg, pngPath, timeout)
}

// cloudOCRRecognize 云端图片文字识别：PNG → base64 dataURL →
// POST {base_url}/chat/completions（vision 消息格式）→ choices[0].message.content。
func cloudOCRRecognize(cfg *plugin.OCRModelConfig, pngPath string, timeout time.Duration) (string, error) {
	if cfg == nil {
		return "", fmt.Errorf("云端 OCR 未配置")
	}
	data, err := os.ReadFile(pngPath)
	if err != nil {
		return "", fmt.Errorf("读取图片失败: %w", err)
	}
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)

	payload := map[string]interface{}{
		"model": cfg.Model,
		"messages": []map[string]interface{}{
			{
				"role": "user",
				"content": []map[string]interface{}{
					{"type": "image_url", "image_url": map[string]string{"url": dataURL}},
					{"type": "text", "text": ocrCloudPrompt},
				},
			},
		},
		"max_tokens":  2048,
		"temperature": 0.1,
		"stream":      false,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	url := strings.TrimSuffix(strings.TrimSpace(cfg.BaseURL), "/") + "/chat/completions"
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+cfg.APIKey)

	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("请求失败: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", fmt.Errorf("读取响应失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(raw))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return "", fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg)
	}

	var reply struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		return "", fmt.Errorf("解析响应失败: %w", err)
	}
	if reply.Error != nil && strings.TrimSpace(reply.Error.Message) != "" {
		return "", fmt.Errorf("云端返回错误: %s", reply.Error.Message)
	}
	if len(reply.Choices) == 0 {
		return "", fmt.Errorf("云端未返回识别结果")
	}
	text := strings.TrimSpace(reply.Choices[0].Message.Content)
	if text == "" {
		return "", fmt.Errorf("云端识别结果为空")
	}
	return text, nil
}
