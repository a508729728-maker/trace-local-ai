package plugin

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// ProtocolVersion 插件 RPC 协议版本号（Phase 5：协议版本化设计）。
// 兼容策略：请求/响应均携带 Proto 可选字段，旧版本插件不识别该字段时
// JSON 反序列化自动忽略（零成本兼容）；主进程按 min(本地, 插件) 版本
// 开启对应特性开关。当前 v1 为基线版本，字段仅作协商预留。
const ProtocolVersion = 1

// MethodCancel 主进程 → 插件宿主的取消通知（best-effort）：
// 主进程侧 RPC 超时后发送，宿主据此取消对应在途请求的 context，
// 让 ONNX 推理 / 向量检索等重计算在可中断边界提前退出。
const MethodCancel = "cancel"

// cancelParams 取消通知参数：ID 为目标在途请求的 ID
type cancelParams struct {
	ID string `json:"id"`
}

// Request 主进程发给插件宿主的请求
type Request struct {
	ID     string          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
	Proto  int             `json:"proto,omitempty"` // Phase 5：协议版本（未填视为 v1）
}

// Response 插件宿主返回给主进程的响应
type Response struct {
	ID      string          `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   string          `json:"error,omitempty"`
	Code    int             `json:"code,omitempty"`    // 标准业务错误码（0=成功）
	Message string          `json:"message,omitempty"` // 用户可读错误消息
	Proto   int             `json:"proto,omitempty"`   // Phase 5：协议版本回显（宿主侧版本）
}

// RPCClient 主进程侧的 RPC 客户端（通过 stdin/stdout 与插件宿主通信）
//
// 并发模型：
//   - 常驻 reader goroutine 读取响应并按请求 ID 分发，支持多请求并发在途；
//   - 单次调用超时仅放弃本次等待（迟到响应按 ID 丢弃），绝不关闭 stdin——
//     旧实现"超时即 Close() 关 stdin"会让插件读到 EOF 优雅退出（Shutting down），
//     被主程序误判为崩溃并触发 Patrol 循环重启，属于典型的"超时误杀"。
type RPCClient struct {
	stdin  io.WriteCloser
	stdout *bufio.Reader

	writeMu sync.Mutex // 串行化 stdin 写入（与读端分离）

	pendingMu sync.Mutex
	pending   map[string]chan *pendingResult // 在途请求：ID → 结果投递通道

	closeOnce sync.Once
	done      chan struct{} // 关闭即通道终结（主动 Close 或读到 EOF）
}

// pendingResult 单个在途请求的最终结果（resp 与 err 二选一）
type pendingResult struct {
	resp *Response
	err  error
}

// NewRPCClient 创建 RPC 客户端实例，并启动常驻响应读取 goroutine
func NewRPCClient(stdin io.WriteCloser, stdout io.Reader) *RPCClient {
	c := &RPCClient{
		stdin:   stdin,
		stdout:  bufio.NewReader(stdout),
		pending: make(map[string]chan *pendingResult),
		done:    make(chan struct{}),
	}
	go c.readLoop()
	return c
}

// Call 发送请求并等待响应（带超时保护，默认 30 秒）
func (c *RPCClient) Call(method string, params interface{}) (*Response, error) {
	return c.CallWithTimeout(method, params, 30*time.Second)
}

// CallWithTimeout 发送请求并等待响应（自定义超时）。
// 超时仅放弃本次等待并按 ID 丢弃迟到响应，不关闭 stdin、不影响其他在途调用；
// 插件进程的优雅退出由 remote.Stop 显式 Close 触发（stdin EOF 语义）。
func (c *RPCClient) CallWithTimeout(method string, params interface{}, timeout time.Duration) (*Response, error) {
	return c.call(nil, method, params, timeout)
}

// CallContext 发送请求并等待响应，ctx 取消（含上游 2s 语义预算超时）时
// 立即放弃等待并向宿主发送 cancel 通知，使插件侧重计算在可中断边界提前退出。
// timeout <= 0 表示不设独立超时，仅由 ctx / 通道终结控制。
func (c *RPCClient) CallContext(ctx context.Context, method string, params interface{}, timeout time.Duration) (*Response, error) {
	return c.call(ctx, method, params, timeout)
}

// call RPC 调用内核：超时、上游 ctx 取消、通道终结三条退出路径
// 都会清理在途注册，其中前两条额外发送 best-effort cancel 通知。
func (c *RPCClient) call(ctx context.Context, method string, params interface{}, timeout time.Duration) (*Response, error) {
	// 通道已终结（主动 Close 或插件进程退出）：快速失败
	select {
	case <-c.done:
		return nil, fmt.Errorf("plugin connection closed (method: %s)", method)
	default:
	}

	var ctxDone <-chan struct{}
	if ctx != nil {
		// 上游已取消：无需发送请求
		select {
		case <-ctx.Done():
			err := ctx.Err()
			if err == nil {
				err = context.Canceled
			}
			return nil, fmt.Errorf("rpc call canceled before send (method: %s): %w", method, err)
		default:
		}
		ctxDone = ctx.Done()
	}

	var paramBytes json.RawMessage
	if params != nil {
		data, err := json.Marshal(params)
		if err != nil {
			return nil, fmt.Errorf("marshal params: %w", err)
		}
		paramBytes = data
	}

	req := Request{
		ID:     generateID(),
		Method: method,
		Params: paramBytes,
		Proto:  ProtocolVersion, // Phase 5：请求携带协议版本，供宿主协商特性
	}

	data, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	ch := make(chan *pendingResult, 1)
	c.pendingMu.Lock()
	c.pending[req.ID] = ch
	c.pendingMu.Unlock()

	if _, err := c.writeLine(append(data, '\n')); err != nil {
		c.removePending(req.ID)
		return nil, fmt.Errorf("write request: %w", err)
	}

	var timerC <-chan time.Time
	if timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		timerC = timer.C
	}

	select {
	case res := <-ch:
		if res.err != nil {
			return nil, res.err // 通道终结：readLoop 统一失败所有在途调用
		}
		if res.resp.Error != "" {
			return res.resp, fmt.Errorf("rpc error: %s", res.resp.Error)
		}
		return res.resp, nil
	case <-c.done:
		// 兜底：call 晚于 failAllPending 注册的极端窗口下由 done 唤醒，清理自身注册
		c.removePending(req.ID)
		return nil, fmt.Errorf("plugin connection closed (method: %s)", method)
	case <-ctxDone:
		// 上游 ctx 取消（如 2s 语义预算耗尽）：放弃等待并通知宿主中断重计算
		c.removePending(req.ID)
		c.sendCancel(req.ID)
		err := ctx.Err()
		if err == nil {
			err = context.Canceled
		}
		return nil, fmt.Errorf("rpc call canceled (method: %s): %w", method, err)
	case <-timerC:
		// 仅放弃本次等待：按 ID 移除注册，迟到响应将被 readLoop 丢弃
		c.removePending(req.ID)
		// best-effort 通知宿主取消在途计算（不注册 pending、不等待响应）
		c.sendCancel(req.ID)
		return nil, fmt.Errorf("rpc call timeout after %v (method: %s)", timeout, method)
	}
}

// sendCancel 超时后尽力发送取消通知：写失败只忽略，绝不阻塞调用方的超时返回。
// 不注册 pending、不等待响应（宿主对 cancel 的响应会被 readLoop 按无匹配 ID 丢弃）。
func (c *RPCClient) sendCancel(id string) {
	select {
	case <-c.done:
		return // 通道已终结，无需也无法发送
	default:
	}

	params, err := json.Marshal(cancelParams{ID: id})
	if err != nil {
		return
	}
	data, err := json.Marshal(Request{
		ID:     generateID(),
		Method: MethodCancel,
		Params: params,
		Proto:  ProtocolVersion,
	})
	if err != nil {
		return
	}
	_, _ = c.writeLine(append(data, '\n'))
}

// writeLine 串行化写入一行请求（与读端分离，支持多请求并发在途）
func (c *RPCClient) writeLine(line []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.stdin.Write(line)
}

// readLoop 常驻读取插件响应并按 ID 分发；读到 EOF/错误即视为通道终结，
// 失败所有在途调用。这里绝不主动关闭 stdin——杀进程是 Stop 的职责。
func (c *RPCClient) readLoop() {
	for {
		line, err := c.stdout.ReadBytes('\n')
		if err != nil {
			c.markClosed(fmt.Errorf("plugin connection closed: %w", err))
			return
		}

		var resp Response
		if err := json.Unmarshal(line, &resp); err != nil {
			continue // 无法路由的坏行只能丢弃
		}

		c.pendingMu.Lock()
		ch := c.pending[resp.ID]
		delete(c.pending, resp.ID)
		c.pendingMu.Unlock()

		if ch != nil {
			ch <- &pendingResult{resp: &resp} // 缓冲 1：绝不阻塞 readLoop
		}
		// 无匹配在途请求（如超时后迟到的响应）：按 ID 丢弃，避免误串响应
	}
}

// removePending 移除在途请求注册（调用方超时/写失败时调用）
func (c *RPCClient) removePending(id string) {
	c.pendingMu.Lock()
	delete(c.pending, id)
	c.pendingMu.Unlock()
}

// failAllPending 失败并清理所有在途请求
func (c *RPCClient) failAllPending(cause error) {
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	for id, ch := range c.pending {
		delete(c.pending, id)
		ch <- &pendingResult{err: cause} // 缓冲 1：绝不阻塞
	}
}

// markClosed 终结通道：失败所有在途调用并关闭 done（幂等）
func (c *RPCClient) markClosed(cause error) {
	c.closeOnce.Do(func() {
		c.failAllPending(cause)
		close(c.done)
	})
}

// Close 关闭客户端连接（关闭 stdin 触发插件进程读到 EOF 自行退出，
// remote.Stop 的优雅关闭依赖该语义；同时失败所有在途调用）
func (c *RPCClient) Close() error {
	c.markClosed(fmt.Errorf("rpc client closed"))
	if c.stdin != nil {
		return c.stdin.Close()
	}
	return nil
}

// RPCServer 插件宿主侧的 RPC 服务端（从 stdin 读请求，从 stdout 写响应）
type RPCServer struct {
	stdin   *bufio.Reader
	stdout  io.Writer
	handler RequestHandler

	ctxHandler ContextRequestHandler // 可选：支持取消的上下文处理器，nil 时退回旧签名

	mu sync.Mutex // 保护 stdout 并发写入

	inflightMu sync.Mutex                    // 保护在途请求表（与写锁分离，避免取消路径争用 stdout 锁）
	inflight   map[string]context.CancelFunc // 在途请求：请求 ID → 取消函数
}

// RequestHandler 请求处理器签名
type RequestHandler func(method string, params json.RawMessage) (interface{}, error)

// ContextRequestHandler 可选的上下文感知请求处理器：
// 实现该接口的宿主能收到与请求生命周期绑定的 ctx，配合 MethodCancel 在超时后中断重计算。
// 未实现时 Serve 继续走 RequestHandler 旧签名，旧插件无需改动即可运行。
type ContextRequestHandler interface {
	HandleContext(ctx context.Context, method string, params json.RawMessage) (interface{}, error)
}

// NewRPCServer 创建 RPC 服务端实例。
// 默认按旧签名 RequestHandler 调用；需要取消支持时用 SetContextHandler 注册。
func NewRPCServer(stdin io.Reader, stdout io.Writer, handler RequestHandler) *RPCServer {
	return &RPCServer{
		stdin:    bufio.NewReader(stdin),
		stdout:   stdout,
		handler:  handler,
		inflight: make(map[string]context.CancelFunc),
	}
}

// SetContextHandler 显式注册上下文感知处理器（可选）。
// 设置后 Serve 用 HandleContext 调用，支持 MethodCancel 取消在途请求。
func (s *RPCServer) SetContextHandler(h ContextRequestHandler) {
	s.ctxHandler = h
}

// Serve 运行 RPC 服务循环（并发模式：每个请求在独立 goroutine 中处理）
// 读请求仍在主线程顺序读取，避免 stdin 并发读取竞争
// 处理逻辑在独立 goroutine 中执行，重计算任务（如 ONNX 推理）不会阻塞其他请求
func (s *RPCServer) Serve() error {
	for {
		line, err := s.stdin.ReadBytes('\n')
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return fmt.Errorf("read request: %w", err)
		}

		var req Request
		if err := json.Unmarshal(line, &req); err != nil {
			s.writeError(req.ID, "invalid request: "+err.Error())
			continue
		}

		// 内建取消通知：只取消对应在途请求的 ctx，绝不进入业务 handler
		if req.Method == MethodCancel {
			s.handleCancel(req)
			continue
		}

		// 每请求独立 ctx：handler 返回即 cancel；主进程超时发来的 MethodCancel 可提前取消
		ctx, cancel := context.WithCancel(context.Background())
		s.registerInflight(req.ID, cancel)

		// 并发处理：避免重计算任务（ONNX 推理、向量搜索）阻塞整个 RPC 通道
		go func(req Request, ctx context.Context, cancel context.CancelFunc) {
			// 任何 handler panic 都不能让子进程闪退（否则父进程 RPC 读到 EOF，
			// 错误信息会丢失，表现为晦涩的"read response: EOF"）。
			// 这里把 panic 转为标准错误响应返回给父进程。
			defer func() {
				s.unregisterInflight(req.ID)
				cancel()
				if r := recover(); r != nil {
					s.writeError(req.ID, fmt.Sprintf("plugin handler panic: %v", r))
				}
			}()

			var result interface{}
			var handlerErr error
			if s.ctxHandler != nil {
				result, handlerErr = s.ctxHandler.HandleContext(ctx, req.Method, req.Params)
			} else {
				result, handlerErr = s.handler(req.Method, req.Params)
			}
			if handlerErr != nil {
				s.writeError(req.ID, handlerErr.Error())
				return
			}

			resultBytes, err := json.Marshal(result)
			if err != nil {
				s.writeError(req.ID, "marshal result: "+err.Error())
				return
			}

			s.writeResponse(Response{
				ID:     req.ID,
				Result: resultBytes,
				Proto:  ProtocolVersion, // Phase 5：响应回显宿主侧协议版本
			})
		}(req, ctx, cancel)
	}
}

// handleCancel 内建处理 MethodCancel：取消目标在途请求并返回 {"cancelled": bool}
func (s *RPCServer) handleCancel(req Request) {
	var cp cancelParams
	if err := json.Unmarshal(req.Params, &cp); err != nil {
		s.writeError(req.ID, "invalid cancel params: "+err.Error())
		return
	}

	cancelled := s.cancelInflight(cp.ID)
	result, _ := json.Marshal(map[string]bool{"cancelled": cancelled})
	s.writeResponse(Response{ID: req.ID, Result: result, Proto: ProtocolVersion})
}

// registerInflight 注册在途请求的取消函数
func (s *RPCServer) registerInflight(id string, cancel context.CancelFunc) {
	s.inflightMu.Lock()
	if s.inflight == nil {
		s.inflight = make(map[string]context.CancelFunc)
	}
	s.inflight[id] = cancel
	s.inflightMu.Unlock()
}

// unregisterInflight 注销在途请求（handler 返回后调用）
func (s *RPCServer) unregisterInflight(id string) {
	s.inflightMu.Lock()
	delete(s.inflight, id)
	s.inflightMu.Unlock()
}

// cancelInflight 取消指定在途请求；返回是否命中
func (s *RPCServer) cancelInflight(id string) bool {
	if id == "" {
		return false
	}
	s.inflightMu.Lock()
	cancel, ok := s.inflight[id]
	s.inflightMu.Unlock()
	if !ok {
		return false
	}
	cancel()
	return true
}

// writeResponse 串行化写入一行响应
func (s *RPCServer) writeResponse(resp Response) {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, _ := json.Marshal(resp)
	s.stdout.Write(append(data, '\n'))
}

func (s *RPCServer) writeError(id, errMsg string) {
	s.writeResponse(Response{
		ID:    id,
		Error: errMsg,
	})
}

var idCounter int64

func generateID() string {
	return fmt.Sprintf("rpc_%d", atomic.AddInt64(&idCounter, 1))
}
