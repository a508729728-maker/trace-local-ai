package plugin

// 停止态多模态配置接管：修复"停止插件后切 EG2 假保存"缺陷。
//
// 根因链：vector.set_multimodal_mode 是管理类事件（TriggerHookContext 绕过存活 QuickCheck，
// 本意是半坏自愈），插件停止（state=loaded）时 RemotePlugin hook handler 返回
// "plugin not running"（Go error），safeExecuteHook 将其包装为 {"error":...} JSON——
// 无 code 字段，前端 resolveHookError 误判为成功，UI 显示"已保存"但配置一字未写。
//
// 接管语义（v2 收窄）：state=loaded 且进程已死（停止/崩溃后子进程退出）时才由主程序
// 直接写插件配置并持久化 plugin.json；下次 Start 时 Init 读 plugin.json → loadVectorConfig
// 合并（plugin.json 独有键存活）→ 配置生效，EG2 七文件启动校验（validateModelsBeforeStart）
// 继续把关。响应契约与插件 handler（impl/vector hook_multimodal.go handleSetMultimodalMode）
// 完全一致。
//
// 🔑 脑裂修复（v0.9.43）：旧条件仅判 state=loaded，未区分"进程已死"与"进程存活未启动"
// （LocalImport 导入后 loaded 不启动、hooks 已注册，下载点击就是经它成功的）。后者放行给
// 插件 handler 才正确——插件会内存+磁盘双写；主机若代写磁盘则插件内存仍旧值，前端轮询
// get_status 读到旧值 → 开关弹回 → 用户被迫反复点击（2026-11-07 01:30:34-40 连点 4 次实锤）。
//
// 不接管的态：StateRunning 走插件自身守卫（10115 运行中配置锁 / 10114 busy / recreate 热切换）；
// StateError 在 TriggerHookContext 已被熔断拦截；内置插件在 loaded 态 hook 可直接执行（无 RPC
// 不可达问题），同样不接管。
//
// 方案文档：《EG2多模态停止态假保存修复_v1.0.md》

import (
	"encoding/json"
	"fmt"
	"strings"

	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// 与 impl/vector 包常量同值（依赖方向为 vector→plugin，禁止反向 import，字面量镜像）
const (
	multimodalModeOff = "off"
	multimodalModeEG2 = "eg2"
)

// 多模态配置键（与插件 handler 落盘键一致）
const (
	mmCfgKeyMode       = "multimodal_mode"
	mmCfgKeyPrecision  = "eg2_precision"
	mmCfgKeyModalities = "eg2_modalities"
	mmCfgKeyDim        = "eg2_dim"
	mmCfgKeyAPIURL     = "eg2_api_url"
	mmCfgKeyAPIKey     = "eg2_api_key"
)

// takeoverMultimodalRequest 与插件 handler 请求字段严格同构（JSON tag 一致）
type takeoverMultimodalRequest struct {
	MultimodalMode string   `json:"multimodal_mode"`
	EG2Precision   string   `json:"eg2_precision"`
	EG2Modalities  []string `json:"eg2_modalities"`
	EG2Dim         int      `json:"eg2_dim"`
	EG2APIURL      string   `json:"eg2_api_url"`
	EG2APIKey      string   `json:"eg2_api_key"`
}

// takeoverMultimodalResponse 与插件 multimodalModeResponse 契约一致（code/status/multimodal_mode）
type takeoverMultimodalResponse struct {
	Code           int    `json:"code"`
	Status         string `json:"status"`
	MultimodalMode string `json:"multimodal_mode"`
}

// multimodalStopErrorResponse 与插件 rpcErrorResponse 契约一致（code/message/detail）
type multimodalStopErrorResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Detail  string `json:"detail"`
}

// multimodalStopError 生成与插件 errorResponse 同构的错误 JSON
func multimodalStopError(code int, detail string) []byte {
	resp, _ := json.Marshal(multimodalStopErrorResponse{
		Code:    code,
		Message: pkgerrors.ErrorMessage(code),
		Detail:  detail,
	})
	return resp
}

// shouldTakeoverMultimodalStopped 判定是否由主程序接管该 set_multimodal_mode 事件：
// 仅远程插件且 state=loaded 且进程已死（IsProcessAlive=false，用户停止/崩溃后子进程退出）。
// 管理类事件绕过存活检查后，进程死态必然 RPC 失败，必须接管。
// 进程仍存活（导入后未启动 / 正在启动中 / 停止命令尚未杀进程）→ 放行给插件 handler：
// 插件会内存+磁盘双写，两条路径状态一致；主机若代写磁盘会形成配置脑裂
// （磁盘已改、插件内存仍旧值 → 前端轮询弹回开关 → 用户反复点击）。
// 每次决策落 Info 日志（state/进程存活/决策结果），供远程日志诊断开关弹回类问题。
func (m *Manager) shouldTakeoverMultimodalStopped(event string, entry *PluginEntry) bool {
	if entry == nil || !strings.HasSuffix(event, ".set_multimodal_mode") {
		return false
	}
	rp, isRemote := entry.Plugin.(*RemotePlugin)
	if !isRemote {
		return false
	}
	// StateStopped（用户手动停止）与 StateLoaded 一样走停止态接管：
	// 进程必然已死 → 主程序直写配置并持久化；否则 hook 网关静默后 RPC 不可达，
	// 前端「已保存」与实际落盘不一致的假保存问题会在手动停止场景复发。
	if entry.State != StateLoaded && entry.State != StateStopped {
		return false
	}
	alive := rp.IsProcessAlive()
	decision := "HOST-TAKEOVER (process dead, write disk for next Start)"
	if alive {
		decision = "PASS-THROUGH to plugin (process alive, plugin writes memory+disk)"
	}
	m.logger.Infof("[Plugin] %s: set_multimodal_mode takeover decision: state=%s processAlive=%t → %s",
		entry.Info.ID, entry.State, alive, decision)
	// 进程死 → 接管写盘（下次 Start 生效）；进程活 → 放行（插件双写，内存磁盘一致）
	return !alive
}

// takeoverMultimodalStopped 主程序代写多模态配置（停止态）。
// 校验规则、配置键、密钥掩码与插件 handler 完全镜像，保证两条路径行为一致。
func (m *Manager) takeoverMultimodalStopped(pluginID string, params []byte) []byte {
	var req takeoverMultimodalRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return multimodalStopError(pkgerrors.ErrBizParamInvalid, "invalid params: "+err.Error())
	}

	// 参数校验：与 hook_multimodal.go 逐条对齐（mode 非法归 ErrModeSwitchFail，其余归 ErrBizParamInvalid）
	validModes := map[string]bool{multimodalModeOff: true, multimodalModeEG2: true}
	validPrecisions := map[string]bool{"int8": true, "fp32": true}
	validDims := map[int]bool{512: true, 768: true}
	validModalities := map[string]bool{"text": true, "vision": true}

	if req.MultimodalMode != "" && !validModes[req.MultimodalMode] {
		return multimodalStopError(pkgerrors.ErrModeSwitchFail, "invalid multimodal mode: "+req.MultimodalMode)
	}
	if req.EG2Precision != "" && !validPrecisions[req.EG2Precision] {
		return multimodalStopError(pkgerrors.ErrBizParamInvalid, "invalid eg2_precision: "+req.EG2Precision)
	}
	if req.EG2Dim != 0 && !validDims[req.EG2Dim] {
		return multimodalStopError(pkgerrors.ErrBizParamInvalid, fmt.Sprintf("invalid eg2_dim: %d (allowed: 512/768)", req.EG2Dim))
	}
	for _, mod := range req.EG2Modalities {
		if !validModalities[mod] {
			return multimodalStopError(pkgerrors.ErrBizParamInvalid, "invalid eg2 modality: "+mod)
		}
	}

	// 写入已加载配置：GetConfig 拿不到时构造最小配置（LoadPlugin 同范式）
	config, ok := m.configManager.GetConfig(pluginID)
	if !ok {
		config = &PluginConfigFile{ID: pluginID, Config: map[string]interface{}{}}
	}
	if config.Config == nil {
		config.Config = map[string]interface{}{}
	}
	if req.MultimodalMode != "" {
		config.Config[mmCfgKeyMode] = req.MultimodalMode
	}
	if req.EG2Precision != "" {
		config.Config[mmCfgKeyPrecision] = req.EG2Precision
	}
	if len(req.EG2Modalities) > 0 {
		config.Config[mmCfgKeyModalities] = req.EG2Modalities
	}
	if req.EG2Dim != 0 {
		config.Config[mmCfgKeyDim] = req.EG2Dim
	}
	if req.EG2APIURL != "" {
		config.Config[mmCfgKeyAPIURL] = req.EG2APIURL
	}
	// 与插件 handler 同范式：掩码值（含 ****）不覆盖已存密钥
	if req.EG2APIKey != "" && !strings.Contains(req.EG2APIKey, "****") {
		config.Config[mmCfgKeyAPIKey] = utils.Encrypt(req.EG2APIKey)
	}

	// 持久化 plugin.json（原子写）+ registry 配置同步（LoadPlugin 同范式）
	if err := m.configManager.Save(config); err != nil {
		m.logger.Errorf("[Plugin] %s: stopped-state multimodal config persist failed: %v", pluginID, err)
		return multimodalStopError(pkgerrors.ErrConfigWriteFail, fmt.Sprintf("persist plugin.json: %v", err))
	}
	m.registry.SetConfig(pluginID, config.Config)

	// 响应回显生效后的 multimodal_mode（未传则读现存值，缺省 off——与插件 handler 一致）
	mode := req.MultimodalMode
	if mode == "" {
		if v, ok := config.Config[mmCfgKeyMode].(string); ok {
			mode = v
		} else {
			mode = multimodalModeOff
		}
	}
	m.logger.Infof("[Plugin] %s: multimodal config updated while stopped (host takeover): mode=%s", pluginID, mode)

	resp, _ := json.Marshal(takeoverMultimodalResponse{
		Code:           pkgerrors.CodeSuccess,
		Status:         "ok",
		MultimodalMode: mode,
	})
	return resp
}
