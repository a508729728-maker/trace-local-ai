package app

import (
	"testing"
)

func TestFAQService(t *testing.T) {
	svc := NewFAQService()
	cats := svc.ListFAQCategories()
	if len(cats) == 0 {
		t.Fatal("expected non-empty FAQ categories")
	}
	t.Logf("categories: %d", len(cats))
	for _, c := range cats {
		t.Logf("  cat id=%s name=%s docs=%d", c.ID, c.Name, len(c.Docs))
		if len(c.Docs) == 0 {
			t.Errorf("category %s has no docs", c.ID)
		}
	}
	// 读取第一篇文档内容
	first := cats[0]
	if len(first.Docs) > 0 {
		content := svc.GetFAQContent(first.Docs[0].Path)
		if content == "" {
			t.Errorf("GetFAQContent(%s) returned empty", first.Docs[0].Path)
		}
		t.Logf("doc[%s] content len=%d", first.Docs[0].Path, len(content))
	}
	// 路径穿越防护
	if got := svc.GetFAQContent("../main.go"); got != "" {
		t.Errorf("path traversal not blocked: %q", got)
	}
	if got := svc.GetFAQContent("README.md"); got != "" {
		t.Logf("README.md content len=%d (root file, not in categories)", len(got))
	}
}
