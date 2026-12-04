package plugin

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// 401 必须带上 ErrStoreUnauthorized，供安装链路触发"强制续期 + 重试一次"；
// 其它状态码不应误判为登录失效（否则网络/服务异常会把用户登出）。
func TestVerifyLicenseErrorClassification(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		wantUnauth bool
	}{
		{"401 登录失效", http.StatusUnauthorized, true},
		{"500 服务异常", http.StatusInternalServerError, false},
		{"403 无权限", http.StatusForbidden, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(c.status)
				_, _ = w.Write([]byte(`{"message":"stub"}`))
			}))
			defer srv.Close()

			client := NewMarketplaceClient(srv.URL, t.TempDir(), utils.NewLogger())
			_, err := client.VerifyLicense("stub-token", []struct{ PluginID string }{{PluginID: "13"}})
			if err == nil {
				t.Fatal("expected error")
			}
			if got := errors.Is(err, ErrStoreUnauthorized); got != c.wantUnauth {
				t.Fatalf("errors.Is(ErrStoreUnauthorized) = %v, want %v (err=%v)", got, c.wantUnauth, err)
			}
		})
	}
}
