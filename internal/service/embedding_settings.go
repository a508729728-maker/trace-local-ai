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

// 嵌入（Embedding/向量）模型配置支撑域：连通性测试。
// 文本嵌入与多模态嵌入共用 OpenAI 兼容 /embeddings 端点；
// 纯文本 input 对两类模型均有效（硅基流动官方 VL 模型示例即纯字符串输入），故单一测试函数服务两种配置。

// TestEmbeddingsConnectivity 向 embeddings 端点发送最小请求（单条文本）验证配置可用性。
// baseURL 为 API 根地址（如 https://api.siliconflow.cn/v1），内部经 config.EmbeddingsURL 规范化。
func TestEmbeddingsConnectivity(baseURL, apiKey, model string, timeout time.Duration) TestLLMConnectivityResult {
	url := config.EmbeddingsURL(baseURL)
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
		"input": "嵌入连通性测试",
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
		Data []struct {
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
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
	dims := 0
	if len(out.Data) > 0 {
		dims = len(out.Data[0].Embedding)
	}
	reply := fmt.Sprintf("返回 %d 条向量（%d 维）", len(out.Data), dims)
	return TestLLMConnectivityResult{OK: true, URL: url, Latency: latency, Reply: reply}
}
