package app

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
	"github.com/a508729728-maker/trace-local-ai/internal/kernel"
	"github.com/a508729728-maker/trace-local-ai/internal/theme"
)

// ThemeService 主题服务 Wails 绑定
type ThemeService struct {
	k  *kernel.Kernel
	tm theme.ThemeManagerPort // 构造注入：主题管理器消费端口（kernel.GetThemeManager()）
}

// NewThemeService 创建主题服务（P3-7 C3：注入主题管理器端口；k 保留用于 GetDataDirectory）
func NewThemeService(k *kernel.Kernel, tm theme.ThemeManagerPort) *ThemeService {
	return &ThemeService{k: k, tm: tm}
}

// GetCurrentTheme 获取当前主题
func (s *ThemeService) GetCurrentTheme() (*theme.ThemeConfig, error) {
	return s.tm.GetCurrentTheme()
}

// ApplyTheme 应用主题
func (s *ThemeService) ApplyTheme(themeID string) (*theme.ThemeConfig, error) {
	return s.tm.ApplyTheme(themeID)
}

// ListThemes 列出所有主题
func (s *ThemeService) ListThemes() []*theme.ThemeConfig {
	return s.tm.ListThemes()
}

// GetCurrentVariables 获取当前主题CSS变量
func (s *ThemeService) GetCurrentVariables() map[string]string {
	return s.tm.GetCurrentVariables()
}

// ===== Nova 主题自定义背景 =====

// novaMaxBgSize 自定义背景图大小上限（20MB）
const novaMaxBgSize = 20 * 1024 * 1024

// novaBgDir 自定义背景图存放目录（应用数据目录/backgrounds）
func (s *ThemeService) novaBgDir() string {
	return filepath.Join(s.k.GetDataDirectory(), "backgrounds")
}

// novaCustomFile 查找当前自定义背景图文件（文件名为 nova-bg.*，与构建临时文件隔离）
func (s *ThemeService) novaCustomFile() (string, bool) {
	matches, _ := filepath.Glob(filepath.Join(s.novaBgDir(), "nova-bg.*"))
	for _, f := range matches {
		if strings.HasSuffix(f, ".tmp") {
			continue
		}
		return f, true
	}
	return "", false
}

// SetNovaBackground 设置 Nova 主题自定义背景图
// imagePath 为空时恢复内置背景（清除自定义图）；成功返回自定义图的 base64 data URL
func (s *ThemeService) SetNovaBackground(imagePath string) (string, error) {
	dir := s.novaBgDir()
	if imagePath == "" {
		if f, ok := s.novaCustomFile(); ok {
			_ = os.Remove(f)
		}
		return "", nil
	}

	if err := os.MkdirAll(dir, 0755); err != nil {
		s.k.GetLogger().Warnf("[Theme] create backgrounds dir failed: %v", err)
		return "", pkgerrors.NewUserFacing(fmt.Errorf("创建背景目录失败，请检查磁盘空间或权限"))
	}

	info, err := os.Stat(imagePath)
	if err != nil {
		s.k.GetLogger().Warnf("[Theme] stat background image failed: %v", err)
		return "", pkgerrors.NewUserFacing(fmt.Errorf("找不到所选图片文件，请确认文件存在"))
	}
	if info.Size() > novaMaxBgSize {
		return "", pkgerrors.NewUserFacing(fmt.Errorf("图片过大，请选择 20MB 以内的图片"))
	}

	ext := strings.ToLower(filepath.Ext(imagePath))
	switch ext {
	case ".jpg", ".jpeg", ".png", ".webp", ".bmp", ".gif":
	default:
		return "", pkgerrors.NewUserFacing(fmt.Errorf("不支持的图片格式，请使用 jpg/png/webp/bmp/gif"))
	}

	dest := filepath.Join(dir, "nova-bg"+ext)
	data, err := os.ReadFile(imagePath)
	if err != nil {
		s.k.GetLogger().Warnf("[Theme] read background image failed: %v", err)
		return "", pkgerrors.NewUserFacing(fmt.Errorf("读取图片失败，请检查文件是否可访问"))
	}
	if err := os.WriteFile(dest, data, 0644); err != nil {
		s.k.GetLogger().Warnf("[Theme] save background image failed: %v", err)
		return "", pkgerrors.NewUserFacing(fmt.Errorf("保存背景图失败，请检查磁盘空间或权限"))
	}

	// 清理旧扩展名残留（如用户上次选的 png，这次选了 jpg）
	if f, ok := s.novaCustomFile(); ok && f != dest {
		_ = os.Remove(f)
	}

	return s.GetNovaBackground()
}

// GetNovaBackground 获取 Nova 主题自定义背景图的 base64 data URL；无自定义时返回空字符串
func (s *ThemeService) GetNovaBackground() (string, error) {
	f, ok := s.novaCustomFile()
	if !ok {
		return "", nil
	}
	data, err := os.ReadFile(f)
	if err != nil {
		return "", nil
	}
	mime := "image/jpeg"
	switch strings.ToLower(filepath.Ext(f)) {
	case ".png":
		mime = "image/png"
	case ".webp":
		mime = "image/webp"
	case ".bmp":
		mime = "image/bmp"
	case ".gif":
		mime = "image/gif"
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}
