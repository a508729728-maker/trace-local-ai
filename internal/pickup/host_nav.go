package pickup

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// ==================== 网址导航 ====================

// navStoreOrErr 获取导航库（未就绪时报错，前端可见）
func (s *HostService) navStoreOrErr() (*NavStore, error) {
	ns := s.rt.Nav()
	if ns == nil {
		return nil, fmt.Errorf("导航库未初始化")
	}
	return ns, nil
}

// NavDataStatus 导航数据面状态（前端据此展示在线/离线与缓存上限提示）。
type NavDataStatus struct {
	Online         bool `json:"online"`
	CachedSites    int  `json:"cached_sites"`
	CacheCap       int  `json:"cache_cap"`
	PendingChanges int  `json:"pending_changes"`
}

// NavDataStatus 返回当前在线状态、本地缓存条数与待同步变更数。
// 离线时列表只能展示最近 cache_cap 条已同步站点 + 未推送变更，前端应据此提示用户。
func (s *HostService) NavDataStatus() NavDataStatus {
	status := NavDataStatus{
		Online:   s.rt.parentRPC() != nil,
		CacheCap: navCacheRecentCap,
	}
	if ns := s.rt.Nav(); ns != nil {
		if sites, err := ns.ListSites(0); err == nil {
			status.CachedSites = len(sites)
		}
		if entries, err := ns.PendingOutbox(); err == nil {
			status.PendingChanges = len(entries)
		}
	}
	return status
}

// NavListCategories 分类列表（在线读主库全量，离线回退本地最近 500 条）
func (s *HostService) NavListCategories() ([]*NavCategory, error) {
	if cats, _, err := s.navView(); err == nil {
		return cats, nil
	}
	ns, err := s.navStoreOrErr()
	if err != nil {
		return nil, err
	}
	return ns.ListCategories()
}

// NavListSites 站点列表（categoryID<=0 为全部分类；在线读主库全量，离线回退本地缓存）
func (s *HostService) NavListSites(categoryID int64) ([]*NavSite, error) {
	if _, sites, err := s.navView(); err == nil {
		if categoryID <= 0 {
			return sites, nil
		}
		out := make([]*NavSite, 0, len(sites))
		for _, site := range sites {
			if site.CategoryID == categoryID {
				out = append(out, site)
			}
		}
		return out, nil
	}
	ns, err := s.navStoreOrErr()
	if err != nil {
		return nil, err
	}
	return ns.ListSites(categoryID)
}

// NavSearchSites 关键词搜索（标题/URL/描述；在线搜主库全量，离线搜本地缓存）
func (s *HostService) NavSearchSites(keyword string) ([]*NavSite, error) {
	kw := strings.TrimSpace(keyword)
	_, sites, viewErr := s.navView()
	if viewErr == nil {
		if kw == "" {
			return sites, nil
		}
		kwLower := strings.ToLower(kw)
		type scored struct {
			site  *NavSite
			score int
		}
		hits := make([]scored, 0, len(sites))
		for _, site := range sites {
			if score := navSiteSearchScore(site, kwLower); score > 0 {
				hits = append(hits, scored{site, score})
			}
		}
		sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
		out := make([]*NavSite, 0, len(hits))
		for _, it := range hits {
			out = append(out, it.site)
		}
		return out, nil
	}
	ns, err := s.navStoreOrErr()
	if err != nil {
		return nil, err
	}
	return ns.SearchSites(kw)
}

// NavAddSite 新增站点（自动抓取标题/favicon，失败降级为输入值；同 URL 更新不新增）
func (s *HostService) NavAddSite(categoryID int64, rawURL, title, desc string) (int64, error) {
	ns, err := s.navStoreOrErr()
	if err != nil {
		return 0, err
	}
	u, err := normalizeBookmarkURL(rawURL)
	if err != nil {
		return 0, err
	}
	favicon := ""
	if fTitle, fFavicon := s.rt.fetchBookmarkMeta(u); fTitle != "" || fFavicon != "" {
		if strings.TrimSpace(title) == "" {
			title = fTitle
		}
		favicon = fFavicon
	}
	id, err := ns.UpsertSite(categoryID, title, u, desc, favicon)
	if err == nil {
		s.navRemoteInvalidate()
		s.kickNavDataSync() // 统一存储：outbox → data.push（搜索投影同事务维护）
	}
	return id, err
}

// NavUpdateSite 更新站点（标题/描述/所属分类）
func (s *HostService) NavUpdateSite(id, categoryID int64, title, desc string) error {
	ns, err := s.navStoreOrErr()
	if err != nil {
		return err
	}
	if err := ns.UpdateSite(id, categoryID, title, desc); err != nil {
		return err
	}
	s.navRemoteInvalidate()
	s.kickNavDataSync()
	return nil
}

// NavDeleteSite 删除站点
func (s *HostService) NavDeleteSite(id int64) error {
	ns, err := s.navStoreOrErr()
	if err != nil {
		return err
	}
	if err := ns.DeleteSite(id); err != nil {
		return err
	}
	s.navRemoteInvalidate()
	s.kickNavDataSync()
	return nil
}

// NavMoveSite 站点在分类内排序（0-based）
func (s *HostService) NavMoveSite(id int64, toIndex int) error {
	ns, err := s.navStoreOrErr()
	if err != nil {
		return err
	}
	if err := ns.MoveSite(id, toIndex); err != nil {
		return err
	}
	s.navRemoteInvalidate()
	s.kickNavDataSync()
	return nil
}

// NavMoveCategory 分类排序（0-based）
func (s *HostService) NavMoveCategory(id int64, toIndex int) error {
	ns, err := s.navStoreOrErr()
	if err != nil {
		return err
	}
	if err := ns.MoveCategory(id, toIndex); err != nil {
		return err
	}
	s.navRemoteInvalidate()
	s.kickNavDataSync()
	return nil
}

// NavAddCategory 显式新增分类（空名归"未分类"）
func (s *HostService) NavAddCategory(name, icon string) (int64, error) {
	ns, err := s.navStoreOrErr()
	if err != nil {
		return 0, err
	}
	id, err := ns.EnsureCategory(name)
	if err != nil {
		return 0, err
	}
	if icon != "" {
		err = ns.UpdateCategoryIcon(id, icon)
	}
	if err == nil {
		s.navRemoteInvalidate()
		s.kickNavDataSync()
	}
	return id, err
}

// NavRenameCategory 重命名分类
func (s *HostService) NavRenameCategory(id int64, name string) error {
	ns, err := s.navStoreOrErr()
	if err != nil {
		return err
	}
	if err := ns.RenameCategory(id, name); err != nil {
		return err
	}
	s.navRemoteInvalidate()
	s.kickNavDataSync()
	return nil
}

// NavDeleteCategory 删除分类（级联删除其下站点，前端需二次确认）
func (s *HostService) NavDeleteCategory(id int64) error {
	ns, err := s.navStoreOrErr()
	if err != nil {
		return err
	}
	if err := ns.DeleteCategory(id); err != nil {
		return err
	}
	s.navRemoteInvalidate()
	s.kickNavDataSync()
	return nil
}

// NavOpen 在系统浏览器打开网址
func (s *HostService) NavOpen(rawURL string) error {
	return s.rt.BookmarkOpen(rawURL)
}

// NavImportBookmarks 导入浏览器书签 HTML（mode: folder=原生文件夹 / domain=域名智能归类 / ai=AI 智能分类）。
// path 为空时弹系统文件选择框；用户取消返回 nil（前端判空跳过）。
// validate=true 时在导入前做网络校验，剔除无法访问的网址（进度走 nav:check-progress 事件）。
// ai 模式：LLM 配置解析失败或批次失败时自动回退域名规则，导入不中断。
// 返回 {imported, skipped_invalid, path, classify: 实际分类方式, ai_source: ref|default, ai_fallback: bool}。
func (s *HostService) NavImportBookmarks(path, mode string, validate bool) (map[string]interface{}, error) {
	ns, err := s.navStoreOrErr()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(path) == "" {
		ctx := s.rt.WailsCtx()
		if ctx == nil {
			return nil, fmt.Errorf("窗口上下文未就绪")
		}
		p, err := runtime.OpenFileDialog(ctx, runtime.OpenDialogOptions{
			Title:   "选择浏览器导出的书签 HTML 文件",
			Filters: []runtime.FileFilter{{DisplayName: "HTML 书签文件", Pattern: "*.html;*.htm"}},
		})
		if err != nil {
			return nil, err
		}
		if p == "" {
			return nil, nil // 用户取消
		}
		path = p
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取书签文件失败: %w", err)
	}
	folders, err := ParseNetscapeBookmarks(data)
	if err != nil {
		return nil, fmt.Errorf("解析书签失败: %w", err)
	}

	// 导入前校验：格式校验（必做）+ 可选网络校验，剔除无效网址
	folders, skippedInvalid := FilterInvalidOnImport(folders, validate, func(done, total int) {
		s.rt.Emit(NavCheckEventProgress, map[string]interface{}{"done": done, "total": total, "running": true})
	})
	if validate {
		s.rt.Logger.Infof("[Nav] Import pre-check done: %d invalid url(s) dropped", skippedInvalid)
	}

	aiSource, aiFallback := "", false
	if mode == NavClassifyAI {
		cfg := s.rt.ResolveNavLLM()
		if cfg == nil {
			mode = NavClassifyDomain // 无可用大模型：回退域名规则
		} else {
			aiSource = cfg.Source
			res, err := s.rt.NavClassifyWithAI(cfg, folders, func(done, total int) {
				s.rt.Emit("nav:ai-progress", map[string]int{"done": done, "total": total})
			})
			if err != nil {
				s.rt.Logger.Warnf("[Nav] AI classify failed, fallback to domain: %v", err)
				mode = NavClassifyDomain
				aiSource = ""
			} else {
				aiFallback = res.Fallback
				// AI 结果与 folders 遍历序一一对应，按下标注入目标分类
				idx := 0
				imported, err := ApplyNavImportWithTarget(ns, folders, func(folderName, rawURL string) string {
					name := res.Categories[idx]
					idx++
					if name == "" {
						return uncategorizedFolderName
					}
					return name
				})
				s.rt.Logger.Infof("[Nav] Imported %d sites from %s (mode=ai source=%s ai=%d fallback=%v skipped=%d)",
					imported, filepath.Base(path), aiSource, res.AICount, aiFallback, skippedInvalid)
				// 统一存储：批量导入后由 outbox 增量推送（搜索投影同事务维护）
				s.kickNavDataSync()
				return map[string]interface{}{
					"imported": imported, "skipped_invalid": skippedInvalid, "path": path, "classify": "ai",
					"ai_source": aiSource, "ai_fallback": aiFallback,
				}, err
			}
		}
	}

	imported, err := ApplyNavImport(ns, folders, mode)
	if err != nil {
		return nil, err
	}
	s.rt.Logger.Infof("[Nav] Imported %d sites from %s (mode=%s skipped=%d)", imported, filepath.Base(path), mode, skippedInvalid)
	// 统一存储：批量导入后由 outbox 增量推送
	s.kickNavDataSync()
	return map[string]interface{}{
		"imported": imported, "skipped_invalid": skippedInvalid, "path": path, "classify": mode,
		"ai_source": aiSource, "ai_fallback": aiFallback,
	}, nil
}

// ==================== 网址导航：AI 大模型设置 ====================

// NavLLMOptions 返回设置页「大模型」已配置的选项列表（下拉框数据源）
func (s *HostService) NavLLMOptions() []NavLLMOption {
	return s.rt.ListNavLLMOptions()
}

// NavLLMStatus 返回导航当前生效的大模型状态（导入对话框与设置弹窗展示用）
// 返回 {available, source: ref|default|"", model, llm_id}
func (s *HostService) NavLLMStatus() map[string]interface{} {
	ref := s.rt.loadNavLLMSettings()
	cfg := s.rt.ResolveNavLLM()
	out := map[string]interface{}{
		"available": cfg != nil,
		"source":    "",
		"model":     "",
		"llm_id":    ref.LLMID,
	}
	if cfg != nil {
		out["source"] = cfg.Source
		out["model"] = cfg.Model
	}
	return out
}

// NavLLMSave 保存大模型选择（llmID 为空 = 跟随设置页默认模型），保存后立即生效
func (s *HostService) NavLLMSave(llmID string) error {
	return s.rt.SaveNavLLMSettings(llmID)
}

// NavLLMTest 测试当前生效的大模型连通性（设置弹窗「测试连通」按钮）
func (s *HostService) NavLLMTest() map[string]interface{} {
	cfg := s.rt.ResolveNavLLM()
	if cfg == nil {
		return map[string]interface{}{"ok": false, "error": "未配置大模型，请先在主程序设置中添加"}
	}
	start := time.Now()
	_, err := newNavAIClient(cfg).chatOnce("你是连通性测试助手。", "回复 OK 两个字母即可。")
	out := map[string]interface{}{"ok": err == nil, "model": cfg.Model, "latency_ms": time.Since(start).Milliseconds()}
	if err != nil {
		out["error"] = err.Error()
	}
	return out
}

// ==================== 热点榜单绑定 ====================

// NavHotList 返回当前榜单（启动时为缓存内容，可能为空；不触发网络请求）
func (s *HostService) NavHotList() ([]HotBoard, error) {
	if s.hot == nil {
		return nil, fmt.Errorf("热点服务未初始化")
	}
	return s.hot.Boards(), nil
}

// NavHotRefresh 立即拉取全部启用源（单源失败隔离，约 6s 内返回）
func (s *HostService) NavHotRefresh() ([]HotBoard, error) {
	if s.hot == nil {
		return nil, fmt.Errorf("热点服务未初始化")
	}
	return s.hot.Refresh(), nil
}

// NavHotSources 内置源定义列表（设置弹窗：未启用源选择用）
func (s *HostService) NavHotSources() ([]map[string]string, error) {
	out := make([]map[string]string, 0, len(builtinHotSources))
	for _, d := range builtinHotSources {
		out = append(out, map[string]string{"id": d.id, "name": d.name, "icon": d.icon})
	}
	return out, nil
}

// NavHotGetConfig 热点配置（源勾选/条数/面板开关/聚合源）
func (s *HostService) NavHotGetConfig() (HotConfig, error) {
	if s.hot == nil {
		return HotConfig{}, fmt.Errorf("热点服务未初始化")
	}
	return s.hot.GetConfig(), nil
}

// NavHotSaveConfig 保存热点配置（保存后通常需 Refresh 生效）
func (s *HostService) NavHotSaveConfig(cfg HotConfig) error {
	if s.hot == nil {
		return fmt.Errorf("热点服务未初始化")
	}
	return s.hot.SaveConfig(cfg)
}

// ==================== 网址导航：设置与网址校验 ====================

// NavSettingsGet 读取导航设置（搜索引擎列表 + 校验开关/周期/自动清理）
func (s *HostService) NavSettingsGet() NavSettings {
	return s.rt.LoadNavSettings()
}

// NavSettingsSave 保存导航设置（含搜索引擎增改；校验周期会夹紧到 1~365 天）
func (s *HostService) NavSettingsSave(st NavSettings) error {
	// 保留原上次校验时间，避免前端未回传时被清零（清零会导致下次启动立即重跑校验）
	old := s.rt.LoadNavSettings()
	if strings.TrimSpace(st.LastCheckAt) == "" {
		st.LastCheckAt = old.LastCheckAt
	}
	if err := s.rt.SaveNavSettings(st); err != nil {
		return err
	}
	// 搜索同步开关翻转联动：关闭 → 清空主程序侧数据（用户收回授权立即生效）；
	// 开启 → 立即全量对账。异步执行不阻塞设置保存。
	if navSyncEnabled(old) != navSyncEnabled(st) {
		go s.navSyncToggle(navSyncEnabled(st))
	}
	return nil
}

// NavCheckStart 立即执行全量网址校验（异步，进度走 nav:check-progress / nav:check-done 事件）
func (s *HostService) NavCheckStart() error {
	if s.check == nil {
		return fmt.Errorf("校验服务未初始化（导航库未就绪）")
	}
	if !s.check.Start() {
		return fmt.Errorf("校验已在进行中")
	}
	return nil
}

// NavCheckCancel 取消进行中的校验
func (s *HostService) NavCheckCancel() {
	if s.check != nil {
		s.check.Cancel()
	}
}

// NavCheckStatus 校验状态（运行中/进度/无效数量/上次校验时间）
func (s *HostService) NavCheckStatus() map[string]interface{} {
	if s.check == nil {
		return map[string]interface{}{"running": false, "invalid_count": 0}
	}
	return s.check.Status()
}

// NavInvalidSites 校验判定为无效的站点列表（前端"清理无效网址"预览）
func (s *HostService) NavInvalidSites() ([]*NavSite, error) {
	ns, err := s.navStoreOrErr()
	if err != nil {
		return nil, err
	}
	return ns.ListInvalidSites()
}

// NavDeleteInvalidSites 一键清理全部无效网址，返回删除条数
func (s *HostService) NavDeleteInvalidSites() (int, error) {
	ns, err := s.navStoreOrErr()
	if err != nil {
		return 0, err
	}
	n, err := ns.DeleteInvalidSites()
	if err == nil {
		s.rt.Logger.Infof("[NavCheck] removed %d invalid site(s)", n)
		if n > 0 {
			// 统一存储：删除已由 outbox 记录，搜索投影随 data.push 清理
			s.kickNavDataSync()
		}
	}
	return n, err
}
