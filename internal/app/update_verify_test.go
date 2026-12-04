package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// D-SEC-001：verifyUpdatePackage 校验矩阵
// hash 存在即强校验；签名缺失一律 fail-closed（SEC-001 已取消旧包兼容放行）；
// 有签名但验证器未注入 fail-closed 拒绝；验签失败拒绝；验签成功放行。
func TestVerifyUpdatePackage(t *testing.T) {
	svc := newTestUpdateService(t)

	// 准备测试包文件
	pkg := filepath.Join(svc.dirOverride, "pkg.zip")
	content := []byte("portable update payload")
	if err := os.WriteFile(pkg, content, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	correctHash := hex.EncodeToString(sum[:])

	cases := []struct {
		name     string
		hash     string
		sig      string
		verifier func(string, string) error
		wantErr  string
	}{
		{"hash 不匹配拒绝", "deadbeef" + correctHash[8:], "", nil, "文件可能在传输中被篡改"},
		{"hash 匹配但无签名拒绝(未签名版本)", correctHash, "", nil, "缺少数字签名"},
		{"hash 缺失且无签名拒绝", "", "", nil, "缺少数字签名"},
		{"有签名但验证器未注入 fail-closed", correctHash, "AAEE", nil, "验证器未就绪"},
		{"验签失败拒绝", correctHash, "AAEE", func(string, string) error { return errors.New("sig mismatch") }, "签名验证失败"},
		{"验签成功放行", correctHash, "AAEE", func(string, string) error { return nil }, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc.signatureVerifier = tc.verifier // 同包测试直改私有字段（构造期注入的测试通路）
			err := svc.verifyUpdatePackage(pkg, tc.hash, tc.sig)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("expected pass, got: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got: %v", tc.wantErr, err)
			}
		})
	}
}

// D-SEC-001：下载流程端到端——校验失败时坏包必须被删除，避免坏 zip 进入 ready 阶段被安装。
func TestDownloadUpdate_RejectsTamperedPackage(t *testing.T) {
	var sigHeader, hashHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Software-Hash", hashHeader)
		w.Header().Set("X-Software-Signature", sigHeader)
		w.Write([]byte("tampered payload bytes"))
	}))
	defer srv.Close()

	svc := newTestUpdateService(t)
	svc.baseURL = srv.URL // 绕过更新源白名单（端到端模式与 update_service_test.go 一致）
	// 服务端声明了一个不匹配的 hash（模拟传输中被篡改）
	hashHeader = strings.Repeat("ab", 32)
	if err := svc.DownloadUpdate(srv.URL); err != nil {
		t.Fatalf("DownloadUpdate should start async: %v", err)
	}
	st := pollState(t, svc, func(p UpdateProgress) bool {
		return p.Phase == UpdatePhaseError || p.Phase == UpdatePhaseReady
	}, 5*time.Second)
	if st.Phase != UpdatePhaseError || !strings.Contains(st.Message, "更新包校验失败") {
		t.Fatalf("expected tampered-package rejection, got phase=%s msg=%s", st.Phase, st.Message)
	}
	// 坏包必须已被删除，不留在 zipPath 等待用户误装
	if _, err := os.Stat(svc.zipPath()); !os.IsNotExist(err) {
		t.Fatalf("tampered zip must be removed after verification failure")
	}
}
