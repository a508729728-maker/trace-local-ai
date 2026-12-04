package plugin

// HookGateway 插件钩子统一访问接口（P3-1：依赖倒置 DIP）。
//
// 背景：此前业务层（service/execution/kernel/app）通过 GetHookManager() 直连
// *HookManager 做只读探测（HasHooks/ListHooks），Manager 的熔断/冷却/存活检测
// 收口（TriggerHook）被旁路感知不强、且具体类型泄漏到业务层。
//
// 收口原则：
//   - 触发动作一律走 Manager.TriggerHook（含熔断冷却拦截、路由策略、快速存活检测）；
//   - 只读探测（HasHooks/ListHooks/GetPluginIDForEvent）由 Manager 薄转发（内部 nil 安全），
//     业务层不再接触 *HookManager；
//   - *Manager 隐式实现本接口，需要 mock 的业务层测试可面向本接口注入。
type HookGateway interface {
	// TriggerHook 触发钩子（统一 RPC 入口：前置快速检测 + 路由策略表 + 熔断检查）
	TriggerHook(event string, params []byte) []byte
	// HasHooks 检查指定事件是否已注册钩子
	HasHooks(event string) bool
	// ListHooks 列出所有已注册钩子
	ListHooks() map[string][]*Hook
	// GetPluginIDForEvent 返回注册了指定事件的第一个插件 ID
	GetPluginIDForEvent(event string) string
}
