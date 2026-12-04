package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/config"
)

// OCR/重排模型配置支撑域：连通性测试。
// OCR 走 OpenAI 兼容 chat/completions 视觉问答（见 llm_settings.go 的 TestVisionConnectivity），
// 重排走 /rerank 协议（Cohere/Jina 兼容形态，硅基流动同款）。

// TestRerankConnectivity 向 rerank 端点发送最小请求（query + 2 条文档）验证配置可用性。
// baseURL 为重排端点根地址（如 https://api.siliconflow.cn/v1），内部经 config.RerankURL 规范化。
// topN <=0 时使用服务端默认值。
func TestRerankConnectivity(baseURL, apiKey, model string, topN int, timeout time.Duration) TestLLMConnectivityResult {
	url := config.RerankURL(baseURL)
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
		"model":     model,
		"query":     "重排连通性测试",
		"documents": []string{"苹果是一种常见的水果", "今天天气晴朗适合出行"},
	}
	if topN > 0 {
		payload["top_n"] = topN
	}

	body, _ := json.Marshal(payload)
	client := &http.Client{Timeout: timeout}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return TestLLMConnectivityResult{URL: url, Error: "构造请求失败: " + err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))

	start := time.Now()
	resp, err := client.Do(req)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return TestLLMConnectivityResult{URL: url, Latency: latency, Error: "请求失败: " + err.Error()}
	}
	defer resp.Body.Close()

	var out struct {
		Results []struct {
			Index          int     `json:"index"`
			RelevanceScore float64 `json:"relevance_score"`
		} `json:"results"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return TestLLMConnectivityResult{URL: url, Latency: latency,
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
		return TestLLMConnectivityResult{URL: url, Latency: latency, Error: msg}
	}
	reply := fmt.Sprintf("返回 %d 条重排结果", len(out.Results))
	return TestLLMConnectivityResult{OK: true, URL: url, Latency: latency, Reply: reply}
}
