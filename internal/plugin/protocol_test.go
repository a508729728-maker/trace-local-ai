package plugin

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

// Phase 5 接口契约测试：插件 RPC 协议版本化（ProtocolVersion / Proto 字段）。

func TestRequestCarriesProtocolVersion(t *testing.T) {
	req := Request{ID: "1", Method: "m", Params: json.RawMessage(`{}`), Proto: ProtocolVersion}
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"proto":1`) {
		t.Fatalf("request missing proto field: %s", data)
	}
}

// TestRequestWithoutProtoBackwardCompat 契约：老版报文无 proto 字段解析为 0（视为 v1），字段不丢失
func TestRequestWithoutProtoBackwardCompat(t *testing.T) {
	var req Request
	if err := json.Unmarshal([]byte(`{"id":"1","method":"m"}`), &req); err != nil {
		t.Fatal(err)
	}
	if req.Proto != 0 {
		t.Fatalf("proto should be 0 when absent, got %d", req.Proto)
	}
	if req.Method != "m" || req.ID != "1" {
		t.Fatalf("fields lost: %+v", req)
	}
}

// TestResponseEchoesProto 契约：宿主响应回带协议版本
func TestResponseEchoesProto(t *testing.T) {
	resp := Response{ID: "1", Proto: ProtocolVersion}
	data, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"proto":1`) {
		t.Fatalf("response missing proto: %s", data)
	}
}

// TestRPCClientCallCarriesProto 契约（端到端）：实际 RPC 请求携带版本，响应回带版本
func TestRPCClientCallCarriesProto(t *testing.T) {
	clientStdinR, clientStdinW := io.Pipe() // 客户端写请求 → 宿主读
	hostOutR, hostOutW := io.Pipe()         // 宿主写响应 → 客户端读
	client := NewRPCClient(clientStdinW, hostOutR)

	hostErr := make(chan error, 1)
	go func() {
		line, err := bufio.NewReader(clientStdinR).ReadBytes('\n')
		if err != nil {
			hostErr <- err
			return
		}
		var req Request
		if err := json.Unmarshal(line, &req); err != nil {
			hostErr <- err
			return
		}
		if req.Proto != ProtocolVersion {
			// 版本不匹配：写错误响应让客户端正常返回，避免客户端挂起至超时
			resp, _ := json.Marshal(Response{ID: req.ID, Error: "proto mismatch"})
			hostOutW.Write(append(resp, '\n'))
			hostErr <- &protoMismatchError{got: req.Proto}
			return
		}
		resp, _ := json.Marshal(Response{ID: req.ID, Result: json.RawMessage(`{"ok":true}`), Proto: ProtocolVersion})
		hostOutW.Write(append(resp, '\n'))
		hostErr <- nil
	}()

	if _, err := client.Call("test.method", map[string]interface{}{"a": 1}); err != nil {
		t.Fatalf("call failed: %v", err)
	}
	if err := <-hostErr; err != nil {
		t.Fatalf("host-side proto check failed: %v", err)
	}
}

type protoMismatchError struct{ got int }

func (e *protoMismatchError) Error() string {
	return "proto mismatch: got " + string(rune('0'+e.got))
}

// TestCallTimeoutDoesNotKillConnection 回归：RPC 调用超时不得关闭 stdin 误杀插件进程。
// 旧实现超时即 Close()，插件读到 EOF 优雅退出（"Shutting down"）被误判为崩溃，
// 触发 Patrol 循环重启（vector 插件在向量化重负载下反复崩溃的根因）。
func TestCallTimeoutDoesNotKillConnection(t *testing.T) {
	clientStdinR, clientStdinW := io.Pipe() // 客户端写请求 → 宿主读
	hostOutR, hostOutW := io.Pipe()         // 宿主写响应 → 客户端读
	client := NewRPCClient(clientStdinW, hostOutR)
	defer func() {
		client.Close()
		hostOutW.Close()
	}()

	// 模拟宿主（并发处理，与真实 RPCServer.Serve 行为一致）
	go func() {
		reader := bufio.NewReader(clientStdinR)
		for {
			line, err := reader.ReadBytes('\n')
			if err != nil {
				return
			}
			var req Request
			if json.Unmarshal(line, &req) != nil {
				continue
			}
			go func(req Request) {
				if req.Method == "slow" {
					time.Sleep(300 * time.Millisecond) // 故意晚于客户端超时：制造迟到响应
				}
				resp, _ := json.Marshal(Response{ID: req.ID, Result: json.RawMessage(`{"method":"` + req.Method + `"}`)})
				hostOutW.Write(append(resp, '\n'))
			}(req)
		}
	}()

	// 第一次调用：100ms 超时，宿主 300ms 后才回 → 必须拿到超时错误
	if _, err := client.CallWithTimeout("slow", nil, 100*time.Millisecond); err == nil {
		t.Fatal("expected timeout error on slow call")
	}

	// 断言 1：stdin 未被关闭 → 连接仍可用，第二次调用正常得到响应
	// 断言 2：迟到的 slow 响应按 ID 丢弃，不会误配到 fast 调用
	resp, err := client.CallWithTimeout("fast", nil, 2*time.Second)
	if err != nil {
		t.Fatalf("second call failed after first timeout (stdin likely closed): %v", err)
	}
	if !strings.Contains(string(resp.Result), `"method":"fast"`) {
		t.Fatalf("late response misrouted to second call: %s", resp.Result)
	}
}

// TestCallContextCancelSendsCancelNotification 契约：上游 ctx 取消（如语义检索 2s 预算耗尽）时，
// 客户端在放弃等待的同时向宿主发送 cancel 通知（携带原请求 ID），宿主据此中断在途重计算。
func TestCallContextCancelSendsCancelNotification(t *testing.T) {
	clientStdinR, clientStdinW := io.Pipe() // 客户端写请求 → 宿主读
	hostOutR, hostOutW := io.Pipe()         // 宿主写响应 → 客户端读
	client := NewRPCClient(clientStdinW, hostOutR)
	defer func() {
		client.Close()
		hostOutW.Close()
	}()

	firstReqCh := make(chan Request, 1)
	cancelReqCh := make(chan Request, 1)
	go func() {
		reader := bufio.NewReader(clientStdinR)
		for {
			line, err := reader.ReadBytes('\n')
			if err != nil {
				return
			}
			var req Request
			if json.Unmarshal(line, &req) != nil {
				continue
			}
			if req.Method == MethodCancel {
				select {
				case cancelReqCh <- req:
				default:
				}
				continue
			}
			select {
			case firstReqCh <- req:
			default:
			}
			// 故意不响应：模拟插件正在跑 ONNX 推理
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()

	_, err := client.CallContext(ctx, "trigger_hook", map[string]interface{}{"event": "vector.search"}, 0)
	if err == nil {
		t.Fatal("expected error on canceled call")
	}
	if !strings.Contains(err.Error(), "canceled") {
		t.Fatalf("expected canceled error, got: %v", err)
	}

	var first Request
	select {
	case first = <-firstReqCh:
	case <-time.After(2 * time.Second):
		t.Fatal("host did not receive the original request")
	}

	select {
	case creq := <-cancelReqCh:
		var cp cancelParams
		if uerr := json.Unmarshal(creq.Params, &cp); uerr != nil {
			t.Fatalf("invalid cancel params: %v", uerr)
		}
		if cp.ID != first.ID {
			t.Fatalf("cancel targets wrong request: got %s, want %s", cp.ID, first.ID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancel notification not sent after ctx cancellation")
	}
}

// TestRPCServerCancelInterruptsHandler 契约：宿主收到 cancel 后取消对应在途请求的 ctx，
// handler 在可中断边界感知 ctx.Err() 并提前退出（避免主进程已放弃、插件仍跑完推理）。
func TestRPCServerCancelInterruptsHandler(t *testing.T) {
	stdinR, stdinW := io.Pipe() // 测试写请求 → RPCServer 读
	stdoutR, stdoutW := io.Pipe()
	server := NewRPCServer(stdinR, stdoutW, func(method string, params json.RawMessage) (interface{}, error) {
		return nil, nil
	})

	started := make(chan struct{}, 1)
	canceled := make(chan struct{}, 1)
	server.SetContextHandler(contextHandlerFunc(func(ctx context.Context, method string, params json.RawMessage) (interface{}, error) {
		started <- struct{}{}
		select {
		case <-ctx.Done():
			canceled <- struct{}{}
			return nil, ctx.Err()
		case <-time.After(5 * time.Second):
			return nil, nil
		}
	}))

	go func() { _ = server.Serve() }()
	go func() { _, _ = io.Copy(io.Discard, stdoutR) }() // 排空响应，避免 cancel 响应回写阻塞

	writeReq := func(req Request) {
		data, _ := json.Marshal(req)
		if _, err := stdinW.Write(append(data, '\n')); err != nil {
			t.Errorf("write request: %v", err)
		}
	}

	writeReq(Request{ID: "r1", Method: "trigger_hook"})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("handler not started")
	}

	writeReq(Request{ID: "r2", Method: MethodCancel, Params: json.RawMessage(`{"id":"r1"}`)})
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("handler ctx not canceled by MethodCancel")
	}
}

// contextHandlerFunc 便于测试用函数字面量实现 ContextRequestHandler
type contextHandlerFunc func(ctx context.Context, method string, params json.RawMessage) (interface{}, error)

func (f contextHandlerFunc) HandleContext(ctx context.Context, method string, params json.RawMessage) (interface{}, error) {
	return f(ctx, method, params)
}
