package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ==================== P6（MAINT-001/002）hook 错误结构化与超时计数测试 ====================

// newHookTestManager 构造测试用 HookManager（日志写入临时目录，用完关闭句柄再清理）
func newHookTestManager(t *testing.T) *HookManager {
	t.Helper()
	hm := NewHookManager(utils.NewLoggerWithDirAndRetention(t.TempDir(), 1))
	t.Cleanup(func() { hm.logger.Close() })
	return hm
}

// hookResultAsMap 解析 hook 响应 JSON 为 map
func hookResultAsMap(t *testing.T, data []byte) map[string]interface{} {
	t.Helper()
	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("响应不是合法 JSON: %v (%s)", err, data)
	}
	return m
}

// hookTimeoutCount 读取当前连续超时计数（同包直读内部状态）
func hookTimeoutCount(hm *HookManager, event string) int {
	hm.timeoutLogMu.Lock()
	defer hm.timeoutLogMu.Unlock()
	return hm.timeoutLogCount[event]
}

// TestDispatchHooksTimeoutCountNotReset MAINT-001：连续超时计数不得被无条件清零——
// 仅未超时分支（dispatchHooks 内 if !timedOut）重置；超时分支 +1 后必须保留，
// 「连续超时 >3 次后每 60s 限流」才能生效。
func TestDispatchHooksTimeoutCountNotReset(t *testing.T) {
	hm := newHookTestManager(t)
	const event = "vector.search"
	slow := func(ctx context.Context, params []byte) ([]byte, error) {
		time.Sleep(150 * time.Millisecond)
		return params, nil
	}
	hook := &Hook{Event: event, Handler: slow, PluginID: "vector"}

	// 两次看门狗超时（注入 50ms 短看门狗）→ 计数累计为 2，不被清零
	for i := 0; i < 2; i++ {
		res, timedOut := hm.safeExecuteHookWithTimeoutContext(context.Background(), hook, []byte("{}"), 50*time.Millisecond)
		if !timedOut {
			t.Fatalf("第 %d 次应命中看门狗超时", i+1)
		}
		if !strings.Contains(string(res), "hook execution timeout") {
			t.Fatalf("超时响应应保留文本特征供下游兜底: %s", res)
		}
	}
	if count := hookTimeoutCount(hm, event); count != 2 {
		t.Fatalf("连续超时计数 = %d, want 2（超时分支不应触发重置）", count)
	}

	// dispatchHooks 全链路：慢 handler 超时 → 计数继续累计到 3
	hm.RegisterHook(event, slow, 0, "vector")
	hm.dispatchHooks(context.Background(), event, []byte("{}"), 50*time.Millisecond)
	if count := hookTimeoutCount(hm, event); count != 3 {
		t.Fatalf("dispatchHooks 超时后计数 = %d, want 3（不应被清零）", count)
	}

	// 成功执行 → 计数清零（同 pluginID 注册快 handler 为原地替换）
	hm.RegisterHook(event, func(ctx context.Context, params []byte) ([]byte, error) {
		return []byte(`{"ok":true}`), nil
	}, 1, "vector")
	res := hm.dispatchHooks(context.Background(), event, []byte("{}"), time.Second)
	if !strings.Contains(string(res), `"ok"`) {
		t.Fatalf("成功执行应返回 handler 结果: %s", res)
	}
	if count := hookTimeoutCount(hm, event); count != 0 {
		t.Fatalf("成功执行后计数 = %d, want 0", count)
	}
}

// TestWrapResponsesCarryStructuredErrorType MAINT-002：五个标准错误包装均携带 error_type，
// 且超时响应保留 "hook execution timeout" 文本子串（下游文本兜底契约）。
func TestWrapResponsesCarryStructuredErrorType(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"timeout", wrapHookTimeout("vector.search", "vector"), HookErrTypeTimeout},
		{"canceled", wrapHookCanceled("vector.search", "vector"), HookErrTypeCanceled},
		{"not_found", wrapHookNotFound("vector.search"), HookErrTypeNotFound},
		{"event_rejected", wrapHookEventRejected("x.y.z"), HookErrTypeEventRejected},
		{"rate_limited", wrapHookRateLimited("vector.search"), HookErrTypeRateLimited},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := hookResultAsMap(t, tc.data)
			if m["error_type"] != tc.want {
				t.Fatalf("error_type = %v, want %s", m["error_type"], tc.want)
			}
		})
	}
	m := hookResultAsMap(t, wrapHookTimeout("vector.search", "vector"))
	if e, _ := m["error"].(string); !strings.Contains(e, "hook execution timeout") {
		t.Fatalf("超时响应 error 文本缺少兜底子串: %v", m["error"])
	}
}

// TestHookErrorTypeOf 文本优先分类：仅识别与下游熔断判定相关的两类（与
// isCallSideFailure 文本前缀集合严格等价），业务错误/状态错误不标注。
func TestHookErrorTypeOf(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{nil, ""},
		{errors.New("plugin not running: 4"), HookErrTypeNotRunning},
		{errors.New("plugin not initialized"), HookErrTypeNotInitialized},
		{errors.New("plugin not ready, current state: preparing(1/4)"), ""},
		{errors.New("remote hook error: EOF"), ""},
		{errors.New("vector store suspended"), ""},
		{errors.New("search: vector index busy"), ""},
	}
	for _, tc := range cases {
		if got := hookErrorTypeOf(tc.err); got != tc.want {
			t.Errorf("hookErrorTypeOf(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

// TestPanicProducesStructuredErrorType panic 路径响应携带 error_type=panic，
// 且保留 "panic:" 文本前缀（isCallSideFailure 文本兜底依赖）。
func TestPanicProducesStructuredErrorType(t *testing.T) {
	hm := newHookTestManager(t)
	const event = "rag.chat"
	hm.RegisterHook(event, func(ctx context.Context, params []byte) ([]byte, error) {
		panic("boom")
	}, 0, "vector")
	res := hm.TriggerHookContext(context.Background(), event, []byte("{}"))
	m := hookResultAsMap(t, res)
	if m["error_type"] != HookErrTypePanic {
		t.Fatalf("error_type = %v, want %s", m["error_type"], HookErrTypePanic)
	}
	if e, _ := m["error"].(string); !strings.HasPrefix(e, "panic:") {
		t.Fatalf("error 应保留 panic: 前缀（下游文本兜底）: %v", m["error"])
	}
}

// TestHandlerErrorCarriesStructuredType handler 错误路径：可结构化的错误
//（plugin not running）附加 error_type，供 isCallSideFailure 结构化分支命中。
func TestHandlerErrorCarriesStructuredType(t *testing.T) {
	hm := newHookTestManager(t)
	const event = "vector.search"
	hm.RegisterHook(event, func(ctx context.Context, params []byte) ([]byte, error) {
		return nil, errors.New("plugin not running: 4")
	}, 0, "vector")
	res := hm.dispatchHooks(context.Background(), event, []byte("{}"), time.Second)
	m := hookResultAsMap(t, res)
	if m["error_type"] != HookErrTypeNotRunning {
		t.Fatalf("error_type = %v, want %s", m["error_type"], HookErrTypeNotRunning)
	}
}

// TestIsCallSideFailure 结构化 error_type 与文本前缀兜底双通道；超时/限流/
// 业务码响应（无 error 字段）不计入调用侧熔断。
func TestIsCallSideFailure(t *testing.T) {
	cases := []struct {
		name   string
		result string
		want   bool
	}{
		{"空结果", "", false},
		{"非 JSON", "plain text", false},
		{"无 error 字段的业务码响应", `{"code":10101,"detail":"plugin not ready"}`, false},
		{"结构化 panic", `{"error":"panic: boom","error_type":"panic"}`, true},
		{"结构化 not_running", `{"error":"plugin not running: 4","error_type":"plugin_not_running"}`, true},
		{"结构化 not_initialized", `{"error":"plugin not initialized","error_type":"plugin_not_initialized"}`, true},
		{"结构化 timeout 不计熔断", `{"error":"hook execution timeout (35s)","error_type":"hook_timeout","code":10201}`, false},
		{"结构化限流不计熔断", `{"error":"rate limited","error_type":"rate_limited"}`, false},
		{"文本兜底 panic", `{"error":"panic: boom"}`, true},
		{"文本兜底 not_running", `{"error":"plugin not running: 4"}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isCallSideFailure([]byte(tc.result)); got != tc.want {
				t.Fatalf("isCallSideFailure = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestIsHookTimeoutResult 结构化 error_type 优先，全文子串兜底与旧实现等价
//（含嵌套文本含关键字的形态——旧实现即扫描整条 JSON 字符串）。
func TestIsHookTimeoutResult(t *testing.T) {
	cases := []struct {
		name   string
		result string
		want   bool
	}{
		{"空结果", "", false},
		{"结构化超时", `{"error":"hook execution timeout (35s)","error_type":"hook_timeout"}`, true},
		{"历史文本形态", `{"error":"hook execution timeout (30s)"}`, true},
		{"嵌套文本兜底", `{"status":"ok","data":"hook execution timeout"}`, true},
		{"正常响应", `{"status":"ok"}`, false},
		{"其他错误", `{"error":"plugin not running: 4","error_type":"plugin_not_running"}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isHookTimeoutResult([]byte(tc.result)); got != tc.want {
				t.Fatalf("isHookTimeoutResult = %v, want %v", got, tc.want)
			}
		})
	}
}
