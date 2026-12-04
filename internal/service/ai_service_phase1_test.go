package service

import (
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

func TestGetMaxToolRounds_Default(t *testing.T) {
	svc := NewAIService(utils.NewLogger())
	rounds := svc.getMaxToolRounds()
	if rounds != 8 {
		t.Errorf("default maxToolRounds should be 8, got %d", rounds)
	}
}

func TestGetMaxToolRounds_FromConfig(t *testing.T) {
	svc := NewAIService(utils.NewLogger())
	// 模拟注入配置
	svc.configService = &ConfigService{
		data: &model.AppConfig{
			Stream: model.StreamConfig{
				MaxToolRounds: 5,
			},
		},
	}
	rounds := svc.getMaxToolRounds()
	if rounds != 5 {
		t.Errorf("maxToolRounds from config should be 5, got %d", rounds)
	}
}

func TestGetContextWindowRounds_Default(t *testing.T) {
	svc := NewAIService(utils.NewLogger())
	rounds := svc.getContextWindowRounds()
	if rounds != 4 {
		t.Errorf("default contextWindowRounds should be 4, got %d", rounds)
	}
}

func TestTrimContextWindow_NoTrim(t *testing.T) {
	svc := NewAIService(utils.NewLogger())
	svc.configService = &ConfigService{
		data: &model.AppConfig{
			Stream: model.StreamConfig{
				ContextWindowRounds: 4,
			},
		},
	}

	// 3轮对话 = 6条消息，不超过4轮，不应截断
	messages := []model.ChatMessage{
		{Role: "user", Content: "q1"},
		{Role: "assistant", Content: "a1"},
		{Role: "user", Content: "q2"},
		{Role: "assistant", Content: "a2"},
		{Role: "user", Content: "q3"},
		{Role: "assistant", Content: "a3"},
	}

	result := svc.trimContextWindow(messages)
	if len(result) != 6 {
		t.Errorf("should not trim, expected 6, got %d", len(result))
	}
}

func TestTrimContextWindow_WithTrim(t *testing.T) {
	svc := NewAIService(utils.NewLogger())
	svc.configService = &ConfigService{
		data: &model.AppConfig{
			Stream: model.StreamConfig{
				ContextWindowRounds: 2, // 只保留2轮
			},
		},
	}

	// 5轮对话 = 10条消息，超过2轮，应截断到2轮（4条）
	messages := []model.ChatMessage{
		{Role: "user", Content: "q1"},
		{Role: "assistant", Content: "a1"},
		{Role: "user", Content: "q2"},
		{Role: "assistant", Content: "a2"},
		{Role: "user", Content: "q3"},
		{Role: "assistant", Content: "a3"},
		{Role: "user", Content: "q4"},
		{Role: "assistant", Content: "a4"},
		{Role: "user", Content: "q5"},
		{Role: "assistant", Content: "a5"},
	}

	result := svc.trimContextWindow(messages)
	if len(result) != 4 {
		t.Errorf("should trim to 4, got %d: %v", len(result), result)
	}
	// 验证保留的是最后2轮
	if result[0].Content != "q4" {
		t.Errorf("first should be q4, got %s", result[0].Content)
	}
	if result[3].Content != "a5" {
		t.Errorf("last should be a5, got %s", result[3].Content)
	}
}

func TestTrimContextWindow_WithSystem(t *testing.T) {
	svc := NewAIService(utils.NewLogger())
	svc.configService = &ConfigService{
		data: &model.AppConfig{
			Stream: model.StreamConfig{
				ContextWindowRounds: 2,
			},
		},
	}

	// system消息 + 5轮对话
	messages := []model.ChatMessage{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "q1"},
		{Role: "assistant", Content: "a1"},
		{Role: "user", Content: "q2"},
		{Role: "assistant", Content: "a2"},
		{Role: "user", Content: "q3"},
		{Role: "assistant", Content: "a3"},
		{Role: "user", Content: "q4"},
		{Role: "assistant", Content: "a4"},
		{Role: "user", Content: "q5"},
		{Role: "assistant", Content: "a5"},
	}

	result := svc.trimContextWindow(messages)
	// system(1) + 2轮(4) = 5
	if len(result) != 5 {
		t.Errorf("should have system + 2 rounds = 5, got %d", len(result))
	}
	if result[0].Role != "system" {
		t.Error("first should be system")
	}
	if result[1].Content != "q4" {
		t.Errorf("first user should be q4, got %s", result[1].Content)
	}
}
