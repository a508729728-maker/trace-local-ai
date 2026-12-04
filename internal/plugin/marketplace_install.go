package plugin

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/config"
	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
)

// InstallFromMarketplace 从云端商城安装插件
// 完整流程：下载 → 验签 → 解压 → 注册 → 加载
// authToken: 用户在商城的认证令牌
// pluginID: 要安装的插件 ID
// variant: 分发包变体（full/lite；空串等价 full）
func (m *Manager) InstallFromMarketplace(authToken string, pluginID string, variant string) error {
	return m.installFromMarketplace(authToken, pluginID, variant, false)
}

// UpgradeFromStore 从商城升级已安装插件（自动读取持久化的商城 token）
// 供前端"升级"入口调用，与 InstallFromStore 对称。
func (m *Manager) UpgradeFromStore(pluginID string, variant string) error {
	if m.marketplaceClientOrNil() == nil {
		return fmt.Errorf("云端商城未配置，无法升级云端插件")
	}
	token := m.getStoreTokenAutoRefresh()
	return m.installFromMarketplace(token, pluginID, variant, true)
}

// installFromMarketplace 安装或升级插件
// forceUpgrade=true 时允许覆盖已安装插件（升级场景）
func (m *Manager) installFromMarketplace(authToken string, pluginID string, variant string, forceUpgrade bool) (retErr error) {
	// D-BIZ-001 并发锁：安装/升级涉及注册表变更、目录原子替换、进程启停等全局操作，
	// 并发进入同一流程（同插件重复点击、不同插件同时安装）会产生竞态。
	// 全局互斥 + TryLock：在途即拒绝并返回用户可读提示，前端可直接展示。
	if !m.installMu.TryLock() {
		return pkgerrors.NewUserFacing(fmt.Errorf("已有插件正在安装或升级，请稍候再试"))
	}
	defer m.installMu.Unlock()

	// SEC-005：pluginID 来自商城响应/前端入参，后续会拼进 plugins 目录。
	// 必须在任何下载/落盘副作用之前套用与本地导入相同的 ID 白名单，阻断目录穿越。
	if err := validatePluginID(pluginID); err != nil {
		return pkgerrors.NewUserFacing(err)
	}

	client := m.marketplaceClientOrNil()
	if client == nil {
		return pkgerrors.NewUserFacing(fmt.Errorf("商城客户端未配置，请先设置商城地址"))
	}
	variant = normalizeVariant(variant)

	mode := "install"
	if forceUpgrade {
		mode = "upgrade"
	}

	// 错误码翻译层：链路内产生的技术错误（下载/验签/解压/注册/加载等，含 RPC EOF、standalone 失败等）
	// 一律不直接暴露给用户——详细技术堆栈只写日志，返回前端的统一为错误码对应的用户可读消息。
	// 已通过 NewUserFacing 标记的可读业务错误（如登录、许可证提示）保持原样透传。
	// upgradeUnregistered：升级流程注销旧注册后置位；此后任一步失败时 defer 尽力
	// 恢复注册，避免插件从列表中消失（与本地导入升级的恢复策略一致）。
	var upgradeUnregistered, upgradeOldEnabled bool
	defer func() {
		if retErr != nil && upgradeUnregistered {
			m.restoreUpgradeRegistration(pluginID, upgradeOldEnabled)
		}
		if retErr != nil && !pkgerrors.IsUserFacing(retErr) {
			m.logger.Errorf("[Marketplace] %s failed for plugin %s (technical detail): %+v", mode, pluginID, retErr)
			code := pkgerrors.ErrPluginInstallFail
			if forceUpgrade {
				code = pkgerrors.ErrPluginUpgradeFail
			}
			retErr = pkgerrors.WrapWithCode(fmt.Errorf("%s", pkgerrors.ErrorMessage(code)), code)
		}
		if retErr != nil {
			m.emitInstallProgress(InstallProgress{PluginID: pluginID, Variant: variant, Stage: "failed", Percent: -1, Message: retErr.Error()})
		}
	}()

	m.logger.Infof("[Marketplace] Starting %s: plugin=%s", mode, pluginID)
	m.emitInstallProgress(InstallProgress{PluginID: pluginID, Variant: variant, Stage: "download", Percent: 0})

	// 1. 已安装检查：非升级场景直接跳过；升级场景先记录旧注册状态，
	// 停止旧进程/注销动作延后到下载验签与 SDK 协商通过后执行（P3-9c），
	// 避免"下载的包不兼容"时旧插件已被停掉/注销，造成可用性中断。
	// 注意：不能以 state != StateUnloaded 作为进入条件——插件注册后未加载（StateUnloaded）时
	// 同样已在注册表中，若不注销，后续 RegisterRemotePlugin 会报 "plugin already registered"。
	var upgradeEntry *PluginEntry
	if entry, ok := m.registry.Get(pluginID); ok {
		if !forceUpgrade {
			m.logger.Infof("[Marketplace] Plugin %s already installed, skipping", pluginID)
			return nil
		}
		oldVersion := ""
		if entry.Info != nil {
			oldVersion = entry.Info.Version
		}
		upgradeEntry = entry
		m.logger.Infof("[Marketplace] Upgrading plugin %s (old version: %s)", pluginID, oldVersion)
	}

	// 2. 创建临时下载目录
	downloadDir := filepath.Join(m.marketplaceCacheDirOrDefault(), "downloads")
	if err := os.MkdirAll(downloadDir, 0755); err != nil {
		return fmt.Errorf("创建下载目录失败: %w", err)
	}

	// 3. 从商城下载插件包（下载前已按商城元数据完成首轮 SDK 协商，见 DownloadPlugin）
	// 下载占总进度 5%–55%，按百分比变化节流推送，避免每次 Read 都发事件
	lastPct := -1
	result, err := client.DownloadPlugin(authToken, pluginID, variant, downloadDir, func(read, total int64) {
		if total <= 0 {
			return
		}
		pct := 5 + int(read*50/total)
		if pct > 55 {
			pct = 55
		}
		if pct == lastPct {
			return
		}
		lastPct = pct
		m.emitInstallProgress(InstallProgress{PluginID: pluginID, Variant: variant, Stage: "download", Percent: pct})
	})
	if err != nil {
		return fmt.Errorf("下载插件失败: %w", err)
	}
	defer client.CleanupDownload(result.ZipPath)
	m.emitInstallProgress(InstallProgress{PluginID: pluginID, Variant: variant, Stage: "verify", Percent: 58})

	// 4. 验证 Ed25519 签名
	if err := client.VerifySignature(result.ZipPath, result.Signature); err != nil {
		return fmt.Errorf("签名验证失败: %w", err)
	}
	m.logger.Infof("[Marketplace] Signature verified for %s v%s", pluginID, result.Version)

	// 4.1 P3-9c：第二道 SDK 协商——zip 内置 plugin.json 声明的 min_sdk_version 为权威校验
	//（商城元数据可能缺失或滞后，以插件包自身声明为准）。不兼容即拒绝；
	// 此步仍在停止/注销旧插件之前，失败可安全中止，已安装旧版本不受影响。
	var manifestID string
	if manifest, merr := readLocalZipManifest(result.ZipPath); merr != nil {
		// plugin.json 缺失由步骤 7 的自动生成流程兜底，此处仅记录日志，不阻断安装
		m.logger.Warnf("[Marketplace] SDK negotiation: cannot read plugin.json from zip for %s: %v", pluginID, merr)
	} else {
		manifestID = manifest.ID
		if merr = checkPluginSDKCompatibility(manifest.MinSDKVersion); merr != nil {
			return merr
		}
		// 4.11 变体互斥兜底（覆盖商城安装与升级两个入口）：全量版与轻量版只能二选一。
		// 以包内声明（或 zip 内全量资产探测）为准，按工厂 id / 插件名定位已安装条目——
		// 商城行 id 与本地注册键不一致、或在另一变体行点安装/升级时同样能拦住。
		targetVariant := variant
		if manifest.variantDeclared || manifest.hasFullAssets {
			targetVariant = manifest.effectiveVariant()
		}
		if err := m.checkVariantConflictAgainst(m.findInstalledEntry(manifestID, result.PluginInfo.Name), targetVariant); err != nil {
			return err
		}
	}

	// 4.15 升级目标归一化：商城行 id（云端 DB 数字 id，如 2）可能与已安装插件的注册键
	//（工厂 id，如 vector）不一致。此时按商城 id 查注册表未命中，升级会退化为"二次安装"：
	// 旧条目不注销（保持运行中）、新包解压到 plugins/<商城id> 并注册第二个键，
	// 插件列表出现两个同名条目（旧条目运行中、新条目已加载）。
	// 解析顺序：zip manifest 工厂 id（来自插件包自身，最可靠）→ 内置目录名称映射
	//（与 fetchCloudCatalog 已安装判定同源）；命中即以旧注册键为升级目标，
	// 后续注销/解压目录/加载/归档随之对齐。
	if forceUpgrade && upgradeEntry == nil {
		if manifestID != "" && manifestID != pluginID {
			if entry, ok := m.registry.Get(manifestID); ok {
				resolvedID := entry.Plugin.ID()
				m.logger.Infof("[Marketplace] Resolved upgrade target: store id %s -> registered key %s", pluginID, resolvedID)
				pluginID = resolvedID
				upgradeEntry = entry
			}
		}
		if upgradeEntry == nil && result.PluginInfo.Name != "" {
			for i := range builtinCatalog {
				if builtinCatalog[i].Name != result.PluginInfo.Name {
					continue
				}
				if entry, ok := m.registry.Get(builtinCatalog[i].ID); ok {
					resolvedID := entry.Plugin.ID()
					m.logger.Infof("[Marketplace] Resolved upgrade target by catalog name: store id %s -> registered key %s", pluginID, resolvedID)
					pluginID = resolvedID
					upgradeEntry = entry
				}
				break
			}
		}
	}

	// 4.15 升级前置完整性校验：逐条目读流校验 zip CRC（不落盘，与本地导入升级一致）。
	// 验签只校验签名文件与包的对应关系，包内条目 CRC 损坏不会被验签发现；
	// 若不在注销前拦截，解压阶段才发现损坏时旧插件已注销，插件列表变空。
	// 校验失败直接取消升级，旧版本原地保留可用。
	if upgradeEntry != nil {
		if err := verifyZipCRC(result.ZipPath); err != nil {
			m.logger.Warnf("[Marketplace] zip CRC verify failed for %s: %v", filepath.Base(result.ZipPath), err)
			return pkgerrors.NewUserFacing(fmt.Errorf("升级包完整性校验失败，已取消升级（旧版本未受影响），可重新获取升级包后重试"))
		}
	}

	// 4.2 升级场景：SDK 协商通过后，再停止旧进程并注销旧注册。
	// 破坏性步骤起点：此后任一步失败都必须尽力恢复旧注册（见函数头部 defer），
	// 否则插件从列表中消失（2026-11 智能工坊 v0.3.46 导入事故的同源缺陷）。
	if upgradeEntry != nil {
		if upgradeEntry.Info != nil {
			upgradeOldEnabled = upgradeEntry.Info.Enabled
		}
		// 停止旧进程，确保文件句柄释放，原子替换不报 Access denied
		if upgradeEntry.State == StateRunning {
			if err := m.StopLoadedPlugin(pluginID); err != nil {
				m.logger.Warnf("[Marketplace] Failed to stop plugin %s during upgrade: %v", pluginID, err)
			}
		}
		// 释放插件上下文持有的日志文件句柄：entry.Ctx 的 logger 持续占用
		// plugins/<id>/runtime_cache/logs 下的日志文件，不释放则 rename 插件目录必然 Access denied，
		// 且 renameDirRetry 对"句柄未释放"场景无效（重试不会让句柄消失）。
		m.releasePluginContext(pluginID)
		// 注销旧实例的 hooks：StopLoadedPlugin 按设计不注销 hooks（保留给重启场景），
		// 但升级会销毁旧 RemotePlugin 实例并注册新实例——若旧 handler 残留，TriggerHook
		// 链式分发会先命中僵尸 handler（报 plugin not running），其错误 JSON 还会被当作
		// params 传给新实例，导致新实例收到垃圾参数（表现为升级后所有 hook 调用失效）。
		m.hookManager.UnregisterPluginHooks(pluginID)
		// 注销旧注册（registry.Register 不允许重复注册，StateUnloaded 插件同样必须注销）
		if err := m.registry.Unregister(pluginID); err != nil {
			m.logger.Warnf("[Marketplace] Failed to unregister plugin %s during upgrade: %v", pluginID, err)
		}
		upgradeUnregistered = true
	}

	// 5. 原子性解压到插件目录（先解压到 .tmp，校验通过后 mv）
	// P2-2：降级为原地覆盖时 extractWarning 非空，安装成功后回传 UI 提示"无回滚点"
	m.emitInstallProgress(InstallProgress{PluginID: pluginID, Variant: variant, Stage: "extract", Percent: 65})
	pluginDir := filepath.Join(m.configManager.pluginsDir, pluginID)
	extractWarning, err := client.ExtractPluginAtomic(result.ZipPath, pluginDir)
	if err != nil {
		return fmt.Errorf("解压插件失败: %w", err)
	}

	// 5.1 升级场景：ExtractPluginAtomic 会把旧目录备份为 .bak 并原子替换。
	// 新包通常不含 model/plugin_config/runtime_cache 等用户数据，需从 .bak 迁移回来，避免升级丢失模型与配置。
	if forceUpgrade {
		if err := m.restorePluginUserData(pluginID); err != nil {
			return fmt.Errorf("升级后迁移用户数据失败: %w", err)
		}
	}

	// 6. 确保插件目录结构（model, plugin_config, runtime_cache/logs）
	m.ensurePluginDirs(pluginID)

	// 7. 检查 plugin.json 是否存在（商城可能已包含在 zip 中）
	// 如果不存在，根据商城信息自动生成
	cfg, err := m.configManager.LoadConfig(pluginID)
	if err != nil || cfg == nil {
		// 自动生成 plugin.json
		cfg = &PluginConfigFile{
			ID:          pluginID,
			Name:        result.PluginInfo.Name,
			Version:     result.Version,
			Description: result.PluginInfo.Description,
			Author:      result.PluginInfo.Author,
			Category:    result.PluginInfo.Category,
			Enabled:     false, // 规范：安装后默认不启用
			Config:      make(map[string]interface{}),
			Variant:     variant,
		}
		if err := m.configManager.Save(cfg); err != nil {
			return fmt.Errorf("保存插件配置失败: %w", err)
		}
		m.logger.Infof("[Marketplace] Created plugin.json for %s", pluginID)
	} else {
		// 商城包内置 plugin.json 的内部 id（如 preview）可能与商城行 id（如 2）不一致，
		// 统一以商城 id 作为桌面端注册键，保证 注册/目录/加载/卸载 一致（二进制经 manifest binary 字段定位）
		if cfg.ID != pluginID {
			m.logger.Infof("[Marketplace] Aligning plugin internal id %q to store id %s", cfg.ID, pluginID)
			cfg.InternalID = cfg.ID // 保留工厂 id：子进程 host 依据 internal_id 查找插件工厂
			cfg.ID = pluginID
			// 持久化对齐后的 plugin.json：保证重启后 discoverPlugins 能按商城 id 重新发现插件
			if saveErr := m.configManager.Save(cfg); saveErr != nil {
				m.logger.Warnf("[Marketplace] Failed to persist aligned config for %s: %v", pluginID, saveErr)
			}
		}
		// 变体归属：以包内 plugin.json 声明为准（它决定包内是否真带模型），
		// 包内未声明时回填本次安装的变体，供商城「已安装变体」判定与互斥检查。
		if cfg.Variant == "" {
			cfg.Variant = variant
			if saveErr := m.configManager.Save(cfg); saveErr != nil {
				m.logger.Warnf("[Marketplace] Failed to persist variant for %s: %v", pluginID, saveErr)
			}
		} else if normalizeVariant(cfg.Variant) != variant {
			m.logger.Warnf("[Marketplace] Plugin %s package variant %q != requested %q, using package declaration",
				pluginID, cfg.Variant, variant)
		}
	}

	// 7.1 安装后版本校验：以包内 plugin.json 的实际版本为准，与商城元数据比对。
	// 商城的灰度发布、缓存或漏打包都可能让"商城版本 ≠ 包内版本"（历史问题：
	// 商城标 0.2.20、包内仍是 0.2.10，用户升级后看到成功提示但实际还是旧版本，
	// 且后续版本比对永远判定"可升级"，形成反复升级的死循环）。
	// 此处不阻断安装（包已是有效的新内容），但必须告警并让前端看到真实结果。
	actualVersion := cfg.Version
	if actualVersion == "" {
		actualVersion = result.Version
	}
	var versionMismatch string
	if result.Version != "" && actualVersion != result.Version {
		m.logger.Warnf("[Marketplace] Plugin %s package version %q != store version %q, package may not have been repackaged", pluginID, actualVersion, result.Version)
		versionMismatch = fmt.Sprintf("安装包内实际版本为 v%s，与商城标记的 v%s 不一致（安装包可能未重新打包），请联系插件作者更新", actualVersion, result.Version)
	}

	// 8. 注册（应用型→AppPlugin 窗口进程；服务型→RemotePlugin 隔离进程）
	m.emitInstallProgress(InstallProgress{PluginID: pluginID, Variant: variant, Stage: "register", Percent: 80})
	if err := m.registerPluginByType(m.configManager.pluginsDir, cfg); err != nil {
		return fmt.Errorf("注册插件失败: %w", err)
	}

	// 9. 加载插件（Init + RegisterHooks，不自动启动）
	m.emitInstallProgress(InstallProgress{PluginID: pluginID, Variant: variant, Stage: "load", Percent: 90})
	if err := m.LoadPlugin(pluginID); err != nil {
		m.logger.Warnf("[Marketplace] Plugin %s installed but failed to load: %v", pluginID, err)
		return fmt.Errorf("加载插件失败: %w", err)
	}

	// 9.5 升级场景：安装完全成功，把旧版本备份归档到回收站（保留最近 N 个供人工回滚）。
	// 仅在成功路径归档；升级中途失败（含 restore/注册/加载失败）时 .bak 保留在原位供自动回滚。
	if forceUpgrade {
		m.archivePluginBackup(pluginID)
	}

	// 9.6 清理历史重复条目：历史版本升级/安装缺陷可能让同一插件以不同注册键重复注册
	//（工厂 id 与商城 id 各一条，表现为插件列表两个同名插件）。安装/升级完全成功后，
	// 将重复条目的用户数据迁移到保留目录（仅补缺失项），再注销并删除其目录，
	// 使插件列表自愈为单条目。仅清理可证实同源（注册键/内部工厂 id 命中）的条目。
	// 安装场景同样执行（非升级限定）：历史版本安装未清理的旧工厂 id 键（如 "vector"）
	// 会在商城键（如 "4"）注册后残留，导致状态查询走旧键、钩子路由走新键。
	m.cleanupDuplicateRegistrations(manifestID, pluginID)

	// 9.7 安装/升级后的启动策略（人机分离，D4/D8）：
	//   - 全新安装：只加载不启动，由用户显式点「启动」——安装不产生运行意图；
	//   - 升级：保留既有运行意图，仅当 enabled && intent==running && !blocked 时恢复一次。
	// 来源为「更新恢复」（机器来源）：只恢复既有意图，不触发全量重建。
	// 后台异步执行：模型加载耗时数秒到数十秒，不阻塞安装完成进度回报；失败仅告警。
	restoreBlocked, _ := m.isPluginBlocked(pluginID)
	if cfg.UIMode != "window" && forceUpgrade && upgradeOldEnabled &&
		m.getRunningIntent(pluginID) == config.IntentRunning && !restoreBlocked {
		go func() {
			if err := m.StartLoadedPluginWithSource(pluginID, StartSourceUpdateRestore); err != nil {
				if pkgerrors.GetCode(err) == pkgerrors.ErrVectorNeedsConfig {
					m.suppressMachineStart(pluginID, "")
				}
				m.logger.Warnf("[Marketplace] %s restore-start after upgrade failed: %v", pluginID, err)
			}
		}()
	}

	// P2-2：把"原地覆盖、无 .bak 回滚点"的降级结果、版本不一致结果一并回传 UI
	//（安装完全成功后才记录，避免中途失败留下误导性提示）
	warnings := make([]string, 0, 2)
	if extractWarning != "" {
		warnings = append(warnings, extractWarning)
	}
	if versionMismatch != "" {
		warnings = append(warnings, versionMismatch)
	}
	if len(warnings) > 0 {
		m.setInstallWarning(pluginID, strings.Join(warnings, "；"))
	}

	m.logger.Infof("[Marketplace] Plugin %s v%s installed successfully (store version: %s, fresh install stays loaded until user starts)", pluginID, actualVersion, result.Version)
	m.emitInstallProgress(InstallProgress{PluginID: pluginID, Variant: variant, Stage: "done", Percent: 100})
	return nil
}
