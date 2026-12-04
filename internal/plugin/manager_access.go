package plugin

import (
	"fmt"

	"github.com/a508729728-maker/trace-local-ai/internal/data"
	"github.com/a508729728-maker/trace-local-ai/internal/event"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// manager.go P3-8 拆分: Manager 访问器与注入接口
// GetHookManager 获取钩子管理器
func (m *Manager) GetHookManager() *HookManager {
	return m.hookManager
}

// GetConfigManager 获取配置管理器
func (m *Manager) GetConfigManager() *PluginConfigManager {
	return m.configManager
}

// GetParentRPCServer 获取父进程 RPC 服务端（供 RemotePlugin 获取 token 和地址）
func (m *Manager) GetParentRPCServer() *ParentRPCServer {
	return m.parentRPCServer
}

// SetFileIterator 设置文件遍历回调（由 Kernel 注入，用于向量索引建库）
func (m *Manager) SetFileIterator(fn func(callback func(path string, name string) error) error) {
	m.fileIterator = fn
}

// SetFileInfoIterator 设置带完整文件信息的遍历回调（由 Kernel 注入）。
// 与 SetFileIterator 的区别：回调携带 model.FileInfo（含 Size/IsDirectory），
// 供 ParentRPC.GetVectorData 在主进程侧做免 Stat 的可索引前置过滤，
// 避免把 86 万+ 全量路径塞给子进程（内存峰值/OOM 根因）。
func (m *Manager) SetFileInfoIterator(fn func(callback func(fi model.FileInfo) error) error) {
	m.fileInfoIterator = fn
}

// IterateAllFileInfo 遍历所有已索引文件（携带完整 FileInfo）。
// 未注入时回退到普通迭代器（Size 传 -1 触发接收方 Stat 兜底）。
func (m *Manager) IterateAllFileInfo(callback func(fi model.FileInfo) error) error {
	if m.fileInfoIterator != nil {
		return m.fileInfoIterator(callback)
	}
	return m.IterateAllFiles(func(path, name string) error {
		return callback(model.FileInfo{Path: path, Name: name, Size: -1})
	})
}

// IterateAllFiles 遍历所有已索引文件
func (m *Manager) IterateAllFiles(callback func(path string, name string) error) error {
	if m.fileIterator == nil {
		return fmt.Errorf("file iterator not configured")
	}
	return m.fileIterator(callback)
}

// SetSearchHistoryProvider 设置搜索历史提供者（由 Kernel 注入，用于向量索引优先级排序）
func (m *Manager) SetSearchHistoryProvider(fn func(limit int) ([]string, error)) {
	m.searchHistoryProvider = fn
}

// SetMainUIActionHandler 设置主程序前端 UI 动作处理器（由 Kernel 注入）。
// 插件经 ParentRPC.RequestMainUI 请求主程序代为执行窗口/页面级动作（如打开知识库创建界面）。
func (m *Manager) SetMainUIActionHandler(fn func(action, params string) bool) {
	m.mainUIAction = fn
}

// RequestMainUIAction 执行主程序前端 UI 动作；未注入处理器时返回 false（调用方按"主程序未响应"处理）。
func (m *Manager) RequestMainUIAction(action, params string) bool {
	if m.mainUIAction == nil {
		return false
	}
	return m.mainUIAction(action, params)
}

// SetAIPublicHandler 设置公共 AI 服务处理器（由 Kernel 注入）。
// 子进程插件经 ParentRPC 的 ai.* 命名空间（摘要/标签/分类/OCR/向量化）调用主进程，
// 避免各插件重复实现 LLM/vision 客户端，Token 预算由主进程统一收口。
func (m *Manager) SetAIPublicHandler(h AIPublicHandler) {
	m.aiPublic = h
}

// NavSiteSink 主程序侧「网址导航快照」写入端（由 service.NavSiteStore 实现）。
// 只接收用户手动触发的推送；主程序只保存只读副本，不反向写插件库。
type NavSiteSink interface {
	ReplaceNavSites(scope string, categoryID int64, groups []model.NavSiteGroup) (int, error)
}

// SetNavSiteSink 设置网址导航快照写入端（由 Kernel 注入）。
func (m *Manager) SetNavSiteSink(s NavSiteSink) {
	m.navSiteSink = s
}

// navSiteSinkHandler 读取已注入的快照写入端；未注入时返回 nil（同包 RPC 方法使用）。
func (m *Manager) navSiteSinkHandler() NavSiteSink {
	return m.navSiteSink
}

// PluginSearchSink 主程序侧「插件搜索数据」FTS5 写入端（由 Kernel 注入，适配 fts.FTSIndex）。
// 仅接收插件经 RPC 主动推送的数据（白名单 source + 容量上限 + rowid 幂等去重）；
// 卸载/停用插件时按 source 整批清理，保证主程序 FTS 只存用户明确授权的数据。
type PluginSearchSink interface {
	// SyncPluginItems 幂等 upsert 一批插件搜索条目（payload 为唯一键组成部分）
	SyncPluginItems(pluginID string, items []model.SearchItem) error
	// ClearPluginItems 清空指定插件的全部推送数据（卸载/停用/关闭同步）
	ClearPluginItems(pluginID string) error
}

// SetPluginSearchSink 设置插件搜索数据写入端（由 Kernel 注入）。
func (m *Manager) SetPluginSearchSink(s PluginSearchSink) {
	m.pluginSearchSink = s
}

// pluginSearchSinkHandler 读取已注入的插件搜索数据写入端；未注入时返回 nil（同包 RPC 方法使用）。
func (m *Manager) pluginSearchSinkHandler() PluginSearchSink {
	return m.pluginSearchSink
}

// FileChunkSink 主程序侧「切片正文」写入端（由 Kernel 注入，转发到 EventBus）。
// 插件进程不直接写主程序 SQLite：RPC 只负责把批次交给主进程，
// 再由切片入库服务（非阻塞队列 + 单 worker）批量落库。
type FileChunkSink interface {
	// PublishFileChunks 发布一个切片批次（不阻塞、不做磁盘 IO）。
	PublishFileChunks(ev event.VectorChunksEvent) error
}

// SetFileChunkSink 设置切片正文写入端（由 Kernel 注入）。
func (m *Manager) SetFileChunkSink(s FileChunkSink) {
	m.fileChunkSink = s
}

// fileChunkSinkHandler 读取已注入的切片写入端；未注入时返回 nil（同包 RPC 方法使用）。
func (m *Manager) fileChunkSinkHandler() FileChunkSink {
	return m.fileChunkSink
}

// PublishFileChunks 本地模式（插件进程内）直连切片写入端；远程模式走 ParentRPC。
func (m *Manager) PublishFileChunks(ev event.VectorChunksEvent) error {
	sink := m.fileChunkSink
	if sink == nil {
		return fmt.Errorf("主程序切片索引不可用")
	}
	return sink.PublishFileChunks(ev)
}

// IndexProgressSink 主程序侧「索引进度」写入端（由 Kernel 注入，转发到 EventBus）。
// 进度事件只驱动前端可视化，丢失不影响索引正确性，因此发布不做重试。
type IndexProgressSink interface {
	// PublishIndexProgress 发布单文件进度（不阻塞、不做磁盘 IO）。
	PublishIndexProgress(ev event.IndexProgressEvent) error
}

// SetIndexProgressSink 设置索引进度写入端（由 Kernel 注入）。
func (m *Manager) SetIndexProgressSink(s IndexProgressSink) {
	m.indexProgressSink = s
}

// IndexSnapshotter 主索引 SQLite 快照导出端（由 Kernel 注入，search.FTSIndex 适配）。
// 导出基于 VACUUM INTO（backup API），WAL 下与其他读写连接并发安全；
// 返回快照时刻的 files_fts / file_chunks 行数与主程序版本号，供备份 manifest 记录。
type IndexSnapshotter interface {
	ExportIndexSnapshot(destPath string) (ftsRows, chunkRows int64, appVersion string, err error)
}

// SetIndexSnapshotter 设置主索引快照导出端（由 Kernel 注入）。
func (m *Manager) SetIndexSnapshotter(s IndexSnapshotter) {
	m.indexSnapshotter = s
}

// indexSnapshotterHandler 读取已注入的快照导出端；未注入时返回 nil（同包 RPC 方法使用）。
func (m *Manager) indexSnapshotterHandler() IndexSnapshotter {
	return m.indexSnapshotter
}

// ExportIndexSnapshot 本地模式（插件进程内）直连快照导出端；远程模式走 ParentRPC。
func (m *Manager) ExportIndexSnapshot(destPath string) (int64, int64, string, error) {
	s := m.indexSnapshotter
	if s == nil {
		return 0, 0, "", fmt.Errorf("主程序索引快照导出端不可用")
	}
	return s.ExportIndexSnapshot(destPath)
}

// PluginDataService 主程序侧「插件业务数据」权威写入端（由 Kernel 注入 data.Service 实现）。
// 插件进程不直连 app.db：所有 A 类业务数据（笔记/链接/待办/历史/分类）经 ParentRPC
// data.push / data.ack 进入本接口，由主程序串行事务落库。
type PluginDataService interface {
	Push(req data.PushRequest, scopes []string) (data.PushResult, error)
	Ack(req data.AckRequest) (data.AckResult, error)
	Pull(req data.PullRequest, scopes []string) (data.PullResult, error)
	// ClearPluginSearchItems 清除插件在 app.db 搜索投影中的全部条目（卸载/停用清理）。
	ClearPluginSearchItems(pluginID string) error
	// SyncPluginSearchItems 兼容旧 RPC 的全量补推（开关重新开启时使用）。
	SyncPluginSearchItems(pluginID string, items []model.SearchItem) (int, error)
}

// SetPluginDataService 设置插件数据写入端（由 Kernel 注入）。
func (m *Manager) SetPluginDataService(s PluginDataService) {
	m.pluginData = s
}

// SetCrashReporter 设置崩溃熔断上报端（由 Kernel 注入，转发到通知中心）。
func (m *Manager) SetCrashReporter(reporter func(pluginID string)) {
	m.crashReporter = reporter
}

// pluginDataHandler 读取已注入的插件数据写入端；未注入时返回 nil（同包 RPC 方法使用）。
func (m *Manager) pluginDataHandler() PluginDataService {
	return m.pluginData
}

// indexProgressSinkHandler 读取已注入的进度写入端；未注入时返回 nil（同包 RPC 方法使用）。
func (m *Manager) indexProgressSinkHandler() IndexProgressSink {
	return m.indexProgressSink
}

// PublishIndexProgress 本地模式（插件进程内）直连进度写入端；远程模式走 ParentRPC。
func (m *Manager) PublishIndexProgress(ev event.IndexProgressEvent) error {
	sink := m.indexProgressSink
	if sink == nil {
		return fmt.Errorf("主程序索引进度通道不可用")
	}
	return sink.PublishIndexProgress(ev)
}

// aiPublicHandler 读取已注入的公共 AI 处理器；未注入时返回 nil（同包 RPC 方法使用）。
func (m *Manager) aiPublicHandler() AIPublicHandler {
	return m.aiPublic
}

// GetSearchHistory 获取搜索历史关键词
func (m *Manager) GetSearchHistory(limit int) ([]string, error) {
	if m.searchHistoryProvider == nil {
		return nil, nil
	}
	return m.searchHistoryProvider(limit)
}

// SetHotFilesProvider 设置热清单提供者（由 Kernel 注入，冷热分离阶段一）
func (m *Manager) SetHotFilesProvider(fn func(limit int, quantile float64) []HotFileItem) {
	m.hotFilesProvider = fn
}

// GetHotFiles 获取热清单；未注入（热度未启用）时返回 nil，插件按旧逻辑判定热区
func (m *Manager) GetHotFiles(limit int, quantile float64) []HotFileItem {
	if m.hotFilesProvider == nil {
		return nil
	}
	return m.hotFilesProvider(limit, quantile)
}

// ListPlugins 列出所有插件（用于前端）
func (m *Manager) ListPlugins() []*PluginEntryDTO {
	return m.registry.ListAllDTO()
}
