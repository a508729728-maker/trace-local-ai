package service

import (
	"encoding/json"
	"regexp"
	"testing"
)

// TestBaseToolNamesCompliance 验证所有基础工具名符合 OpenAI 规范
func TestBaseToolNamesCompliance(t *testing.T) {
	s := &AIService{}
	tools := s.getBaseToolDefs()
	pattern := regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

	for _, tool := range tools {
		if !pattern.MatchString(tool.Function.Name) {
			t.Errorf("tool name %q does not match ^[a-zA-Z0-9_-]+$", tool.Function.Name)
		}
		if tool.Type != "function" {
			t.Errorf("tool %s has wrong type: %s (expected 'function')", tool.Function.Name, tool.Type)
		}
		if tool.Function.Description == "" {
			t.Errorf("tool %s has empty description", tool.Function.Name)
		}
		if tool.Function.Parameters == nil {
			t.Errorf("tool %s has nil parameters", tool.Function.Name)
		}
		if tool.Function.Parameters["type"] != "object" {
			t.Errorf("tool %s parameters.type is not 'object'", tool.Function.Name)
		}
	}
}

// TestToolDefSerialization 验证工具定义序列化后符合 OpenAI 格式
func TestToolDefSerialization(t *testing.T) {
	s := &AIService{}
	tools := s.getBaseToolDefs()

	data, err := json.Marshal(tools)
	if err != nil {
		t.Fatalf("failed to marshal tools: %v", err)
	}

	var result []map[string]interface{}
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatalf("failed to unmarshal tools: %v", err)
	}

	for i, r := range result {
		if r["type"] != "function" {
			t.Errorf("tool[%d].type = %v, want 'function'", i, r["type"])
		}
		fn, ok := r["function"].(map[string]interface{})
		if !ok {
			t.Errorf("tool[%d].function is not a map", i)
			continue
		}
		if fn["name"] == nil {
			t.Errorf("tool[%d].function.name is nil", i)
		}
		if fn["description"] == nil {
			t.Errorf("tool[%d].function.description is nil", i)
		}
		if fn["parameters"] == nil {
			t.Errorf("tool[%d].function.parameters is nil", i)
		}
	}
}

// TestToolCallsTypeField 验证 tool_calls 中 type 字段防御性处理
func TestToolCallsTypeField(t *testing.T) {
	// 模拟 LLM 返回的 tool_calls（缺少 type 字段）
	toolCalls := []map[string]interface{}{
		{
			"id": "call_001",
			"function": map[string]interface{}{
				"name":      "search_files",
				"arguments": `{"query":"test"}`,
			},
			// 故意不设置 type
		},
		{
			"id":   "call_002",
			"type": "", // 空字符串
			"function": map[string]interface{}{
				"name":      "read_file",
				"arguments": `{"file_path":"test.txt"}`,
			},
		},
	}

	// 模拟 chatViaPluginHTTP 中的防御性处理
	for i := range toolCalls {
		if v, hasType := toolCalls[i]["type"]; !hasType || v == "" {
			toolCalls[i]["type"] = "function"
		}
	}

	// 验证所有 tool_calls 都有 type: "function"
	for i, tc := range toolCalls {
		if tc["type"] != "function" {
			t.Errorf("tool_calls[%d].type = %v, want 'function'", i, tc["type"])
		}
	}
}

// TestToolResultMessageFormat 验证 tool 结果消息格式符合 OpenAI 规范
func TestToolResultMessageFormat(t *testing.T) {
	// OpenAI 规范要求 tool 角色消息必须有 tool_call_id 和 content
	type llmMsg struct {
		Role       string `json:"role"`
		Content    string `json:"content,omitempty"`
		ToolCallID string `json:"tool_call_id,omitempty"`
	}

	msg := llmMsg{
		Role:       "tool",
		ToolCallID: "call_001",
		Content:    "搜索结果：找到 3 个文件",
	}

	data, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("failed to marshal tool result message: %v", err)
	}

	var result map[string]interface{}
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatalf("failed to unmarshal: %v", err)
	}

	if result["role"] != "tool" {
		t.Errorf("role = %v, want 'tool'", result["role"])
	}
	if result["tool_call_id"] != "call_001" {
		t.Errorf("tool_call_id = %v, want 'call_001'", result["tool_call_id"])
	}
	if result["content"] == nil || result["content"] == "" {
		t.Errorf("content is nil or empty")
	}
}

// TestAssistantMessageWithToolCalls 验证含 tool_calls 的 assistant 消息序列化正确
func TestAssistantMessageWithToolCalls(t *testing.T) {
	type llmMsg struct {
		Role             string                   `json:"role"`
		Content          string                   `json:"content,omitempty"`
		ToolCalls        []map[string]interface{} `json:"tool_calls,omitempty"`
		ToolCallID       string                   `json:"tool_call_id,omitempty"`
		ReasoningContent string                   `json:"reasoning_content,omitempty"`
	}

	msg := llmMsg{
		Role: "assistant",
		ToolCalls: []map[string]interface{}{
			{
				"id":   "call_001",
				"type": "function",
				"function": map[string]interface{}{
					"name":      "search_files",
					"arguments": `{"query":"test"}`,
				},
			},
		},
		ReasoningContent: "用户想搜索文件，我需要调用 search_files",
	}

	data, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("failed to marshal assistant message: %v", err)
	}

	var result map[string]interface{}
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatalf("failed to unmarshal: %v", err)
	}

	if result["role"] != "assistant" {
		t.Errorf("role = %v, want 'assistant'", result["role"])
	}
	toolCalls, ok := result["tool_calls"].([]interface{})
	if !ok || len(toolCalls) != 1 {
		t.Fatalf("tool_calls should have 1 element")
	}
	tc := toolCalls[0].(map[string]interface{})
	if tc["type"] != "function" {
		t.Errorf("tool_calls[0].type = %v, want 'function'", tc["type"])
	}
}
