package theme

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// Manager 主题管理器
type Manager struct {
	themesDir   string
	currentID   string
	themes      map[string]*ThemeConfig
	mu          sync.RWMutex
	logger      *utils.Logger
}

// NewManager 创建主题管理器实例
func NewManager(themesDir string, logger *utils.Logger) *Manager {
	return &Manager{
		themesDir: themesDir,
		currentID: "baidu",
		themes:    make(map[string]*ThemeConfig),
		logger:    logger,
	}
}

// LoadThemes 加载所有主题
func (m *Manager) LoadThemes() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := os.MkdirAll(m.themesDir, 0755); err != nil {
		return fmt.Errorf("create themes directory: %w", err)
	}

	entries, err := os.ReadDir(m.themesDir)
	if err != nil {
		return fmt.Errorf("read themes directory: %w", err)
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		configPath := filepath.Join(m.themesDir, entry.Name(), "theme.json")
		config, err := m.loadThemeFile(configPath)
		if err != nil {
			m.logger.Warnf("[Theme] Failed to load theme %s: %v", entry.Name(), err)
			continue
		}

		m.themes[config.ID] = config
	}

	if len(m.themes) == 0 {
		m.createDefaultThemes()
	} else {
		m.ensureBuiltinThemes()
	}

	persisted := m.loadPersistedTheme()
	if persisted != "" {
		if _, ok := m.themes[persisted]; ok {
			m.currentID = persisted
		}
	}

	m.logger.Infof("[Theme] Loaded %d themes, current: %s", len(m.themes), m.currentID)
	return nil
}

// GetCurrentTheme 获取当前主题
func (m *Manager) GetCurrentTheme() (*ThemeConfig, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	config, ok := m.themes[m.currentID]
	if !ok {
		return nil, fmt.Errorf("current theme not found: %s", m.currentID)
	}
	return config, nil
}

// ApplyTheme 应用指定主题
func (m *Manager) ApplyTheme(themeID string) (*ThemeConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	config, ok := m.themes[themeID]
	if !ok {
		return nil, fmt.Errorf("theme not found: %s", themeID)
	}

	m.currentID = themeID
	m.persistTheme()
	m.logger.Infof("[Theme] Theme applied: %s (%s)", config.Name, themeID)
	return config, nil
}

// ListThemes 列出所有主题
func (m *Manager) ListThemes() []*ThemeConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()

	configs := make([]*ThemeConfig, 0, len(m.themes))
	for _, config := range m.themes {
		configs = append(configs, config)
	}
	return configs
}

// GetCurrentVariables 获取当前主题的CSS变量
func (m *Manager) GetCurrentVariables() map[string]string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if config, ok := m.themes[m.currentID]; ok {
		return config.Variables
	}
	return nil
}

// loadThemeFile 从文件加载主题配置
func (m *Manager) loadThemeFile(path string) (*ThemeConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read theme file: %w", err)
	}

	var config ThemeConfig
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("unmarshal theme: %w", err)
	}

	return &config, nil
}

// saveThemeFile 将主题配置持久化到 themes 目录下的 theme.json
// 供内置主题名称迁移等场景回写磁盘（升级后同步旧版遗留的 theme.json）
func (m *Manager) saveThemeFile(config *ThemeConfig) error {
	themeDir := filepath.Join(m.themesDir, config.ID)
	if err := os.MkdirAll(themeDir, 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(themeDir, "theme.json"), data, 0644)
}

// createDefaultThemes 创建全部内置默认主题（首次运行）
func (m *Manager) createDefaultThemes() {
	m.createBaiduTheme()
	m.createNovaTheme()
	m.logger.Info("[Theme] Created default themes (baidu + nova)")
}

// ensureBuiltinThemes 确保内置主题存在（升级场景：磁盘已有旧主题目录时补齐缺失主题）
func (m *Manager) ensureBuiltinThemes() {
	created := false
	if _, ok := m.themes["baidu"]; !ok {
		m.createBaiduTheme()
		created = true
	} else {
		// 内置主题名称迁移：百度风格主题更名为「简约2026」（幂等，兼容旧版本遗留的 theme.json）
		if t := m.themes["baidu"]; t != nil && t.Name != "简约2026" {
			t.Name = "简约2026"
			if err := m.saveThemeFile(t); err != nil {
				m.logger.Warnf("[Theme] Failed to persist renamed theme %s: %v", t.ID, err)
			}
		}
	}
	// 暗色主题已下线：清理磁盘遗留目录，避免继续出现在主题列表
	if _, ok := m.themes["baidu-dark"]; ok {
		delete(m.themes, "baidu-dark")
		if err := os.RemoveAll(filepath.Join(m.themesDir, "baidu-dark")); err != nil {
			m.logger.Warnf("[Theme] Failed to remove retired dark theme dir: %v", err)
		}
	}
	if _, ok := m.themes["nova"]; !ok {
		m.createNovaTheme()
		created = true
	}
	// 内置主题语义色 token 回填（幂等，兼容旧版本遗留的 theme.json）：
	// 仅补充缺失键，不覆盖用户已有定制；视图层通过 var(--color-*) 消费
	builtinSemanticTokens := map[string]map[string]string{
		"baidu": {
			"--color-danger":    "#e53e3e",
			"--color-warning":   "#f0ad4e",
			"--color-success":   "#10a37f",
			"--ai-accent-color": "#10a37f",
		},
		"nova": {
			"--color-danger":    "#ff6b6b",
			"--color-warning":   "#f0ad4e",
			"--color-success":   "#35e0c0",
			"--ai-accent-color": "#35e0c0",
		},
	}
	backfilled := false
	for id, tokens := range builtinSemanticTokens {
		t, ok := m.themes[id]
		if !ok || t == nil {
			continue
		}
		if t.Variables == nil {
			t.Variables = map[string]string{}
		}
		changed := false
		for k, v := range tokens {
			if _, exists := t.Variables[k]; !exists {
				t.Variables[k] = v
				changed = true
			}
		}
		if changed {
			backfilled = true
			if err := m.saveThemeFile(t); err != nil {
				m.logger.Warnf("[Theme] Failed to persist semantic tokens for theme %s: %v", id, err)
			}
		}
	}
	if backfilled {
		m.logger.Info("[Theme] Backfilled semantic color tokens for builtin themes")
	}
	if created {
		m.logger.Info("[Theme] Backfilled missing builtin themes")
	}
}

// createBaiduTheme 创建默认主题（简约风格，原名"默认主题/仿百度"）
func (m *Manager) createBaiduTheme() {
	baiduTheme := &ThemeConfig{
		ID:          "baidu",
		Name:        "简约2026",
		Version:     "1.0.0",
		Description: "合橱瑰・寻迹 简约2026主题",
		Author:      "合橱瑰",
		Preview:     "",
		Variables: map[string]string{
			"--primary-color":       "#1677ff",
			"--primary-hover":       "#1668ce",
			"--primary-light":       "#e8f3ff",
			"--bg-primary":          "#ffffff",
			"--bg-secondary":        "#f7f8fa",
			"--bg-card":             "#ffffff",
			"--bg-input":            "#ffffff",
			"--text-primary":        "#1d2129",
			"--text-secondary":      "#4e5969",
			"--text-muted":          "#86909c",
			"--text-accent":         "#1677ff",
			"--border-primary":      "#e5e6eb",
			"--border-accent":       "rgba(22, 119, 255, 0.1)",
			"--shadow-card":         "0 4px 24px rgba(0, 0, 0, 0.1)",
			"--shadow-button":       "0 4px 15px rgba(22, 119, 255, 0.3)",
			"--gradient-bg":         "linear-gradient(135deg, #ffffff 0%, #f7f8fa 100%)",
			"--gradient-header":     "linear-gradient(180deg, #ffffff 0%, #f7f8fa 100%)",
			"--gradient-card":       "linear-gradient(145deg, #ffffff 0%, #fafafa 100%)",
			"--gradient-btn-primary": "linear-gradient(135deg, #1677ff 0%, #1668ce 100%)",
			"--gradient-btn-secondary": "linear-gradient(135deg, #f7f8fa 0%, #e8e9eb 100%)",
			"--gradient-btn-danger": "linear-gradient(135deg, #ff4d4f 0%, #cf1322 100%)",
			"--font-family":         "'Segoe UI', 'PingFang SC', 'Microsoft YaHei', sans-serif",
			"--border-radius":       "6px",
			"--border-radius-lg":    "24px",
			"--transition-speed":    "0.3s",
			// 语义色 token（危险/警告/成功/AI 强调）：视图层不再硬编码状态色，主题可整体换肤
			"--color-danger":        "#e53e3e",
			"--color-warning":       "#f0ad4e",
			"--color-success":       "#10a37f",
			"--ai-accent-color":     "#10a37f",
		},
	}

	m.themes["baidu"] = baiduTheme

	themeDir := filepath.Join(m.themesDir, "baidu")
	os.MkdirAll(themeDir, 0755)
	data, _ := json.MarshalIndent(baiduTheme, "", "  ")
	os.WriteFile(filepath.Join(themeDir, "theme.json"), data, 0644)
}

// createNovaTheme 创建 Nova 主题（全屏极光起始页）
func (m *Manager) createNovaTheme() {
	novaTheme := &ThemeConfig{
		ID:          "nova",
		Name:        "Nova",
		Version:     "1.0.0",
		Description: "全屏极光起始页主题：极光冰山夜景 + 对话式搜索栏",
		Author:      "合橱瑰",
		Preview:     "",
		Layout:      "start",
		Variables: map[string]string{
			"--primary-color":       "#35e0c0",
			"--primary-hover":       "#4de8cc",
			"--primary-light":       "rgba(53, 224, 192, 0.15)",
			"--bg-primary":          "#0a1214",
			"--bg-secondary":        "#0f1a1d",
			"--bg-card":             "rgba(16, 28, 30, 0.85)",
			"--bg-input":            "rgba(20, 36, 38, 0.6)",
			"--text-primary":        "#e8f6f3",
			"--text-secondary":      "#a8c7c2",
			"--text-muted":          "#5f7f7a",
			"--text-accent":         "#35e0c0",
			"--border-primary":      "rgba(53, 224, 192, 0.18)",
			"--border-accent":       "rgba(53, 224, 192, 0.12)",
			"--shadow-card":         "0 8px 32px rgba(0, 0, 0, 0.45)",
			"--shadow-button":       "0 6px 20px rgba(53, 224, 192, 0.35)",
			"--gradient-bg":         "linear-gradient(160deg, #0a1214 0%, #0e1a1c 40%, #12252a 100%)",
			"--gradient-header":     "linear-gradient(180deg, rgba(10,18,20,0.92) 0%, rgba(10,18,20,0.6) 100%)",
			"--gradient-card":       "linear-gradient(145deg, rgba(16,28,30,0.9) 0%, rgba(18,34,38,0.85) 100%)",
			"--gradient-btn-primary": "linear-gradient(135deg, #2fd8b8 0%, #1f9fd6 100%)",
			"--gradient-btn-secondary": "linear-gradient(135deg, rgba(20,36,38,0.8) 0%, rgba(28,48,52,0.8) 100%)",
			"--gradient-btn-danger": "linear-gradient(135deg, #ff6b6b 0%, #d64141 100%)",
			"--font-family":         "'Segoe UI', 'PingFang SC', 'Microsoft YaHei', sans-serif",
			"--border-radius":       "10px",
			"--border-radius-lg":    "28px",
			"--transition-speed":    "0.3s",
			// 语义色 token：暗底取更亮的红/主题青绿，保证深色背景下对比度
			"--color-danger":        "#ff6b6b",
			"--color-warning":       "#f0ad4e",
			"--color-success":       "#35e0c0",
			"--ai-accent-color":     "#35e0c0",
		},
	}
	m.themes["nova"] = novaTheme

	dir := filepath.Join(m.themesDir, "nova")
	os.MkdirAll(dir, 0755)
	data, _ := json.MarshalIndent(novaTheme, "", "  ")
	os.WriteFile(filepath.Join(dir, "theme.json"), data, 0644)
}

const persistedFile = ".current_theme"

func (m *Manager) persistTheme() {
	prefFile := filepath.Join(m.themesDir, persistedFile)
	if err := os.WriteFile(prefFile, []byte(m.currentID), 0644); err != nil {
		m.logger.Warnf("[Theme] Failed to persist theme: %v", err)
	}
}

func (m *Manager) loadPersistedTheme() string {
	prefFile := filepath.Join(m.themesDir, persistedFile)
	data, err := os.ReadFile(prefFile)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}