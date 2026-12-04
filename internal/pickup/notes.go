package pickup

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	xencoding "golang.org/x/text/encoding"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	xunicode "golang.org/x/text/encoding/unicode"

	_ "modernc.org/sqlite"
)

// ==================== 桌面笔记数据层（notes 插件） ====================
// 设计取舍（v0.1 MVP）：
//   - SQLite 为真相源（notes.db），承载元数据与检索；
//   - 每篇笔记同步落一份 Markdown 明文镜像（notes/md/<id>.md），保证数据可迁移、可被外部工具直接读取；
//   - 搜索用 LIKE 子串匹配而非 FTS5：unicode61 分词器对中文按整段成词，中文子串检索会命中失败
//     （主程序 FTS5 已踩此坑），笔记量级下 LIKE 更可预期；FTS5/语义检索留待 v0.2。
//   - 待办不单独建表：直接解析正文里的 Markdown 复选框（- [ ] / - [x]），与"Markdown 即数据"一致。

// NoteItem 笔记条目（元数据 + 正文）
type NoteItem struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Content   string `json:"content"`
	Tags      string `json:"tags"` // 逗号分隔，无空格，如 "工作,灵感"
	Pinned    bool   `json:"pinned"`
	Archived  bool   `json:"archived"`
	Trashed   bool   `json:"trashed"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	Excerpt   string `json:"excerpt"`  // 列表摘要（纯文本，去 Markdown 记号）
	Size      int    `json:"size"`     // 正文字符数
	KBState   bool   `json:"kb_state"` // 已加入知识库（授权推送 RAG 与主程序搜索；默认 private）
	KBID      string `json:"kb_id"`    // 所属知识库 ID（最近一次推送目标，移出后保留作默认记忆）
	DocID     string `json:"doc_id"`   // 知识库文档 ID（幂等映射 "notes-"+ID，见 notes_service.go）
}

// TodoItem 待办条目（由笔记正文中的 Markdown 复选框聚合而成）
type TodoItem struct {
	NoteID    string `json:"note_id"`
	NoteTitle string `json:"note_title"`
	Line      int    `json:"line"`    // 在正文中的行号（0 起），用于定位回写
	Ordinal   int    `json:"ordinal"` // 在该笔记全部复选框中的序号（0 起，含已完成项），前端预览定位用
	Text      string `json:"text"`
	Due       string `json:"due"`      // 到期时间 "2006-01-02 15:04"（解析自行内 @token，空=未设置提醒）
	Priority  string `json:"priority"` // 优先级 高/中/低（解析自行内 !高 token，空=未设置）
	Done      bool   `json:"done"`
}

// NotesStore 笔记库
type NotesStore struct {
	db         *sql.DB
	mu         sync.Mutex
	baseDir    string // runtime_cache/notes
	mdDir      string // runtime_cache/notes/md
	mediaDir   string // runtime_cache/notes/media（图片/视频等）
	importsDir string // runtime_cache/notes/imports（导入时的原始字节存档，供重新转码）
	backupsDir string // runtime_cache/notes/backups（大文件导入前的原文件备份）
	path       string // runtime_cache/notes/notes.db

	outboxPath string // runtime_cache/notes/outbox.jsonl（待推送主库的变更）
	syncPath   string // runtime_cache/notes/sync.json（data.pull 增量游标）
	outboxSeq  int64  // outbox 行号自增（启动时按已有行校正）
	onChange   func() // 本地写入后的同步唤醒（HostService 注入）
}

// mediaRefRe 提取正文中引用的媒体文件名（media/<文件名>）
var mediaRefRe = regexp.MustCompile(`media/([A-Za-z0-9._-]+)`)

// todoLineRe 匹配 Markdown 复选框行：可选缩进 + 列表符 + [ ]/[x] + 文本
var todoLineRe = regexp.MustCompile(`^(\s*)([-*+])\s+\[([ xX])\]\s?(.*)$`)

// todoDueRe 匹配待办文本中的到期时间 token：@2026-10-23 09:00 或 @2026-10-23（仅日期）。
// 到期时间内嵌在待办行文本里，随行编辑/移动天然保持一致（"Markdown 即数据"，不单独建表）
var todoDueRe = regexp.MustCompile(`@(\d{4}-\d{2}-\d{2})(?:[ T](\d{2}:\d{2}))?`)

// todoDueOf 从待办文本解析到期时间（取最后一个 @token），归一化为 "2006-01-02 15:04"；
// 仅日期时默认当天 09:00；日期非法返回空串
func todoDueOf(text string) string {
	ms := todoDueRe.FindAllStringSubmatch(text, -1)
	if len(ms) == 0 {
		return ""
	}
	m := ms[len(ms)-1]
	if _, err := time.Parse("2006-01-02", m[1]); err != nil {
		return ""
	}
	if m[2] == "" {
		return m[1] + " 09:00"
	}
	return m[1] + " " + m[2]
}

// stripDueToken 去掉文本中的到期 token（前端展示用同款正则的 Go 侧实现，供提醒文案用）
func stripDueToken(text string) string {
	return strings.TrimSpace(todoDueRe.ReplaceAllString(text, ""))
}

// todoPriorityRe 匹配待办文本中的优先级 token：!高 / !中 / !低（与 @到期 一样内嵌在行文本里）
var todoPriorityRe = regexp.MustCompile(`!(高|中|低)`)

// todoPriorityOf 从待办文本解析优先级（取最后一个 token），无则返回空串
func todoPriorityOf(text string) string {
	ms := todoPriorityRe.FindAllStringSubmatch(text, -1)
	if len(ms) == 0 {
		return ""
	}
	return ms[len(ms)-1][1]
}

// stripTodoTokens 去掉行内的到期与优先级 token（提醒文案 / 卡片展示用）
func stripTodoTokens(text string) string {
	return strings.TrimSpace(todoPriorityRe.ReplaceAllString(stripDueToken(text), ""))
}

// OpenNotes 打开（必要时创建）笔记库，并把 md 目录中"库外"的 md 文件导回库
func OpenNotes(cacheDir string) (*NotesStore, error) {
	base := filepath.Join(cacheDir, "notes")
	md := filepath.Join(base, "md")
	media := filepath.Join(base, "media")
	imports := filepath.Join(base, "imports")
	backups := filepath.Join(base, "backups")
	if err := os.MkdirAll(md, 0755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(media, 0755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(imports, 0755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(backups, 0755); err != nil {
		return nil, err
	}
	path := filepath.Join(base, "notes.db")
	// WAL + 忙等待：与主程序 FTS5 同款 DSN 策略，降低"database is locked"概率
	db, err := sql.Open("sqlite", path+"?_journal_mode=WAL&_synchronous=NORMAL&_busy_timeout=5000")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite 单写者
	st := &NotesStore{
		db: db, baseDir: base, mdDir: md, mediaDir: media, importsDir: imports, backupsDir: backups, path: path,
		outboxPath: filepath.Join(base, notesOutboxFileName),
		syncPath:   filepath.Join(base, notesSyncFileName),
	}
	if err := st.init(); err != nil {
		db.Close()
		return nil, err
	}
	_ = st.syncFromDisk() // 外部拖入的 md 文件自动入库（失败不阻塞）
	st.initOutboxSeq()
	return st, nil
}

func (st *NotesStore) init() error {
	_, err := st.db.Exec(`CREATE TABLE IF NOT EXISTS notes (
		id         TEXT PRIMARY KEY,
		title      TEXT NOT NULL DEFAULT '',
		content    TEXT NOT NULL DEFAULT '',
		tags       TEXT NOT NULL DEFAULT '',
		pinned     INTEGER NOT NULL DEFAULT 0,
		archived   INTEGER NOT NULL DEFAULT 0,
		trashed    INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		kb_state   INTEGER NOT NULL DEFAULT 0,
		kb_id      TEXT NOT NULL DEFAULT '',
		doc_id     TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX IF NOT EXISTS idx_notes_updated ON notes(pinned DESC, updated_at DESC);
	CREATE INDEX IF NOT EXISTS idx_notes_trashed ON notes(trashed);
	CREATE TABLE IF NOT EXISTS events (
		id         TEXT PRIMARY KEY,
		title      TEXT NOT NULL DEFAULT '',
		date       TEXT NOT NULL,
		time       TEXT NOT NULL DEFAULT '',
		end_time   TEXT NOT NULL DEFAULT '',
		note       TEXT NOT NULL DEFAULT '',
		note_id    TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_events_date ON events(date);`)
	if err != nil {
		return err
	}
	return st.migrate()
}

// migrate 兼容旧库：补齐知识库授权字段（SQLite 不支持 ADD COLUMN IF NOT EXISTS，先查 PRAGMA 再补）
func (st *NotesStore) migrate() error {
	rows, err := st.db.Query(`SELECT name FROM pragma_table_info('notes')`)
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
		{"kb_state", `ALTER TABLE notes ADD COLUMN kb_state INTEGER NOT NULL DEFAULT 0`},
		{"kb_id", `ALTER TABLE notes ADD COLUMN kb_id TEXT NOT NULL DEFAULT ''`},
		{"doc_id", `ALTER TABLE notes ADD COLUMN doc_id TEXT NOT NULL DEFAULT ''`},
		// 同步版本号：rev 为本地当前版本（每次本地写入 +1），server_rev 为主库最近确认版本。
		{"rev", `ALTER TABLE notes ADD COLUMN rev INTEGER NOT NULL DEFAULT 0`},
		{"server_rev", `ALTER TABLE notes ADD COLUMN server_rev INTEGER NOT NULL DEFAULT 0`},
	} {
		if cols[c.name] {
			continue
		}
		if _, err := st.db.Exec(c.ddl); err != nil {
			return err
		}
	}
	return nil
}

func (st *NotesStore) Close() error {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.db.Close()
}

// Path 数据库文件路径
func (st *NotesStore) Path() string { return st.path }

// DataDir 数据根目录（notes.db + md/）
func (st *NotesStore) DataDir() string { return st.baseDir }

// MediaDir 媒体目录（图片/视频等，正文以 media/<文件名> 相对引用）
func (st *NotesStore) MediaDir() string { return st.mediaDir }

// MirrorPath 笔记正文的 md 镜像文件落盘路径（与 writeMirror 一致）
func (st *NotesStore) MirrorPath(id string) string { return filepath.Join(st.mdDir, id+".md") }

// ==================== 查询 ====================

// List 按 scope 列出笔记：all（默认，未归档未删除）/ archived / trash
func (st *NotesStore) List(keyword, tag, scope string) ([]*NoteItem, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.listLocked(keyword, tag, scope)
}

// ListMeta 列表视图专用：与 List 同一套查询与摘要，但不返回正文（Content 置空）。
// 列表只需要标题/摘要/标签等元数据；把每篇正文（尤其单篇几 MB 的笔记）一起经
// Wails IPC 灌给前端，会在每次刷新时序列化出十几 MB 的 JSON，是列表卡顿的来源。
func (st *NotesStore) ListMeta(keyword, tag, scope string) ([]*NoteItem, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	items, err := st.listLocked(keyword, tag, scope)
	if err != nil {
		return nil, err
	}
	for _, it := range items {
		it.Content = ""
	}
	return items, nil
}

func (st *NotesStore) listLocked(keyword, tag, scope string) ([]*NoteItem, error) {
	var conds []string
	var args []interface{}
	switch scope {
	case "archived":
		conds = append(conds, "trashed=0", "archived=1")
	case "trash":
		conds = append(conds, "trashed=1")
	default:
		conds = append(conds, "trashed=0", "archived=0")
	}
	if keyword != "" {
		kw := "%" + escapeLike(keyword) + "%"
		conds = append(conds, `(title LIKE ? ESCAPE '\' OR content LIKE ? ESCAPE '\')`)
		args = append(args, kw, kw)
	}
	if tag != "" {
		conds = append(conds, `(','||tags||',') LIKE ? ESCAPE '\'`)
		args = append(args, "%,"+escapeLike(tag)+",%")
	}
	q := `SELECT id, title, content, tags, pinned, archived, trashed, created_at, updated_at, kb_state, kb_id, doc_id FROM notes WHERE ` +
		strings.Join(conds, " AND ") + ` ORDER BY pinned DESC, updated_at DESC LIMIT 2000`
	rows, err := st.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []*NoteItem
	for rows.Next() {
		it, err := scanNote(rows)
		if err != nil {
			continue
		}
		items = append(items, it)
	}
	return items, nil
}

// scanNote 从结果行读取一条笔记，并补齐摘要与字数
func scanNote(rows *sql.Rows) (*NoteItem, error) {
	var it NoteItem
	var pinned, archived, trashed, kbState int
	if err := rows.Scan(&it.ID, &it.Title, &it.Content, &it.Tags, &pinned, &archived, &trashed,
		&it.CreatedAt, &it.UpdatedAt, &kbState, &it.KBID, &it.DocID); err != nil {
		return nil, err
	}
	it.Pinned, it.Archived, it.Trashed = pinned == 1, archived == 1, trashed == 1
	it.KBState = kbState == 1
	it.Size = len([]rune(it.Content))
	it.Excerpt = makeExcerpt(it.Content, 80)
	return &it, nil
}

// Get 读取单篇笔记（含正文）
func (st *NotesStore) Get(id string) (*NoteItem, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.getLocked(id)
}

func (st *NotesStore) getLocked(id string) (*NoteItem, error) {
	rows, err := st.db.Query(`SELECT id, title, content, tags, pinned, archived, trashed, created_at, updated_at, kb_state, kb_id, doc_id FROM notes WHERE id=?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, fmt.Errorf("笔记不存在: %s", id)
	}
	return scanNote(rows)
}

// GetMeta 只读取笔记元数据（不含正文）。超大笔记打开时先取元数据，
// 正文按页懒加载（见 Page），避免几 MB 正文整篇经 Wails IPC 传给前端。
func (st *NotesStore) GetMeta(id string) (*NoteItem, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	var it NoteItem
	var pinned, archived, trashed, kbState, chars int
	var head string
	err := st.db.QueryRow(`SELECT id, title, tags, pinned, archived, trashed, created_at, updated_at,
		kb_state, kb_id, doc_id, length(content), substr(content,1,200) FROM notes WHERE id=?`, id).
		Scan(&it.ID, &it.Title, &it.Tags, &pinned, &archived, &trashed, &it.CreatedAt, &it.UpdatedAt,
			&kbState, &it.KBID, &it.DocID, &chars, &head)
	if err != nil {
		return nil, fmt.Errorf("笔记不存在: %s", id)
	}
	it.Pinned, it.Archived, it.Trashed = pinned == 1, archived == 1, trashed == 1
	it.KBState = kbState == 1
	it.Size = chars
	it.Excerpt = makeExcerpt(head, 80)
	return &it, nil
}

// NotePage 超大笔记的一页正文（懒加载：翻到哪页才读哪页）
type NotePage struct {
	Index int    `json:"index"`
	Count int    `json:"count"`
	Start int    `json:"start"` // 起始字符（rune）偏移
	End   int    `json:"end"`   // 结束字符偏移（不含）
	Chars int    `json:"chars"` // 全文字符数
	Text  string `json:"text"`
}

// notesPageChars 超大笔记每页字符数：单页写进 textarea 时布局在百毫秒级。
// 实测整篇几 MB 一次性布局会阻塞数十秒，这也是分页/懒加载的由来。
const notesPageChars = 30000

// Page 读取超大笔记的第 index 页（0 起）。只解析正文一次，按字符边界切分，
// 尽量在行边界断开（与前端原分页粒度一致），不丢字符。
func (st *NotesStore) Page(id string, index int) (*NotePage, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	var content string
	if err := st.db.QueryRow(`SELECT content FROM notes WHERE id=?`, id).Scan(&content); err != nil {
		return nil, fmt.Errorf("笔记不存在: %s", id)
	}
	ranges, total := notePageRanges(content, notesPageChars)
	if index < 0 {
		index = 0
	}
	if index >= len(ranges) {
		index = len(ranges) - 1
	}
	rg := ranges[index]
	return &NotePage{
		Index: index,
		Count: len(ranges),
		Start: rg.startChar,
		End:   rg.endChar,
		Chars: total,
		Text:  content[rg.startByte:rg.endByte],
	}, nil
}

type pageRange struct {
	startByte, endByte int
	startChar, endChar int
}

// NoteOutlineItem 目录项：标题 + 所在页（0 起）。超大笔记不走阅读预览，
// 目录在 MD 源码模式下单独提供，点选即跳到对应页。
type NoteOutlineItem struct {
	Title string `json:"title"`
	Page  int    `json:"page"`
}

// outlineLineRe 目录行识别：小说章节行（第一章 / 第12章 / 第三卷）或 Markdown 标题
var outlineLineRe = regexp.MustCompile(`^(第[0-9一二三四五六七八九十百千万零两]+[章节回卷篇]|#{1,6}\s*\S)`)

// Outline 扫描章节/标题行生成目录。只做一次线性扫描，几百万字也在几十毫秒内。
func (st *NotesStore) Outline(id string) ([]NoteOutlineItem, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	var content string
	if err := st.db.QueryRow(`SELECT content FROM notes WHERE id=?`, id).Scan(&content); err != nil {
		return nil, fmt.Errorf("笔记不存在: %s", id)
	}
	ranges, _ := notePageRanges(content, notesPageChars)
	pageOf := func(off int) int {
		i := sort.Search(len(ranges), func(i int) bool { return ranges[i].endChar > off })
		if i >= len(ranges) {
			i = len(ranges) - 1
		}
		return i
	}
	var items []NoteOutlineItem
	off := 0
	for _, line := range strings.Split(content, "\n") {
		t := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if outlineLineRe.MatchString(t) {
			title := strings.TrimSpace(strings.TrimLeft(t, "# \t"))
			if r := []rune(title); len(r) > 60 {
				title = string(r[:60])
			}
			items = append(items, NoteOutlineItem{Title: title, Page: pageOf(off)})
			if len(items) >= 3000 { // 目录上限，避免异常文件返回超大列表
				break
			}
		}
		off += utf8.RuneCountInString(line) + 1 // +1 为换行符
	}
	return items, nil
}

// notePageRanges 单次扫描算出各页的字节/字符区间：优先在行尾断开，
// 找不到合适的换行（超长单行）时按字符数硬切。返回全文总字符数。
func notePageRanges(content string, size int) ([]pageRange, int) {
	if size <= 0 {
		size = notesPageChars
	}
	var ranges []pageRange
	pageStartChar, pageStartByte := 0, 0
	lastNLChar, lastNLByte := -1, -1
	k := 0
	for i, r := range content {
		if r == '\n' {
			lastNLChar, lastNLByte = k, i+1
		}
		k++
		if k-pageStartChar < size {
			continue
		}
		endChar, endByte := k, i+utf8.RuneLen(r)
		// 后半页内出现过换行才在行尾断开，避免每页只装一两行
		if lastNLChar > pageStartChar+size/2 {
			endChar, endByte = lastNLChar+1, lastNLByte
		}
		ranges = append(ranges, pageRange{pageStartByte, endByte, pageStartChar, endChar})
		pageStartChar, pageStartByte = endChar, endByte
		lastNLChar, lastNLByte = -1, -1
	}
	if pageStartChar < k {
		ranges = append(ranges, pageRange{pageStartByte, len(content), pageStartChar, k})
	}
	if len(ranges) == 0 {
		ranges = append(ranges, pageRange{0, 0, 0, 0})
	}
	return ranges, k
}

// Tags 汇总全部标签（未删除笔记），去重排序
func (st *NotesStore) Tags() ([]string, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	rows, err := st.db.Query(`SELECT tags FROM notes WHERE trashed=0 AND tags<>''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	set := map[string]struct{}{}
	for rows.Next() {
		var tags string
		if err := rows.Scan(&tags); err != nil {
			continue
		}
		for _, t := range strings.Split(tags, ",") {
			if t = strings.TrimSpace(t); t != "" {
				set[t] = struct{}{}
			}
		}
	}
	out := make([]string, 0, len(set))
	for t := range set {
		out = append(out, t)
	}
	sort.Strings(out)
	return out, nil
}

// Stats 统计：笔记数 / 待办数 / 归档 / 回收站
func (st *NotesStore) Stats() (map[string]interface{}, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	var total, archived, trashed int
	_ = st.db.QueryRow(`SELECT COUNT(1) FROM notes WHERE trashed=0 AND archived=0`).Scan(&total)
	_ = st.db.QueryRow(`SELECT COUNT(1) FROM notes WHERE trashed=0 AND archived=1`).Scan(&archived)
	_ = st.db.QueryRow(`SELECT COUNT(1) FROM notes WHERE trashed=1`).Scan(&trashed)
	todos, _ := st.todoListLocked(false)
	return map[string]interface{}{
		"total": total, "archived": archived, "trashed": trashed,
		"todos": len(todos), "data_dir": st.baseDir,
	}, nil
}

// ==================== 写入 ====================

// Create 新建笔记并写入 Markdown 镜像
func (st *NotesStore) Create(title, content, tags string) (*NoteItem, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if strings.TrimSpace(title) == "" {
		title = "未命名笔记"
	}
	id := newNoteID()
	now := time.Now().Format(time.RFC3339)
	if _, err := st.db.Exec(`INSERT INTO notes(id,title,content,tags,pinned,archived,trashed,created_at,updated_at)
		VALUES(?,?,?,?,0,0,0,?,?)`, id, title, content, normalizeTags(tags), now, now); err != nil {
		return nil, err
	}
	if err := st.writeMirror(id, content); err != nil {
		st.db.Exec(`DELETE FROM notes WHERE id=?`, id)
		return nil, err
	}
	st.markChangedLocked(id, false)
	return st.getLocked(id)
}

// notesMaxFFFDPercent 允许写入的正文中 U+FFFD 占比上限（%）。
// 正常 Markdown 几乎不含替换字符；超过该值且比库内旧正文更糟，说明这段文本是乱码，
// 直接拒绝覆盖——早期版本正是把乱码自动保存回库，导致原文不可逆丢失。
const notesMaxFFFDPercent = 5.0

// Save 保存笔记标题/正文/标签（自动保存入口）
func (st *NotesStore) Save(id, title, content, tags string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	var oldContent string
	if err := st.db.QueryRow(`SELECT content FROM notes WHERE id=?`, id).Scan(&oldContent); err == nil {
		newBad, newPct, _ := textBadStats(content)
		oldBad, oldPct, _ := textBadStats(oldContent)
		if newPct > notesMaxFFFDPercent && newBad > oldBad && newPct > oldPct {
			return fmt.Errorf("正文疑似乱码（替换字符 %d 个，占 %.1f%%），已阻止覆盖以保护原文；"+
				"可在编辑页右上角「修复乱码」重新转码", newBad, newPct)
		}
	}
	if _, err := st.db.Exec(`UPDATE notes SET title=?, content=?, tags=?, updated_at=? WHERE id=?`,
		title, content, normalizeTags(tags), time.Now().Format(time.RFC3339), id); err != nil {
		return err
	}
	if err := st.writeMirror(id, content); err != nil {
		return err
	}
	st.markChangedLocked(id, false)
	return nil
}

// SaveMeta 只保存标题/标签（超大笔记懒加载模式下正文尚未加载时使用），
// 不触碰正文与 Markdown 镜像，避免为了存个标题把几 MB 正文整篇重写一遍。
func (st *NotesStore) SaveMeta(id, title, tags string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	_, err := st.db.Exec(`UPDATE notes SET title=?, tags=?, updated_at=? WHERE id=?`,
		title, normalizeTags(tags), time.Now().Format(time.RFC3339), id)
	if err == nil {
		st.markChangedLocked(id, false)
	}
	return err
}

// SetPinned 置顶/取消置顶
func (st *NotesStore) SetPinned(id string, pinned bool) error {
	return st.setFlag(id, "pinned", pinned)
}

// SetArchived 归档/取消归档
func (st *NotesStore) SetArchived(id string, archived bool) error {
	return st.setFlag(id, "archived", archived)
}

// SetTrashed 软删除/恢复
func (st *NotesStore) SetTrashed(id string, trashed bool) error {
	return st.setFlag(id, "trashed", trashed)
}

func (st *NotesStore) setFlag(id, col string, val bool) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	v := 0
	if val {
		v = 1
	}
	_, err := st.db.Exec(`UPDATE notes SET `+col+`=?, updated_at=? WHERE id=?`,
		v, time.Now().Format(time.RFC3339), id)
	if err == nil {
		st.markChangedLocked(id, false)
	}
	return err
}

// SetKBState 更新笔记的知识库授权状态与 doc_id 映射（一次 UPDATE 原子写入）。
// 状态流转约束（《插件数据推送与隐私保护规范》）：加入（inKB=true）必须先调 RAG 成功后才落库；
// 移出（inKB=false）先清理 RAG 成功后再落库，docID 传空、kbID 保留作下次默认目标记忆。
func (st *NotesStore) SetKBState(id string, inKB bool, kbID, docID string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	v := 0
	if inKB {
		v = 1
	}
	_, err := st.db.Exec(`UPDATE notes SET kb_state=?, kb_id=?, doc_id=?, updated_at=? WHERE id=?`,
		v, kbID, docID, time.Now().Format(time.RFC3339), id)
	if err == nil {
		st.markChangedLocked(id, false)
	}
	return err
}

// KBTrashDocIDs 回收站中已授权笔记的 (kb_id → doc_ids) 映射，
// 供清空回收站前批量清理 RAG 文档与向量（防内容残留）。
// doc_id 可能为空（历史数据）：回退按笔记 ID 推导 notesDocID，与加库/移出同规则，
// 否则这批笔记在清空回收站时永远清理不掉（向量侧对空 doc_id 直接跳过并返回成功）。
func (st *NotesStore) KBTrashDocIDs() (map[string][]string, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	rows, err := st.db.Query(`SELECT id, kb_id, doc_id FROM notes WHERE trashed=1 AND kb_state=1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var id, kbID, docID string
		if err := rows.Scan(&id, &kbID, &docID); err != nil || kbID == "" {
			continue
		}
		if docID == "" {
			docID = notesDocID(id)
		}
		out[kbID] = append(out[kbID], docID)
	}
	return out, rows.Err()
}

// DeleteForever 彻底删除单篇（含 Markdown 镜像）
func (st *NotesStore) DeleteForever(id string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.markChangedLocked(id, true) // 先取版本并入队，再删行（主库侧走 delete）
	if _, err := st.db.Exec(`DELETE FROM notes WHERE id=?`, id); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(st.mdDir, id+".md"))
	st.removeImportArchive(id)
	return nil
}

// EmptyTrash 清空回收站
func (st *NotesStore) EmptyTrash() error {
	st.mu.Lock()
	defer st.mu.Unlock()
	rows, err := st.db.Query(`SELECT id FROM notes WHERE trashed=1`)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		st.markChangedLocked(id, true) // 行此时仍在，先入队再统一删除
	}
	if _, err := st.db.Exec(`DELETE FROM notes WHERE trashed=1`); err != nil {
		return err
	}
	for _, id := range ids {
		_ = os.Remove(filepath.Join(st.mdDir, id+".md"))
		st.removeImportArchive(id)
	}
	return nil
}

// removeImportArchive 清理导入原文件存档（彻底删除笔记时调用，避免存档目录堆积孤儿文件）
func (st *NotesStore) removeImportArchive(id string) {
	_ = os.Remove(st.importOrigPath(id))
	_ = os.Remove(st.importMetaPath(id))
}

// ==================== 待办（Markdown 复选框聚合） ====================

// TodoList 聚合全部未删除/未归档笔记中的复选框项
func (st *NotesStore) TodoList(includeDone bool) ([]*TodoItem, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.todoListLocked(includeDone)
}

func (st *NotesStore) todoListLocked(includeDone bool) ([]*TodoItem, error) {
	rows, err := st.db.Query(`SELECT id, title, content FROM notes WHERE trashed=0 AND archived=0
		ORDER BY pinned DESC, updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*TodoItem
	for rows.Next() {
		var id, title, content string
		if err := rows.Scan(&id, &title, &content); err != nil {
			continue
		}
		ordinal := 0 // 复选框序号按笔记重置（含已完成项，与渲染后的文档顺序一致）
		for i, line := range strings.Split(content, "\n") {
			m := todoLineRe.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			done := strings.EqualFold(m[3], "x")
			text := strings.TrimSpace(m[4])
			itemOrdinal := ordinal
			ordinal++
			if done && !includeDone {
				continue
			}
			out = append(out, &TodoItem{
				NoteID: id, NoteTitle: title, Line: i, Ordinal: itemOrdinal,
				Text: text, Due: todoDueOf(text), Priority: todoPriorityOf(text), Done: done,
			})
		}
	}
	return out, nil
}

// TodoToggle 翻转某篇笔记指定行的复选框状态（未完成 ↔ 已完成）
func (st *NotesStore) TodoToggle(noteID string, line int) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	var content string
	if err := st.db.QueryRow(`SELECT content FROM notes WHERE id=?`, noteID).Scan(&content); err != nil {
		return fmt.Errorf("笔记不存在: %s", noteID)
	}
	lines := strings.Split(content, "\n")
	if line < 0 || line >= len(lines) {
		return fmt.Errorf("行号越界: %d", line)
	}
	m := todoLineRe.FindStringSubmatch(lines[line])
	if m == nil {
		return fmt.Errorf("该行不是待办项")
	}
	mark := "x"
	if strings.EqualFold(m[3], "x") {
		mark = " "
	}
	lines[line] = m[1] + m[2] + " [" + mark + "] " + m[4]
	content = strings.Join(lines, "\n")
	if _, err := st.db.Exec(`UPDATE notes SET content=?, updated_at=? WHERE id=?`,
		content, time.Now().Format(time.RFC3339), noteID); err != nil {
		return err
	}
	if err := st.writeMirror(noteID, content); err != nil {
		return err
	}
	st.markChangedLocked(noteID, false)
	return nil
}

// TodoSetDue 设置/清除某行待办的到期提醒（due 空串=清除）。
// 到期时间以 @YYYY-MM-DD[ HH:MM] token 形式内嵌在待办文本尾部：
// 先剥离行内已有 token，再按需追加新 token，勾选状态等其余部分原样保留
func (st *NotesStore) TodoSetDue(noteID string, line int, due string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	due = strings.TrimSpace(due)
	if due != "" {
		t, err := time.ParseInLocation("2006-01-02 15:04", due, time.Local)
		if err != nil {
			return fmt.Errorf("提醒时间格式应为 YYYY-MM-DD HH:MM: %w", err)
		}
		due = t.Format("2006-01-02 15:04")
	}
	var content string
	if err := st.db.QueryRow(`SELECT content FROM notes WHERE id=?`, noteID).Scan(&content); err != nil {
		return fmt.Errorf("笔记不存在: %s", noteID)
	}
	lines := strings.Split(content, "\n")
	if line < 0 || line >= len(lines) {
		return fmt.Errorf("行号越界: %d", line)
	}
	m := todoLineRe.FindStringSubmatch(lines[line])
	if m == nil {
		return fmt.Errorf("该行不是待办项")
	}
	text := strings.TrimSpace(todoDueRe.ReplaceAllString(m[4], ""))
	if due != "" {
		if text == "" {
			text = "@" + due
		} else {
			text = text + " @" + due
		}
	}
	lines[line] = m[1] + m[2] + " [" + m[3] + "] " + text
	content = strings.Join(lines, "\n")
	if _, err := st.db.Exec(`UPDATE notes SET content=?, updated_at=? WHERE id=?`,
		content, time.Now().Format(time.RFC3339), noteID); err != nil {
		return err
	}
	if err := st.writeMirror(noteID, content); err != nil {
		return err
	}
	st.markChangedLocked(noteID, false)
	return nil
}

// ==================== Markdown 镜像 ====================

// writeMirror 原子写入 Markdown 明文镜像（临时文件 + rename，避免写坏正文）
func (st *NotesStore) writeMirror(id, content string) error {
	tmp := st.MirrorPath(id) + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0644); err != nil {
		return err
	}
	return os.Rename(tmp, st.MirrorPath(id))
}

// syncFromDisk 把 md 目录中库里没有的 md 文件导回库（支持外部丢文件进来）
func (st *NotesStore) syncFromDisk() error {
	entries, err := os.ReadDir(st.mdDir)
	if err != nil {
		return err
	}
	now := time.Now().Format(time.RFC3339)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
		if id == "" {
			continue
		}
		var exists int
		if err := st.db.QueryRow(`SELECT COUNT(1) FROM notes WHERE id=?`, id).Scan(&exists); err != nil || exists > 0 {
			continue
		}
		data, err := os.ReadFile(filepath.Join(st.mdDir, e.Name()))
		if err != nil {
			continue
		}
		content := string(data)
		if _, err := st.db.Exec(`INSERT INTO notes(id,title,content,tags,pinned,archived,trashed,created_at,updated_at)
			VALUES(?,?,?,'',0,0,0,?,?)`, id, deriveTitle(content, id), content, now, now); err == nil {
			st.markChangedLocked(id, false)
		}
	}
	return nil
}

// ==================== 导入文本编码识别 ====================
// 背景：早期版本把非 UTF-8 文件按 UTF-8 强转，非法字节变成 U+FFFD 后被自动保存回库，
// 原文不可逆丢失。现在分三层兜底：
//   1) 导入时按 BOM / UTF-16 NUL 密度 / UTF-8 严格校验 / 候选编码打分 自动识别；
//   2) 原始字节原样存档到 notes/imports/<id>.orig，任何识别错误都能在软件内重新转码；
//   3) 保存时若正文 U+FFFD 占比异常升高，拒绝覆盖，避免再次破坏原文。

const (
	EncAuto    = "auto"
	EncUTF8    = "UTF-8"
	EncUTF16LE = "UTF-16LE"
	EncUTF16BE = "UTF-16BE"
	EncGB18030 = "GB18030"
	EncBig5    = "Big5"
	EncShiftJ  = "Shift_JIS"
	EncEUCKR   = "EUC-KR"
)

// SupportedEncodings 前端「修复乱码」下拉可选的编码（顺序即展示顺序）
var SupportedEncodings = []string{EncAuto, EncUTF8, EncGB18030, EncBig5, EncShiftJ, EncEUCKR, EncUTF16LE, EncUTF16BE}

// encodingByName 按名称取解码器；auto/UTF-16 由调用方特判
func encodingByName(name string) (xencoding.Encoding, bool) {
	switch strings.ToUpper(strings.TrimSpace(name)) {
	case EncGB18030, "GBK", "GB2312", "GB-18030":
		return simplifiedchinese.GB18030, true
	case "BIG5", "BIG-5":
		return traditionalchinese.Big5, true
	case "SHIFT_JIS", "SHIFT-JIS", "SJIS":
		return japanese.ShiftJIS, true
	case "EUC-KR", "EUCKR":
		return korean.EUCKR, true
	}
	return nil, false
}

// textBadStats 统计正文中的 U+FFFD（替换字符）数量、占比（%）与总字符数。
// 占比是判断"这段文本是不是乱码"的唯一可靠信号：正常 Markdown 里几乎不会出现 U+FFFD。
func textBadStats(s string) (bad int, pct float64, total int) {
	total = utf8.RuneCountInString(s)
	if total == 0 {
		return 0, 0, 0
	}
	bad = strings.Count(s, "\uFFFD")
	return bad, float64(bad) * 100 / float64(total), total
}

// commonRuneSet 高频字表：常用简体 + 常用繁体 + 日文假名 + 常用符号。
// 用于判断"哪种编码解出来的文本更像真实行文"——错误解码（如 Big5 字节按 GB18030 解）
// 会均匀撒出几万个生僻汉字，命中率极低，因此这张表在长短文本上都能给出明显区分。
var commonRuneSet = func() map[rune]struct{} {
	const simplified = "的一是了我不人在他有这个上们来到时大地为子中你说生国年着就那和要她出也得里后自以会家可下而过天去能对小多然于心学么之都好看起发当没成只如事把还用第样道想作种开美总从无情己面最女但现前些所同日手又行意动方期它头经长儿回位分爱老因很给名法间知世什两次使身者被高已亲其进此话常与活正感见明问力理点文几定本公特做外孩相西果走将月十实向声车全信重三机工物气每并别真打太新比才便夫再书部水像眼等体却加电主界门利海受听表德少克代员许先口由死安写性马光白或住难望教命花结乐色更拉东神记处让母父应直字场平报友关放至张认接告入笑内英军候民岁往何度山觉路带万男边风解叫任金快原满您请谢钱吃饭喝看听说读写睡起站坐走跑飞鱼鸟猫狗花草木林田火土石云雨雪风冷热暖忙累病医院学校老师同学生朋男女老少公司班工作假周末今明昨早晚午饭晚饭菜肉鱼蛋茶酒糖盐米面油"
	const traditional = "這個們時來為說國著裡後會過對學麼於發當沒還樣種開總無親頭經長兒愛給間與點實聲車機氣並別書體卻電門聽員許寫馬難結樂東記處讓應場報關張認內軍歲覺帶萬邊風滿請謝錢飯聽讀寫覺飛魚鳥貓樹葉熱冷暖醫院師學們兒"
	const kana = "あいうえおかきくけこさしすせそたちつてとなにぬねのはひふへほまみむめもやゆよらりるれろわをんがぎぐげござじずぜぞだぢづでどばびぶべぼぱぴぷぺぽアイウエオカキクケコサシスセソタチツテトナニヌネノハヒフヘホマミムメモヤユヨラリルレロワヲンガギグゲゴザジズゼゾダヂヅデドバビブベボパピプペポ"
	m := make(map[rune]struct{}, 1200)
	for _, s := range []string{simplified, traditional, kana} {
		for _, r := range s {
			m[r] = struct{}{}
		}
	}
	// 中文标点
	for _, r := range "、。，．·；：？！…—～「」『』（）《》〈〉【】〔〕“”‘’" {
		m[r] = struct{}{}
	}
	return m
}()

// textPlausibility 给一段解码结果打分（0~1）：命中高频字表越多越像真实文本。
// x/text 的解码器遇到非法字节不会报错，只会塞 U+FFFD，因此"能解出来"不等于"解对了"，
// 必须按结果文本的可读性反向挑选编码。
func textPlausibility(s string) float64 {
	var good, bad int
	isCommon := func(r rune) bool {
		_, ok := commonRuneSet[r]
		return ok
	}
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			continue
		case r == '\uFFFD':
			bad += 10
		case r < 0x80:
			good++
		case isCommon(r):
			good++
		case r >= 0x3000 && r <= 0x303F: // 中文标点
			good++
		case r >= 0xFF01 && r <= 0xFF5E: // 全角 ASCII
			good++
		case r >= 0xFF61 && r <= 0xFF9F: // 半角片假名：误判后的典型产物
			bad += 4
		case r >= 0x2010 && r <= 0x206F: // 通用标点
			good++
		case unicode.Is(unicode.Han, r): // 生僻汉字（含扩展区）：正常行文占比很低
			bad++
		case unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r):
			bad += 2
		case unicode.Is(unicode.Hangul, r):
			bad += 2
		default:
			bad += 2 // 西里尔/希腊/私用区等
		}
	}
	if good+bad == 0 {
		return 0
	}
	return float64(good) / float64(good+bad)
}

// sniffUTF16 无 BOM 的 UTF-16 探测：ASCII/中文混排时高位字节为 0，奇偶位置的 NUL 分布会明显偏斜
func sniffUTF16(data []byte) string {
	if len(data) < 8 {
		return ""
	}
	var even, odd int
	for i, b := range data {
		if b == 0 {
			if i%2 == 0 {
				even++
			} else {
				odd++
			}
		}
	}
	half := float64(len(data) / 2)
	switch {
	case float64(odd)/half > 0.3 && float64(even)/half < 0.05:
		return EncUTF16LE
	case float64(even)/half > 0.3 && float64(odd)/half < 0.05:
		return EncUTF16BE
	}
	return ""
}

// decodeUTF16 解 UTF-16（自动跳过 BOM）
func decodeUTF16(data []byte, bigEndian bool) (string, error) {
	order := xunicode.LittleEndian
	if bigEndian {
		order = xunicode.BigEndian
	}
	out, err := xunicode.UTF16(order, xunicode.IgnoreBOM).NewDecoder().Bytes(trimUTF16BOM(data))
	return string(out), err
}

func trimUTF16BOM(data []byte) []byte {
	if len(data) >= 2 {
		if (data[0] == 0xFF && data[1] == 0xFE) || (data[0] == 0xFE && data[1] == 0xFF) {
			return data[2:]
		}
	}
	return data
}

// DecodeTextFileEx 识别编码并转成 UTF-8，返回（正文, 编码名, 是否可信）。
// 判定顺序：BOM → 无 BOM UTF-16 启发 → 合法 UTF-8 → 候选编码打分（GB18030 / Big5 / Shift_JIS / EUC-KR）。
// 可信度：最高分 < 0.98 或与次高分差距过小，说明这段字节可能是未收录的编码，
// 前端据此提示用户使用「修复乱码」手动确认（原始字节已存档，随时可重转）。
func DecodeTextFileEx(data []byte) (string, string, bool) {
	// 1) BOM 直接定编码（最可靠）
	switch {
	case len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF:
		return string(data[3:]), EncUTF8, true
	case len(data) >= 2 && data[0] == 0xFF && data[1] == 0xFE:
		if out, err := decodeUTF16(data, false); err == nil {
			return out, EncUTF16LE, true
		}
	case len(data) >= 2 && data[0] == 0xFE && data[1] == 0xFF:
		if out, err := decodeUTF16(data, true); err == nil {
			return out, EncUTF16BE, true
		}
	}
	// 2) 无 BOM 的 UTF-16（Windows 记事本「Unicode」另存偶尔会丢 BOM）
	if enc := sniffUTF16(data); enc != "" {
		out, err := decodeUTF16(data, enc == EncUTF16BE)
		if err == nil && textPlausibility(out) > 0.5 {
			return out, enc, true
		}
	}
	// 3) 本身就是合法 UTF-8（含纯 ASCII）
	if utf8.Valid(data) {
		return string(data), EncUTF8, true
	}
	// 4) 候选编码打分：取最高分；分差足够大才认为可信
	type cand struct {
		name  string
		score float64
		text  string
	}
	var best, second cand
	for _, name := range []string{EncGB18030, EncBig5, EncShiftJ, EncEUCKR} {
		enc, ok := encodingByName(name)
		if !ok {
			continue
		}
		out, err := enc.NewDecoder().Bytes(data)
		if err != nil || len(out) == 0 {
			continue
		}
		c := cand{name: name, score: textPlausibility(string(out)), text: string(out)}
		if c.score > best.score {
			best, second = c, best
		} else if c.score > second.score {
			second = c
		}
	}
	if best.text == "" {
		return strings.ToValidUTF8(string(data), "\uFFFD"), EncUTF8, false
	}
	confident := best.score >= 0.5 && best.score-second.score >= 0.15
	return best.text, best.name, confident
}

// DecodeTextFile 兼容旧调用：只要转码后的正文
func DecodeTextFile(data []byte) string {
	text, _, _ := DecodeTextFileEx(data)
	return text
}

// DecodeBytesWith 按指定编码转码（用于「修复乱码」手动指定）。name 为 auto 时走自动识别。
func DecodeBytesWith(data []byte, name string) (string, string, error) {
	switch strings.ToUpper(strings.TrimSpace(name)) {
	case "", EncAuto:
		text, enc, _ := DecodeTextFileEx(data)
		return text, enc, nil
	case EncUTF8:
		if len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF {
			data = data[3:]
		}
		return strings.ToValidUTF8(string(data), "\uFFFD"), EncUTF8, nil
	case EncUTF16LE:
		out, err := decodeUTF16(data, false)
		return out, EncUTF16LE, err
	case EncUTF16BE:
		out, err := decodeUTF16(data, true)
		return out, EncUTF16BE, err
	}
	enc, ok := encodingByName(name)
	if !ok {
		return "", "", fmt.Errorf("不支持的编码：%s", name)
	}
	out, err := enc.NewDecoder().Bytes(data)
	if err != nil {
		return "", "", err
	}
	return string(out), name, nil
}

// ==================== 乱码逆转（UTF-8 字节被当成 GBK 解码） ====================
// 混编码文件（GBK 小说里粘进了 UTF-8 段落）无法靠"换一种编码整体重解"修好：
// 换编码会把原本正确的那部分一起弄坏。但这类乱码是可逆的——
// 乱码字符按 GBK 编码回去，得到的正是原始 UTF-8 字节，再按 UTF-8 解一次就还原了。
// 因此按「行 → 连续可解片段」局部逆转，正常文字原样保留，不需要原始文件。

var (
	gbkEncoder     = simplifiedchinese.GBK.NewEncoder()
	gb18030Encoder = simplifiedchinese.GB18030.NewEncoder()
)

// gbkRuneCache 单字符 GBK/GB18030 字节缓存（乱码字符集合有限，逐字编码的开销被摊薄）。
// 优先 GBK（能还原 CP936 解码时的 0x80 等单字节映射），GBK 编不出的字符再退 GB18030
// （GBK 超集，覆盖 x/text 解码表里的全部映射，保证乱码一定能原路编回去）。
var gbkRuneCache = struct {
	sync.Mutex
	m map[rune][]byte
}{m: map[rune][]byte{}}

func gbkBytesOf(r rune) ([]byte, bool) {
	// U+FFFD 是原文件里已被替换掉的坏字节，无法还原；当作断点，让后续字节重新对齐
	if r < 0x80 {
		return []byte{byte(r)}, true
	}
	if r == '\uFFFD' {
		return nil, false
	}
	gbkRuneCache.Lock()
	defer gbkRuneCache.Unlock()
	if b, ok := gbkRuneCache.m[r]; ok {
		return b, b != nil
	}
	b, err := gbkEncoder.Bytes([]byte(string(r)))
	if err != nil {
		b, err = gb18030Encoder.Bytes([]byte(string(r)))
	}
	if err != nil {
		gbkRuneCache.m[r] = nil
		return nil, false
	}
	gbkRuneCache.m[r] = b
	return b, true
}

// utf8Extendable 判断 b 是否仍是"可扩展为合法 UTF-8"的前缀（允许结尾缺字节）
func utf8Extendable(b []byte) bool {
	for i := 0; i < len(b); {
		if b[i] < 0x80 {
			i++
			continue
		}
		var need int
		switch {
		case b[i]&0xE0 == 0xC0:
			need = 2
		case b[i]&0xF0 == 0xE0:
			need = 3
		case b[i]&0xF8 == 0xF0:
			need = 4
		default:
			return false
		}
		for k := 1; k < need; k++ {
			if i+k >= len(b) {
				return true // 前缀未完成，仍可能补全
			}
			if b[i+k]&0xC0 != 0x80 {
				return false
			}
		}
		i += need
	}
	return true
}

// validUTF8PrefixLen 返回 b 中最长的、以完整字符结尾的合法 UTF-8 前缀长度
func validUTF8PrefixLen(b []byte) int {
	i, last := 0, 0
	for i < len(b) {
		if b[i] < 0x80 {
			i++
			last = i
			continue
		}
		r, size := utf8.DecodeRune(b[i:])
		if r == utf8.RuneError && size <= 1 {
			break
		}
		i += size
		last = i
	}
	return last
}

// looksLikeMojibakeFix 判断 candidate 是否确实比原文更像真实行文，且符合"UTF-8 被当 GBK 解"的特征。
// 高频字表只覆盖常用字（正常行文本身得分也只有 0.5~0.8），因此判据以结构性证据为主：
// 真乱码的中文必然是 3 字节 UTF-8 序列，而 GBK 字节"碰巧"拼出来的多是 2 字节序列。
func looksLikeMojibakeFix(orig, cand string) bool {
	before := textPlausibility(orig)
	if before >= 0.5 { // 原文本身可读，不动
		return false
	}
	after := textPlausibility(cand)
	if after <= before+0.15 {
		return false
	}
	cjk, triple := 0, 0
	for _, r := range cand {
		if unicode.Is(unicode.Han, r) || (r >= 0x3000 && r <= 0x303F) {
			cjk++
			if r >= 0x800 {
				triple++
			}
		}
	}
	return cjk >= 2 && float64(triple) >= float64(cjk)*0.8
}

// demojibakeLine 逆转单行内的乱码片段，返回修复后的行与被修复的片段数
func demojibakeLine(line string) (string, int) {
	runes := make([]rune, 0, len(line))
	bytesOf := make([][]byte, 0, len(line))
	for _, r := range line {
		runes = append(runes, r)
		if b, ok := gbkBytesOf(r); ok {
			bytesOf = append(bytesOf, b)
		} else {
			bytesOf = append(bytesOf, nil)
		}
	}
	var out strings.Builder
	out.Grow(len(line))
	fixed := 0
	for i := 0; i < len(runes); {
		if len(bytesOf[i]) < 2 { // 只从多字节字符起跳，ASCII 原样保留
			out.WriteRune(runes[i])
			i++
			continue
		}
		buf := make([]byte, 0, 96)
		j := i
		for j < len(runes) && bytesOf[j] != nil && j-i < 512 {
			next := append(buf, bytesOf[j]...)
			if !utf8Extendable(next) {
				break
			}
			buf = next
			j++
		}
		// 乱码是 2 字节一组被解出来的，字符边界和 UTF-8 字节边界并不重合：
		// 取最长的"既是字符边界、又是 UTF-8 字符边界"的位置作为可替换片段
		acc, k := 0, i
		bestAcc, bestK := 0, i
		for k < j {
			acc += len(bytesOf[k])
			k++
			if validUTF8PrefixLen(buf[:acc]) == acc {
				bestAcc, bestK = acc, k
			}
		}
		if bestAcc < 6 { // 不足 2 个汉字，放弃（避免误判和碎替换）
			out.WriteRune(runes[i])
			i++
			continue
		}
		cand := string(buf[:bestAcc])
		if looksLikeMojibakeFix(string(runes[i:bestK]), cand) {
			out.WriteString(cand)
			fixed++
			i = bestK
			continue
		}
		out.WriteRune(runes[i])
		i++
	}
	return out.String(), fixed
}

// DemojibakeText 逆转整篇正文中的"UTF-8 被当成 GBK 解码"乱码，返回新正文与被修复的片段数。
// 逐行处理：正常行（可读性达标）直接跳过，只对疑似乱码行做局部逆转。
func DemojibakeText(s string) (string, int) {
	if s == "" {
		return s, 0
	}
	lines := strings.Split(s, "\n")
	total := 0
	for i, ln := range lines {
		if len(ln) < 3 || textPlausibility(ln) >= 0.9 {
			continue
		}
		if out, n := demojibakeLine(ln); n > 0 {
			lines[i] = out
			total += n
		}
	}
	if total == 0 {
		return s, 0
	}
	return strings.Join(lines, "\n"), total
}

// hasMojibakeSignal 快速判断正文里是否可能出现"UTF-8 被当 GBK 解"的乱码
// （只做一次字符扫描，避免每篇笔记都跑全量逆转）
func hasMojibakeSignal(s string) bool {
	return strings.ContainsAny(s, "锛銆鎸鐨鏄鎬鑳缁鏋妯潡绫閿欐€鍔鏂浠涓鍑嗗垯瀵昏抗")
}

// ==================== 导入原始存档与重新转码 ====================
// 导入时把原文件字节原样存到 notes/imports/<note_id>.orig，并在 <note_id>.json 里记录
// 文件名 / 检测到的编码 / 是否可信。这样即使识别错了（或遇到未收录的编码），
// 用户也能在软件内换一种编码重新转码，不必回到原始文件重新导入一次。

// ImportInfo 导入存档信息（给前端「修复乱码」面板用）
type ImportInfo struct {
	NoteID      string  `json:"note_id"`
	HasOriginal bool    `json:"has_original"`
	Filename    string  `json:"filename"`
	Encoding    string  `json:"encoding"`
	Confident   bool    `json:"confident"`
	Size        int64   `json:"size"`
	Chars       int     `json:"chars"`
	Bad         int     `json:"bad"`
	BadRatio    float64 `json:"bad_ratio"` // 当前正文 U+FFFD 占比（%）
	Mojibake    bool    `json:"mojibake"`  // 正文疑似"UTF-8 被当 GBK 解"的乱码，可就地逆转
}

// importMeta 存档侧写文件（<id>.json）结构
type importMeta struct {
	Filename  string `json:"filename"`
	Encoding  string `json:"encoding"`
	Confident bool   `json:"confident"`
	Size      int64  `json:"size"`
	SavedAt   string `json:"saved_at"`
}

func (st *NotesStore) importOrigPath(id string) string {
	return filepath.Join(st.importsDir, id+".orig")
}
func (st *NotesStore) importMetaPath(id string) string {
	return filepath.Join(st.importsDir, id+".json")
}

func (st *NotesStore) readImportMeta(id string) (importMeta, bool) {
	var m importMeta
	b, err := os.ReadFile(st.importMetaPath(id))
	if err != nil || json.Unmarshal(b, &m) != nil {
		return m, false
	}
	return m, true
}

// notesBackupMinBytes 导入前额外备份原文件的阈值（2MB）：超大文件先在
// notes/backups/ 留一份原样副本，再解析入库，解析失败或识别错误都不会丢数据。
const notesBackupMinBytes = 2 << 20

// BackupImport 把导入的原文件原样复制到 notes/backups/ 并返回落盘路径（"先备份、再导入"）。
// 与按 note_id 的重新转码存档（ArchiveImport）相互独立：后者在笔记创建后才写入，
// 这里在解析之前就落盘，即使导入中途失败原始文件也还在。
func (st *NotesStore) BackupImport(filename string, data []byte) (string, error) {
	if len(data) == 0 {
		return "", fmt.Errorf("原始文件为空，未备份")
	}
	base := safeFilename(strings.TrimSuffix(filename, filepath.Ext(filename)))
	if base == "" {
		base = "import"
	}
	name := fmt.Sprintf("%s-%s%s", base, time.Now().Format("20060102-150405.000000000"), filepath.Ext(filename))
	p := filepath.Join(st.backupsDir, name)
	if err := os.WriteFile(p, data, 0644); err != nil {
		return "", err
	}
	return p, nil
}

// ArchiveImport 存档导入原文件字节与编码元信息（失败不回滚笔记，仅记录日志由调用方处理）
func (st *NotesStore) ArchiveImport(id string, data []byte, filename, encoding string, confident bool) error {
	if id == "" || len(data) == 0 {
		return fmt.Errorf("原始文件为空，未存档")
	}
	if err := os.WriteFile(st.importOrigPath(id), data, 0644); err != nil {
		return err
	}
	meta := importMeta{
		Filename:  filename,
		Encoding:  encoding,
		Confident: confident,
		Size:      int64(len(data)),
		SavedAt:   time.Now().Format(time.RFC3339),
	}
	b, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	return os.WriteFile(st.importMetaPath(id), b, 0644)
}

// ImportInfo 读取某篇笔记的导入存档信息与当前正文的乱码占比
func (st *NotesStore) ImportInfo(id string) (*ImportInfo, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	info := &ImportInfo{NoteID: id}
	if m, ok := st.readImportMeta(id); ok {
		info.Filename, info.Encoding, info.Confident, info.Size = m.Filename, m.Encoding, m.Confident, m.Size
	}
	if fi, err := os.Stat(st.importOrigPath(id)); err == nil {
		info.HasOriginal = true
		if info.Size == 0 {
			info.Size = fi.Size()
		}
	}
	var content string
	if err := st.db.QueryRow(`SELECT content FROM notes WHERE id=?`, id).Scan(&content); err == nil {
		info.Bad, info.BadRatio, info.Chars = textBadStats(content)
		info.Mojibake = hasMojibakeSignal(content)
	}
	return info, nil
}

// FixMojibake 就地逆转"UTF-8 字节被当成 GBK 解码"的乱码（不需要原文件存档）。
// 混编码文件换任何单一编码都解不对，只能按片段逆转；正常文字保持原样。
func (st *NotesStore) FixMojibake(id string) (map[string]interface{}, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	var content string
	if err := st.db.QueryRow(`SELECT content FROM notes WHERE id=?`, id).Scan(&content); err != nil {
		return nil, fmt.Errorf("笔记不存在: %s", id)
	}
	fixed, n := DemojibakeText(content)
	res := map[string]interface{}{
		"changed":    n,
		"chars":      utf8.RuneCountInString(content),
		"bad_before": strings.Count(content, "\uFFFD"),
	}
	if n == 0 {
		return res, nil
	}
	if _, err := st.db.Exec(`UPDATE notes SET content=?, updated_at=? WHERE id=?`,
		fixed, time.Now().Format(time.RFC3339), id); err != nil {
		return nil, err
	}
	if err := st.writeMirror(id, fixed); err != nil {
		return nil, err
	}
	st.markChangedLocked(id, false)
	res["bad_after"] = strings.Count(fixed, "\uFFFD")
	res["chars"] = utf8.RuneCountInString(fixed)
	return res, nil
}

// DecodePreview 用指定编码重新解码存档原文件，只返回预览片段与统计（不落库）
type DecodePreview struct {
	Encoding string  `json:"encoding"`
	Preview  string  `json:"preview"`
	Chars    int     `json:"chars"`
	Bad      int     `json:"bad"`
	BadRatio float64 `json:"bad_ratio"`
}

// PreviewImportDecode 预览重新转码结果（前 1200 字），供用户确认哪种编码可读
func (st *NotesStore) PreviewImportDecode(id, encoding string) (*DecodePreview, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	orig, err := os.ReadFile(st.importOrigPath(id))
	if err != nil {
		return nil, fmt.Errorf("该笔记没有导入原文件存档，无法重新转码")
	}
	text, used, err := DecodeBytesWith(orig, encoding)
	if err != nil {
		return nil, err
	}
	bad, pct, total := textBadStats(text)
	runes := []rune(text)
	if len(runes) > 1200 {
		runes = runes[:1200]
	}
	return &DecodePreview{
		Encoding: used,
		Preview:  string(runes),
		Chars:    total,
		Bad:      bad,
		BadRatio: pct,
	}, nil
}

// RepairImportEncoding 用指定编码重新转码存档原文件并覆盖正文与 Markdown 镜像。
// 返回修复前后的乱码统计；标题保持用户当前设置（乱码标题则按新正文重新推导）。
func (st *NotesStore) RepairImportEncoding(id, encoding string) (map[string]interface{}, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	orig, err := os.ReadFile(st.importOrigPath(id))
	if err != nil {
		return nil, fmt.Errorf("该笔记没有导入原文件存档，无法重新转码")
	}
	var oldTitle, oldContent string
	if err := st.db.QueryRow(`SELECT title, content FROM notes WHERE id=?`, id).
		Scan(&oldTitle, &oldContent); err != nil {
		return nil, fmt.Errorf("笔记不存在: %s", id)
	}
	text, used, err := DecodeBytesWith(orig, encoding)
	if err != nil {
		return nil, err
	}
	oldBad, _, _ := textBadStats(oldContent)
	newBad, newPct, total := textBadStats(text)
	meta, hasMeta := st.readImportMeta(id)
	title := oldTitle
	if strings.TrimSpace(title) == "" || title == "未命名笔记" || strings.Contains(title, "\uFFFD") {
		fallback := strings.TrimSuffix(meta.Filename, filepath.Ext(meta.Filename))
		title = deriveTitle(text, fallback)
	}
	if _, err := st.db.Exec(`UPDATE notes SET title=?, content=?, updated_at=? WHERE id=?`,
		title, text, time.Now().Format(time.RFC3339), id); err != nil {
		return nil, err
	}
	if err := st.writeMirror(id, text); err != nil {
		return nil, err
	}
	st.markChangedLocked(id, false)
	// 记录本次生效的编码，下次打开可直接显示
	meta.Encoding, meta.Confident, meta.Size = used, true, int64(len(orig))
	if hasMeta {
		if b, err := json.Marshal(meta); err == nil {
			_ = os.WriteFile(st.importMetaPath(id), b, 0644)
		}
	}
	return map[string]interface{}{
		"id": id, "title": title, "encoding": used,
		"chars": total, "old_bad": oldBad, "new_bad": newBad, "bad_ratio": newPct,
	}, nil
}

// MarkdownText 生成可导出的 Markdown 文本（正文未含一级标题时补上标题）
func MarkdownText(title, content string) string {
	body := strings.TrimSpace(content)
	if strings.HasPrefix(body, "#") {
		return content
	}
	if body == "" {
		return "# " + title + "\n"
	}
	return "# " + title + "\n\n" + content
}

// ==================== 媒体（图片 / 视频） ====================
// 媒体文件落在 notes/media/ 下，正文以 media/<文件名> 相对引用；
// 由插件窗口的 AssetServer 经 /media/ 路由流式提供（支持 Range，视频可拖动进度）。

// SaveMedia 保存媒体字节到 media 目录，返回正文引用串（media/<文件名>）
func (st *NotesStore) SaveMedia(filename string, data []byte) (string, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(data) == 0 {
		return "", fmt.Errorf("媒体内容为空")
	}
	name := newMediaName(safeMediaExt(filename))
	if err := os.WriteFile(filepath.Join(st.mediaDir, name), data, 0644); err != nil {
		return "", err
	}
	return "media/" + name, nil
}

// ImportMediaFile 把磁盘上的媒体文件复制进 media 目录，返回正文引用串
func (st *NotesStore) ImportMediaFile(srcPath string) (string, error) {
	srcPath = strings.TrimSpace(srcPath)
	if srcPath == "" {
		return "", fmt.Errorf("文件路径为空")
	}
	data, err := os.ReadFile(srcPath)
	if err != nil {
		return "", err
	}
	return st.SaveMedia(filepath.Base(srcPath), data)
}

// GCMedia 清理不再被任何笔记引用的媒体文件（永久删除 / 清空回收站后调用）。
// 仅删除修改时间早于 5 分钟的文件，避免误删"刚插入、正文尚未落库"的媒体。
func (st *NotesStore) GCMedia() int {
	st.mu.Lock()
	defer st.mu.Unlock()
	used := map[string]struct{}{}
	rows, err := st.db.Query(`SELECT content FROM notes`)
	if err != nil {
		return 0
	}
	for rows.Next() {
		var c string
		if rows.Scan(&c) != nil {
			continue
		}
		for _, m := range mediaRefRe.FindAllStringSubmatch(c, -1) {
			used[m[1]] = struct{}{}
		}
	}
	rows.Close()
	entries, err := os.ReadDir(st.mediaDir)
	if err != nil {
		return 0
	}
	cutoff := time.Now().Add(-5 * time.Minute)
	removed := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if _, ok := used[name]; ok {
			continue
		}
		info, err := e.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		if os.Remove(filepath.Join(st.mediaDir, name)) == nil {
			removed++
		}
	}
	return removed
}

// ==================== 工具 ====================

// newMediaName 生成媒体文件名：时间戳 + 4 字节随机 + 扩展名
func newMediaName(ext string) string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return time.Now().Format("20060102150405") + "-" + hex.EncodeToString(b) + ext
}

// newNoteID 生成笔记 ID：可读且不冲突（即无扩展名的媒体名变体）
func newNoteID() string {
	return newMediaName("")
}

// safeMediaExt 归一化媒体扩展名（仅保留小写字母/数字，兜底 .bin）
func safeMediaExt(filename string) string {
	ext := strings.ToLower(filepath.Ext(filename))
	if len(ext) < 2 || len(ext) > 6 {
		return ".bin"
	}
	for _, r := range ext[1:] {
		if !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') {
			return ".bin"
		}
	}
	return ext
}

// escapeLike 转义 LIKE 通配符（配合 ESCAPE '\' 使用）
func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}

// normalizeTags 归一化标签：支持中英文逗号/顿号/空格分隔，去重后逗号连接
func normalizeTags(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == '、' || r == ' ' || r == '\t' || r == ';' || r == '；'
	})
	seen := map[string]struct{}{}
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if _, ok := seen[f]; ok {
			continue
		}
		seen[f] = struct{}{}
		out = append(out, f)
	}
	return strings.Join(out, ",")
}

// makeExcerpt 生成列表摘要：去掉常见 Markdown 记号，截断到 n 个字符
func makeExcerpt(content string, n int) string {
	var sb strings.Builder
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "```") {
			continue
		}
		line = strings.TrimLeft(line, "#>-*+ \t")
		line = strings.ReplaceAll(line, "`", "")
		line = strings.ReplaceAll(line, "**", "")
		line = strings.ReplaceAll(line, "*", "")
		if line == "" {
			continue
		}
		sb.WriteString(line)
		sb.WriteString(" ")
		if len([]rune(sb.String())) >= n {
			break
		}
	}
	r := []rune(strings.TrimSpace(sb.String()))
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}

// importTitle 导入时的标题：优先用文件名（用户对导入文件的命名最直观），
// 文件名不像标题（纯数字/符号）时退回正文第一条有意义的文字。
func importTitle(content, filename string) string {
	stem := strings.TrimSuffix(filename, filepath.Ext(filename))
	if t := cleanTitleText(stem); t != "" && hasLetterRune(t) {
		return t
	}
	return deriveTitle(content, "")
}

// deriveTitle 从正文推导标题：跳过 "====" / "----" 这类纯符号分隔行，取第一条有文字的行
func deriveTitle(content, fallback string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		line = strings.TrimLeft(line, "# \t")
		t := cleanTitleText(line)
		// 小说 txt 常以 ==== / ---- 分隔线开头，纯符号行不是标题
		if !hasLetterRune(t) {
			continue
		}
		return t
	}
	if fallback == "" {
		return "未命名笔记"
	}
	return fallback
}

// cleanTitleText 去空白并截到 40 个字符（标题过长在列表里会撑破卡片）
func cleanTitleText(s string) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > 40 {
		r = r[:40]
	}
	return strings.TrimSpace(string(r))
}

// hasLetterRune 是否至少有一个文字字符（汉字/字母；纯数字与符号不算标题）
func hasLetterRune(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

// safeFilename 生成安全文件名（去非法字符）
func safeFilename(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "未命名笔记"
	}
	repl := strings.NewReplacer(`\`, "_", `/`, "_", ":", "_", "*", "_", "?", "_",
		`"`, "_", "<", "_", ">", "_", "|", "_")
	name = repl.Replace(name)
	r := []rune(name)
	if len(r) > 60 {
		r = r[:60]
	}
	return string(r)
}
