package service

import (
	"encoding/json"
	"testing"
)

// TestGetBaseToolDefs 测试基础工具定义
func TestGetBaseToolDefs(t *testing.T) {
	s := &AIService{}
	tools := s.getBaseToolDefs()

	if len(tools) != 8 {
		t.Errorf("expected 8 base tools, got %d", len(tools))
	}

	expectedNames := map[string]bool{
		"search_files":   true,
		"search_media":   true,
		"read_file":      true,
		"create_file":    true,
		"delete_file":    true,
		"list_directory": true,
		"open_ui":        true,
		"ask_user":       true,
	}

	found := make(map[string]bool)
	for _, tool := range tools {
		if tool.Type != "function" {
			t.Errorf("tool %s has wrong type: %s", tool.Function.Name, tool.Type)
		}
		found[tool.Function.Name] = true

		// 验证 search_files 的 required 参数
		if tool.Function.Name == "search_files" {
			required, ok := tool.Function.Parameters["required"].([]string)
			if !ok || len(required) != 1 || required[0] != "query" {
				t.Errorf("search_files missing required query param")
			}
		}
		// 验证 search_media 的 required 参数
		if tool.Function.Name == "search_media" {
			required, ok := tool.Function.Parameters["required"].([]string)
			if !ok || len(required) != 1 || required[0] != "query" {
				t.Errorf("search_media missing required query param")
			}
		}
		if tool.Function.Name == "create_file" {
			required, ok := tool.Function.Parameters["required"].([]string)
			if !ok || len(required) != 2 {
				t.Errorf("create_file should have 2 required params, got %d", len(required))
			}
		}
		// 验证 open_ui 的 required 参数（阶段三阶梯三：自然语言转界面动作）
		if tool.Function.Name == "open_ui" {
			required, ok := tool.Function.Parameters["required"].([]string)
			if !ok || len(required) != 1 || required[0] != "action" {
				t.Errorf("open_ui missing required action param")
			}
		}
	}

	for name := range expectedNames {
		if !found[name] {
			t.Errorf("missing tool: %s", name)
		}
	}
}

// TestGetToolDefs 测试完整工具列表
func TestGetToolDefs(t *testing.T) {
	s := &AIService{}
	tools := s.getToolDefs()

	// 没有插件管理器时，应只有基础工具
	if len(tools) != 8 {
		t.Errorf("expected 8 tools (base only, no plugin), got %d", len(tools))
	}

	// getToolDefs 返回的基础工具顺序应与 getBaseToolDefs 一致
	baseTools := s.getBaseToolDefs()
	for i, tool := range tools {
		if tool.Function.Name != baseTools[i].Function.Name {
			t.Errorf("tool order mismatch at index %d: got %s, want %s",
				i, tool.Function.Name, baseTools[i].Function.Name)
		}
	}
}

// TestToolDefsSerialization 测试工具定义序列化
func TestToolDefsSerialization(t *testing.T) {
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

	if len(result) != len(tools) {
		t.Errorf("marshal/unmarshal roundtrip: expected %d, got %d", len(tools), len(result))
	}

	// 验证 JSON 包含 OpenAI Function Calling 格式的 type 字段
	for _, r := range result {
		if r["type"] != "function" {
			t.Errorf("tool type is not 'function': %v", r["type"])
		}
	}
}
