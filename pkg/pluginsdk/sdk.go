// Package pluginsdk 是「合橱瑰·寻迹（Trace）」服务型插件开发公开 SDK。
//
// 服务型插件以独立子进程运行，由主程序经标准输入输出（JSON-RPC）拉起并通信：
// 实现 Plugin 接口 → 用 SetBuiltinFactoryLookup 注册工厂 → 调用 RunPluginHost。
//
// 应用型插件（独立 Wails 窗口）请使用子包：
//
//	github.com/a508729728-maker/trace-local-ai/pkg/pluginsdk/app
//
// 本包只做门面（类型别名 + 函数转发），与主程序内部实现共享同一份代码，
// 插件作者无需也无法直接依赖主程序的 internal 包。分层设计可确保服务型插件
// 不会链接 Wails/截图/剪贴板等应用型宿主依赖。
package pluginsdk

import (
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ==================== 核心契约 ====================

// Plugin 插件接口。插件宿主会在子进程中实例化并管理其生命周期。
type Plugin = plugin.Plugin

// PluginContext 插件运行时上下文：目录、配置、日志、全局配置与 hook 转发等能力。
type PluginContext = plugin.PluginContext

// PluginInfo 插件元信息（plugin.json 清单结构）。
type PluginInfo = plugin.PluginInfo

// AppWindowConfig 应用型插件窗口规格。
type AppWindowConfig = plugin.AppWindowConfig

// HookManager 钩子注册表：插件在 RegisterHooks 中通过它注册事件处理器。
type HookManager = plugin.HookManager

// HookFunc 钩子处理器签名。
type HookFunc = plugin.HookFunc

// Hook 钩子定义。
type Hook = plugin.Hook

// RunPluginHost 启动插件宿主：从 stdin 读取 RPC 请求并分发到插件 hook，
// 阻塞直到主程序关闭连接。服务型插件的 main 函数通常只有这一行。
func RunPluginHost() { plugin.RunPluginHost() }

// SetBuiltinFactoryLookup 注册插件工厂查找函数。
// pluginID 命中时返回对应工厂；未命中返回 (nil, nil)，交回宿主继续查找。
func SetBuiltinFactoryLookup(fn func(pluginID string) (func() Plugin, error)) {
	plugin.BuiltinFactoryLookup = fn
}

// IsAllowedHookEvent 判断事件名是否属于系统允许的 hook 事件域。
func IsAllowedHookEvent(event string) bool { return plugin.IsAllowedHookEvent(event) }

// 第三方插件通用配置界面（主程序 PluginSchemaForm 渲染）所需的标准 hook 事件名。
// 第三方插件只需注册 {pluginID} 前缀的这三个事件，即可获得通用配置表单，无需自带前端。
const (
	HookPluginConfigSchema = plugin.HookPluginConfigSchema // {pluginID}.config_schema：返回配置 JSON Schema
	HookPluginGetConfig    = plugin.HookPluginGetConfig    // {pluginID}.get_config：返回当前配置值
	HookPluginSetConfig    = plugin.HookPluginSetConfig    // {pluginID}.set_config：保存配置并返回保存后配置
)

// ProtocolVersion 当前插件 RPC 协议版本。
const ProtocolVersion = plugin.ProtocolVersion

// ==================== 日志与运行时工具 ====================

// Logger 插件日志器（写入插件自己的日志目录，按保留天数滚动）。
type Logger = utils.Logger

// NewLogger 返回进程级共享日志器（无注入场景的兜底获取）。
func NewLogger() *Logger { return utils.NewLogger() }

// NewLoggerWithDir 创建写入指定目录的日志器。
func NewLoggerWithDir(logDir string) *Logger { return utils.NewLoggerWithDir(logDir) }

// NewLoggerWithDirAndRetention 创建指定目录与保留天数的日志器。
func NewLoggerWithDirAndRetention(logDir string, retentionDays int) *Logger {
	return utils.NewLoggerWithDirAndRetention(logDir, retentionDays)
}

// RecommendProcessMemoryLimitMB 按机器可用内存推荐进程堆软上限（MB）。
// 建议在 main 最早期调用 debug.SetMemoryLimit，避免大内存插件触发 GC 抖动。
func RecommendProcessMemoryLimitMB() (limitMB int64, availableMB int64, clamped bool) {
	return utils.RecommendProcessMemoryLimitMB()
}

// GetAppDataRoot 返回应用数据根目录（插件模型/缓存等外置数据的默认位置）。
func GetAppDataRoot() string { return utils.GetAppDataRoot() }
