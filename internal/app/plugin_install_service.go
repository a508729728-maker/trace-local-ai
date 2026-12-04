package app

import (
	"fmt"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
	"github.com/a508729728-maker/trace-local-ai/internal/kernel"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
)

// PluginInstallService 插件安装/生命周期域服务（P3-2：按域拆分）
// 承载：启停 / 卸载 / 状态查询 / 本地 zip 导入
type PluginInstallService struct {
	pluginBase
}

// NewPluginInstallService 创建插件安装域服务（P3-7 C3：构造注入插件管理器端口）
func NewPluginInstallService(k *kernel.Kernel, pm plugin.PluginManagerPort) *PluginInstallService {
	return &PluginInstallService{pluginBase: pluginBase{k: k, pm: pm}}
}

// ForceEnablePlugin 强制启用插件（跳过熔断冷却期，2-10）
func (s *PluginInstallService) ForceEnablePlugin(pluginID string) error {
	pm, err := s.getPluginManager()
	if err != nil {
		return err
	}
	return pm.ForceEnablePlugin(pluginID)
}

// LoadPluginForConfig 加载插件到配置就绪状态（不启动，供用户配置后显式启动）
func (s *PluginInstallService) LoadPluginForConfig(pluginID string) error {
	pm, err := s.getPluginManager()
	if err != nil {
		return err
	}
	return pm.LoadPlugin(pluginID)
}

// StartLoadedPlugin 启动已加载的插件（前端「启动」按钮入口）
// 走 StartPluginByUser：清除用户手动停止标记，恢复 Patrol/HookRecovery 正常自愈语义
func (s *PluginInstallService) StartLoadedPlugin(pluginID string) error {
	pm, err := s.getPluginManager()
	if err != nil {
		return err
	}
	return pm.StartPluginByUser(pluginID)
}

// StopLoadedPlugin 停止运行中的插件（前端「停止」按钮入口）
// 走 StopPluginByUser：落入 StateStopped 独立状态并置 UserManualStopped 标记，
// 此后 Patrol 巡逻兵与 HookRecovery 容灾恢复一律静默，绝不自动拉起
func (s *PluginInstallService) StopLoadedPlugin(pluginID string) error {
	pm, err := s.getPluginManager()
	if err != nil {
		return err
	}
	return pm.StopPluginByUser(pluginID)
}

// ListPlugins 列出所有插件
func (s *PluginInstallService) ListPlugins() []*plugin.PluginEntryDTO {
	pm, err := s.getPluginManager()
	if err != nil {
		s.warnf("[PluginInstallService] ListPlugins failed: %v", err)
		return nil
	}
	list := pm.ListPlugins()
	s.debugf("[PluginInstallService] ListPlugins: %d plugins", len(list))
	return list
}

// GetPluginStatus 获取指定插件的状态
func (s *PluginInstallService) GetPluginStatus(pluginID string) (map[string]interface{}, error) {
	pm, err := s.getPluginManager()
	if err != nil {
		return nil, err
	}
	entry, err := pm.GetPlugin(pluginID)
	if err != nil {
		return nil, fmt.Errorf("plugin not found: %s", pluginID)
	}
	if entry.Info == nil {
		return nil, fmt.Errorf("plugin info not available: %s", pluginID)
	}

	intent, blocked, blockedReason, lightAck := pm.PluginLifecycleSnapshot(pluginID)
	return map[string]interface{}{
		"id":             entry.Info.ID,
		"internal_id":    entry.Info.InternalID,
		"name":           entry.Info.Name,
		"version":        entry.Info.Version,
		"state":          entry.State.String(),
		"enabled":        entry.Info.Enabled,
		// 生命周期判定视图（规范 §2）：待配置与生命周期正交，UI 据 blocked 展示「待配置」
		"running_intent": intent,
		"blocked":        blocked,
		"blocked_reason": blockedReason,
		"light_mode_ack": lightAck,
	}, nil
}

// AckLightMode 记录用户已阅读「轻量模式精度略低」的二次确认（首次进配置页弹窗）。
func (s *PluginInstallService) AckLightMode(pluginID string) error {
	pm, err := s.getPluginManager()
	if err != nil {
		return err
	}
	return pm.AckLightMode(pluginID)
}

// UninstallPlugin 卸载插件（从管理页调用；keepData=true 保留向量数据、知识库与模型，重装后可恢复）
func (s *PluginInstallService) UninstallPlugin(pluginID string, keepData bool) error {
	pm, err := s.getPluginManager()
	if err != nil {
		return err
	}
	return pm.UninstallPlugin(pluginID, keepData)
}

// HasRetirableData 插件目录下是否存在可留存的白名单数据（vector_storage/runtime_cache_rag/model）。
// 卸载确认框据此决定展示「保留向量数据、知识库与模型」勾选，还是通用删除警示。
func (s *PluginInstallService) HasRetirableData(pluginID string) (bool, error) {
	pm, err := s.getPluginManager()
	if err != nil {
		return false, err
	}
	return pm.HasRetirableData(pluginID), nil
}

// CheckRetiredData 查询插件卸载时留存的本地数据（重装完成后调用，供前端询问恢复/清除）
func (s *PluginInstallService) CheckRetiredData(pluginID string) ([]*plugin.RetiredDataInfo, error) {
	pm, err := s.getPluginManager()
	if err != nil {
		return nil, err
	}
	return pm.CheckRetiredData(pluginID)
}

// RestoreRetiredData 恢复留存数据到重装后的插件目录（安装完成未启动窗口调用）
func (s *PluginInstallService) RestoreRetiredData(pluginID string) error {
	pm, err := s.getPluginManager()
	if err != nil {
		return err
	}
	return pm.RestoreRetiredData(pluginID)
}

// DiscardRetiredData 清除留存数据（用户选择不恢复，避免数据长期残留）
func (s *PluginInstallService) DiscardRetiredData(pluginID string) error {
	pm, err := s.getPluginManager()
	if err != nil {
		return err
	}
	return pm.DiscardRetiredData(pluginID)
}

// IsLocalImportSupported 本地导入插件功能是否可用（测试版构建开启，正式版关闭）
func (s *PluginInstallService) IsLocalImportSupported() bool {
	return plugin.LocalImportEnabled
}

// ImportPluginFromLocalZip 选择本地插件 zip 并导入安装（测试版功能，正式版返回友好错误）
// 与商城安装共用原子解压/注册/加载流程，跳过云端下载与签名校验。
// 返回 { canceled: bool, plugin_id: string }：用户取消文件选择时 canceled=true；
// 导入成功时返回插件注册键，供前端检测并恢复卸载时留存的数据。
func (s *PluginInstallService) ImportPluginFromLocalZip() (map[string]interface{}, error) {
	if !plugin.LocalImportEnabled {
		return nil, pkgerrors.NewUserFacing(fmt.Errorf("当前为正式版，本地导入插件功能未开放"))
	}
	pm, err := s.getPluginManager()
	if err != nil {
		return nil, err
	}
	path, err := runtime.OpenFileDialog(s.k.GetWailsContext(), runtime.OpenDialogOptions{
		Title: "选择插件安装包（*.zip）",
		Filters: []runtime.FileFilter{
			{DisplayName: "插件安装包 (*.zip)", Pattern: "*.zip"},
		},
	})
	if err != nil {
		return nil, err
	}
	if path == "" {
		return map[string]interface{}{"canceled": true}, nil
	}
	pluginID, err := pm.InstallFromLocalZip(path)
	if err != nil {
		return nil, err
	}
	// P2-2：本地导入/升级若降级为原地覆盖，把"无 .bak 回滚点"提示一并回传前端
	return map[string]interface{}{
		"canceled":  false,
		"plugin_id": pluginID,
		"warning":   pm.ConsumeInstallWarning(pluginID),
	}, nil
}
