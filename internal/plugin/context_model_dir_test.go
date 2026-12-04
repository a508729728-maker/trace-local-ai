package plugin

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// TestResolveModelDir_FreshInstall 首次安装：旧目录无模型 → 直接使用外置目录
func TestResolveModelDir_FreshInstall(t *testing.T) {
	root := t.TempDir()
	pluginsDir := t.TempDir()

	got := resolveModelDir(root, pluginsDir, "vector", utils.NewLogger())
	want := filepath.Join(root, "models", "vector")
	if got != want {
		t.Fatalf("model dir = %s, want %s", got, want)
	}
}

// TestResolveModelDir_EmptyLegacyDir 旧代码预建的空 model 目录不应阻止外置
func TestResolveModelDir_EmptyLegacyDir(t *testing.T) {
	root := t.TempDir()
	pluginsDir := t.TempDir()
	legacy := filepath.Join(pluginsDir, "vector", "model")
	if err := os.MkdirAll(legacy, 0755); err != nil {
		t.Fatal(err)
	}

	got := resolveModelDir(root, pluginsDir, "vector", utils.NewLogger())
	if want := filepath.Join(root, "models", "vector"); got != want {
		t.Fatalf("empty legacy dir should be ignored, model dir = %s, want %s", got, want)
	}
}

// TestResolveModelDir_MigratesLegacy 旧目录有模型 → 搬迁到外置目录，内容可用
func TestResolveModelDir_MigratesLegacy(t *testing.T) {
	root := t.TempDir()
	pluginsDir := t.TempDir()
	legacyModel := filepath.Join(pluginsDir, "vector", "model")
	legacyClip := legacyModel + "_clip"
	writeTestFile(t, filepath.Join(legacyModel, "model.onnx"), "bge")
	writeTestFile(t, filepath.Join(legacyModel, "tokenizer.json"), "{}")
	writeTestFile(t, filepath.Join(legacyClip, "vision.onnx"), "clip")

	got := resolveModelDir(root, pluginsDir, "vector", utils.NewLogger())
	want := filepath.Join(root, "models", "vector")
	if got != want {
		t.Fatalf("model dir = %s, want %s", got, want)
	}
	if data, err := os.ReadFile(filepath.Join(want, "model.onnx")); err != nil || string(data) != "bge" {
		t.Fatalf("migrated model.onnx unreadable: %v (%q)", err, data)
	}
	if _, err := os.Stat(filepath.Join(want+"_clip", "vision.onnx")); err != nil {
		t.Fatalf("clip model should be migrated as well: %v", err)
	}
	if _, err := os.Stat(legacyModel); !os.IsNotExist(err) {
		t.Fatalf("legacy model dir should be moved away, stat err = %v", err)
	}
}

// TestResolveModelDir_ExternalWins 已迁移过：外置目录为准，旧目录仅残留
func TestResolveModelDir_ExternalWins(t *testing.T) {
	root := t.TempDir()
	pluginsDir := t.TempDir()
	external := filepath.Join(root, "models", "vector")
	writeTestFile(t, filepath.Join(external, "model.onnx"), "new")
	writeTestFile(t, filepath.Join(pluginsDir, "vector", "model", "model.onnx"), "old")

	got := resolveModelDir(root, pluginsDir, "vector", utils.NewLogger())
	if got != external {
		t.Fatalf("model dir = %s, want external %s", got, external)
	}
	if data, _ := os.ReadFile(filepath.Join(got, "model.onnx")); string(data) != "new" {
		t.Fatalf("external model should win, got %q", data)
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}
