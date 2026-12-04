package service

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ==================== 网址导航手动推送快照（主程序侧只读索引） ====================
// 架构边界：
//   - 主程序绝不直接读取插件目录/插件 nav.db，唯一写入通道是 ParentRPC.PushNavSites
//     （session token 校验 + nav 白名单），且只在用户手动点击「推送到主程序」时发生；
//   - nav.db 仍是唯一真相源，本快照是用户主动导出的一份只读副本，不反向写插件；
//   - 数据全部驻留内存（RWMutex 保护），落盘为 data/nav_sites.json（临时文件 + rename 原子替换），
//     全程不持有插件 SQLite 锁，不存在跨进程并发/死锁风险。

const (
	navSiteSnapshotFile    = "nav_sites.json"
	navSiteSnapshotVersion = 1
	navSiteSnapshotMax     = 20000 // 单次快照条数上限（防御异常 payload）
	navSiteFieldMaxRunes   = 2048  // 单字段长度上限（标题/URL/描述/图标）
)

// navSiteCategory 持久化结构：一个分类及其站点快照
type navSiteCategory struct {
	ID        int64              `json:"id"`
	Name      string             `json:"name"`
	UpdatedAt time.Time          `json:"updated_at"`
	Sites     []model.SearchItem `json:"sites"`
}

// navSiteSnapshot 快照文件结构
type navSiteSnapshot struct {
	Version    int               `json:"version"`
	Plugin     string            `json:"plugin"`
	UpdatedAt  time.Time         `json:"updated_at"`
	Categories []navSiteCategory `json:"categories"`
}

// NavSiteStore 主程序侧「网址导航快照」索引
type NavSiteStore struct {
	mu       sync.RWMutex
	cats     []navSiteCategory
	items    []model.SearchItem // 拍平后的检索视图（按 URL 去重）
	path     string
	logger   *utils.Logger
	onChange func() // 快照变更回调（用于失效搜索缓存）
}

// NewNavSiteStore 创建站点快照存储（不做 IO，需显式 Load）
func NewNavSiteStore(dataDir string, logger *utils.Logger) *NavSiteStore {
	return &NavSiteStore{
		path:   filepath.Join(dataDir, navSiteSnapshotFile),
		logger: logger,
	}
}

// SetOnChange 设置快照变更回调（由 Kernel 注入搜索缓存失效）
func (s *NavSiteStore) SetOnChange(fn func()) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

// Load 从磁盘加载快照；文件不存在视为空快照（不报错）。
func (s *NavSiteStore) Load() {
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if !os.IsNotExist(err) && s.logger != nil {
			s.logger.Warnf("[NavSiteStore] Read snapshot failed: %v", err)
		}
		return
	}
	var snap navSiteSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		if s.logger != nil {
			s.logger.Warnf("[NavSiteStore] Corrupted snapshot %s: %v (ignored)", s.path, err)
		}
		return
	}
	cats := make([]navSiteCategory, 0, len(snap.Categories))
	total := 0
	for _, c := range snap.Categories {
		items := normalizeNavSiteItems(c.Sites)
		if len(items) == 0 {
			continue
		}
		total += len(items)
		if total > navSiteSnapshotMax {
			items = items[:len(items)-(total-navSiteSnapshotMax)]
			total = navSiteSnapshotMax
		}
		name := strings.TrimSpace(c.Name)
		if name == "" {
			name = "未分类"
		}
		cats = append(cats, navSiteCategory{ID: c.ID, Name: name, UpdatedAt: c.UpdatedAt, Sites: items})
		if total >= navSiteSnapshotMax {
			break
		}
	}

	s.mu.Lock()
	s.cats = cats
	s.items = flattenNavSites(cats)
	count := len(s.items)
	s.mu.Unlock()

	if s.logger != nil {
		s.logger.Infof("[NavSiteStore] Loaded %d pushed sites (%d categories) from %s", count, len(cats), s.path)
	}
}

// ReplaceNavSites 接收一次用户手动推送并原子替换快照。
// scope=all 全量替换；scope=category 仅替换指定分类（其余分类保留）。
func (s *NavSiteStore) ReplaceNavSites(scope string, categoryID int64, groups []model.NavSiteGroup) (int, error) {
	normalized := normalizeNavGroups(groups)
	total := 0
	for _, g := range normalized {
		total += len(g.Sites)
	}
	if total == 0 {
		return 0, fmt.Errorf("站点快照为空")
	}
	if total > navSiteSnapshotMax {
		return 0, fmt.Errorf("站点数量超过上限 %d", navSiteSnapshotMax)
	}

	now := time.Now()
	next := make([]navSiteCategory, 0, len(normalized)+1)

	if strings.TrimSpace(scope) == "category" && categoryID > 0 {
		// 分类推送：只替换该分类，其余分类原样保留
		var incoming *model.NavSiteGroup
		for i := range normalized {
			if normalized[i].ID == categoryID {
				incoming = &normalized[i]
				break
			}
		}
		if incoming == nil {
			// 容错：插件侧分类 ID 异常（如历史脏数据）时，单组推送按目标分类处理
			if len(normalized) == 1 {
				incoming = &normalized[0]
				incoming.ID = categoryID
			} else {
				return 0, fmt.Errorf("推送数据与目标分类不匹配")
			}
		}
		s.mu.RLock()
		replaced := false
		for _, c := range s.cats {
			if c.ID == categoryID {
				next = append(next, navSiteCategory{ID: categoryID, Name: incoming.Name, UpdatedAt: now, Sites: incoming.Sites})
				replaced = true
				continue
			}
			next = append(next, c)
		}
		s.mu.RUnlock()
		if !replaced {
			next = append(next, navSiteCategory{ID: categoryID, Name: incoming.Name, UpdatedAt: now, Sites: incoming.Sites})
		}
	} else {
		// 全量推送：整体替换
		for _, g := range normalized {
			next = append(next, navSiteCategory{ID: g.ID, Name: g.Name, UpdatedAt: now, Sites: g.Sites})
		}
	}

	snap := navSiteSnapshot{
		Version:    navSiteSnapshotVersion,
		Plugin:     "nav",
		UpdatedAt:  now,
		Categories: next,
	}
	raw, err := json.MarshalIndent(snap, "", " ")
	if err != nil {
		return 0, fmt.Errorf("序列化快照失败: %w", err)
	}
	tmp := s.path + ".tmp"
	if err := os.MkdirAll(filepath.Dir(s.path), 0755); err != nil {
		return 0, fmt.Errorf("创建数据目录失败: %w", err)
	}
	if err := os.WriteFile(tmp, raw, 0600); err != nil {
		return 0, fmt.Errorf("写入快照失败: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return 0, fmt.Errorf("替换快照失败: %w", err)
	}

	s.mu.Lock()
	s.cats = next
	s.items = flattenNavSites(next)
	count := len(s.items)
	onChange := s.onChange
	s.mu.Unlock()

	if onChange != nil {
		onChange()
	}
	if s.logger != nil {
		s.logger.Infof("[NavSiteStore] Snapshot replaced: scope=%s category=%d groups=%d sites=%d", scope, categoryID, len(next), count)
	}
	return count, nil
}

// Count 当前快照站点数
func (s *NavSiteStore) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.items)
}

// Path 快照文件路径（诊断用）
func (s *NavSiteStore) Path() string { return s.path }

// Search 在快照内做本地关键词匹配（纯内存遍历，万级条目微秒级返回）。
// 多词查询要求全部命中（AND）；评分优先级：标题精确 > 标题前缀 > 标题包含 > URL > 描述。
func (s *NavSiteStore) Search(query string, limit int) []model.SearchItem {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	terms := strings.Fields(q)
	if len(terms) == 0 {
		return nil
	}

	s.mu.RLock()
	items := s.items
	s.mu.RUnlock()
	if len(items) == 0 {
		return nil
	}

	type scored struct {
		item  model.SearchItem
		score int
	}
	hits := make([]scored, 0, 16)
	for _, it := range items {
		title := strings.ToLower(it.Title)
		url := strings.ToLower(it.Payload)
		sub := strings.ToLower(it.Subtitle)

		totalScore := 0
		matched := true
		for _, term := range terms {
			sc := 0
			switch {
			case title == term:
				sc = 100
			case strings.HasPrefix(title, term):
				sc = 90
			case strings.Contains(title, term):
				sc = 80
			case strings.Contains(url, term):
				sc = 60
			case strings.Contains(sub, term):
				sc = 40
			default:
				matched = false
			}
			if !matched {
				break
			}
			totalScore += sc
		}
		if !matched {
			continue
		}
		it.Score = float64(totalScore) / float64(len(terms)*100)
		hits = append(hits, scored{item: it, score: totalScore})
	}

	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]model.SearchItem, len(hits))
	for i := range hits {
		out[i] = hits[i].item
	}
	return out
}

// normalizeNavGroups 规范化推送分组：去空、裁剪字段、去重、收敛类型/动作字段
func normalizeNavGroups(groups []model.NavSiteGroup) []model.NavSiteGroup {
	out := make([]model.NavSiteGroup, 0, len(groups))
	for _, g := range groups {
		items := normalizeNavSiteItems(g.Sites)
		if len(items) == 0 {
			continue
		}
		name := strings.TrimSpace(g.Name)
		if name == "" {
			name = "未分类"
		}
		out = append(out, model.NavSiteGroup{ID: g.ID, Name: name, Sites: items})
	}
	return out
}

// normalizeNavSiteItems 规范化单条站点：只保留展示字段，去掉任何可执行/路径语义
func normalizeNavSiteItems(items []model.SearchItem) []model.SearchItem {
	out := make([]model.SearchItem, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, it := range items {
		url := trimRunes(strings.TrimSpace(it.Payload), navSiteFieldMaxRunes)
		if url == "" {
			continue
		}
		key := strings.ToLower(url)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}

		title := trimRunes(strings.TrimSpace(it.Title), navSiteFieldMaxRunes)
		if title == "" {
			title = url
		}
		out = append(out, model.SearchItem{
			Type:     model.ItemTypeURL,
			Provider: "nav",
			Title:    title,
			Subtitle: trimRunes(strings.TrimSpace(it.Subtitle), navSiteFieldMaxRunes),
			Icon:     trimRunes(strings.TrimSpace(it.Icon), navSiteFieldMaxRunes),
			Action:   model.ItemActionOpenURL,
			Payload:  url,
			Score:    1,
		})
	}
	return out
}

// flattenNavSites 拍平为检索视图（跨分类按 URL 去重，先到先得）
func flattenNavSites(cats []navSiteCategory) []model.SearchItem {
	out := make([]model.SearchItem, 0, 64)
	seen := make(map[string]struct{}, 64)
	for _, c := range cats {
		for _, it := range c.Sites {
			key := strings.ToLower(strings.TrimSpace(it.Payload))
			if key == "" {
				continue
			}
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, it)
		}
	}
	return out
}

// trimRunes 按字符数截断，避免单条脏数据撑爆快照
func trimRunes(s string, max int) string {
	if max <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}
