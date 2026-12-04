package plugin

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"net/rpc"
	"net/rpc/jsonrpc"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/data"
	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
	"github.com/a508729728-maker/trace-local-ai/internal/event"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin/embedrules"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ——— RPC 参数/返回类型（双向 RPC 序列化）———

// GetVectorDataArgs 子进程请求向量数据时的参数
type GetVectorDataArgs struct {
	Token string
	// Scope 索引范围（目录白名单，已由插件侧归一化）。为空表示不限制，
	// 主进程据此在遍历阶段前置过滤，避免把范围外文件塞进 RPC 帧。
	Scope []string
}

// GetVectorDataReply 主进程返回向量数据的响应
type GetVectorDataReply struct {
	Files    []VectorFileEntry
	Keywords []string
}

// MediaFileEntry 媒体文件条目（主程序→插件的轻量元数据，不含文件内容）
type MediaFileEntry struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	// ModTime 修改时间（Unix 秒）。索引侧 FileInfo.ModifiedTime 为 Unix 毫秒，
	// 出口经 toMediaFileEntry 统一换算，插件侧一律按秒消费。
	ModTime int64  `json:"mod_time"`
	Ext     string `json:"ext"`
	Kind    string `json:"kind"` // image | video | audio
}

// toMediaFileEntry 由索引 FileInfo 生成媒体清单契约条目。
// 索引 ModifiedTime 为 Unix 毫秒（scanner/metadata_writer 均 UnixMilli），
// 契约统一为 Unix 秒，与增量推送路径（dispatchMediaIngest 的 ModTime().Unix()）一致。
func toMediaFileEntry(fi model.FileInfo) MediaFileEntry {
	return MediaFileEntry{
		Path:    fi.Path,
		Name:    fi.Name,
		Size:    fi.Size,
		ModTime: fi.ModifiedTime / 1000,
		Ext:     fi.Extension,
		Kind:    string(MediaKindOf(fi.Extension)),
	}
}

// GetMediaFilesArgs 子进程请求媒体文件清单时的参数
type GetMediaFilesArgs struct {
	Token string
}

// GetMediaFilesReply 主进程返回媒体文件清单
type GetMediaFilesReply struct {
	Files []MediaFileEntry
}

// LLMConfigEntry 全局大模型配置条目（主程序权威数据；API Key 由主进程解密后下发，
// 子进程无需、也不应直接读取 app_config.json）
type LLMConfigEntry struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Provider string `json:"provider"`
	APIKey   string `json:"api_key"`
	BaseURL  string `json:"base_url"`
	Model    string `json:"model"`
}

// GetLLMConfigsArgs 子进程拉取全局大模型配置时的参数
type GetLLMConfigsArgs struct {
	Token string
}

// GetLLMConfigsReply 主进程返回的全局大模型配置列表与默认模型 ID
type GetLLMConfigsReply struct {
	Configs   []LLMConfigEntry
	DefaultID string
}

// GetLLMFailoverSettingsArgs 子进程拉取「多模型自动容灾」设置时的参数
type GetLLMFailoverSettingsArgs struct {
	Token string
}

// GetLLMFailoverSettingsReply 多模型自动容灾设置。
// 容灾策略由主程序设置页统一管理，插件只读执行，避免双端各存一份出现漂移；
// 延迟阈值由插件侧固定默认值决定，不下发。
type GetLLMFailoverSettingsReply struct {
	Enabled bool
}

// OCRModelConfig 云端 OCR 模型配置条目（主程序权威数据；API Key 解密后下发）
type OCRModelConfig struct {
	Provider string `json:"provider"`
	APIKey   string `json:"api_key"`
	BaseURL  string `json:"base_url"`
	Model    string `json:"model"`
}

// RerankModelConfig 重排模型配置条目（主程序权威数据；API Key 解密后下发）
type RerankModelConfig struct {
	Enabled  bool   `json:"enabled"`
	Provider string `json:"provider"`
	APIKey   string `json:"api_key"`
	BaseURL  string `json:"base_url"`
	Model    string `json:"model"`
	TopN     int    `json:"top_n"` // 0 = 使用默认值
}

// GetOCRModelSettingsArgs 子进程拉取 OCR/重排模型配置时的参数
type GetOCRModelSettingsArgs struct {
	Token string
}

// GetOCRModelSettingsReply 主进程返回的 OCR/重排模型配置（未配置时对应指针为 nil）
type GetOCRModelSettingsReply struct {
	OCR    *OCRModelConfig
	Rerank *RerankModelConfig
}

// TriggerHookArgs 子进程请求主进程转发触发其它插件钩子时的参数
// （进程隔离下子进程无法直接调用兄弟插件，统一经主进程 HookManager 路由）
type TriggerHookArgs struct {
	Token  string
	Event  string
	Params string
}

// TriggerHookReply 主进程转发触发钩子的响应
type TriggerHookReply struct {
	Result string
}

// ——— 主程序前端 UI 动作（插件 → 主程序窗口）———

// UIActionKnowledgeCreate 插件请求主程序前置窗口并跳转到「知识库创建」界面。
// 拾趣插件（剪贴板/笔记）窗口独立于主程序，无法自行切换主程序页面，
// 只能经此动作通道请求主程序代为展示。
const UIActionKnowledgeCreate = "knowledge.create"

// RequestMainUIArgs 子进程请求主进程执行前端 UI 动作的参数
type RequestMainUIArgs struct {
	Token  string
	Action string
	Params string
}

// RequestMainUIReply 主进程执行 UI 动作的结果
type RequestMainUIReply struct {
	OK bool
}

// ——— 网址导航手动推送（插件 → 主程序只读快照）———

// PushNavSitesArgs 子进程推送站点快照的参数。
// Scope=all 全量替换；Scope=category 仅替换 CategoryID 对应的分类。
// 只在用户手动点击「推送到主程序」时调用，不参与任何自动同步。
type PushNavSitesArgs struct {
	Token      string
	Plugin     string // 调用方工厂 id，仅允许 nav
	Scope      string
	CategoryID int64
	Groups     []model.NavSiteGroup
}

// PushNavSitesReply 站点快照接收结果
type PushNavSitesReply struct {
	Accepted int
	Total    int
	Message  string
}

// ——— 插件搜索数据自动同步（插件 → 主程序 FTS 白名单通道）———

// SyncPluginSearchItemsArgs 子进程同步搜索条目的参数（增量 upsert，非全量）。
// 触发时机：插件内数据发生新增/修改时（如书签增改），单批 ≤100 条；
// Payload（URL/笔记ID）是唯一键组成部分，重复推送幂等覆盖。
type SyncPluginSearchItemsArgs struct {
	Token  string
	Plugin string             // 调用方工厂 id（白名单校验，source 由此固定）
	Items  []model.SearchItem // 只取 Type/Title/Subtitle/Icon/Action/Payload/Score
}

// SyncPluginSearchItemsReply 同步结果
type SyncPluginSearchItemsReply struct {
	Accepted int
	Message  string
}

// RemovePluginSearchItemsArgs 子进程请求清理自己全部推送数据的参数。
// 触发时机：插件内数据删除、或用户关闭「同步至全局搜索」开关。
type RemovePluginSearchItemsArgs struct {
	Token  string
	Plugin string
}

// RemovePluginSearchItemsReply 清理结果
type RemovePluginSearchItemsReply struct {
	Message string
}

// ——— 切片正文上报（插件 → 主程序 file_chunks 切片库）———

// PushFileChunksArgs 子进程上报切片正文批次的参数。
// 单批 ≤200 条或 ≤1MB（服务端复核），FileID 由服务端按调用方 Session 覆盖，
// 防止插件伪造他人 file_id 覆盖切片。
type PushFileChunksArgs struct {
	Token  string
	Plugin string // 调用方工厂 id（白名单校验，当前仅 vector）
	FileID string // 与向量索引 file_id 一致（即文件路径）
	Path   string // 仅用于日志排查，可为空
	Chunks []model.ChunkRecord
}

// PushFileChunksReply 切片批次接收结果
type PushFileChunksReply struct {
	Accepted int
	Message  string
}

// ——— 索引进度上报（插件 → 主程序前端，大文件流水线 P0 §3.6）———

// PushIndexProgressArgs 子进程上报单文件索引进度的参数。
// 单条事件即一个阶段/片段进度，插件侧已按 200ms 节流，服务端只做字段规范化。
type PushIndexProgressArgs struct {
	Token  string
	Plugin string // 调用方工厂 id（白名单校验，当前仅 vector）
	Event  event.IndexProgressEvent
}

// PushIndexProgressReply 进度接收结果
type PushIndexProgressReply struct {
	Message string
}

// ——— 主索引快照导出（插件 → 主程序 VACUUM INTO 通道，vector.backup_create 专用）———

// ExportIndexSnapshotArgs 子进程请求主索引 SQLite 一致性快照的参数。
// DestPath 由插件指定（自身 backups 目录下固定命名），主进程校验其必须位于应用数据根内。
type ExportIndexSnapshotArgs struct {
	Token    string
	Plugin   string // 调用方工厂 id（白名单校验，当前仅 vector）
	DestPath string // 快照输出绝对路径（VACUUM INTO 目标，须不存在）
}

// ExportIndexSnapshotReply 主进程返回快照导出结果（含行数与主程序版本号，供 manifest 记录）
type ExportIndexSnapshotReply struct {
	OK         bool
	Message    string
	FTSRows    int64
	ChunkRows  int64
	AppVersion string
}

// ——— 插件业务数据面（ParentRPC data.push / data.ack）———

// PushPluginDataArgs 插件批量写入业务数据（笔记/链接/待办/历史/分类）的参数。
// PluginID 必须与本次会话 Token 绑定的工厂 id 一致（42904），插件不可自证身份。
type PushPluginDataArgs struct {
	Token          string
	PluginID       string
	Entity         string
	IdempotencyKey string
	Records        []data.Record
}

// PushPluginDataReply 写入回执（幂等重放返回首次结果）
type PushPluginDataReply struct {
	Applied        int
	Skipped        int
	Conflicts      int
	ServerRev      map[string]int64
	ConflictDetail []data.ConflictDetail
	Message        string
}

// AckPluginDataArgs 清理已消费幂等回执的参数（键优先；否则按 Before；均空则清空本插件回执）。
type AckPluginDataArgs struct {
	Token           string
	PluginID        string
	Entity          string
	IdempotencyKeys []string
	Before          string
}

// AckPluginDataReply 回执清理结果
type AckPluginDataReply struct {
	Removed int64
	Message string
}

// PullPluginDataArgs 插件只读分页拉取本插件数据（data.pull）的参数。
// Cursor 为空表示从头拉取（重装/首次启动重建本地缓存）；HasMore 时调用方回传 NextCursor。
type PullPluginDataArgs struct {
	Token    string
	PluginID string
	Entity   string
	Cursor   string
	Limit    int
	// LocalIDs 非空时按 id 精确拉取（冲突回填），忽略 Cursor。
	LocalIDs []string
}

// PullPluginDataReply 一页拉取结果（含软删记录，插件据此移除本地缓存）
type PullPluginDataReply struct {
	Records    []data.PullRecord
	NextCursor string
	HasMore    bool
	Message    string
}

const (
	// maxChunkUploadBatch 单批切片条数上限（与服务端切片入库的 500 条/事务错开，留合并空间）
	maxChunkUploadBatch = 200
	// maxChunkUploadBytes 单批正文字节上限（防止单次 RPC 帧过大拖慢插件进程）
	maxChunkUploadBytes = 1 << 20
)

// fileChunkUploadWhitelist 允许上报切片正文的插件工厂 id 白名单。
var fileChunkUploadWhitelist = map[string]struct{}{
	PluginIDVector: {},
}

// HotFileItem 热清单条目（主进程 → 插件，冷热分离阶段一）。
// ID 为路径规范化摘要（canonicalHash）；Paths 是同一文件在索引写入时的原始路径写法
// （LanceDB 的 file_id 就是原始路径，where 必须逐字匹配，故必须下发变体展开）。
type HotFileItem struct {
	ID    string   `json:"id"`
	Paths []string `json:"paths"`
	Score float64  `json:"score"`
}

// GetHotFilesArgs 子进程拉取热清单的参数（Quantile<=0 时由主程序按配置决定）
type GetHotFilesArgs struct {
	Token    string
	Limit    int
	Quantile float64
}

// GetHotFilesReply 主进程返回的热清单（热度关闭时 Items 为空，插件按旧的 mtime/历史判定）
type GetHotFilesReply struct {
	Items []HotFileItem
}

// ——— ParentRPCService（主进程侧，注册到 net/rpc 供子进程调用）———

// ParentRPCService 暴露给子进程的 RPC 方法
type ParentRPCService struct {
	mu     sync.RWMutex
	tokens map[string]bool // 有效的 session token 集合
	// tokenPlugins token → 绑定的插件工厂 id。data.push/data.ack 以绑定值作为权威
	// plugin_id（读域/写域限制，铁律 L7）；未绑定的 token 不允许访问数据面。
	tokenPlugins map[string]string
	manager      *Manager
}

// GetVectorData 子进程拉取向量索引文件列表和搜索关键词。
//
// 内存优化（v0.2.24）：主进程侧用 Pebble 记录自带的 Size/IsDirectory 做可索引
// 前置过滤（embedrules.IsIndexablePath，免 Stat），只把可索引文件传给子进程。
// 86 万文件场景实测可索引占比 ~19%，叠加 Name/Priority 不再填充（omitempty），
// RPC 单帧 JSON 从 ~130MB 降到 ~7MB，双进程瞬时内存峰值削减 ~300MB+
// （此前是插件进程静默死亡 OOM 的主要诱因）。插件侧保留同一规则兜底复核。
func (s *ParentRPCService) GetVectorData(args *GetVectorDataArgs, reply *GetVectorDataReply) error {
	s.mu.RLock()
	valid := s.tokens[args.Token]
	s.mu.RUnlock()
	if !valid {
		return pkgerrors.WrapWithCode(fmt.Errorf("unauthorized: invalid session token"), pkgerrors.CodePermissionDenied)
	}

	var files []VectorFileEntry
	// 索引范围（目录白名单）在此一次性编译：为空时 IsIndexablePathInScope 与
	// IsIndexablePath 完全等价，现网默认行为不变；配置范围后 RPC 体量随范围收窄。
	scope := embedrules.CompileScope(args.Scope)
	// 过滤统计（v1.0 瘦身方案 P0）：按拒绝原因聚合计数，全量遍历结束后输出一条汇总日志，
	// 用于量化黑名单/白名单各环节砍掉的无效文件数，验证瘦身收益。
	var total, dirs int
	filteredBy := map[string]int{}
	if err := s.manager.IterateAllFileInfo(func(fi model.FileInfo) error {
		if fi.IsDirectory {
			dirs++
			return nil
		}
		total++
		ok, reason := embedrules.Classify(fi.Path, fi.Size, scope)
		if !ok {
			filteredBy[reason]++
			return nil
		}
		files = append(files, VectorFileEntry{Path: fi.Path})
		return nil
	}); err != nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("iterate files: %w", err), pkgerrors.ErrParentRPCFail)
	}
	if s.manager.logger != nil {
		filtered := total - len(files)
		pct := 0.0
		if total > 0 {
			pct = float64(filtered) / float64(total) * 100
		}
		s.manager.logger.Infof(
			"[VectorData] 过滤统计: 文件总数=%d 通过=%d 被过滤=%d(%.1f%%) [黑名单目录=%d 扩展名=%d 空文件=%d 范围外=%d] 目录跳过=%d",
			total, len(files), filtered, pct,
			filteredBy[embedrules.ReasonSystemDir], filteredBy[embedrules.ReasonExtension],
			filteredBy[embedrules.ReasonEmpty], filteredBy[embedrules.ReasonOutOfScope], dirs)
	}

	keywords, err := s.manager.GetSearchHistory(50)
	if err != nil {
		keywords = nil
	}

	reply.Files = files
	reply.Keywords = keywords
	return nil
}

// GetHotFiles 子进程拉取热清单（冷热分离阶段一）。
// 清单只含 canonicalHash + 原始路径变体 + 分数，不含向量，体量约 800KB/5000 条。
func (s *ParentRPCService) GetHotFiles(args *GetHotFilesArgs, reply *GetHotFilesReply) error {
	s.mu.RLock()
	valid := s.tokens[args.Token]
	s.mu.RUnlock()
	if !valid {
		return pkgerrors.WrapWithCode(fmt.Errorf("unauthorized: invalid session token"), pkgerrors.CodePermissionDenied)
	}
	reply.Items = s.manager.GetHotFiles(args.Limit, args.Quantile)
	return nil
}

// GetMediaFiles 子进程拉取全量媒体文件清单（全息媒体库冷启动时的权威数据源）。
// 主进程侧完成媒体类型过滤（复用 MediaKindOf，规则单一数据源），
// 只把媒体文件传给子进程，避免把全部文件（可能数十万）塞进 RPC 帧。
func (s *ParentRPCService) GetMediaFiles(args *GetMediaFilesArgs, reply *GetMediaFilesReply) error {
	s.mu.RLock()
	valid := s.tokens[args.Token]
	s.mu.RUnlock()
	if !valid {
		return pkgerrors.WrapWithCode(fmt.Errorf("unauthorized: invalid session token"), pkgerrors.CodePermissionDenied)
	}

	var files []MediaFileEntry
	if err := s.manager.IterateAllFileInfo(func(fi model.FileInfo) error {
		if fi.IsDirectory {
			return nil
		}
		kind := MediaKindOf(fi.Extension)
		if kind == "" {
			return nil
		}
		// 系统/应用私有目录整树跳过：图片、音视频索引共用本清单，若不在此过滤，
		// Program Files / AppData / .dsh 等软件目录里的示例媒体会被当作媒体库内容
		// 送去 CLIP / 音视频索引（与文本侧 embedrules.IsIndexablePath 同一口径）。
		if embedrules.IsNonEmbeddablePath(fi.Path) {
			return nil
		}
		files = append(files, toMediaFileEntry(fi))
		return nil
	}); err != nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("iterate media files: %w", err), pkgerrors.ErrParentRPCFail)
	}

	reply.Files = files
	return nil
}

// GetLLMConfigs 子进程拉取设置页「大模型」配置（app_config.json llms 数组）。
// 进程隔离下子进程无法访问主程序内存配置，统一经此 RPC 按需拉取：
// 「设置页保存 → 插件立即生效」，且维持 app_config.json 由主进程单一写入的权威源约束。
func (s *ParentRPCService) GetLLMConfigs(args *GetLLMConfigsArgs, reply *GetLLMConfigsReply) error {
	s.mu.RLock()
	valid := s.tokens[args.Token]
	s.mu.RUnlock()
	if !valid {
		return pkgerrors.WrapWithCode(fmt.Errorf("unauthorized: invalid session token"), pkgerrors.CodePermissionDenied)
	}

	cm := s.manager.GetConfigManager()
	if cm == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("config manager unavailable"), pkgerrors.ErrParentRPCFail)
	}
	acs := cm.GetAppConfigManager()
	if acs == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("app config manager unavailable"), pkgerrors.ErrParentRPCFail)
	}

	for _, st := range acs.GetLLMConfigs() {
		reply.Configs = append(reply.Configs, LLMConfigEntry{
			ID:       st.ID,
			Name:     st.Name,
			Provider: st.Provider,
			APIKey:   st.APIKey,
			BaseURL:  st.BaseURL,
			Model:    st.Model,
		})
	}
	reply.DefaultID = acs.GetDefaultLLMID()
	return nil
}

// GetLLMFailoverSettings 子进程拉取「多模型自动容灾」开关（设置页统一管理）。
// 与 GetLLMConfigs 同理：主进程为权威数据源，设置页改动后插件重新拉取即生效。
func (s *ParentRPCService) GetLLMFailoverSettings(args *GetLLMFailoverSettingsArgs, reply *GetLLMFailoverSettingsReply) error {
	s.mu.RLock()
	valid := s.tokens[args.Token]
	s.mu.RUnlock()
	if !valid {
		return pkgerrors.WrapWithCode(fmt.Errorf("unauthorized: invalid session token"), pkgerrors.CodePermissionDenied)
	}

	cm := s.manager.GetConfigManager()
	if cm == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("config manager unavailable"), pkgerrors.ErrParentRPCFail)
	}
	acs := cm.GetAppConfigManager()
	if acs == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("app config manager unavailable"), pkgerrors.ErrParentRPCFail)
	}
	reply.Enabled = acs.GetAutoFailoverLLM()
	return nil
}

// GetOCRModelSettings 子进程拉取设置页「OCR/重排模型」配置（app_config.json ocr_model/rerank_model 单条节点）。
// 与 GetLLMConfigs 同理：主进程为唯一权威数据源，API Key 解密后下发，设置页保存后插件即时可见。
func (s *ParentRPCService) GetOCRModelSettings(args *GetOCRModelSettingsArgs, reply *GetOCRModelSettingsReply) error {
	s.mu.RLock()
	valid := s.tokens[args.Token]
	s.mu.RUnlock()
	if !valid {
		return pkgerrors.WrapWithCode(fmt.Errorf("unauthorized: invalid session token"), pkgerrors.CodePermissionDenied)
	}

	cm := s.manager.GetConfigManager()
	if cm == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("config manager unavailable"), pkgerrors.ErrParentRPCFail)
	}
	acs := cm.GetAppConfigManager()
	if acs == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("app config manager unavailable"), pkgerrors.ErrParentRPCFail)
	}

	if st := acs.GetOCRModel(); st != nil {
		reply.OCR = &OCRModelConfig{
			Provider: st.Provider,
			APIKey:   st.APIKey,
			BaseURL:  st.BaseURL,
			Model:    st.Model,
		}
	}
	if st := acs.GetRerankModel(); st != nil {
		reply.Rerank = &RerankModelConfig{
			Enabled:  st.Enabled,
			Provider: st.Provider,
			APIKey:   st.APIKey,
			BaseURL:  st.BaseURL,
			Model:    st.Model,
			TopN:     st.TopN,
		}
	}
	return nil
}

// TriggerHook 子进程请求主进程转发触发其它插件钩子（进程隔离下的跨插件调用通道）。
// 统一走 Manager.TriggerHook，天然复用事件白名单、熔断与心跳检查。
func (s *ParentRPCService) TriggerHook(args *TriggerHookArgs, reply *TriggerHookReply) error {
	s.mu.RLock()
	valid := s.tokens[args.Token]
	s.mu.RUnlock()
	if !valid {
		return pkgerrors.WrapWithCode(fmt.Errorf("unauthorized: invalid session token"), pkgerrors.CodePermissionDenied)
	}
	if !IsAllowedHookEvent(args.Event) {
		return pkgerrors.WrapWithCode(fmt.Errorf("event not allowed: %s", args.Event), pkgerrors.CodePermissionDenied)
	}

	result := s.manager.TriggerHook(args.Event, []byte(args.Params))
	reply.Result = string(result)
	return nil
}

// RequestMainUI 子进程请求主进程执行前端 UI 动作（如前置窗口并打开知识库创建界面）。
// 动作由 Kernel 注入的处理器执行；未注入或动作未知时返回错误，调用方按「主程序未响应」处理。
func (s *ParentRPCService) RequestMainUI(args *RequestMainUIArgs, reply *RequestMainUIReply) error {
	s.mu.RLock()
	valid := s.tokens[args.Token]
	s.mu.RUnlock()
	if !valid {
		return pkgerrors.WrapWithCode(fmt.Errorf("unauthorized: invalid session token"), pkgerrors.CodePermissionDenied)
	}
	if !s.manager.RequestMainUIAction(args.Action, args.Params) {
		return pkgerrors.WrapWithCode(fmt.Errorf("main UI action unavailable: %s", args.Action), pkgerrors.ErrParentRPCFail)
	}
	reply.OK = true
	return nil
}

// PushNavSites 接收网址导航插件推送的站点快照（用户手动触发）。
// 边界约束（有意为之）：
//   - 必须携带主程序下发的有效 session token；
//   - 仅允许 nav 工厂插件调用，其它插件一律拒绝；
//   - 主程序只写入自己的内存快照 + data/nav_sites.json，
//     绝不读取/写入插件目录与插件 nav.db，插件仍是唯一真相源。
func (s *ParentRPCService) PushNavSites(args *PushNavSitesArgs, reply *PushNavSitesReply) error {
	if args == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("invalid args"), pkgerrors.ErrBizParamInvalid)
	}
	s.mu.RLock()
	valid := s.tokens[args.Token]
	s.mu.RUnlock()
	if !valid {
		return pkgerrors.WrapWithCode(fmt.Errorf("unauthorized: invalid session token"), pkgerrors.CodePermissionDenied)
	}
	if strings.TrimSpace(args.Plugin) != "nav" {
		return pkgerrors.WrapWithCode(fmt.Errorf("forbidden: plugin %q is not allowed to push nav sites", args.Plugin), pkgerrors.CodePermissionDenied)
	}
	sink := s.manager.navSiteSinkHandler()
	if sink == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("主程序站点索引不可用"), pkgerrors.ErrParentRPCFail)
	}
	accepted, err := sink.ReplaceNavSites(args.Scope, args.CategoryID, args.Groups)
	if err != nil {
		return err
	}
	reply.Accepted = accepted
	for _, g := range args.Groups {
		reply.Total += len(g.Sites)
	}
	reply.Message = "ok"
	return nil
}

// pluginSourceWhitelist 允许推送搜索数据的插件工厂 id 白名单。
// 新插件接入时在此登记一行即可；不在名单内的一律拒绝，
// 防止任意子进程刷写主程序 FTS（source 固定为调用方工厂 id，无法伪造他人数据）。
var pluginSourceWhitelist = map[string]struct{}{
	"nav": {},
}

// SyncPluginSearchItems 接收插件推送的搜索条目（幂等 upsert 到 plugin_items_fts）。
// 边界约束（有意为之）：
//   - 必须携带主程序下发的有效 session token；
//   - 仅白名单插件可调用，source 由服务端按调用方身份固定写入；
//   - 容量上限/单批限流/字段截断/rowid 幂等统一由 FTS 层收口，此处不做二次校验。
func (s *ParentRPCService) SyncPluginSearchItems(args *SyncPluginSearchItemsArgs, reply *SyncPluginSearchItemsReply) error {
	if args == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("invalid args"), pkgerrors.ErrBizParamInvalid)
	}
	s.mu.RLock()
	valid := s.tokens[args.Token]
	s.mu.RUnlock()
	if !valid {
		return pkgerrors.WrapWithCode(fmt.Errorf("unauthorized: invalid session token"), pkgerrors.CodePermissionDenied)
	}
	pluginID := strings.TrimSpace(args.Plugin)
	if _, ok := pluginSourceWhitelist[pluginID]; !ok {
		return pkgerrors.WrapWithCode(fmt.Errorf("forbidden: plugin %q is not allowed to sync search items", pluginID), pkgerrors.CodePermissionDenied)
	}
	sink := s.manager.pluginSearchSinkHandler()
	pd := s.manager.pluginDataHandler()
	if sink == nil && pd == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("主程序搜索索引不可用"), pkgerrors.ErrParentRPCFail)
	}
	// P3：搜索投影落 app.db（主路径）；旧 fts_index.db 同步写入，保持回滚能力。
	if pd != nil {
		if _, err := pd.SyncPluginSearchItems(pluginID, args.Items); err != nil {
			return err
		}
	}
	if sink != nil {
		if err := sink.SyncPluginItems(pluginID, args.Items); err != nil {
			return err
		}
	}
	reply.Accepted = len(args.Items)
	reply.Message = "ok"
	return nil
}

// RemovePluginSearchItems 清空指定插件的全部推送数据（数据删除/关闭同步时调用，幂等）。
// 注意：卸载/停用插件时主程序还会在 UnloadPlugin 处主动兜底清理，不依赖插件自觉调用本方法。
func (s *ParentRPCService) RemovePluginSearchItems(args *RemovePluginSearchItemsArgs, reply *RemovePluginSearchItemsReply) error {
	if args == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("invalid args"), pkgerrors.ErrBizParamInvalid)
	}
	s.mu.RLock()
	valid := s.tokens[args.Token]
	s.mu.RUnlock()
	if !valid {
		return pkgerrors.WrapWithCode(fmt.Errorf("unauthorized: invalid session token"), pkgerrors.CodePermissionDenied)
	}
	pluginID := strings.TrimSpace(args.Plugin)
	if _, ok := pluginSourceWhitelist[pluginID]; !ok {
		return pkgerrors.WrapWithCode(fmt.Errorf("forbidden: plugin %q is not allowed to remove search items", pluginID), pkgerrors.CodePermissionDenied)
	}
	sink := s.manager.pluginSearchSinkHandler()
	pd := s.manager.pluginDataHandler()
	if sink == nil && pd == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("主程序搜索索引不可用"), pkgerrors.ErrParentRPCFail)
	}
	if pd != nil {
		if err := pd.ClearPluginSearchItems(pluginID); err != nil {
			return err
		}
	}
	if sink != nil {
		if err := sink.ClearPluginItems(pluginID); err != nil {
			return err
		}
	}
	reply.Message = "ok"
	return nil
}

// PushFileChunks 接收向量插件上报的切片正文批次（P0 §3.2）。
//
// 边界约束（有意为之）：
//   - 必须携带主程序下发的有效 session token；
//   - 仅 vector 工厂插件可调用（防止任意子进程刷写主程序切片库）；
//   - FileID 由服务端覆盖为请求方声明值，单批条数/字节双限流；
//   - 主程序只把批次转发到 EventBus（非阻塞），落库由切片入库服务串行完成。
func (s *ParentRPCService) PushFileChunks(args *PushFileChunksArgs, reply *PushFileChunksReply) error {
	if args == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("invalid args"), pkgerrors.ErrBizParamInvalid)
	}
	s.mu.RLock()
	valid := s.tokens[args.Token]
	s.mu.RUnlock()
	if !valid {
		return pkgerrors.WrapWithCode(fmt.Errorf("unauthorized: invalid session token"), pkgerrors.CodePermissionDenied)
	}
	pluginID := strings.TrimSpace(args.Plugin)
	if _, ok := fileChunkUploadWhitelist[pluginID]; !ok {
		return pkgerrors.WrapWithCode(fmt.Errorf("forbidden: plugin %q is not allowed to push file chunks", pluginID), pkgerrors.CodePermissionDenied)
	}

	fileID := strings.TrimSpace(args.FileID)
	if fileID == "" {
		return pkgerrors.WrapWithCode(fmt.Errorf("invalid args: empty file id"), pkgerrors.ErrBizParamInvalid)
	}
	if len(args.Chunks) == 0 {
		reply.Message = "empty"
		return nil
	}
	if len(args.Chunks) > maxChunkUploadBatch {
		return pkgerrors.WrapWithCode(fmt.Errorf("invalid args: %d chunks exceeds batch limit %d", len(args.Chunks), maxChunkUploadBatch), pkgerrors.ErrBizParamInvalid)
	}

	totalBytes := 0
	for i := range args.Chunks {
		if args.Chunks[i].ChunkIndex < 0 {
			return pkgerrors.WrapWithCode(fmt.Errorf("invalid args: negative chunk index"), pkgerrors.ErrBizParamInvalid)
		}
		args.Chunks[i].FileID = fileID // 服务端权威覆盖，防止伪造 file_id
		totalBytes += len(args.Chunks[i].Text)
	}
	if totalBytes > maxChunkUploadBytes {
		return pkgerrors.WrapWithCode(fmt.Errorf("invalid args: %d bytes exceeds batch limit %d", totalBytes, maxChunkUploadBytes), pkgerrors.ErrBizParamInvalid)
	}

	sink := s.manager.fileChunkSinkHandler()
	if sink == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("主程序切片索引不可用"), pkgerrors.ErrParentRPCFail)
	}
	if err := sink.PublishFileChunks(event.VectorChunksEvent{
		FileID: fileID,
		Path:   args.Path,
		Chunks: args.Chunks,
	}); err != nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("publish file chunks: %w", err), pkgerrors.ErrParentRPCFail)
	}
	reply.Accepted = len(args.Chunks)
	reply.Message = "ok"
	return nil
}

// PushIndexProgress 接收向量插件上报的索引进度（P0 §3.6）。
//
// 边界约束与 PushFileChunks 一致：有效 session token + vector 白名单。
// 事件只驱动前端可视化，字段做最小规范化（非法百分比夹到 0~100），
// 通道不可用时返回错误，插件侧只告警不阻断索引。
func (s *ParentRPCService) PushIndexProgress(args *PushIndexProgressArgs, reply *PushIndexProgressReply) error {
	if args == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("invalid args"), pkgerrors.ErrBizParamInvalid)
	}
	s.mu.RLock()
	valid := s.tokens[args.Token]
	s.mu.RUnlock()
	if !valid {
		return pkgerrors.WrapWithCode(fmt.Errorf("unauthorized: invalid session token"), pkgerrors.CodePermissionDenied)
	}
	pluginID := strings.TrimSpace(args.Plugin)
	if _, ok := fileChunkUploadWhitelist[pluginID]; !ok {
		return pkgerrors.WrapWithCode(fmt.Errorf("forbidden: plugin %q is not allowed to push index progress", pluginID), pkgerrors.CodePermissionDenied)
	}

	ev := args.Event
	ev.FileID = strings.TrimSpace(ev.FileID)
	if ev.FileID == "" {
		return pkgerrors.WrapWithCode(fmt.Errorf("invalid args: empty file id"), pkgerrors.ErrBizParamInvalid)
	}
	if ev.Percent < 0 {
		ev.Percent = 0
	}
	if ev.Percent > 100 {
		ev.Percent = 100
	}
	if ev.At <= 0 {
		ev.At = time.Now().UnixMilli()
	}

	sink := s.manager.indexProgressSinkHandler()
	if sink == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("主程序索引进度通道不可用"), pkgerrors.ErrParentRPCFail)
	}
	if err := sink.PublishIndexProgress(ev); err != nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("publish index progress: %w", err), pkgerrors.ErrParentRPCFail)
	}
	reply.Message = "ok"
	return nil
}

// ExportIndexSnapshot 主索引 SQLite 一致性快照导出（vector.backup_create 链路专用）。
//
// 边界约束（与 PushFileChunks 同源）：
//   - 必须携带主程序下发的有效 session token；
//   - 仅 vector 工厂插件可调用；
//   - DestPath 必须位于应用数据根目录内（防止任意路径写入）；
//   - 实际导出由注入的 IndexSnapshotter（search.FTSIndex）以 VACUUM INTO 完成，
//     插件进程绝不直读/直写主程序 SQLite 文件。
func (s *ParentRPCService) ExportIndexSnapshot(args *ExportIndexSnapshotArgs, reply *ExportIndexSnapshotReply) error {
	if args == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("invalid args"), pkgerrors.ErrBizParamInvalid)
	}
	s.mu.RLock()
	valid := s.tokens[args.Token]
	s.mu.RUnlock()
	if !valid {
		return pkgerrors.WrapWithCode(fmt.Errorf("unauthorized: invalid session token"), pkgerrors.CodePermissionDenied)
	}
	pluginID := strings.TrimSpace(args.Plugin)
	if _, ok := fileChunkUploadWhitelist[pluginID]; !ok {
		return pkgerrors.WrapWithCode(fmt.Errorf("forbidden: plugin %q is not allowed to export index snapshot", pluginID), pkgerrors.CodePermissionDenied)
	}

	dest := strings.TrimSpace(args.DestPath)
	if dest == "" || !filepath.IsAbs(dest) {
		return pkgerrors.WrapWithCode(fmt.Errorf("invalid args: dest path must be absolute"), pkgerrors.ErrBizParamInvalid)
	}
	// 路径围栏：快照只允许落在应用数据根内（插件 backups 目录就在其下）
	rootClean := filepath.Clean(utils.GetAppDataRoot())
	destClean := filepath.Clean(dest)
	if destClean != rootClean && !strings.HasPrefix(destClean, rootClean+string(os.PathSeparator)) {
		return pkgerrors.WrapWithCode(fmt.Errorf("forbidden: dest path outside app data root"), pkgerrors.CodePermissionDenied)
	}

	snap := s.manager.indexSnapshotterHandler()
	if snap == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("主程序索引快照导出端不可用"), pkgerrors.ErrParentRPCFail)
	}
	ftsRows, chunkRows, appVersion, err := snap.ExportIndexSnapshot(dest)
	if err != nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("export index snapshot: %w", err), pkgerrors.ErrParentRPCFail)
	}
	reply.OK = true
	reply.Message = "ok"
	reply.FTSRows = ftsRows
	reply.ChunkRows = chunkRows
	reply.AppVersion = appVersion
	return nil
}

// ——— 插件业务数据面（data.* 命名空间）———

// DataRPCService 插件业务数据面。以独立服务名 "data" 注册，
// 子进程调用名即 data.push / data.ack（与《API接口契约_v1.1.md》第 12 章一致）。
//
// 鉴权链路：session token（必须已绑定 plugin 工厂 id）→ data_scopes 准入 → internal/data.Service。
// 插件无法自证身份：请求里的 plugin_id 只用于与 Token 绑定值比对，不一致直接 42904。
type DataRPCService struct {
	parent *ParentRPCService
}

// Push 处理 data.push：批量 upsert/delete（单批 ≤100 条，整批事务）。
func (s *DataRPCService) Push(args *PushPluginDataArgs, reply *PushPluginDataReply) error {
	if args == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("invalid args"), pkgerrors.ErrBizParamInvalid)
	}
	pluginID, err := s.parent.authorizeDataCaller(args.Token, args.PluginID)
	if err != nil {
		return err
	}
	scopes, err := s.parent.dataScopesOf(pluginID)
	if err != nil {
		return err
	}
	svc := s.parent.pluginDataHandler()
	if svc == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("主程序插件数据存储不可用"), pkgerrors.ErrParentRPCFail)
	}

	res, err := svc.Push(data.PushRequest{
		PluginID:       pluginID,
		Entity:         args.Entity,
		IdempotencyKey: args.IdempotencyKey,
		Records:        args.Records,
	}, scopes)
	if err != nil {
		return err
	}
	reply.Applied = res.Applied
	reply.Skipped = res.Skipped
	reply.Conflicts = res.Conflicts
	reply.ServerRev = res.ServerRev
	reply.ConflictDetail = res.ConflictDetail
	reply.Message = "ok"
	return nil
}

// Ack 处理 data.ack：清理本插件已消费的幂等回执（幂等）。
func (s *DataRPCService) Ack(args *AckPluginDataArgs, reply *AckPluginDataReply) error {
	if args == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("invalid args"), pkgerrors.ErrBizParamInvalid)
	}
	pluginID, err := s.parent.authorizeDataCaller(args.Token, args.PluginID)
	if err != nil {
		return err
	}
	svc := s.parent.pluginDataHandler()
	if svc == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("主程序插件数据存储不可用"), pkgerrors.ErrParentRPCFail)
	}

	res, err := svc.Ack(data.AckRequest{
		PluginID:        pluginID,
		Entity:          args.Entity,
		IdempotencyKeys: args.IdempotencyKeys,
		Before:          args.Before,
	})
	if err != nil {
		return err
	}
	reply.Removed = res.Removed
	reply.Message = "ok"
	return nil
}

// Pull 处理 data.pull：只读分页拉取本插件域内数据（游标增量，含软删记录）。
func (s *DataRPCService) Pull(args *PullPluginDataArgs, reply *PullPluginDataReply) error {
	if args == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("invalid args"), pkgerrors.ErrBizParamInvalid)
	}
	pluginID, err := s.parent.authorizeDataCaller(args.Token, args.PluginID)
	if err != nil {
		return err
	}
	scopes, err := s.parent.dataScopesOf(pluginID)
	if err != nil {
		return err
	}
	svc := s.parent.pluginDataHandler()
	if svc == nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("主程序插件数据存储不可用"), pkgerrors.ErrParentRPCFail)
	}

	res, err := svc.Pull(data.PullRequest{
		PluginID: pluginID,
		Entity:   args.Entity,
		Cursor:   args.Cursor,
		Limit:    args.Limit,
		LocalIDs: args.LocalIDs,
	}, scopes)
	if err != nil {
		return err
	}
	reply.Records = res.Records
	reply.NextCursor = res.NextCursor
	reply.HasMore = res.HasMore
	reply.Message = "ok"
	return nil
}

// authorizeDataCaller 校验 token 并核对请求 plugin_id 与绑定值一致；返回权威 plugin_id。
func (s *ParentRPCService) authorizeDataCaller(token, requested string) (string, error) {
	s.mu.RLock()
	valid := s.tokens[token]
	bound := s.tokenPlugins[token]
	s.mu.RUnlock()

	if !valid {
		return "", pkgerrors.WrapWithCode(fmt.Errorf("unauthorized: invalid session token"), pkgerrors.CodePermissionDenied)
	}
	if bound == "" {
		return "", pkgerrors.WrapWithCode(fmt.Errorf("session token 未绑定插件身份，禁止访问数据面"), pkgerrors.ErrDataSourceMismatch)
	}
	requested = strings.TrimSpace(requested)
	if requested == "" {
		return "", pkgerrors.WrapWithCode(fmt.Errorf("缺少 plugin_id"), pkgerrors.ErrDataSourceMismatch)
	}
	if requested != bound {
		return "", pkgerrors.WrapWithCode(
			fmt.Errorf("plugin_id %q 与 token 绑定的 %q 不一致", requested, bound), pkgerrors.ErrDataSourceMismatch)
	}
	return bound, nil
}

// dataScopesOf 读取插件声明的数据能力（plugin.json.data_scopes）；未声明直接拒绝。
func (s *ParentRPCService) dataScopesOf(pluginID string) ([]string, error) {
	if s.manager == nil {
		return nil, pkgerrors.WrapWithCode(fmt.Errorf("插件管理器未初始化"), pkgerrors.ErrParentRPCFail)
	}
	cm := s.manager.GetConfigManager()
	if cm == nil {
		return nil, pkgerrors.WrapWithCode(fmt.Errorf("插件配置管理器未初始化"), pkgerrors.ErrDataMaintenance)
	}
	cfg, ok := cm.GetConfigByInternalID(pluginID)
	if !ok {
		return nil, pkgerrors.WrapWithCode(
			fmt.Errorf("插件 %s 配置未加载，无法校验 data_scopes", pluginID), pkgerrors.ErrDataSchemaInvalid)
	}
	if len(cfg.DataScopes) == 0 {
		return nil, pkgerrors.WrapWithCode(
			fmt.Errorf("插件 %s 未在 plugin.json 声明 data_scopes", pluginID), pkgerrors.ErrDataSchemaInvalid)
	}
	return cfg.DataScopes, nil
}

// pluginDataHandler 读取已注入的插件数据写入端（未注入返回 nil，由调用方转 40005）。
func (s *ParentRPCService) pluginDataHandler() PluginDataService {
	return s.manager.pluginDataHandler()
}

func (s *ParentRPCService) addToken(token string) {
	s.mu.Lock()
	s.tokens[token] = true
	delete(s.tokenPlugins, token)
	s.mu.Unlock()
}

// addTokenForPlugin 注册 token 并绑定插件工厂 id（数据面读写域校验依据）。
func (s *ParentRPCService) addTokenForPlugin(token, pluginID string) {
	s.mu.Lock()
	s.tokens[token] = true
	if pluginID != "" {
		s.tokenPlugins[token] = pluginID
	} else {
		delete(s.tokenPlugins, token)
	}
	s.mu.Unlock()
}

func (s *ParentRPCService) revokeToken(token string) {
	s.mu.Lock()
	delete(s.tokens, token)
	delete(s.tokenPlugins, token)
	s.mu.Unlock()
}

// ——— ParentRPCServer（主进程侧，TCP 监听器）———

// ParentRPCServer 主进程侧的 TCP JSON-RPC 服务端，供子进程连接并调用
type ParentRPCServer struct {
	listener net.Listener
	service  *ParentRPCService
	addr     string
	done     chan struct{}
}

// NewParentRPCServer 创建并启动父进程 RPC 服务端（监听 127.0.0.1:0 随机端口）
func NewParentRPCServer(manager *Manager) (*ParentRPCServer, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, pkgerrors.WrapWithCode(fmt.Errorf("parent rpc listen: %w", err), pkgerrors.ErrParentRPCFail)
	}

	service := &ParentRPCService{
		tokens:       make(map[string]bool),
		tokenPlugins: make(map[string]string),
		manager:      manager,
	}

	rpcSrv := rpc.NewServer()
	if err := rpcSrv.RegisterName("ParentRPC", service); err != nil {
		listener.Close()
		return nil, pkgerrors.WrapWithCode(fmt.Errorf("register ParentRPC: %w", err), pkgerrors.ErrParentRPCFail)
	}
	// 数据面独立命名空间：data.push / data.ack（与契约文档方法名一致）
	if err := rpcSrv.RegisterName("data", &DataRPCService{parent: service}); err != nil {
		listener.Close()
		return nil, pkgerrors.WrapWithCode(fmt.Errorf("register data rpc: %w", err), pkgerrors.ErrParentRPCFail)
	}

	srv := &ParentRPCServer{
		listener: listener,
		service:  service,
		addr:     listener.Addr().String(),
		done:     make(chan struct{}),
	}

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				select {
				case <-srv.done:
					return
				default:
				}
				return
			}
			go rpcSrv.ServeCodec(jsonrpc.NewServerCodec(conn))
		}
	}()

	return srv, nil
}

// NewToken 生成并注册一个新的 session token（16 字节随机 hex）。
// 未绑定插件身份：可调用 ParentRPC.* 的既有方法，但禁止访问 data.* 数据面。
func (s *ParentRPCServer) NewToken() string {
	return s.newToken("")
}

// NewTokenForPlugin 生成并注册一个绑定插件工厂 id 的 session token。
// 插件的父进程会话（RemotePlugin / AppPlugin 启动时）必须使用本方法，
// 否则 data.push/data.ack 会以 42904 拒绝（Token 未绑定身份）。
func (s *ParentRPCServer) NewTokenForPlugin(pluginID string) string {
	return s.newToken(pluginID)
}

func (s *ParentRPCServer) newToken(pluginID string) string {
	b := make([]byte, 16)
	rand.Read(b)
	token := hex.EncodeToString(b)
	s.service.addTokenForPlugin(token, pluginID)
	return token
}

// RevokeToken 撤销 token（插件停止时调用）
func (s *ParentRPCServer) RevokeToken(token string) {
	s.service.revokeToken(token)
}

// Addr 返回监听地址（如 127.0.0.1:54321）
func (s *ParentRPCServer) Addr() string {
	return s.addr
}

// Close 关闭服务端
func (s *ParentRPCServer) Close() {
	close(s.done)
	s.listener.Close()
}

// ——— ParentRPCClient（子进程侧，TCP 拨号器）———

// ParentRPCClient 子进程侧连接父进程 RPC 的客户端
type ParentRPCClient struct {
	client *rpc.Client
	token  string
}

// NewParentRPCClient 连接父进程 RPC 服务端
func NewParentRPCClient(addr string, token string) (*ParentRPCClient, error) {
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return nil, pkgerrors.WrapWithCode(fmt.Errorf("dial parent rpc: %w", err), pkgerrors.ErrParentRPCFail)
	}
	return &ParentRPCClient{
		client: rpc.NewClientWithCodec(jsonrpc.NewClientCodec(conn)),
		token:  token,
	}, nil
}

// GetVectorData 从父进程拉取向量索引文件列表和搜索关键词（30s 超时）。
// scope 为索引范围（目录白名单）：非空时主进程侧只回传范围内文件，减少 RPC 体量与插件内存。
func (c *ParentRPCClient) GetVectorData(scope []string) ([]VectorFileEntry, []string, error) {
	type result struct {
		files    []VectorFileEntry
		keywords []string
		err      error
	}
	ch := make(chan result, 1)
	go func() {
		args := &GetVectorDataArgs{Token: c.token, Scope: scope}
		var reply GetVectorDataReply
		err := c.client.Call("ParentRPC.GetVectorData", args, &reply)
		ch <- result{reply.Files, reply.Keywords, err}
	}()
	select {
	case r := <-ch:
		return r.files, r.keywords, r.err
	case <-time.After(30 * time.Second):
		return nil, nil, pkgerrors.WrapWithCode(fmt.Errorf("parent rpc GetVectorData timeout"), pkgerrors.ErrRPCTimeout)
	}
}

// callWithTimeout 在独立 goroutine 中执行 RPC 调用并施加超时，避免网络阻塞拖死调用方
func (c *ParentRPCClient) callWithTimeout(timeout time.Duration, method string, args interface{}, reply interface{}) error {
	type result struct{ err error }
	ch := make(chan result, 1)
	go func() { ch <- result{c.client.Call(method, args, reply)} }()
	select {
	case r := <-ch:
		return r.err
	case <-time.After(timeout):
		return pkgerrors.WrapWithCode(fmt.Errorf("parent rpc %s timeout", method), pkgerrors.ErrRPCTimeout)
	}
}

// GetMediaFiles 拉取主程序权威媒体文件清单（60s 超时，大库全量枚举较慢）
func (c *ParentRPCClient) GetMediaFiles() ([]MediaFileEntry, error) {
	args := &GetMediaFilesArgs{Token: c.token}
	var reply GetMediaFilesReply
	if err := c.callWithTimeout(60*time.Second, "ParentRPC.GetMediaFiles", args, &reply); err != nil {
		return nil, err
	}
	return reply.Files, nil
}

// GetHotFiles 拉取主程序热清单（10s 超时；热度关闭时返回空列表）
func (c *ParentRPCClient) GetHotFiles(limit int, quantile float64) ([]HotFileItem, error) {
	args := &GetHotFilesArgs{Token: c.token, Limit: limit, Quantile: quantile}
	var reply GetHotFilesReply
	if err := c.callWithTimeout(10*time.Second, "ParentRPC.GetHotFiles", args, &reply); err != nil {
		return nil, err
	}
	return reply.Items, nil
}

// GetLLMConfigs 拉取主程序权威全局大模型配置（10s 超时，配置体量小）
func (c *ParentRPCClient) GetLLMConfigs() ([]LLMConfigEntry, string, error) {
	args := &GetLLMConfigsArgs{Token: c.token}
	var reply GetLLMConfigsReply
	if err := c.callWithTimeout(10*time.Second, "ParentRPC.GetLLMConfigs", args, &reply); err != nil {
		return nil, "", err
	}
	return reply.Configs, reply.DefaultID, nil
}

// GetLLMFailoverSettings 拉取主程序「多模型自动容灾」开关（10s 超时，配置体量小）
func (c *ParentRPCClient) GetLLMFailoverSettings() (bool, error) {
	args := &GetLLMFailoverSettingsArgs{Token: c.token}
	var reply GetLLMFailoverSettingsReply
	if err := c.callWithTimeout(10*time.Second, "ParentRPC.GetLLMFailoverSettings", args, &reply); err != nil {
		return false, err
	}
	return reply.Enabled, nil
}

// GetOCRModelSettings 拉取主程序权威 OCR/重排模型配置（10s 超时，配置体量小）
func (c *ParentRPCClient) GetOCRModelSettings() (*OCRModelConfig, *RerankModelConfig, error) {
	args := &GetOCRModelSettingsArgs{Token: c.token}
	var reply GetOCRModelSettingsReply
	if err := c.callWithTimeout(10*time.Second, "ParentRPC.GetOCRModelSettings", args, &reply); err != nil {
		return nil, nil, err
	}
	return reply.OCR, reply.Rerank, nil
}

// TriggerHook 经主进程转发触发其它插件钩子（120s 超时，兼容 ONNX 图像向量化等慢操作）
func (c *ParentRPCClient) TriggerHook(event string, params []byte) ([]byte, error) {
	return c.TriggerHookWithTimeout(120*time.Second, event, params)
}

// TriggerHookWithTimeout 与 TriggerHook 相同，但由调用方指定超时。
// 用于「不能让一次调用长期占住串行队列」的场景（如笔记同步单 worker）。
func (c *ParentRPCClient) TriggerHookWithTimeout(timeout time.Duration, event string, params []byte) ([]byte, error) {
	args := &TriggerHookArgs{Token: c.token, Event: event, Params: string(params)}
	var reply TriggerHookReply
	if err := c.callWithTimeout(timeout, "ParentRPC.TriggerHook", args, &reply); err != nil {
		return nil, err
	}
	return []byte(reply.Result), nil
}

// RequestMainUI 请求主进程执行前端 UI 动作（10s 超时，仅窗口前置 + 事件推送，无耗时逻辑）
func (c *ParentRPCClient) RequestMainUI(action, params string) (bool, error) {
	args := &RequestMainUIArgs{Token: c.token, Action: action, Params: params}
	var reply RequestMainUIReply
	if err := c.callWithTimeout(10*time.Second, "ParentRPC.RequestMainUI", args, &reply); err != nil {
		return false, err
	}
	return reply.OK, nil
}

// PushNavSites 推送网址导航站点快照到主程序（用户手动触发，30s 超时）。
// 返回主程序实际收录的站点数；主程序只保存只读副本，不反向写插件库。
func (c *ParentRPCClient) PushNavSites(scope string, categoryID int64, groups []model.NavSiteGroup) (int, error) {
	args := &PushNavSitesArgs{
		Token:      c.token,
		Plugin:     "nav",
		Scope:      scope,
		CategoryID: categoryID,
		Groups:     groups,
	}
	var reply PushNavSitesReply
	if err := c.callWithTimeout(30*time.Second, "ParentRPC.PushNavSites", args, &reply); err != nil {
		return 0, err
	}
	return reply.Accepted, nil
}

// SyncPluginSearchItems 同步插件搜索条目到主程序 FTS（增量 upsert，10s 超时）。
// 用于插件内数据自动同步（书签新增/修改等），失败时调用方静默降级不影响本插件功能。
func (c *ParentRPCClient) SyncPluginSearchItems(pluginID string, items []model.SearchItem) error {
	args := &SyncPluginSearchItemsArgs{Token: c.token, Plugin: pluginID, Items: items}
	var reply SyncPluginSearchItemsReply
	return c.callWithTimeout(10*time.Second, "ParentRPC.SyncPluginSearchItems", args, &reply)
}

// RemovePluginSearchItems 清空本插件在主程序的全部推送数据（5s 超时，纯删除）。
// 用于数据删除联动、或用户关闭「同步至全局搜索」开关时的主动清理。
func (c *ParentRPCClient) RemovePluginSearchItems(pluginID string) error {
	args := &RemovePluginSearchItemsArgs{Token: c.token, Plugin: pluginID}
	var reply RemovePluginSearchItemsReply
	return c.callWithTimeout(5*time.Second, "ParentRPC.RemovePluginSearchItems", args, &reply)
}

// PushPluginData 把插件本地变更批量写入主程序权威库（data.push，20s 超时）。
// 单批 ≤100 条、幂等键全局唯一；失败时调用方保留 outbox，稍后重试。
func (c *ParentRPCClient) PushPluginData(pluginID, entity, idempotencyKey string, records []data.Record) (*PushPluginDataReply, error) {
	args := &PushPluginDataArgs{
		Token:          c.token,
		PluginID:       pluginID,
		Entity:         entity,
		IdempotencyKey: idempotencyKey,
		Records:        records,
	}
	var reply PushPluginDataReply
	if err := c.callWithTimeout(20*time.Second, "data.Push", args, &reply); err != nil {
		return nil, err
	}
	return &reply, nil
}

// AckPluginData 清理已消费的幂等回执（data.ack，5s 超时；失败不影响主流程）。
func (c *ParentRPCClient) AckPluginData(pluginID, entity string, keys []string, before string) (int64, error) {
	args := &AckPluginDataArgs{
		Token:           c.token,
		PluginID:        pluginID,
		Entity:          entity,
		IdempotencyKeys: keys,
		Before:          before,
	}
	var reply AckPluginDataReply
	if err := c.callWithTimeout(5*time.Second, "data.Ack", args, &reply); err != nil {
		return 0, err
	}
	return reply.Removed, nil
}

// PullPluginData 只读分页拉取本插件数据（data.pull，20s 超时）。
// cursor 为空时从头拉取；返回值 HasMore=true 时应继续以 NextCursor 拉下一页。
func (c *ParentRPCClient) PullPluginData(pluginID, entity, cursor string, limit int) (*PullPluginDataReply, error) {
	args := &PullPluginDataArgs{
		Token:    c.token,
		PluginID: pluginID,
		Entity:   entity,
		Cursor:   cursor,
		Limit:    limit,
	}
	var reply PullPluginDataReply
	if err := c.callWithTimeout(20*time.Second, "data.Pull", args, &reply); err != nil {
		return nil, err
	}
	return &reply, nil
}

// PullPluginDataByIDs 按 local_id 精确拉取（冲突回填）；不分页、不推进增量游标。
func (c *ParentRPCClient) PullPluginDataByIDs(pluginID, entity string, ids []string) (*PullPluginDataReply, error) {
	args := &PullPluginDataArgs{
		Token:    c.token,
		PluginID: pluginID,
		Entity:   entity,
		LocalIDs: ids,
	}
	var reply PullPluginDataReply
	if err := c.callWithTimeout(20*time.Second, "data.Pull", args, &reply); err != nil {
		return nil, err
	}
	return &reply, nil
}

// PushFileChunks 上报一批切片正文到主程序切片库（15s 超时）。
// 失败只由调用方告警：切片库缺失不应阻断向量索引主链路。
func (c *ParentRPCClient) PushFileChunks(fileID, path string, chunks []model.ChunkRecord) error {
	if len(chunks) == 0 {
		return nil
	}
	args := &PushFileChunksArgs{
		Token:  c.token,
		Plugin: PluginIDVector,
		FileID: fileID,
		Path:   path,
		Chunks: chunks,
	}
	var reply PushFileChunksReply
	return c.callWithTimeout(15*time.Second, "ParentRPC.PushFileChunks", args, &reply)
}

// PushIndexProgress 上报一条索引进度（5s 超时，尽力而为）。
// 失败只由调用方告警：进度事件丢失不影响索引正确性，前端轮询会自愈。
func (c *ParentRPCClient) PushIndexProgress(ev event.IndexProgressEvent) error {
	args := &PushIndexProgressArgs{
		Token:  c.token,
		Plugin: PluginIDVector,
		Event:  ev,
	}
	var reply PushIndexProgressReply
	return c.callWithTimeout(5*time.Second, "ParentRPC.PushIndexProgress", args, &reply)
}

// ExportIndexSnapshot 请求主进程导出主索引 SQLite 一致性快照（VACUUM INTO）。
// 大库导出走全量页拷贝，给 10 分钟超时（数 GB 库分钟级完成）；调用方需在后台
// 协程中调用（hook 30s 看门狗），完成后自行打包 zip。
func (c *ParentRPCClient) ExportIndexSnapshot(destPath string) (ftsRows, chunkRows int64, appVersion string, err error) {
	args := &ExportIndexSnapshotArgs{
		Token:    c.token,
		Plugin:   PluginIDVector,
		DestPath: destPath,
	}
	var reply ExportIndexSnapshotReply
	if err := c.callWithTimeout(10*time.Minute, "ParentRPC.ExportIndexSnapshot", args, &reply); err != nil {
		return 0, 0, "", err
	}
	if !reply.OK {
		return 0, 0, "", fmt.Errorf("export index snapshot rejected: %s", reply.Message)
	}
	return reply.FTSRows, reply.ChunkRows, reply.AppVersion, nil
}

// Close 关闭连接
func (c *ParentRPCClient) Close() error {
	return c.client.Close()
}
