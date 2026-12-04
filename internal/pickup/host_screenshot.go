package pickup

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ==================== 截图 ====================

// ScreenshotCapture 截取全屏并保存到历史（截图插件用），返回文件路径与尺寸
func (s *HostService) ScreenshotCapture() (map[string]interface{}, error) {
	path, err := s.rt.ScreenshotCapture()
	if err != nil {
		return nil, err
	}
	id, err := s.rt.History().Add("screenshot", path, map[string]string{"type": "image", "name": filepath.Base(path)})
	if err != nil {
		return nil, err
	}
	return map[string]interface{}{"id": id, "path": path}, nil
}

// SaveScreenshotDataURL 将前端框选裁剪好的截图 dataURL 落盘到 history/shots/ 并记录历史
func (s *HostService) SaveScreenshotDataURL(dataURL string) (map[string]interface{}, error) {
	const prefix = "data:image/png;base64,"
	if !strings.HasPrefix(dataURL, prefix) {
		return nil, fmt.Errorf("非 PNG 图片数据")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(dataURL, prefix))
	if err != nil {
		return nil, err
	}
	name := "shot-" + utils.TimestampFilename() + ".png"
	dir := filepath.Join(s.rt.HistoryDir(), "shots")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, raw, 0644); err != nil {
		return nil, err
	}
	id, err := s.rt.History().Add("screenshot", path, map[string]string{"type": "image", "name": name})
	if err != nil {
		return nil, err
	}
	s.rt.Logger.Infof("[Screenshot] Region saved to %s", path)
	return map[string]interface{}{"id": id, "path": path}, nil
}

// ScreenshotSaveAs 将截图另存到用户选择的位置（系统保存对话框）；用户取消返回空串
func (s *HostService) ScreenshotSaveAs(path string) (string, error) {
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("截图文件不存在: %s", path)
	}
	ctx := s.rt.WailsCtx()
	if ctx == nil {
		return "", fmt.Errorf("窗口上下文未就绪")
	}
	dest, err := runtime.SaveFileDialog(ctx, runtime.SaveDialogOptions{
		Title:           "截图另存为",
		DefaultFilename: filepath.Base(path),
		Filters:         []runtime.FileFilter{{DisplayName: "PNG 图片", Pattern: "*.png"}},
	})
	if err != nil {
		return "", err
	}
	if dest == "" {
		return "", nil // 用户取消
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(dest, data, 0644); err != nil {
		return "", err
	}
	s.rt.Logger.Infof("[Screenshot] Saved as %s", dest)
	return dest, nil
}
