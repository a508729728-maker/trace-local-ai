package search

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// chunk_store.go 主索引切片正文库（file_chunks / file_chunks_fts）。
//
// 设计要点（大文件流水线 P0 §3.1）：
//   - 与向量索引共用 (file_id, chunk_index) 作为唯一定位键，实现「文本切片 ↔ 同页图片 /
//     同时段音视频帧向量」的原子绑定：page_num / ts_start_ms / ts_end_ms 挂在同一行上；
//   - FTS5 使用外内容表（content='file_chunks'），由触发器维护索引，避免两套写入逻辑漂移；
//   - 写操作复用 FTSIndex 的单写连接 + mu 串行化，不新开数据库文件与连接池。
//
// text_seg 列的必要性：unicode61 分词器把一段连续中文当作**单个 token**
// （"一名从荒野成长的少年" 只有一个 token），直接索引原文会导致句中关键词
// （"荒野"）永远搜不到。因此写入时用 jieba 分词结果（空格分隔）单独建索引，
// 原文仍保存在 text 列用于回填展示。

const (
	// chunkUpsertBatchSize 单事务写入的切片数上限（SQLite 单写入者，批量摊薄 fsync）
	chunkUpsertBatchSize = 500
	// chunkSearchDefaultLimit 未指定条数时的默认返回数
	chunkSearchDefaultLimit = 20
	// chunkSearchMaxLimit 单次检索返回上限（防止大查询拖垮检索主线程）
	chunkSearchMaxLimit = 200
	// chunkSourceDefault 未标注来源时的默认值
	chunkSourceDefault = "text"
)

// ErrEmptyChunkFileID 切片写入/删除时文件标识为空。
var ErrEmptyChunkFileID = errors.New("chunk store: file id is empty")

// chunkTableDDL 切片表、FTS5 外内容表与同步触发器（逐条执行，便于定位失败语句）。
var chunkTableDDL = []string{
	`CREATE TABLE IF NOT EXISTS file_chunks (
		file_id     TEXT    NOT NULL,
		chunk_index INTEGER NOT NULL,
		text        TEXT    NOT NULL DEFAULT '',
		text_seg    TEXT    NOT NULL DEFAULT '',
		page_num    INTEGER NOT NULL DEFAULT 0,
		ts_start_ms INTEGER NOT NULL DEFAULT 0,
		ts_end_ms   INTEGER NOT NULL DEFAULT 0,
		source      TEXT    NOT NULL DEFAULT 'text',
		updated_at  INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (file_id, chunk_index)
	)`,
	`CREATE VIRTUAL TABLE IF NOT EXISTS file_chunks_fts USING fts5(
		text_seg,
		content='file_chunks',
		content_rowid='rowid',
		tokenize='unicode61'
	)`,
	`CREATE TRIGGER IF NOT EXISTS file_chunks_ai AFTER INSERT ON file_chunks BEGIN
		INSERT INTO file_chunks_fts(rowid, text_seg) VALUES (new.rowid, new.text_seg);
	END`,
	`CREATE TRIGGER IF NOT EXISTS file_chunks_ad AFTER DELETE ON file_chunks BEGIN
		INSERT INTO file_chunks_fts(file_chunks_fts, rowid, text_seg) VALUES ('delete', old.rowid, old.text_seg);
	END`,
	`CREATE TRIGGER IF NOT EXISTS file_chunks_au AFTER UPDATE ON file_chunks BEGIN
		INSERT INTO file_chunks_fts(file_chunks_fts, rowid, text_seg) VALUES ('delete', old.rowid, old.text_seg);
		INSERT INTO file_chunks_fts(rowid, text_seg) VALUES (new.rowid, new.text_seg);
	END`,
}

// createChunkTables 创建切片正文库（由 createTables 在 FTSIndex 初始化时调用）。
func (idx *FTSIndex) createChunkTables() error {
	for _, stmt := range chunkTableDDL {
		if _, err := idx.writeDB.Exec(stmt); err != nil {
			return fmt.Errorf("exec chunk ddl: %w", err)
		}
	}
	return idx.rebuildChunkFTSIfNeeded()
}

// rebuildChunkFTSIfNeeded 外内容表首次与内容表对账：
// file_chunks 已有数据但 FTS 为空（如升级前写入、FTS 表刚创建）时重建一次索引，
// 避免历史切片永久搜不到。FTS 已有数据则直接跳过，不做全量重建。
func (idx *FTSIndex) rebuildChunkFTSIfNeeded() error {
	var ftsRows, chunkRows int
	if err := idx.writeDB.QueryRow(`SELECT COUNT(*) FROM file_chunks_fts`).Scan(&ftsRows); err != nil {
		return fmt.Errorf("count file_chunks_fts: %w", err)
	}
	if ftsRows > 0 {
		return nil
	}
	if err := idx.writeDB.QueryRow(`SELECT COUNT(*) FROM file_chunks`).Scan(&chunkRows); err != nil {
		return fmt.Errorf("count file_chunks: %w", err)
	}
	if chunkRows == 0 {
		return nil
	}
	if _, err := idx.writeDB.Exec(`INSERT INTO file_chunks_fts(file_chunks_fts) VALUES('rebuild')`); err != nil {
		return fmt.Errorf("rebuild file_chunks_fts: %w", err)
	}
	return nil
}

// UpsertChunks 写入/覆盖单个文件的切片（500 条/事务批量提交），返回实际写入条数。
// chunks 中 ChunkIndex 为负数的条目视为无效并跳过（不影响同批其它切片）；
// 同批内重复的 ChunkIndex 后写覆盖先写。
func (idx *FTSIndex) UpsertChunks(fileID string, chunks []model.ChunkRecord) (int, error) {
	if strings.TrimSpace(fileID) == "" {
		return 0, ErrEmptyChunkFileID
	}
	if len(chunks) == 0 {
		return 0, nil
	}

	idx.mu.Lock()
	defer idx.mu.Unlock()

	now := time.Now().UnixMilli()
	written := 0
	for start := 0; start < len(chunks); start += chunkUpsertBatchSize {
		end := min(start+chunkUpsertBatchSize, len(chunks))
		n, err := idx.upsertChunkBatch(fileID, chunks[start:end], now)
		written += n
		if err != nil {
			return written, err
		}
	}
	return written, nil
}

// upsertChunkBatch 单事务写入一批切片。
//
// 不用 INSERT OR REPLACE：REPLACE 因主键冲突删除旧行时，SQLite 默认不触发
// AFTER DELETE 触发器（需 recursive_triggers=ON），会导致 file_chunks_fts
// 残留旧切片文本。这里显式 DELETE + INSERT，触发器行为确定。
func (idx *FTSIndex) upsertChunkBatch(fileID string, chunks []model.ChunkRecord, now int64) (int, error) {
	tx, err := idx.writeDB.Begin()
	if err != nil {
		return 0, fmt.Errorf("begin chunk tx: %w", err)
	}
	defer tx.Rollback()

	delStmt, err := tx.Prepare(`DELETE FROM file_chunks WHERE file_id = ? AND chunk_index = ?`)
	if err != nil {
		return 0, fmt.Errorf("prepare chunk delete: %w", err)
	}
	defer delStmt.Close()

	insStmt, err := tx.Prepare(`INSERT INTO file_chunks
		(file_id, chunk_index, text, text_seg, page_num, ts_start_ms, ts_end_ms, source, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return 0, fmt.Errorf("prepare chunk insert: %w", err)
	}
	defer insStmt.Close()

	written := 0
	for _, c := range chunks {
		if c.ChunkIndex < 0 {
			continue
		}
		if _, err := delStmt.Exec(fileID, c.ChunkIndex); err != nil {
			return written, fmt.Errorf("delete chunk %d: %w", c.ChunkIndex, err)
		}
		if _, err := insStmt.Exec(
			fileID, c.ChunkIndex, c.Text, chunkIndexText(c.Text),
			c.PageNum, c.TSStartMs, c.TSEndMs, chunkSource(c.Source), now,
		); err != nil {
			return written, fmt.Errorf("insert chunk %d: %w", c.ChunkIndex, err)
		}
		written++
	}

	if err := tx.Commit(); err != nil {
		return written, fmt.Errorf("commit chunk tx: %w", err)
	}
	return written, nil
}

// GetChunks 按 (fileID, chunkIndex) 点查切片（检索命中后回填正文用），按 chunk_index 升序返回。
// indexes 为空直接返回 nil，避免退化成整文件全表扫描。
func (idx *FTSIndex) GetChunks(fileID string, indexes []int) ([]model.ChunkRecord, error) {
	if strings.TrimSpace(fileID) == "" || len(indexes) == 0 {
		return nil, nil
	}

	placeholders := make([]string, len(indexes))
	args := make([]interface{}, 0, len(indexes)+1)
	args = append(args, fileID)
	for i, n := range indexes {
		placeholders[i] = "?"
		args = append(args, n)
	}

	query := `SELECT file_id, chunk_index, text, page_num, ts_start_ms, ts_end_ms, source, updated_at
		FROM file_chunks
		WHERE file_id = ? AND chunk_index IN (` + strings.Join(placeholders, ",") + `)
		ORDER BY chunk_index`

	rows, err := idx.readDB.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("get chunks: %w", err)
	}
	defer rows.Close()

	records := make([]model.ChunkRecord, 0, len(indexes))
	for rows.Next() {
		var rec model.ChunkRecord
		if err := rows.Scan(
			&rec.FileID, &rec.ChunkIndex, &rec.Text, &rec.PageNum,
			&rec.TSStartMs, &rec.TSEndMs, &rec.Source, &rec.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan chunk: %w", err)
		}
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate chunks: %w", err)
	}
	return records, nil
}

// SearchChunks 按 FTS5 BM25 检索切片正文（关键词通道），Score 越大越相关。
// 查询复用 buildFTSQuery：中文按 jieba 词语级前缀匹配，非中文按 AND 前缀匹配。
func (idx *FTSIndex) SearchChunks(query string, limit int) ([]model.ChunkHit, error) {
	ftsQuery := buildFTSQuery(query)
	if ftsQuery == "" {
		return nil, nil
	}
	limit = chunkSearchLimit(limit)

	rows, err := idx.readDB.Query(`
		SELECT c.file_id, c.chunk_index, c.text, c.page_num, c.ts_start_ms, c.ts_end_ms,
		       c.source, c.updated_at, -bm25(file_chunks_fts) AS score
		FROM file_chunks_fts
		JOIN file_chunks c ON c.rowid = file_chunks_fts.rowid
		WHERE file_chunks_fts MATCH ?
		ORDER BY bm25(file_chunks_fts)
		LIMIT ?`, ftsQuery, limit)
	if err != nil {
		return nil, fmt.Errorf("search chunks: %w", err)
	}
	return scanChunkHits(rows, limit)
}

// SearchChunksInFile 在单个文件范围内按 FTS5 BM25 检索切片（检索回填专用）。
//
// 与 SearchChunks 的差别：先按 file_id 锁定再排序，避免同批其它文件占满全局名额，
// 导致「命中的文件取不到自己的正文」。
func (idx *FTSIndex) SearchChunksInFile(fileID, query string, limit int) ([]model.ChunkHit, error) {
	if strings.TrimSpace(fileID) == "" {
		return nil, nil
	}
	ftsQuery := buildFTSQuery(query)
	if ftsQuery == "" {
		return nil, nil
	}
	limit = chunkSearchLimit(limit)

	rows, err := idx.readDB.Query(`
		SELECT c.file_id, c.chunk_index, c.text, c.page_num, c.ts_start_ms, c.ts_end_ms,
		       c.source, c.updated_at, -bm25(file_chunks_fts) AS score
		FROM file_chunks_fts
		JOIN file_chunks c ON c.rowid = file_chunks_fts.rowid
		WHERE file_chunks_fts MATCH ? AND c.file_id = ?
		ORDER BY bm25(file_chunks_fts)
		LIMIT ?`, ftsQuery, fileID, limit)
	if err != nil {
		return nil, fmt.Errorf("search chunks in file: %w", err)
	}
	return scanChunkHits(rows, limit)
}

// chunkSearchLimit 归一化检索条数（默认 20，上限 200）。
func chunkSearchLimit(limit int) int {
	if limit <= 0 {
		return chunkSearchDefaultLimit
	}
	if limit > chunkSearchMaxLimit {
		return chunkSearchMaxLimit
	}
	return limit
}

// scanChunkHits 读取并关闭切片命中结果集。
func scanChunkHits(rows *sql.Rows, capacity int) ([]model.ChunkHit, error) {
	defer rows.Close()

	hits := make([]model.ChunkHit, 0, capacity)
	for rows.Next() {
		var hit model.ChunkHit
		if err := rows.Scan(
			&hit.FileID, &hit.ChunkIndex, &hit.Text, &hit.PageNum,
			&hit.TSStartMs, &hit.TSEndMs, &hit.Source, &hit.UpdatedAt, &hit.Score,
		); err != nil {
			return nil, fmt.Errorf("scan chunk hit: %w", err)
		}
		hits = append(hits, hit)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate chunk hits: %w", err)
	}
	return hits, nil
}

// DeleteChunksByFile 删除单个文件的全部切片（触发器同步清理 FTS）。
func (idx *FTSIndex) DeleteChunksByFile(fileID string) error {
	if strings.TrimSpace(fileID) == "" {
		return ErrEmptyChunkFileID
	}

	idx.mu.Lock()
	defer idx.mu.Unlock()

	if _, err := idx.writeDB.Exec(`DELETE FROM file_chunks WHERE file_id = ?`, fileID); err != nil {
		return fmt.Errorf("delete chunks by file: %w", err)
	}
	return nil
}

// ChunkCount 返回 file_chunks 全表条数（切片正文回灌对账用）。
// 仅在启动对账时调用一次，切片库规模数千级，全表 COUNT 开销可忽略。
func (idx *FTSIndex) ChunkCount() (int64, error) {
	var count int64
	err := idx.readDB.QueryRow(`SELECT COUNT(*) FROM file_chunks`).Scan(&count)
	return count, err
}

// chunkIndexText 生成 FTS 索引用的分词文本。
// 分词结果为空（纯标点/空白）时回退原文，保证至少可按原文 token 检索。
func chunkIndexText(text string) string {
	seg := strings.TrimSpace(TokenizeChinese(text))
	if seg != "" {
		return seg
	}
	return strings.TrimSpace(text)
}

// chunkSource 归一化切片来源，空值落到默认来源。
func chunkSource(source string) string {
	s := strings.TrimSpace(source)
	if s == "" {
		return chunkSourceDefault
	}
	return s
}
