package app

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// TestLocalMediaHandler 验证本地媒体流式路由的安全边界：
// 仅放行 /localmedia/<base64url(存在且为媒体扩展名的绝对路径)>，其余一律 404。
func TestLocalMediaHandler(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "photo.jpg")
	content := []byte("fake-jpeg-bytes")
	if err := os.WriteFile(img, content, 0o644); err != nil {
		t.Fatal(err)
	}
	txt := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(txt, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	h := LocalMediaHandler(nil)
	token := func(p string) string { return base64.RawURLEncoding.EncodeToString([]byte(p)) }

	cases := []struct {
		name string
		path string
		want int
	}{
		{"valid image", "/localmedia/" + token(img), http.StatusOK},
		{"non-media extension", "/localmedia/" + token(txt), http.StatusNotFound},
		{"missing file", "/localmedia/" + token(filepath.Join(dir, "missing.jpg")), http.StatusNotFound},
		{"invalid base64", "/localmedia/!!!not-base64!!!", http.StatusNotFound},
		{"raw traversal path", "/localmedia/../../etc/passwd", http.StatusNotFound},
		{"direction sub-path", "/localmedia/a/b.jpg", http.StatusNotFound},
		{"outside prefix", "/media/" + token(img), http.StatusNotFound},
		{"empty token", "/localmedia/", http.StatusNotFound},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("path=%q got %d want %d", tc.path, rec.Code, tc.want)
			}
		})
	}

	// 命中时内容应原样回传
	req := httptest.NewRequest(http.MethodGet, "/localmedia/"+token(img), nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Body.String() != string(content) {
		t.Fatalf("body mismatch: got %q", rec.Body.String())
	}

	// 非 GET/HEAD 方法应被拒绝
	req = httptest.NewRequest(http.MethodPost, "/localmedia/"+token(img), nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("POST got %d want 404", rec.Code)
	}
}

// TestLocalMediaHandlerAuthorize 验证 SEC-004：未授权路径即便文件真实存在也必须 404。
func TestLocalMediaHandlerAuthorize(t *testing.T) {
	dir := t.TempDir()
	allowed := filepath.Join(dir, "allowed.jpg")
	denied := filepath.Join(dir, "denied.jpg")
	for _, p := range []string{allowed, denied} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	h := LocalMediaHandler(func(p string) bool { return p == allowed })
	token := func(p string) string { return base64.RawURLEncoding.EncodeToString([]byte(p)) }

	req := httptest.NewRequest(http.MethodGet, "/localmedia/"+token(allowed), nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("authorized path got %d want 200", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/localmedia/"+token(denied), nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unauthorized path got %d want 404", rec.Code)
	}
}
