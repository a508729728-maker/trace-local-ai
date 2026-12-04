package theme

// Theme 主题接口
type Theme interface {
	ID() string
	Name() string
	Version() string
	Description() string
	Author() string
	Preview() string
	Variables() map[string]string
}

// ThemeInfo 主题元信息
type ThemeInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description"`
	Author      string `json:"author"`
	Preview     string `json:"preview"`
}

// ThemeConfig 主题配置文件结构
type ThemeConfig struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Version     string            `json:"version"`
	Description string            `json:"description"`
	Author      string            `json:"author"`
	Preview     string            `json:"preview"`
	// Layout 布局类型：空/classic 为经典布局；start 为全屏起始页布局（如 Nova）
	Layout    string            `json:"layout,omitempty"`
	Variables map[string]string `json:"variables"`
}

// LayoutPreset 布局预设
type LayoutPreset struct {
	Name       string `json:"name"`
	Sidebar    string `json:"sidebar"`
	Content    string `json:"content"`
	Header     string `json:"header"`
	FontFamily string `json:"font_family"`
	FontSize   string `json:"font_size"`
}

// ThemeSwitchRequest 主题切换请求
type ThemeSwitchRequest struct {
	ThemeID string `json:"theme_id"`
}

// ThemeSwitchResponse 主题切换响应
type ThemeSwitchResponse struct {
	ThemeID   string            `json:"theme_id"`
	ThemeName string            `json:"theme_name"`
	Variables map[string]string `json:"variables"`
}