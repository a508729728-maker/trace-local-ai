package pickup

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"

	_ "modernc.org/sqlite"
)

// HistoryItem 通用历史记录条目
type HistoryItem struct {
	ID        int64             `json:"id"`
	Kind      string            `json:"kind"`    // text/image/color/ocr/bookmark/file
	Content   string            `json:"content"` // 文本内容 / 色值 / 识别文本 / 文件路径
	Meta      map[string]string `json:"meta"`    // 附加信息（来源路径、缩略图等）
	Pinned    bool              `json:"pinned"`
	CreatedAt string            `json:"created_at"` // RFC3339
}

// HistoryStore 通用历史库（plugins/<id>/runtime_cache/history.db）
// 本地 SQLite 仍是历史插件的写入源；主程序 app.db 是跨端/重装恢复的权威副本。
// 同步链路见 history_data_sync.go：写入 → outbox.jsonl → data.push；data.pull 增量回填。
type HistoryStore struct {
	db         *sql.DB
	mu         sync.Mutex
	path       string
	imagesDir  string        // 图片条目 PNG 落盘目录（删行时同步回收，避免孤儿文件）
	maxKeep    int           // 非置顶条目保留上限（默认 500，可经设置调整）
	logger     *utils.Logger // 可选：由 Runtime 注入，nil 时降级静默（测试环境安全）
	outboxPath string        // runtime_cache/outbox.jsonl（待推送主库的变更）
	syncPath   string        // runtime_cache/history_sync.json（data.pull 增量游标）
	outboxSeq  int64         // outbox 行号自增（启动时按已有行校正）
	onChange   func()        // 本地写入后的同步唤醒（HostService 注入）
}

// SetLogger 注入日志器（N-3：DB 写失败不再静默吞错）
func (h *HistoryStore) SetLogger(logger *utils.Logger) { h.logger = logger }

// logWarnf 告警日志（logger 未注入时静默，测试环境安全）
func (h *HistoryStore) logWarnf(format string, args ...interface{}) {
	if h.logger != nil {
		h.logger.Warnf(format, args...)
	}
}

// HistoryDefaultMaxKeep 历史条目默认保留上限（每次写入后自动裁剪）。
// 默认 50 条：常驻剪贴板插件长期后台运行，条数越多图片/文本占用的内存与磁盘越大。
const HistoryDefaultMaxKeep = 50

// historyNow 最近活跃时间戳。
// 使用 RFC3339Nano：created_at 语义为「最后一次复制/使用时间」（去重命中时会刷新），
// 秒级精度会导致同一秒内多次复制无法正确排序；纳秒格式的字典序与时间序一致。
func historyNow() string { return time.Now().Format(time.RFC3339Nano) }

// OpenHistory 打开（必要时创建）历史数据库
func OpenHistory(cacheDir string) (*HistoryStore, error) {
	_ = os.MkdirAll(cacheDir, 0755)
	path := filepath.Join(cacheDir, "history.db")
	// WAL + 忙等待：与 notes.db 同款 DSN 策略，降低"database is locked"概率
	db, err := sql.Open("sqlite", path+"?_journal_mode=WAL&_synchronous=NORMAL&_busy_timeout=5000")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite 单写者
	hs := &HistoryStore{
		db:         db,
		path:       path,
		imagesDir:  filepath.Join(cacheDir, "history", "images"),
		maxKeep:    HistoryDefaultMaxKeep,
		outboxPath: filepath.Join(cacheDir, historyOutboxFileName),
		syncPath:   filepath.Join(cacheDir, historySyncFileName),
	}
	if err := hs.init(); err != nil {
		db.Close()
		return nil, err
	}
	hs.initOutboxSeq()
	return hs, nil
}

func (h *HistoryStore) init() error {
	// 注意：这里不能建依赖新列的索引。旧库的 history 表没有 sync_id/rev/server_rev，
	// CREATE TABLE IF NOT EXISTS 是空操作，若紧接着执行
	// CREATE UNIQUE INDEX ... ON history(sync_id) 会报 "no such column: sync_id"，
	// 整个 init 提前返回，migrate 永远不执行 → 历史库永久降级（剪贴板历史不落库）。
	// 因此先建表与非新增列索引，补列后再由 migrate 建 sync_id 唯一索引。
	_, err := h.db.Exec(`CREATE TABLE IF NOT EXISTS history (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		kind TEXT NOT NULL,
		content TEXT NOT NULL,
		meta TEXT NOT NULL DEFAULT '{}',
		pinned INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL,
		sync_id TEXT NOT NULL DEFAULT '',
		rev INTEGER NOT NULL DEFAULT 0,
		server_rev INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX IF NOT EXISTS idx_history_kind ON history(kind);
	CREATE INDEX IF NOT EXISTS idx_history_created ON history(created_at);`)
	if err != nil {
		return err
	}
	return h.migrate()
}

// migrate 兼容旧库：补齐同步版本号列（SQLite 不支持 ADD COLUMN IF NOT EXISTS）。
func (h *HistoryStore) migrate() error {
	rows, err := h.db.Query(`SELECT name FROM pragma_table_info('history')`)
	if err != nil {
		return err
	}
	cols := map[string]bool{}
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil {
			cols[n] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range []struct{ name, ddl string }{
		{"sync_id", `ALTER TABLE history ADD COLUMN sync_id TEXT NOT NULL DEFAULT ''`},
		{"rev", `ALTER TABLE history ADD COLUMN rev INTEGER NOT NULL DEFAULT 0`},
		{"server_rev", `ALTER TABLE history ADD COLUMN server_rev INTEGER NOT NULL DEFAULT 0`},
	} {
		if cols[c.name] {
			continue
		}
		if _, err := h.db.Exec(c.ddl); err != nil {
			return err
		}
	}
	_, err = h.db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_history_sync_id
		ON history(sync_id) WHERE sync_id <> ''`)
	return err
}

// FindImageByHash 按图片内容 hash 查找已记录的图片条目，命中时刷新时间置顶并返回条目 id。
// hash 为图片字节 sha256 hex，存储于 meta JSON 的 "hash" 字段（精确匹配不会误伤其他键值）。
// 场景：同一图片跨会话再次复制 / 插件内一键复制（自写自录）→ 合并到已有条目而非新增重复。
func (h *HistoryStore) FindImageByHash(hash string) (int64, bool) {
	if hash == "" {
		return 0, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	pattern := `%"hash":"` + hash + `"%`
	var existing int64
	err := h.db.QueryRow(`SELECT id FROM history WHERE kind='image' AND meta LIKE ? LIMIT 1`, pattern).Scan(&existing)
	if err != nil {
		return 0, false
	}
	// N-3：刷新时间失败记 Warn（磁盘满/锁库时可追踪），不影响命中结果返回
	if _, err := h.db.Exec(`UPDATE history SET created_at=? WHERE id=?`, historyNow(), existing); err != nil {
		h.logWarnf("[Pickup] history touch image entry failed: id=%d err=%v", existing, err)
	} else {
		h.markChangedLocked(existing, false)
	}
	return existing, true
}

// Add 写入一条历史（返回新条目 id）
func (h *HistoryStore) Add(kind, content string, meta map[string]string) (int64, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	// 剪贴板文本去重：同 kind + 同 content 时刷新时间并置顶，避免重复条目堆积
	// （图片/色值/OCR 等按需同样受益）
	if kind == "text" && content != "" {
		var existing int64
		err := h.db.QueryRow(`SELECT id FROM history WHERE kind='text' AND content=? LIMIT 1`, content).Scan(&existing)
		if err == nil {
			// N-3：刷新时间失败记 Warn，不影响去重命中返回
			if _, err := h.db.Exec(`UPDATE history SET created_at=? WHERE id=?`, historyNow(), existing); err != nil {
				h.logWarnf("[Pickup] history touch text entry failed: id=%d err=%v", existing, err)
			} else {
				h.markChangedLocked(existing, false)
			}
			return existing, nil
		}
	}

	metaJSON := "{}"
	if len(meta) > 0 {
		b, err := jsonMarshal(meta)
		if err == nil {
			metaJSON = string(b)
		}
	}
	res, err := h.db.Exec(`INSERT INTO history(kind, content, meta, pinned, created_at) VALUES(?,?,?,0,?)`,
		kind, content, metaJSON, historyNow())
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	if id > 0 {
		h.markChangedLocked(id, false)
	}

	// 裁剪：非置顶条目按上限保留，防止无界膨胀（置顶条目不参与裁剪）
	// N-3：条目已落库，裁剪失败不误报写入失败，记 Warn 供追踪
	if err := h.pruneLocked(h.maxKeep); err != nil {
		h.logWarnf("[Pickup] history prune after add failed: %v", err)
	}
	return id, nil
}

// SetMaxKeep 调整非置顶条目保留上限（<=0 回落默认），并立即按新上限裁剪一次
func (h *HistoryStore) SetMaxKeep(n int) {
	if n <= 0 {
		n = HistoryDefaultMaxKeep
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.maxKeep = n
	// N-3：上限已生效，立即裁剪失败记 Warn（下次写入时会再次裁剪自愈）
	if err := h.pruneLocked(n); err != nil {
		h.logWarnf("[Pickup] history prune on SetMaxKeep failed: %v", err)
	}
}

// PruneOlderThan 清理超过 days 天前的非置顶条目，返回删除条数（days<=0 为无操作）。
// 图片条目同步回收落盘 PNG，避免历史库收缩后 images 目录只增不减。
func (h *HistoryStore) PruneOlderThan(days int) (int64, error) {
	if days <= 0 {
		return 0, nil
	}
	cutoff := time.Now().AddDate(0, 0, -days).Format(time.RFC3339Nano)
	h.mu.Lock()
	where := `pinned=0 AND created_at < ?`
	paths := h.imagePathsLocked(where, cutoff)
	ids := h.idsLocked(where, cutoff)
	h.markDeletedLocked(ids)
	res, err := h.db.Exec(`DELETE FROM history WHERE `+where, cutoff)
	var n int64
	if err == nil {
		n, _ = res.RowsAffected()
	}
	h.mu.Unlock()
	if err != nil {
		return 0, err
	}
	h.removeImageFiles(paths)
	return n, nil
}

// Stats 按 kind 统计条目数（页脚展示用）
func (h *HistoryStore) Stats() (map[string]int64, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	rows, err := h.db.Query(`SELECT kind, COUNT(*) FROM history GROUP BY kind`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var kind string
		var n int64
		if err := rows.Scan(&kind, &n); err != nil {
			continue
		}
		out[kind] = n
	}
	return out, rows.Err()
}

// UpdateMeta 整体替换条目 meta JSON（异步 OCR 识别文字入库用）
func (h *HistoryStore) UpdateMeta(id int64, meta map[string]string) error {
	metaJSON := "{}"
	if len(meta) > 0 {
		if b, err := jsonMarshal(meta); err == nil {
			metaJSON = string(b)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	_, err := h.db.Exec(`UPDATE history SET meta=? WHERE id=?`, metaJSON, id)
	if err == nil {
		h.markChangedLocked(id, false)
	}
	return err
}

// pruneLocked 裁剪非置顶条目到上限（调用方须持锁）。
// 保留口径按「最后使用时间」而非自增 id：去重命中会刷新 created_at，
// 常用旧条目不应因为 id 小而被优先裁掉。
// N-3：裁剪失败返回 error 不再静默——磁盘满/锁库时裁剪失效会致表无界膨胀，必须可追踪。
func (h *HistoryStore) pruneLocked(keep int) error {
	if keep <= 0 {
		keep = HistoryDefaultMaxKeep
	}
	const sel = `pinned=0 AND id NOT IN
		(SELECT id FROM history WHERE pinned=0 ORDER BY created_at DESC, id DESC LIMIT ?)`
	paths := h.imagePathsLocked(sel, keep)
	ids := h.idsLocked(sel, keep)
	h.markDeletedLocked(ids)
	_, err := h.db.Exec(`DELETE FROM history WHERE `+sel, keep)
	if err != nil {
		return err
	}
	// 调用方持锁：裁剪是低频批量操作，直接在本轮回收 PNG，避免孤儿文件堆积
	h.removeImageFiles(paths)
	return nil
}

// List 按 kind 倒序列出历史（可选关键词过滤）
func (h *HistoryStore) List(kind string, keyword string, limit int) ([]*HistoryItem, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.listLocked(kind, keyword, limit)
}

// listLocked 按「置顶优先 + 最后使用时间倒序」列出历史。
// 不能按 id 倒序：文本/图片去重命中只刷新 created_at 而不改 id，
// 按 id 排序会让刚重新复制的旧条目停留在原位，用户误以为没有记录。
func (h *HistoryStore) listLocked(kind, keyword string, limit int) ([]*HistoryItem, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	query := `SELECT id, kind, content, meta, pinned, created_at FROM history`
	var conds []string
	var args []interface{}
	if kind != "" {
		conds = append(conds, `kind=?`)
		args = append(args, kind)
	}
	if keyword != "" {
		conds = append(conds, `(content LIKE ? OR meta LIKE ?)`)
		kw := "%" + keyword + "%"
		args = append(args, kw, kw)
	}
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	query += ` ORDER BY pinned DESC, created_at DESC, id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := h.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []*HistoryItem
	for rows.Next() {
		var it HistoryItem
		var metaJSON string
		var pinned int
		if err := rows.Scan(&it.ID, &it.Kind, &it.Content, &metaJSON, &pinned, &it.CreatedAt); err != nil {
			continue
		}
		it.Pinned = pinned == 1
		it.Meta = map[string]string{}
		_ = jsonUnmarshal([]byte(metaJSON), &it.Meta)
		items = append(items, &it)
	}
	return items, nil
}

// Pin 置顶/取消置顶
func (h *HistoryStore) Pin(id int64, pinned bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := 0
	if pinned {
		p = 1
	}
	_, err := h.db.Exec(`UPDATE history SET pinned=? WHERE id=?`, p, id)
	if err == nil {
		h.markChangedLocked(id, false)
	}
	return err
}

// Delete 删除单条（图片条目同时回收落盘 PNG，避免留下孤儿文件）
func (h *HistoryStore) Delete(id int64) error {
	h.mu.Lock()
	paths := h.imagePathsLocked(`id=?`, id)
	h.markChangedLocked(id, true) // 行此时仍在，先入队再删
	_, err := h.db.Exec(`DELETE FROM history WHERE id=?`, id)
	h.mu.Unlock()
	if err != nil {
		return err
	}
	h.removeImageFiles(paths)
	return nil
}

// Clear 清空指定 kind（空=全部）；图片条目同步回收落盘 PNG
func (h *HistoryStore) Clear(kind string) error {
	h.mu.Lock()
	// 只有真的会删掉 image 行时才去收集路径：清 text 不能误删图片文件
	var paths []string
	var ids []int64
	if kind == "" || kind == "image" {
		paths = h.imagePathsLocked("")
	}
	if kind == "" {
		ids = h.idsLocked("")
	} else {
		ids = h.idsLocked("kind=?", kind)
	}
	h.markDeletedLocked(ids)
	var err error
	if kind == "" {
		_, err = h.db.Exec(`DELETE FROM history`)
	} else {
		_, err = h.db.Exec(`DELETE FROM history WHERE kind=?`, kind)
	}
	h.mu.Unlock()
	if err != nil {
		return err
	}
	h.removeImageFiles(paths)
	return nil
}

// idsLocked 收集满足条件的行 id（调用方须持锁）。
// 必须显式关闭游标：SQLite 单连接，后续 Exec 需要同一条连接。
func (h *HistoryStore) idsLocked(where string, args ...interface{}) []int64 {
	q := `SELECT id FROM history`
	if where != "" {
		q += " WHERE " + where
	}
	rows, err := h.db.Query(q, args...)
	if err != nil {
		return nil
	}
	var out []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			out = append(out, id)
		}
	}
	rows.Close()
	return out
}

// imagePathsLocked 收集满足条件的图片条目落盘路径（调用方须持锁）。
// where 为空表示不加额外条件；查询失败返回 nil（宁可留下孤儿文件，也不能误删）。
func (h *HistoryStore) imagePathsLocked(where string, args ...interface{}) []string {
	if h.imagesDir == "" {
		return nil
	}
	q := `SELECT content FROM history WHERE kind='image' AND content<>''`
	if where != "" {
		q += " AND " + where
	}
	rows, err := h.db.Query(q, args...)
	if err != nil {
		return nil
	}
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err == nil && p != "" {
			out = append(out, p)
		}
	}
	// 必须显式关闭：SQLite 单连接（MaxOpenConns=1），调用方随后还要执行 DELETE，
	// 用 defer 会让游标占着唯一连接导致 Exec 永久阻塞。
	rows.Close()
	return out
}

// removeImageFiles 删除图片条目的落盘文件。
// 只允许删 imagesDir 下的文件：content 字段历史上存的是任意字符串，越界路径一律跳过。
func (h *HistoryStore) removeImageFiles(paths []string) {
	if h.imagesDir == "" || len(paths) == 0 {
		return
	}
	root, err := filepath.Abs(h.imagesDir)
	if err != nil {
		return
	}
	prefix := strings.ToLower(root) + string(os.PathSeparator)
	for _, p := range paths {
		abs, err := filepath.Abs(p)
		if err != nil || !strings.HasPrefix(strings.ToLower(abs), prefix) {
			continue
		}
		if err := os.Remove(abs); err != nil && !os.IsNotExist(err) {
			h.logWarnf("[Pickup] remove history image failed: %s: %v", abs, err)
		}
	}
}

// CleanupOrphanImages 回收 images 目录中已无对应历史记录的 PNG（中断/崩溃留下的孤儿），返回删除数。
// grace 保护刚写入尚未入库的新图：只处理修改时间早于 now-grace 的文件。
func (h *HistoryStore) CleanupOrphanImages(grace time.Duration) int {
	if h.imagesDir == "" {
		return 0
	}
	h.mu.Lock()
	refs := make(map[string]struct{})
	rows, err := h.db.Query(`SELECT content FROM history WHERE kind='image' AND content<>''`)
	if err != nil {
		h.mu.Unlock()
		return 0
	}
	for rows.Next() {
		var p string
		if rows.Scan(&p) == nil && p != "" {
			refs[strings.ToLower(filepath.Base(p))] = struct{}{}
		}
	}
	rows.Close()
	h.mu.Unlock()

	entries, err := os.ReadDir(h.imagesDir)
	if err != nil {
		return 0
	}
	cutoff := time.Now().Add(-grace)
	removed := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if _, ok := refs[strings.ToLower(e.Name())]; ok {
			continue
		}
		info, err := e.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		if err := os.Remove(filepath.Join(h.imagesDir, e.Name())); err == nil {
			removed++
		}
	}
	return removed
}

// Close 关闭数据库
func (h *HistoryStore) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.db.Close()
}

// Path 数据库文件路径（供前端展示/定位）
func (h *HistoryStore) Path() string { return h.path }

func jsonMarshal(v interface{}) ([]byte, error) {
	return json.Marshal(v)
}

func jsonUnmarshal(data []byte, v interface{}) error {
	return json.Unmarshal(data, v)
}

// ErrNoHistory 供上层判断历史库未就绪
func (r *Runtime) historyError() error {
	if r.history == nil {
		return fmt.Errorf("历史库未初始化")
	}
	return nil
}
