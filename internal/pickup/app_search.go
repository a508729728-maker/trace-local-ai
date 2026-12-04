package pickup

// 应用型插件（拾趣套件）聚合搜索入口：
// 主程序 SearchAggregator 对运行中的应用型插件发起 GET /app/search，
// 宿主按 InternalID 分发给对应的数据提供者（nav 网址 / notes 笔记 / ...）。
//
// 与服务型插件的 RPC method="search"（见 plugin/search_provider.go）对应，
// 两条通道返回统一的 model.PluginSearchResponse，主程序侧无差别聚合。

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// appSearchProvider 应用型插件本地数据搜索函数。
// 实现方只允许查本地库（SQLite/内存），禁止网络请求；query 已 trim 非空。
type appSearchProvider func(rt *Runtime, ctx context.Context, query string, limit int) ([]model.SearchItem, error)

// appSearchProviders 按宿主 InternalID 注册的搜索能力表。
// 未注册的插件（如剪贴板/截图）访问 /app/search 返回 404，主程序静默跳过。
var appSearchProviders = map[string]appSearchProvider{
	"nav":   navAppSearchProvider,
	"notes": notesAppSearchProvider,
}

// defaultAppSearchLimit 单插件默认召回条数（主程序未指定 limit 时）
const defaultAppSearchLimit = 8

// maxAppSearchLimit 单插件召回硬上限（防止插件一次返回过多数据拖慢聚合）
const maxAppSearchLimit = 20

// handleAppSearch GET /app/search?q=关键词&limit=8
// 主程序侧统一 500ms 超时；这里用请求 context（客户端断连即取消）+ 1s 兜底。
func (r *Runtime) handleAppSearch(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	query := strings.TrimSpace(req.URL.Query().Get("q"))
	if query == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	provider, supported := appSearchProviders[r.InternalID]
	if !supported {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	limit := defaultAppSearchLimit
	if v := strings.TrimSpace(req.URL.Query().Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > maxAppSearchLimit {
		limit = maxAppSearchLimit
	}

	ctx, cancel := context.WithTimeout(req.Context(), 1*time.Second)
	defer cancel()

	items, err := provider(r, ctx, query, limit)
	if err != nil {
		if r.Logger != nil {
			r.Logger.Warnf("[Pickup] app search failed: plugin=%s query=%q err=%v", r.InternalID, query, err)
		}
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if items == nil {
		items = []model.SearchItem{}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(model.PluginSearchResponse{Items: items})
}

// navAppSearchProvider 网址导航搜索：直接查本地 nav.db 的 sites 表，
// 命中标题/URL/描述；剔除已被网址校验判定为无效的站点，避免从统一入口打开死链。
func navAppSearchProvider(rt *Runtime, _ context.Context, query string, limit int) ([]model.SearchItem, error) {
	ns := rt.Nav()
	if ns == nil {
		return nil, nil
	}
	sites, err := ns.SearchSites(query)
	if err != nil {
		return nil, err
	}
	kwLower := strings.ToLower(strings.TrimSpace(query))
	items := make([]model.SearchItem, 0, min(limit, len(sites)))
	for _, site := range sites {
		if site == nil || site.Status == NavSiteInvalid {
			continue
		}
		title := strings.TrimSpace(site.Title)
		if title == "" {
			title = site.URL
		}
		items = append(items, model.SearchItem{
			Type:     model.ItemTypeURL,
			Provider: "nav",
			Title:    title,
			Subtitle: site.URL,
			Icon:     site.Favicon,
			Action:   model.ItemActionOpenURL,
			Payload:  site.URL,
			// 与宿主侧快照同一套分级分（标题相等 1.0 … 描述包含 0.4），
			// 供主程序合并三路网址结果时统一按 Score 排序
			Score: float64(navSiteSearchScore(site, kwLower)) / 100,
		})
		if len(items) >= limit {
			break
		}
	}
	return items, nil
}

// notesAppSearchProvider 笔记搜索：复用 NotesStore.List 的标题/正文 LIKE 匹配，
// 只搜未归档/未删除且已授权（kb_state=1）的笔记——未授权（private）笔记不出现在
// 主程序聚合搜索中（《插件数据推送与隐私保护规范》：显式授权的数据才进主程序）；
// 副标题用列表摘要（已去 Markdown 记号、截断 80 字）。
func notesAppSearchProvider(rt *Runtime, _ context.Context, query string, limit int) ([]model.SearchItem, error) {
	st := rt.Notes()
	if st == nil {
		return nil, nil
	}
	notes, err := st.List(query, "", "all")
	if err != nil {
		return nil, err
	}
	items := make([]model.SearchItem, 0, min(limit, len(notes)))
	for _, n := range notes {
		if n == nil || !n.KBState {
			continue
		}
		title := strings.TrimSpace(n.Title)
		if title == "" {
			title = "未命名笔记"
		}
		items = append(items, model.SearchItem{
			Type:     model.ItemTypeNote,
			Provider: "notes",
			Title:    title,
			Subtitle: n.Excerpt,
			Action:   model.ItemActionOpenNote,
			Payload:  n.ID,
		})
		if len(items) >= limit {
			break
		}
	}
	return items, nil
}

// appNoteResponse 笔记预览响应：标题 + Markdown 正文（只读，不含归档/删除状态等内部字段）
type appNoteResponse struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Content   string `json:"content"`
	UpdatedAt string `json:"updated_at"`
}

// handleAppNote GET /app/note?id=笔记ID
// 主程序统一预览的笔记数据通道：笔记正文归插件所有，主程序不直连 notes.db，
// 由插件按需返回单篇内容；笔记不存在/插件未初始化时返回 404，主程序降级提示。
func (r *Runtime) handleAppNote(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimSpace(req.URL.Query().Get("id"))
	if id == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	st := r.Notes()
	if st == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	note, err := st.Get(id)
	if err != nil || note == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(appNoteResponse{
		ID:        note.ID,
		Title:     note.Title,
		Content:   note.Content,
		UpdatedAt: note.UpdatedAt,
	})
}

// AppOpenItemEvent 主程序激活聚合搜索结果时下发给插件前端的事件（事件名 app:open-item）。
// 插件前端按 Type 决定定位行为：note → 打开对应 ID 的编辑器；后续扩展类型沿用此结构。
const AppOpenItemEvent = "app:open-item"

// appOpenItemRequest POST /app/open-item 请求体（与 model.SearchItem 的激活字段对齐）
type appOpenItemRequest struct {
	Type    string `json:"type"`
	Payload string `json:"payload"`
}

// handleAppOpenItem POST /app/open-item
// 主程序在用户点击聚合搜索结果时调用：宿主把定位请求以 Wails 事件转发给插件前端。
// 仅做转发，不校验业务数据——目标条目不存在时由插件前端自行提示（与窗口内打开失败体验一致）。
func (r *Runtime) handleAppOpenItem(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var body appOpenItemRequest
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(body.Payload) == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	// 窗口可能处于常驻隐藏态：先唤起，再发定位事件，保证用户看得到跳转结果
	go r.ShowWindow()
	item := map[string]string{
		"type":    body.Type,
		"payload": body.Payload,
	}
	// 冷启动兜底：前端 EventsOn 尚未绑定时 Emit 会丢，缓存一条供其初始化后拉取
	r.pendingMu.Lock()
	r.pendingItem = item
	r.pendingMu.Unlock()
	r.Emit(AppOpenItemEvent, item)
	w.WriteHeader(http.StatusOK)
}

// ConsumePendingOpenItem 取出并清空"待打开条目"（插件前端初始化完成后主动调用一次）。
// 返回 nil 表示没有挂起的定位请求；热路径下事件已先到达，这里取到 nil 属正常。
func (r *Runtime) ConsumePendingOpenItem() map[string]string {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	item := r.pendingItem
	r.pendingItem = nil
	return item
}
