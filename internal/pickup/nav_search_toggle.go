package pickup

import (
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
)

// ==================== 网址导航：搜索同步开关（兼容旧设置） ====================
// P3 起搜索投影由 data.push 同事务维护在 app.db，导航不再在每次增删改时直推索引。
// 本文件只保留"用户开关"语义：
//   - 关闭：清空该插件在主程序侧的全部搜索投影（用户收回授权，立即生效）；
//   - 开启：全量补推一次当前有效书签，恢复可搜索状态（后续仍由 data.push 维护）。

const (
	// navSyncPluginID 主程序侧 source 标识（对齐主程序 pluginSourceWhitelist）
	navSyncPluginID = "nav"
	// navSyncBatchSize 单次 RPC 推送条数上限（对齐主程序单批上限）
	navSyncBatchSize = 100
)

// navSyncEnabled 搜索同步是否开启（nil 判默认开启，兼容旧设置文件）
func navSyncEnabled(st NavSettings) bool {
	return st.SyncEnabled == nil || *st.SyncEnabled
}

// navSyncItem 站点 → 搜索条目（标题空回退 URL、描述空回退网址）
func navSyncItem(site *NavSite) (model.SearchItem, bool) {
	if site == nil || site.Status == NavSiteInvalid {
		return model.SearchItem{}, false
	}
	u := strings.TrimSpace(site.URL)
	if u == "" {
		return model.SearchItem{}, false
	}
	title := strings.TrimSpace(site.Title)
	if title == "" {
		title = u
	}
	return model.SearchItem{
		Type:     model.ItemTypeURL,
		Provider: navSyncPluginID,
		Title:    title,
		Subtitle: firstNonEmpty(strings.TrimSpace(site.Desc), u),
		Icon:     site.Favicon,
		Action:   model.ItemActionOpenURL,
		Payload:  u,
		Score:    1,
	}, true
}

// navSyncAllItems 当前全部有效站点 → 搜索条目
func (s *HostService) navSyncAllItems() ([]model.SearchItem, error) {
	ns, err := s.navStoreOrErr()
	if err != nil {
		return nil, err
	}
	sites, err := ns.ListSites(0)
	if err != nil {
		return nil, err
	}
	items := make([]model.SearchItem, 0, len(sites))
	for _, site := range sites {
		if it, ok := navSyncItem(site); ok {
			items = append(items, it)
		}
	}
	return items, nil
}

// navSyncPush 分批补推条目（每批 ≤ navSyncBatchSize，失败即止）。
func (s *HostService) navSyncPush(client *plugin.ParentRPCClient, items []model.SearchItem) {
	for i := 0; i < len(items); i += navSyncBatchSize {
		end := i + navSyncBatchSize
		if end > len(items) {
			end = len(items)
		}
		if err := client.SyncPluginSearchItems(navSyncPluginID, items[i:end]); err != nil {
			if s.rt.Logger != nil {
				s.rt.Logger.Warnf("[NavSync] push failed: batch=%d err=%v", i/navSyncBatchSize+1, err)
			}
			return
		}
	}
}

// navSyncToggle 同步开关翻转联动（NavSettingsSave 检测到变化后异步调用）。
func (s *HostService) navSyncToggle(enabled bool) {
	client := s.rt.parentRPC()
	if client == nil {
		return
	}
	if enabled {
		items, err := s.navSyncAllItems()
		if err != nil {
			if s.rt.Logger != nil {
				s.rt.Logger.Warnf("[NavSync] collect items failed: %v", err)
			}
			return
		}
		s.navSyncPush(client, items)
		return
	}
	if err := client.RemovePluginSearchItems(navSyncPluginID); err != nil {
		if s.rt.Logger != nil {
			s.rt.Logger.Warnf("[NavSync] disable-clear failed: %v", err)
		}
	} else if s.rt.Logger != nil {
		s.rt.Logger.Info("[NavSync] sync disabled, search items cleared")
	}
}
