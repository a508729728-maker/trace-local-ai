package app

import (
	"errors"
	"strings"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/a508729728-maker/trace-local-ai/internal/kernel"
	"github.com/a508729728-maker/trace-local-ai/internal/service"
)

// WatcherService 监控服务 Wails 绑定
type WatcherService struct {
	k  *kernel.Kernel
	ws service.WatcherServicePort // 构造注入：目录监控服务消费端口（kernel.GetWatcherService()）
}

// NewWatcherService 创建监控服务（P3-7 C3：注入 watcher 端口；k 保留用于 GetLogger/GetWailsContext）
func NewWatcherService(k *kernel.Kernel, ws service.WatcherServicePort) *WatcherService {
	return &WatcherService{k: k, ws: ws}
}

// Start 启动监控
func (s *WatcherService) Start() error {
	s.k.GetLogger().Info("[app.WatcherService] Start() called via Wails RPC")
	// 隐私闸门：未同意前禁止目录监控（会读取用户文件变更）
	if !s.k.IsPrivacyTaskAllowed() {
		return errPrivacyNotAllowedForWatcher()
	}
	return s.ws.Start()
}

// Stop 停止监控
func (s *WatcherService) Stop() error {
	return s.ws.Stop()
}

// AddWatch 添加监控路径
func (s *WatcherService) AddWatch(path string) error {
	s.k.GetLogger().Infof("[app.WatcherService] AddWatch(%s) called via Wails RPC", path)
	// 隐私闸门：未同意前禁止添加监控目录
	if !s.k.IsPrivacyTaskAllowed() {
		return errPrivacyNotAllowedForWatcher()
	}
	return s.ws.AddWatch(path)
}

// errPrivacyNotAllowedForWatcher 未同意隐私政策时的统一错误
func errPrivacyNotAllowedForWatcher() error {
	return errors.New("尚未同意隐私政策，目录监控不可用，请先在设置中同意隐私政策")
}

// GetWatcherLogs 获取文件变更日志
func (s *WatcherService) GetWatcherLogs() []service.WatcherLogEntry {
	return s.ws.GetLogs()
}

// SetWatcherExcludes 覆盖用户自定义排除规则（通配符，大小写不敏感），立即生效
func (s *WatcherService) SetWatcherExcludes(rules []string) {
	s.ws.SetWatcherExcludes(rules)
}

// CleanupInvalidIndexes 扫描现有索引并删除命中过滤规则的存量垃圾记录，
// 走墓碑软删除 + 向量删除链路。返回 {"scanned","cleaned","failed"}。
func (s *WatcherService) CleanupInvalidIndexes() map[string]int {
	return s.ws.CleanupInvalidIndexes()
}

// SelectFile 使用 Wails 原生 API 选择文件
// filter 格式: "*.onnx" 或 "*.onnx;*.json"，用分号分隔多个扩展名
func (s *WatcherService) SelectFile(title, filter string) (string, error) {
	opts := runtime.OpenDialogOptions{
		Title: title,
	}
	if filter != "" {
		patterns := strings.Split(filter, ";")
		filters := make([]runtime.FileFilter, 0, len(patterns))
		for _, p := range patterns {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			displayName := strings.TrimPrefix(p, "*.")
			displayName = strings.ToUpper(displayName) + " 文件"
			filters = append(filters, runtime.FileFilter{
				DisplayName: displayName,
				Pattern:     p,
			})
		}
		opts.Filters = filters
	}
	return runtime.OpenFileDialog(s.k.GetWailsContext(), opts)
}

// SelectFolderWithTitle 使用 Wails 原生 API 选择文件夹（带自定义标题，供插件模型导入等场景）
func (s *WatcherService) SelectFolderWithTitle(title string) (string, error) {
	return runtime.OpenDirectoryDialog(s.k.GetWailsContext(), runtime.OpenDialogOptions{
		Title: title,
	})
}
