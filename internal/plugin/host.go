package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// BuiltinFactoryLookup 内置插件工厂查找函数（由 builtin 包在 init 中注入）
var BuiltinFactoryLookup func(pluginID string) (func() Plugin, error)

// Host 插件宿主（在子进程中运行，接收 RPC 请求管理插件生命周期）
type Host struct {
	config        *PluginConfigFile
	plugin        Plugin
	pluginCtx     *PluginContext // 保留插件上下文引用，供 set_vector_data 等 RPC 更新
	logger        *utils.Logger
	hookManager   *HookManager
	isRunning     bool
	parentRPCAddr string // 父进程 RPC 地址
	sessionToken  string // 会话令牌
}

// RunPluginHost 在插件宿主模式下运行（从 os.Stdin/os.Stdout 通信）
func RunPluginHost() {
	var pluginID string
	var pluginsDir string
	var isHost bool
	var parentRPCAddr string
	var sessionToken string

	flag.BoolVar(&isHost, "plugin-host", false, "以插件宿主模式运行")
	flag.StringVar(&pluginID, "plugin-id", "", "插件 ID")
	flag.StringVar(&pluginsDir, "plugins-dir", "./plugins", "插件目录")
	flag.StringVar(&parentRPCAddr, "parent-rpc", "", "父进程 RPC 地址")
	flag.StringVar(&sessionToken, "session-token", "", "会话令牌")
	flag.Parse()

	if pluginID == "" {
		pluginID = getFlagValueAfter("--plugin-id")
	}
	if pluginsDir == "./plugins" {
		if v := getFlagValueAfter("--plugins-dir"); v != "" {
			pluginsDir = v
		}
	}
	if parentRPCAddr == "" {
		parentRPCAddr = getFlagValueAfter("--parent-rpc")
	}
	// V6：会话令牌优先从环境变量读取（避免命令行暴露），
	// 命令行 flag 仅为兼容旧版独立插件二进制（旧编译只认命令行参数）。
	if v := os.Getenv("HCJ_PARENT_SESSION_TOKEN"); v != "" {
		sessionToken = v
	}
	if sessionToken == "" {
		sessionToken = getFlagValueAfter("--session-token")
	}

	if pluginID == "" {
		fmt.Fprintf(os.Stderr, "usage: plugin-host --plugin-id=<id> --plugins-dir=<dir>\n")
		os.Exit(1)
	}

	logger := utils.NewLogger()
	logger.Infof("[PluginHost] Starting plugin host for: %s", pluginID)

	configPath := filepath.Join(pluginsDir, pluginID, "plugin.json")
	data, err := os.ReadFile(configPath)
	if err != nil {
		logger.Errorf("[PluginHost] Failed to read config: %v", err)
		os.Exit(1)
	}

	// 剥离 UTF-8 BOM：防止外部工具（PowerShell Out-File、Windows 记事本等）写入 BOM 导致 JSON 解析失败
	data = stripBOM(data)

	var config PluginConfigFile
	if err := json.Unmarshal(data, &config); err != nil {
		logger.Errorf("[PluginHost] Failed to parse config: %v", err)
		os.Exit(1)
	}

	host := &Host{
		config:        &config,
		logger:        logger,
		hookManager:   NewHookManager(logger),
		parentRPCAddr: parentRPCAddr,
		sessionToken:  sessionToken,
	}

	server := NewRPCServer(os.Stdin, os.Stdout, host.handleRequest)
	// 注册上下文感知处理器：宿主可接收 RPC 超时后的取消通知，中断 vector.search 等重计算
	server.SetContextHandler(host)
	logger.Infof("[PluginHost] RPC server ready for: %s", pluginID)

	// 停机阶段兜底 recover：插件 Stop/收尾（ONNX session 释放、向量索引 close、
	// 后台 worker 排空等）抛出的 panic 不能让宿主进程以非 0 退出——父进程会把
	// 非 0 退出码判定为「插件崩溃」，热更新时误报 "Plugin process exited unexpectedly"。
	// Serve 读到 stdin EOF 即父进程主动关闭 RPC 通道，属正常停机：恢复后自然返回，退出码 0。
	defer func() {
		if r := recover(); r != nil {
			logger.Errorf("[PluginHost] recovered panic during shutdown, treated as normal stop (exit code 0): %v\n%s", r, debug.Stack())
		}
	}()

	if err := server.Serve(); err != nil {
		logger.Errorf("[PluginHost] RPC server error: %v", err)
		os.Exit(1)
	}

	logger.Infof("[PluginHost] Shutting down: %s", pluginID)
}

// stopPluginSafely 调用插件 Stop，并吞掉收尾阶段的 panic。
// 插件停机时（ONNX session 释放 / 索引 close / worker 排空）可能抛 panic，
// 这类 panic 若向上冒泡会打断宿主的正常停机流程；统一在此 recover 并记为 error，
// 确保 stop RPC 正常返回、宿主随后以 exit code 0 退出（父进程据此判定为正常停机）。
func (h *Host) stopPluginSafely() (err error) {
	defer func() {
		if r := recover(); r != nil {
			h.logger.Errorf("[PluginHost] panic in plugin Stop (recovered, treated as normal stop): %v\n%s", r, debug.Stack())
			err = nil
		}
	}()
	if h.plugin == nil {
		return nil
	}
	return h.plugin.Stop()
}

func getFlagValueAfter(prefix string) string {
	for i, arg := range os.Args {
		if arg == prefix && i+1 < len(os.Args) {
			return os.Args[i+1]
		}
	}
	return ""
}

func (h *Host) handleRequest(method string, params json.RawMessage) (interface{}, error) {
	switch method {
	case "init":
		return h.handleInit(params)
	case "start":
		return h.handleStart(params)
	case "stop":
		return h.handleStop(params)
	case "list_hooks":
		return h.handleListHooks(params)
	case "trigger_hook":
		return h.handleTriggerHook(params)
	case "set_searching":
		return h.handleSetSearching(params)
	case "get_vector_status":
		return h.handleGetVectorStatus(params)
	case "get_vector_status_detail":
		return h.handleGetVectorStatusDetail(params)
	case "get_health_port":
		return h.handleGetHealthPort(params)
	case "search":
		return h.handleSearch(params)
	default:
		return nil, fmt.Errorf("unknown method: %s", method)
	}
}

// HandleContext 实现 ContextRequestHandler：把 RPC 请求的 ctx 传入钩子调用链，
// 使主进程超时后的 MethodCancel 能中断 vector.search 等重计算的 handler。
func (h *Host) HandleContext(ctx context.Context, method string, params json.RawMessage) (interface{}, error) {
	if method == "trigger_hook" {
		var req struct {
			Event  string `json:"event"`
			Params string `json:"params"`
		}
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, fmt.Errorf("invalid trigger params: %w", err)
		}
		result := h.hookManager.TriggerHookContext(ctx, req.Event, []byte(req.Params))
		return string(result), nil
	}
	// 其余方法无重计算，沿用无 ctx 的旧分发（行为完全不变）
	return h.handleRequest(method, params)
}

func (h *Host) handleInit(params json.RawMessage) (interface{}, error) {
	var req struct {
		Config  map[string]interface{} `json:"config"`
		Context *PluginContextDTO      `json:"context"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("invalid init params: %w", err)
	}

	if BuiltinFactoryLookup == nil {
		return nil, fmt.Errorf("builtin factory lookup not registered")
	}

	// 工厂 id 优先取 internal_id（商城行 id 与内置 id 不一致时保留的内置 id），
	// 否则回退到 plugin.json 的 id——保证插件二进制启动后能正确找到对应工厂。
	factoryID := h.config.ID
	if h.config.InternalID != "" {
		factoryID = h.config.InternalID
	}

	factory, err := BuiltinFactoryLookup(factoryID)
	if err != nil {
		return nil, fmt.Errorf("builtin plugin not found: %s", factoryID)
	}

	// 防御：BuiltinFactoryLookup 对未注册插件返回 (nil, nil)，直接调用 factory()
	// 会 nil 指针崩溃，导致子进程闪退、父进程 RPC 读到 EOF（表现为"加载插件失败: EOF"）。
	// 先回退到 plugin.json 的 id 再查一次（兼容旧版二进制/未写 internal_id 的场景），
	// 仍找不到则返回明确错误，而非崩溃。
	if factory == nil && factoryID != h.config.ID {
		factory, err = BuiltinFactoryLookup(h.config.ID)
		if err != nil {
			return nil, fmt.Errorf("builtin plugin not found: %s", h.config.ID)
		}
	}
	if factory == nil {
		return nil, fmt.Errorf("builtin plugin factory not registered: %s (请确认插件二进制与 plugin.json 的 internal_id/id 匹配)", factoryID)
	}

	h.plugin = factory()

	var pluginCtx *PluginContext
	if req.Context != nil {
		pluginCtx = NewPluginContextFromDTO(req.Context)
	}

	h.pluginCtx = pluginCtx

	// 连接父进程 RPC（双向通信：子进程可主动拉取数据）
	if h.parentRPCAddr != "" && h.sessionToken != "" && pluginCtx != nil {
		parentClient, err := NewParentRPCClient(h.parentRPCAddr, h.sessionToken)
		if err != nil {
			h.logger.Warnf("[PluginHost] Failed to connect to parent RPC at %s: %v (will retry later)", h.parentRPCAddr, err)
		} else {
			pluginCtx.SetParentRPCClient(parentClient)
			h.logger.Infof("[PluginHost] Connected to parent RPC at %s", h.parentRPCAddr)
		}
	}

	if err := h.plugin.Init(pluginCtx, req.Config); err != nil {
		return nil, fmt.Errorf("init plugin: %w", err)
	}

	// 在 Init 后立即注册 hooks，与进程内插件的 LoadPlugin 流程保持一致
	// 这样主进程调用 RegisterHooks → list_hooks 时能拿到完整的 hook 列表
	h.plugin.RegisterHooks(h.hookManager)

	hooks := h.hookManager.ListHooks()
	hookCount := 0
	for _, hs := range hooks {
		hookCount += len(hs)
	}

	h.logger.Infof("[PluginHost] Plugin initialized: %s (hooks: %d)", h.config.ID, hookCount)
	return h.config, nil
}

func (h *Host) handleStart(params json.RawMessage) (interface{}, error) {
	if h.plugin == nil {
		return nil, fmt.Errorf("plugin not initialized")
	}

	// 启动来源（可选参数）：宿主据此决定是否允许全量重建等副作用。
	var req struct {
		Source string `json:"source"`
	}
	_ = json.Unmarshal(params, &req)
	if sa, ok := h.plugin.(StartSourceAware); ok && req.Source != "" {
		sa.SetStartSource(req.Source)
		defer sa.SetStartSource("")
	}

	if err := h.plugin.Start(); err != nil {
		// 待配置（10116）以显式 code 前缀回传：RPC 只保留错误字符串，
		// 主程序侧据此还原结构化错误码，避免依赖自然语言匹配。
		var nc interface{ NeedsConfig() (string, string) }
		if errors.As(err, &nc) {
			reason, fingerprint := nc.NeedsConfig()
			return nil, fmt.Errorf("code=10116 reason=%s fingerprint=%s", reason, fingerprint)
		}
		return nil, fmt.Errorf("start plugin: %w", err)
	}

	h.isRunning = true

	h.logger.Infof("[PluginHost] Plugin started: %s (source=%s)", h.config.ID, req.Source)
	return map[string]interface{}{
		"status": "running",
	}, nil
}

func (h *Host) handleStop(params json.RawMessage) (interface{}, error) {
	// 用安全包装调用 Stop：panic 不外泄，stop RPC 正常返回，宿主随后以 0 退出
	if err := h.stopPluginSafely(); err != nil {
		h.logger.Warnf("[PluginHost] Stop error: %v", err)
	}
	h.isRunning = false
	h.logger.Infof("[PluginHost] Plugin stopped: %s", h.config.ID)
	return map[string]string{"status": "stopped"}, nil
}

func (h *Host) handleListHooks(params json.RawMessage) (interface{}, error) {
	hooks := h.hookManager.ListHooks()
	result := make([]RemoteHookParams, 0)

	for _, hs := range hooks {
		for _, hook := range hs {
			result = append(result, RemoteHookParams{
				Event:    hook.Event,
				Priority: hook.Priority,
			})
		}
	}

	return result, nil
}

func (h *Host) handleTriggerHook(params json.RawMessage) (interface{}, error) {
	var req struct {
		Event  string `json:"event"`
		Params string `json:"params"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("invalid trigger params: %w", err)
	}

	result := h.hookManager.TriggerHook(req.Event, []byte(req.Params))
	return string(result), nil
}

// handleSetSearching 处理搜索状态切换（RPC 转发，仅 vector 插件支持）
func (h *Host) handleSetSearching(params json.RawMessage) (interface{}, error) {
	var searching bool
	if err := json.Unmarshal(params, &searching); err != nil {
		return nil, fmt.Errorf("invalid set_searching params: %w", err)
	}

	if setter, ok := h.plugin.(interface{ SetSearching(bool) }); ok {
		setter.SetSearching(searching)
	}
	return nil, nil
}

// handleGetVectorStatus 处理向量状态查询（RPC 转发，仅 vector 插件支持）
func (h *Host) handleGetVectorStatus(params json.RawMessage) (interface{}, error) {
	if vp, ok := h.plugin.(interface {
		GetVectorStatus() (string, int, int, string, string)
	}); ok {
		status, count, total, phase, errMsg := vp.GetVectorStatus()
		return map[string]interface{}{
			"status": status,
			"count":  count,
			"total":  total,
			"phase":  phase,
			"error":  errMsg,
		}, nil
	}
	return map[string]interface{}{
		"status": "unsupported",
		"count":  0,
		"total":  0,
		"phase":  "",
		"error":  "",
	}, nil
}

// handleGetVectorStatusDetail 处理向量状态详情查询（v1.1 RPC 转发，仅 vector 插件支持）
// 返回批次/速度/ETA 等扩展字段；不支持时返回 status="unsupported" 的零值 detail（EtaSeconds=-1）
func (h *Host) handleGetVectorStatusDetail(params json.RawMessage) (interface{}, error) {
	if vp, ok := h.plugin.(interface {
		GetVectorStatusDetail() VectorStatusDetail
	}); ok {
		return vp.GetVectorStatusDetail(), nil
	}
	return VectorStatusDetail{
		Status:     "unsupported",
		EtaSeconds: -1,
	}, nil
}

// handleGetHealthPort 处理健康检查端口查询（方案二：独立心跳通道）
// 仅 vector 插件支持，返回 0 表示未启用独立健康检查；同时上报 /chat 鉴权 token（V4）
func (h *Host) handleGetHealthPort(params json.RawMessage) (interface{}, error) {
	if vp, ok := h.plugin.(interface{ HealthPort() int }); ok {
		result := map[string]interface{}{
			"port": vp.HealthPort(),
		}
		if ap, ok := h.plugin.(interface{ HealthAuthToken() string }); ok {
			result["token"] = ap.HealthAuthToken()
		}
		return result, nil
	}
	return map[string]interface{}{
		"port": 0,
	}, nil
}

// handleSearch 处理聚合搜索请求（主程序 SearchAggregator 广播的 plugin.search RPC）。
// 仅实现了 SearchProvider 可选接口的插件支持；未实现时返回错误，主程序静默跳过该插件。
// 子进程侧兜底 3s 超时（主程序调用侧统一 500ms 超时先放弃等待），防止插件实现死循环拖死宿主。
func (h *Host) handleSearch(params json.RawMessage) (interface{}, error) {
	sp, ok := h.plugin.(SearchProvider)
	if !ok {
		return nil, fmt.Errorf("plugin %s does not implement search provider", h.config.ID)
	}
	var req model.PluginSearchRequest
	if len(params) > 0 {
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, fmt.Errorf("invalid search params: %w", err)
		}
	}
	query := strings.TrimSpace(req.Query)
	if query == "" {
		return model.PluginSearchResponse{Items: []model.SearchItem{}}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	items, err := sp.SearchItems(ctx, query, req.Limit)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []model.SearchItem{}
	}
	// Provider 字段由宿主统一填充，插件实现无需关心自身注册 ID
	for i := range items {
		if items[i].Provider == "" {
			items[i].Provider = h.config.ID
		}
	}
	return model.PluginSearchResponse{Items: items}, nil
}

// stripBOM 剥离 UTF-8 BOM（0xEF 0xBB 0xBF），防止外部工具写入的 BOM 导致 JSON 解析失败
func stripBOM(data []byte) []byte {
	if len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF {
		return data[3:]
	}
	return data
}
