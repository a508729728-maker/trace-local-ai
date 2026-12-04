package theme

// 本文件定义 kernel 暴露的主题管理器「消费侧接口 ThemeManagerPort」（P3-7 C3：kernel 依赖注入收敛）。
// 遵循 P3-6「接口与实现同包」先例：接口就近放在具体实现所在包（theme），
// 由 internal/kernel.GetThemeManager() 以接口类型返回，供 internal/app.ThemeService 构造注入消费。
// 方法集 = app 层实际调用方法并集；编译期断言见 internal/kernel/contracts.go。

// ThemeManagerPort 主题管理器消费侧接口
type ThemeManagerPort interface {
	GetCurrentTheme() (*ThemeConfig, error)
	ApplyTheme(themeID string) (*ThemeConfig, error)
	ListThemes() []*ThemeConfig
	GetCurrentVariables() map[string]string
}
