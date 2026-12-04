package extract

import (
	"errors"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/extract/extracttest"
)

// TestIsOfficeMediaEntry 办公包媒体目录判定（大小写无关）。
func TestIsOfficeMediaEntry(t *testing.T) {
	media := []string{"ppt/media/image1.png", "WORD/MEDIA/a.jpg", "xl/media/v.mp4"}
	for _, name := range media {
		if !IsOfficeMediaEntry(name) {
			t.Errorf("IsOfficeMediaEntry(%q) = false, want true", name)
		}
	}
	notMedia := []string{"ppt/slides/slide1.xml", "word/document.xml", "ppt/mediax/a.png", ""}
	for _, name := range notMedia {
		if IsOfficeMediaEntry(name) {
			t.Errorf("IsOfficeMediaEntry(%q) = true, want false", name)
		}
	}
}

// TestWalkOfficeEntriesSkipsMediaAndFilters 逐 entry 遍历：媒体目录零解压、Want 过滤生效。
func TestWalkOfficeEntriesSkipsMediaAndFilters(t *testing.T) {
	dir := t.TempDir()
	path := extracttest.WriteZip(t, filepath.Join(dir, "deck.pptx"), map[string]string{
		"ppt/slides/slide1.xml": "正文一",
		"ppt/slides/slide2.xml": "正文二",
		"ppt/media/image1.png":  "binary",
		"ppt/notes/note1.xml":   "备注",
	})

	var visited []string
	err := WalkOfficeEntries(path, WalkOptions{
		Want: func(name string) bool { return strings.HasPrefix(name, "ppt/slides/") },
		Emit: func(name string, r io.Reader) error {
			data, rerr := io.ReadAll(r)
			if rerr != nil {
				return rerr
			}
			visited = append(visited, name+"="+string(data))
			return nil
		},
	})
	if err != nil {
		t.Fatalf("WalkOfficeEntries: %v", err)
	}
	want := []string{"ppt/slides/slide1.xml=正文一", "ppt/slides/slide2.xml=正文二"}
	// zip entry 顺序取决于测试夹具的写入顺序（map 遍历无序），按集合比较。
	sort.Strings(visited)
	sort.Strings(want)
	if strings.Join(visited, ",") != strings.Join(want, ",") {
		t.Fatalf("visited = %v, want %v", visited, want)
	}
}

// TestWalkOfficeEntriesPropagatesEmitError 回调错误必须上抛（调用方据此中止并重试）。
func TestWalkOfficeEntriesPropagatesEmitError(t *testing.T) {
	dir := t.TempDir()
	path := extracttest.WriteZip(t, filepath.Join(dir, "a.docx"), map[string]string{
		"word/document.xml": "<w:document/>",
	})
	boom := errors.New("boom")
	err := WalkOfficeEntries(path, WalkOptions{
		Emit: func(string, io.Reader) error { return boom },
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want wrapped boom", err)
	}
}

// TestWalkOfficeEntriesRequiresEmit 未提供 Emit 属调用方编程错误，直接返回错误。
func TestWalkOfficeEntriesRequiresEmit(t *testing.T) {
	if err := WalkOfficeEntries("whatever.zip", WalkOptions{}); err == nil {
		t.Fatal("nil emit func should be rejected")
	}
}
