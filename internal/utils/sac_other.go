//go:build !windows

package utils

// 非 Windows 平台桩实现：SAC 是 Windows 11 特性，其余平台一律视为未启用。

// SACState Windows 智能应用控制（Smart App Control）策略状态
type SACState int

const (
	SACOff         SACState = iota // 未启用 / 系统不支持
	SACEnforcement                 // 强制拦截
	SACEvaluation                  // 评估模式
	SACUnknown                     // 读取失败
)

// GetSmartAppControlState 非 Windows 平台恒为 SACOff。
func GetSmartAppControlState() SACState { return SACOff }

// IsSACBlockError 非 Windows 平台恒为 false。
func IsSACBlockError(err error) bool { return false }

// SACBlockHint 非 Windows 平台返回空串。
func SACBlockHint() string { return "" }

// SACWarnedFlagPath 非 Windows 平台返回空串。
func SACWarnedFlagPath(dataDir string) string { return "" }

// SACWarnedBefore 非 Windows 平台恒为 false。
func SACWarnedBefore(dataDir string) bool { return false }

// MarkSACWarned 非 Windows 平台为空操作。
func MarkSACWarned(dataDir string) {}
