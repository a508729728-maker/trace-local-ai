// Package health 插件健康系统抽象层
// 提供插件健康检测、看门狗、熔断器、健康状态机等通用能力。
package health

import (
	"time"
)

// State 插件健康状态
type State int

const (
	StateUnknown  State = iota // 未知状态（未探测）
	StateHealthy               // 健康（正常响应）
	StateBusy                  // 忙碌（正在索引等长任务中）
	StateDegraded              // 降级（部分功能不可用）
	StateError                 // 错误（连续检测失败）
	StateBroken                // 熔断（连续重启失败，进入冷却期）
)

// String 返回状态的文字描述
func (s State) String() string {
	switch s {
	case StateUnknown:
		return "unknown"
	case StateHealthy:
		return "healthy"
	case StateBusy:
		return "busy"
	case StateDegraded:
		return "degraded"
	case StateError:
		return "error"
	case StateBroken:
		return "broken"
	default:
		return "unknown"
	}
}

// HealthResult 单次健康检测结果
type HealthResult struct {
	Healthy bool      // 是否健康
	Busy    bool      // 是否忙碌（健康但暂不可用）
	Reason  string    // 状态原因
	State   State     // 当前健康状态
	At      time.Time // 检测时间
}

// Checker 健康检测器接口
// 插件实现此接口，使看门狗可以主动探测其健康状态
type Checker interface {
	// CheckHealth 执行一次健康检测
	CheckHealth() HealthResult
}

// WatchdogConfig 看门狗配置
type WatchdogConfig struct {
	Interval           time.Duration // 健康检查间隔
	MaxFailures        int           // 触发重启的连续失败次数
	MaxRestarts        int           // 最大重启次数，超过则熔断
	CooldownDuration   time.Duration // 熔断冷却时间
	RestartDelay       time.Duration // 停止与重启之间的等待时间
	CallFailureLimit   int           // 调用侧连续失败触发熔断的阈值
}

// DefaultWatchdogConfig 返回默认看门狗配置
func DefaultWatchdogConfig() WatchdogConfig {
	return WatchdogConfig{
		Interval:           60 * time.Second,
		MaxFailures:        3,
		MaxRestarts:        2,
		CooldownDuration:   5 * time.Minute,
		RestartDelay:       2 * time.Second,
		CallFailureLimit:   3,
	}
}
