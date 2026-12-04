package plugin

// ——— 三级安全模式（Phase 6） ———
// 控制自定义技能的执行权限。配置存储于 vector 插件配置（vector_config.json 的
// security_mode 字段），主程序与插件两侧均读取并校验（纵深防御）。
const (
	// SecurityModeSafe 安全模式：仅允许执行内置技能，自定义技能一律拒绝
	SecurityModeSafe = "safe"
	// SecurityModeAdvanced 高级模式：允许自定义技能，但执行前须弹窗确认
	SecurityModeAdvanced = "advanced"
	// SecurityModeDeveloper 开发者模式：允许自定义技能且无需确认（仅调试，前端默认隐藏）
	SecurityModeDeveloper = "developer"
)
