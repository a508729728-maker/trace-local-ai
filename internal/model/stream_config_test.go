package model

import (
	"encoding/json"
	"testing"
)

func TestDefaultStreamConfig(t *testing.T) {
	cfg := DefaultStreamConfig()

	if cfg.EnableStreamV2 != false {
		t.Error("EnableStreamV2 should default to false")
	}
	if cfg.EnableRAGCache != false {
		t.Error("EnableRAGCache should default to false")
	}
	if cfg.MaxToolRounds != 8 {
		t.Errorf("MaxToolRounds should default to 8, got %d", cfg.MaxToolRounds)
	}
	if cfg.ContextWindowRounds != 4 {
		t.Errorf("ContextWindowRounds should default to 4, got %d", cfg.ContextWindowRounds)
	}
	if cfg.HTTPPoolSize != 10 {
		t.Errorf("HTTPPoolSize should default to 10, got %d", cfg.HTTPPoolSize)
	}
	if cfg.HTTPIdleTimeout != 90 {
		t.Errorf("HTTPIdleTimeout should default to 90, got %d", cfg.HTTPIdleTimeout)
	}
}

func TestStreamConfigJSONSerialization(t *testing.T) {
	cfg := DefaultStreamConfig()
	cfg.EnableStreamV2 = true
	cfg.MaxToolRounds = 5

	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("Marshal failed: %v", err)
	}

	var restored StreamConfig
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatalf("Unmarshal failed: %v", err)
	}

	if restored.EnableStreamV2 != true {
		t.Error("EnableStreamV2 should be true after roundtrip")
	}
	if restored.MaxToolRounds != 5 {
		t.Errorf("MaxToolRounds should be 5, got %d", restored.MaxToolRounds)
	}
	if restored.ContextWindowRounds != 4 {
		t.Errorf("ContextWindowRounds should be 4, got %d", restored.ContextWindowRounds)
	}
}

func TestNewDefaultAppConfigIncludesStream(t *testing.T) {
	cfg := NewDefaultAppConfig()

	// Stream should be populated with defaults
	if cfg.Stream.MaxToolRounds != 8 {
		t.Errorf("AppConfig.Stream.MaxToolRounds should default to 8, got %d", cfg.Stream.MaxToolRounds)
	}
	if cfg.Stream.ContextWindowRounds != 4 {
		t.Errorf("AppConfig.Stream.ContextWindowRounds should default to 4, got %d", cfg.Stream.ContextWindowRounds)
	}
	if cfg.Stream.HTTPPoolSize != 10 {
		t.Errorf("AppConfig.Stream.HTTPPoolSize should default to 10, got %d", cfg.Stream.HTTPPoolSize)
	}
}