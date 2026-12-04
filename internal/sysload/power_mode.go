package sysload

import "strings"

// PowerMode 是用户可选的全局资源调度模式：决定后台任务的 CPU 目标水位。
// 该模式属于主程序（全局），同时约束主程序自身任务与所有插件的后台任务。
type PowerMode string

const (
	// PowerModeEco 节能：尽量不影响使用，空闲较久才加速。
	PowerModeEco PowerMode = "eco"
	// PowerModeBalanced 均衡：不影响日常使用，闲时自动加速（默认）。
	PowerModeBalanced PowerMode = "balanced"
	// PowerModePerformance 性能：优先加快后台任务，占用更多资源。
	PowerModePerformance PowerMode = "performance"
)

// Watermark 返回该模式的 CPU 目标水位（0~1）。
// 最终水位 = min(模式水位, 档位上限)，见《资源模式与档位联动方案_v1.0》§1.1。
func (m PowerMode) Watermark() float64 {
	switch m {
	case PowerModeEco:
		return 0.40
	case PowerModePerformance:
		return 0.85
	default:
		return 0.70
	}
}

// ParsePowerMode 宽容解析：空值或非法值一律回落均衡，不报错（用于配置读取）。
func ParsePowerMode(raw interface{}) PowerMode {
	var s string
	switch v := raw.(type) {
	case string:
		s = v
	case PowerMode:
		s = string(v)
	default:
		return PowerModeBalanced
	}
	if mode, ok := ParsePowerModeStrict(s); ok {
		return mode
	}
	return PowerModeBalanced
}

// ParsePowerModeStrict 严格解析：仅接受三档合法值（用于接口入参校验）。
func ParsePowerModeStrict(raw string) (PowerMode, bool) {
	switch PowerMode(strings.ToLower(strings.TrimSpace(raw))) {
	case PowerModeEco:
		return PowerModeEco, true
	case PowerModeBalanced:
		return PowerModeBalanced, true
	case PowerModePerformance:
		return PowerModePerformance, true
	default:
		return PowerModeBalanced, false
	}
}
