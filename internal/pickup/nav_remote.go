package pickup

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/data"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
)

// ==================== 导航在线读路径（data.pull → 全量视图） ====================
// 本地 cache.json 只保留最近 500 条已同步站点（离线可读）；
// 主程序在线时，列表/搜索改读主库全量视图（带 TTL 缓存，避免每次 UI 刷新都全量拉取）。
// 本地尚未推送的变更（outbox）以覆盖层形式叠加在全量视图之上，保证"刚新增立刻可见"。

const (
	navRemoteTTL      = 10 * time.Second
	navRemotePageSize = data.MaxPullPageSize
	navRemoteMaxPages = 100 // 100 × 500 = 50000，覆盖单实体 20000 上限并留余量
	navRemotePageGap  = 10 * time.Millisecond
)

// navRemoteSnapshot 主库全量视图（只读缓存，TTL 内复用）
type navRemoteSnapshot struct {
	categories []*NavCategory
	sites      []*NavSite
	loadedAt   time.Time
}

// navRemoteMeta 主库 meta 字段（分类/站点共用，缺省字段为零值）
type navRemoteMeta struct {
	Icon         string `json:"icon"`
	URL          string `json:"url"`
	Favicon      string `json:"favicon"`
	CategoryID   int64  `json:"category_id"`
	CategoryName string `json:"category_name"`
	Sort         int    `json:"sort"`
	Status       int    `json:"status"`
	CheckedAt    string `json:"checked_at"`
	LastError    string `json:"last_error"`
}

func navMetaFromRaw(raw json.RawMessage) navRemoteMeta {
	var m navRemoteMeta
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &m)
	}
	return m
}

// navCategoryFromRemote 主库记录 → 本地分类结构（local_id 必须是数字 id）。
func navCategoryFromRemote(localID string, rec *data.PullRecord) *NavCategory {
	id, err := strconv.ParseInt(localID, 10, 64)
	if err != nil || id <= 0 {
		return nil
	}
	meta := navMetaFromRaw(rec.Meta)
	name := strings.TrimSpace(rec.Title)
	if name == "" {
		name = uncategorizedFolderName
	}
	return &NavCategory{ID: id, Name: name, Icon: meta.Icon, Sort: meta.Sort}
}

// navSiteFromRemote 主库记录 → 本地站点结构。
func navSiteFromRemote(localID string, rec *data.PullRecord) *NavSite {
	id, err := strconv.ParseInt(localID, 10, 64)
	if err != nil || id <= 0 {
		return nil
	}
	meta := navMetaFromRaw(rec.Meta)
	url := strings.TrimSpace(meta.URL)
	if url == "" {
		url = navURLFromBody(rec.Body, "")
	}
	title := strings.TrimSpace(rec.Title)
	if title == "" {
		title = url
	}
	return &NavSite{
		ID:         id,
		CategoryID: meta.CategoryID,
		Title:      title,
		URL:        url,
		Desc:       navDescFromBody(rec.Body, url),
		Favicon:    meta.Favicon,
		Sort:       meta.Sort,
		CreatedAt:  rec.CreatedAt,
		Status:     meta.Status,
		CheckedAt:  meta.CheckedAt,
		LastError:  meta.LastError,
	}
}

// navItemFromOutbox 待推送行 → 本地结构（在线视图覆盖层用，字段与写入主库时一致）。
func navItemFromOutbox(e navOutboxEntry) (*NavCategory, *NavSite) {
	meta := navMetaFromRaw(e.Payload.Meta)
	switch e.Entity {
	case navEntityCategory:
		id, err := strconv.ParseInt(e.LocalID, 10, 64)
		if err != nil || id <= 0 {
			return nil, nil
		}
		name := strings.TrimSpace(e.Payload.Title)
		if name == "" {
			name = uncategorizedFolderName
		}
		return &NavCategory{ID: id, Name: name, Icon: meta.Icon, Sort: meta.Sort}, nil
	case navEntityLink:
		id, err := strconv.ParseInt(e.LocalID, 10, 64)
		if err != nil || id <= 0 {
			return nil, nil
		}
		url := strings.TrimSpace(meta.URL)
		title := strings.TrimSpace(e.Payload.Title)
		if title == "" {
			title = url
		}
		return nil, &NavSite{
			ID:         id,
			CategoryID: meta.CategoryID,
			Title:      title,
			URL:        url,
			Desc:       navDescFromBody(e.Payload.Body, url),
			Favicon:    meta.Favicon,
			Sort:       meta.Sort,
			CreatedAt:  e.Payload.CreatedAt,
			Status:     meta.Status,
			CheckedAt:  meta.CheckedAt,
			LastError:  meta.LastError,
		}
	}
	return nil, nil
}

// navDescFromBody 从推送 body（描述 + URL）还原描述。
func navDescFromBody(body, url string) string {
	b := strings.TrimSpace(body)
	if b == "" {
		return ""
	}
	if url != "" {
		if b == url {
			return ""
		}
		if strings.HasSuffix(b, "\n"+url) {
			return strings.TrimSpace(strings.TrimSuffix(b, "\n"+url))
		}
		if strings.HasSuffix(b, url) {
			return strings.TrimSpace(strings.TrimSuffix(b, url))
		}
	}
	return b
}

// navURLFromBody 从 body 末尾提取 URL（meta 缺失时的兜底）。
func navURLFromBody(body, fallback string) string {
	lines := strings.Split(strings.TrimSpace(body), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "http://") || strings.HasPrefix(line, "https://") {
			return line
		}
	}
	return fallback
}

// navRemoteInvalidate 丢弃全量视图缓存（本地写入 / 推送成功后调用）。
func (s *HostService) navRemoteInvalidate() {
	s.navRemoteMu.Lock()
	s.navRemote = nil
	s.navRemoteMu.Unlock()
}

// navRemoteSnapshotLoad 取全量视图（stale-while-revalidate）：
//   - TTL 内直接返回缓存；
//   - 过期但有旧快照：立即返回旧快照，后台刷新（首屏不被全量拉取阻塞）；
//   - 无快照：返回错误由调用方回退本地缓存，同时后台预热，完成后发 nav:remote-ready。
func (s *HostService) navRemoteSnapshotLoad() (*navRemoteSnapshot, error) {
	s.navRemoteMu.Lock()
	if s.navRemote != nil && time.Since(s.navRemote.loadedAt) < navRemoteTTL {
		snap := s.navRemote
		s.navRemoteMu.Unlock()
		return snap, nil
	}
	stale := s.navRemote
	if !s.navRemoteLoading {
		s.navRemoteLoading = true
		go s.navRemoteRefresh()
	}
	s.navRemoteMu.Unlock()

	if stale != nil {
		return stale, nil
	}
	return nil, fmt.Errorf("全量视图加载中")
}

// navRemoteRefresh 后台拉取主库全量并替换视图缓存（失败保留旧快照）。
func (s *HostService) navRemoteRefresh() {
	client := s.rt.parentRPC()
	var (
		snap *navRemoteSnapshot
		err  error
	)
	if client == nil {
		err = fmt.Errorf("主程序未连接")
	} else {
		pluginID := s.rt.InternalID
		if pluginID == "" {
			pluginID = "nav"
		}
		snap, err = s.navRemotePullAll(client, pluginID)
	}

	s.navRemoteMu.Lock()
	if err == nil {
		s.navRemote = snap
	}
	s.navRemoteLoading = false
	s.navRemoteMu.Unlock()

	if err == nil {
		s.rt.Emit("nav:remote-ready", map[string]interface{}{
			"categories": len(snap.categories),
			"sites":      len(snap.sites),
		})
	} else if s.rt.Logger != nil {
		s.rt.Logger.Debugf("[NavRemote] full view refresh failed: %v", err)
	}
}

func (s *HostService) navRemotePullAll(client *plugin.ParentRPCClient, pluginID string) (*navRemoteSnapshot, error) {
	cats, err := s.navRemotePullCategories(client, pluginID)
	if err != nil {
		return nil, err
	}
	sites, err := s.navRemotePullSites(client, pluginID)
	if err != nil {
		return nil, err
	}
	return &navRemoteSnapshot{categories: cats, sites: sites, loadedAt: time.Now()}, nil
}

func (s *HostService) navRemotePullCategories(client *plugin.ParentRPCClient, pluginID string) ([]*NavCategory, error) {
	records, err := navPullAll(client, pluginID, navEntityCategory)
	if err != nil {
		return nil, err
	}
	out := make([]*NavCategory, 0, len(records))
	for i := range records {
		if records[i].Deleted {
			continue
		}
		if c := navCategoryFromRemote(records[i].LocalID, &records[i]); c != nil {
			out = append(out, c)
		}
	}
	return out, nil
}

func (s *HostService) navRemotePullSites(client *plugin.ParentRPCClient, pluginID string) ([]*NavSite, error) {
	records, err := navPullAll(client, pluginID, navEntityLink)
	if err != nil {
		return nil, err
	}
	out := make([]*NavSite, 0, len(records))
	for i := range records {
		if records[i].Deleted {
			continue
		}
		if site := navSiteFromRemote(records[i].LocalID, &records[i]); site != nil {
			site.CreatedAt = records[i].CreatedAt
			out = append(out, site)
		}
	}
	return out, nil
}

// navPullAll 从主库分页拉取某实体全量（游标空 → 从头开始）。
func navPullAll(client *plugin.ParentRPCClient, pluginID, entity string) ([]data.PullRecord, error) {
	var (
		records []data.PullRecord
		cursor  string
	)
	for page := 0; page < navRemoteMaxPages; page++ {
		reply, err := client.PullPluginData(pluginID, entity, cursor, navRemotePageSize)
		if err != nil {
			return nil, err
		}
		records = append(records, reply.Records...)
		if !reply.HasMore || reply.NextCursor == "" || reply.NextCursor == cursor {
			return records, nil
		}
		cursor = reply.NextCursor
		if page < navRemoteMaxPages-1 {
			time.Sleep(navRemotePageGap)
		}
	}
	return records, nil
}

// navView 返回"主库全量 + 本地未推送覆盖层"的导航视图。
func (s *HostService) navView() ([]*NavCategory, []*NavSite, error) {
	snap, err := s.navRemoteSnapshotLoad()
	if err != nil {
		return nil, nil, err
	}

	cats := make([]*NavCategory, 0, len(snap.categories))
	catIndex := make(map[int64]int, len(snap.categories))
	for _, c := range snap.categories {
		cp := *c
		catIndex[cp.ID] = len(cats)
		cats = append(cats, &cp)
	}
	sites := make([]*NavSite, 0, len(snap.sites))
	siteIndex := make(map[int64]int, len(snap.sites))
	for _, site := range snap.sites {
		cp := *site
		siteIndex[cp.ID] = len(sites)
		sites = append(sites, &cp)
	}

	// 覆盖层：outbox 中每个 local_id 以最后一条为准（升级/删除都立即反映到在线视图）。
	ns := s.rt.Nav()
	if ns != nil {
		if entries, err := ns.PendingOutbox(); err == nil {
			latest := make(map[string]navOutboxEntry, len(entries))
			for _, e := range entries {
				latest[navOutboxKey(e)] = e
			}
			for _, e := range latest {
				cat, site := navItemFromOutbox(e)
				if cat != nil {
					if idx, ok := catIndex[cat.ID]; ok {
						cats[idx] = cat
					} else {
						catIndex[cat.ID] = len(cats)
						cats = append(cats, cat)
					}
				}
				if site != nil {
					if idx, ok := siteIndex[site.ID]; ok {
						sites[idx] = site
					} else {
						siteIndex[site.ID] = len(sites)
						sites = append(sites, site)
					}
				}
			}
		}
	}

	cats = navSortCategories(cats)
	sortSites(sites)
	return cats, sites, nil
}

func navSortCategories(cats []*NavCategory) []*NavCategory {
	sort.SliceStable(cats, func(i, j int) bool {
		if cats[i].Sort != cats[j].Sort {
			return cats[i].Sort < cats[j].Sort
		}
		return cats[i].ID < cats[j].ID
	})
	return cats
}
