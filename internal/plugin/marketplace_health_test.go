package plugin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// newHealthTestClient 构造指向 mock 服务的商城客户端
func newHealthTestClient(t *testing.T, srv *httptest.Server) *MarketplaceClient {
	t.Helper()
	logger := utils.NewLoggerWithDir(t.TempDir())
	t.Cleanup(logger.Close)
	return NewMarketplaceClient(srv.URL, t.TempDir(), logger)
}

// mockHealthServer 模拟商城 /api/health 响应
func mockHealthServer(t *testing.T, apiVersion string, success bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/health" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if !success {
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"success": false,
				"message": "server error",
			})
			return
		}
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": true,
			"message": "ok",
			"data": map[string]interface{}{
				"service":    "chajianshop",
				"version":    "v0.0.0",
				"apiVersion": apiVersion,
				"timestamp":  "2026-08-09T00:00:00Z",
			},
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestCheckHealth_OK 正常健康检查返回服务信息
func TestCheckHealth_OK(t *testing.T) {
	srv := mockHealthServer(t, "1", true)
	client := newHealthTestClient(t, srv)

	health, err := client.CheckHealth()
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if health.Service != "chajianshop" {
		t.Fatalf("unexpected service: %s", health.Service)
	}
	if health.APIVersion != "1" {
		t.Fatalf("unexpected apiVersion: %s", health.APIVersion)
	}
	if health.Version != "v0.0.0" {
		t.Fatalf("unexpected version: %s", health.Version)
	}
}

// TestCheckHealth_ServerError 服务端异常时返回错误
func TestCheckHealth_ServerError(t *testing.T) {
	srv := mockHealthServer(t, "1", false)
	client := newHealthTestClient(t, srv)

	if _, err := client.CheckHealth(); err == nil {
		t.Fatal("expected error for non-OK response, got nil")
	}
}

// TestCheckHealth_Unreachable 服务不可达时返回错误
func TestCheckHealth_Unreachable(t *testing.T) {
	// 端口 1 通常不可达，模拟服务不存在
	logger := utils.NewLoggerWithDir(t.TempDir())
	t.Cleanup(logger.Close)
	client := NewMarketplaceClient("http://127.0.0.1:1", t.TempDir(), logger)

	if _, err := client.CheckHealth(); err == nil {
		t.Fatal("expected error for unreachable server, got nil")
	}
}

// TestNegotiateVersion_Compatible 版本一致时兼容
func TestNegotiateVersion_Compatible(t *testing.T) {
	srv := mockHealthServer(t, "1", true)
	client := newHealthTestClient(t, srv)

	st := client.NegotiateVersion()
	if !st.Reachable {
		t.Fatal("expected reachable")
	}
	if !st.Compatible {
		t.Fatalf("expected compatible, got message: %s", st.Message)
	}
	if st.APIVersion != "1" {
		t.Fatalf("unexpected apiVersion: %s", st.APIVersion)
	}
}

// TestNegotiateVersion_ServerTooOld 商城版本过旧时判定不兼容
func TestNegotiateVersion_ServerTooOld(t *testing.T) {
	srv := mockHealthServer(t, "0", true)
	client := newHealthTestClient(t, srv)

	st := client.NegotiateVersion()
	if !st.Reachable {
		t.Fatal("expected reachable")
	}
	if st.Compatible {
		t.Fatal("expected incompatible for old server")
	}
}

// TestNegotiateVersion_ServerNewer 商城版本更新时仍兼容
func TestNegotiateVersion_ServerNewer(t *testing.T) {
	srv := mockHealthServer(t, "2.1.0", true)
	client := newHealthTestClient(t, srv)

	st := client.NegotiateVersion()
	if !st.Reachable {
		t.Fatal("expected reachable")
	}
	if !st.Compatible {
		t.Fatal("expected compatible for newer server")
	}
}

// TestNegotiateVersion_Unreachable 服务不可达时返回 Reachable=false 而非错误
func TestNegotiateVersion_Unreachable(t *testing.T) {
	logger := utils.NewLoggerWithDir(t.TempDir())
	t.Cleanup(logger.Close)
	client := NewMarketplaceClient("http://127.0.0.1:1", t.TempDir(), logger)

	st := client.NegotiateVersion()
	if st.Reachable {
		t.Fatal("expected unreachable")
	}
	if st.Compatible {
		t.Fatal("expected incompatible when unreachable")
	}
	if st.Message == "" {
		t.Fatal("expected non-empty message")
	}
}

// TestCompareAPIVersion 版本号比较逻辑
func TestCompareAPIVersion(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1", "1", 0},
		{"1.0.0", "1", 0},
		{"1.0", "1.0.0", 0},
		{"1.0.1", "1.0.0", 1},
		{"1.1", "1.0.9", 1},
		{"0.9", "1", -1},
		{"2", "1.9.9", 1},
		{"", "1", -1},
		{"", "", 0},
		{"abc", "1", -1},
	}
	for _, c := range cases {
		if got := compareAPIVersion(c.a, c.b); got != c.want {
			t.Fatalf("compareAPIVersion(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}
