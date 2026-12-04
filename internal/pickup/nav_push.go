package pickup

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
)

// ==================== 网址导航 → 主程序（用户手动推送） ====================
// 数据流（均为用户点击触发的单向导出，不参与自动同步）：
//
//	搜索索引：nav 前端 → HostService.NavPushIndex → ParentRPC.PushNavSites
//	          → 主程序内存快照 + data/nav_sites.json（只读副本）
//	知识库：  nav 前端 → HostService.NavPushKB → ParentRPC.TriggerHook('rag.*')
//	          → 智能工坊知识库
//
// 架构约束：nav.db 仍是唯一真相源；主程序与知识库都不会反向写插件库，
// 也不存在跨进程直接读库。推送范围支持「全部站点」与「当前分类」。

const (
	// NavPushScopeAll 推送全部站点（全量替换主程序快照）
	NavPushScopeAll = "all"
	// NavPushScopeCategory 仅推送当前分类（主程序快照中只替换该分类）
	NavPushScopeCategory = "category"

	// navKBDocPrefix 知识库文档标题前缀（重复推送时按同名文档先删后建，保证幂等）
	navKBDocPrefix = "[网址导航] "
)

// navPushGroup 推送分组（一个分类及其有效站点）
type navPushGroup struct {
	ID    int64
	Name  string
	Sites []*NavSite
}

// navPushGroups 按分类聚合待推送站点（保持分类顺序；已判无效的网址不推送，与聚合搜索口径一致）
func (s *HostService) navPushGroups(scope string, categoryID int64) ([]navPushGroup, error) {
	store, err := s.navStoreOrErr()
	if err != nil {
		return nil, err
	}
	cats, err := store.ListCategories()
	if err != nil {
		return nil, fmt.Errorf("读取分类失败：%w", err)
	}
	order := make([]int64, 0, len(cats))
	names := make(map[int64]string, len(cats))
	for _, c := range cats {
		order = append(order, c.ID)
		names[c.ID] = c.Name
	}

	var sites []*NavSite
	if scope == NavPushScopeCategory {
		if categoryID <= 0 {
			return nil, fmt.Errorf("未选择分类")
		}
		sites, err = store.ListSites(categoryID)
	} else {
		sites, err = store.ListSites(0)
	}
	if err != nil {
		return nil, fmt.Errorf("读取站点失败：%w", err)
	}

	grouped := make(map[int64][]*NavSite, len(cats))
	for _, site := range sites {
		if site.Status == NavSiteInvalid {
			continue
		}
		grouped[site.CategoryID] = append(grouped[site.CategoryID], site)
	}

	out := make([]navPushGroup, 0, len(grouped))
	for _, id := range order {
		if list := grouped[id]; len(list) > 0 {
			out = append(out, navPushGroup{ID: id, Name: names[id], Sites: list})
			delete(grouped, id)
		}
	}
	// 历史脏数据兜底：分类已被删除但站点仍存在（外键正常时不应出现）
	unknown := make([]int64, 0, len(grouped))
	for id := range grouped {
		unknown = append(unknown, id)
	}
	sort.Slice(unknown, func(i, j int) bool { return unknown[i] < unknown[j] })
	for _, id := range unknown {
		out = append(out, navPushGroup{ID: id, Name: "未分类", Sites: grouped[id]})
	}
	return out, nil
}

// NavPushIndex 把当前范围的站点快照推送到主程序搜索索引（用户手动触发）。
// 主程序只保存只读快照，插件未运行/未启用时依然能搜到这些站点。
func (s *HostService) NavPushIndex(scope string, categoryID int64) (map[string]interface{}, error) {
	client := s.rt.parentRPC()
	if client == nil {
		return nil, fmt.Errorf("请通过主程序打开的网址导航使用该功能")
	}
	groups, err := s.navPushGroups(scope, categoryID)
	if err != nil {
		return nil, err
	}
	if len(groups) == 0 {
		return nil, fmt.Errorf("当前范围内没有可推送的网址")
	}

	payload := make([]model.NavSiteGroup, 0, len(groups))
	total := 0
	for _, g := range groups {
		items := make([]model.SearchItem, 0, len(g.Sites))
		for _, site := range g.Sites {
			title := strings.TrimSpace(site.Title)
			if title == "" {
				title = site.URL
			}
			items = append(items, model.SearchItem{
				Type:     model.ItemTypeURL,
				Provider: "nav",
				Title:    title,
				Subtitle: firstNonEmpty(strings.TrimSpace(site.Desc), site.URL),
				Icon:     site.Favicon,
				Action:   model.ItemActionOpenURL,
				Payload:  site.URL,
				Score:    1,
			})
		}
		total += len(items)
		payload = append(payload, model.NavSiteGroup{ID: g.ID, Name: g.Name, Sites: items})
	}

	pushScope := scope
	if pushScope != NavPushScopeCategory {
		pushScope = NavPushScopeAll
		categoryID = 0
	}
	accepted, err := client.PushNavSites(pushScope, categoryID, payload)
	if err != nil {
		return nil, fmt.Errorf("推送失败：%w", err)
	}
	if s.rt.Logger != nil {
		s.rt.Logger.Infof("[NavPush] pushed to main index: scope=%s category=%d sites=%d accepted=%d",
			pushScope, categoryID, total, accepted)
	}
	return map[string]interface{}{"accepted": accepted, "total": total}, nil
}

// NavPushKB 把当前范围的站点按分类合并写入知识库（用户手动触发）。
// 幂等策略：同名文档（[网址导航] 分类名）先删除再创建，重复推送不会产生多份副本。
func (s *HostService) NavPushKB(kbID, scope string, categoryID int64) (map[string]interface{}, error) {
	kbID = strings.TrimSpace(kbID)
	if kbID == "" {
		return nil, fmt.Errorf("未选择知识库")
	}
	if s.rt.parentRPC() == nil {
		return nil, fmt.Errorf("知识库功能需在主程序中打开插件后使用")
	}
	groups, err := s.navPushGroups(scope, categoryID)
	if err != nil {
		return nil, err
	}
	if len(groups) == 0 {
		return nil, fmt.Errorf("当前范围内没有可推送的网址")
	}

	docs, sites, failed := 0, 0, 0
	lastErr := ""
	for _, g := range groups {
		title := navKBDocPrefix + g.Name
		content := navKBContent(g)
		if content == "" {
			continue
		}
		// 先删同名旧文档：删除失败不阻断创建，但会在返回结果里带上失败数供排查
		if err := s.removeKBDocsByTitle(kbID, title); err != nil && s.rt.Logger != nil {
			s.rt.Logger.Warnf("[NavPush] remove stale KB doc failed: kb=%s title=%q err=%v", kbID, title, err)
		}
		if err := s.KBPushDocument(kbID, title, content); err != nil {
			failed++
			lastErr = err.Error()
			if s.rt.Logger != nil {
				s.rt.Logger.Warnf("[NavPush] create KB doc failed: kb=%s title=%q err=%v", kbID, title, err)
			}
			continue
		}
		docs++
		sites += len(g.Sites)
	}

	if docs == 0 {
		if lastErr != "" {
			return nil, fmt.Errorf("推送失败：%s", lastErr)
		}
		return nil, fmt.Errorf("当前范围内没有可推送的网址")
	}
	if s.rt.Logger != nil {
		s.rt.Logger.Infof("[NavPush] pushed to knowledge base: kb=%s scope=%s docs=%d sites=%d failed=%d",
			kbID, scope, docs, sites, failed)
	}
	out := map[string]interface{}{"documents": docs, "sites": sites, "failed": failed}
	if lastErr != "" {
		out["message"] = lastErr
	}
	return out, nil
}

// navKBContent 把一个分类的站点渲染成知识库文档正文（一行一条，便于分块与检索）
func navKBContent(g navPushGroup) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# 网址导航 · %s\n\n", g.Name)
	for _, site := range g.Sites {
		title := strings.TrimSpace(site.Title)
		if title == "" {
			title = site.URL
		}
		fmt.Fprintf(&b, "- %s | %s", title, site.URL)
		if desc := strings.TrimSpace(site.Desc); desc != "" {
			fmt.Fprintf(&b, " | %s", desc)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// removeKBDocsByTitle 删除知识库中指定标题的文档（重复推送时保证幂等）
func (s *HostService) removeKBDocsByTitle(kbID, title string) error {
	client := s.rt.parentRPC()
	if client == nil {
		return fmt.Errorf("知识库功能需在主程序中打开插件后使用")
	}
	getParams, _ := json.Marshal(map[string]interface{}{"kb_id": kbID})
	raw, err := client.TriggerHook(plugin.HookRAGGetDocuments, getParams)
	if err != nil {
		return err
	}
	var listResp struct {
		Code      int    `json:"code"`
		Message   string `json:"message"`
		Detail    string `json:"detail"`
		Error     string `json:"error"`
		Documents []struct {
			ID       string `json:"id"`
			FileName string `json:"file_name"`
		} `json:"documents"`
	}
	if err := json.Unmarshal(raw, &listResp); err != nil {
		return fmt.Errorf("知识库返回数据异常")
	}
	if msg := (&kbHookResponse{
		Code: listResp.Code, Message: listResp.Message, Detail: listResp.Detail, Error: listResp.Error,
	}).responseErr(); msg != "" {
		return fmt.Errorf("%s", msg)
	}

	ids := make([]string, 0, 4)
	for _, doc := range listResp.Documents {
		if strings.TrimSpace(doc.FileName) == title && doc.ID != "" {
			ids = append(ids, doc.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}

	removeParams, _ := json.Marshal(map[string]interface{}{"kb_id": kbID, "doc_ids": ids})
	raw, err = client.TriggerHook(plugin.HookRAGRemoveDocuments, removeParams)
	if err != nil {
		return err
	}
	var removeResp kbHookResponse
	if err := json.Unmarshal(raw, &removeResp); err != nil {
		return fmt.Errorf("知识库返回数据异常")
	}
	if msg := removeResp.responseErr(); msg != "" {
		return fmt.Errorf("%s", msg)
	}
	return nil
}
