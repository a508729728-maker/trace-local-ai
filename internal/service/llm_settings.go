package service

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"os"
	"strings"
	"time"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"

	"github.com/a508729728-maker/trace-local-ai/internal/config"
	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
)

// 全局大模型配置支撑域：连通性测试（文本 / 视觉）。
// 多模型场景下各消费方（vector 插件、拾取导航分类等）按 llm_id 引用设置页配置。

// TestLLMConnectivityResult 连通性测试结果（透传前端）
type TestLLMConnectivityResult struct {
	OK      bool   `json:"ok"`
	URL     string `json:"url"`              // 实际请求的 chat/completions 端点
	Latency int64  `json:"latency_ms"`       // 耗时（毫秒）
	Reply   string `json:"reply,omitempty"`  // 模型回复片段
	Error   string `json:"error,omitempty"`  // 失败原因（已翻译为用户可读消息，含错误码）
	Detail  string `json:"detail,omitempty"` // 服务商原始错误（技术细节，仅供前端 console 记录排障，不直接展示）
}

// TestLLMConnectivity 向 chat/completions 端点发送最小请求（max_tokens=1）验证配置可用性。
// baseURL 为 API 根地址（或完整端点），内部经 config.ChatCompletionsURL 规范化。
func TestLLMConnectivity(baseURL, apiKey, model string, timeout time.Duration) TestLLMConnectivityResult {
	url := config.ChatCompletionsURL(baseURL)
	if url == "" {
		return TestLLMConnectivityResult{Error: "缺少 API 地址"}
	}
	if strings.TrimSpace(model) == "" {
		return TestLLMConnectivityResult{URL: url, Error: "缺少模型 ID"}
	}
	if strings.TrimSpace(apiKey) == "" {
		return TestLLMConnectivityResult{URL: url, Error: "缺少 API Key"}
	}

	payload := map[string]interface{}{
		"model": model,
		"messages": []map[string]interface{}{
			{"role": "user", "content": "hi"},
		},
		"max_tokens": 1,
		"stream":     false,
	}
	reply, res := postChatCompletion(url, apiKey, payload, timeout)
	res.URL = url
	if res.Error == "" {
		res.Reply = reply
	}
	return res
}

// TestVisionConnectivity 向 chat/completions 端点发送带图请求验证视觉/OCR 模型可用性。
// 附带一张系统字体渲染的白底黑字文字图（base64 data URI），验证「文+图」多模态消息链路，
// 同时让模型有真实文字可识别，回复可用于人工核对识别效果（避免空白图幻觉输出乱码）。
func TestVisionConnectivity(baseURL, apiKey, model string, timeout time.Duration) TestLLMConnectivityResult {
	url := config.ChatCompletionsURL(baseURL)
	if url == "" {
		return TestLLMConnectivityResult{Error: "缺少 API 地址"}
	}
	if strings.TrimSpace(model) == "" {
		return TestLLMConnectivityResult{URL: url, Error: "缺少模型 ID"}
	}
	if strings.TrimSpace(apiKey) == "" {
		return TestLLMConnectivityResult{URL: url, Error: "缺少 API Key"}
	}

	dataURI, err := ocrTestPNGDataURI()
	if err != nil {
		return TestLLMConnectivityResult{URL: url, Error: "构造测试图片失败: " + err.Error()}
	}
	payload := map[string]interface{}{
		"model": model,
		"messages": []map[string]interface{}{
			{"role": "user", "content": []map[string]interface{}{
				{"type": "text", "text": "请识别图片中的文字，直接输出识别结果"},
				{"type": "image_url", "image_url": map[string]string{"url": dataURI}},
			}},
		},
		"max_tokens": 32,
		"stream":     false,
	}
	reply, res := postChatCompletion(url, apiKey, payload, timeout)
	res.URL = url
	if res.Error == "" {
		res.Reply = reply
	}
	return res
}

// postChatCompletion 发送 chat/completions 请求并解析回复（文本/视觉连通性测试共用通道）。
// 成功时返回回复文本，res.OK=true；失败时 res.Error 说明原因。
func postChatCompletion(url, apiKey string, payload map[string]interface{}, timeout time.Duration) (string, TestLLMConnectivityResult) {
	body, _ := json.Marshal(payload)

	client := &http.Client{Timeout: timeout}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", TestLLMConnectivityResult{Error: "构造请求失败: " + err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))

	start := time.Now()
	resp, err := client.Do(req)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return "", TestLLMConnectivityResult{Latency: latency, Error: "请求失败: " + err.Error()}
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
		return "", TestLLMConnectivityResult{Latency: latency,
			Error: fmt.Sprintf("响应解析失败 (HTTP %d)", resp.StatusCode)}
	}
	if resp.StatusCode != http.StatusOK {
		msg := ""
		if out.Error != nil {
			msg = out.Error.Message
		}
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		// 错误码规范 §6：后端出口统一翻译——用户看可读消息（含错误码），
		// 服务商原始技术错误放 Detail 供前端 console 记录，不直接展示
		readable, detail := translateLLMProviderError(resp.StatusCode, msg)
		return "", TestLLMConnectivityResult{Latency: latency, Error: readable, Detail: detail}
	}
	reply := ""
	if len(out.Choices) > 0 {
		reply = strings.TrimSpace(out.Choices[0].Message.Content)
	}
	return reply, TestLLMConnectivityResult{OK: true, Latency: latency}
}

// translateLLMProviderError 把服务商（OpenAI 兼容端点）返回的原始错误翻译为
// 用户可读消息（附错误码，规范 §5.5 展示约定），并返回原始错误供日志/console 记录。
// 匹配顺序敏感：模型未开通（not activated）必须先于模型不存在（does not exist）判定，
// 余额/欠费先于通用认证判定。未命中关键字时回退 HTTP 状态码通用提示。
func translateLLMProviderError(statusCode int, raw string) (readable, detail string) {
	detail = raw
	s := strings.ToLower(raw)
	var code int
	switch {
	case strings.Contains(s, "has not activated") || strings.Contains(s, "not been activated") ||
		strings.Contains(s, "has not been enabled"):
		code = pkgerrors.ErrModelNotActivated
	case strings.Contains(s, "does not exist or you do not have access") ||
		strings.Contains(s, "model not exist") || strings.Contains(s, "model does not exist") ||
		strings.Contains(s, "model not found") || strings.Contains(s, "no such model") ||
		(strings.Contains(s, "model") && strings.Contains(s, "does not exist")):
		code = pkgerrors.ErrModelNotFound
	case strings.Contains(s, "insufficient balance") || strings.Contains(s, "balance") ||
		strings.Contains(s, "欠费") || strings.Contains(s, "余额不足") ||
		strings.Contains(s, "quota exhausted") || strings.Contains(s, "arrears"):
		code = pkgerrors.ErrBalanceInsufficient
	case statusCode == http.StatusPaymentRequired:
		code = pkgerrors.ErrBalanceInsufficient
	case strings.Contains(s, "invalid api key") || strings.Contains(s, "invalid api-key") ||
		strings.Contains(s, "unauthorized") || strings.Contains(s, "authentication") ||
		strings.Contains(s, "认证失败") || strings.Contains(s, "鉴权失败") || strings.Contains(s, "令牌无效"):
		code = pkgerrors.ErrAuthFailed
	case statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden:
		code = pkgerrors.ErrAuthFailed
	case strings.Contains(s, "rate limit") || strings.Contains(s, "too many requests") ||
		strings.Contains(s, "请求过于频繁"):
		code = pkgerrors.ErrRateLimited
	case statusCode == http.StatusTooManyRequests:
		code = pkgerrors.ErrRateLimited
	default:
		code = 0 // 未命中已知模式：给通用提示，避免英文技术原文暴露给用户
	}

	if code == 0 {
		return fmt.Sprintf("服务商连接异常（HTTP %d），请检查 API Key、模型 ID 与网络后重试", statusCode), detail
	}
	return fmt.Sprintf("%s（错误码 %d）", pkgerrors.ErrorMessage(code), code), detail
}

// ocrTestExpect 测试图内渲染的文本（识别正常时回复应包含 "OCR 12345"）
const ocrTestExpect = "OCR 12345"

// ocrTestPNGDataURI 生成带真实文字的测试图 data URI（云端 OCR 连通性测试用）。
// 旧版为 4x4 纯白图：模型面对无字空白图产生幻觉输出（乱码/随机字符），
// 测试虽能验证连通性但回复不可读。改为系统字体渲染白底黑字真实文字。
// 字体加载链：中文字体（微软雅黑/黑体，渲染「你好 OCR 12345」）
// → Arial（无中文字形，仅渲染 ASCII「OCR 12345」）→ 内置 basicfont 兜底。
func ocrTestPNGDataURI() (string, error) {
	tries := []struct {
		font string
		text string
	}{
		{`C:\Windows\Fonts\msyh.ttc`, "你好 " + ocrTestExpect},
		{`C:\Windows\Fonts\simhei.ttf`, "你好 " + ocrTestExpect},
		{`C:\Windows\Fonts\arial.ttf`, ocrTestExpect}, // Arial 无中文字形，仅渲染 ASCII 部分
	}
	for _, tr := range tries {
		if img := renderTextImage(tr.font, tr.text); img != nil {
			return pngDataURI(img)
		}
	}
	if img := renderBasicTextImage(ocrTestExpect); img != nil {
		return pngDataURI(img)
	}
	return "", fmt.Errorf("无可用字体")
}

// renderTextImage 用指定系统字体渲染一行白底黑字文本，字体缺失/解析失败返回 nil
func renderTextImage(fontPath, s string) image.Image {
	data, err := os.ReadFile(fontPath)
	if err != nil {
		return nil
	}
	ft, err := opentype.Parse(data)
	if err != nil {
		return nil
	}
	face, err := opentype.NewFace(ft, &opentype.FaceOptions{Size: 36, DPI: 72})
	if err != nil {
		return nil
	}
	img := image.NewRGBA(image.Rect(0, 0, 460, 90))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.White}, image.Point{}, draw.Src)
	d := &font.Drawer{Dst: img, Src: image.Black, Face: face, Dot: fixed.P(20, 60)}
	d.DrawString(s)
	return img
}

// renderBasicTextImage 兜底渲染：内置 basicfont（仅 ASCII）3 倍最近邻放大
func renderBasicTextImage(s string) image.Image {
	w := len(s)*8 + 40
	small := image.NewRGBA(image.Rect(0, 0, w, 30))
	draw.Draw(small, small.Bounds(), &image.Uniform{color.White}, image.Point{}, draw.Src)
	d := &font.Drawer{Dst: small, Src: image.Black, Face: basicfont.Face7x13, Dot: fixed.P(20, 20)}
	d.DrawString(s)
	img := image.NewRGBA(image.Rect(0, 0, w*3, 90))
	xdraw.NearestNeighbor.Scale(img, img.Bounds(), small, small.Bounds(), xdraw.Src, nil)
	return img
}

// pngDataURI 把图像编码为 PNG data URI
func pngDataURI(img image.Image) (string, error) {
	buf := &bytes.Buffer{}
	if err := png.Encode(buf, img); err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}
