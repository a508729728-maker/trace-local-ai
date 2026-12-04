package plugin

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/config"
	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
)

// manager.go P3-8 拆分: 启动初始化、残留清扫与插件发现/注册
// Initialize 初始化插件管理器
func (m *Manager) Initialize() error {
	m.logger.Info("[Plugin] Initializing plugin manager...")

	// Phase 0 环境清扫：清理解压中断产物 *.tmp、回滚中间产物 *.old，回收站超量备份（P0.4）
	m.sweepPluginResidue()

	// 4-4: 插件发现唯一入口——单次扫描插件目录，统一收敛到注册表注册
	m.discoverPlugins()

	// 内置插件不入内存注册，避免首次运行显示"已安装"
	// 内置插件仅在用户主动从插件商店点击「安装」时注册/写盘
	m.logger.Info("[Plugin] Builtin plugins available in store (not pre-registered, waiting for user install)")

	m.logger.Info("[Plugin] Plugin manager initialized")

	// 启动看门狗：每 60 秒检查一次运行中插件的健康状态
	m.StartWatchdog()

	return nil
}

// sweepPluginResidue 启动清扫插件目录残留（P0.4）
// - 删除解压中断产物 *.tmp 与回滚中间产物 *.old（不可能是有效插件）
// - 清理回收站 _trash/：每个插件保留最近 trashKeepCount 个备份，超量删除
func (m *Manager) sweepPluginResidue() {
	pluginsDir := m.configManager.pluginsDir
	entries, err := os.ReadDir(pluginsDir)
	if err != nil {
		m.logger.Warnf("[Plugin] Failed to read plugins dir for sweep: %v", err)
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasSuffix(name, ".tmp") || strings.HasSuffix(name, ".old") {
			m.logger.Infof("[Plugin] Sweeping stale residue dir %s", name)
			if err := removeDirRetry(filepath.Join(pluginsDir, name), 3, 300*time.Millisecond); err != nil {
				m.logger.Warnf("[Plugin] Failed to remove stale residue %s: %v", name, err)
			}
		} else if name == trashDirName {
			m.cleanTrashDir()
		}
	}
}

// cleanTrashDir 清理回收站：每个插件保留最近 trashKeepCount 个备份，超量或超期（trashMaxAge）删除
func (m *Manager) cleanTrashDir() {
	trashDir := filepath.Join(m.configManager.pluginsDir, trashDirName)
	entries, err := os.ReadDir(trashDir)
	if err != nil {
		return
	}

	type bakFile struct {
		path string
		mod  time.Time
	}
	groups := make(map[string][]bakFile) // pluginID → 备份列表
	for _, e := range entries {
		// 归档备份是"整个插件目录"重命名而来的目录（<id>_<ts>.bak），不能按文件过滤，
		// 否则回收站永远不会被清理（历史缺陷：备份只增不减，单份含 model/vector_storage 可达数百 MB）。
		if !strings.HasSuffix(e.Name(), ".bak") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		id := e.Name()
		if i := strings.LastIndex(id, "_"); i > 0 {
			id = id[:i]
		}
		groups[id] = append(groups[id], bakFile{path: filepath.Join(trashDir, e.Name()), mod: info.ModTime()})
	}
	now := time.Now()
	for _, baks := range groups {
		sort.Slice(baks, func(i, j int) bool { return baks[i].mod.After(baks[j].mod) })
		for i, b := range baks {
			expired := now.Sub(b.mod) > trashMaxAge
			overCount := i >= trashKeepCount
			if !expired && !overCount {
				continue
			}
			reason := fmt.Sprintf("over count (%d/%d)", i+1, trashKeepCount)
			if expired {
				reason = fmt.Sprintf("expired (age=%s)", now.Sub(b.mod).Round(time.Hour))
			}
			m.logger.Infof("[Plugin] Trash cleanup: removing backup %s, reason=%s", b.path, reason)
			if err := os.RemoveAll(b.path); err != nil {
				m.logger.Warnf("[Plugin] Failed to remove trash backup %s: %v", b.path, err)
			}
		}
	}
}

// discoverPlugins 插件发现唯一入口（4-4）：
// 单次扫描插件目录，按「已有 plugin.json → 注册并按需启动；仅有二进制 → 自动生成配置再注册」统一收敛，
// 所有插件最终均经 Registry.Register（RegisterPlugin/RegisterRemotePlugin）注册，
// 删除原先 LoadAll 与 discoverStandaloneBinaries 对同一目录的多路径重复扫描。
func (m *Manager) discoverPlugins() {
	entries, err := os.ReadDir(m.configManager.pluginsDir)
	if err != nil {
		m.logger.Warnf("[Plugin] Failed to read plugins directory: %v", err)
		return
	}

	// 加载配置缓存（含 API Key 迁移），后续以缓存判断配置是否存在
	if _, err := m.configManager.LoadAll(); err != nil {
		m.logger.Warnf("[Plugin] Failed to load plugin configs: %v", err)
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pluginID := entry.Name()

		// 跳过残留/回收站目录：*.tmp（解压中断）、*.old（回滚中间）、*.bak（备份）、_trash（回收站）
		if strings.HasSuffix(pluginID, ".tmp") || strings.HasSuffix(pluginID, ".old") ||
			strings.HasSuffix(pluginID, ".bak") || pluginID == trashDirName {
			continue
		}

		// 别名条目的配置文件无效，清理并跳过
		if aliasTarget := m.getAliasTarget(pluginID); aliasTarget != "" {
			m.logger.Infof("[Plugin] Cleaning up alias config for %s (alias of %s)", pluginID, aliasTarget)
			m.configManager.Delete(pluginID)
			continue
		}

		cfg, hasConfig := m.configManager.GetConfig(pluginID)
		if !hasConfig {
			// 缓存未命中：直接按目录名从磁盘加载 plugin.json（兼容旧安装包 id 与目录名不一致）
			if dirCfg, err := m.configManager.LoadConfig(pluginID); err == nil && dirCfg != nil {
				cfg = dirCfg
				hasConfig = true
			}
		}
		if !hasConfig {
			// 无配置：仅当目录存在标准插件二进制时按商店元数据自动生成配置（默认不启用）
			autoCfg := m.buildAutoDiscoveredConfig(pluginID)
			if autoCfg == nil {
				continue
			}
			if err := m.configManager.Save(autoCfg); err != nil {
				m.logger.Warnf("[Plugin] Failed to save auto-discovered config for %s: %v", pluginID, err)
				continue
			}
			cfg = autoCfg
		}

		// 对齐注册键：无论配置来自缓存还是磁盘，只要内置 id 与目录名不一致，
		// 统一改为以目录名为注册键，并用 internal_id 保留工厂 id 后持久化，
		// 保证重启后能按注册键重新发现插件、子进程 host 也能按 internal_id 找到工厂。
		if cfg.ID != pluginID {
			m.logger.Infof("[Plugin] Aligning config id %q to dir %q", cfg.ID, pluginID)
			cfg.InternalID = cfg.ID // 保留工厂 id，供子进程 host 查找插件工厂
			cfg.ID = pluginID
			if saveErr := m.configManager.Save(cfg); saveErr != nil {
				m.logger.Warnf("[Plugin] Failed to persist aligned config for %s: %v", pluginID, saveErr)
			}
		}

		m.registerConfiguredPlugin(cfg)
	}
}

// registerConfiguredPlugin 按配置将插件注册到注册表；启用状态的插件继续加载并启动
func (m *Manager) registerConfiguredPlugin(cfg *PluginConfigFile) {
	// ===== 应用型插件（拾趣套件，ui_mode=window）=====
	// 独立窗口进程：不随主程序自动启动（除非启用且常驻后台），由抽屉按需拉起
	if cfg.UIMode == "window" {
		m.ensurePluginDirs(cfg.ID)
		if err := m.RegisterAppPlugin(m.configManager.pluginsDir, cfg); err != nil {
			m.logger.Warnf("[Plugin] Failed to register app plugin %s: %v", cfg.ID, err)
			return
		}
		m.logger.Infof("[Plugin] Plugin %s registered as app-type (window, on-demand)", cfg.ID)
		// 启用且常驻后台 → 随主程序启动到后台驻留；否则保持停止，等待抽屉点击
		if cfg.Enabled && m.IsAppPluginResident(cfg.ID) {
			go func() {
				if err := m.LaunchAppPlugin(cfg.ID); err != nil {
					m.logger.Errorf("[Plugin] Failed to auto-start resident app plugin %s: %v", cfg.ID, err)
				}
			}()
		}
		return
	}

	// 内置插件统一以独立进程运行，确保主程序稳如泰山（禁用状态也保留注册记录）
	if m.isStoreBuiltin(cfg.ID) {
		m.ensurePluginDirs(cfg.ID)
		if err := m.RegisterRemotePlugin(m.configManager.pluginsDir, cfg); err != nil {
			m.logger.Warnf("[Plugin] Failed to register remote plugin %s: %v", cfg.ID, err)
			return
		}
		m.logger.Infof("[Plugin] Plugin %s registered as remote (isolated process)", cfg.ID)
		// #1 整改：启动自动拉起前检查持久化的「用户手动停止」标记——用户上次明确
		// 点过「停止」时，重启后保持停止态（最高优先级），并回灌内存标记使运行期
		// 自愈路径静默；仅用户手动「启动/启用」才清除标记恢复自动拉起。
		// 规范 §5：有效自动启动条件 = enabled && running_intent == running && !blocked。
		if m.shouldAutoStartOnAppStartup(cfg) {
			m.loadAndStartPlugin(cfg.ID)
		}
		return
	}

	// 无论启用与否都注册，保证插件管理页/侧边栏能看到已安装插件；仅启用状态才加载并启动
	m.ensurePluginDirs(cfg.ID)
	if err := m.RegisterRemotePlugin(m.configManager.pluginsDir, cfg); err != nil {
		m.logger.Warnf("[Plugin] Failed to register remote plugin %s: %v", cfg.ID, err)
		return
	}
	m.logger.Infof("[Plugin] Plugin %s registered as remote (isolated process)", cfg.ID)
	if m.shouldAutoStartOnAppStartup(cfg) {
		m.loadAndStartPlugin(cfg.ID)
	}
}

// shouldAutoStartOnAppStartup 应用启动时是否自动拉起插件（机器来源，只读意图）。
// 条件（规范 §2.4）：enabled && running_intent == running && !plugin_blocked。
// 用户手动停止标记作为兼容通道仍生效（回灌内存标记，运行期自愈同样静默）。
func (m *Manager) shouldAutoStartOnAppStartup(cfg *PluginConfigFile) bool {
	if !cfg.Enabled {
		return false
	}
	if m.restorePersistedManualStop(cfg.ID) {
		return false
	}
	if intent := m.getRunningIntent(cfg.ID); intent != config.IntentRunning {
		m.logger.Infof("[Plugin] %s startup skip: running_intent=%s (machine must not create start intent)", cfg.ID, intent)
		return false
	}
	if blocked, reason := m.isPluginBlocked(cfg.ID); blocked {
		m.logger.Infof("[Plugin] %s startup skip: blocked (%s); user must fix config and start explicitly", cfg.ID, reason)
		return false
	}
	return true
}

// loadAndStartPlugin 加载并启动插件（失败仅告警，不阻塞其他插件）。
// 来源固定为「应用启动恢复」：只恢复既有用户意图，不触发全量重建类副作用。
func (m *Manager) loadAndStartPlugin(pluginID string) {
	if err := m.LoadPlugin(pluginID); err != nil {
		m.logger.Warnf("[Plugin] Failed to load remote plugin %s: %v", pluginID, err)
		return
	}
	if err := m.StartLoadedPluginWithSource(pluginID, StartSourceAppStartup); err != nil {
		if pkgerrors.GetCode(err) == pkgerrors.ErrVectorNeedsConfig {
			// 机器来源遇待配置：只做临时抑制（内存态），不写 blocked、不置 error、不计熔断
			m.suppressMachineStart(pluginID, "")
			m.logger.Warnf("[Plugin] %s startup skipped: needs config (%v); suppressed for %s", pluginID, err, machineSuppressTTL)
			return
		}
		m.logger.Warnf("[Plugin] Failed to start remote plugin %s: %v", pluginID, err)
	}
}

// buildAutoDiscoveredConfig 按插件二进制自动发现并生成默认配置（无二进制或非商店插件返回 nil）
// 查找 plugins/{id}/{id}-plugin.exe（兼容旧命名 vector-plugin.exe），配置默认不启用。
func (m *Manager) buildAutoDiscoveredConfig(pluginID string) *PluginConfigFile {
	stdBinary := filepath.Join(m.configManager.pluginsDir, pluginID, pluginID+"-plugin.exe")
	if _, err := os.Stat(stdBinary); os.IsNotExist(err) {
		// 兼容旧命名
		legacyBinary := filepath.Join(m.configManager.pluginsDir, pluginID, "vector-plugin.exe")
		if _, err := os.Stat(legacyBinary); os.IsNotExist(err) {
			return nil
		}
	}

	// 查找商店条目以获取完整元数据（别名插件不自动注册）
	storeItem, known := m.getStoreItem(pluginID)
	if !known || storeItem.AliasOf != "" {
		m.logger.Debugf("[Plugin] Discovered binary for %s but no store item, skipping auto-registration", pluginID)
		return nil
	}

	m.logger.Infof("[Plugin] Auto-discovering plugin from binary: %s", pluginID)

	m.ensurePluginDirs(pluginID)
	return &PluginConfigFile{
		ID:              storeItem.ID,
		Name:            storeItem.Name,
		Version:         storeItem.Version,
		Description:     storeItem.Description,
		Author:          storeItem.Author,
		Category:        storeItem.Category,
		Dependencies:    storeItem.Dependencies,
		UIConfig:        storeItem.UIConfig,
		Enabled:         false, // 默认禁用，用户需手动启用
		Config:          make(map[string]interface{}),
		UIMode:          storeItem.UIMode,
		AutoStart:       storeItem.AutoStart,
		DefaultResident: storeItem.DefaultResident,
		Window:          storeItem.Window,
		Icon:            storeItem.IconEmoji,
	}
}

func (m *Manager) isStoreBuiltin(pluginID string) bool {
	for _, item := range builtinCatalog {
		if item.ID == pluginID && item.IsBuiltin && item.AliasOf == "" {
			return true
		}
	}
	return false
}

// getAliasTarget 获取别名条目指向的目标插件ID，如果不是别名则返回空字符串
func (m *Manager) getAliasTarget(pluginID string) string {
	for _, item := range builtinCatalog {
		if item.ID == pluginID && item.AliasOf != "" {
			return item.AliasOf
		}
	}
	return ""
}

func (m *Manager) getStoreItem(pluginID string) (*StoreItem, bool) {
	for _, item := range builtinCatalog {
		if item.ID == pluginID {
			return &item, true
		}
	}
	return nil, false
}

// RegisterPlugin 注册内置插件（编译时链接，同进程运行）
func (m *Manager) RegisterPlugin(plugin Plugin) error {
	info := &PluginInfo{
		ID:           plugin.ID(),
		Name:         plugin.Name(),
		Version:      plugin.Version(),
		Description:  plugin.Description(),
		Author:       plugin.Author(),
		Category:     plugin.Category(),
		Dependencies: plugin.Dependencies(),
		Enabled:      false,
	}

	if storeItem, ok := m.getStoreItem(plugin.ID()); ok && storeItem.UIConfig != "" {
		info.UIConfig = storeItem.UIConfig
	}

	if err := m.registry.Register(plugin, info); err != nil {
		return fmt.Errorf("register plugin: %w", err)
	}

	m.ensurePluginDirs(plugin.ID())

	m.logger.Infof("[Plugin] Built-in plugin registered: %s v%s (local)", plugin.Name(), plugin.Version())
	return nil
}

// ensurePluginDirs 确保插件标准子目录存在
func (m *Manager) ensurePluginDirs(pluginID string) {
	pluginDir := filepath.Join(m.configManager.pluginsDir, pluginID)
	os.MkdirAll(filepath.Join(pluginDir, "model"), 0755)
	os.MkdirAll(filepath.Join(pluginDir, "plugin_config"), 0755)
	os.MkdirAll(filepath.Join(pluginDir, "runtime_cache", "logs"), 0755)
}

// RegisterRemotePlugin 注册远程插件（独立子进程，进程隔离）
func (m *Manager) RegisterRemotePlugin(pluginDir string, cfg *PluginConfigFile) error {
	info := &PluginInfo{
		ID:              cfg.ID,
		InternalID:      cfg.InternalID,
		Name:            cfg.Name,
		Version:         cfg.Version,
		Description:     cfg.Description,
		Author:          cfg.Author,
		Category:        cfg.Category,
		Dependencies:    cfg.Dependencies,
		UIConfig:        cfg.UIConfig,
		Binary:          cfg.Binary,
		Enabled:         cfg.Enabled,
		Variant:         cfg.Variant,
		UIMode:          cfg.UIMode,
		AutoStart:       cfg.AutoStart,
		DefaultResident: cfg.DefaultResident,
		Window:          cfg.Window,
		Icon:            cfg.Icon,
	}

	remote := NewRemotePlugin(info, pluginDir, m.logger)

	remote.SetOnExit(func(pluginID string, requested bool) {
		m.hookManager.UnregisterPluginHooks(pluginID)
		if requested {
			// 主动停止（Stop/热更新/卸载）：状态由调用方置为 unloaded，
			// 此处不得置 error，否则「正常停止」会被 UI 与巡检当成崩溃
			//（日志实证：stopped on request 后紧跟 exited unexpectedly + state -> error）。
			m.logger.Infof("[Plugin] Plugin process exited on request: %s", pluginID)
			return
		}
		m.registry.SetState(pluginID, StateError)
		m.logger.Errorf("[Plugin] Plugin process exited unexpectedly: %s", pluginID)
	})

	// P2-1：致命崩溃（exit code 2）→ 有限次指数退避自动重启（5s/15s/30s）。
	// 期间 UI 的「重启插件」入口保持可用（人工优先于自动调度）。
	remote.SetOnCrash(m.handlePluginCrashExit)

	if err := m.registry.Register(remote, info); err != nil {
		return fmt.Errorf("register remote plugin: %w", err)
	}

	m.logger.Infof("[Plugin] Remote plugin registered: %s v%s (isolated)", info.Name, info.Version)
	return nil
}
