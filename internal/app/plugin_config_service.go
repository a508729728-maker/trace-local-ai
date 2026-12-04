package app

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
)

// PluginConfigService 插件通用配置域服务（P3-2：按域拆分）
// 承载：{pluginID}.config_schema / get_config / set_config 三个 hook 的读写封装
type PluginConfigService struct {
	pluginBase
}

// NewPluginConfigService 创建插件配置域服务（P3-7 C3：构造注入插件管理器端口）
func NewPluginConfigService(pm plugin.PluginManagerPort) *PluginConfigService {
	return &PluginConfigService{pluginBase: pluginBase{pm: pm}}
}

// ==================== 通用配置契约（第三方插件自定义配置界面） ====================
// 插件注册 {pluginID}.get_config / {pluginID}.set_config 两个 hook，
// 主程序前端依据返回的数据渲染通用配置表单（纯数据、无代码执行）。

// GetPluginConfigValues 获取插件当前配置值（{pluginID}.get_config）
// 插件未实现该 hook 时返回空 map 与 nil。
func (s *PluginConfigService) GetPluginConfigValues(pluginID string) (map[string]interface{}, error) {
	pm, err := s.getPluginManager()
	if err != nil {
		return nil, err
	}
	resp := pm.TriggerHook(pluginID+".get_config", []byte("{}"))
	data, _, err := parseConfigHookResult(resp)
	return data, err
}

// SetPluginConfigValues 保存插件配置值（{pluginID}.set_config），返回保存后的配置
func (s *PluginConfigService) SetPluginConfigValues(pluginID string, values map[string]interface{}) (map[string]interface{}, error) {
	pm, err := s.getPluginManager()
	if err != nil {
		return nil, err
	}
	payload, _ := json.Marshal(values)
	resp := pm.TriggerHook(pluginID+".set_config", payload)
	data, _, err := parseConfigHookResult(resp)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// parseConfigHookResult 解析通用配置 hook 的 JSON 响应
// 插件未实现 hook（hook not found）或插件不可用（circuit broken / component unavailable）时
// 返回 (nil, false, nil)，调用方据此降级为"无配置项"；其他真实错误返回 error。
func parseConfigHookResult(resp []byte) (data map[string]interface{}, ok bool, err error) {
	var raw struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(resp, &raw) == nil && raw.Error != "" {
		if strings.HasPrefix(raw.Error, "hook not found") ||
			raw.Error == "circuit broken" ||
			raw.Error == "component unavailable" ||
			strings.Contains(raw.Error, "not registered") {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("plugin config hook error: %s", raw.Error)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(resp, &m); err != nil {
		// 响应非 JSON（异常/空）→ 视为无配置，不阻塞前端
		return nil, false, nil
	}
	return m, true, nil
}
