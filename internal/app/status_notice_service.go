package app

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/kernel"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
)

// StatusNotice 系统状态提示（公告栏临时借调展示）
// 字段语义面向"用户可读"而非技术细节：
//   - Title   是什么（一句话）
//   - Message 详情/原因
//   - Impact  会有什么影响
//   - Action  操作空间：跳转目标页面（home/search/index/config/plugin/help/album/knowledge），空=仅提示不可操作
type StatusNotice struct {
	ID          string `json:"id"`          // 唯一标识（同源提示复用同一 ID，用于前端去重）
	Priority    int    `json:"priority"`    // 1=紧急 2=警告 3=信息
	Title       string `json:"title"`       // 是什么
	Message     string `json:"message"`     // 详情说明
	Impact      string `json:"impact"`      // 会有什么影响
	Action      string `json:"action"`      // 操作跳转目标页面，空=仅提示不可操作
	ActionLabel string `json:"actionLabel"` // 操作提示文案
	PluginID    string `json:"pluginId"`    // Action=plugin 时跳转定位的插件 id（前端直接进入该插件详情页）
	Source      string `json:"source"`      // 来源模块：plugin/index/resource/vector
	UpdatedAt   int64  `json:"updatedAt"`   // 最近更新时间（Unix 毫秒）
}

const (
	noticePriorityCritical = 1 // 紧急：功能不可用，需用户处理
	noticePriorityWarning  = 2 // 警告：功能降级/受限
	noticePriorityInfo     = 3 // 信息：进行中状态，无需处理
)

// collectCacheTTL 状态采集缓存时长。
// 前端公告栏高频轮询时，TTL 内直接返回缓存，避免对插件进程产生无效查询压力。
const collectCacheTTL = 3 * time.Second

// StatusNoticeService 系统状态提示服务。
// 聚合主程序各模块运行状态（插件健康、索引构建、资源负载、模型下载），
// 生成带优先级的用户可读提示，由前端公告栏在系统异常时"临时借调"展示；
// 系统恢复正常后提示清空，公告栏自动切回商城公告。
// 任何采集源失败都静默降级（不阻断公告栏、不影响主程序核心功能）。
type StatusNoticeService struct {
	k *kernel.Kernel

	// pm 构造注入：仅需插件查询 + 钩子调用能力（ISP 窄化，kernel.GetPluginManager() 可赋值）
	pm interface {
		plugin.QueryPort
		plugin.AppPluginPort
	}
	// indexSvc 复用 app.IndexService 的 GetIndexStatus（内部已聚合 FTS5 + 向量插件状态）
	indexSvc *IndexService

	mu          sync.Mutex
	cache       []StatusNotice
	lastCollect time.Time
}

// NewStatusNoticeService 创建系统状态提示服务（P3-7 C3：注入插件端口 + 复用 indexSvc 实例）
func NewStatusNoticeService(k *kernel.Kernel, pm interface {
	plugin.QueryPort
	plugin.AppPluginPort
}, indexSvc *IndexService) *StatusNoticeService {
	return &StatusNoticeService{k: k, pm: pm, indexSvc: indexSvc}
}

// GetSystemStatusNotices 获取系统状态提示（供前端公告栏借调展示）
func (s *StatusNoticeService) GetSystemStatusNotices() []StatusNotice {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.cache != nil && time.Since(s.lastCollect) < collectCacheTTL {
		return s.cache
	}
	notices := s.collect()
	s.cache = notices
	s.lastCollect = time.Now()
	return notices
}

// collect 采集各模块状态并聚合为提示列表（按优先级升序：紧急在前）
func (s *StatusNoticeService) collect() []StatusNotice {
	now := time.Now()
	var notices []StatusNotice

	s.collectPlugins(&notices, now)
	s.collectIndex(&notices, now)
	s.collectResources(&notices, now)
	s.collectDownloads(&notices, now)
	s.collectVectorStoreScale(&notices, now)

	sort.SliceStable(notices, func(i, j int) bool {
		return notices[i].Priority < notices[j].Priority
	})
	return notices
}

// collectPlugins 插件健康状态：error → 紧急，loaded 且启用未就绪 → 警告
func (s *StatusNoticeService) collectPlugins(out *[]StatusNotice, now time.Time) {
	pm := s.pm
	if pm == nil {
		return
	}
	for _, p := range pm.ListPlugins() {
		if p.Info == nil {
			continue
		}
		id := p.Info.ID
		name := p.Info.Name
		if id == "" {
			continue
		}
		// 未启用（用户禁用/默认未安装）是用户主动行为，不打扰
		if !p.Info.Enabled {
			continue
		}
		switch p.State.String() {
		case "error":
			*out = append(*out, StatusNotice{
				ID:          "plugin-error:" + id,
				Priority:    noticePriorityCritical,
				Title:       fmt.Sprintf("「%s」暂时不可用", name),
				Message:     "该服务已停止响应，正在尝试恢复。",
				Impact:      "依赖该插件的功能（如语义搜索、AI 助手）暂不可用。",
				Action:      "plugin",
				ActionLabel: "去插件页处理",
				PluginID:    id,
				Source:      "plugin",
				UpdatedAt:   now.UnixMilli(),
			})
		case "loaded":
			*out = append(*out, StatusNotice{
				ID:          "plugin-not-ready:" + id,
				Priority:    noticePriorityWarning,
				Title:       fmt.Sprintf("「%s」正在启动", name),
				Message:     "启动还在进行，请稍候。",
				Impact:      "该功能暂不可用，稍后会自动恢复；也可以到插件页手动启动。",
				Action:      "plugin",
				ActionLabel: "去插件页查看",
				PluginID:    id,
				Source:      "plugin",
				UpdatedAt:   now.UnixMilli(),
			})
		}
	}
}

// collectIndex 索引构建状态：
//   - 构建失败 → 警告级提示（需用户处理）
//   - 构建进行中不插播（v1.2 调整：进度/剩余时间已由底部状态栏持续实时展示，
//     公告栏重复播报冗余且长期占用商城公告位，故移除周期性插播机制）
func (s *StatusNoticeService) collectIndex(out *[]StatusNotice, now time.Time) {
	st, err := s.indexSvc.GetIndexStatus()
	if err != nil || st == nil {
		return
	}

	if st.VectorStatus == "failed" {
		*out = append(*out, StatusNotice{
			ID:          "vector-index-failed",
			Priority:    noticePriorityWarning,
			Title:       "语义索引构建失败",
			Message:     fmt.Sprintf("失败原因：%s", st.VectorStatusError),
			Impact:      "语义搜索不可用，混合搜索将退化为关键词搜索，可在索引页尝试重建。",
			Action:      "index",
			ActionLabel: "去索引页处理",
			Source:      "index",
			UpdatedAt:   now.UnixMilli(),
		})
	}
}

// collectResources 资源负载：内存/协程/GC 超限 → 警告（业务可能变慢）
func (s *StatusNoticeService) collectResources(out *[]StatusNotice, now time.Time) {
	snap := s.k.GetResourceSnapshot()
	if snap == nil {
		return
	}
	var reasons []string
	if snap.NumGoroutines > 10000 {
		reasons = append(reasons, "后台任务较多")
	}
	if snap.SysMB > 2048 {
		reasons = append(reasons, "内存占用较高")
	}
	if snap.GCPauseMs > 50 {
		reasons = append(reasons, "系统响应略有延迟")
	}
	if len(reasons) == 0 {
		return
	}
	*out = append(*out, StatusNotice{
		ID:          "resource-stress",
		Priority:    noticePriorityWarning,
		Title:       "系统资源紧张",
		Message:     "当前电脑资源占用较高（" + strings.Join(reasons, "、") + "），搜索和索引可能会变慢。",
		Impact:      "关闭部分占用较高的程序后再试，通常可以恢复流畅。",
		Action:      "",
		ActionLabel: "",
		Source:      "resource",
		UpdatedAt:   now.UnixMilli(),
	})
}

// collectDownloads 模型/依赖下载状态（经管理通道查询 vector 插件进程，失败静默）
func (s *StatusNoticeService) collectDownloads(out *[]StatusNotice, now time.Time) {
	pm := s.pm
	if pm == nil {
		return
	}
	entry, err := pm.GetPlugin(plugin.PluginIDVector)
	if err != nil || entry == nil || entry.State.String() != "running" {
		return
	}
	resp := pm.TriggerHook("vector.get_status", []byte("{}"))
	if len(resp) == 0 {
		return
	}
	var st struct {
		DlRunning      bool    `json:"dl_running"`
		DlPercent      float64 `json:"dl_percent"`
		ImageDlRunning bool    `json:"image_dl_running"`
		ImageDlPercent float64 `json:"image_dl_percent"`
	}
	if err := json.Unmarshal(resp, &st); err != nil {
		return
	}
	if st.DlRunning {
		*out = append(*out, StatusNotice{
			ID:          "vector-download",
			Priority:    noticePriorityInfo,
			Title:       "正在下载语义模型",
			Message:     fmt.Sprintf("文本模型下载中：%.0f%%", st.DlPercent),
			Impact:      "下载完成后语义搜索自动启用，期间可正常使用关键词搜索。",
			Action:      "plugin",
			ActionLabel: "查看下载详情",
			PluginID:    plugin.PluginIDVector,
			Source:      plugin.PluginIDVector,
			UpdatedAt:   now.UnixMilli(),
		})
	}
	if st.ImageDlRunning {
		*out = append(*out, StatusNotice{
			ID:          "vector-image-download",
			Priority:    noticePriorityInfo,
			Title:       "正在下载图片模型",
			Message:     fmt.Sprintf("图片模型下载中：%.0f%%", st.ImageDlPercent),
			Impact:      "下载完成后以图搜图自动启用，期间不影响其他功能。",
			Action:      "plugin",
			ActionLabel: "查看下载详情",
			PluginID:    plugin.PluginIDVector,
			Source:      plugin.PluginIDVector,
			UpdatedAt:   now.UnixMilli(),
		})
	}
}

// collectVectorStoreScale 向量存储规模建议。
// 触发条件：向量库真实条数 > 50 万 且 vector 插件运行中且未显式配置 Qdrant 存储。
// 说明：阈值必须用 VectorCount（全部向量条目：文本 + 图片 + 音视频切片），不能用主索引
// TotalFiles——主索引含全部文件路径（87 万级），而向量化仅覆盖可嵌入白名单
// 扩展名且剔除系统目录/AppData/隐藏目录，两者相差可达两个数量级，混用会严重误导。
// 内置向量库（lance/local，未显式配置时插件按运行时就绪状态推导，get_config 不返回该键）
// 面向中小规模设计；Qdrant 向量数据库可支撑更大规模，提示用户在插件配置中评估切换。
// 信息级提示不打断用户，点击可跳转 vector 插件详情页；采集失败静默降级。
func (s *StatusNoticeService) collectVectorStoreScale(out *[]StatusNotice, now time.Time) {
	if s.indexSvc == nil {
		return
	}
	st, err := s.indexSvc.GetIndexStatus()
	if err != nil || st == nil {
		return
	}
	// 规模阈值：50 万（与标题文案口径一致）。以向量库真实条数为准
	// （插件未运行/未向量化时 VectorCount=0，同样不触发）；
	// 阈值判断严禁用主索引 TotalFiles——87 万文件但向量化仅覆盖文档/代码类，
	// 历史上误用 5000 旧阈值导致 7 千余条向量即弹出"超过 50 万条"的误导提示。
	if st.VectorCount <= 500000 {
		return
	}
	pm := s.pm
	if pm == nil {
		return
	}
	// 向量插件未运行（语义功能未启用）时不提示，避免与用户当前使用方式无关的建议
	entry, err := pm.GetPlugin(plugin.PluginIDVector)
	if err != nil || entry == nil || entry.State.String() != "running" {
		return
	}
	resp := pm.TriggerHook("vector.get_config", []byte("{}"))
	if len(resp) == 0 {
		return
	}
	var cfg map[string]interface{}
	if err := json.Unmarshal(resp, &cfg); err != nil {
		return
	}
	// 已显式配置 Qdrant 存储则无需建议（未配置/默认推导 lance|local 均视为内置存储）
	if store, ok := cfg["vector_store"].(string); ok && store == "qdrant" {
		return
	}
	// 已安装 qdrant_engine 官方插件（vector 自动切换 Qdrant 存储）则无需建议
	if qEntry, qErr := pm.GetPlugin("qdrant_engine"); qErr == nil && qEntry != nil {
		return
	}
	*out = append(*out, StatusNotice{
		ID:          "vector-store-scale",
		Priority:    noticePriorityInfo,
		Title:       "向量数据超过 50 万条，建议评估 Qdrant 向量存储",
		Message:     fmt.Sprintf("当前向量库已存储 %d 条向量（文本 %d 条、图片 %d 条、音视频切片 %d 条；主索引文件共 %d 个）。内置 LanceDB 单节点舒适区为百万级向量，接近上沿后写入与索引构建开销将逐渐增大，可评估切换 Qdrant 向量数据库。", st.VectorCount, st.VectorTextCount, st.VectorImageCount, st.VectorMediaCount, st.TotalFiles),
		Impact:      "切换/配置 Qdrant 向量数据库可支撑更大向量规模，保持毫秒级语义检索。",
		Action:      "plugin",
		ActionLabel: "查看向量索引",
		PluginID:    plugin.PluginIDVector,
		Source:      plugin.PluginIDVector,
		UpdatedAt:   now.UnixMilli(),
	})
}
