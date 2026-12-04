// Package search —— plugin_items_fts：插件推送数据的独立 FTS5 全文索引
//
// 与 files_fts（本地文件索引）物理隔离、互不污染：
//   - 文件索引由主程序索引器全权管理（高频批量重建），不掺入插件数据
//   - 插件数据仅经 ParentRPC.SyncPluginSearchItems 白名单写入（带容量上限）
//   - 卸载/停用插件时按 source 整批清理，杜绝数据残留
//   - rowid = hashString(source+"\x1f"+payload)：payload（URL/笔记ID）天然唯一，
//     重复推送同一条目自动幂等覆盖，无需显式去重
package search

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

const (
	// maxPluginItemsPerSource 单插件推送总量上限（防插件异常刷库）
	maxPluginItemsPerSource = 20000
	// maxPluginItemBatch 单批同步条数上限
	maxPluginItemBatch = 100
	// maxPluginItemField 单字段最大字符数（runes），沿用插件侧 trimRunes 惯例
	maxPluginItemField = 2048
	// pluginRowidSep rowid 组成分隔符（单元分隔符，payload 中几乎不可能出现）
	pluginRowidSep = "\x1f"
)

// createPluginItemsTable 创建插件数据 FTS5 虚拟表（幂等）
func (idx *FTSIndex) createPluginItemsTable() error {
	createFTS := fmt.Sprintf(`
	CREATE VIRTUAL TABLE IF NOT EXISTS plugin_items_fts
	USING fts5(
		title,                -- 可索引：条目标题
		subtitle,             -- 可索引：副标题（URL / 摘要）
		source     UNINDEXED, -- 来源插件标识（nav/notes…，清理与容量统计依据）
		payload    UNINDEXED, -- 动作参数（URL/笔记ID），与 source 组成唯一键
		type       UNINDEXED, -- 结果类型 url/note
		icon       UNINDEXED, -- 图标
		action     UNINDEXED, -- 激活动作 open_url/open_note
		tokenize='%s'
	);
	`, currentTokenizer)
	if _, err := idx.writeDB.Exec(createFTS); err != nil {
		return fmt.Errorf("create plugin_items_fts: %w", err)
	}
	return nil
}

// SyncPluginItems 插件数据同步（幂等 upsert）
// pluginID 必须为插件工厂 ID（InternalID），与查询/清理侧的 source 严格一致。
// 同一批内重复 payload、跨批次重复推送均由 rowid 幂等覆盖；容量超限时拒绝整批。
func (idx *FTSIndex) SyncPluginItems(pluginID string, items []model.SearchItem) error {
	pluginID = strings.TrimSpace(pluginID)
	if pluginID == "" {
		return fmt.Errorf("sync plugin items: empty plugin id")
	}
	if len(items) == 0 {
		return nil
	}
	if len(items) > maxPluginItemBatch {
		return fmt.Errorf("sync plugin items: batch size %d exceeds limit %d", len(items), maxPluginItemBatch)
	}

	idx.mu.Lock()
	defer idx.mu.Unlock()

	tx, err := idx.writeDB.Begin()
	if err != nil {
		return fmt.Errorf("begin sync plugin items tx: %w", err)
	}
	defer tx.Rollback()

	// 容量上限：单插件推送总量封顶（写操作已由 mu + writeDB 单连接串行化，计数无并发窗口）
	var count int
	if err := tx.QueryRow(
		`SELECT COUNT(*) FROM plugin_items_fts WHERE source = ?`, pluginID,
	).Scan(&count); err != nil {
		return fmt.Errorf("count plugin items: %w", err)
	}
	if count >= maxPluginItemsPerSource {
		return fmt.Errorf("plugin %q items reach capacity limit %d", pluginID, maxPluginItemsPerSource)
	}

	for i, it := range items {
		payload := capRunes(strings.TrimSpace(it.Payload), maxPluginItemField)
		if payload == "" {
			// payload 是唯一键组成部分，缺失无法定位与删除，防御性跳过
			continue
		}
		if _, err := tx.Exec(
			`INSERT OR REPLACE INTO plugin_items_fts
			 (rowid, title, subtitle, source, payload, type, icon, action)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			hashString(pluginID+pluginRowidSep+payload),
			capRunes(it.Title, maxPluginItemField),
			capRunes(it.Subtitle, maxPluginItemField),
			pluginID,
			payload,
			string(it.Type),
			capRunes(it.Icon, maxPluginItemField),
			it.Action,
		); err != nil {
			return fmt.Errorf("upsert plugin item %d: %w", i, err)
		}
	}

	return tx.Commit()
}

// ClearPluginItems 按来源插件清理其全部推送数据（卸载/停用/关闭同步时调用，幂等）
func (idx *FTSIndex) ClearPluginItems(pluginID string) error {
	pluginID = strings.TrimSpace(pluginID)
	if pluginID == "" {
		return fmt.Errorf("clear plugin items: empty plugin id")
	}

	idx.mu.Lock()
	defer idx.mu.Unlock()

	if _, err := idx.writeDB.Exec(
		`DELETE FROM plugin_items_fts WHERE source = ?`, pluginID,
	); err != nil {
		return fmt.Errorf("clear plugin items %q: %w", pluginID, err)
	}
	return nil
}

// PluginItemsSnapshot 导出旧索引中的全部插件搜索条目（P3 一次性搬迁到 app.db 用）。
// 只读；不修改旧表，搬迁失败时旧索引仍可继续服务。
func (idx *FTSIndex) PluginItemsSnapshot() ([]model.SearchItem, error) {
	rows, err := idx.readDB.Query(
		`SELECT source, payload, type, title, subtitle, icon, action FROM plugin_items_fts`,
	)
	if err != nil {
		return nil, fmt.Errorf("snapshot plugin items: %w", err)
	}
	defer rows.Close()

	var items []model.SearchItem
	for rows.Next() {
		var source, payload, typ, title, subtitle, icon, action string
		if err := rows.Scan(&source, &payload, &typ, &title, &subtitle, &icon, &action); err != nil {
			return nil, fmt.Errorf("snapshot plugin items scan: %w", err)
		}
		items = append(items, model.SearchItem{
			Type:     model.SearchItemType(typ),
			Provider: source,
			Title:    title,
			Subtitle: subtitle,
			Icon:     icon,
			Action:   action,
			Payload:  payload,
			Score:    1,
		})
	}
	return items, rows.Err()
}

// SearchPluginItems 插件数据全文搜索（只读，走读连接池，不与文件索引争抢）
// 复用 files_fts 的分词/转义/CJK 处理；主查询空结果时回退整体前缀匹配。
// Score 按排名衰减（1.0 起，每名 -0.05，下限 0.1），供结果合并时同 Type 内排序参考；
// 标题未命中（仅副标题/描述碰词）的条目统一降权一半并重排，抑制描述长尾噪声挤占召回窗口。
func (idx *FTSIndex) SearchPluginItems(query string, limit int) ([]model.SearchItem, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 10
	}

	ftsQuery := buildFTSQuery(query)
	if ftsQuery == "" {
		ftsQuery = escapeFTS(query) + "*"
	}

	items, err := idx.searchPluginItemsWithQuery(ftsQuery, limit)
	if err != nil || len(items) > 0 {
		return demoteTitleMissItems(query, items), err
	}

	// 空结果回退：原始查询整体前缀匹配（与 SearchWithCoverage 的 CJK 回退策略一致）
	if fallback := escapeFTS(query) + "*"; fallback != ftsQuery {
		items, err = idx.searchPluginItemsWithQuery(fallback, limit)
		return demoteTitleMissItems(query, items), err
	}
	return items, nil
}

// demoteTitleMissItems 标题未命中二筛：标题既不含查询原串、也不含任一多字分词
// token 的条目判定为"仅副标题（描述/URL 回退）碰词"——FTS 的 bm25 列权重只按字段
// 分级，这里按"字段+内容"再收一道，把此类条目分数减半并按分数重排（稳定排序，
// 同分保持 bm25 原序）。网址搜索中描述含"安全下载/架构设计"等碰词的长尾噪声
// 因此稳定排在标题命中的条目之后。
func demoteTitleMissItems(query string, items []model.SearchItem) []model.SearchItem {
	if len(items) == 0 {
		return items
	}
	qLower := strings.ToLower(query)
	if qLower == "" {
		return items
	}
	// 多字分词 token（≥2 rune 且不等于原查询）：标题包含任一即视为标题命中，
	// 是 FTS 前缀匹配"token 以词开头"语义在内存侧的近似
	var multiTokens []string
	for _, tok := range TokenizeToSlice(qLower) {
		tokLower := strings.ToLower(tok)
		if tokLower != qLower && len([]rune(tokLower)) >= 2 {
			multiTokens = append(multiTokens, tokLower)
		}
	}
	titleHit := func(title string) bool {
		t := strings.ToLower(title)
		if strings.Contains(t, qLower) {
			return true
		}
		for _, tok := range multiTokens {
			if strings.Contains(t, tok) {
				return true
			}
		}
		return false
	}

	demoted := false
	for i := range items {
		if !titleHit(items[i].Title) {
			items[i].Score *= 0.5
			demoted = true
		}
	}
	if !demoted {
		return items
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Score > items[j].Score })
	return items
}

// searchPluginItemsWithQuery 执行单次插件数据 FTS5 查询并转换为统一搜索项。
// bm25 列权重 title=10、subtitle=1（UNINDEXED 列不参与匹配，权重 0 占位）：
// 标题命中显著优先于副标题命中，避免描述/URL 文本碰词的条目与标题命中混排。
func (idx *FTSIndex) searchPluginItemsWithQuery(ftsQuery string, limit int) ([]model.SearchItem, error) {
	return queryPluginItems(idx.readDB, ftsQuery, limit)
}

// pluginItemQuerier 允许同一套查询逻辑运行在 fts_index.db 与 app.db 两个连接上。
type pluginItemQuerier interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

// queryPluginItems 执行插件搜索 FTS 查询（供旧索引与 app.db 投影共用）。
func queryPluginItems(db pluginItemQuerier, ftsQuery string, limit int) ([]model.SearchItem, error) {
	rows, err := db.Query(
		`SELECT source, payload, type, title, subtitle, icon, action
		 FROM plugin_items_fts WHERE plugin_items_fts MATCH ?
		 ORDER BY bm25(plugin_items_fts, 10.0, 1.0) LIMIT ?`,
		ftsQuery, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("plugin_items_fts search: %w", err)
	}
	defer rows.Close()

	var items []model.SearchItem
	for rows.Next() {
		var source, payload, typ, title, subtitle, icon, action string
		if err := rows.Scan(&source, &payload, &typ, &title, &subtitle, &icon, &action); err != nil {
			return nil, fmt.Errorf("plugin_items_fts scan: %w", err)
		}
		score := 1.0 - float64(len(items))*0.05
		if score < 0.1 {
			score = 0.1
		}
		items = append(items, model.SearchItem{
			Type:     model.SearchItemType(typ),
			Provider: source,
			Title:    title,
			Subtitle: subtitle,
			Icon:     icon,
			Action:   action,
			Payload:  payload,
			Score:    score,
		})
	}
	return items, rows.Err()
}

// capRunes 按字符数截断字符串（防插件推送超长字段撑爆索引行）
func capRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}
