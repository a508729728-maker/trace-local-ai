package pickup

import (
	"strings"
	"testing"
)

// TestNotesLocalLLMSaveAndLoad 独立版本地模型配置：保存后能被 ResolveNotesLLM 解析，
// 留空 Key 时沿用已保存的 Key，非独立模式拒绝写入。
func TestNotesLocalLLMSaveAndLoad(t *testing.T) {
	rt := &Runtime{Standalone: true, PluginDir: t.TempDir()}
	s := &HostService{rt: rt}

	if err := s.NotesSettingsSaveLLM("deepseek", "", "", "sk-test-123"); err != nil {
		t.Fatalf("SaveLLM: %v", err)
	}
	cfg := rt.ResolveNotesLLM()
	if cfg == nil {
		t.Fatal("ResolveNotesLLM = nil, want local config")
	}
	if cfg.Source != "local" {
		t.Errorf("Source = %q, want local", cfg.Source)
	}
	if cfg.Model != "deepseek-flash" {
		t.Errorf("Model = %q, want preset deepseek-flash", cfg.Model)
	}
	if !strings.Contains(cfg.APIURL, "/chat/completions") {
		t.Errorf("APIURL = %q, want chat/completions endpoint", cfg.APIURL)
	}
	if cfg.APIKey != "sk-test-123" {
		t.Errorf("APIKey = %q, want decrypted plaintext", cfg.APIKey)
	}

	// 留空 Key 再保存：沿用旧 Key，不因空值把配置弄失效
	if err := s.NotesSettingsSaveLLM("deepseek", "", "", ""); err != nil {
		t.Fatalf("SaveLLM(keep key): %v", err)
	}
	if got := rt.ResolveNotesLLM(); got == nil || got.APIKey != "sk-test-123" {
		t.Fatalf("ResolveNotesLLM after keep-key save = %+v, want old key", got)
	}

	// 主程序内（托管模式）不允许写本地配置
	hosted := &HostService{rt: &Runtime{PluginDir: t.TempDir()}}
	if err := hosted.NotesSettingsSaveLLM("deepseek", "", "", "sk-x"); err == nil {
		t.Error("SaveLLM in hosted mode should fail")
	}
}

// TestNotesLLMHintStandalone 独立版提示引导到插件内设置，而非主程序设置页。
func TestNotesLLMHintStandalone(t *testing.T) {
	rt := &Runtime{Standalone: true}
	if msg := rt.notesLLMHint(); !strings.Contains(msg, "模型配置") {
		t.Errorf("standalone hint = %q, want mention of 模型配置", msg)
	}
	if msg := (&Runtime{}).notesLLMHint(); !strings.Contains(msg, "主程序") {
		t.Errorf("hosted hint = %q, want mention of 主程序", msg)
	}
}
