package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// RemoteHookParams 远程钩子初始化参数
type RemoteHookParams struct {
	Event    string `json:"event"`
	Priority int    `json:"priority"`
}

// RegisterHooks 注册远程插件的钩子
func (p *RemotePlugin) RegisterHooks(hookManager *HookManager) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.client == nil {
		p.logger.Errorf("[RemotePlugin] Cannot register hooks, plugin not running: %s", p.pluginID)
		return
	}

	resp, err := p.client.Call("list_hooks", nil)
	if err != nil {
		p.logger.Errorf("[RemotePlugin] Failed to list hooks for %s: %v", p.pluginID, err)
		return
	}

	var hooks []RemoteHookParams
	if err := json.Unmarshal(resp.Result, &hooks); err != nil {
		p.logger.Errorf("[RemotePlugin] Failed to unmarshal hooks for %s: %v", p.pluginID, err)
		return
	}

	for _, h := range hooks {
		hook := &Hook{
			Event:    h.Event,
			Handler:  p.createRemoteHookHandler(h.Event),
			Priority: h.Priority,
			PluginID: p.pluginID,
		}
		p.hooks = append(p.hooks, hook)
		hookManager.RegisterHook(hook.Event, hook.Handler, hook.Priority, hook.PluginID)
	}

	p.logger.Debugf("[RemotePlugin] Registered %d hooks for %s", len(hooks), p.pluginID)
}

// createRemoteHookHandler 创建远程钩子处理器（通过 RPC 转发）
func (p *RemotePlugin) createRemoteHookHandler(event string) HookFunc {
	return func(ctx context.Context, params []byte) ([]byte, error) {
		p.mu.Lock()
		if p.client == nil || !p.running {
			p.mu.Unlock()
			return params, fmt.Errorf("plugin not running: %s", p.pluginID)
		}
		client := p.client
		p.mu.Unlock()

		// 用调用方 ctx 驱动 RPC：上游 ctx 取消（如语义检索 2s 预算耗尽）时
		// 立即发送 cancel 通知，让插件侧 ONNX 推理在可中断边界退出，避免后台空烧算力。
		resp, err := client.CallContext(ctx, "trigger_hook", map[string]interface{}{
			"event":  event,
			"params": string(params),
		}, 30*time.Second)
		if err != nil {
			if !p.IsProcessAlive() {
				p.handleUnexpectedExit()
			}
			return params, fmt.Errorf("remote hook error: %w", err)
		}

		var result string
		if err := json.Unmarshal(resp.Result, &result); err != nil {
			return params, nil
		}

		return []byte(result), nil
	}
}

// SetSearching 设置搜索状态（RPC 转发到子进程，搜索与索引互斥机制）
// 异步发送：ONNX 推理满载时子进程 RPC 响应可能延迟数百 ms，
// 若同步等待会拖慢搜索主链路（历史问题：短词 FTS5 仅 16ms 却被插件 RPC 拖到 600ms+）。
// 使用"最新值覆盖"队列：连续多次 SetSearching 时只保证最终状态一致，不逐次等待。
func (p *RemotePlugin) SetSearching(searching bool) {
	p.mu.Lock()
	if p.client == nil || !p.running {
		p.mu.Unlock()
		return
	}
	client := p.client
	p.mu.Unlock()

	p.setSearchingMu.Lock()
	p.pendingSearching = searching
	if p.setSearchingInflight {
		p.setSearchingMu.Unlock()
		return // worker 正在发送中，发送完会检查到新值继续发
	}
	p.setSearchingInflight = true
	p.setSearchingMu.Unlock()

	go p.setSearchingWorker(client)
}

// setSearchingWorker 串行发送搜索状态 RPC，直到追上最新状态
func (p *RemotePlugin) setSearchingWorker(client *RPCClient) {
	for {
		p.setSearchingMu.Lock()
		value := p.pendingSearching
		p.setSearchingMu.Unlock()

		_, err := client.CallWithTimeout("set_searching", value, 3*time.Second)
		if err != nil {
			p.logger.Warnf("[RemotePlugin] SetSearching RPC failed: %v", err)
		}

		p.setSearchingMu.Lock()
		if p.pendingSearching == value {
			p.setSearchingInflight = false
			p.setSearchingMu.Unlock()
			return
		}
		p.setSearchingMu.Unlock()
	}
}

// GetVectorStatus 获取向量索引状态（RPC 转发到子进程）
func (p *RemotePlugin) GetVectorStatus() (string, int, int, string, string) {
	p.mu.Lock()
	if p.client == nil || !p.running {
		p.mu.Unlock()
		return "stopped", 0, 0, "", ""
	}
	client := p.client
	p.mu.Unlock()

	// 带超时保护：ONNX 推理满载时子进程 RPC 响应可能延迟，不能无上限阻塞搜索链路
	resp, err := client.CallWithTimeout("get_vector_status", nil, 2*time.Second)
	if err != nil {
		return "error", 0, 0, "", err.Error()
	}

	var result struct {
		Status string `json:"status"`
		Count  int    `json:"count"`
		Total  int    `json:"total"`
		Phase  string `json:"phase"`
		Error  string `json:"error"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return "error", 0, 0, "", err.Error()
	}
	return result.Status, result.Count, result.Total, result.Phase, result.Error
}

// GetVectorStatusDetail 获取向量索引状态详情（v1.1 RPC 转发到子进程，含批次/速度/ETA）
func (p *RemotePlugin) GetVectorStatusDetail() VectorStatusDetail {
	p.mu.Lock()
	if p.client == nil || !p.running {
		p.mu.Unlock()
		return VectorStatusDetail{Status: "stopped", EtaSeconds: -1}
	}
	client := p.client
	p.mu.Unlock()

	resp, err := client.CallWithTimeout("get_vector_status_detail", nil, 2*time.Second)
	if err != nil {
		return VectorStatusDetail{Status: "error", Error: err.Error(), EtaSeconds: -1}
	}

	var result VectorStatusDetail
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return VectorStatusDetail{Status: "error", Error: err.Error(), EtaSeconds: -1}
	}
	return result
}

// GetHealthPort 获取子进程健康检查 HTTP 端口（方案二：独立心跳通道）
// 返回 0 表示该插件不支持独立健康检查，Watchdog 应回退到 RPC 管道
// 使用缓存机制：首次获取后缓存，HTTP 失败时通过 ResetHealthPortCache() 重新获取
func (p *RemotePlugin) GetHealthPort() int {
	p.mu.Lock()
	if p.cachedHealthPort > 0 {
		port := p.cachedHealthPort
		p.mu.Unlock()
		return port
	}
	if p.client == nil || !p.running {
		p.mu.Unlock()
		return 0
	}
	client := p.client
	p.mu.Unlock()

	resp, err := client.CallWithTimeout("get_health_port", nil, 3*time.Second)
	if err != nil {
		return 0
	}

	var result struct {
		Port  int    `json:"port"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return 0
	}

	p.mu.Lock()
	p.cachedHealthPort = result.Port
	p.cachedHealthToken = result.Token
	p.mu.Unlock()
	return result.Port
}

// GetHealthAuthToken 获取 /chat 系列端点鉴权 token（V4）
// 与 GetHealthPort 同批 RPC 获取并缓存；端口未知时返回空串（调用方应放弃 HTTP 通道）
func (p *RemotePlugin) GetHealthAuthToken() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cachedHealthToken
}

// ResetHealthPortCache 重置健康检查端口缓存（HTTP 检查失败时调用，重新走 RPC 获取）
func (p *RemotePlugin) ResetHealthPortCache() {
	p.mu.Lock()
	p.cachedHealthPort = 0
	p.cachedHealthToken = ""
	p.mu.Unlock()
}
