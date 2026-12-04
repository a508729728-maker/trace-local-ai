package service

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// StreamEvent 流式事件类型
type StreamEventType string

const (
	EventContent   StreamEventType = "content"
	EventReasoning StreamEventType = "reasoning"
	EventToolCall  StreamEventType = "tool_call"
	EventDone      StreamEventType = "done"
	EventError     StreamEventType = "error"
)

// StreamEvent 流式事件
type StreamEvent struct {
	Type     StreamEventType `json:"type"`
	Content  string          `json:"content,omitempty"`
	ToolCall *ToolCallDelta  `json:"tool_call,omitempty"`
	Error    string          `json:"error,omitempty"`
}

// ToolCallDelta 工具调用增量
type ToolCallDelta struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ModelAdapter 模型适配器接口
// 支持 Kimi/DeepSeek/GPT/豆包等不同模型的流式解析
type ModelAdapter interface {
	// StreamChat 发起流式对话，返回事件通道
	StreamChat(apiURL, apiKey, modelName string, messages []model.ChatMessage, tools []map[string]interface{}) (<-chan StreamEvent, error)
	// ModelName 返回适配器名称
	ModelName() string
}

// OpenAICompatibleAdapter OpenAI 兼容格式适配器（通用兜底）
// 支持标准 OpenAI API 格式的流式响应解析
// 若解析失败，尝试纯文本提取，仍失败则返回错误
type OpenAICompatibleAdapter struct {
	client *http.Client
	logger *utils.Logger
}

// NewOpenAICompatibleAdapter 创建 OpenAI 兼容适配器
func NewOpenAICompatibleAdapter(logger *utils.Logger) *OpenAICompatibleAdapter {
	return &OpenAICompatibleAdapter{
		client: &http.Client{Timeout: 120 * time.Second},
		logger: logger,
	}
}

func (a *OpenAICompatibleAdapter) ModelName() string {
	return "openai-compatible"
}

// StreamChat 实现 OpenAI 兼容流式对话
func (a *OpenAICompatibleAdapter) StreamChat(apiURL, apiKey, modelName string, messages []model.ChatMessage, tools []map[string]interface{}) (<-chan StreamEvent, error) {
	reqBody := map[string]interface{}{
		"model":    modelName,
		"messages": messages,
		"stream":   true,
	}
	if len(tools) > 0 {
		reqBody["tools"] = tools
		reqBody["tool_choice"] = "auto"
	}

	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequest("POST", apiURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("http request: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, fmt.Errorf("api error (status %d): %s", resp.StatusCode, string(body))
	}

	eventCh := make(chan StreamEvent, 100)
	go a.parseSSEStream(resp.Body, eventCh)
	return eventCh, nil
}

// parseSSEStream 解析 SSE 流式响应
func (a *OpenAICompatibleAdapter) parseSSEStream(body io.ReadCloser, eventCh chan StreamEvent) {
	defer body.Close()
	defer close(eventCh)

	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024) // 增大缓冲区
	hasToolCall := false

	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		if data == "[DONE]" {
			eventCh <- StreamEvent{Type: EventDone}
			return
		}

		var chunk struct {
			Choices []struct {
				Delta struct {
					Content          string            `json:"content"`
					ReasoningContent string            `json:"reasoning_content"`
					ToolCalls        []json.RawMessage `json:"tool_calls"`
				} `json:"delta"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			// 尝试纯文本提取（兜底）
			if !hasToolCall {
				if text := extractTextContent(data); text != "" {
					eventCh <- StreamEvent{Type: EventContent, Content: text}
				}
			}
			continue
		}

		if len(chunk.Choices) == 0 {
			continue
		}
		delta := chunk.Choices[0].Delta

		// 处理 tool_calls
		if len(delta.ToolCalls) > 0 {
			hasToolCall = true
			for _, tc := range delta.ToolCalls {
				var toolCall struct {
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				}
				if err := json.Unmarshal(tc, &toolCall); err != nil {
					continue
				}
				eventCh <- StreamEvent{
					Type: EventToolCall,
					ToolCall: &ToolCallDelta{
						ID:        toolCall.ID,
						Name:      toolCall.Function.Name,
						Arguments: toolCall.Function.Arguments,
					},
				}
			}
			continue
		}

		// 处理文本内容
		if delta.Content != "" {
			eventCh <- StreamEvent{Type: EventContent, Content: delta.Content}
		} else if delta.ReasoningContent != "" {
			eventCh <- StreamEvent{Type: EventReasoning, Content: delta.ReasoningContent}
		}

		// 检查 finish_reason
		if chunk.Choices[0].FinishReason == "stop" {
			eventCh <- StreamEvent{Type: EventDone}
		}
	}

	if err := scanner.Err(); err != nil {
		eventCh <- StreamEvent{Type: EventError, Error: fmt.Sprintf("stream read error: %v", err)}
	}
}

// extractTextContent 纯文本提取（JSON 解析失败时兜底）
func extractTextContent(data string) string {
	// 尝试从 content 字段提取
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(data), &raw); err != nil {
		return ""
	}
	if choices, ok := raw["choices"]; ok {
		var choicesArr []map[string]json.RawMessage
		if err := json.Unmarshal(choices, &choicesArr); err == nil && len(choicesArr) > 0 {
			if delta, ok := choicesArr[0]["delta"]; ok {
				var deltaMap map[string]interface{}
				if err := json.Unmarshal(delta, &deltaMap); err == nil {
					if content, ok := deltaMap["content"].(string); ok {
						return content
					}
				}
			}
		}
	}
	return ""
}

// ModelAdapterFactory 模型适配器工厂
type ModelAdapterFactory struct {
	adapters map[string]ModelAdapter
	logger   *utils.Logger
}

// Register 注册适配器
func (f *ModelAdapterFactory) Register(name string, adapter ModelAdapter) {
	f.adapters[name] = adapter
}
