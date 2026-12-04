package service

import (
	"context"
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

func TestStatusEvent(t *testing.T) {
	start := time.Now()
	ev := statusEvent("thinking", "🤔 正在分析问题", 2, start)

	if ev.Step != "thinking" {
		t.Errorf("Step = %q, want %q", ev.Step, "thinking")
	}
	if ev.Message != "🤔 正在分析问题" {
		t.Errorf("Message = %q, want %q", ev.Message, "🤔 正在分析问题")
	}
	if ev.Round != 2 {
		t.Errorf("Round = %d, want 2", ev.Round)
	}
	if ev.Timestamp == 0 {
		t.Error("Timestamp should be non-zero Unix milliseconds")
	}
	if ev.Duration < 0 {
		t.Errorf("Duration = %d, want >= 0", ev.Duration)
	}
}

func TestChatStreamStatusEvents(t *testing.T) {
	tests := []struct {
		name           string
		statusMessages []string
	}{
		{
			name: "complete status flow",
			statusMessages: []string{
				"🧠 正在理解你的问题...",
				"📄 正在搜索相关资料...",
				"✍️ 正在组织回答...",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var receivedStatuses []string
			onStatus := func(status string) {
				receivedStatuses = append(receivedStatuses, status)
			}

			service := NewAIService(nil)

			_, _, _, err := service.ChatStream(
				context.Background(),
				[]model.ChatMessage{{Role: "user", Content: "test"}},
				func(chunk string) {},
				onStatus,
				nil,
				nil,
			)

			if err == nil {
				t.Errorf("expected error when no dependencies configured")
			}

			if len(receivedStatuses) < 1 {
				t.Errorf("expected at least 1 status event, got %d", len(receivedStatuses))
			}

			if len(receivedStatuses) > 0 && receivedStatuses[0] != "🧠 正在理解你的问题..." {
				t.Errorf("first status should be '🧠 正在理解你的问题...', got %q", receivedStatuses[0])
			}
		})
	}
}

func TestChatStreamStatusCallbackOrder(t *testing.T) {
	var receivedStatuses []string
	onStatus := func(status string) {
		receivedStatuses = append(receivedStatuses, status)
	}

	service := NewAIService(nil)

	_, _, _, _ = service.ChatStream(
		context.Background(),
		[]model.ChatMessage{{Role: "user", Content: "test"}},
		func(chunk string) {},
		onStatus,
		nil,
		nil,
	)

	if len(receivedStatuses) == 0 {
		t.Skip("no status events received (no dependencies configured)")
	}

	expectedFirst := "🧠 正在理解你的问题..."
	if receivedStatuses[0] != expectedFirst {
		t.Errorf("first status should be %q, got %q", expectedFirst, receivedStatuses[0])
	}

	t.Logf("Received statuses in order: %v", receivedStatuses)
}

func TestChatStreamNilStatusCallback(t *testing.T) {
	service := NewAIService(nil)

	_, _, _, err := service.ChatStream(
		context.Background(),
		[]model.ChatMessage{{Role: "user", Content: "test"}},
		func(chunk string) {},
		nil,
		nil,
		nil,
	)

	if err == nil {
		t.Errorf("expected error when no dependencies configured")
	}
}
