package kernel

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/a508729728-maker/trace-local-ai/internal/audit"
	"github.com/a508729728-maker/trace-local-ai/internal/config"
	"github.com/a508729728-maker/trace-local-ai/internal/data"
	"github.com/a508729728-maker/trace-local-ai/internal/notification"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/repository"
	"github.com/a508729728-maker/trace-local-ai/internal/search"
	"github.com/a508729728-maker/trace-local-ai/internal/service"
	"github.com/a508729728-maker/trace-local-ai/internal/storage"
	"github.com/a508729728-maker/trace-local-ai/internal/theme"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ====== 初始化步骤（从原 InitializeMinimal 提取） ======

func (k *Kernel) initLogging(appDataRoot string) {
	logDir := filepath.Join(appDataRoot, "logs")
	k.logger = utils.NewLoggerWithDir(logDir)
	// BIZ-010: 审计写失败不再静默，统一走主日志器（audit 包内部限频，避免日志风暴）
	audit.SetErrorHandler(func(err error) { k.logger.Warnf("[Audit] %v", err) })
	k.logger.Info("Initializing kernel (v2 lifecycle)...")
}

func (k *Kernel) initDatabase(dataDir string) error {
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		k.logger.Errorf("Failed to create data directory: %v", err)
		return err
	}

	dbPath := filepath.Join(dataDir, "pebble.db")
	db, err := storage.NewPebbleDB(dbPath)
	if err != nil {
		k.logger.Errorf("Failed to initialize database: %v", err)
		return err
	}
	k.db = db
	// 4-3: 若本次打开发生了损坏自动备份，记录日志便于用户溯源
	if bp := db.GetCorruptBackupPath(); bp != "" {
		k.logger.Warnf("[Kernel] 检测到数据库损坏，原数据已自动备份至: %s（可在设置-数据库配置中查看与管理）", bp)
	}
	return nil
}

func (k *Kernel) initRepositories() {
	k.indexRepo = repository.NewIndexRepo(k.db)
	k.configRepo = repository.NewConfigRepo(k.db)
	k.searchRepo = repository.NewSearchRepo(k.db)
}

func (k *Kernel) initFTS5(dataDir string) {
	ftsDBPath := filepath.Join(dataDir, "fts_index.db")
	ftsIdx, ftsErr := search.NewFTSIndex(ftsDBPath)
	if ftsErr != nil {
		k.logger.Warnf("[Kernel] FTS5 init failed (search will use PebbleDB prefix index): %v", ftsErr)
		ftsIdx = nil
	} else {
		k.logger.Infof("[Kernel] FTS5 full-text search index initialized: %s", ftsDBPath)
	}
	k.ftsIndex = ftsIdx
}

func (k *Kernel) initServices() {
	// 大文件流水线 P0：切片正文入库服务只依赖 ChunkWriter 小接口（search.FTSIndex 实现）。
	// FTS5 初始化失败时 ftsIndex 为 nil，此时不构造（避免非 nil 接口包装 nil 指针）。
	if k.ftsIndex != nil {
		k.chunkIngest = service.NewChunkIngestService(k.ftsIndex, k.logger)
	}

	k.configService = service.NewConfigService(k.configRepo)
	k.searchService = service.NewSearchService(k.searchRepo, k.configService, k.logger)
	k.searchService.SetFTSIndex(k.ftsIndex)

	// 冷热分离阶段一：文件热度服务（内存累计曝光/打开 → Pebble 批量落盘 → 热清单下发）。
	// 此处只构造不启动（启动含前缀扫描与盘符探测，放到后台初始化）。
	k.heatService = service.NewHeatService(repository.NewHeatRepo(k.db), k.configService.GetHeatConfig, k.logger)
	k.searchService.SetHeatRecorder(k.heatService)
	// 阶段三 §2.6：同覆盖度内用热度做平手裁决（热度关闭时 HeatScores 返回 nil，行为不变）
	k.searchService.SetHeatProvider(k.heatService)
	// 冷热分离用户开关：设置里打开"文件热度"后立即启用（无需重启软件）
	k.configService.SetHeatEnabler(k.heatService.Enable)
	k.indexService = service.NewIndexService(k.indexRepo, k.searchRepo, k.configService, k.logger, k.searchService)
	k.indexService.SetFTSIndex(k.ftsIndex)
	// 索引一致性巡检：Pebble 唯一真相源，FTS5/LanceDB 二级索引的最终一致性兜底
	// （启动全量巡检 + 定时巡检，补索引/清幽灵/清墓碑）
	k.reconcile = service.NewReconcileService(k.indexRepo, k.searchRepo, k.ftsIndex, k.logger)
	k.watcherService = service.NewWatcherService(k.configService, k.indexService, k.logger)
	k.previewService = service.NewPreviewService(k.logger)
	// SEC-003：预览入口与 /localmedia 共用同一路径授权口径（数据根/监听目录/已索引文件）
	k.previewService.SetPathAuthorizer(k.IsAuthorizedLocalPath)

	// AI 回复沉淀为知识库（「沉淀为 Wiki」）：插件管理器用 provider 延迟解析，
	// 因为本函数在 initPluginManager 之前执行。
	k.wikiSinkService = service.NewWikiSinkService(func() plugin.AppPluginPort {
		return k.GetPluginManager()
	}, k.logger)

	// 网址导航手动推送快照：用户触发的一次性只读副本，加载到内存供搜索合并。
	// 变更时清空搜索缓存，确保推送后立即可搜。
	k.navSiteStore = service.NewNavSiteStore(k.dataDir, k.logger)
	k.navSiteStore.Load()
	k.navSiteStore.SetOnChange(k.searchService.InvalidateSearchCache)
	k.searchService.SetNavSiteStore(k.navSiteStore)

	// 2-9: 索引数据变化（重建/更新/删除/清空）后清空搜索缓存
	k.indexService.SetCacheInvalidator(k.searchService.InvalidateSearchCache)

	// P1-5: watcher 增量变更（写/删单文件）按路径定向失效搜索缓存，保留其他查询命中
	k.watcherService.SetCacheInvalidateHook(k.searchService.InvalidateSearchCacheByPath)

	// 2-8: 注入 U盘监控，挂载/移除自动触发路径过滤与失效清理
	k.driveMonitor = service.NewDriveMonitor(k.logger, k.indexService)
	k.searchService.SetDriveMonitor(k.driveMonitor)

	// 搜索结果自愈：命中"磁盘上已不存在"的陈旧记录时（缓存目录被清理、文件被外部删除），
	// 异步走正常删除链路（墓碑 + 向量删除 + 缓存失效），不用全库扫描即可逐步清掉脏数据
	k.searchService.SetStaleResultHook(func(path string) {
		if k.watcherService == nil {
			return
		}
		if err := k.watcherService.DeleteIndexRecord(path); err != nil {
			k.logger.Debugf("[Kernel] Stale index record cleanup failed for %s: %v", path, err)
			return
		}
		k.logger.Infof("[Kernel] Stale index record cleaned on search hit: %s", path)
	})

	// 阶梯四：文件活动台账（活动快照按天落盘到 <data>/activity）+ 晨报/关联推荐服务。
	// 台账加载失败不影响启动（Load 内部只记日志）；晨报服务纯本地，FTS 未就绪时推荐自动降级为空。
	k.activityLedger = service.NewFileActivityLedger(filepath.Join(k.dataDir, "activity"), k.logger)
	k.activityLedger.Load()
	k.briefingService = service.NewBriefingService(k.activityLedger, k.ftsIndex, k.searchRepo, k.logger)
	k.briefingService.SetMonitoringProvider(func() bool {
		return k.watcherService != nil && k.watcherService.IsRunning()
	})

	// 通知中心（小铃铛 + 系统通知）：独立 data/notifications.db（非权威、可重建）。
	// 首次启动自动迁移旧 notifications.json，迁移失败不阻塞主流程。
	notifyDBPath := filepath.Join(k.dataDir, "notifications.db")
	if repo, err := notification.Open(notifyDBPath); err != nil {
		k.logger.Warnf("[Notification] 通知库初始化失败（通知中心不可用）: %v", err)
	} else {
		k.notifyRepo = repo
		legacyPath := filepath.Join(k.dataDir, "notifications.json")
		if migrated, err := notification.MigrateJSON(repo, legacyPath); err != nil {
			k.logger.Warnf("[Notification] 旧消息迁移失败（保留 JSON，下次重试）: %v", err)
		} else if migrated > 0 {
			k.logger.Infof("[Notification] 已迁移 %d 条旧消息到 notifications.db", migrated)
		}
		bridge := notification.NewWailsBridge(k.GetWailsContext)
		k.notifySvc = notification.NewService(repo, bridge, bridge, k.configService, k.logger)
		if pruned, err := k.notifySvc.Prune(); err != nil {
			k.logger.Warnf("[Notification] 启动老化失败: %v", err)
		} else if pruned > 0 {
			k.logger.Infof("[Notification] 启动老化清理 %d 条", pruned)
		}
	}
}

func (k *Kernel) initPluginManager(appDataRoot string) {
	pluginsDir := filepath.Join(appDataRoot, "plugins")
	// 兼容旧版本：迁移 ./plugins → appDataRoot/plugins
	oldPluginsDir, _ := filepath.Abs("./plugins")
	if oldPluginsDir != pluginsDir {
		if info, err := os.Stat(oldPluginsDir); err == nil && info.IsDir() {
			if _, err := os.Stat(pluginsDir); os.IsNotExist(err) {
				k.logger.Infof("[Kernel] Migrating plugins from %s to %s", oldPluginsDir, pluginsDir)
				if err := os.Rename(oldPluginsDir, pluginsDir); err != nil {
					k.logger.Warnf("[Kernel] Failed to migrate plugins dir: %v (will use appDataRoot)", err)
				}
			}
		}
	}
	k.pluginManager = plugin.NewManager(pluginsDir, k.logger)
	// 安装进度事件：下载/验签/解压/注册/加载 → 前端进度展示
	k.setupPluginInstallProgress()
	// 崩溃熔断上报通知中心：只在自动重启耗尽、转人工时发一条 P3（设计文档 §4.1）
	if k.notifySvc != nil {
		k.pluginManager.SetCrashReporter(func(pluginID string) {
			_, _ = k.notifySvc.Push(context.Background(), notification.PushRequest{
				Source:   notification.SourcePlugin + pluginID,
				EventKey: notification.EventPluginCrashLoop,
				Title:    "插件连续崩溃已停止自动重启",
				Content:  fmt.Sprintf("插件 %s 连续多次致命崩溃，自动重启已耗尽，请在插件管理中手动处理。", pluginID),
				Link:     "settings.plugins",
			})
		})
	}
	// 插件业务数据面：ParentRPC data.push/data.ack 的唯一落库入口（铁律一/铁律四）。
	// 初始化失败时保持 nil，数据面返回 40005，不影响文件索引与搜索。
	if k.pluginData != nil {
		k.pluginManager.SetPluginDataService(k.pluginData)
	}
	// GetIndexStatus 下沉（审计 §6.1）：索引服务快照聚合需查 vector 插件状态；
	// pluginManager 晚于服务层构造，此处后置注入
	k.indexService.SetPluginManager(k.pluginManager)
}

// initPluginData 打开插件业务数据权威库 data/app.db（独立于可重建的 fts_index.db）。
// P0 只建业务表 + 回执/冲突表；plugin_items_fts 与触发器属 P3（同库迁移时再建）。
func (k *Kernel) initPluginData(dataDir string) {
	if applied, err := data.ApplyPendingRestore(dataDir, k.logger); err != nil {
		k.logger.Warnf("[Kernel] 插件数据主库回滚失败（继续使用当前库）: %v", err)
	} else if applied {
		k.logger.Warnf("[Kernel] 插件数据主库已按请求回滚到快照")
	}
	dbPath := filepath.Join(dataDir, "app.db")
	repo, err := data.Open(dbPath)
	if err != nil {
		k.logger.Warnf("[Kernel] 插件数据权威库初始化失败（data.* 通道不可用）: %v", err)
		return
	}
	k.pluginData = data.NewService(repo, k.logger)
	k.pluginDataMaintenance = data.NewMaintenance(k.pluginData, dbPath, filepath.Dir(dataDir), k.logger)
	// P3：搜索投影改读 app.db（与业务数据同库同事务），新数据不再进 fts_index.db。
	k.searchService.SetPluginItemsSearcher(k.pluginData.SearchPluginItems)
	// 一次性搬迁旧索引中的插件搜索条目（目标表非空时自动跳过）。
	if k.ftsIndex != nil {
		if snapshot, snapErr := k.ftsIndex.PluginItemsSnapshot(); snapErr == nil && len(snapshot) > 0 {
			if n, importErr := k.pluginData.ImportLegacySearchItems(snapshot); importErr != nil {
				k.logger.Warnf("[Kernel] 插件搜索索引搬迁失败（旧索引继续可用）: %v", importErr)
			} else if n > 0 {
				k.logger.Infof("[Kernel] 插件搜索索引已搬迁 %d 条到 app.db", n)
			}
		}
	}
	k.logger.Infof("[Kernel] 插件数据权威库已就绪: %s", dbPath)
}

func (k *Kernel) initAppConfig(dataDir string) {
	k.appConfigMgr = config.NewAppConfigManager(dataDir, k.logger)
	if err := k.appConfigMgr.Load(); err != nil {
		k.logger.Warnf("[Kernel] Failed to load app_config, will use fallback: %v", err)
	}
	k.pluginManager.GetConfigManager().SetAppConfigManager(k.appConfigMgr)
}

func (k *Kernel) initThemeManager(appDataRoot string) {
	themesDir := filepath.Join(appDataRoot, "themes")
	// 兼容旧版本：迁移 ./themes → appDataRoot/themes
	oldThemesDir, _ := filepath.Abs("./themes")
	if oldThemesDir != themesDir {
		if info, err := os.Stat(oldThemesDir); err == nil && info.IsDir() {
			if _, err := os.Stat(themesDir); os.IsNotExist(err) {
				k.logger.Infof("[Kernel] Migrating themes from %s to %s", oldThemesDir, themesDir)
				if err := os.Rename(oldThemesDir, themesDir); err != nil {
					k.logger.Warnf("[Kernel] Failed to migrate themes dir: %v (will use appDataRoot)", err)
				}
			}
		}
	}
	k.themeManager = theme.NewManager(themesDir, k.logger)
	if err := k.themeManager.LoadThemes(); err != nil {
		k.logger.Warnf("Failed to load themes: %v", err)
	}
}
