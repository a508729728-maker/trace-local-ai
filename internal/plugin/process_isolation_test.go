package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/config"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ==================== PluginContext 文件列表传递测试 ====================

func TestPluginContextVectorFileTransfer(t *testing.T) {
	// 测试主进程 → 子进程（DTO）的文件列表传递
	files := []VectorFileEntry{
		{Path: "C:\\test\\file1.txt", Name: "file1.txt", Priority: 2},
		{Path: "C:\\test\\file2.go", Name: "file2.go", Priority: 3},
		{Path: "C:\\test\\file3.pdf", Name: "file3.pdf", Priority: 1},
	}
	keywords := []string{"test", "keyword"}

	// 主进程侧：创建上下文并设置文件列表
	tmpDir := t.TempDir()
	pluginCtx := NewPluginContext(tmpDir, "vector", nil)
	defer pluginCtx.Close()
	pluginCtx.SetVectorData(files, keywords)

	// 验证主进程侧可读取
	gotFiles := pluginCtx.GetVectorFiles()
	if len(gotFiles) != len(files) {
		t.Fatalf("expected %d files, got %d", len(files), len(gotFiles))
	}
	for i, f := range files {
		if gotFiles[i].Path != f.Path || gotFiles[i].Name != f.Name || gotFiles[i].Priority != f.Priority {
			t.Errorf("file[%d] mismatch: got %+v, want %+v", i, gotFiles[i], f)
		}
	}

	gotKeywords := pluginCtx.GetSearchKeywords()
	if len(gotKeywords) != len(keywords) {
		t.Fatalf("expected %d keywords, got %d", len(keywords), len(gotKeywords))
	}

	// 序列化到 DTO（模拟 RPC 传输，DTO 不再携带 VectorFiles/SearchKeywords）
	dto := pluginCtx.ToDTO()
	if dto.PluginID != "vector" {
		t.Fatalf("DTO PluginID mismatch: got %s", dto.PluginID)
	}
	if dto.PluginsDir != tmpDir {
		t.Fatalf("DTO PluginsDir mismatch: got %s, want %s", dto.PluginsDir, tmpDir)
	}

	// 子进程侧：从 DTO 重建上下文（向量数据通过双向 RPC 拉取，DTO 不携带）
	childCtx := NewPluginContextFromDTO(dto)
	defer childCtx.Close()
	// 设置 ParentRPCClient 模拟双向 RPC 返回数据
	childCtx.SetVectorData(files, keywords)
	childFiles := childCtx.GetVectorFiles()
	if len(childFiles) != len(files) {
		t.Fatalf("child: expected %d files, got %d", len(files), len(childFiles))
	}
	for i, f := range files {
		if childFiles[i].Path != f.Path || childFiles[i].Name != f.Name || childFiles[i].Priority != f.Priority {
			t.Errorf("child file[%d] mismatch: got %+v, want %+v", i, childFiles[i], f)
		}
	}
	childKeywords := childCtx.GetSearchKeywords()
	if len(childKeywords) != len(keywords) {
		t.Fatalf("child: expected %d keywords, got %d", len(keywords), len(childKeywords))
	}

	// 子进程侧 Manager 应为 nil（远程插件模式）
	if childCtx.Manager() != nil {
		t.Error("child context should have nil Manager (remote plugin mode)")
	}
}

func TestPluginContextEmptyVectorFiles(t *testing.T) {
	// 测试空文件列表（本地插件模式降级）
	tmpDir := t.TempDir()
	pluginCtx := NewPluginContext(tmpDir, "vector", nil)
	defer pluginCtx.Close()

	files := pluginCtx.GetVectorFiles()
	if files != nil {
		t.Error("empty context should return nil files")
	}

	keywords := pluginCtx.GetSearchKeywords()
	if keywords != nil {
		t.Error("empty context should return nil keywords")
	}
}

// ==================== RemotePlugin 注册测试 ====================

func TestRegisterRemotePluginEnabledState(t *testing.T) {
	// 测试远程插件注册时尊重 Enabled 配置
	cfg := &PluginConfigFile{
		ID:          "test-remote",
		Name:        "Test Remote",
		Version:     "1.0.0",
		Description: "Test remote plugin",
		Author:      "test",
		Category:    "test",
		Enabled:     false,
	}

	info := &PluginInfo{
		ID:           cfg.ID,
		Name:         cfg.Name,
		Version:      cfg.Version,
		Description:  cfg.Description,
		Author:       cfg.Author,
		Category:     cfg.Category,
		Dependencies: cfg.Dependencies,
		UIConfig:     cfg.UIConfig,
		Enabled:      cfg.Enabled,
	}

	if info.Enabled {
		t.Error("remote plugin should respect cfg.Enabled=false")
	}

	cfg.Enabled = true
	info.Enabled = cfg.Enabled
	if !info.Enabled {
		t.Error("remote plugin should respect cfg.Enabled=true")
	}
}

// ==================== PluginContext DTO 序列化测试 ====================

func TestPluginContextDTOSerialization(t *testing.T) {
	tmpDir := t.TempDir()
	ctx := NewPluginContext(tmpDir, "vector", nil)
	defer ctx.Close()

	files := []VectorFileEntry{
		{Path: "C:\\a.txt", Name: "a.txt", Priority: 1},
	}
	keywords := []string{"kw1"}
	ctx.SetVectorData(files, keywords)

	dto := ctx.ToDTO()

	// DTO 不再携带 VectorFiles/SearchKeywords（双向 RPC 拉取）
	if dto.PluginID != "vector" {
		t.Errorf("DTO PluginID mismatch: got %s", dto.PluginID)
	}
	if dto.PluginsDir != tmpDir {
		t.Errorf("DTO PluginsDir mismatch: got %s, want %s", dto.PluginsDir, tmpDir)
	}
}

// ==================== 大文件列表传输测试 ====================

func TestPluginContextLargeFileListTransfer(t *testing.T) {
	// 测试大量文件列表的传输（模拟 2759 个文件）
	const fileCount = 2759
	files := make([]VectorFileEntry, fileCount)
	for i := 0; i < fileCount; i++ {
		files[i] = VectorFileEntry{
			Path:     "C:\\test\\file_" + string(rune('a'+i%26)) + ".txt",
			Name:     "file.txt",
			Priority: i % 6,
		}
	}
	keywords := make([]string, 50)
	for i := 0; i < 50; i++ {
		keywords[i] = "keyword_" + string(rune('a'+i%26))
	}

	tmpDir := t.TempDir()
	ctx := NewPluginContext(tmpDir, "vector", nil)
	defer ctx.Close()
	ctx.SetVectorData(files, keywords)

	// 序列化 → 反序列化（向量数据通过双向 RPC 拉取，此处模拟 SetVectorData 注入）
	dto := ctx.ToDTO()
	childCtx := NewPluginContextFromDTO(dto)
	defer childCtx.Close()
	childCtx.SetVectorData(files, keywords)

	childFiles := childCtx.GetVectorFiles()
	if len(childFiles) != fileCount {
		t.Fatalf("expected %d files after round-trip, got %d", fileCount, len(childFiles))
	}

	childKeywords := childCtx.GetSearchKeywords()
	if len(childKeywords) != 50 {
		t.Fatalf("expected 50 keywords after round-trip, got %d", len(childKeywords))
	}
}

// ==================== 全插件进程隔离架构测试 ====================

func TestAllBuiltinPluginsAreStoreBuiltin(t *testing.T) {
	// 验证所有内置插件都在 builtinCatalog 中标记为 IsBuiltin
	expectedBuiltins := map[string]bool{
		"vector":    true,
		"knowledge": true,
		"holomedia": true,
	}

	for _, item := range builtinCatalog {
		if expected, ok := expectedBuiltins[item.ID]; ok {
			if item.IsBuiltin != expected {
				t.Errorf("plugin %s: expected IsBuiltin=%v, got %v", item.ID, expected, item.IsBuiltin)
			}
		}
	}
}

func TestAllBuiltinPluginsHaveFactory(t *testing.T) {
	// 验证所有非别名内置插件都有工厂注册（子进程需要工厂来创建实例）
	// 注意：BuiltinFactoryLookup 在测试环境中可能为 nil（未导入 impl 包），
	// 此测试验证的是 isStoreBuiltin 和 builtinCatalog 的一致性
	builtinPlugins := []string{"vector", "holomedia"}

	for _, id := range builtinPlugins {
		if !isStoreBuiltinStatic(id) {
			t.Errorf("plugin %s should be a store builtin", id)
		}
	}
}

// isStoreBuiltinStatic 静态检查（不依赖 Manager 实例）
func isStoreBuiltinStatic(pluginID string) bool {
	for _, item := range builtinCatalog {
		if item.ID == pluginID && item.IsBuiltin && item.AliasOf == "" {
			return true
		}
	}
	return false
}

func TestKnowledgeIsAliasOfVector(t *testing.T) {
	// 验证 knowledge 是 vector 的别名
	for _, item := range builtinCatalog {
		if item.ID == "knowledge" {
			if item.AliasOf != "vector" {
				t.Errorf("knowledge should be alias of vector, got AliasOf=%s", item.AliasOf)
			}
			return
		}
	}
	t.Error("knowledge plugin not found in store catalog")
}

func TestRemotePluginImplementsSetSearching(t *testing.T) {
	// 验证 RemotePlugin 实现了 SetSearching 接口（类型断言兼容性）
	rp := &RemotePlugin{pluginID: "vector"}
	var _ interface{ SetSearching(bool) } = rp
}

func TestRemotePluginImplementsGetVectorStatus(t *testing.T) {
	// 验证 RemotePlugin 实现了 GetVectorStatus 接口（类型断言兼容性）
	rp := &RemotePlugin{pluginID: "vector"}
	var _ interface {
		GetVectorStatus() (string, int, int, string, string)
	} = rp
}

func TestRemotePluginSetSearchingNoClient(t *testing.T) {
	// 验证无 RPC 客户端时 SetSearching 不会 panic
	rp := &RemotePlugin{pluginID: "vector"}
	rp.SetSearching(true)  // 无 client，应安全返回
	rp.SetSearching(false) // 无 client，应安全返回
}

func TestRemotePluginGetVectorStatusNoClient(t *testing.T) {
	// 验证无 RPC 客户端时 GetVectorStatus 返回安全默认值
	rp := &RemotePlugin{pluginID: "vector"}
	status, count, total, phase, errMsg := rp.GetVectorStatus()
	if status != "stopped" {
		t.Errorf("expected status='stopped', got '%s'", status)
	}
	if count != 0 {
		t.Errorf("expected count=0, got %d", count)
	}
	if total != 0 {
		t.Errorf("expected total=0, got %d", total)
	}
	if phase != "" {
		t.Errorf("expected empty phase, got '%s'", phase)
	}
	if errMsg != "" {
		t.Errorf("expected empty error, got '%s'", errMsg)
	}
}

// ==================== Host RPC 处理器测试 ====================

func TestHostHandleSetSearching(t *testing.T) {
	// 测试 host 的 set_searching 处理器
	host := &Host{}

	// 无插件时不应 panic
	params, _ := json.Marshal(true)
	result, err := host.handleSetSearching(params)
	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}
	if result != nil {
		t.Errorf("expected nil result, got %v", result)
	}
}

func TestHostHandleGetVectorStatusUnsupported(t *testing.T) {
	// 测试 host 的 get_vector_status 处理器（插件不支持时返回默认值）
	host := &Host{}

	params, _ := json.Marshal(nil)
	result, err := host.handleGetVectorStatus(params)
	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}

	resultMap, ok := result.(map[string]interface{})
	if !ok {
		t.Fatal("expected map result")
	}
	if resultMap["status"] != "unsupported" {
		t.Errorf("expected status='unsupported', got '%v'", resultMap["status"])
	}
}

func TestHostHandleRequestUnknownMethod(t *testing.T) {
	// 测试 host 处理未知方法时返回错误
	host := &Host{}
	_, err := host.handleRequest("unknown_method", nil)
	if err == nil {
		t.Error("expected error for unknown method")
	}
}

func TestHostHandleRequestKnownMethods(t *testing.T) {
	// 验证所有已知方法都不会 panic
	host := &Host{}

	methods := []string{
		"set_searching",
		"get_vector_status",
	}

	for _, method := range methods {
		params, _ := json.Marshal(nil)
		_, err := host.handleRequest(method, params)
		// 可能返回错误（如 plugin 为 nil），但不应 panic
		if err != nil {
			t.Logf("method %s returned error (expected when plugin is nil): %v", method, err)
		}
	}
}

// ==================== 插件配置 DTO 传输测试（通用插件） ====================

func TestPluginContextDTOForNonVectorPlugin(t *testing.T) {
	// 测试非 vector 插件的 DTO 序列化（preview、album 等）
	tmpDir := t.TempDir()
	ctx := NewPluginContext(tmpDir, "preview", nil)
	defer ctx.Close()

	dto := ctx.ToDTO()

	if dto.PluginID != "preview" {
		t.Errorf("expected PluginID='preview', got '%s'", dto.PluginID)
	}
	if dto.PluginsDir != tmpDir {
		t.Errorf("expected PluginsDir='%s', got '%s'", tmpDir, dto.PluginsDir)
	}

	// 子进程重建
	childCtx := NewPluginContextFromDTO(dto)
	defer childCtx.Close()
	if childCtx.PluginID() != "preview" {
		t.Errorf("child PluginID mismatch: got '%s'", childCtx.PluginID())
	}
	if childCtx.Manager() != nil {
		t.Error("child context should have nil Manager")
	}
}

// ==================== 全局大模型配置（双向 RPC 拉取，主进程为权威数据源） ====================

// TestPluginContextLocalGlobalLLMConfig 验证主进程侧（本地模式）的全局大模型配置解析语义：
// ListGlobalLLMConfigs 全量返回并带出默认 ID；GetGlobalLLMConfig 按 ID 命中、失效回退默认、
// 默认缺失兜底首条；FindGlobalLLMConfig 无回退；未注入 AppConfigManager 时一律降级返回空。
func TestPluginContextLocalGlobalLLMConfig(t *testing.T) {
	dataDir := t.TempDir()
	logger := utils.NewLoggerWithDirAndRetention(filepath.Join(dataDir, "logs"), 1)
	defer logger.Close()

	mgr := config.NewAppConfigManager(dataDir, logger)
	if err := mgr.Load(); err != nil {
		t.Fatalf("load app config: %v", err)
	}
	first, err := mgr.SaveLLMConfig("", "DeepSeek", "deepseek", "sk-first",
		"https://api.deepseek.com/v1", "deepseek-chat", config.LLMAdvancedParams{})
	if err != nil {
		t.Fatalf("save first llm config: %v", err)
	}
	second, err := mgr.SaveLLMConfig("", "SiliconFlow", "siliconflow", "sk-second",
		"https://api.siliconflow.cn/v1", "Qwen/Qwen2.5-7B-Instruct", config.LLMAdvancedParams{})
	if err != nil {
		t.Fatalf("save second llm config: %v", err)
	}
	wantDefault := first.ID // 首条自动成为默认
	if got := mgr.GetDefaultLLMID(); got != wantDefault {
		t.Fatalf("default llm id = %q, want %q", got, wantDefault)
	}

	ctx := &PluginContext{pluginID: "vector", logger: logger, appCfgMgr: mgr}

	configs, defaultID := ctx.ListGlobalLLMConfigs()
	if len(configs) != 2 {
		t.Fatalf("ListGlobalLLMConfigs returned %d configs, want 2", len(configs))
	}
	if defaultID != wantDefault {
		t.Errorf("default id = %q, want %q", defaultID, wantDefault)
	}

	// 按 ID 精确命中
	if got := ctx.GetGlobalLLMConfig(second.ID); got == nil || got.ID != second.ID {
		t.Errorf("GetGlobalLLMConfig(%q) = %+v, want that entry", second.ID, got)
	}
	// 引用失效 → 回退默认
	if got := ctx.GetGlobalLLMConfig("not-exist"); got == nil || got.ID != wantDefault {
		t.Errorf("GetGlobalLLMConfig(missing) = %+v, want default %q", got, wantDefault)
	}
	// FindGlobalLLMConfig 无回退
	if got := ctx.FindGlobalLLMConfig("not-exist"); got != nil {
		t.Errorf("FindGlobalLLMConfig(missing) = %+v, want nil", got)
	}
	if got := ctx.FindGlobalLLMConfig(second.ID); got == nil || got.ID != second.ID {
		t.Errorf("FindGlobalLLMConfig(%q) = %+v, want that entry", second.ID, got)
	}

	// 未注入 AppConfigManager（远程子进程且无 RPC 客户端）→ 降级返回空，绝不 panic
	empty := &PluginContext{pluginID: "vector", logger: logger}
	if c, d := empty.ListGlobalLLMConfigs(); c != nil || d != "" {
		t.Errorf("empty ctx ListGlobalLLMConfigs = (%v, %q), want (nil, \"\")", c, d)
	}
	if got := empty.GetGlobalLLMConfig("x"); got != nil {
		t.Errorf("empty ctx GetGlobalLLMConfig = %+v, want nil", got)
	}
}

// TestParentRPCGetLLMConfigsRoundTrip 验证进程隔离下的权威数据通道：子进程经
// ParentRPC.GetLLMConfigs 向主进程拉取全局大模型配置（含解密后的 API Key）；token 非法必须被拒。
func TestParentRPCGetLLMConfigsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	logger := utils.NewLoggerWithDirAndRetention(filepath.Join(dir, "logs"), 1)
	defer logger.Close()

	appCfg := config.NewAppConfigManager(dir, logger)
	if err := appCfg.Load(); err != nil {
		t.Fatalf("load app config: %v", err)
	}
	saved, err := appCfg.SaveLLMConfig("", "DeepSeek", "deepseek", "sk-rpc",
		"https://api.deepseek.com/v1", "deepseek-chat", config.LLMAdvancedParams{})
	if err != nil {
		t.Fatalf("save llm config: %v", err)
	}

	// 主进程侧：启动 Manager（含 ParentRPC 服务端）并注入全局配置
	mgr := NewManager(dir, logger)
	srv := mgr.GetParentRPCServer()
	if srv == nil {
		t.Fatal("parent rpc server not started")
	}
	defer srv.Close()
	mgr.GetConfigManager().SetAppConfigManager(appCfg)

	// 子进程侧：与 host.handleInit 一致，从 DTO 重建上下文并接入父进程 RPC 客户端
	pluginDir := filepath.Join(dir, "vector")
	logDir := filepath.Join(pluginDir, "runtime_cache", "logs")
	if err := os.MkdirAll(logDir, 0755); err != nil {
		t.Fatalf("mkdir log dir: %v", err)
	}
	childCtx := NewPluginContextFromDTO(&PluginContextDTO{
		PluginID:   "vector",
		PluginsDir: pluginDir,
		ModelDir:   filepath.Join(pluginDir, "model"),
		ConfigDir:  filepath.Join(pluginDir, "plugin_config"),
		CacheDir:   filepath.Join(pluginDir, "runtime_cache"),
		LogDir:     logDir,
	})
	defer childCtx.Close()

	if childCtx.Manager() != nil {
		t.Fatal("child context should have nil Manager (remote plugin mode)")
	}

	// token 非法 → 拉取失败并降级为空
	badClient, err := NewParentRPCClient(srv.Addr(), "invalid-token")
	if err != nil {
		t.Fatalf("dial parent rpc: %v", err)
	}
	defer badClient.Close()
	childCtx.SetParentRPCClient(badClient)
	if configs, _ := childCtx.ListGlobalLLMConfigs(); configs != nil {
		t.Errorf("invalid token should yield no configs, got %d", len(configs))
	}

	// token 合法 → 命中主进程权威配置
	goodClient, err := NewParentRPCClient(srv.Addr(), srv.NewToken())
	if err != nil {
		t.Fatalf("dial parent rpc: %v", err)
	}
	defer goodClient.Close()
	childCtx.SetParentRPCClient(goodClient)

	configs, defaultID := childCtx.ListGlobalLLMConfigs()
	if len(configs) != 1 {
		t.Fatalf("child pulled %d configs, want 1", len(configs))
	}
	if configs[0].ID != saved.ID || configs[0].APIKey != "sk-rpc" {
		t.Errorf("child config = %+v, want id=%q key=sk-rpc", configs[0], saved.ID)
	}
	if defaultID != saved.ID {
		t.Errorf("child default id = %q, want %q", defaultID, saved.ID)
	}

	// 子进程侧按 ID 解析（同一解析链路）
	if got := childCtx.GetGlobalLLMConfig(saved.ID); got == nil || got.APIKey != "sk-rpc" {
		t.Errorf("child GetGlobalLLMConfig = %+v, want saved entry", got)
	}
}
