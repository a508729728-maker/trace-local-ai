package app

import (
	"fmt"
	"path/filepath"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/a508729728-maker/trace-local-ai/internal/kernel"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
)

// PluginService 插件系统支撑域服务（P3-2：按域拆分后的残余部分）
// 承载不归属 安装/配置/商城 三域的插件系统支撑能力：
// 钩子触发（TriggerHook）、应用型插件（拾趣套件抽屉）、通用文件/目录选择对话框。
type PluginService struct {
	pluginBase
}

// NewPluginService 创建插件系统支撑域服务（P3-7 C3：构造注入插件管理器端口）
func NewPluginService(k *kernel.Kernel, pm plugin.PluginManagerPort) *PluginService {
	return &PluginService{pluginBase: pluginBase{k: k, pm: pm}}
}

// NotesMediaDir 返回笔记插件的媒体目录（<notes插件目录>/runtime_cache/notes/media）。
// 笔记推送到知识库的文档正文以 media/<文件名> 相对引用媒体，
// 前端用本目录把相对引用拼成绝对路径后走 /localmedia/ 通道加载。
// 历史安装包 id 错乱时插件目录名 ≠ "notes"（如按目录名对齐后注册键为 "11"），
// 故先按内部工厂 id（internal_id="notes"）经注册表双向查找反查真实安装目录，查不到再兜底标准目录名。
func (s *PluginService) NotesMediaDir() string {
	pm, err := s.getPluginManager()
	if err != nil {
		return ""
	}
	if entry, err := pm.GetPlugin("notes"); err == nil && entry != nil && entry.Plugin != nil {
		// 注册键即安装目录名（discoverPlugins 已按目录名对齐）
		return filepath.Join(pm.GetPluginsDir(), entry.Plugin.ID(), "runtime_cache", "notes", "media")
	}
	return filepath.Join(pm.GetPluginsDir(), "notes", "runtime_cache", "notes", "media")
}

// TriggerHook 触发指定插件的钩子
// 前端白名单（V2 整改）：仅允许系统已知事件域（vector.* / rag.* / rerank.* /
// holomedia.* / skills.* 及 *.config_schema 等通用配置契约），任意自定义/幽灵事件
// 一律拒绝，阻断 XSS → TriggerHook(任意事件) 注入；写操作类事件（vector.set_config /
// holomedia.set_config 等）由对应 handler 的安全模式门禁兜底。
func (s *PluginService) TriggerHook(pluginID string, event string, params string) (string, error) {
	pm, err := s.getPluginManager()
	if err != nil {
		return "", err
	}
	// 白名单 = 系统已知事件域 ∪ 已注册事件（与 HookManager.TriggerHook 的语义对齐）。
	// 此前仅检查 IsAllowedHookEvent，导致已注册的内置插件事件（如 qdrant_engine.get_status）
	// 被误杀，插件面板状态永远显示 "--"；已注册事件本身即系统合法执行入口，放行不扩大攻击面。
	if !plugin.IsAllowedHookEvent(event) && !pm.HasHooks(event) {
		return "", fmt.Errorf("hook event %q is not in the whitelist", event)
	}
	result := pm.TriggerHook(event, []byte(params))
	return string(result), nil
}

// GetVectorPluginHealthPort 获取智能工坊插件的健康检查 HTTP 端口
// 前端可使用该端口直接访问插件的 /health 端点，绕过 RPC 管道
// 返回 0 表示插件未启动或不支持独立健康检查
func (s *PluginService) GetVectorPluginHealthPort() int {
	pm, err := s.getPluginManager()
	if err != nil {
		return 0
	}
	return pm.GetPluginHealthPort(plugin.PluginIDVector)
}

// SelectMultipleFiles 多选文件对话框（通用，供知识库/导入等场景使用）
func (s *PluginService) SelectMultipleFiles(title string) ([]string, error) {
	return runtime.OpenMultipleFilesDialog(s.k.GetWailsContext(), runtime.OpenDialogOptions{
		Title: title,
		Filters: []runtime.FileFilter{
			{DisplayName: "文档文件 (*.pdf;*.docx;*.doc;*.txt;*.md;*.xlsx;*.xls;*.csv;*.wps)", Pattern: "*.pdf;*.docx;*.doc;*.txt;*.md;*.xlsx;*.xls;*.csv;*.wps"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
}

// SelectFolderForImport 目录选择对话框（通用，供知识库/导入等场景使用）
func (s *PluginService) SelectFolderForImport(title string) (string, error) {
	return runtime.OpenDirectoryDialog(s.k.GetWailsContext(), runtime.OpenDialogOptions{
		Title: title,
	})
}

// ==================== 拾趣套件（应用型插件）抽屉接口 ====================

// ListAppPlugins 列出所有应用型插件（拾趣套件，供主程序抽屉展示）
func (s *PluginService) ListAppPlugins() []*plugin.AppPluginInfo {
	pm, err := s.getPluginManager()
	if err != nil {
		return nil
	}
	return pm.ListAppPlugins()
}

// LaunchAppPlugin 启动应用型插件窗口；已运行时唤起窗口到前台
func (s *PluginService) LaunchAppPlugin(pluginID string) error {
	pm, err := s.getPluginManager()
	if err != nil {
		return err
	}
	return pm.LaunchAppPlugin(pluginID)
}

// SetAppPluginResident 设置应用型插件常驻后台标记（持久化，重启保留）
func (s *PluginService) SetAppPluginResident(pluginID string, resident bool) error {
	pm, err := s.getPluginManager()
	if err != nil {
		return err
	}
	return pm.SetAppPluginResident(pluginID, resident)
}
