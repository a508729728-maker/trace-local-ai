package kernel

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/a508729728-maker/trace-local-ai/internal/contentcheck"
	"github.com/a508729728-maker/trace-local-ai/internal/event"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/pickup"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin/embedrules"
	"github.com/a508729728-maker/trace-local-ai/internal/search"
	"github.com/a508729728-maker/trace-local-ai/internal/service"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ====== 后台初始化 ======

// InitializeBackground 基础后台初始化（与用户文件无关的任务）
//
// 隐私闸门：插件管理器、文件监控、首次扫描、一致性巡检、U 盘探测、热度统计等
// 「触碰用户文件」的任务全部下沉到 startPrivacySensitiveBackground，
// 只有用户已同意隐私政策（或运行期同意后经闸门唤醒）才会执行。
func (k *Kernel) InitializeBackground() {
	defer func() {
		if r := recover(); r != nil {
			k.logger.Errorf("Background initialization panicked: %v", r)
		}
	}()

	k.logger.Info("Starting basic background initialization (v2 lifecycle)...")

	// 配置版本迁移
	k.configService.MigrateConfig()

	// 主数据老化（§2.7）：通知中心过期已读消息每日清理一次（启动时 Load 已清过一轮）
	go k.runNotificationRetention()

	k.logger.Info("Basic background initialization completed (v2 lifecycle)")
}

// startPrivacySensitiveBackground 幂等启动隐私敏感后台任务。
// 两个入口共用同一个 sync.Once：启动时已同意、或用户稍后同意经闸门唤醒，
// 都不会重复启动插件 / 监控 / 扫描。
func (k *Kernel) startPrivacySensitiveBackground() {
	k.backgroundOnce.Do(func() {
		go k.runPrivacySensitiveBackground()
	})
}

// runPrivacySensitiveBackground 隐私敏感后台任务（会读取、扫描、索引用户文件）
func (k *Kernel) runPrivacySensitiveBackground() {
	defer func() {
		if r := recover(); r != nil {
			k.logger.Errorf("Privacy-sensitive background initialization panicked: %v", r)
			k.initialScanDone.Store(true)
		}
	}()

	k.logger.Info("Starting privacy-sensitive background initialization...")

	// 全局资源调度中心启动（采样系统状态：空闲/锁屏/前台/内存/电源/磁盘）
	if k.governor != nil {
		k.governor.Start()
	}

	// 冷热分离阶段一：热度服务启动（历史扫描 + 盘符重映射含盘符探测，异步执行不阻塞插件拉起）
	if k.heatService != nil {
		go func() {
			defer func() {
				if r := recover(); r != nil {
					k.logger.Errorf("[Kernel] Heat service start panicked: %v", r)
				}
			}()
			k.heatService.Start()
		}()
	}

	// 旧数据迁移
	dataDir := utils.GetDataDirectory()
	if err := k.migrateOldData(dataDir); err != nil {
		k.logger.Warnf("Failed to migrate old data: %v", err)
	}

	// 插件管理器初始化（在后台加载，不阻塞启动）
	k.bootPluginManager()

	// LanceDB 依赖运行时自动升级（主程序进程未锁 dll，可软件内完成「停插件→替换→重启」
	// 全链路，客户零操作；详见 lancedb_dep_upgrader.go）
	k.startLanceDBDepUpgrader()

	// 文件监控事件回调设置
	k.setupWatcherEvents()

	// 大文件流水线 P0：切片正文入库通道（插件上报 → SQLite file_chunks）
	k.setupChunkIngest()

	// 大文件流水线 P0 §3.6：索引进度透传（插件 → EventBus → Wails "index:progress"）
	k.setupIndexProgressForward()

	// 阶梯四：文件活动采集（复用采集器「按路径合并后」的事件做 O(1) 内存累加，无 IO）
	if k.activityLedger != nil && k.watcherService != nil {
		k.watcherService.SetActivityHook(k.activityLedger.Record)
	}
	// 阶梯四：活动快照定时落盘（5 分钟一次，避免每个文件事件都写盘；退出时 Shutdown 兜底再刷）
	go k.runActivityFlush()

	// 2-8: 启动 U盘监控（挂载/移除自动触发路径过滤与失效清理）
	// 异步启动：scanDrives 枚举盘符可能被无响应设备拖慢（实测可达 50s+），
	// 同步调用会阻塞后台初始化，导致前端"正在初始化索引服务"状态长时间停留。
	go func() {
		defer func() {
			if r := recover(); r != nil {
				k.logger.Errorf("[Kernel] Drive monitor panicked: %v", r)
			}
		}()
		if err := k.driveMonitor.Start(k.ctx); err != nil {
			k.logger.Warnf("[Kernel] Drive monitor start failed: %v", err)
			return
		}
		k.logger.Info("[Kernel] Drive monitor started (U盘挂载/移除自动触发)")
	}()

	// 启动文件监控（仅当用户启用）
	k.startWatcherIfEnabled()

	// 自动首次索引
	k.performAutoIndex()

	// 切片正文回灌对账（自愈）：主索引库 hash_version 迁移曾 DROP 重建（file_chunks
	// 同库被清），FTS 会自动重建但切片正文不会自动回灌。异步检测「文件索引非空但
	// 切片为空」，命中则触发 vector.chunks_backfill 重新提取上报。
	go k.runChunkBackfillCheck()

	// 索引一致性巡检（启动延迟后首次全量巡检，之后定时巡检）：
	// 补索引（Pebble 有 FTS 无）/ 清幽灵（FTS 有 Pebble 无）/ 清墓碑（超宽限期物理删除）。
	// 作为异步队列丢失与崩溃中断的最终兜底。
	if k.reconcile != nil {
		go k.reconcile.Run(k.ctx)
		k.logger.Info("[Kernel] Index reconcile service started")
	}

	k.initialScanDone.Store(true)
	k.logger.Info("Privacy-sensitive background initialization completed")
}

func (k *Kernel) bootPluginManager() {
	if k.pluginManager == nil {
		return
	}
	k.searchService.SetPluginManager(k.pluginManager)
	// 知识库/笔记预览的数据来源：插件未运行或超时时由 PreviewService 降级为可读错误
	k.previewService.SetKnowledgePreviewSource(k.pluginManager)
	k.pluginManager.SetFileIterator(func(callback func(path string, name string) error) error {
		return k.searchService.IterateAllFiles(callback)
	})
	// 带完整 FileInfo 的迭代器：供 ParentRPC.GetVectorData 主进程侧前置过滤（免 Stat）
	k.pluginManager.SetFileInfoIterator(func(callback func(fi model.FileInfo) error) error {
		return k.searchService.IterateAllFileInfo(callback)
	})
	k.pluginManager.SetSearchHistoryProvider(func(limit int) ([]string, error) {
		return k.searchService.GetHistory(limit)
	})
	// 网址导航手动推送写入端：只接收 ParentRPC.PushNavSites（token + nav 白名单）的
	// 用户主动推送，主程序保存只读快照，绝不反向访问插件库。
	k.pluginManager.SetNavSiteSink(k.navSiteStore)
	// 插件搜索数据写入端：适配 fts.FTSIndex（SyncPluginItems/ClearPluginItems 签名即接口）。
	// 接收白名单插件经 RPC 推送的搜索条目（写入 plugin_items_fts，与文件索引物理隔离）；
	// FTS5 初始化失败时跳过注入，RPC 层会以"主程序搜索索引不可用"拒绝写入。
	if k.ftsIndex != nil {
		k.pluginManager.SetPluginSearchSink(k.ftsIndex)
	}
	// 切片正文写入端：插件经 ParentRPC.PushFileChunks 上报 → EventBus(TopicVectorChunks)
	// → chunkIngest 单 worker 批量落库（file_chunks / file_chunks_fts）。
	// 未注入时 RPC 层返回「主程序切片索引不可用」，插件只告警，不影响向量索引主链路。
	if k.eventBus != nil {
		k.pluginManager.SetFileChunkSink(chunkEventSink{bus: k.eventBus})
		// 索引进度写入端（P0 §3.6）：插件经 ParentRPC.PushIndexProgress 上报，
		// 内核转发到 EventBus，再由 setupIndexProgressForward 推给前端。
		k.pluginManager.SetIndexProgressSink(indexProgressSink{bus: k.eventBus})
	}
	// 主索引快照导出端（vector.backup_create 链路）：插件经 ParentRPC.ExportIndexSnapshot
	// 请求 VACUUM INTO 一致性快照；FTS5 未就绪时跳过注入，RPC 层返回「不可用」。
	if k.ftsIndex != nil {
		k.pluginManager.SetIndexSnapshotter(indexSnapshotterAdapter{idx: k.ftsIndex})
	}
	// 插件请求的主程序前端 UI 动作：拾趣插件（剪贴板/笔记）「推荐到知识库」时
	// 需要主程序前置窗口并跳转到知识库创建界面（插件窗口无法自行切换主程序页面）
	k.pluginManager.SetMainUIActionHandler(k.handlePluginUIAction)

	// 冷热分离阶段一：热清单下发端（热度关闭/未就绪时返回 nil，插件按旧的 mtime/搜索历史判定）
	k.pluginManager.SetHotFilesProvider(func(limit int, quantile float64) []plugin.HotFileItem {
		if k.heatService == nil {
			return nil
		}
		files := k.heatService.HotFiles(limit, quantile)
		if len(files) == 0 {
			return nil
		}
		out := make([]plugin.HotFileItem, 0, len(files))
		for _, f := range files {
			out = append(out, plugin.HotFileItem{ID: f.ID, Paths: f.Paths, Score: f.Score})
		}
		return out
	})

	// 阶段三阶梯二：公共 AI 服务（ParentRPC ai.* 命名空间）。
	// 子进程插件的摘要/标签/分类/OCR/向量化统一走主进程，Token 预算与 Key 权威源收口。
	aiPublic := service.NewAIPublicService(k.logger)
	aiPublic.SetPluginManager(k.pluginManager)
	// 本地 OCR（扫描版 PDF 正文提取）：复用拾趣 PaddleOCR 服务与共享模型目录
	// （<appdata>/data/ocr_models）。服务惰性加载模型：未下载模型时首次调用返回明确
	// 错误，由 ParentRPC 层自动回退云端 vision；模型就绪时离线识别、无调用费用。
	appDataRoot := utils.GetAppDataRoot()
	aiPublic.SetLocalOCR(pickup.NewOCRService(&pickup.Runtime{
		InternalID: "vector-doc-ocr",
		PluginsDir: filepath.Join(appDataRoot, "plugins"),
		PluginDir:  filepath.Join(appDataRoot, "plugins", "screenshot"),
		Logger:     k.logger,
	}))
	k.pluginManager.SetAIPublicHandler(aiPublic)

	// 文件监控变更时增量同步向量索引 + FTS5 全文索引（P1-5）
	k.watcherService.SetVectorSyncHook(func(path string) error {
		// P1-5：watcher 写入事件接入 FTS5 增量更新（Pebble 已由 MetadataWriter 写入）
		if err := k.indexService.IncrementalFTSUpdate(path); err != nil {
			k.logger.Debugf("[Kernel] IncrementalFTSUpdate failed for %s: %v", path, err)
		}

		// 媒体文件增量分发：推送给「全息媒体库」插件（独立于向量链路，未启用时静默跳过）
		if plugin.IsMediaExt(filepath.Ext(path)) {
			k.dispatchMediaIngest(path)
		}

		// P3-1：走 Manager 薄转发（HasHooks，nil 安全），不直连 hookManager
		if !k.pluginManager.HasHooks(plugin.HookVectorSync) {
			return nil
		}

		// 跳过 0B 文件与非文档（图片/压缩包/可执行文件等）：此前这些文件也会按文件名
		// 生成向量，是语义搜索噪声的主要来源之一
		info, err := os.Stat(path)
		if err != nil || !embedrules.IsIndexablePath(path, info.Size()) {
			return nil
		}

		// 仅文本族读取正文：二进制办公文档（PDF/DOCX）把原始字节当正文送给嵌入模型
		// 只会得到无意义向量，交由插件自行提取正文（提取失败才降级为路径文本）
		content := ""
		if contentcheck.IsTextExt(filepath.Ext(path)) {
			if data, err := os.ReadFile(path); err == nil && len(data) < 1024*1024 {
				content = string(data)
			}
		}

		params, _ := json.Marshal(map[string]interface{}{
			"path":    path,
			"content": content,
		})
		// P1-10：统一走 Manager.TriggerHook（收口熔断拦截，插件冷却/异常时同步跳过）
		result := k.pluginManager.TriggerHook(plugin.HookVectorSync, params)
		var resp struct {
			Status        string `json:"status"`
			ExtractStatus string `json:"extract_status"`
		}
		if json.Unmarshal(result, &resp) == nil {
			// 正文提取状态回写文件元数据（ok/filename_only/encrypted/parse_failed）
			if resp.ExtractStatus != "" {
				k.indexService.SetExtractStatus(path, resp.ExtractStatus)
			}
			if resp.Status != "ok" {
				k.logger.Debugf("[Kernel] Vector sync skipped for %s: %s", path, resp.Status)
			}
		}
		return nil
	})

	// P1-5：watcher 删除事件 → FTS5 同步删除 + 向量索引记录删除
	k.watcherService.SetVectorDeleteHook(func(path string) error {
		if err := k.indexService.IncrementalFTSDelete(path); err != nil {
			k.logger.Debugf("[Kernel] IncrementalFTSDelete failed for %s: %v", path, err)
		}

		// P3-1：走 Manager 薄转发（HasHooks，nil 安全），不直连 hookManager
		if k.pluginManager.HasHooks(plugin.HookVectorSyncDelete) {
			params, _ := json.Marshal(map[string]interface{}{
				"path": path,
			})
			result := k.pluginManager.TriggerHook(plugin.HookVectorSyncDelete, params)
			var resp struct {
				Status string `json:"status"`
			}
			if json.Unmarshal(result, &resp) == nil && resp.Status != "ok" {
				k.logger.Debugf("[Kernel] Vector sync-delete skipped for %s: %s", path, resp.Status)
			}
		}

		// 全息媒体库：删除事件同步剔除派生记录（缩略图/元数据缓存），
		// 与主程序索引保持一致；插件未安装/未启用时静默跳过。
		if k.pluginManager.HasHooks(plugin.HookHolomediaRemove) {
			params, _ := json.Marshal(map[string]interface{}{
				"paths": []string{path},
			})
			result := k.pluginManager.TriggerHook(plugin.HookHolomediaRemove, params)
			var resp struct {
				Status string `json:"status"`
			}
			if json.Unmarshal(result, &resp) == nil && resp.Status != "ok" {
				k.logger.Debugf("[Kernel] Holomedia remove skipped for %s: %s", path, resp.Status)
			}
		}
		return nil
	})

	// 重排配置上移主程序（v0.6.x）：插件启动前完成旧 vector_config.json Key 迁移，
	// 保证 vector 插件首启即经 RPC 读到主程序侧重排配置
	k.migrateLegacyRerankConfig()

	// 配置云端商城必须早于插件初始化：插件进程加载（模型加载可达数十秒）会长时间阻塞后台协程，
	// 期间 UI 的健康检查会误报「Client not configured, health check skipped」。
	// 商城客户端只依赖配置与缓存目录，不依赖插件启动结果。
	if k.IsGlobalPrivacyConsented() {
		k.pluginManager.SetMarketplaceConfig(k.appConfigMgr.GetMarketplaceURL(), "")
	} else {
		k.logger.Info("[Privacy] Global consent not granted yet, skipping marketplace config (will apply after consent)")
	}

	if err := k.pluginManager.Initialize(); err != nil {
		k.logger.Warnf("[Kernel] Plugin manager init failed: %v", err)
	} else {
		pluginsDir := filepath.Join(utils.GetAppDataRoot(), "plugins")
		report := k.appConfigMgr.Reconcile(pluginsDir)
		if !report.IsEmpty() {
			k.logger.Infof("[Kernel] Plugin registry reconcile: %s", report.Summary())
			if err := k.appConfigMgr.Save(); err != nil {
				k.logger.Warnf("[Kernel] Failed to save reconciled app_config: %v", err)
			}
		}
	}
	// 通过 EventBus 发布插件初始化完成事件（供未来监听者使用）
	k.eventBus.Publish("kernel:plugins:initialized", k.pluginManager)
}

// handlePluginUIAction 处理插件经 ParentRPC.RequestMainUI 请求的主程序前端 UI 动作。
// 事件名与前端 App.vue 的监听保持一致：拾趣插件「推荐到知识库」→ 前置主窗口 +
// 让前端切到知识库页并打开创建弹窗（插件窗口自身无法切换主程序页面）。
func (k *Kernel) handlePluginUIAction(action, params string) bool {
	if k == nil || k.wailsCtx == nil {
		return false
	}
	switch action {
	case plugin.UIActionKnowledgeCreate:
		wailsRuntime.WindowShow(k.wailsCtx)
		wailsRuntime.EventsEmit(k.wailsCtx, "kb:open-create", nil)
		k.logger.Info("[Kernel] Plugin requested knowledge create UI (window shown)")
		return true
	default:
		k.logger.Warnf("[Kernel] Unknown plugin UI action: %s", action)
		return false
	}
}

// RunUIAction 执行主程序前端 UI 动作（阶段三阶梯三：供 AI FC 的 open_ui 工具调用）。
// 与插件 ParentRPC.RequestMainUI 共用同一执行器，确保动作语义单一权威。
func (k *Kernel) RunUIAction(action, params string) bool {
	return k.handlePluginUIAction(action, params)
}

// EmitAIActionPlan 向前端推送待确认的动作序列（阶段三阶梯三）。
// wailsCtx 未就绪（启动早期/无 GUI）时静默丢弃——确认闸门会在超时后按拒绝处理（fail-closed），
// 绝不因推送失败而放行写操作。
func (k *Kernel) EmitAIActionPlan(plan service.ActionPlan) {
	if k == nil || k.wailsCtx == nil {
		return
	}
	wailsRuntime.EventsEmit(k.wailsCtx, "ai-action-plan", plan)
	k.logger.Infof("[Kernel] AI action plan %s emitted (%d actions)", plan.ID, len(plan.Actions))
}

// dispatchMediaIngest 将单个媒体文件推送给「全息媒体库」插件增量处理。
// 插件未启用/未就绪时静默跳过，绝不影响主程序文件监控与索引主链路。
func (k *Kernel) dispatchMediaIngest(path string) {
	if k.pluginManager == nil || !k.pluginManager.HasHooks(plugin.HookHolomediaIngest) {
		return
	}
	ext := filepath.Ext(path)
	kind := plugin.MediaKindOf(ext)
	if kind == "" {
		return
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return
	}
	params, _ := json.Marshal(map[string]interface{}{
		"files": []map[string]interface{}{{
			"path":     path,
			"name":     filepath.Base(path),
			"size":     info.Size(),
			"mod_time": info.ModTime().Unix(),
			"ext":      ext,
			"kind":     string(kind),
		}},
	})
	result := k.pluginManager.TriggerHook(plugin.HookHolomediaIngest, params)
	var resp struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(result, &resp) == nil && resp.Status != "ok" {
		k.logger.Debugf("[Kernel] Holomedia ingest skipped for %s: %s", path, resp.Status)
	}
}

// activityFlushInterval 活动台账定时落盘间隔（阶梯四）
const activityFlushInterval = 5 * time.Minute

// runActivityFlush 周期把文件活动台账落盘（阶梯四）。
// 只写「自上次刷盘以来有变更」的日期快照（约 1KB/天），退出时由 Shutdown 兜底再刷一次。
func (k *Kernel) runActivityFlush() {
	if k.activityLedger == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			k.logger.Errorf("[Kernel] Activity ledger flush loop panicked: %v", r)
		}
	}()
	ticker := time.NewTicker(activityFlushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-k.ctx.Done():
			return
		case <-ticker.C:
			if err := k.activityLedger.Flush(); err != nil {
				k.logger.Debugf("[Kernel] Activity ledger flush failed: %v", err)
			}
		}
	}
}

// notificationRetentionInterval 通知中心老化巡检间隔（§2.7：每日一次）
const notificationRetentionInterval = 24 * time.Hour

// runNotificationRetention 周期清理通知中心过期已读消息（主数据老化 §2.7）。
// 启动时 Load 已清过一轮；这里负责长期不重启场景下的持续收缩。
func (k *Kernel) runNotificationRetention() {
	if k.notifySvc == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			k.logger.Errorf("[Kernel] Notification retention loop panicked: %v", r)
		}
	}()
	ticker := time.NewTicker(notificationRetentionInterval)
	defer ticker.Stop()
	for {
		select {
		case <-k.ctx.Done():
			return
		case <-ticker.C:
			if n, err := k.notifySvc.Prune(); err != nil {
				k.logger.Warnf("[Notification] Retention failed: %v", err)
			} else if n > 0 {
				k.logger.Infof("[Notification] Retention pruned %d messages", n)
			}
		}
	}
}

func (k *Kernel) setupWatcherEvents() {
	k.watcherService.SetOnEvent(func(eventName string, data interface{}) {
		if k.wailsCtx != nil {
			wailsRuntime.EventsEmit(k.wailsCtx, eventName, data)
		}
	})
}

// chunkEventSink 把插件上报的切片批次转发到 EventBus（实现 plugin.FileChunkSink）。
// 发布是非阻塞的，真正的 SQLite 写入由 ChunkIngestService 单 worker 串行完成。
type chunkEventSink struct {
	bus *event.Bus
}

// PublishFileChunks 发布一个切片批次（不碰磁盘，避免阻塞插件 RPC 线程）。
func (s chunkEventSink) PublishFileChunks(ev event.VectorChunksEvent) error {
	if s.bus == nil {
		return fmt.Errorf("event bus unavailable")
	}
	s.bus.Publish(event.TopicVectorChunks, ev)
	return nil
}

// setupChunkIngest 订阅插件切片正文上报事件，并启动单 worker 落库循环。
//
// 数据流：插件（子进程）→ ParentRPC → EventBus.Publish(TopicVectorChunks)
//
//	→ Enqueue（非阻塞拷贝）→ worker → FTSIndex.UpsertChunks（500 条/事务）。
//
// 订阅回调只做入队，不碰磁盘，避免阻塞插件 RPC 线程。
func (k *Kernel) setupChunkIngest() {
	if k.chunkIngest == nil || k.eventBus == nil {
		k.logger.Warn("[Kernel] Chunk ingest disabled (chunk store or event bus unavailable)")
		return
	}

	k.eventBus.Subscribe(event.TopicVectorChunks, func(_ string, data interface{}) {
		switch ev := data.(type) {
		case event.VectorChunksEvent:
			k.chunkIngest.Enqueue(ev)
		case *event.VectorChunksEvent:
			if ev != nil {
				k.chunkIngest.Enqueue(*ev)
			}
		default:
			k.logger.Warnf("[Kernel] Chunk ingest: unexpected payload type %T", data)
		}
	}, 0)

	go k.chunkIngest.Run(k.ctx)
	k.logger.Info("[Kernel] Chunk ingest channel started (topic=" + event.TopicVectorChunks + ")")
}

// indexProgressSink 把插件上报的索引进度转发到 EventBus（实现 plugin.IndexProgressSink）。
// 只做内存发布，不做磁盘 IO，避免阻塞插件 RPC 线程。
type indexProgressSink struct {
	bus *event.Bus
}

// indexSnapshotterAdapter 把 search.FTSIndex 适配为 plugin.IndexSnapshotter：
// FTSIndex 只管 VACUUM INTO 导出与行数统计，主程序版本号由内核补充进 manifest 数据。
type indexSnapshotterAdapter struct {
	idx *search.FTSIndex
}

// ExportIndexSnapshot 导出主索引一致性快照（VACUUM INTO），返回行数与主程序版本号。
func (a indexSnapshotterAdapter) ExportIndexSnapshot(destPath string) (int64, int64, string, error) {
	ftsRows, chunkRows, err := a.idx.ExportSnapshot(destPath)
	if err != nil {
		return 0, 0, "", err
	}
	return ftsRows, chunkRows, AppVersion, nil
}

// PublishIndexProgress 发布一条进度事件（非阻塞）。
func (s indexProgressSink) PublishIndexProgress(ev event.IndexProgressEvent) error {
	if s.bus == nil {
		return fmt.Errorf("event bus unavailable")
	}
	s.bus.Publish(event.TopicIndexProgress, ev)
	return nil
}

// setupIndexProgressForward 订阅索引进度事件并转发为 Wails 事件（与 window:close-requested 同模式）。
//
// 前端据此实时刷新进度条；wailsCtx 未就绪（启动早期/无 GUI）时静默丢弃，
// 前端仍可用 GetIndexStatus 轮询兜底（事件丢包 3s 内自愈）。
func (k *Kernel) setupIndexProgressForward() {
	if k.eventBus == nil {
		return
	}
	k.eventBus.Subscribe(event.TopicIndexProgress, func(_ string, data interface{}) {
		ev, ok := data.(event.IndexProgressEvent)
		if !ok || k.wailsCtx == nil {
			return
		}
		wailsRuntime.EventsEmit(k.wailsCtx, event.TopicIndexProgress, ev)
	}, 0)
	k.logger.Info("[Kernel] Index progress forward started (topic=" + event.TopicIndexProgress + ")")
}

func (k *Kernel) startWatcherIfEnabled() {
	watcherEnabled := k.configService.GetBool("watcher_enabled", false)
	// 如果配置中已有监控路径，优先启用监控（即使用户未显式启用开关）
	if !watcherEnabled {
		val, _ := k.configService.Get("watcher_paths")
		if paths, ok := val.([]string); ok && len(paths) > 0 {
			watcherEnabled = true
			k.logger.Infof("Watcher auto-enabled: %d watch paths configured", len(paths))
		}
	}
	if watcherEnabled {
		k.logger.Info("Watcher enabled, starting file watcher...")
		if err := k.watcherService.Start(); err != nil {
			k.logger.Warnf("Failed to start watcher: %v", err)
		}
	} else {
		k.logger.Info("Watcher disabled, skipping file watcher start")
	}
}

func (k *Kernel) performAutoIndex() {
	shouldAuto := k.shouldAutoIndex()
	k.logger.Infof("shouldAutoIndex result: %v", shouldAuto)
	if shouldAuto {
		k.logger.Info("Starting auto initial scan...")
		k.initialScanDone.Store(false)
		k.initialScanning.Store(true)
		if err := k.indexService.AutoRebuildIndex(); err != nil {
			k.logger.Warnf("Auto initial scan failed: %v", err)
		} else {
			k.logger.Info("Auto initial scan completed")
			if err := k.configService.Set("first_run", false); err != nil {
				k.logger.Warnf("Failed to update first_run config: %v", err)
			}
			k.searchService.BuildIndexAsync()
		}
		k.initialScanning.Store(false)
	} else {
		k.searchService.BuildIndexAsync()
	}
	// 通过 EventBus 发布初始化完成事件
	k.eventBus.Publish(event.TopicKernelBootCompleted, nil)
}

// ====== 切片正文回灌对账 ======

// chunkBackfillReadyWaitFudge 文件索引非空后的额外稳定等待：给插件启动初始构建
// （autoRebuildIndex/doc_refresh，构建中其提取流水线会自行上报切片）留出窗口，
// 避免把「正在构建」误判为「切片永久缺失」而发起无谓回灌。
const chunkBackfillReadyWaitFudge = 60 * time.Second

// chunkBackfillPollInterval 对账轮询间隔
const chunkBackfillPollInterval = 5 * time.Second

// chunkBackfillDeadline 对账总截止：超时放弃，下次启动再试
const chunkBackfillDeadline = 10 * time.Minute

// runChunkBackfillCheck 切片正文回灌对账（自愈）：
// 主索引库 hash_version 迁移曾 DROP 重建（file_chunks 同库被清），FTS 文件索引会
// 自动重建，但切片正文只产生于插件提取流水线，不会自动回灌——表现为「文件能搜到、
// 正文切片检索/AI 引用全空」。启动后异步对账：文件索引非空而 file_chunks 为空时，
// 触发 vector.chunks_backfill（插件重提取办公文档正文上报，不动向量库）。
//
// 无持久打标：触发条件本身就是状态对账（chunks 空才触发），回灌完成后下次启动
// 不再命中；插件未启用/构建中（busy）时仅记日志，下次启动自然重试。
func (k *Kernel) runChunkBackfillCheck() {
	defer func() {
		if r := recover(); r != nil {
			k.logger.Errorf("[Kernel] Chunk backfill check panicked: %v", r)
		}
	}()
	if k.ftsIndex == nil || k.pluginManager == nil {
		return
	}

	deadline := time.Now().Add(chunkBackfillDeadline)
	stableAt := time.Time{}
	for {
		if k.ctx.Err() != nil {
			return
		}
		files, err := k.ftsIndex.GetCount()
		if err == nil && files > 0 {
			chunks, cerr := k.ftsIndex.ChunkCount()
			if cerr == nil {
				if chunks > 0 {
					return // 对账正常
				}
				if stableAt.IsZero() {
					stableAt = time.Now() // 首次观测到「文件非空、切片为空」
				}
				if time.Since(stableAt) >= chunkBackfillReadyWaitFudge {
					break // 稳定缺失，进入回灌
				}
			}
		} else {
			stableAt = time.Time{} // 文件索引尚未就绪，重置稳定计时
		}
		if time.Now().After(deadline) {
			return
		}
		select {
		case <-k.ctx.Done():
			return
		case <-time.After(chunkBackfillPollInterval):
		}
	}

	k.logger.Info("[Backfill] file_chunks empty but file index present, dispatching vector.chunks_backfill")
	// INV-3：后台维护任务必须经统一入口；插件未运行/待配置时只记待办，绝不拉起插件。
	result, ran := k.pluginManager.RunBackgroundHook(plugin.PluginIDVector, plugin.BackgroundLight, plugin.HookVectorChunkBackfill, []byte("{}"))
	if !ran {
		k.logger.Info("[Backfill] vector plugin not running, backfill task recorded for next user start")
		return
	}
	var resp struct {
		Code    int    `json:"code"`
		Status  string `json:"status"`
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	if json.Unmarshal(result, &resp) != nil {
		k.logger.Warnf("[Backfill] unexpected hook response (will retry on next startup): %.200s", string(result))
		return
	}
	switch {
	case resp.Code == 0 && resp.Status == "backfilling":
		k.logger.Info("[Backfill] chunk backfill dispatched to vector plugin")
	case resp.Code == 0 && resp.Status == "busy":
		k.logger.Infof("[Backfill] plugin busy (%s), will retry on next startup", resp.Message)
	default:
		k.logger.Warnf("[Backfill] hook rejected (will retry on next startup): code=%d error=%s msg=%s", resp.Code, resp.Error, resp.Message)
	}
}
