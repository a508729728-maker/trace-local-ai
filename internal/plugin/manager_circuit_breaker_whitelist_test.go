package plugin

// manager_circuit_breaker_whitelist_test.go —— isManagementEvent 管理事件白名单测试。
//
// 背景：管理类事件必须绕过 QuickCheck 存活检测，否则「停止态插件改配置 / 下载模型」
// 会被心跳保护误杀（EG2 模型启动前下载死锁即源于白名单遗漏）。
// 本测试冻结白名单行为：
//   1. 本轮补全的 9 个配置管理事件必须命中；
//   2. 既有管理事件（后缀匹配 + 精确匹配两条路径）抽样必须命中；
//   3. 业务事件（搜索/聊天/嵌入等重量级操作）必须不受影响——心跳保护仍然生效。

import "testing"

func TestIsManagementEvent_Whitelist(t *testing.T) {
	// 本轮补全的 9 个配置管理事件（停止态可改配置 / 下载导入 EG2 模型的关键）
	newlyAdded := []string{
		"vector.index_params_set",
		"vector.index_scope_get",
		"vector.index_scope_set",
		"vector.hot_cold_get",
		"vector.hot_cold_set",
		"vector.set_power_mode",
		"vector.set_multimodal_mode",
		"vector.download_eg2_model",
		"vector.import_eg2_model",
	}
	for _, ev := range newlyAdded {
		t.Run("本轮补全/"+ev, func(t *testing.T) {
			if !isManagementEvent(ev) {
				t.Errorf("isManagementEvent(%q) = false, want true（停止态管理操作会被心跳保护误杀）", ev)
			}
		})
	}

	// 既有管理事件抽样：后缀匹配与精确匹配两条路径均需覆盖
	existing := []string{
		"vector.set_mode",       // 后缀匹配
		"vector.get_status",     // 后缀匹配
		"vector.download_model", // 后缀匹配
		"rerank.configure",      // 精确匹配
		"rag.create_kb",         // 精确匹配
	}
	for _, ev := range existing {
		t.Run("既有管理/"+ev, func(t *testing.T) {
			if !isManagementEvent(ev) {
				t.Errorf("isManagementEvent(%q) = false, want true（既有白名单行为被破坏）", ev)
			}
		})
	}

	// 业务事件：必须继续受心跳保护（不在白名单）
	business := []string{
		"vector.generate_embedding",
		"vector.search",
		"vector.chat",
		"rag.query",
		"",
	}
	for _, ev := range business {
		t.Run("业务事件/"+ev, func(t *testing.T) {
			if isManagementEvent(ev) {
				t.Errorf("isManagementEvent(%q) = true, want false（业务事件不应绕过存活检测）", ev)
			}
		})
	}
}
