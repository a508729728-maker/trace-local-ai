package pickup

import (
	"strings"
	"sync"
	"time"
)

// HostService 拾趣宿主 Wails 绑定：历史库 CRUD + 各插件工具 + 窗口控制
// 前端通过 window.go.pickup.HostService.xxx 调用（Wails 自动注入绑定桥）。
// 按业务域拆分文件：host_history.go / host_clipboard.go / host_screenshot.go /
// host_nav.go / host_ocr.go（方法挂同一 struct，本文件仅保留生命周期与全局配置）。
type HostService struct {
	rt    *Runtime
	clip  *clipboardMonitor
	ocr   *OCRService
	hot   *HotService
	check *navChecker

	thumbMu    sync.Mutex            // 缩略图内存缓存锁
	thumbCache map[string]thumbEntry // path|maxEdge → 缩略图（按文件修改时间失效）
	thumbBytes int64                 // 缓存 dataURL 总字节数（按字节上限淘汰，避免长驻进程无界增长）
	thumbFIFO  []string              // 缓存键插入顺序（FIFO 淘汰）
	thumbSem   chan struct{}         // 原图解码并发闸门（避免一次刷新并发解码上百张大图）

	notesSyncOnce sync.Once      // 笔记知识库同步重试队列（惰性启动）
	notesSync     *notesKBSyncer // 内存队列 + 状态表，见 notes_kb_sync.go

	// kbPushDocFn / kbRemoveDocFn 测试注入点：非空时替代 KBPushDocumentWithID / KBRemoveDocuments，
	// 用于在单测里模拟知识库通道（捕获实际传参），验证加库↔移出往返链路。生产恒为 nil，走真实 RPC。
	// 见 kb_push.go 的 kbPushDocument / kbRemoveDocuments。
	kbPushDocFn   func(kbID, title, content, sourcePath, docID string) error
	kbRemoveDocFn func(kbID string, docIDs []string) error

	navDataMu      sync.Mutex    // 同步循环生命周期（start/kick/stop）
	navDataPushMu  sync.Mutex    // data.push 串行化（避免并发批次重复推送）
	navDataKick    chan struct{} // 即时推送唤醒
	navDataStop    chan struct{} // 退出信号
	navDataStarted bool          // 防止重复启动

	navRemoteMu      sync.Mutex         // 主库全量视图缓存锁
	navRemote        *navRemoteSnapshot // data.pull 全量视图（在线列表/搜索用，TTL 内复用）
	navRemoteLoading bool               // 后台刷新进行中（避免并发重复全量拉取）

	notesDataMu      sync.Mutex    // 笔记同步循环生命周期（start/kick/stop）
	notesDataPushMu  sync.Mutex    // 笔记 data.push 串行化
	notesDataKick    chan struct{} // 即时推送唤醒
	notesDataStop    chan struct{} // 退出信号
	notesDataStarted bool          // 防止重复启动

	historyDataMu      sync.Mutex    // 历史同步循环生命周期（start/kick/stop）
	historyDataPushMu  sync.Mutex    // 历史 data.push 串行化
	historyDataKick    chan struct{} // 即时推送唤醒
	historyDataStop    chan struct{} // 退出信号
	historyDataStarted bool          // 防止重复启动
}

// thumbEntry 缩略图缓存项
type thumbEntry struct {
	modTime time.Time
	dataURL string
	size    int // dataURL 字节数（缓存淘汰按总字节计，避免 PNG 体积差异导致估算失准）
}

// NewHostService 创建宿主服务；剪贴板监听、OCR 自动下载等能力按插件工厂 id 按需启用
func NewHostService(rt *Runtime) *HostService {
	s := &HostService{rt: rt, ocr: NewOCRService(rt)}
	// 剪贴板插件无 OCR 引擎切换 UI：主程序云配置存在即优先云端（失败回退本地）
	if rt.InternalID == "clipboard" {
		s.ocr.preferCloud = true
	}
	// 剪贴板监听需要服务于剪贴板相关插件：全功能拾趣（pickup）与独立剪贴板插件（clipboard），
	// 否则"复制 → 历史记录"失效。
	// 其余单一功能插件（截图/拾色/识别/导航/笔记等）与剪贴板历史无关，跳过监听，
	// 避免无关进程占用与脏历史。
	if rt.InternalID == "pickup" || rt.InternalID == "clipboard" {
		s.clip = rt.startClipboardMonitor(s.ocr)
		// 统一存储：历史 outbox → 主库 data.push + 增量 data.pull（仅文本正文，媒体只传摘要）
		s.StartHistoryDataSync()
	}
	// OCR 模型缺失时后台自动下载（不阻塞窗口启动；下载进度走 ocr:model-download 事件）
	// 需要本地 OCR 的插件：全功能拾趣（pickup）、截图插件（screenshot，框选后提取文字）、
	// 剪贴板插件（clipboard，图片 OCR 文字入库供搜索）
	if rt.InternalID == "pickup" || rt.InternalID == "screenshot" || rt.InternalID == "clipboard" {
		go s.ensureOCRAutoDownload()
	}
	// 笔记：启动即拉起知识库同步队列，回灌上次退出前未完成的推送任务
	// （待同步任务落盘于 runtime_cache/notes/pending_sync.json，见 notes_kb_sync.go）
	// + 待办到期提醒扫描（见 notes_todo_reminder.go）
	if rt.InternalID == "notes" {
		s.notesSyncer()
		startTodoReminder(rt)
		// 统一存储：笔记 outbox → 主库 data.push + 增量 data.pull（离线时自动退避重试）
		s.StartNotesDataSync()
	}
	// 网址导航：热点服务（配置 + 缓存；前端挂载后触发首次 Refresh，此处仅启动定时刷新）
	// + 网址有效性校验（定期巡检：默认 7 天一次，到点后台自动跑）
	if rt.InternalID == "nav" {
		if hot, err := NewHotService(rt.ConfigDir(), rt.CacheDir(), rt.Logger); err == nil {
			s.hot = hot
			hot.StartAutoRefresh()
			rt.Logger.Infof("[Hot] service initialized for nav (internal=%s)", rt.InternalID)
		} else if rt.Logger != nil {
			rt.Logger.Warnf("[Hot] service init failed: %v", err)
		}
		if ns := rt.Nav(); ns != nil {
			s.check = newNavChecker(rt, ns)
			// 定期校验自动清理无效网址后联动数据同步（搜索投影随 data.push 维护）
			s.check.onRemoved = func(n int) {
				s.kickNavDataSync()
			}
			s.check.StartSchedule()
			rt.Logger.Infof("[NavCheck] scheduler started (enabled=%v interval=%dd)",
				rt.LoadNavSettings().CheckEnabled, rt.LoadNavSettings().CheckIntervalDays)
			// 统一存储：outbox → 主库 data.push（离线时自动退避重试）
			s.StartNavDataSync()
		}
	} else if rt.Logger != nil {
		rt.Logger.Infof("[Hot] skipped: internal=%s (not nav)", rt.InternalID)
	}
	return s
}

// Shutdown 宿主退出前清理（由 cmd/nav OnShutdown 调用）
func (s *HostService) Shutdown() {
	if s.hot != nil {
		s.hot.StopAutoRefresh()
	}
	if s.check != nil {
		s.check.StopSchedule()
		s.check.Cancel()
	}
	s.stopNavDataSync()
	s.stopNotesDataSync()
	s.stopHistoryDataSync()
}

// ConsumePendingOpenItem 前端初始化完成后调用：取走主程序聚合搜索"点击定位"请求。
// 冷启动时主程序的 app:open-item 事件可能早于前端 EventsOn 绑定，由 Runtime 缓存兜底。
// 返回 nil 表示无挂起请求。
func (s *HostService) ConsumePendingOpenItem() map[string]string {
	return s.rt.ConsumePendingOpenItem()
}

// ensureOCRAutoDownload 若 OCR 模型未就绪，后台静默自动下载，失败保留手动入口
func (s *HostService) ensureOCRAutoDownload() {
	st := s.ocr.Status()
	if ready, _ := st["ready"].(bool); ready {
		return
	}
	s.rt.Logger.Info("[OCR] Models missing, auto downloading in background")
	if err := s.ocr.DownloadModel(); err != nil {
		s.rt.Logger.Warnf("[OCR] Auto download failed: %v", err)
	}
}

// GetPluginID 返回当前宿主服务的插件 ID（前端据此渲染对应页面）
func (s *HostService) GetPluginID() string { return s.rt.PluginID }

// GetPluginName 返回插件展示名
func (s *HostService) GetPluginName() string {
	return pluginDisplayName(s.rt.InternalID)
}

// CloseWindow 请求关闭窗口（常驻模式由宿主 OnBeforeClose 拦截隐藏到托盘）
func (s *HostService) CloseWindow() {
	s.rt.RequestQuit()
}

// HideToTray 隐藏到托盘（常驻模式手动隐藏）
func (s *HostService) HideToTray() {
	s.rt.HideWindow()
}

// WindowIsHidden 窗口是否隐藏（剪贴板前端初始化时查询：隐藏态不渲染历史列表，控制常驻内存）
func (s *HostService) WindowIsHidden() bool {
	return s.rt.WindowHidden()
}

// ReadyToClose 前端完成关窗落盘后回执：通知宿主放行关闭（未在关窗流程中时无操作）
func (s *HostService) ReadyToClose() {
	s.rt.ReadyToClose()
}

// ==================== 全局快捷键 ====================

// HotkeyGetConfig 读取快捷键配置与当前生效状态
func (s *HostService) HotkeyGetConfig() map[string]interface{} {
	st := s.rt.LoadHotkeySettings()
	s.rt.hotkeyMu.Lock()
	enabled, accel := s.rt.hotkeyEnabled, s.rt.hotkeyAccel
	s.rt.hotkeyMu.Unlock()
	return map[string]interface{}{
		"enabled":     enabled,
		"accelerator": accel,
		"saved":       st.Accelerator, // 已保存的组合键（未启用时前端据此回显）
		"resident":    s.rt.Resident,
	}
}

// HotkeySetConfig 保存并应用快捷键配置。
// 注册失败返回错误（配置已落盘，用户排除冲突后重新保存即可）。
func (s *HostService) HotkeySetConfig(enabled bool, accelerator string) error {
	st := s.rt.LoadHotkeySettings()
	if enabled {
		if _, err := ParseHotkeyCombo(accelerator); err != nil {
			return err
		}
		st.Accelerator = NormalizeAccelerator(accelerator)
	} else if strings.TrimSpace(accelerator) == "" {
		// 显式清除（关闭时传当前组合键则保留，便于再次启用）
		st.Accelerator = ""
	}
	st.Enabled = enabled
	if err := s.rt.SaveHotkeySettings(st); err != nil {
		return err
	}
	return s.rt.hotkeyApply(enabled, st.Accelerator)
}

// PluginDisplayName 插件 ID → 展示名（导出版，供 main 在创建 HostService 前取窗口标题）
func PluginDisplayName(id string) string {
	return pluginDisplayName(id)
}

// pluginDisplayNames 插件 ID → 展示名查表
var pluginDisplayNames = map[string]string{
	"clipboard":   "剪贴板",
	"screenshot":  "截图",
	"colorpicker": "拾色器",
	"ocr":         "文字识别",
	"bookmarks":   "网址收藏",
	"nav":         "网址导航",
	"notes":       "笔记",
}

// pluginDisplayName 插件 ID → 展示名（未知 ID 回退"拾趣"）
func pluginDisplayName(id string) string {
	if name, ok := pluginDisplayNames[id]; ok {
		return name
	}
	return "拾趣"
}

// ==================== 时间工具（前端展示） ====================

// Now 当前时间（RFC3339）
func (s *HostService) Now() string {
	return time.Now().Format(time.RFC3339)
}
