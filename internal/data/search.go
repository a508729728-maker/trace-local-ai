package data

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/search"
)

// ==================== app.db 内插件搜索投影（P3）====================
// plugin_items_fts 与业务表同库，由 data.push 在同一事务内维护：
//   - 写入成功（applied）才更新索引，跳过/冲突不改索引；
//   - 软删立即删除对应索引行，杜绝"已删条目仍可搜到"；
//   - 重装/升级时用 ImportLegacySearchItems 从旧 fts_index.db 一次性搬迁。
// 索引行只保留搜索所需的最小字段，正文不重复存储（按 local_id 回业务表取）。

// pluginItemFieldMax 单字段截断（runes），与旧 FTS 层保持一致。
const pluginItemFieldMax = 2048

// pluginItemsFTSSQL app.db 内的插件搜索虚拟表。
// local_id 仅用于删除定位（UNINDEXED），payload 是激活参数（笔记 id / 网址）。
const pluginItemsFTSSQL = `CREATE VIRTUAL TABLE IF NOT EXISTS plugin_items_fts
USING fts5(
	title,
	subtitle,
	source     UNINDEXED,
	local_id   UNINDEXED,
	payload    UNINDEXED,
	type       UNINDEXED,
	icon       UNINDEXED,
	action     UNINDEXED,
	tokenize='unicode61'
);`

// searchRowID 与旧实现一致的稳定 rowid（plugin + local_id），保证重复推送幂等覆盖。
func searchRowID(pluginID, localID string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(pluginID))
	_, _ = h.Write([]byte{0x1f})
	_, _ = h.Write([]byte(localID))
	return int64(h.Sum64())
}

// searchItemForRecord 把业务记录映射为搜索条目；返回 ok=false 表示该实体不参与搜索。
func searchItemForRecord(pluginID, entity string, rec *Record) (model.SearchItem, bool) {
	if rec == nil || strings.TrimSpace(rec.LocalID) == "" || rec.Op == OpDelete {
		return model.SearchItem{}, false
	}
	var meta struct {
		URL     string `json:"url"`
		Icon    string `json:"icon"`
		Favicon string `json:"favicon"`
	}
	if len(rec.Meta) > 0 {
		_ = json.Unmarshal(rec.Meta, &meta)
	}
	item := model.SearchItem{Provider: pluginID, Score: 1}
	switch entity {
	case EntityNote, EntityTodo:
		item.Type = model.ItemTypeNote
		item.Action = model.ItemActionOpenNote
		item.Payload = rec.LocalID
		item.Title = rec.Title
		// 笔记全文进索引（截断上限内），摘要仅在正文为空时兜底。
		item.Subtitle = rec.Content
		if strings.TrimSpace(item.Subtitle) == "" {
			item.Subtitle = rec.Body
		}
	case EntityLink:
		if strings.TrimSpace(meta.URL) == "" {
			return model.SearchItem{}, false // 无网址的链接无法激活，不入搜索
		}
		item.Type = model.ItemTypeURL
		item.Action = model.ItemActionOpenURL
		item.Payload = strings.TrimSpace(meta.URL)
		item.Title = rec.Title
		if item.Title == "" {
			item.Title = item.Payload
		}
		item.Subtitle = rec.Body
		item.Icon = meta.Favicon
		if item.Icon == "" {
			item.Icon = meta.Icon
		}
	default:
		return model.SearchItem{}, false
	}
	if strings.TrimSpace(item.Subtitle) == "" {
		item.Subtitle = item.Payload
	}
	return item, true
}

// upsertSearchRowTx 在业务写入事务内同步搜索索引（幂等）。
func upsertSearchRowTx(tx *sql.Tx, pluginID, entity string, rec *Record) error {
	item, ok := searchItemForRecord(pluginID, entity, rec)
	if !ok {
		return nil
	}
	// 迁移兜底：旧索引以 payload（网址）为标识，首次 data.push 时清掉同 URL 的旧行，
	// 避免升级后同一站点出现两条投影（搜索结果虽会去重，但删除时无法定位旧行）。
	if item.Payload != "" {
		if _, err := tx.Exec(
			`DELETE FROM plugin_items_fts WHERE source = ? AND payload = ? AND local_id <> ?`,
			pluginID, item.Payload, rec.LocalID,
		); err != nil {
			return fmt.Errorf("clean legacy plugin search row: %w", err)
		}
	}
	if _, err := tx.Exec(
		`INSERT OR REPLACE INTO plugin_items_fts
		 (rowid, title, subtitle, source, local_id, payload, type, icon, action)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		searchRowID(pluginID, rec.LocalID),
		capSearchRunes(item.Title, pluginItemFieldMax),
		capSearchRunes(item.Subtitle, pluginItemFieldMax),
		pluginID,
		rec.LocalID,
		capSearchRunes(item.Payload, pluginItemFieldMax),
		string(item.Type),
		capSearchRunes(item.Icon, pluginItemFieldMax),
		item.Action,
	); err != nil {
		return fmt.Errorf("upsert plugin search row: %w", err)
	}
	return nil
}

// deleteSearchRowTx 删除某条业务记录对应的搜索索引行（按 source + local_id 定位）。
func deleteSearchRowTx(tx *sql.Tx, pluginID, localID string) error {
	if _, err := tx.Exec(
		`DELETE FROM plugin_items_fts WHERE source = ? AND local_id = ?`, pluginID, localID,
	); err != nil {
		return fmt.Errorf("delete plugin search row: %w", err)
	}
	return nil
}

// SyncPluginSearchItems 接收插件主动推送的搜索条目（RPC 兼容路径，幂等 upsert）。
// 常规路径由 data.push 同事务维护；此入口仅用于"开关重新开启后全量补推"。
func (s *Service) SyncPluginSearchItems(pluginID string, items []model.SearchItem) (int, error) {
	pluginID = strings.TrimSpace(pluginID)
	if pluginID == "" {
		return 0, fmt.Errorf("sync plugin search items: empty plugin id")
	}
	s.repo.mu.Lock()
	defer s.repo.mu.Unlock()

	tx, err := s.repo.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	written := 0
	for _, it := range items {
		payload := strings.TrimSpace(it.Payload)
		if payload == "" {
			continue
		}
		if _, err := tx.Exec(
			`INSERT OR REPLACE INTO plugin_items_fts
			 (rowid, title, subtitle, source, local_id, payload, type, icon, action)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			searchRowID(pluginID, payload),
			capSearchRunes(it.Title, pluginItemFieldMax),
			capSearchRunes(it.Subtitle, pluginItemFieldMax),
			pluginID, payload, payload,
			string(it.Type), capSearchRunes(it.Icon, pluginItemFieldMax), it.Action,
		); err != nil {
			return written, fmt.Errorf("sync plugin search item: %w", err)
		}
		written++
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return written, nil
}

// ClearPluginSearchItems 清除某插件全部搜索投影（卸载/停用/收回授权时调用）。
func (s *Service) ClearPluginSearchItems(pluginID string) error {
	pluginID = strings.TrimSpace(pluginID)
	if pluginID == "" {
		return fmt.Errorf("clear plugin search items: empty plugin id")
	}
	if err := s.repo.clearSearchItems(pluginID); err != nil {
		return err
	}
	return nil
}

func (r *Repository) clearSearchItems(pluginID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, err := r.db.Exec(`DELETE FROM plugin_items_fts WHERE source = ?`, pluginID); err != nil {
		return fmt.Errorf("clear plugin search items: %w", err)
	}
	return nil
}

// SearchPluginItems 在 app.db 的 plugin_items_fts 上做全文检索（只读）。
// 复用 search 包的分词/转义/标题降权逻辑，保持与旧 fts_index.db 一致的召回口径。
func (s *Service) SearchPluginItems(query string, limit int) ([]model.SearchItem, error) {
	return search.SearchPluginItemsDB(s.repo.db, query, limit)
}

// ImportLegacySearchItems 把旧 fts_index.db 中的插件搜索条目一次性搬迁到 app.db。
// 仅在目标表为空时导入，避免覆盖新数据；失败只记日志（旧索引仍可继续服务）。
func (s *Service) ImportLegacySearchItems(items []model.SearchItem) (int, error) {
	if len(items) == 0 {
		return 0, nil
	}
	s.repo.mu.Lock()
	defer s.repo.mu.Unlock()

	var count int64
	if err := s.repo.db.QueryRow(`SELECT COUNT(*) FROM plugin_items_fts`).Scan(&count); err != nil {
		return 0, fmt.Errorf("count plugin search items: %w", err)
	}
	if count > 0 {
		return 0, nil
	}

	tx, err := s.repo.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	imported := 0
	for _, it := range items {
		source := strings.TrimSpace(it.Provider)
		payload := strings.TrimSpace(it.Payload)
		if source == "" || payload == "" {
			continue
		}
		// 旧索引没有 local_id：用 payload 兜底，保证后续删除/覆盖仍能定位。
		if _, err := tx.Exec(
			`INSERT OR REPLACE INTO plugin_items_fts
			 (rowid, title, subtitle, source, local_id, payload, type, icon, action)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			searchRowID(source, payload),
			capSearchRunes(it.Title, pluginItemFieldMax),
			capSearchRunes(it.Subtitle, pluginItemFieldMax),
			source, payload, payload,
			string(it.Type), capSearchRunes(it.Icon, pluginItemFieldMax), it.Action,
		); err != nil {
			return imported, fmt.Errorf("import legacy search item: %w", err)
		}
		imported++
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return imported, nil
}

func capSearchRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}
