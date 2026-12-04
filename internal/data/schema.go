package data

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// schemaVersion 权威库结构版本。
// 变更表结构时递增，并在 migrate 中追加对应升级分支（禁止直接改历史建表语句）。
const schemaVersion = 2

// openSchema 打开（或创建）app.db 并完成结构初始化。
//
// 连接约定与 search.FTSIndex 对齐：
//   - WAL：读写不互相阻塞，异常退出可恢复；
//   - SetMaxOpenConns(1)：SQLite 单写入者，串行化事务，杜绝 database is locked；
//   - busy_timeout：极端情况下等待锁而不是立即失败。
func openSchema(dbPath string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0755); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	dsn := dbPath + "?_journal_mode=WAL&_synchronous=NORMAL&_busy_timeout=5000"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open app.db: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping app.db: %w", err)
	}
	if err := createSchema(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("create app.db schema: %w", err)
	}
	if err := normalizeSyncedAt(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("normalize synced_at: %w", err)
	}
	return db, nil
}

// createSchema 建业务表、回执/冲突表、搜索投影与元数据表（幂等：全部 IF NOT EXISTS）。
//
// P3 起 plugin_items_fts 与业务表同库（app.db），由 data.push 同事务维护；
// 旧的 fts_index.db 同名表由 Kernel 启动时一次性搬迁后仅作历史备份。
func createSchema(db *sql.DB) error {
	stmts := []string{
		// ===== 业务表（通用列约定见规范 §3.2）=====
		`CREATE TABLE IF NOT EXISTS plugin_notes (
			gid        TEXT PRIMARY KEY,
			plugin_id  TEXT NOT NULL,
			local_id   TEXT NOT NULL,
			title      TEXT NOT NULL DEFAULT '',
			body       TEXT NOT NULL DEFAULT '',
			tags       TEXT NOT NULL DEFAULT '',
			meta       TEXT NOT NULL DEFAULT '{}',
			rev        INTEGER NOT NULL DEFAULT 1,
			deleted_at TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			synced_at  TEXT NOT NULL,
			UNIQUE(plugin_id, local_id)
		);`,
		`CREATE TABLE IF NOT EXISTS plugin_links (
			gid        TEXT PRIMARY KEY,
			plugin_id  TEXT NOT NULL,
			local_id   TEXT NOT NULL,
			title      TEXT NOT NULL DEFAULT '',
			body       TEXT NOT NULL DEFAULT '',
			tags       TEXT NOT NULL DEFAULT '',
			meta       TEXT NOT NULL DEFAULT '{}',
			rev        INTEGER NOT NULL DEFAULT 1,
			deleted_at TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			synced_at  TEXT NOT NULL,
			UNIQUE(plugin_id, local_id)
		);`,
		`CREATE TABLE IF NOT EXISTS plugin_todos (
			gid        TEXT PRIMARY KEY,
			plugin_id  TEXT NOT NULL,
			local_id   TEXT NOT NULL,
			title      TEXT NOT NULL DEFAULT '',
			body       TEXT NOT NULL DEFAULT '',
			tags       TEXT NOT NULL DEFAULT '',
			meta       TEXT NOT NULL DEFAULT '{}',
			rev        INTEGER NOT NULL DEFAULT 1,
			deleted_at TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			synced_at  TEXT NOT NULL,
			UNIQUE(plugin_id, local_id)
		);`,
		`CREATE TABLE IF NOT EXISTS plugin_history (
			gid        TEXT PRIMARY KEY,
			plugin_id  TEXT NOT NULL,
			local_id   TEXT NOT NULL,
			title      TEXT NOT NULL DEFAULT '',
			body       TEXT NOT NULL DEFAULT '',
			tags       TEXT NOT NULL DEFAULT '',
			meta       TEXT NOT NULL DEFAULT '{}',
			rev        INTEGER NOT NULL DEFAULT 1,
			deleted_at TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			synced_at  TEXT NOT NULL,
			UNIQUE(plugin_id, local_id)
		);`,
		`CREATE TABLE IF NOT EXISTS plugin_link_categories (
			gid        TEXT PRIMARY KEY,
			plugin_id  TEXT NOT NULL,
			local_id   TEXT NOT NULL,
			title      TEXT NOT NULL DEFAULT '',
			body       TEXT NOT NULL DEFAULT '',
			tags       TEXT NOT NULL DEFAULT '',
			meta       TEXT NOT NULL DEFAULT '{}',
			rev        INTEGER NOT NULL DEFAULT 1,
			deleted_at TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			synced_at  TEXT NOT NULL,
			UNIQUE(plugin_id, local_id)
		);`,

		`CREATE INDEX IF NOT EXISTS idx_notes_updated   ON plugin_notes(updated_at);`,
		`CREATE INDEX IF NOT EXISTS idx_links_plugin    ON plugin_links(plugin_id, updated_at);`,
		`CREATE INDEX IF NOT EXISTS idx_todos_updated   ON plugin_todos(updated_at);`,
		`CREATE INDEX IF NOT EXISTS idx_history_created ON plugin_history(created_at);`,

		// ===== 大正文（笔记全文等，单独成表避免小字段额度与整行读写放大）=====
		// 与业务表同事务维护：upsert 写正文，delete 删正文；pull 时 LEFT JOIN 回填。
		`CREATE TABLE IF NOT EXISTS plugin_bodies (
			gid        TEXT PRIMARY KEY,
			plugin_id  TEXT NOT NULL,
			local_id   TEXT NOT NULL,
			content    TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL
		);`,

		// ===== 插件搜索投影（P3：与业务数据同库，data.push 同事务维护）=====
		pluginItemsFTSSQL,

		// ===== 幂等回执 =====
		`CREATE TABLE IF NOT EXISTS plugin_sync_receipts (
			idempotency_key TEXT PRIMARY KEY,
			plugin_id       TEXT NOT NULL,
			entity          TEXT NOT NULL,
			applied         INTEGER NOT NULL,
			result          TEXT NOT NULL,
			created_at      TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_receipts_plugin ON plugin_sync_receipts(plugin_id, created_at);`,

		// ===== 冲突留痕（主库保留 + 可诊断，不做自动合并）=====
		`CREATE TABLE IF NOT EXISTS plugin_sync_conflicts (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			gid        TEXT NOT NULL,
			plugin_id  TEXT NOT NULL,
			entity     TEXT NOT NULL,
			local_rev  INTEGER NOT NULL,
			server_rev INTEGER NOT NULL,
			reason     TEXT NOT NULL,
			created_at TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_conflicts_plugin ON plugin_sync_conflicts(plugin_id);`,

		// ===== 结构版本 =====
		`CREATE TABLE IF NOT EXISTS data_meta (
			key   TEXT PRIMARY KEY,
			value TEXT NOT NULL
		);`,
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("exec schema: %w", err)
		}
	}

	// 首次初始化写入版本；已有库按本次结构版本回写（建表语句均 IF NOT EXISTS，天然兼容升级）。
	if _, err := tx.Exec(
		`INSERT OR IGNORE INTO data_meta (key, value) VALUES ('schema_version', ?)`,
		fmt.Sprintf("%d", schemaVersion),
	); err != nil {
		return fmt.Errorf("write schema version: %w", err)
	}
	if _, err := tx.Exec(
		`UPDATE data_meta SET value = ? WHERE key = 'schema_version' AND value <> ?`,
		fmt.Sprintf("%d", schemaVersion), fmt.Sprintf("%d", schemaVersion),
	); err != nil {
		return fmt.Errorf("bump schema version: %w", err)
	}

	return tx.Commit()
}

// syncedAtFormatKey data_meta 中记录 synced_at 格式迁移状态的键。
const syncedAtFormatKey = "synced_at_format"

// normalizeSyncedAt 把历史行的 synced_at 统一为固定 9 位纳秒 UTC 格式。
//
// data.pull 以 synced_at 作为游标键，依赖 TEXT 字典序与时间序一致；
// 旧数据使用 RFC3339Nano（小数位可变），与固定宽度格式混排会破坏游标顺序。
// 迁移只做一次（data_meta 打标），失败不阻断启动（下次重试）。
func normalizeSyncedAt(db *sql.DB) error {
	var version string
	err := db.QueryRow(`SELECT value FROM data_meta WHERE key = ?`, syncedAtFormatKey).Scan(&version)
	if err == nil && version == "v2" {
		return nil
	}
	if err != nil && err != sql.ErrNoRows {
		return err
	}

	tables := []string{
		"plugin_notes", "plugin_links", "plugin_todos", "plugin_history", "plugin_link_categories",
	}
	type rowFix struct{ gid, value string }
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, table := range tables {
		rows, err := tx.Query(`SELECT gid, synced_at FROM ` + table)
		if err != nil {
			return fmt.Errorf("scan %s.synced_at: %w", table, err)
		}
		var fixes []rowFix
		for rows.Next() {
			var gid, value string
			if err := rows.Scan(&gid, &value); err != nil {
				rows.Close()
				return fmt.Errorf("scan %s row: %w", table, err)
			}
			t, parseErr := time.Parse(time.RFC3339Nano, value)
			if parseErr != nil {
				continue // 无法解析的历史值保持原样，避免误改数据
			}
			normalized := t.UTC().Format(pullStampLayout)
			if normalized != value {
				fixes = append(fixes, rowFix{gid: gid, value: normalized})
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return fmt.Errorf("iterate %s: %w", table, err)
		}
		rows.Close()
		for _, fix := range fixes {
			if _, err := tx.Exec(`UPDATE `+table+` SET synced_at = ? WHERE gid = ?`, fix.value, fix.gid); err != nil {
				return fmt.Errorf("update %s.synced_at: %w", table, err)
			}
		}
	}

	if _, err := tx.Exec(
		`INSERT OR REPLACE INTO data_meta (key, value) VALUES (?, ?)`, syncedAtFormatKey, "v2"); err != nil {
		return fmt.Errorf("write synced_at format meta: %w", err)
	}
	return tx.Commit()
}
