package pickup

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// ==================== 旧版 nav.db 只读导入（过渡代码） ====================
// 背景：P1 起 nav 运行时存储改为 cache.json + outbox.jsonl，不再打开 SQLite。
// 为避免老用户升级后书签"消失"，首次启动且 cache.json 不存在时，把旧 nav.db
// 一次性读入本地快照并生成待推送队列；随后把旧库改名为 nav.db.migrated。
//
// 约束：本文件只读旧库、不写旧库；P4 迁移向导落地后应整体删除。

const legacyNavDBFileName = "nav.db"

// importLegacyNavDBLocked 导入旧库；返回 false 表示没有旧库或读取失败（不阻断启动）。
func (s *NavStore) importLegacyNavDBLocked() (bool, error) {
	path := filepath.Join(s.dir, legacyNavDBFileName)
	if _, err := os.Stat(path); err != nil {
		return false, nil
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return false, nil
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA query_only = ON`); err != nil {
		db.Close()
		return false, nil
	}

	cats, err := readLegacyNavCategories(db)
	if err != nil {
		db.Close()
		return false, nil
	}
	sites, err := readLegacyNavSites(db)
	if err != nil {
		db.Close()
		return false, nil
	}
	// Windows 下必须先关闭句柄再改名
	db.Close()

	// 分类：保持原 id，确保站点 category_id 可直接对应
	catName := make(map[int64]string, len(cats))
	for _, c := range cats {
		s.data.Categories = append(s.data.Categories, c)
		catName[c.ID] = c.Name
		if c.ID > s.data.CategorySeq {
			s.data.CategorySeq = c.ID
		}
	}
	uncategorizedID := int64(0)
	for _, site := range sites {
		if _, ok := catName[site.CategoryID]; !ok {
			if uncategorizedID == 0 {
				id, err := s.ensureCategoryLocked(uncategorizedFolderName)
				if err != nil {
					return false, err
				}
				uncategorizedID = id
				catName[id] = uncategorizedFolderName
			}
			site.CategoryID = uncategorizedID
		}
		s.data.Sites = append(s.data.Sites, site)
		if site.ID > s.data.SiteSeq {
			s.data.SiteSeq = site.ID
		}
	}

	for _, c := range s.data.Categories {
		s.touchCategoryLocked(c)
	}
	for _, site := range s.data.Sites {
		s.touchSiteLocked(site, catName[site.CategoryID])
	}

	// 标记已迁移：改名失败也不影响（下次因 cache.json 已存在而跳过导入）
	_ = os.Rename(path, path+".migrated")
	_ = os.Remove(path + "-wal")
	_ = os.Remove(path + "-shm")
	return true, nil
}

func (s *NavStore) ensureCategoryLocked(name string) (int64, error) {
	if c := s.findCategoryByNameLocked(name); c != nil {
		return c.ID, nil
	}
	c := &NavCategory{ID: s.nextCategoryIDLocked(), Name: name, Sort: s.nextCategorySortLocked()}
	s.data.Categories = append(s.data.Categories, c)
	s.touchCategoryLocked(c)
	return c.ID, nil
}

func legacyTableColumns(db *sql.DB, table string) map[string]bool {
	out := map[string]bool{}
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil {
			out[n] = true
		}
	}
	return out
}

func readLegacyNavCategories(db *sql.DB) ([]*NavCategory, error) {
	rows, err := db.Query(`SELECT id, name, icon, sort FROM categories ORDER BY sort, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*NavCategory
	for rows.Next() {
		c := &NavCategory{}
		if err := rows.Scan(&c.ID, &c.Name, &c.Icon, &c.Sort); err != nil {
			continue
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func readLegacyNavSites(db *sql.DB) ([]*NavSite, error) {
	// v0.3.2 之前的旧库没有校验三列，按实际列名给默认值，避免导入失败
	cols := legacyTableColumns(db, "sites")
	colExpr := func(name, fallback string) string {
		if cols[name] {
			return name
		}
		return fallback
	}
	query := fmt.Sprintf(`SELECT id, category_id, title, url, desc, favicon, sort, created_at,
		%s, %s, %s FROM sites ORDER BY sort, id`,
		colExpr("status", "0"),
		colExpr("checked_at", "''"),
		colExpr("last_error", "''"),
	)
	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*NavSite
	for rows.Next() {
		it := &NavSite{}
		if err := rows.Scan(&it.ID, &it.CategoryID, &it.Title, &it.URL, &it.Desc, &it.Favicon,
			&it.Sort, &it.CreatedAt, &it.Status, &it.CheckedAt, &it.LastError); err != nil {
			continue
		}
		out = append(out, it)
	}
	return out, rows.Err()
}
