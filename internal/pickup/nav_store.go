package pickup

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/a508729728-maker/trace-local-ai/internal/data"
)

// ==================== 网址导航本地存储（cache.json + outbox.jsonl） ====================
// 架构约束（《插件数据统一存储规范_v1.1.md》铁律一/二）：
//   - 插件进程不打开主程序 app.db / fts_index.db，也不引入 SQLite；
//   - 主程序在线时，变更经 ParentRPC data.push 写入主库（见 nav_data_sync.go）；
//   - 主程序离线时，变更先落本地 cache.json + 追加 outbox.jsonl，启动/重连后批量补齐；
//   - cache.json 是插件 UI 的离线读取源；outbox.jsonl 是待推送队列（成功落库后才删除）。
//
// 文件模型：
//
//	runtime_cache/cache.json     UI 快照（原子替换，保留 .bak 上一版本）
//	runtime_cache/outbox.jsonl   append-only，一行一条 {op, entity, local_id, payload, rev, ts}

const (
	navCacheFileName   = "cache.json"
	navCacheTmpSuffix  = ".tmp"
	navCacheBakSuffix  = ".bak"
	navOutboxFileName  = "outbox.jsonl"
	navCacheVersion    = 1
	navCacheMaxSites   = 20000 // 与主库单插件单实体容量上限一致（本地离线新增的上限）
	navCacheRecentCap  = 500   // 已同步站点的 LRU 上限（规范 §5.3 禁止全量镜像）
	navEntityLink      = "link"
	navEntityCategory  = "link_category"
	navOutboxOpUpsert  = "upsert"
	navOutboxOpDelete  = "delete"
	navTimeLayout      = time.RFC3339Nano
	navOutboxLineLimit = 8 << 20 // 单行保护：异常大行直接跳过，避免读文件撑爆内存
)

// NavCategory 导航分类
type NavCategory struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Icon string `json:"icon"`
	Sort int    `json:"sort"`
}

// NavSite 导航站点
type NavSite struct {
	ID         int64  `json:"id"`
	CategoryID int64  `json:"category_id"`
	Title      string `json:"title"`
	URL        string `json:"url"`
	Desc       string `json:"desc"`    // 描述（二期语义检索的向量化来源）
	Favicon    string `json:"favicon"` // favicon URL 或 data URI
	Sort       int    `json:"sort"`
	CreatedAt  string `json:"created_at"`
	Status     int    `json:"status"`     // 网址校验结果：0=正常/未校验 1=无效
	CheckedAt  string `json:"checked_at"` // 最近一次校验时间（RFC3339）
	LastError  string `json:"last_error"` // 判定无效的原因（HTTP 404 / 超时等）
}

const (
	// NavSiteOK 网址正常（或尚未校验）
	NavSiteOK = 0
	// NavSiteInvalid 网址校验判定为无效
	NavSiteInvalid = 1
)

// navOutboxPayload 待推送记录的有效载荷（自包含：推送时无需再回查 cache，避免并发读到新值）
type navOutboxPayload struct {
	Title     string          `json:"title,omitempty"`
	Body      string          `json:"body,omitempty"`
	Tags      string          `json:"tags,omitempty"`
	Meta      json.RawMessage `json:"meta,omitempty"`
	CreatedAt string          `json:"created_at,omitempty"`
	UpdatedAt string          `json:"updated_at,omitempty"`
}

// navOutboxEntry 一行 outbox 记录（字段与《插件数据统一存储规范》§5.1 对齐）
type navOutboxEntry struct {
	ID      int64            `json:"id"`
	Op      string           `json:"op"`
	Entity  string           `json:"entity"`
	LocalID string           `json:"local_id"`
	Payload navOutboxPayload `json:"payload"`
	Rev     int64            `json:"rev"`
	TS      string           `json:"ts"`
}

// navCacheFile cache.json 结构。
// Revs/Created/Updated/ServerRev 以 "entity:local_id" 为键，避免分类与站点 id 冲突。
type navCacheFile struct {
	Version     int               `json:"version"`
	CategorySeq int64             `json:"category_seq"`
	SiteSeq     int64             `json:"site_seq"`
	OutboxSeq   int64             `json:"outbox_seq"`
	Categories  []*NavCategory    `json:"categories"`
	Sites       []*NavSite        `json:"sites"`
	Revs        map[string]int64  `json:"revs,omitempty"`
	Created     map[string]string `json:"created_at,omitempty"`
	Updated     map[string]string `json:"updated_at,omitempty"`
	ServerRev   map[string]int64  `json:"server_rev,omitempty"`
	// PullCursors data.pull 增量游标（entity → 服务端不透明游标），用于重连后只拉变更。
	PullCursors map[string]string `json:"pull_cursors,omitempty"`
	// RemoteMaxSiteID/RemoteMaxCategoryID 主库已见最大 id：本地新 id 从这里继续，
	// 避免本地缓存只保留最近 500 条时与主库历史 id 撞号。
	RemoteMaxSiteID     int64  `json:"remote_max_site_id,omitempty"`
	RemoteMaxCategoryID int64  `json:"remote_max_category_id,omitempty"`
	SavedAt             string `json:"saved_at"`
}

// NavStore 导航库（本地快照 + 待推送队列）
type NavStore struct {
	mu         sync.Mutex
	dir        string
	cachePath  string
	outboxPath string
	data       navCacheFile
	bulkDepth  int              // >0 时合并落盘（批量导入/校验场景）
	pending    []navOutboxEntry // 本次落盘待追加的行（bulk 期间累积）
}

// OpenNavStore 打开（必要时创建）导航本地存储
func OpenNavStore(cacheDir string) (*NavStore, error) {
	if err := os.MkdirAll(cacheDir, 0755); err != nil {
		return nil, err
	}
	s := &NavStore{
		dir:        cacheDir,
		cachePath:  filepath.Join(cacheDir, navCacheFileName),
		outboxPath: filepath.Join(cacheDir, navOutboxFileName),
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	loaded, err := s.loadCacheLocked()
	if err != nil {
		return nil, err
	}
	if !loaded {
		// 过渡：旧版 nav.db 只读导入一次，避免升级后书签丢失（P4 迁移向导完成后删除本分支）
		if imported, err := s.importLegacyNavDBLocked(); err != nil {
			return nil, err
		} else if imported {
			if err := s.flushLocked(); err != nil {
				return nil, err
			}
		}
	}
	// outbox 中已存在的行 id 可能大于 cache 记录（上次追加后未落 cache 即退出），
	// 校正自增序号避免 id 复用导致误删。
	if entries, err := readNavOutbox(s.outboxPath); err == nil {
		var maxID int64
		for _, e := range entries {
			if e.ID > maxID {
				maxID = e.ID
			}
		}
		if maxID > s.data.OutboxSeq {
			s.data.OutboxSeq = maxID
			if err := s.writeCacheLocked(); err != nil {
				return nil, err
			}
		}
	}
	return s, nil
}

func (s *NavStore) normalizeLocked() {
	if s.data.Version == 0 {
		s.data.Version = navCacheVersion
	}
	if s.data.Revs == nil {
		s.data.Revs = map[string]int64{}
	}
	if s.data.Created == nil {
		s.data.Created = map[string]string{}
	}
	if s.data.Updated == nil {
		s.data.Updated = map[string]string{}
	}
	if s.data.ServerRev == nil {
		s.data.ServerRev = map[string]int64{}
	}
	if s.data.PullCursors == nil {
		s.data.PullCursors = map[string]string{}
	}
	for _, c := range s.data.Categories {
		if c.ID > s.data.CategorySeq {
			s.data.CategorySeq = c.ID
		}
	}
	for _, site := range s.data.Sites {
		if site.ID > s.data.SiteSeq {
			s.data.SiteSeq = site.ID
		}
	}
}

// loadCacheLocked 读取 cache.json；损坏时回退 .bak。返回 false 表示无可用快照。
func (s *NavStore) loadCacheLocked() (bool, error) {
	for _, path := range []string{s.cachePath, s.cachePath + navCacheBakSuffix} {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var cf navCacheFile
		if err := json.Unmarshal(raw, &cf); err != nil {
			continue
		}
		s.data = cf
		s.normalizeLocked()
		if path != s.cachePath {
			// .bak 可用：立即恢复主文件
			_ = s.writeCacheLocked()
		}
		return true, nil
	}
	// 主文件存在但无法解析：移到 .corrupt 保留现场，避免静默覆盖
	if _, err := os.Stat(s.cachePath); err == nil {
		_ = os.Rename(s.cachePath, s.cachePath+".corrupt-"+strconv.FormatInt(time.Now().Unix(), 10))
	}
	s.data = navCacheFile{Version: navCacheVersion}
	s.normalizeLocked()
	return false, nil
}

func (s *NavStore) writeCacheLocked() error {
	s.data.Version = navCacheVersion
	s.data.SavedAt = time.Now().Format(navTimeLayout)
	raw, err := json.MarshalIndent(&s.data, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.cachePath + navCacheTmpSuffix
	if err := os.WriteFile(tmp, raw, 0644); err != nil {
		return err
	}
	if _, err := os.Stat(s.cachePath); err == nil {
		_ = os.Remove(s.cachePath + navCacheBakSuffix)
		_ = os.Rename(s.cachePath, s.cachePath+navCacheBakSuffix)
	}
	return os.Rename(tmp, s.cachePath)
}

func (s *NavStore) persistLocked() error {
	if s.bulkDepth > 0 {
		return nil
	}
	return s.flushLocked()
}

// flushLocked 先把待推送行追加到 outbox（fsync），再原子替换 cache。
func (s *NavStore) flushLocked() error {
	var firstErr error
	if len(s.pending) > 0 {
		if err := appendNavOutbox(s.outboxPath, s.pending); err != nil {
			firstErr = err
		} else {
			s.pending = nil
		}
	}
	if err := s.writeCacheLocked(); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

// BeginBulk 合并落盘（批量导入/校验）：期间只改内存与待推送队列，结束时一次 fsync。
func (s *NavStore) BeginBulk() {
	s.mu.Lock()
	s.bulkDepth++
	s.mu.Unlock()
}

// EndBulk 结束批量并落盘。
func (s *NavStore) EndBulk() {
	s.mu.Lock()
	if s.bulkDepth > 0 {
		s.bulkDepth--
	}
	var err error
	if s.bulkDepth == 0 {
		err = s.flushLocked()
	}
	s.mu.Unlock()
	_ = err
}

// ==================== 待推送队列 ====================

// PendingOutbox 读取待推送行（跳过末行残缺/脏行）。
func (s *NavStore) PendingOutbox() ([]navOutboxEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return readNavOutbox(s.outboxPath)
}

// RemoveOutboxEntries 删除已确认落库的行（按行 id，保留并发期间新追加的行）。
func (s *NavStore) RemoveOutboxEntries(ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	drop := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		drop[id] = struct{}{}
	}
	entries, err := readNavOutbox(s.outboxPath)
	if err != nil {
		return err
	}
	kept := make([]navOutboxEntry, 0, len(entries))
	for _, e := range entries {
		if _, ok := drop[e.ID]; ok {
			continue
		}
		kept = append(kept, e)
	}
	if len(kept) == len(entries) {
		return nil
	}
	return rewriteNavOutbox(s.outboxPath, kept)
}

// ApplyServerRevs 记录主库回执的 server_rev（冲突/skip 时用于本地覆盖与后续比较）。
func (s *NavStore) ApplyServerRevs(entity string, revs map[string]int64) {
	if len(revs) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.ServerRev == nil {
		s.data.ServerRev = map[string]int64{}
	}
	for localID, rev := range revs {
		key := navRevKey(entity, localID)
		s.data.ServerRev[key] = rev
		// 本地 rev 不得低于主库：否则下次 push 会被判定为旧版本
		if rev > s.data.Revs[key] {
			s.data.Revs[key] = rev
		}
	}
	_ = s.writeCacheLocked()
}

// PullCursor 返回某实体的增量拉取游标（空串表示需要从头拉取）。
func (s *NavStore) PullCursor(entity string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.PullCursors[entity]
}

// ApplyRemote 把 data.pull 返回的一页记录合并进本地缓存。
//
// 合并规则（P2）：
//   - outbox 中仍有待推送变更的 local_id 以本地为准，远程记录跳过（outbox 优先）；
//   - 软删记录从本地缓存移除（同样不覆盖未推送变更）；
//   - 其余记录按主库值覆盖，并记录 server_rev / updated_at，保持后续 push 的版本比较正确；
//   - 合并后执行 LRU 淘汰（已同步站点 ≤ navCacheRecentCap），未推送记录永不淘汰。
func (s *NavStore) ApplyRemote(entity string, records []data.PullRecord, nextCursor string) (applied, removed int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	pending, err := s.pendingKeysLocked()
	if err != nil {
		return 0, 0, err
	}

	now := navNow()
	for i := range records {
		rec := &records[i]
		localID := strings.TrimSpace(rec.LocalID)
		if localID == "" {
			continue
		}
		key := navRevKey(entity, localID)
		// 即使本地有未推送变更，也记录主库版本号：后续 push 的 LWW 比较需要它。
		s.data.ServerRev[key] = rec.Rev
		if rec.Rev > s.data.Revs[key] {
			s.data.Revs[key] = rec.Rev
		}
		if _, ok := pending[key]; ok {
			continue // 本地有未推送变更：远程值不覆盖，等 push 后再拉取
		}

		updated := strings.TrimSpace(rec.UpdatedAt)
		if updated == "" {
			updated = now
		}
		s.data.Updated[key] = updated

		if rec.Deleted {
			if s.removeLocalLocked(entity, localID) {
				removed++
			}
			s.dropMetaLocked(key)
			continue
		}
		created := strings.TrimSpace(rec.CreatedAt)
		if created == "" {
			created = updated
		}
		s.data.Created[key] = created

		switch entity {
		case navEntityCategory:
			cat := navCategoryFromRemote(localID, rec)
			if cat == nil {
				continue
			}
			s.upsertCategoryLocked(cat)
			if cat.ID > s.data.RemoteMaxCategoryID {
				s.data.RemoteMaxCategoryID = cat.ID
			}
			applied++
		case navEntityLink:
			site := navSiteFromRemote(localID, rec)
			if site == nil {
				continue
			}
			site.CreatedAt = created
			s.upsertSiteLocked(site)
			if site.ID > s.data.RemoteMaxSiteID {
				s.data.RemoteMaxSiteID = site.ID
			}
			applied++
		}
	}

	if strings.TrimSpace(nextCursor) != "" {
		s.data.PullCursors[entity] = nextCursor
	}
	s.pruneLocked(pending)
	return applied, removed, s.writeCacheLocked()
}

// PruneCache 在 outbox 清理后淘汰超出 LRU 上限的已同步站点。
func (s *NavStore) PruneCache() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	pending, err := s.pendingKeysLocked()
	if err != nil {
		return err
	}
	before := len(s.data.Sites)
	s.pruneLocked(pending)
	if len(s.data.Sites) == before {
		return nil
	}
	return s.writeCacheLocked()
}

func (s *NavStore) pendingKeysLocked() (map[string]struct{}, error) {
	entries, err := readNavOutbox(s.outboxPath)
	if err != nil {
		return nil, err
	}
	out := make(map[string]struct{}, len(entries))
	for _, e := range entries {
		out[navRevKey(e.Entity, e.LocalID)] = struct{}{}
	}
	return out, nil
}

func (s *NavStore) removeLocalLocked(entity, localID string) bool {
	id, err := strconv.ParseInt(localID, 10, 64)
	if err != nil {
		return false
	}
	switch entity {
	case navEntityCategory:
		for i, c := range s.data.Categories {
			if c.ID == id {
				s.data.Categories = append(s.data.Categories[:i], s.data.Categories[i+1:]...)
				return true
			}
		}
	case navEntityLink:
		for i, site := range s.data.Sites {
			if site.ID == id {
				s.data.Sites = append(s.data.Sites[:i], s.data.Sites[i+1:]...)
				return true
			}
		}
	}
	return false
}

func (s *NavStore) upsertCategoryLocked(cat *NavCategory) {
	for i, c := range s.data.Categories {
		if c.ID == cat.ID {
			s.data.Categories[i] = cat
			return
		}
	}
	s.data.Categories = append(s.data.Categories, cat)
}

func (s *NavStore) upsertSiteLocked(site *NavSite) {
	for i, it := range s.data.Sites {
		if it.ID == site.ID {
			s.data.Sites[i] = site
			return
		}
	}
	s.data.Sites = append(s.data.Sites, site)
}

// pruneLocked LRU 淘汰：保留最近更新的 navCacheRecentCap 条已同步站点；
// outbox 未推送站点无条件保留（本地尚未落库，淘汰会丢数据）。
func (s *NavStore) pruneLocked(pending map[string]struct{}) {
	if len(s.data.Sites) <= navCacheRecentCap {
		return
	}
	type item struct {
		site *NavSite
		key  string
		ts   string
	}
	list := make([]item, 0, len(s.data.Sites))
	for _, site := range s.data.Sites {
		key := navRevKey(navEntityLink, navLocalID(site.ID))
		ts := s.data.Updated[key]
		if ts == "" {
			ts = site.CreatedAt
		}
		list = append(list, item{site: site, key: key, ts: ts})
	}
	sort.SliceStable(list, func(i, j int) bool { return navTimeAfter(list[i].ts, list[j].ts) })

	kept := make([]*NavSite, 0, navCacheRecentCap+len(pending))
	keptKeys := make(map[string]struct{}, navCacheRecentCap+len(pending))
	synced := 0
	for _, it := range list {
		if _, ok := pending[it.key]; ok {
			kept = append(kept, it.site)
			keptKeys[it.key] = struct{}{}
			continue
		}
		if synced >= navCacheRecentCap {
			continue
		}
		kept = append(kept, it.site)
		keptKeys[it.key] = struct{}{}
		synced++
	}
	s.data.Sites = kept
	// 同步清理被淘汰站点的版本/时间元数据，避免 cache.json 里仍残留全量镜像。
	for _, it := range list {
		if _, ok := keptKeys[it.key]; ok {
			continue
		}
		s.dropMetaLocked(it.key)
	}
}

// dropMetaLocked 清理某条记录在缓存中的版本/时间元数据。
func (s *NavStore) dropMetaLocked(key string) {
	delete(s.data.Revs, key)
	delete(s.data.ServerRev, key)
	delete(s.data.Created, key)
	delete(s.data.Updated, key)
}

// navTimeAfter 判断 a 是否晚于 b（解析失败退化为字符串比较，保证排序不 panic）。
func navTimeAfter(a, b string) bool {
	at, aErr := time.Parse(navTimeLayout, a)
	bt, bErr := time.Parse(navTimeLayout, b)
	if aErr == nil && bErr == nil {
		return at.After(bt)
	}
	return a > b
}

// Path 本地快照路径（日志/诊断用）
func (s *NavStore) Path() string { return s.cachePath }

// OutboxPath 待推送队列路径
func (s *NavStore) OutboxPath() string { return s.outboxPath }

// ==================== 分类 ====================

// EnsureCategory 按名取分类（不存在则创建，返回 id）
func (s *NavStore) EnsureCategory(name string) (int64, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = uncategorizedFolderName
	}
	s.mu.Lock()
	if c := s.findCategoryByNameLocked(name); c != nil {
		id := c.ID
		s.mu.Unlock()
		return id, nil
	}
	c := &NavCategory{
		ID:   s.nextCategoryIDLocked(),
		Name: name,
		Sort: s.nextCategorySortLocked(),
	}
	s.data.Categories = append(s.data.Categories, c)
	s.touchCategoryLocked(c)
	err := s.persistLocked()
	s.mu.Unlock()
	return c.ID, err
}

// ListCategories 分类列表（sort 升序，同序按 id）
func (s *NavStore) ListCategories() ([]*NavCategory, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*NavCategory, 0, len(s.data.Categories))
	for _, c := range s.data.Categories {
		cp := *c
		out = append(out, &cp)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Sort != out[j].Sort {
			return out[i].Sort < out[j].Sort
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// RenameCategory 重命名分类（名唯一冲突时报错）
func (s *NavStore) RenameCategory(id int64, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("分类名不能为空")
	}
	s.mu.Lock()
	c := s.findCategoryLocked(id)
	if c == nil {
		s.mu.Unlock()
		return fmt.Errorf("分类不存在: %d", id)
	}
	if other := s.findCategoryByNameLocked(name); other != nil && other.ID != id {
		s.mu.Unlock()
		return fmt.Errorf("分类名已存在: %s", name)
	}
	c.Name = name
	s.touchCategoryLocked(c)
	err := s.persistLocked()
	s.mu.Unlock()
	return err
}

// UpdateCategoryIcon 更新分类图标
func (s *NavStore) UpdateCategoryIcon(id int64, icon string) error {
	s.mu.Lock()
	c := s.findCategoryLocked(id)
	if c == nil {
		s.mu.Unlock()
		return fmt.Errorf("分类不存在: %d", id)
	}
	c.Icon = icon
	s.touchCategoryLocked(c)
	err := s.persistLocked()
	s.mu.Unlock()
	return err
}

// MoveCategory 调整分类排序（0-based 目标位置，其余顺移）
func (s *NavStore) MoveCategory(id int64, toIndex int) error {
	s.mu.Lock()
	cats := s.sortedCategoriesLocked()
	var moved *NavCategory
	order := make([]*NavCategory, 0, len(cats))
	for _, c := range cats {
		if c.ID == id {
			moved = c
			continue
		}
		order = append(order, c)
	}
	if moved == nil {
		s.mu.Unlock()
		return fmt.Errorf("分类不存在: %d", id)
	}
	if toIndex < 0 {
		toIndex = 0
	}
	if toIndex > len(order) {
		toIndex = len(order)
	}
	order = append(order[:toIndex], append([]*NavCategory{moved}, order[toIndex:]...)...)
	for i, c := range order {
		c.Sort = i + 1
		s.touchCategoryLocked(c)
	}
	err := s.persistLocked()
	s.mu.Unlock()
	return err
}

// DeleteCategory 删除分类（级联删站点；分类下站点将无处安放，用户已在 UI 确认）
func (s *NavStore) DeleteCategory(id int64) error {
	s.mu.Lock()
	if s.findCategoryLocked(id) == nil {
		s.mu.Unlock()
		return fmt.Errorf("分类不存在: %d", id)
	}
	kept := make([]*NavSite, 0, len(s.data.Sites))
	for _, site := range s.data.Sites {
		if site.CategoryID == id {
			s.enqueueDeleteLocked(navEntityLink, navLocalID(site.ID))
			continue
		}
		kept = append(kept, site)
	}
	s.data.Sites = kept
	cats := make([]*NavCategory, 0, len(s.data.Categories))
	for _, c := range s.data.Categories {
		if c.ID == id {
			continue
		}
		cats = append(cats, c)
	}
	s.data.Categories = cats
	s.enqueueDeleteLocked(navEntityCategory, navLocalID(id))
	err := s.persistLocked()
	s.mu.Unlock()
	return err
}

// ==================== 站点 ====================

// UpsertSite 新增/更新站点（同 URL 更新元信息不新增，返回站点 id）
func (s *NavStore) UpsertSite(categoryID int64, title, rawURL, desc, favicon string) (int64, error) {
	title = strings.TrimSpace(title)
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return 0, fmt.Errorf("网址不能为空")
	}
	if title == "" {
		title = rawURL
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	cat := s.findCategoryLocked(categoryID)
	if cat == nil {
		return 0, fmt.Errorf("分类不存在: %d", categoryID)
	}

	for _, site := range s.data.Sites {
		if site.URL != rawURL {
			continue
		}
		site.Title = title
		site.Desc = desc
		site.Favicon = favicon
		site.CategoryID = categoryID
		s.touchSiteLocked(site, cat.Name)
		if err := s.persistLocked(); err != nil {
			return site.ID, err
		}
		return site.ID, nil
	}

	if len(s.data.Sites) >= navCacheMaxSites {
		return 0, fmt.Errorf("书签数量已达上限 %d", navCacheMaxSites)
	}
	site := &NavSite{
		ID:         s.nextSiteIDLocked(),
		CategoryID: categoryID,
		Title:      title,
		URL:        rawURL,
		Desc:       desc,
		Favicon:    favicon,
		Sort:       s.nextSiteSortLocked(categoryID),
		CreatedAt:  time.Now().Format(navTimeLayout),
	}
	s.data.Sites = append(s.data.Sites, site)
	s.touchSiteLocked(site, cat.Name)
	if err := s.persistLocked(); err != nil {
		return site.ID, err
	}
	return site.ID, nil
}

// ListSites 站点列表（可按分类过滤；排序：sort 升序 → id 倒序）
func (s *NavStore) ListSites(categoryID int64) ([]*NavSite, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*NavSite, 0, len(s.data.Sites))
	for _, site := range s.data.Sites {
		if categoryID > 0 && site.CategoryID != categoryID {
			continue
		}
		cp := *site
		out = append(out, &cp)
	}
	sortSites(out)
	return out, nil
}

// SearchSites 关键词搜索（标题/URL/描述，分级评分降序返回）。
func (s *NavStore) SearchSites(keyword string) ([]*NavSite, error) {
	kw := strings.TrimSpace(keyword)
	if kw == "" {
		return s.ListSites(0)
	}
	s.mu.Lock()
	all := make([]*NavSite, 0, len(s.data.Sites))
	for _, site := range s.data.Sites {
		cp := *site
		all = append(all, &cp)
	}
	s.mu.Unlock()
	sortSites(all)

	kwLower := strings.ToLower(kw)
	type scoredSite struct {
		site  *NavSite
		score int
	}
	scored := make([]scoredSite, 0, len(all))
	for _, site := range all {
		if score := navSiteSearchScore(site, kwLower); score > 0 {
			scored = append(scored, scoredSite{site, score})
		}
	}
	sort.SliceStable(scored, func(i, j int) bool { return scored[i].score > scored[j].score })

	result := make([]*NavSite, 0, len(scored))
	for _, it := range scored {
		result = append(result, it.site)
	}
	return result, nil
}

// ListInvalidSites 校验判定为无效的站点（前端"清理无效网址"列表）
func (s *NavStore) ListInvalidSites() ([]*NavSite, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*NavSite, 0, 4)
	for _, site := range s.data.Sites {
		if site.Status == NavSiteInvalid {
			cp := *site
			out = append(out, &cp)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

// SetSiteCheck 写入单个站点的校验结果（本地元数据，不进入待推送队列）
func (s *NavStore) SetSiteCheck(id int64, status int, errMsg string) error {
	s.mu.Lock()
	site := s.findSiteLocked(id)
	if site == nil {
		s.mu.Unlock()
		return fmt.Errorf("站点不存在: %d", id)
	}
	site.Status = status
	site.CheckedAt = time.Now().Format(time.RFC3339)
	site.LastError = errMsg
	err := s.persistLocked()
	s.mu.Unlock()
	return err
}

// CountInvalidSites 无效站点数量
func (s *NavStore) CountInvalidSites() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, site := range s.data.Sites {
		if site.Status == NavSiteInvalid {
			n++
		}
	}
	return n, nil
}

// DeleteInvalidSites 清理全部标记无效的站点，返回删除条数
func (s *NavStore) DeleteInvalidSites() (int, error) {
	s.mu.Lock()
	kept := make([]*NavSite, 0, len(s.data.Sites))
	removed := 0
	for _, site := range s.data.Sites {
		if site.Status == NavSiteInvalid {
			s.enqueueDeleteLocked(navEntityLink, navLocalID(site.ID))
			removed++
			continue
		}
		kept = append(kept, site)
	}
	if removed > 0 {
		s.data.Sites = kept
	}
	err := s.persistLocked()
	s.mu.Unlock()
	return removed, err
}

// GetSite 单站点查询（搜索同步更新场景按 id 取最新数据）
func (s *NavStore) GetSite(id int64) (*NavSite, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	site := s.findSiteLocked(id)
	if site == nil {
		return nil, fmt.Errorf("站点不存在: %d", id)
	}
	cp := *site
	return &cp, nil
}

// UpdateSite 更新站点（title/desc/category_id；URL 不变）
func (s *NavStore) UpdateSite(id int64, categoryID int64, title, desc string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return fmt.Errorf("站点名不能为空")
	}
	s.mu.Lock()
	site := s.findSiteLocked(id)
	if site == nil {
		s.mu.Unlock()
		return fmt.Errorf("站点不存在: %d", id)
	}
	cat := s.findCategoryLocked(categoryID)
	if cat == nil {
		s.mu.Unlock()
		return fmt.Errorf("分类不存在: %d", categoryID)
	}
	site.Title = title
	site.Desc = desc
	site.CategoryID = categoryID
	s.touchSiteLocked(site, cat.Name)
	err := s.persistLocked()
	s.mu.Unlock()
	return err
}

// MoveSite 调整站点在其分类内的排序（0-based 目标位置）
func (s *NavStore) MoveSite(id int64, toIndex int) error {
	s.mu.Lock()
	site := s.findSiteLocked(id)
	if site == nil {
		s.mu.Unlock()
		return fmt.Errorf("站点不存在: %d", id)
	}
	cat := s.findCategoryLocked(site.CategoryID)
	catName := ""
	if cat != nil {
		catName = cat.Name
	}

	inCat := make([]*NavSite, 0, 8)
	for _, it := range s.data.Sites {
		if it.CategoryID == site.CategoryID {
			inCat = append(inCat, it)
		}
	}
	sortSites(inCat)
	order := make([]*NavSite, 0, len(inCat))
	for _, it := range inCat {
		if it.ID != id {
			order = append(order, it)
		}
	}
	if toIndex < 0 {
		toIndex = 0
	}
	if toIndex > len(order) {
		toIndex = len(order)
	}
	order = append(order[:toIndex], append([]*NavSite{site}, order[toIndex:]...)...)
	for i, it := range order {
		it.Sort = i + 1
		s.touchSiteLocked(it, catName)
	}
	err := s.persistLocked()
	s.mu.Unlock()
	return err
}

// DeleteSite 删除站点
func (s *NavStore) DeleteSite(id int64) error {
	s.mu.Lock()
	found := false
	kept := make([]*NavSite, 0, len(s.data.Sites))
	for _, site := range s.data.Sites {
		if site.ID == id {
			found = true
			continue
		}
		kept = append(kept, site)
	}
	if !found {
		s.mu.Unlock()
		return fmt.Errorf("站点不存在: %d", id)
	}
	s.data.Sites = kept
	s.enqueueDeleteLocked(navEntityLink, navLocalID(id))
	err := s.persistLocked()
	s.mu.Unlock()
	return err
}

// CountSites 站点总数（导入前判空提示用）
func (s *NavStore) CountSites() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.data.Sites), nil
}

// Close 关闭本地存储（把 pending 行与快照落盘）
func (s *NavStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.flushLocked()
}

// ==================== 内部工具 ====================

func navRevKey(entity, localID string) string { return entity + ":" + localID }

func navLocalID(id int64) string { return strconv.FormatInt(id, 10) }

func navNow() string { return time.Now().Format(navTimeLayout) }

func (s *NavStore) findCategoryLocked(id int64) *NavCategory {
	for _, c := range s.data.Categories {
		if c.ID == id {
			return c
		}
	}
	return nil
}

func (s *NavStore) findCategoryByNameLocked(name string) *NavCategory {
	for _, c := range s.data.Categories {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func (s *NavStore) findSiteLocked(id int64) *NavSite {
	for _, site := range s.data.Sites {
		if site.ID == id {
			return site
		}
	}
	return nil
}

func (s *NavStore) sortedCategoriesLocked() []*NavCategory {
	out := make([]*NavCategory, len(s.data.Categories))
	copy(out, s.data.Categories)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Sort != out[j].Sort {
			return out[i].Sort < out[j].Sort
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (s *NavStore) nextCategoryIDLocked() int64 {
	if s.data.CategorySeq < s.data.RemoteMaxCategoryID {
		s.data.CategorySeq = s.data.RemoteMaxCategoryID
	}
	s.data.CategorySeq++
	if s.data.CategorySeq < 1 {
		s.data.CategorySeq = 1
	}
	return s.data.CategorySeq
}

func (s *NavStore) nextSiteIDLocked() int64 {
	if s.data.SiteSeq < s.data.RemoteMaxSiteID {
		s.data.SiteSeq = s.data.RemoteMaxSiteID
	}
	s.data.SiteSeq++
	if s.data.SiteSeq < 1 {
		s.data.SiteSeq = 1
	}
	return s.data.SiteSeq
}

func (s *NavStore) nextCategorySortLocked() int {
	maxSort := 0
	for _, c := range s.data.Categories {
		if c.Sort > maxSort {
			maxSort = c.Sort
		}
	}
	return maxSort + 1
}

func (s *NavStore) nextSiteSortLocked(categoryID int64) int {
	maxSort := 0
	for _, site := range s.data.Sites {
		if site.CategoryID == categoryID && site.Sort > maxSort {
			maxSort = site.Sort
		}
	}
	return maxSort + 1
}

// touchCategoryLocked 生成分类 upsert 行（rev/时间戳在此统一递增）
func (s *NavStore) touchCategoryLocked(c *NavCategory) {
	localID := navLocalID(c.ID)
	key := navRevKey(navEntityCategory, localID)
	now := navNow()
	created := s.data.Created[key]
	if created == "" {
		created = now
		s.data.Created[key] = created
	}
	s.data.Updated[key] = now
	rev := s.data.Revs[key] + 1
	s.data.Revs[key] = rev

	meta, _ := json.Marshal(map[string]interface{}{"icon": c.Icon, "sort": c.Sort})
	s.enqueueLocked(navOutboxEntry{
		Op:      navOutboxOpUpsert,
		Entity:  navEntityCategory,
		LocalID: localID,
		Payload: navOutboxPayload{
			Title:     truncateNavRunes(c.Name, 2048),
			Meta:      meta,
			CreatedAt: created,
			UpdatedAt: now,
		},
		Rev: rev,
		TS:  now,
	})
}

// touchSiteLocked 生成站点 upsert 行。
// body 同时写入描述与 URL：主库 FTS 以 body 作为 subtitle，URL 必须可被检索到（规范 §6.2）。
func (s *NavStore) touchSiteLocked(site *NavSite, categoryName string) {
	localID := navLocalID(site.ID)
	key := navRevKey(navEntityLink, localID)
	now := navNow()
	created := strings.TrimSpace(site.CreatedAt)
	if created == "" {
		created = s.data.Created[key]
	}
	if created == "" {
		created = now
	}
	s.data.Created[key] = created
	s.data.Updated[key] = now
	rev := s.data.Revs[key] + 1
	s.data.Revs[key] = rev

	body := strings.TrimSpace(site.Desc)
	if body == "" {
		body = site.URL
	} else if !strings.Contains(strings.ToLower(body), strings.ToLower(site.URL)) {
		body = body + "\n" + site.URL
	}
	meta, _ := json.Marshal(map[string]interface{}{
		"url":           site.URL,
		"favicon":       site.Favicon,
		"category_id":   site.CategoryID,
		"category_name": categoryName,
		"sort":          site.Sort,
		"status":        site.Status,
		"checked_at":    site.CheckedAt,
		"last_error":    site.LastError,
	})
	s.enqueueLocked(navOutboxEntry{
		Op:      navOutboxOpUpsert,
		Entity:  navEntityLink,
		LocalID: localID,
		Payload: navOutboxPayload{
			Title:     truncateNavRunes(site.Title, 2048),
			Body:      truncateNavRunes(body, 2048),
			Tags:      truncateNavRunes(categoryName, 1024),
			Meta:      meta,
			CreatedAt: created,
			UpdatedAt: now,
		},
		Rev: rev,
		TS:  now,
	})
}

func (s *NavStore) enqueueDeleteLocked(entity, localID string) {
	key := navRevKey(entity, localID)
	now := navNow()
	s.data.Updated[key] = now
	rev := s.data.Revs[key] + 1
	s.data.Revs[key] = rev
	s.enqueueLocked(navOutboxEntry{
		Op:      navOutboxOpDelete,
		Entity:  entity,
		LocalID: localID,
		Payload: navOutboxPayload{UpdatedAt: now},
		Rev:     rev,
		TS:      now,
	})
}

func (s *NavStore) enqueueLocked(e navOutboxEntry) {
	s.data.OutboxSeq++
	e.ID = s.data.OutboxSeq
	s.pending = append(s.pending, e)
}

func truncateNavRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max])
}

func sortSites(sites []*NavSite) {
	sort.SliceStable(sites, func(i, j int) bool {
		if sites[i].Sort != sites[j].Sort {
			return sites[i].Sort < sites[j].Sort
		}
		return sites[i].ID > sites[j].ID
	})
}

// navSiteSearchScore 站点关键词评分（分级对齐宿主侧 NavSiteStore.Search）：
// 标题相等 100 > 标题前缀 90 > 标题包含 80 > URL 包含 60 > 描述包含 40；未命中返回 0。
// 标题缺失时回退 URL 充当标题（与搜索结果 Title 回退逻辑一致）。
func navSiteSearchScore(site *NavSite, kwLower string) int {
	title := strings.TrimSpace(site.Title)
	if title == "" {
		title = site.URL
	}
	titleLower := strings.ToLower(title)
	switch {
	case titleLower == kwLower:
		return 100
	case strings.HasPrefix(titleLower, kwLower):
		return 90
	case strings.Contains(titleLower, kwLower):
		return 80
	case strings.Contains(strings.ToLower(site.URL), kwLower):
		return 60
	case strings.Contains(strings.ToLower(site.Desc), kwLower):
		return 40
	}
	return 0
}

// ==================== outbox / cache 文件读写 ====================

func appendNavOutbox(path string, entries []navOutboxEntry) error {
	return appendOutboxRecords(path, entries)
}

func rewriteNavOutbox(path string, entries []navOutboxEntry) error {
	return rewriteOutboxRecords(path, entries)
}

// readNavOutbox 读取 outbox：跳过空行、末行残缺 JSON 与超长脏行（崩溃安全）。
func readNavOutbox(path string) ([]navOutboxEntry, error) {
	return readOutboxRecords(path, navOutboxLineLimit, func(e *navOutboxEntry) bool {
		if e.ID <= 0 || strings.TrimSpace(e.LocalID) == "" {
			return false
		}
		if e.Entity != navEntityLink && e.Entity != navEntityCategory {
			return false
		}
		if e.Op == "" {
			e.Op = navOutboxOpUpsert
		}
		return true
	})
}
