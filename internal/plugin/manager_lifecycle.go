package plugin

import (
	"fmt"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/config"
	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
)

// errNotInstalled 插件不在注册表中 → 统一返回"未安装"用户错误（10105）。
// pluginID 仅入日志用于定位；用户消息保持码表静态文本，供前端匹配还原错误码
func (m *Manager) errNotInstalled(pluginID string) error {
	// 用户对未安装/未注册插件执行停止/卸载等操作属正常拒绝（10105），Warn 足够
	m.logger.Warnf("[Plugin] Plugin not found in registry: %s", pluginID)
	code := pkgerrors.ErrPluginNotInstalled
	return pkgerrors.WrapWithCode(fmt.Errorf("%s", pkgerrors.ErrorMessage(code)), code)
}

// manager.go P3-8 拆分: 插件加载/启动/停止/卸载/启用/禁用生命周期
// LoadPlugin 加载插件（Init + RegisterHooks），不自动启动，供用户配置后显式启动
// 内置插件同进程运行，recover 保护防止插件 panic 影响主程序
func (m *Manager) LoadPlugin(pluginID string) (err error) {
	// 统一错误码翻译层（对齐 installFromMarketplace 样板）：与 recover 合并为单个 defer，
	// 保证 panic 场景先捕获赋值、再翻译；已显式带码（如 10105 未安装）与 NewUserFacing
	// 可读业务错误保持原样，其余技术错误（init 失败等）收敛为 10111 用户消息
	defer func() {
		if r := recover(); r != nil {
			m.logger.Errorf("[Plugin] Panic in LoadPlugin %s: %v", pluginID, r)
			m.registry.SetState(pluginID, StateError)
			err = fmt.Errorf("plugin %s panicked during load: %v", pluginID, r)
		}
		if err != nil && !pkgerrors.HasExplicitCode(err) && !pkgerrors.IsUserFacing(err) {
			m.logger.Errorf("[Plugin] LoadPlugin %s failed (technical detail): %v", pluginID, err)
			code := pkgerrors.ErrPluginLoadFail
			err = pkgerrors.WrapWithCode(fmt.Errorf("%s", pkgerrors.ErrorMessage(code)), code)
		}
	}()

	pluginID = m.resolvePluginID(pluginID)

	entry, ok := m.registry.Get(pluginID)
	if !ok {
		return m.errNotInstalled(pluginID)
	}

	if entry.State == StateLoaded || entry.State == StateRunning || entry.State == StateStopped {
		return nil
	}

	// P2-1：孤儿进程守卫——注册表状态为 Error/Unloaded 但底层子进程仍标记运行（如上次重启/熔断残留），
	// 先清理再加载，防止双进程/僵尸进程抢占端口与句柄。
	if rp, ok := entry.Plugin.(*RemotePlugin); ok && rp.IsRunningFlag() {
		m.logger.Warnf("[Plugin] %s: process still marked running (state=%s), stopping before reload (orphan guard)",
			pluginID, entry.State.String())
		if stopErr := rp.Stop(); stopErr != nil {
			m.logger.Warnf("[Plugin] %s: orphan process stop failed: %v", pluginID, stopErr)
		}
		m.hookManager.UnregisterPluginHooks(pluginID)
	}

	config, ok := m.configManager.GetConfig(pluginID)
	if !ok {
		config = &PluginConfigFile{
			ID:     pluginID,
			Config: make(map[string]interface{}),
		}
	}

	m.ensurePluginDirs(pluginID)

	// 创建插件上下文：使用插件专属日志目录（插件日志与主程序日志分离）
	// 若已有旧上下文，先关闭其日志文件句柄，避免重复加载时句柄泄漏（Windows 文件锁）
	if old := m.registry.TakeCtx(pluginID); old != nil {
		old.Close()
	}
	pluginCtx := NewPluginContext(m.configManager.pluginsDir, pluginID, m)
	m.registry.SetCtx(pluginID, pluginCtx)

	if err := entry.Plugin.Init(pluginCtx, config.Config); err != nil {
		m.registry.SetState(pluginID, StateError)
		return fmt.Errorf("init plugin %s: %w", pluginID, err)
	}

	m.registry.SetConfig(pluginID, config.Config)

	entry.Plugin.RegisterHooks(m.hookManager)
	m.registry.SetState(pluginID, StateLoaded)

	m.logger.Infof("[Plugin] Plugin loaded (config ready): %s", pluginID)
	return nil
}

// StartLoadedPlugin 启动已加载的插件（默认按用户来源，保持既有调用方语义）。
// 机器来源（应用启动恢复 / 崩溃自愈 / 钩子自愈 / 更新恢复）必须改用
// StartLoadedPluginWithSource 显式声明来源，以免触发全量重建类副作用。
func (m *Manager) StartLoadedPlugin(pluginID string) error {
	return m.StartLoadedPluginWithSource(pluginID, StartSourceUserStart)
}

// StartLoadedPluginWithSource 启动已加载的插件（调用 Start，进入运行状态），并声明启动来源。
// 内置插件同进程运行，recover 保护防止插件 panic 影响主程序
func (m *Manager) StartLoadedPluginWithSource(pluginID string, source StartSource) (err error) {
	// 统一错误码翻译层：技术错误（Start 失败/状态机不符/panic）收敛为 10112 用户消息
	defer func() {
		if r := recover(); r != nil {
			m.logger.Errorf("[Plugin] Panic in StartLoadedPlugin %s: %v", pluginID, r)
			m.registry.SetState(pluginID, StateError)
			err = fmt.Errorf("plugin %s panicked during start: %v", pluginID, r)
		}
		if err != nil && !pkgerrors.HasExplicitCode(err) && !pkgerrors.IsUserFacing(err) {
			m.logger.Errorf("[Plugin] StartLoadedPlugin %s failed (technical detail): %v", pluginID, err)
			code := pkgerrors.ErrPluginStartFail
			err = pkgerrors.WrapWithCode(fmt.Errorf("%s", pkgerrors.ErrorMessage(code)), code)
		}
	}()

	pluginID = m.resolvePluginID(pluginID)

	entry, ok := m.registry.Get(pluginID)
	if !ok {
		return m.errNotInstalled(pluginID)
	}

	// 启动窗口标记：覆盖 LoadPlugin（子进程初始化）+ Start（大模型加载）全过程。
	// 该窗口内注册表状态仍是 loaded，QuickCheck 若直接拒绝，会让「插件刚启动
	// 20 秒内」的搜索请求全部失败；有标记时改为短暂等待就绪（waitPluginStartup）。
	m.beginPluginStartup(pluginID)
	defer m.endPluginStartup(pluginID)

	if entry.State == StateRunning {
		return nil
	}

	// 允许从 error/unloaded 状态重新加载并启动
	// （StateStopped 为用户手动停止：不强制重载，由下方 NeedsReinit 检测到
	// 停止后连接失效时再走卸载重载，保持与「loaded 但连接失效」同一处理路径）
	needsReload := entry.State == StateError || entry.State == StateUnloaded

	// 已加载但底层连接失效（子进程静默死亡后仅做过 Stop 清理，RPC client 已置 nil）：
	// 直接 Start 会报 "plugin not initialized"，需先卸载再重载重建进程与连接。
	// 注意 LoadPlugin 对 loaded 态幂等直返，必须先 UnloadPlugin 才能触发真正的重载
	if !needsReload {
		if rp, ok := entry.Plugin.(*RemotePlugin); ok && rp.NeedsReinit() {
			m.logger.Warnf("[Plugin] Plugin %s in loaded state but connection lost, unloading before reload", pluginID)
			if unloadErr := m.UnloadPlugin(pluginID); unloadErr != nil {
				m.logger.Warnf("[Plugin] Unload stale plugin %s failed (continuing reload): %v", pluginID, unloadErr)
			}
			needsReload = true
		}
	}

	if needsReload {
		m.logger.Infof("[Plugin] Plugin %s is in %s state, reloading before start", pluginID, entry.State.String())
		if loadErr := m.LoadPlugin(pluginID); loadErr != nil {
			// LoadPlugin 已完成错误码翻译（10111），此处仅记录上下文后透传，避免包装破坏静态消息
			m.logger.Errorf("[Plugin] Reload plugin %s (was %s) failed: %v", pluginID, entry.State.String(), loadErr)
			return loadErr
		}
		// 重新获取 entry（LoadPlugin 可能更新了注册表）
		entry, ok = m.registry.Get(pluginID)
		if !ok {
			return fmt.Errorf("plugin %s disappeared after reload", pluginID)
		}
	}

	if entry.State != StateLoaded && entry.State != StateStopped {
		return fmt.Errorf("plugin %s is not in loaded state (current: %s), call LoadPlugin first", pluginID, entry.State.String())
	}

	if err := m.startPluginInstanceWithSource(entry.Plugin, source); err != nil {
		if pkgerrors.GetCode(err) == pkgerrors.ErrVectorNeedsConfig {
			// 待配置不是故障（INV-5）：保持 loaded（进程存活、管理 RPC 可用），
			// 不置 error、不计熔断；由调用方按「人 / 机器」决定是否落 blocked。
			m.logger.Warnf("[Plugin] %s needs config before start (source=%s): %v", pluginID, source, err)
			return err
		}
		m.registry.SetState(pluginID, StateError)
		return fmt.Errorf("start plugin %s: %w", pluginID, err)
	}

	m.registry.SetState(pluginID, StateRunning)
	// Start 成功即证明插件可用：立刻刷新心跳，避免「刚启动完成但历史心跳已过期、
	// 巡检尚未采样」的瞬间被 QuickCheck 误判为不存活而拒绝首批搜索请求。
	m.updateHeartbeat(pluginID)

	// 启动成功 → 解除熔断冷却（人工操作优先于系统自动化调度）：
	// 插件已能成功 Start 即证明健康；若不清除，「重新加载」拉起的插件显示运行中，
	// 调用却仍被冷却期拦截（2026-10-21 状态矛盾事故）。无熔断记录时为幂等空操作。
	// 调用方（巡检/崩溃自愈）仅在非熔断时才会走到这里，提前清除不影响其语义。
	m.ResetCircuit(pluginID)

	// 持久化启用状态：用户手动启动插件后，标记为已启用，确保重启后自动加载
	entry.Info.Enabled = true
	if cfg, cfgOk := m.configManager.GetConfig(pluginID); cfgOk {
		cfg.Enabled = true
		if saveErr := m.configManager.Save(cfg); saveErr != nil {
			m.logger.Warnf("[Plugin] Failed to persist enabled state for %s: %v", pluginID, saveErr)
		}
	}
	// 同步更新 app_config.json（全局配置为权威数据源，LoadAll 时会覆盖 plugin.json）
	m.configManager.SetPluginEnabled(pluginID, true)

	m.logger.Infof("[Plugin] Plugin started and running: %s", pluginID)
	// 启动完成回调（由内核注入）：用于同步全局资源模式等跨插件状态
	m.notifyPluginStarted(pluginID)
	return nil
}

// StopLoadedPlugin 停止运行中的插件（保留已加载状态，不注销 hooks）
// 内置插件同进程运行，recover 保护防止插件 panic 影响主程序
func (m *Manager) StopLoadedPlugin(pluginID string) (err error) {
	// 统一错误码翻译层：技术错误（Stop 失败/panic）收敛为 10113 用户消息
	defer func() {
		if r := recover(); r != nil {
			m.logger.Errorf("[Plugin] Panic in StopLoadedPlugin %s: %v", pluginID, r)
			m.registry.SetState(pluginID, StateError)
			err = fmt.Errorf("plugin %s panicked during stop: %v", pluginID, r)
		}
		if err != nil && !pkgerrors.HasExplicitCode(err) && !pkgerrors.IsUserFacing(err) {
			m.logger.Errorf("[Plugin] StopLoadedPlugin %s failed (technical detail): %v", pluginID, err)
			code := pkgerrors.ErrPluginStopFail
			err = pkgerrors.WrapWithCode(fmt.Errorf("%s", pkgerrors.ErrorMessage(code)), code)
		}
	}()

	pluginID = m.resolvePluginID(pluginID)

	entry, ok := m.registry.Get(pluginID)
	if !ok {
		return m.errNotInstalled(pluginID)
	}

	if entry.State != StateRunning {
		// 幂等停止：未运行的插件视为已停止，直接成功。
		// 用户意图是「让它停下来」，目标状态已达成即成功——
		// 否则重启流程（先停后启）对未运行插件会在第一步报错，导致重启按钮失效。
		m.logger.Infof("[Plugin] Plugin %s already stopped (state=%s), nothing to do", pluginID, entry.State.String())
		return nil
	}

	if err := entry.Plugin.Stop(); err != nil {
		m.registry.SetState(pluginID, StateError)
		return fmt.Errorf("stop plugin %s: %w", pluginID, err)
	}

	m.registry.SetState(pluginID, StateLoaded)

	// 注意：停止（临时暂停）不持久化 enabled=false。
	// enabled 状态反映用户对「是否启用该插件」的意图，持久化在 StartLoadedPlugin/EnablePlugin 中写入；
	// 若在此置 false，用户手动停止后重启应用插件将不再自动启动，导致「智能工坊启动后不工作」。
	// 用户如需彻底禁用，应走 DisablePlugin（卸载 + 持久化禁用）。
	m.logger.Infof("[Plugin] Plugin stopped (config retained): %s", pluginID)
	return nil
}

// UnloadPlugin 卸载插件（停止并注销 hooks）
// 内置插件同进程运行，recover 保护防止插件 panic 影响主程序
func (m *Manager) UnloadPlugin(pluginID string) (err error) {
	// 统一错误码翻译层：panic 场景收敛为 10113 用户消息（卸载含停止语义；
	// Stop 失败按幂等卸载设计仅记日志，不触发翻译）
	defer func() {
		if r := recover(); r != nil {
			m.logger.Errorf("[Plugin] Panic in UnloadPlugin %s: %v", pluginID, r)
			m.registry.SetState(pluginID, StateError)
			err = fmt.Errorf("plugin %s panicked during unload: %v", pluginID, r)
		}
		if err != nil && !pkgerrors.HasExplicitCode(err) && !pkgerrors.IsUserFacing(err) {
			m.logger.Errorf("[Plugin] UnloadPlugin %s failed (technical detail): %v", pluginID, err)
			code := pkgerrors.ErrPluginStopFail
			err = pkgerrors.WrapWithCode(fmt.Errorf("%s", pkgerrors.ErrorMessage(code)), code)
		}
	}()

	pluginID = m.resolvePluginID(pluginID)

	entry, ok := m.registry.Get(pluginID)
	if !ok {
		return m.errNotInstalled(pluginID)
	}

	if entry.State == StateRunning {
		m.logger.Infof("[Plugin] Stopping plugin: %s", pluginID)
	} else {
		// P1-8：非 Running 状态（Loaded/Error 等）下子进程/连接可能残留，
		// 同样调用幂等 Stop()（cancel ctx + 关闭 RPC + 杀进程树）清理孤儿进程
		m.logger.Infof("[Plugin] Cleaning up plugin (state=%s): %s", entry.State, pluginID)
	}
	if err := entry.Plugin.Stop(); err != nil {
		// 与 registry.Stop 同口径："未安装"是升级/重装前的幂等清理，不是故障
		if pkgerrors.GetCode(err) == pkgerrors.ErrPluginNotInstalled {
			m.logger.Infof("[Plugin] Plugin %s already uninstalled, stop cleanup skipped: %v", pluginID, err)
		} else {
			m.logger.Errorf("[Plugin] Failed to stop plugin %s: %v", pluginID, err)
		}
	} else {
		m.logger.Infof("[Plugin] Plugin %s stopped successfully", pluginID)
	}

	m.hookManager.UnregisterPluginHooks(pluginID)

	// 卸载清理联动：清除该插件推送到主程序 FTS 的全部搜索数据（plugin_items_fts），
	// 防止卸载/停用后数据残留、全局搜索出现"幽灵条目"。
	// 必须用工厂 id（InternalID，如 "nav"）对齐推送侧 source——registry 权威键在
	// 商城安装场景是商店行 id，与推送 source 不一致。清理失败仅记日志，不阻断卸载
	//（插件重新启用后会重新推送，残留随之覆盖；用户关闭同步时插件端也会主动清理）。
	if entry.Info != nil && entry.Info.InternalID != "" {
		if sink := m.pluginSearchSinkHandler(); sink != nil {
			if err := sink.ClearPluginItems(entry.Info.InternalID); err != nil {
				m.logger.Warnf("[Plugin] Failed to clear pushed search items for %s: %v", entry.Info.InternalID, err)
			}
		}
		// P3 起搜索投影在 app.db，卸载时同步清理，避免残留条目。
		if pd := m.pluginDataHandler(); pd != nil {
			if err := pd.ClearPluginSearchItems(entry.Info.InternalID); err != nil {
				m.logger.Warnf("[Plugin] Failed to clear app.db search items for %s: %v", entry.Info.InternalID, err)
			}
		}
	}

	m.registry.SetState(pluginID, StateUnloaded)

	// 释放插件上下文持有的日志文件句柄（Windows 文件锁修复）
	if old := m.registry.TakeCtx(pluginID); old != nil {
		old.Close()
	}

	m.logger.Infof("[Plugin] Plugin unloaded: %s", pluginID)
	return nil
}

// EnablePlugin 启用插件（加载 + 启动）
func (m *Manager) EnablePlugin(pluginID string) error {
	pluginID = m.resolvePluginID(pluginID)

	// P2-1：人工启用优先于自动调度——立即作废在途崩溃自愈任务并给一次全新计数
	m.cancelCrashRestart(pluginID)
	// 用户启用 = 明确的启动意图（先写意图、后校验）：清除 blocked / 机器临时抑制
	m.persistRunningIntent(pluginID, config.IntentRunning)
	m.persistPluginBlocked(pluginID, false, "")
	m.clearMachineSuppress(pluginID)
	// 用户启用 = 启动意图：清除手动停止标记，恢复 Patrol/HookRecovery 自愈语义
	//（否则陈旧标记会让后续崩溃自愈永久静默）
	m.setUserManualStopped(pluginID, false)

	// 熔断冷却期检查：冷却期内拒绝手动启动
	if m.isInCooldown(pluginID) {
		m.restartMu.RLock()
		cb := m.circuitBreaker[pluginID]
		m.restartMu.RUnlock()
		if cb != nil {
			remaining := cb.CooldownDuration - time.Since(cb.BrokenAt)
			// 动态剩余时间为用户可读业务信息，标记透传（前端中文直通），不进码表
			return pkgerrors.NewUserFacing(fmt.Errorf("正在自动恢复，约 %v 后即可启动",
				remaining.Truncate(time.Second)))
		}
	}

	entry, ok := m.registry.Get(pluginID)
	if !ok {
		return m.errNotInstalled(pluginID)
	}

	entry.Info.Enabled = true

	if err := m.LoadPlugin(pluginID); err != nil {
		entry.Info.Enabled = false
		return err
	}

	if err := m.StartLoadedPluginWithSource(pluginID, StartSourceUserEnable); err != nil {
		entry.Info.Enabled = false
		if pkgerrors.GetCode(err) == pkgerrors.ErrVectorNeedsConfig {
			// 待配置不是故障：不卸载，保持 loaded（配置页 / 下载 / 导入 RPC 可用），
			// 落 blocked 抑制重启后自动重试；用户修好配置后需再次显式点启动。
			m.persistPluginBlocked(pluginID, true, err.Error())
			return err
		}
		m.UnloadPlugin(pluginID)
		return err
	}

	// P2-3：用户手动启用成功 → 清零重启失败计数，避免残留旧计数导致后续误熔断
	m.resetRestartCount(pluginID)

	// #1 整改：用户手动启用 = 意图运行，同步清除持久化手动停止标记（否则启用后
	// 重启会被 stale 标记拦住，插件永远起不来）
	m.persistManualStop(pluginID, false)

	if cfg, ok := m.configManager.GetConfig(pluginID); ok {
		cfg.Enabled = true
		if saveErr := m.configManager.Save(cfg); saveErr != nil {
			m.logger.Warnf("[Plugin] Failed to persist enabled state for %s: %v", pluginID, saveErr)
		}
	}

	return nil
}

// DisablePlugin 禁用插件
func (m *Manager) DisablePlugin(pluginID string) error {
	pluginID = m.resolvePluginID(pluginID)

	// P2-1：用户主动禁用时终止自动重启，避免禁用后被自愈任务重新拉起
	m.cancelCrashRestart(pluginID)
	// 清除手动停止标记：StateUnloaded 本身不受自愈拉起，但保留陈旧标记会让
	// 后续启用流程之外的状态流转被永久静默
	m.setUserManualStopped(pluginID, false)
	// #1 整改：持久化标记同步清除——禁用语义已包含"不运行"，不再残留手动停止记忆
	m.persistManualStop(pluginID, false)

	entry, ok := m.registry.Get(pluginID)
	if !ok {
		return m.errNotInstalled(pluginID)
	}

	// 禁用 = 停止 + 不卸载（规范 §4）：进程按需保留可达时的管理 RPC，
	// 生命周期落 stopped，Enabled=false，意图写 stopped（机器来源不得拉起）。
	if entry.State == StateRunning || entry.State == StateLoaded || entry.State == StateError {
		if err := m.StopLoadedPlugin(pluginID); err != nil {
			return err
		}
		m.registry.SetState(pluginID, StateStopped)
	}

	m.persistRunningIntent(pluginID, config.IntentStopped)
	m.persistPluginBlocked(pluginID, false, "")

	entry.Info.Enabled = false

	if cfg, ok := m.configManager.GetConfig(pluginID); ok {
		cfg.Enabled = false
		if saveErr := m.configManager.Save(cfg); saveErr != nil {
			m.logger.Warnf("[Plugin] Failed to persist disabled state for %s: %v", pluginID, saveErr)
		}
	}
	// 同步更新 app_config.json
	m.configManager.SetPluginEnabled(pluginID, false)

	m.logger.Infof("[Plugin] Plugin disabled: %s", pluginID)
	return nil
}
