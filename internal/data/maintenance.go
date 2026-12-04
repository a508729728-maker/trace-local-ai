package data

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ==================== P4 精简版：存储体检 / 快照 / 回滚 ====================
// P2/P3 已把 notes/nav 的历史数据自动登记进 app.db，逐表导入向导不再必要。
// 本文件保留 P4 的可靠性价值：
//   1. 体检：遗留库行数 vs 主库行数、业务表 vs 搜索投影偏差；
//   2. 对账修复：搜索投影按业务表重建；
//   3. 快照：VACUUM INTO 生成一致性副本；
//   4. 回滚：标记待恢复，下次启动早期整体替换 app.db（规避 Windows 文件锁）。

const (
	snapshotDirName    = "backups"
	snapshotPrefix     = "app-pre-migrate-"
	restorePendingName = "app-restore-pending.json"
	maxSnapshots       = 5
)

// AuditReport 存储体检报告（只读，不修改任何数据）。
type AuditReport struct {
	GeneratedAt string         `json:"generated_at"`
	DBPath      string         `json:"db_path"`
	DBBytes     int64          `json:"db_bytes"`
	IndexHealth []IndexHealth  `json:"index_health"`
	Sources     []LegacySource `json:"sources"`
	Warnings    []string       `json:"warnings"`
}

// IndexHealth 单个插件的业务行与搜索投影对账。
type IndexHealth struct {
	PluginID string `json:"plugin_id"`
	Expected int    `json:"expected"`
	Indexed  int    `json:"indexed"`
	Missing  int    `json:"missing"`
	Extra    int    `json:"extra"`
}

// LegacySource 遗留数据源（插件本地库）与主库的覆盖情况。
type LegacySource struct {
	PluginID   string `json:"plugin_id"`
	Label      string `json:"label"`
	Path       string `json:"path"`
	State      string `json:"state"` // ok / missing / migrated / locked / corrupt
	LegacyRows int64  `json:"legacy_rows"`
	MainRows   int64  `json:"main_rows"`
	Missing    int64  `json:"missing"`
	Note       string `json:"note"`
}

// SnapshotInfo app.db 快照文件信息。
type SnapshotInfo struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	CreatedAt string `json:"created_at"`
}

// PendingRestore 已排队的回滚任务（下次启动生效）。
type PendingRestore struct {
	Snapshot    string `json:"snapshot"`
	ScheduledAt string `json:"scheduled_at"`
}

// Maintenance 插件数据权威库的维护入口（体检 / 快照 / 回滚 / 投影重建）。
type Maintenance struct {
	svc        *Service
	dbPath     string
	appDataDir string
	pluginsDir string
	logger     *utils.Logger
}

// NewMaintenance 构造维护入口；appDataRoot 为程序数据根目录（与 kernel 一致）。
func NewMaintenance(svc *Service, dbPath, appDataRoot string, logger *utils.Logger) *Maintenance {
	return &Maintenance{
		svc:        svc,
		dbPath:     dbPath,
		appDataDir: filepath.Dir(dbPath),
		pluginsDir: filepath.Join(appDataRoot, "plugins"),
		logger:     logger,
	}
}

func (m *Maintenance) snapshotDir() string {
	return filepath.Join(m.appDataDir, snapshotDirName)
}

// Audit 生成存储体检报告：只读查询，不持有写锁。
func (m *Maintenance) Audit() (AuditReport, error) {
	report := AuditReport{GeneratedAt: time.Now().Format(time.RFC3339), DBPath: m.dbPath}
	if m == nil || m.svc == nil {
		return report, fmt.Errorf("插件数据服务未初始化")
	}
	if info, err := os.Stat(m.dbPath); err == nil {
		report.DBBytes = info.Size()
	}

	health, err := m.indexHealth()
	if err != nil {
		return report, err
	}
	report.IndexHealth = health
	for _, h := range health {
		if h.Missing > 0 || h.Extra > 0 {
			report.Warnings = append(report.Warnings,
				fmt.Sprintf("插件 %s 搜索投影偏差：缺失 %d 条、多余 %d 条，可执行重建", h.PluginID, h.Missing, h.Extra))
		}
	}

	sources, err := m.legacySources()
	if err != nil {
		return report, err
	}
	report.Sources = sources
	for _, s := range sources {
		if s.Missing > 0 {
			report.Warnings = append(report.Warnings,
				fmt.Sprintf("插件 %s 仍有 %d 条本地数据未进入主库", s.PluginID, s.Missing))
		}
	}
	return report, nil
}

// indexHealth 按插件对账「业务表应入索引的行」与「FTS 实际行」。
func (m *Maintenance) indexHealth() ([]IndexHealth, error) {
	expected, err := m.expectedIndexKeys()
	if err != nil {
		return nil, err
	}
	indexed := map[string]map[string]bool{}
	rows, err := m.svc.repo.db.Query(`SELECT source, local_id, payload FROM plugin_items_fts`)
	if err != nil {
		return nil, fmt.Errorf("scan plugin_items_fts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var source, localID, payload string
		if err := rows.Scan(&source, &localID, &payload); err != nil {
			return nil, fmt.Errorf("scan plugin_items_fts row: %w", err)
		}
		if indexed[source] == nil {
			indexed[source] = map[string]bool{}
		}
		indexed[source][localID] = true
		if payload != "" {
			indexed[source][payload] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	pluginSet := map[string]bool{}
	for pluginID := range expected {
		pluginSet[pluginID] = true
	}
	for pluginID := range indexed {
		pluginSet[pluginID] = true
	}
	out := make([]IndexHealth, 0, len(pluginSet))
	for pluginID := range pluginSet {
		h := IndexHealth{PluginID: pluginID, Expected: len(expected[pluginID]), Indexed: len(indexed[pluginID])}
		for key := range expected[pluginID] {
			if !indexed[pluginID][key] {
				h.Missing++
			}
		}
		for key := range indexed[pluginID] {
			if !expected[pluginID][key] {
				h.Extra++
			}
		}
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PluginID < out[j].PluginID })
	return out, nil
}

// indexableRow 业务表中会进入搜索投影的行。
type indexableRow struct {
	pluginID string
	entity   string
	rec      Record
}

// loadIndexableRows 读取全部未删除业务行（含正文），供对账与重建共用。
func (m *Maintenance) loadIndexableRows() ([]indexableRow, error) {
	specs := []struct{ table, entity string }{
		{"plugin_notes", EntityNote},
		{"plugin_todos", EntityTodo},
		{"plugin_links", EntityLink},
	}
	var out []indexableRow
	for _, spec := range specs {
		query := `SELECT t.plugin_id, t.local_id, t.title, t.body, t.tags, t.meta, COALESCE(b.content, '')
			FROM ` + spec.table + ` t LEFT JOIN plugin_bodies b ON b.gid = t.gid
			WHERE t.deleted_at = ''`
		rows, err := m.svc.repo.db.Query(query)
		if err != nil {
			return nil, fmt.Errorf("scan %s: %w", spec.table, err)
		}
		for rows.Next() {
			var pluginID, localID, title, body, tags, meta, content string
			if err := rows.Scan(&pluginID, &localID, &title, &body, &tags, &meta, &content); err != nil {
				rows.Close()
				return nil, fmt.Errorf("scan %s row: %w", spec.table, err)
			}
			out = append(out, indexableRow{
				pluginID: pluginID,
				entity:   spec.entity,
				rec: Record{
					Op:      OpUpsert,
					LocalID: localID,
					Title:   title,
					Body:    body,
					Tags:    tags,
					Meta:    json.RawMessage(meta),
					Content: content,
				},
			})
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, fmt.Errorf("iterate %s: %w", spec.table, err)
		}
		rows.Close()
	}
	return out, nil
}

// expectedIndexKeys 计算每个插件「应当出现在搜索投影中的键」。
func (m *Maintenance) expectedIndexKeys() (map[string]map[string]bool, error) {
	rows, err := m.loadIndexableRows()
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]bool{}
	for _, row := range rows {
		item, ok := searchItemForRecord(row.pluginID, row.entity, &row.rec)
		if !ok {
			continue
		}
		if out[row.pluginID] == nil {
			out[row.pluginID] = map[string]bool{}
		}
		out[row.pluginID][row.rec.LocalID] = true
		if item.Payload != "" {
			out[row.pluginID][item.Payload] = true
		}
	}
	return out, nil
}

// RebuildSearchProjection 按业务表全量重建 plugin_items_fts，返回写入条数。
func (s *Service) RebuildSearchProjection() (int, error) {
	m := &Maintenance{svc: s}
	rows, err := m.loadIndexableRows()
	if err != nil {
		return 0, err
	}
	s.repo.mu.Lock()
	defer s.repo.mu.Unlock()

	tx, err := s.repo.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM plugin_items_fts`); err != nil {
		return 0, fmt.Errorf("clear plugin search items: %w", err)
	}
	written := 0
	for _, row := range rows {
		rec := row.rec
		if err := upsertSearchRowTx(tx, row.pluginID, row.entity, &rec); err != nil {
			return written, err
		}
		if _, ok := searchItemForRecord(row.pluginID, row.entity, &rec); ok {
			written++
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return written, nil
}

// RebuildSearchProjection 维护入口的投影重建委托（供上层服务调用）。
func (m *Maintenance) RebuildSearchProjection() (int, error) {
	if m == nil || m.svc == nil {
		return 0, fmt.Errorf("插件数据服务未初始化")
	}
	return m.svc.RebuildSearchProjection()
}

// CreateSnapshot 用 VACUUM INTO 生成 app.db 一致性快照，并滚动保留最近 maxSnapshots 份。
func (m *Maintenance) CreateSnapshot() (SnapshotInfo, error) {
	if m == nil || m.svc == nil {
		return SnapshotInfo{}, fmt.Errorf("插件数据服务未初始化")
	}
	dir := m.snapshotDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return SnapshotInfo{}, fmt.Errorf("create snapshot dir: %w", err)
	}
	name := snapshotPrefix + time.Now().Format("20060102-150405") + ".db"
	path := filepath.Join(dir, name)

	m.svc.repo.mu.Lock()
	_, err := m.svc.repo.db.Exec(`VACUUM INTO '` + strings.ReplaceAll(path, "'", "''") + `'`)
	m.svc.repo.mu.Unlock()
	if err != nil {
		return SnapshotInfo{}, fmt.Errorf("vacuum into snapshot: %w", err)
	}
	m.pruneSnapshots()
	return snapshotInfo(path)
}

// ListSnapshots 列出历史快照（新→旧）。
func (m *Maintenance) ListSnapshots() ([]SnapshotInfo, error) {
	entries, err := os.ReadDir(m.snapshotDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []SnapshotInfo
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), snapshotPrefix) || !strings.HasSuffix(entry.Name(), ".db") {
			continue
		}
		info, err := snapshotInfo(filepath.Join(m.snapshotDir(), entry.Name()))
		if err != nil {
			continue
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out, nil
}

func (m *Maintenance) pruneSnapshots() {
	snaps, err := m.ListSnapshots()
	if err != nil {
		return
	}
	for i := maxSnapshots; i < len(snaps); i++ {
		_ = os.Remove(snaps[i].Path)
	}
}

func snapshotInfo(path string) (SnapshotInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return SnapshotInfo{}, err
	}
	return SnapshotInfo{
		Name:      filepath.Base(path),
		Path:      path,
		Size:      info.Size(),
		CreatedAt: info.ModTime().Format(time.RFC3339),
	}, nil
}

// ScheduleRestore 标记在下次启动时用指定快照替换 app.db。
func (m *Maintenance) ScheduleRestore(name string) error {
	name = strings.TrimSpace(name)
	if name == "" || name != filepath.Base(name) || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("非法快照名: %s", name)
	}
	path := filepath.Join(m.snapshotDir(), name)
	if err := validateSnapshot(path); err != nil {
		return err
	}
	pending := PendingRestore{Snapshot: path, ScheduledAt: time.Now().Format(time.RFC3339)}
	data, err := json.Marshal(pending)
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(m.appDataDir, restorePendingName), data)
}

// PendingRestore 读取当前排队中的回滚任务。
func (m *Maintenance) PendingRestore() (*PendingRestore, error) {
	data, err := os.ReadFile(filepath.Join(m.appDataDir, restorePendingName))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var pending PendingRestore
	if err := json.Unmarshal(data, &pending); err != nil {
		return nil, fmt.Errorf("解析回滚标记失败: %w", err)
	}
	return &pending, nil
}

// CancelPendingRestore 取消已排队的回滚。
func (m *Maintenance) CancelPendingRestore() error {
	err := os.Remove(filepath.Join(m.appDataDir, restorePendingName))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// validateSnapshot 确认快照是结构完整的 app.db（含业务表与结构版本）。
func validateSnapshot(path string) error {
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("快照不存在: %w", err)
	}
	db, err := sql.Open("sqlite", readOnlyDSN(path))
	if err != nil {
		return fmt.Errorf("打开快照失败: %w", err)
	}
	defer db.Close()
	var notes int64
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='plugin_notes'`).Scan(&notes); err != nil {
		return fmt.Errorf("校验快照失败: %w", err)
	}
	if notes == 0 {
		return fmt.Errorf("快照不是有效的插件数据主库（缺少业务表）")
	}
	var version string
	if err := db.QueryRow(`SELECT value FROM data_meta WHERE key='schema_version'`).Scan(&version); err != nil {
		return fmt.Errorf("快照缺少结构版本: %w", err)
	}
	return nil
}

// ApplyPendingRestore 在启动早期（app.db 尚未打开）应用排队的回滚：
// 当前库改名留底 → 快照拷贝为 app.db → 清理标记。失败时保持原库可用。
func ApplyPendingRestore(dataDir string, logger *utils.Logger) (bool, error) {
	marker := filepath.Join(dataDir, restorePendingName)
	raw, err := os.ReadFile(marker)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	var pending PendingRestore
	if err := json.Unmarshal(raw, &pending); err != nil {
		_ = os.Remove(marker)
		return false, fmt.Errorf("解析回滚标记失败（已丢弃）: %w", err)
	}
	if err := validateSnapshot(pending.Snapshot); err != nil {
		_ = os.Remove(marker)
		return false, err
	}

	dbPath := filepath.Join(dataDir, "app.db")
	retired := dbPath + ".retired-" + time.Now().Format("20060102-150405")
	if _, statErr := os.Stat(dbPath); statErr == nil {
		if err := os.Rename(dbPath, retired); err != nil {
			return false, fmt.Errorf("暂存当前主库失败: %w", err)
		}
	}
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")

	if err := copyFile(pending.Snapshot, dbPath); err != nil {
		// 拷回失败：尽量把原库放回去，保证启动继续可用
		_ = os.Remove(dbPath)
		if _, statErr := os.Stat(retired); statErr == nil {
			_ = os.Rename(retired, dbPath)
		}
		return false, fmt.Errorf("回滚拷贝失败（已恢复原库）: %w", err)
	}
	_ = os.Remove(marker)
	if logger != nil {
		logger.Warnf("[PluginData] 已按快照回滚 app.db: %s（原库留底 %s）", filepath.Base(pending.Snapshot), filepath.Base(retired))
	}
	return true, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// legacySources 扫描插件目录下的遗留本地库，与主库行数比对。
func (m *Maintenance) legacySources() ([]LegacySource, error) {
	entries, err := os.ReadDir(m.pluginsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []LegacySource
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pluginID := entry.Name()
		dir := filepath.Join(m.pluginsDir, pluginID)

		switch pluginID {
		case "notes":
			out = append(out, m.auditLegacyDB(pluginID, "笔记", filepath.Join(dir, "notes.db"), "notes", []string{"plugin_notes"}))
		case "nav":
			out = append(out, m.auditLegacyDB(pluginID, "网址导航", filepath.Join(dir, "nav.db"), "sites", []string{"plugin_links", "plugin_link_categories"}))
		}

		historyPath := filepath.Join(dir, "runtime_cache", "history.db")
		if _, err := os.Stat(historyPath); err == nil {
			out = append(out, m.auditLegacyDB(pluginID, "剪切历史", historyPath, "history", []string{"plugin_history"}))
		}
	}
	return out, nil
}

// auditLegacyDB 统计单个遗留库与主库对应表的行数。
func (m *Maintenance) auditLegacyDB(pluginID, label, path, legacyTable string, mainTables []string) LegacySource {
	src := LegacySource{PluginID: pluginID, Label: label, Path: path}
	if _, err := os.Stat(path); err != nil {
		src.State = "missing"
		src.Note = "本地库不存在（可能已随升级迁移或插件未安装）"
	} else if _, err := os.Stat(path + ".migrated"); err == nil {
		src.State = "migrated"
	}
	if _, err := os.Stat(path); err != nil {
		return src
	}

	db, err := sql.Open("sqlite", readOnlyDSN(path))
	if err != nil {
		src.State = "corrupt"
		src.Note = err.Error()
		return src
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		src.State = "locked"
		src.Note = "本地库被占用，关闭插件后重试"
		return src
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM ` + legacyTable).Scan(&src.LegacyRows); err != nil {
		src.State = "corrupt"
		src.Note = fmt.Sprintf("读取 %s 失败: %v", legacyTable, err)
		return src
	}
	if src.State == "" {
		src.State = "ok"
	}

	for _, table := range mainTables {
		var count int64
		if err := m.svc.repo.db.QueryRow(
			`SELECT COUNT(*) FROM `+table+` WHERE plugin_id = ? AND deleted_at = ''`, pluginID,
		).Scan(&count); err != nil {
			return src
		}
		src.MainRows += count
	}
	if src.LegacyRows > src.MainRows {
		src.Missing = src.LegacyRows - src.MainRows
	}
	return src
}

// readOnlyDSN 以只读方式打开遗留库，避免迁移/体检路径误写插件数据。
func readOnlyDSN(path string) string {
	return "file:" + filepath.ToSlash(path) + "?mode=ro&_busy_timeout=1500"
}
