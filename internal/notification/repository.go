package notification

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"

	_ "modernc.org/sqlite"
)

// ===== 通知持久化（独立 data/notifications.db，仅 SQL） =====
// 选型理由见设计文档 §7.1：通知是非权威、可重建数据，独立库可在主库损坏时继续工作。

const (
	// maxRows 单表条数上限
	maxRows = 500
	// readRetentionDays 已读保留天数
	readRetentionDays = 30
	// unreadRetentionDays 未读保留天数
	unreadRetentionDays = 90
	// progressRetentionHours 进度记录保留小时数
	progressRetentionHours = 24
)

// Repository 通知表数据访问层（SQLite 单写连接）。
type Repository struct {
	db *sql.DB
	mu sync.Mutex
}

// Open 打开（必要时创建）notifications.db 并初始化结构。
func Open(dbPath string) (*Repository, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0755); err != nil {
		return nil, fmt.Errorf("create notifications directory: %w", err)
	}
	dsn := dbPath + "?_journal_mode=WAL&_synchronous=NORMAL&_busy_timeout=5000"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open notifications.db: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping notifications.db: %w", err)
	}
	if err := createSchema(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("create notifications schema: %w", err)
	}
	return &Repository{db: db}, nil
}

// Close 关闭连接。
func (r *Repository) Close() error {
	if r == nil || r.db == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.db.Close()
}

// createSchema 建表 + 索引（幂等）。
func createSchema(db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS notifications (
			id            TEXT PRIMARY KEY,
			source        TEXT NOT NULL,
			category      TEXT NOT NULL DEFAULT 'info',
			priority      INTEGER NOT NULL DEFAULT 1,
			lifecycle     TEXT NOT NULL DEFAULT 'informational',
			event_key     TEXT NOT NULL DEFAULT '',
			group_key     TEXT NOT NULL DEFAULT '',
			title         TEXT NOT NULL,
			content       TEXT NOT NULL DEFAULT '',
			link          TEXT NOT NULL DEFAULT '',
			action_json   TEXT NOT NULL DEFAULT '{}',
			progress      INTEGER NOT NULL DEFAULT 0,
			occurrences   INTEGER NOT NULL DEFAULT 1,
			is_read       INTEGER NOT NULL DEFAULT 0,
			read_at       INTEGER NOT NULL DEFAULT 0,
			scheduled_at  INTEGER NOT NULL DEFAULT 0,
			created_at    INTEGER NOT NULL,
			updated_at    INTEGER NOT NULL,
			expires_at    INTEGER NOT NULL DEFAULT 0,
			status        TEXT NOT NULL DEFAULT 'sent'
		);`,
		`CREATE INDEX IF NOT EXISTS idx_notifications_source_time ON notifications(source, created_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_notifications_read_time ON notifications(is_read, created_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_notifications_event_time ON notifications(source, event_key, created_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_notifications_group ON notifications(group_key);`,
		`CREATE INDEX IF NOT EXISTS idx_notifications_schedule ON notifications(status, scheduled_at);`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

const notificationColumns = `id, source, category, priority, lifecycle, event_key, group_key,
	title, content, link, action_json, progress, occurrences, is_read, read_at,
	scheduled_at, created_at, updated_at, expires_at, status`

// Insert 写入一条通知。
func (r *Repository) Insert(n model.Notification) error {
	if r == nil {
		return fmt.Errorf("notification repository unavailable")
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	actionJSON, err := marshalAction(n.Action)
	if err != nil {
		return err
	}
	_, err = r.db.Exec(`INSERT OR REPLACE INTO notifications (`+notificationColumns+`)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		n.ID, n.Source, n.Category, n.Priority, n.Lifecycle, n.EventKey, n.GroupKey,
		n.Title, n.Content, n.Link, actionJSON, n.Progress, defaultInt(n.Occurrences, 1),
		boolToInt(n.Read), n.ReadAt, n.ScheduledAt, n.CreatedAt, n.UpdatedAt,
		n.ExpiresAt, defaultStatus(n.Status))
	if err != nil {
		return fmt.Errorf("insert notification: %w", err)
	}
	return nil
}

// Bump 合并窗口命中：累加次数、更新正文与时间（重新置为未读）。
func (r *Repository) Bump(id, content string, occurrences int, updatedAt int64) error {
	if r == nil || id == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	_, err := r.db.Exec(`UPDATE notifications
		SET content = CASE WHEN ? = '' THEN content ELSE ? END,
		    occurrences = occurrences + ?,
		    updated_at = ?,
		    is_read = 0,
		    read_at = 0
		WHERE id = ?`, content, content, defaultInt(occurrences, 1), updatedAt, id)
	if err != nil {
		return fmt.Errorf("bump notification: %w", err)
	}
	return nil
}

// FindActiveByGroup 查找同 group_key 的活跃进度记录。
func (r *Repository) FindActiveByGroup(groupKey string, updatedSince int64) (model.Notification, bool, error) {
	if r == nil || groupKey == "" {
		return model.Notification{}, false, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	row := r.db.QueryRow(`SELECT `+notificationColumns+` FROM notifications
		WHERE group_key = ? AND updated_at >= ? AND status != 'suppressed'
		ORDER BY updated_at DESC LIMIT 1`, groupKey, updatedSince)
	n, err := scanNotification(row)
	if err == sql.ErrNoRows {
		return model.Notification{}, false, nil
	}
	if err != nil {
		return model.Notification{}, false, err
	}
	return n, true, nil
}

// UpdateProgress 同一进度记录原地更新。
func (r *Repository) UpdateProgress(n model.Notification) error {
	if r == nil || n.ID == "" {
		return nil
	}
	actionJSON, err := marshalAction(n.Action)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	_, err = r.db.Exec(`UPDATE notifications
		SET title = ?, content = ?, progress = ?, action_json = ?,
		    occurrences = occurrences + 1, updated_at = ?, is_read = 0, read_at = 0
		WHERE id = ?`,
		n.Title, n.Content, n.Progress, actionJSON, n.UpdatedAt, n.ID)
	if err != nil {
		return fmt.Errorf("update notification progress: %w", err)
	}
	return nil
}

// List 返回通知快照（新 → 旧）。
func (r *Repository) List(limit int) ([]model.Notification, error) {
	if r == nil {
		return []model.Notification{}, nil
	}
	if limit <= 0 || limit > maxRows {
		limit = maxRows
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	rows, err := r.db.Query(`SELECT `+notificationColumns+` FROM notifications
		WHERE status != 'suppressed' ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("list notifications: %w", err)
	}
	defer rows.Close()

	out := make([]model.Notification, 0, 32)
	for rows.Next() {
		n, scanErr := scanNotification(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// MarkRead 标记单条已读。
func (r *Repository) MarkRead(id string, at int64) error {
	if r == nil || id == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	_, err := r.db.Exec(`UPDATE notifications SET is_read = 1, read_at = ? WHERE id = ?`, at, id)
	if err != nil {
		return fmt.Errorf("mark notification read: %w", err)
	}
	return nil
}

// MarkAllRead 全部标记已读。
func (r *Repository) MarkAllRead(at int64) error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	_, err := r.db.Exec(`UPDATE notifications SET is_read = 1, read_at = ? WHERE is_read = 0`, at)
	if err != nil {
		return fmt.Errorf("mark all notifications read: %w", err)
	}
	return nil
}

// Remove 删除单条（用户忽略）。
func (r *Repository) Remove(id string) error {
	if r == nil || id == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, err := r.db.Exec(`DELETE FROM notifications WHERE id = ?`, id); err != nil {
		return fmt.Errorf("remove notification: %w", err)
	}
	return nil
}

// CountBySourceSince 统计某来源在指定时间之后的通知数（每日上限）。
func (r *Repository) CountBySourceSince(source string, since int64) (int, error) {
	if r == nil {
		return 0, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var count int
	err := r.db.QueryRow(`SELECT COUNT(*) FROM notifications WHERE source = ? AND created_at >= ?`,
		source, since).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count notifications: %w", err)
	}
	return count, nil
}

// Count 返回通知总数。
func (r *Repository) Count() (int, error) {
	if r == nil {
		return 0, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var count int
	if err := r.db.QueryRow(`SELECT COUNT(*) FROM notifications`).Scan(&count); err != nil {
		return 0, fmt.Errorf("count notifications: %w", err)
	}
	return count, nil
}

// Prune 按保留策略清理并返回清理条数。
//   - 已读 30 天、未读 90 天、progress 1 天
//   - 单表上限 500（按「已读优先、时间最旧」淘汰）
//   - scheduled 记录不参与老化
func (r *Repository) Prune(nowMs int64) (int, error) {
	if r == nil {
		return 0, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	now := time.UnixMilli(nowMs)
	cutRead := now.AddDate(0, 0, -readRetentionDays).UnixMilli()
	cutUnread := now.AddDate(0, 0, -unreadRetentionDays).UnixMilli()
	cutProgress := now.Add(-progressRetentionHours * time.Hour).UnixMilli()

	tx, err := r.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("begin prune: %w", err)
	}
	defer tx.Rollback()

	total := 0
	steps := []struct {
		sql  string
		args []interface{}
	}{
		{`DELETE FROM notifications WHERE status != 'scheduled' AND is_read = 1 AND created_at < ?`, []interface{}{cutRead}},
		{`DELETE FROM notifications WHERE status != 'scheduled' AND is_read = 0 AND category != 'progress' AND created_at < ?`, []interface{}{cutUnread}},
		{`DELETE FROM notifications WHERE category = 'progress' AND updated_at < ?`, []interface{}{cutProgress}},
	}
	for _, step := range steps {
		res, execErr := tx.Exec(step.sql, step.args...)
		if execErr != nil {
			return total, fmt.Errorf("prune notifications: %w", execErr)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			total += int(n)
		}
	}

	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM notifications`).Scan(&count); err != nil {
		return total, fmt.Errorf("count before trim: %w", err)
	}
	if count > maxRows {
		excess := count - maxRows
		res, execErr := tx.Exec(`DELETE FROM notifications WHERE id IN (
			SELECT id FROM notifications ORDER BY is_read DESC, created_at ASC LIMIT ?)`, excess)
		if execErr != nil {
			return total, fmt.Errorf("trim notifications: %w", execErr)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			total += int(n)
		}
	}

	if err := tx.Commit(); err != nil {
		return total, fmt.Errorf("commit prune: %w", err)
	}
	return total, nil
}

// MigrateJSON 将旧版 notifications.json 导入空表，成功后把文件改名 .migrated。
// 表非空或文件不存在时直接返回 (0, nil)。
func MigrateJSON(repo *Repository, jsonPath string) (int, error) {
	if repo == nil {
		return 0, nil
	}
	if count, err := repo.Count(); err != nil {
		return 0, err
	} else if count > 0 {
		return 0, nil
	}
	raw, err := os.ReadFile(jsonPath)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("read legacy notifications: %w", err)
	}
	var legacy []legacyNotification
	if err := json.Unmarshal(raw, &legacy); err != nil {
		return 0, fmt.Errorf("parse legacy notifications: %w", err)
	}

	imported := 0
	for _, item := range legacy {
		n := item.toNotification()
		if err := repo.Insert(n); err != nil {
			return imported, err
		}
		imported++
	}
	// 迁移成功后再改名，失败时保留 JSON 供下次重试
	if err := os.Rename(jsonPath, jsonPath+".migrated"); err != nil {
		return imported, fmt.Errorf("rename legacy notifications: %w", err)
	}
	return imported, nil
}

// legacyNotification 旧版 JSON 队列结构（兼容迁移）。
type legacyNotification struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Content   string `json:"content"`
	Link      string `json:"link"`
	Level     string `json:"level"`
	CreatedAt int64  `json:"created_at"`
	Read      bool   `json:"read"`
}

func (l legacyNotification) toNotification() model.Notification {
	source := SourceOfficial
	if strings.TrimSpace(l.Kind) == SourceSystem {
		source = SourceSystem
	}
	category := CategoryInfo
	switch l.Level {
	case "error":
		category = CategoryAlert
	case "warning":
		category = CategoryWarning
	}
	priority := PrioritySilent
	switch category {
	case CategoryAlert:
		priority = PriorityStrong
	case CategoryWarning:
		priority = PriorityWeak
	}
	createdAt := l.CreatedAt
	if createdAt <= 0 {
		createdAt = time.Now().UnixMilli()
	}
	id := strings.TrimSpace(l.ID)
	if id == "" {
		id = newID()
	}
	return model.Notification{
		ID:          id,
		Kind:        l.Kind,
		Source:      source,
		Category:    category,
		Priority:    int(priority),
		Lifecycle:   LifecycleInformational,
		Title:       l.Title,
		Content:     l.Content,
		Link:        l.Link,
		Level:       l.Level,
		Occurrences: 1,
		CreatedAt:   createdAt,
		UpdatedAt:   createdAt,
		Read:        l.Read,
		Status:      StatusSent,
	}
}

// ===== 行扫描与工具函数 =====

type rowScanner interface {
	Scan(dest ...interface{}) error
}

func scanNotification(row rowScanner) (model.Notification, error) {
	var (
		n          model.Notification
		actionJSON string
		isRead     int
	)
	err := row.Scan(
		&n.ID, &n.Source, &n.Category, &n.Priority, &n.Lifecycle, &n.EventKey, &n.GroupKey,
		&n.Title, &n.Content, &n.Link, &actionJSON, &n.Progress, &n.Occurrences,
		&isRead, &n.ReadAt, &n.ScheduledAt, &n.CreatedAt, &n.UpdatedAt, &n.ExpiresAt, &n.Status,
	)
	if err != nil {
		return model.Notification{}, err
	}
	n.Read = isRead != 0
	n.Level = levelForCategory(n.Category)
	if actionJSON != "" && actionJSON != "{}" && actionJSON != "null" {
		var action model.NotificationAction
		if json.Unmarshal([]byte(actionJSON), &action) == nil {
			n.Action = &action
		}
	}
	return n, nil
}

func marshalAction(action *model.NotificationAction) (string, error) {
	if action == nil {
		return "{}", nil
	}
	raw, err := json.Marshal(action)
	if err != nil {
		return "", fmt.Errorf("marshal notification action: %w", err)
	}
	return string(raw), nil
}

func defaultInt(v, fallback int) int {
	if v <= 0 {
		return fallback
	}
	return v
}

func defaultStatus(status string) string {
	if status == "" {
		return StatusSent
	}
	return status
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
