package app

import (
	"fmt"
	"testing"

	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
)

// TestParseConfigHookResult_UnsupportedHook 插件未实现 config_schema/get_config 等 hook 时，
// 应返回降级（ok=false, err=nil），前端据此显示"此插件没有可配置项"，不报错。
func TestParseConfigHookResult_UnsupportedHook(t *testing.T) {
	// 夹具中的 code 仅作协议层错误示意（parseConfigHookResult 以 error 字段判定降级），
	// 数值引用错误码真源常量，避免裸码值随码表调整而漂移。
	cases := []string{
		fmt.Sprintf(`{"code":%d,"message":"插件未正确加载","error":"hook not found: myplugin.config_schema (plugin may not be started)"}`, pkgerrors.ErrPluginNotLoaded),
		`{"code":4,"message":"插件服务不可用","error":"circuit broken"}`,
		`{"code":4,"message":"插件服务不可用","error":"component unavailable"}`,
		`{"code":1,"message":"参数错误","error":"builtin factory lookup not registered"}`,
	}
	for _, c := range cases {
		data, ok, err := parseConfigHookResult([]byte(c))
		if ok {
			t.Errorf("expected ok=false for %q, got ok=true data=%v", c, data)
		}
		if err != nil {
			t.Errorf("expected nil error for %q, got %v", c, err)
		}
	}
}

// TestParseConfigHookResult_ValidSchema 插件返回合法 Schema 时应原样解析。
func TestParseConfigHookResult_ValidSchema(t *testing.T) {
	resp := `{"type":"object","properties":{"api_key":{"type":"string","title":"API Key","format":"password"},"enabled":{"type":"boolean","default":true}}}`
	data, ok, err := parseConfigHookResult([]byte(resp))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true")
	}
	if data["type"] != "object" {
		t.Fatalf("expected type=object, got %v", data["type"])
	}
	props, ok := data["properties"].(map[string]interface{})
	if !ok || props["api_key"] == nil {
		t.Fatalf("expected properties with api_key, got %v", data["properties"])
	}
}

// TestParseConfigHookResult_RealError 插件返回真实业务错误时应向上传播 error。
func TestParseConfigHookResult_RealError(t *testing.T) {
	resp := fmt.Sprintf(`{"code":%d,"message":"插件进程断开","error":"invalid config value"}`, pkgerrors.ErrRPCConnBroken)
	_, ok, err := parseConfigHookResult([]byte(resp))
	if ok {
		t.Fatal("expected ok=false for real error")
	}
	if err == nil {
		t.Fatal("expected non-nil error for real hook error")
	}
}

// TestParseConfigHookResult_NonJSON 异常响应（非 JSON）应降级而非 panic。
func TestParseConfigHookResult_NonJSON(t *testing.T) {
	_, ok, err := parseConfigHookResult([]byte(""))
	if ok {
		t.Fatal("expected ok=false for empty response")
	}
	if err != nil {
		t.Fatalf("expected nil error for empty response, got %v", err)
	}
}
