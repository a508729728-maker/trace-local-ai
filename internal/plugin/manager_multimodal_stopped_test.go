package plugin

// 停止态多模态配置接管单测（见 manager_multimodal_stopped.go）。
// 覆盖六场景：
// ① 停止态+合法参数 → code=0、config map 含 multimodal_mode=eg2、plugin.json 落盘、registry 同步
// ② 停止态+非法 mode/precision/dim/modality → 错误响应带正确 code、配置不变
// ③ 运行态 → 不接管（hook 未注册返回 hook not found，证明穿透到插件管道）
// ④ 掩码密钥（含 ****）不覆盖已存密钥，其余键照常更新
// ⑤ StateError → 维持熔断拦截（component unavailable），不被接管绕过
// ⑥ loaded+进程存活（导入后未启动）→ 不接管放行插件（配置脑裂修复回归断言）

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	apperrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// registerStoppedRemotePlugin 注册一个 state=loaded 的远程插件（模拟"已加载未运行"停止态）
func registerStoppedRemotePlugin(t *testing.T, mgr *Manager, pluginID string) *RemotePlugin {
	t.Helper()
	info := &PluginInfo{ID: pluginID, Name: "test-" + pluginID, Version: "1.0.0"}
	rp := NewRemotePlugin(info, filepath.Join(t.TempDir(), pluginID), utils.NewLogger())
	if err := mgr.registry.Register(rp, info); err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	mgr.registry.SetState(pluginID, StateLoaded)
	return rp
}

// ---------- 场景①：停止态 + 合法参数 → 配置写入并持久化 ----------

func TestTakeoverMultimodal_StoppedValidParams(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerStoppedRemotePlugin(t, mgr, "vec-stop-ok")

	params := `{"multimodal_mode":"eg2","eg2_precision":"int8","eg2_modalities":["text","vision"],"eg2_dim":512}`
	result := mgr.TriggerHook("vec-stop-ok.set_multimodal_mode", []byte(params))

	var resp struct {
		Code           int    `json:"code"`
		Status         string `json:"status"`
		MultimodalMode string `json:"multimodal_mode"`
	}
	if err := json.Unmarshal(result, &resp); err != nil {
		t.Fatalf("result should be valid JSON, got: %s", string(result))
	}
	if resp.Code != apperrors.CodeSuccess || resp.Status != "ok" || resp.MultimodalMode != "eg2" {
		t.Fatalf("unexpected response: %s", string(result))
	}

	// config map 内存态
	cfg, ok := mgr.configManager.GetConfig("vec-stop-ok")
	if !ok {
		t.Fatal("config should be registered in configManager after takeover")
	}
	if cfg.Config["multimodal_mode"] != "eg2" || cfg.Config["eg2_precision"] != "int8" || cfg.Config["eg2_dim"] != 512 {
		t.Errorf("config map mismatch: %v", cfg.Config)
	}
	if mods, ok := cfg.Config["eg2_modalities"].([]string); !ok || len(mods) != 2 {
		t.Errorf("eg2_modalities mismatch: %v", cfg.Config["eg2_modalities"])
	}

	// plugin.json 落盘（原子写持久化）
	raw, err := os.ReadFile(filepath.Join(mgr.configManager.pluginsDir, "vec-stop-ok", "plugin.json"))
	if err != nil {
		t.Fatalf("plugin.json should be persisted: %v", err)
	}
	var disk PluginConfigFile
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatalf("plugin.json invalid: %v", err)
	}
	if disk.Config["multimodal_mode"] != "eg2" {
		t.Errorf("plugin.json multimodal_mode = %v, want eg2", disk.Config["multimodal_mode"])
	}
	if dim, ok := disk.Config["eg2_dim"].(float64); !ok || int(dim) != 512 {
		t.Errorf("plugin.json eg2_dim = %v, want 512", disk.Config["eg2_dim"])
	}

	// registry 配置同步（插件下次 Start 读到同一份）
	entry, ok := mgr.registry.Get("vec-stop-ok")
	if !ok || entry.Config["multimodal_mode"] != "eg2" {
		t.Errorf("registry config not synced: %+v", entry)
	}
}

// ---------- 场景②：停止态 + 非法参数 → 正确错误码、配置不变 ----------

func TestTakeoverMultimodal_StoppedInvalidParams(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerStoppedRemotePlugin(t, mgr, "vec-stop-bad")

	// 先写入一份合法配置作为基线
	base := `{"multimodal_mode":"off","eg2_precision":"int8"}`
	_ = mgr.TriggerHook("vec-stop-bad.set_multimodal_mode", []byte(base))

	cases := []struct {
		name   string
		params string
		want   int
	}{
		{"invalid mode", `{"multimodal_mode":"bge-m3"}`, apperrors.ErrModeSwitchFail},
		{"invalid precision", `{"eg2_precision":"fp16"}`, apperrors.ErrBizParamInvalid},
		{"invalid dim", `{"eg2_dim":1024}`, apperrors.ErrBizParamInvalid},
		{"invalid modality", `{"eg2_modalities":["audio"]}`, apperrors.ErrBizParamInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := mgr.TriggerHook("vec-stop-bad.set_multimodal_mode", []byte(tc.params))
			var resp map[string]interface{}
			if err := json.Unmarshal(result, &resp); err != nil {
				t.Fatalf("invalid JSON: %s", string(result))
			}
			code, ok := resp["code"].(float64)
			if !ok || int(code) != tc.want {
				t.Errorf("code = %v, want %d", resp["code"], tc.want)
			}
		})
	}

	// 配置保持基线值，非法请求未引入新键
	cfg, _ := mgr.configManager.GetConfig("vec-stop-bad")
	if cfg.Config["multimodal_mode"] != "off" || cfg.Config["eg2_precision"] != "int8" {
		t.Errorf("config should remain baseline, got: %v", cfg.Config)
	}
	if _, exists := cfg.Config["eg2_dim"]; exists {
		t.Error("invalid dim must not be written to config")
	}
}

// ---------- 场景③：运行态 → 不接管，穿透到插件管道 ----------

func TestTakeoverMultimodal_RunningStateNotTaken(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	// 运行态 mock 插件（非 RemotePlugin）：不接管 → 穿透到插件管道
	// （管道返回自身错误：hook 未注册时为 hook not found / 事件不在白名单，
	//   无论哪种都证明请求到达了 hookManager 而非被主程序接管）
	_ = registerTestPlugin(t, mgr, "vec-run-mock")
	mgr.updateHeartbeat("vec-run-mock")
	result := mgr.TriggerHook("vec-run-mock.set_multimodal_mode", []byte(`{"multimodal_mode":"eg2"}`))
	assertNotTakenOver(t, mgr, "vec-run-mock", result)

	// 运行态 RemotePlugin：同样不接管（走插件自身守卫 10115/10114/recreate）
	info := &PluginInfo{ID: "vec-run-remote", Name: "t", Version: "1"}
	rp := NewRemotePlugin(info, filepath.Join(t.TempDir(), "vec-run-remote"), utils.NewLogger())
	if err := mgr.registry.Register(rp, info); err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	mgr.registry.SetState("vec-run-remote", StateRunning)
	result = mgr.TriggerHook("vec-run-remote.set_multimodal_mode", []byte(`{"multimodal_mode":"eg2"}`))
	assertNotTakenOver(t, mgr, "vec-run-remote", result)
}

// ---------- 场景⑥：loaded + 进程存活（导入后未启动）→ 不接管，放行插件（脑裂修复回归） ----------

func TestTakeoverMultimodal_LoadedAlivePassThrough(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	info := &PluginInfo{ID: "vec-loaded-alive", Name: "t", Version: "1"}
	rp := NewRemotePlugin(info, filepath.Join(t.TempDir(), "vec-loaded-alive"), utils.NewLogger())

	// 注入真实存活子进程（模拟 LocalImport 导入后：进程在跑、hooks 已注册、未 Start）
	cmd := exec.Command("cmd", "/c", "ping -n 30 127.0.0.1 >nul")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start dummy process: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
	}()
	rp.mu.Lock()
	rp.cmd = cmd
	rp.mu.Unlock()

	if err := mgr.registry.Register(rp, info); err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	mgr.registry.SetState("vec-loaded-alive", StateLoaded)

	// 前置确认：进程判定为存活（判定失败则测试前提坍塌，直接失败避免假阳性）
	if !rp.IsProcessAlive() {
		t.Fatal("precondition failed: dummy process should be alive")
	}

	result := mgr.TriggerHook("vec-loaded-alive.set_multimodal_mode", []byte(`{"multimodal_mode":"eg2"}`))

	// 放行到插件管道：hooks 未注册 → 返回 hook not found 类错误（非接管成功契约）
	var resp map[string]interface{}
	if err := json.Unmarshal(result, &resp); err != nil {
		t.Fatalf("invalid JSON: %s", string(result))
	}
	if resp["status"] == "ok" {
		t.Errorf("alive process must pass through (no takeover ok response): %s", string(result))
	}
	// 主程序不得代写配置（放行后由插件 handler 内存+磁盘双写——无真实插件端，配置应保持未写）
	if cfg, ok := mgr.configManager.GetConfig("vec-loaded-alive"); ok {
		if _, exists := cfg.Config["multimodal_mode"]; exists {
			t.Error("host must not write config when process alive (split-brain guard)")
		}
	}
}

// assertNotTakenOver 断言响应非接管成功契约（无 code=0/status=ok），且主程序未写配置
func assertNotTakenOver(t *testing.T, mgr *Manager, pluginID string, result []byte) {
	t.Helper()
	var resp map[string]interface{}
	if err := json.Unmarshal(result, &resp); err != nil {
		t.Fatalf("invalid JSON: %s", string(result))
	}
	if resp["status"] == "ok" {
		t.Errorf("running-state request must not be taken over (got ok response): %s", string(result))
	}
	if resp["error"] == nil {
		t.Errorf("request should pass through to hook pipeline and fail there, got: %s", string(result))
	}
	if cfg, ok := mgr.configManager.GetConfig(pluginID); ok {
		if _, exists := cfg.Config["multimodal_mode"]; exists {
			t.Error("running-state request must not write config via host takeover")
		}
	}
}

// ---------- 场景④：掩码密钥不覆盖，其余键照常更新 ----------

func TestTakeoverMultimodal_MaskedKeyNotOverwritten(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerStoppedRemotePlugin(t, mgr, "vec-mask")

	// 第一次：写入真实密钥（应加密落盘，绝不存明文）
	first := `{"multimodal_mode":"eg2","eg2_api_key":"sk-live-secret-123","eg2_api_url":"https://api.example.com"}`
	_ = mgr.TriggerHook("vec-mask.set_multimodal_mode", []byte(first))
	cfg, _ := mgr.configManager.GetConfig("vec-mask")
	stored, _ := cfg.Config["eg2_api_key"].(string)
	if stored == "" || stored == "sk-live-secret-123" || !utils.IsEncrypted(stored) {
		t.Fatalf("api key should be stored encrypted, got: %q", stored)
	}

	// 第二次：前端回传掩码密钥 → 密钥保持不变，precision 照常更新
	masked := `{"multimodal_mode":"eg2","eg2_api_key":"sk-****123","eg2_precision":"fp32"}`
	_ = mgr.TriggerHook("vec-mask.set_multimodal_mode", []byte(masked))
	cfg, _ = mgr.configManager.GetConfig("vec-mask")
	if cfg.Config["eg2_api_key"] != stored {
		t.Errorf("masked key must not overwrite stored key")
	}
	if cfg.Config["eg2_precision"] != "fp32" {
		t.Errorf("other keys should still update, eg2_precision = %v", cfg.Config["eg2_precision"])
	}
}

// ---------- 场景⑤：StateError 维持熔断拦截（回归断言） ----------

func TestTakeoverMultimodal_StateErrorStillGuarded(t *testing.T) {
	mgr, cleanup := newTestManager(t)
	defer cleanup()

	_ = registerStoppedRemotePlugin(t, mgr, "vec-err")
	mgr.registry.SetState("vec-err", StateError)

	result := mgr.TriggerHook("vec-err.set_multimodal_mode", []byte(`{"multimodal_mode":"eg2"}`))
	var resp map[string]interface{}
	if err := json.Unmarshal(result, &resp); err != nil {
		t.Fatalf("invalid JSON: %s", string(result))
	}
	if resp["error"] != "component unavailable" {
		t.Errorf("state=error must remain circuit-guarded, got: %v", resp)
	}
	// 错误态下不得写配置
	if cfg, ok := mgr.configManager.GetConfig("vec-err"); ok {
		if _, exists := cfg.Config["multimodal_mode"]; exists {
			t.Error("no config should be written while plugin state=error")
		}
	}
}
