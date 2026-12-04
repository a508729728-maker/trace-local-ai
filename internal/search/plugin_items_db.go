package search

import (
	"database/sql"
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// SearchPluginItemsDB 在指定库（P3 起为 app.db）的 plugin_items_fts 上检索。
// 与 FTSIndex.SearchPluginItems 共用分词、转义与标题降权逻辑，保证迁移前后召回一致。
func SearchPluginItemsDB(db *sql.DB, query string, limit int) ([]model.SearchItem, error) {
	query = strings.TrimSpace(query)
	if db == nil || query == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 10
	}

	ftsQuery := buildFTSQuery(query)
	if ftsQuery == "" {
		ftsQuery = escapeFTS(query) + "*"
	}
	items, err := queryPluginItems(db, ftsQuery, limit)
	if err != nil || len(items) > 0 {
		return demoteTitleMissItems(query, items), err
	}
	if fallback := escapeFTS(query) + "*"; fallback != ftsQuery {
		items, err = queryPluginItems(db, fallback, limit)
		return demoteTitleMissItems(query, items), err
	}
	return items, nil
}
