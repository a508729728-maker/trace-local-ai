package plugin

import (
	"context"
	"os/exec"
	"sync"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// RemotePlugin 进程隔离的远程插件（通过子进程运行）
type RemotePlugin struct {
	info              *PluginInfo
	cmd               *exec.Cmd
	client            *RPCClient
	hooks             []*Hook
	logger            *utils.Logger
	pluginID          string
	pluginDir         string
	onExit            func(pluginID string, requested bool)
	onCrash           func(pluginID string, exitCode int) // 致命崩溃回调（P2-1 自愈重启）
	mu                sync.Mutex
	ctx               context.Context
	cancel            context.CancelFunc
	running           bool
	stopRequested     bool           // 已主动请求停机：此后子进程退出（含 exit 1）按正常停机处理，不再上报"意外退出"
	generation        int64          // 进程世代标记（防止旧 goroutine 覆盖新进程状态）
	parentRPCAddr     string         // 父进程 RPC 地址（传给子进程）
	parentRPCToken    string         // 会话令牌（子进程连接父进程 RPC 时鉴权）
	pluginCtx         *PluginContext // 保存 PluginContext 引用，用于 Stop 时撤销 token
	cachedHealthPort  int            // 缓存健康检查端口（避免每次走 RPC）
	cachedHealthToken string         // V4：/chat 系列端点鉴权 token（随端口一起缓存）

	// 搜索互斥 RPC 异步队列（搜索优先级最高：SetSearching 不得阻塞搜索主链路）
	setSearchingMu       sync.Mutex
	pendingSearching     bool // 最新待发送的搜索状态
	setSearchingInflight bool // 是否有 worker 正在发送中

	// 死亡取证状态（v0.2.25）：内存采样曲线 + stderr 尾部留存，意外退出时合成 crash 报告
	forensics *pluginForensics
}

// NewRemotePlugin 创建远程插件实例
func NewRemotePlugin(info *PluginInfo, pluginDir string, logger *utils.Logger) *RemotePlugin {
	ctx, cancel := context.WithCancel(context.Background())
	return &RemotePlugin{
		info:      info,
		pluginID:  info.ID,
		pluginDir: pluginDir,
		hooks:     make([]*Hook, 0),
		logger:    logger,
		ctx:       ctx,
		cancel:    cancel,
	}
}

// SetOnExit 设置子进程退出回调（由 Manager 设置）。
// requested=true 表示本次退出由 Stop/热更新/卸载等主动操作触发，调用方不得据此置错误态。
func (p *RemotePlugin) SetOnExit(callback func(pluginID string, requested bool)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.onExit = callback
}

// SetOnCrash 设置子进程致命崩溃回调（exit code 已知且非 0，由 Manager 设置）
// 与 onExit 同时触发：onExit 负责状态置错，onCrash 负责有限次自愈重启。
func (p *RemotePlugin) SetOnCrash(callback func(pluginID string, exitCode int)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.onCrash = callback
}

// ID 返回插件 ID
func (p *RemotePlugin) ID() string {
	return p.pluginID
}

// Name 返回插件名称
func (p *RemotePlugin) Name() string {
	if p.info != nil {
		return p.info.Name
	}
	return p.pluginID
}

// Version 返回插件版本
func (p *RemotePlugin) Version() string {
	if p.info != nil {
		return p.info.Version
	}
	return "unknown"
}

// Description 返回插件描述
func (p *RemotePlugin) Description() string {
	if p.info != nil {
		return p.info.Description
	}
	return ""
}

// Author 返回插件作者
func (p *RemotePlugin) Author() string {
	if p.info != nil {
		return p.info.Author
	}
	return ""
}

// Dependencies 返回插件依赖
func (p *RemotePlugin) Dependencies() []string {
	if p.info != nil {
		return p.info.Dependencies
	}
	return nil
}

func (p *RemotePlugin) Category() string {
	if p.info != nil {
		return p.info.Category
	}
	return ""
}
