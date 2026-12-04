// Package search 提供基于 SQLite FTS5 的全文搜索加速层
// FTS5 作为 PebbleDB 的全文搜索加速层，提供中文分词、BM25 排序、短语搜索等能力
package search

import (
	"database/sql"
	"fmt"
	"math"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"unicode"

	"github.com/cespare/xxhash/v2"
	_ "modernc.org/sqlite"
)

// FTSIndex 基于 SQLite FTS5 的全文搜索索引
// 不替代 PebbleDB 主存储，仅作为搜索加速层
// 读写分离（4-1）：
//   - writeDB: 单连接写池（SQLite 单写入者限制，配合 mu 串行化写操作）
//   - readDB:  多连接读池（WAL 模式下多读单写并发，搜索不再被索引写入阻塞）
type FTSIndex struct {
	writeDB *sql.DB // 写连接池（单连接）
	readDB  *sql.DB // 读连接池（多连接并发读）
	dbPath  string
	mu      sync.Mutex // 写操作互斥（SQLite 单写入者限制）
}

// NewFTSIndex 创建或打开 FTS5 索引数据库
// dbPath: SQLite 数据库文件路径，如 "./data/fts_index.db"
func NewFTSIndex(dbPath string) (*FTSIndex, error) {
	dsn := dbPath + "?_journal_mode=WAL&_synchronous=NORMAL&_busy_timeout=5000"

	// 写连接池：单连接，串行写
	writeDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open FTS5 write database: %w", err)
	}
	writeDB.SetMaxOpenConns(1)

	// 读连接池：多连接并发读（WAL 模式下读不被写阻塞）
	readDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		writeDB.Close()
		return nil, fmt.Errorf("open FTS5 read database: %w", err)
	}
	readDB.SetMaxOpenConns(max(2, runtime.NumCPU()/2))
	readDB.SetMaxIdleConns(max(2, runtime.NumCPU()/2))
	readDB.SetConnMaxLifetime(0)

	idx := &FTSIndex{writeDB: writeDB, readDB: readDB, dbPath: dbPath}

	// 预热读连接：SQLite 连接是懒建立的，首条搜索会承担打开文件/初始化页缓存的开销。
	// 启动时主动 Ping 一次，把冷启动开销移到初始化阶段，避免首个查询耗时虚高。
	if err := readDB.Ping(); err != nil {
		writeDB.Close()
		readDB.Close()
		return nil, fmt.Errorf("ping FTS5 read database: %w", err)
	}

	if err := idx.createTables(); err != nil {
		writeDB.Close()
		readDB.Close()
		return nil, fmt.Errorf("create FTS5 tables: %w", err)
	}

	// 预热读连接（耗时由调用方日志观测）：确保首个搜索不承担连接冷启动开销。
	// 注意：search 包无日志器，不做 stdout 输出（GUI 模式不可见）。
	if _, err := idx.GetCount(); err != nil {
		// 计数查询同时验证表结构可用性，失败则本次初始化不返回错误（表可能为空但结构正常）
		_ = err
	}

	return idx, nil
}

// currentTokenizer FTS5 当前使用的分词器
const currentTokenizer = "unicode61"

// hashVersion FTS5 rowid 哈希算法版本
// 升级哈希算法时递增该版本，启动时检测不一致则清空 FTS 表等待重建，
// 避免新旧哈希映射混用导致 DELETE 无法命中旧 rowid、索引残留脏数据。
// v2：同时用于强制清理旧版索引数据（v1 时期 path 列被 jieba 分词污染，
// 导致 Search 返回的路径无法在 PebbleDB 命中，表现为"45 匹配 0 返回"）。
const hashVersion = "xxhash64-v2"

// createTables 创建 FTS5 虚拟表和元数据表
func (idx *FTSIndex) createTables() error {
	// FTS5 虚拟表：使用 unicode61 分词器
	// unicode61: 对 Unicode 字符（含中文）按 Unicode 规则分词，中文字符被视为 token 字符
	// 相比 trigram（需要 3 字符），unicode61 可以正确匹配 1-2 个中文字符的查询
	createFTS := fmt.Sprintf(`
	CREATE VIRTUAL TABLE IF NOT EXISTS files_fts
	USING fts5(
		name,     -- 文件名
		path,     -- 文件路径（含盘符）
		ext,      -- 扩展名
		tokenize='%s'
	);
	`, currentTokenizer)

	if _, err := idx.writeDB.Exec(createFTS); err != nil {
		return fmt.Errorf("create files_fts: %w", err)
	}

	// 检测并迁移旧的 trigram tokenizer 表
	if err := idx.migrateTokenizer(); err != nil {
		return fmt.Errorf("migrate tokenizer: %w", err)
	}

	// 插件推送数据独立 FTS 表（与 files_fts 物理隔离，详见 fts_plugin.go）
	if err := idx.createPluginItemsTable(); err != nil {
		return fmt.Errorf("create plugin items table: %w", err)
	}

	// 元数据表：存储 FTS5 索引统计信息
	createMeta := `
	CREATE TABLE IF NOT EXISTS fts_meta (
		key   TEXT PRIMARY KEY,
		value TEXT
	);
	`
	if _, err := idx.writeDB.Exec(createMeta); err != nil {
		return fmt.Errorf("create fts_meta: %w", err)
	}

	// 检测哈希算法版本，不一致时清空 FTS 内容表等待重建
	if err := idx.migrateHashVersion(); err != nil {
		return fmt.Errorf("migrate hash version: %w", err)
	}

	// 切片正文库（file_chunks + file_chunks_fts）：与 files_fts 共用同一个
	// fts_index.db 连接池，不新开数据库文件（大文件流水线 P0 §3.1）
	if err := idx.createChunkTables(); err != nil {
		return fmt.Errorf("create chunk tables: %w", err)
	}

	return nil
}

// migrateHashVersion 检测 FTS5 rowid 哈希算法版本
// 旧版本哈希（简单累加）存在碰撞风险且映射与 xxhash64 不兼容，
// 检测到版本变化时清空 FTS 内容表（保留虚拟表结构），由后续重建流程重新填充。
func (idx *FTSIndex) migrateHashVersion() error {
	var current string
	err := idx.writeDB.QueryRow(
		`SELECT value FROM fts_meta WHERE key = 'hash_version'`,
	).Scan(&current)
	if err == sql.ErrNoRows {
		// 首次初始化：写入当前版本，无需清空（空表）
		_, err = idx.writeDB.Exec(`INSERT INTO fts_meta (key, value) VALUES ('hash_version', ?)`, hashVersion)
		return err
	}
	if err != nil {
		return err
	}
	if current != hashVersion {
		if _, err := idx.writeDB.Exec(`DELETE FROM files_fts`); err != nil {
			return fmt.Errorf("clear fts5 on hash version change: %w", err)
		}
		if _, err := idx.writeDB.Exec(`UPDATE fts_meta SET value = ? WHERE key = 'hash_version'`, hashVersion); err != nil {
			return fmt.Errorf("update hash version: %w", err)
		}
	}
	return nil
}

// migrateTokenizer 检测 FTS5 表的分词器，如果不匹配则重建
func (idx *FTSIndex) migrateTokenizer() error {
	// 查询当前表的 CREATE 语句
	var createSQL string
	err := idx.writeDB.QueryRow(
		`SELECT sql FROM sqlite_master WHERE type='table' AND name='files_fts'`,
	).Scan(&createSQL)
	if err != nil {
		// 表可能刚创建或不存在，跳过
		return nil
	}

	// 检查是否使用了错误的 tokenizer（trigram → unicode61）
	if strings.Contains(createSQL, "tokenize='trigram'") {
		// 删除旧表
		if _, err := idx.writeDB.Exec(`DROP TABLE IF EXISTS files_fts`); err != nil {
			return fmt.Errorf("drop old fts table: %w", err)
		}

		// 用正确的 tokenizer 重建
		createNew := fmt.Sprintf(`
		CREATE VIRTUAL TABLE files_fts
		USING fts5(
			name,
			path,
			ext,
			tokenize='%s'
		);
		`, currentTokenizer)

		if _, err := idx.writeDB.Exec(createNew); err != nil {
			return fmt.Errorf("recreate fts table: %w", err)
		}
	}

	return nil
}

// IndexFile 索引或更新单个文件
// fileID: PebbleDB 中 file:* 的扩展 key（不包含前缀，如 "C:\Users\..."）
// name: 文件名
// path: 完整路径
// ext: 扩展名（含点，如 ".pdf"）
func (idx *FTSIndex) IndexFile(fileID, name, path, ext string) error {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	_, err := idx.writeDB.Exec(
		`INSERT OR REPLACE INTO files_fts (rowid, name, path, ext) VALUES (?, ?, ?, ?)`,
		hashString(fileID), name, path, ext,
	)
	return err
}

// BatchIndexFiles 批量索引文件
func (idx *FTSIndex) BatchIndexFiles(records []FileRecord) error {
	if len(records) == 0 {
		return nil
	}

	idx.mu.Lock()
	defer idx.mu.Unlock()

	tx, err := idx.writeDB.Begin()
	if err != nil {
		return fmt.Errorf("begin batch tx: %w", err)
	}
	defer tx.Rollback()

	const batchSize = 100
	for i := 0; i < len(records); i += batchSize {
		end := i + batchSize
		if end > len(records) {
			end = len(records)
		}

		for _, r := range records[i:end] {
			_, err := tx.Exec(
				`INSERT OR REPLACE INTO files_fts (rowid, name, path, ext) VALUES (?, ?, ?, ?)`,
				hashString(r.FileID), r.Name, r.Path, r.Ext,
			)
			if err != nil {
				return fmt.Errorf("batch index file %s: %w", r.Path, err)
			}
		}
	}

	return tx.Commit()
}

// DeleteFile 从 FTS5 索引中删除文件
func (idx *FTSIndex) DeleteFile(fileID string) error {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	_, err := idx.writeDB.Exec(`DELETE FROM files_fts WHERE rowid = ?`, hashString(fileID))
	return err
}

// BatchDeleteFiles 批量删除
func (idx *FTSIndex) BatchDeleteFiles(fileIDs []string) error {
	if len(fileIDs) == 0 {
		return nil
	}

	idx.mu.Lock()
	defer idx.mu.Unlock()

	tx, err := idx.writeDB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, fid := range fileIDs {
		if _, err := tx.Exec(`DELETE FROM files_fts WHERE rowid = ?`, hashString(fid)); err != nil {
			return err
		}
	}

	return tx.Commit()
}

// Search 执行全文搜索，返回匹配的路径列表。
// 多词查询先按 BM25 取回候选，再按「覆盖度」稳定重排：
// 命中更多不同分词的文档排前，同覆盖度保持 BM25 顺序。
// query: 搜索关键词（支持 "短语搜索"、prefix*、AND/OR/NOT）
// limit: 最大返回数（0 表示不限制）
// 中文查询：jieba 分词查询失败时回退到原始前缀查询，
// 确保含特殊字符（下划线、连字符等）的文件名也能被正确匹配。
func (idx *FTSIndex) Search(query string, limit int) ([]string, error) {
	paths, coverage, err := idx.SearchWithCoverage(query, limit)
	if err != nil {
		return nil, err
	}
	if len(paths) >= 2 && len(coverage) == len(paths) {
		sort.SliceStable(paths, func(i, j int) bool {
			return coverage[i] > coverage[j]
		})
	}
	return paths, nil
}

// SearchWithCoverage 执行全文搜索，返回 BM25 排序的路径列表及每个路径的覆盖度。
// coverage[i] 为 paths[i] 命中的查询分词数（多词查询时的相关性区分度）；
// 单 token 查询、结果不足 2 条或覆盖度统计失败时返回 nil（调用方按原序处理）。
func (idx *FTSIndex) SearchWithCoverage(query string, limit int) ([]string, []int, error) {
	if query == "" {
		return nil, nil, nil
	}

	// 将用户查询转换为 FTS5 查询语法
	ftsQuery := buildFTSQuery(query)
	paths, err := idx.searchWithQuery(ftsQuery, limit)
	if err != nil {
		return nil, nil, err
	}

	// 中文回退：jieba 分词查询无结果时，尝试原始前缀查询
	// 原因：unicode61 分词器对含特殊字符的中文文本（如"超时风暴_Hook"）可能
	// 产生意外 token 边界，导致 jieba 分词查询漏检。回退到原始前缀查询保底。
	if len(paths) == 0 && containsCJK(query) {
		rawQuery := escapeFTS(query) + "*"
		if rawQuery != ftsQuery {
			paths, err = idx.searchWithQuery(rawQuery, limit)
			if err != nil {
				return nil, nil, err
			}
		}
	}

	// P4 单字/词兜底：前两级均 0 命中时，拆为单字（CJK）/整词（非 CJK 连续串）
	// 以 OR 语义重查——jieba 分词与 unicode61 token 边界不兼容（未收录新词、
	// 工具改写后的多词查询）时 AND 语义恒空，单字 OR 至少召回部分相关文档，
	// 再由下方覆盖度重排把命中更多单字者顶前。
	fbUnits := charFallbackUnits(query)
	fbUsed := false
	var fbCoverage []int
	if len(paths) == 0 && len(fbUnits) >= 2 {
		fbQuery := buildORPrefixQuery(fbUnits)
		if fbQuery != ftsQuery {
			paths, err = idx.searchWithQuery(fbQuery, limit)
			if err != nil {
				return nil, nil, err
			}
			fbUsed = true
			// P0 相关性门槛：单字 OR 只保证"沾边"，会把仅命中一两个字的无关文件
			// （媒体文件、无关笔记）带进结果，表现为"0 条真实命中却兜底出一堆无关项"。
			// 这里按覆盖度 + 拉丁型号精确命中二次过滤：宁可诚实返回 0 条，也不拿噪声凑数。
			if len(paths) > 0 {
				fbCoverage, paths = idx.filterFallbackHits(paths, fbUnits)
			}
		}
	}

	// P5 中文子串兜底：unicode61 会把连续中文视为单个 token，单字前缀查询只能命中
	// 首字（"炸机间隔检查表" 对 "机*" 不匹配），覆盖度恒为 1 会被 P4 阈值全部过滤，
	// 表现为"表里明明有这条、长问句却 0 结果"。改用 bigram 子串 LIKE 召回。
	if len(paths) == 0 && containsCJK(query) {
		subPaths, subCov, subErr := idx.searchCJKSubstring(query, limit)
		if subErr != nil {
			return nil, nil, subErr
		}
		if len(subPaths) > 0 {
			return subPaths, subCov, nil
		}
	}

	// 覆盖度口径：仅在兜底重查命中时按单字单元统计（jieba 分词与命中单元不一致会恒 0）；
	// 主查询/原始前缀命中时保持原 jieba token 口径不变。
	tokens := ftsQueryTokens(query)
	if fbUsed {
		if len(paths) == 0 {
			return nil, nil, nil
		}
		return paths, fbCoverage, nil
	}
	if len(tokens) < 2 || len(paths) < 2 {
		return paths, nil, nil
	}
	cov := idx.coverageScores(paths, tokens)
	if cov == nil || len(cov) != len(paths) {
		return paths, nil, nil
	}
	// 多词查询覆盖率闸：FTS5 把各词展开成 OR，只蹭到一两个泛词的文档也会命中
	// （“如何优化后台，避免哪些方法”因此可能带出《安全审计报告》一类无关文件）。
	// 分词 ≥3 时要求覆盖度 ≥ max(2, ceil(40%))，宁可少召回也不拿泛词噪声凑数。
	if minCov := multiTokenCoverageFloor(len(tokens)); minCov > 0 {
		keptPaths := paths[:0]
		keptCov := cov[:0]
		for i, p := range paths {
			if cov[i] < minCov {
				continue
			}
			keptPaths = append(keptPaths, p)
			keptCov = append(keptCov, cov[i])
		}
		if len(keptPaths) == 0 {
			return nil, nil, nil
		}
		return keptPaths, keptCov, nil
	}
	return paths, cov, nil
}

// multiTokenCoverageFloor 多词主查询的最小覆盖度：分词 ≥3 时要求命中 ≥40%
// 的分词（至少 2 个）；少于 3 个分词返回 0 表示不做闸门，避免两词短查询被误杀。
func multiTokenCoverageFloor(tokenCount int) int {
	if tokenCount < 3 {
		return 0
	}
	floor := (tokenCount*2 + 4) / 5 // ceil(0.4*tokenCount)
	if floor < 2 {
		floor = 2
	}
	return floor
}

// filterFallbackHits 对单字 OR 兜底结果做相关性过滤：
//   - 覆盖度门槛：命中单元数 ≥ max(2, ceil(40% * 单元数))；
//   - 拉丁型号：查询中的英文/数字单元（≥2 字符）必须精确出现在路径中，
//     避免「FBVi」查不到时用泛化结果顶替。
//
// 返回与保留路径一一对应的覆盖度；覆盖度统计失败（nil）时不做过滤，保证可用性优先。
func (idx *FTSIndex) filterFallbackHits(paths, units []string) ([]int, []string) {
	cov := idx.coverageScores(paths, units)
	if cov == nil || len(cov) != len(paths) {
		return nil, paths
	}
	minCov := (len(units)*2 + 4) / 5 // ceil(0.4*len(units))
	if minCov < 2 {
		minCov = 2
	}
	latin := latinFallbackUnits(units)
	keptPaths := paths[:0]
	keptCov := cov[:0]
	for i, p := range paths {
		if cov[i] < minCov || !containsAllLatin(p, latin) {
			continue
		}
		keptPaths = append(keptPaths, p)
		keptCov = append(keptCov, cov[i])
	}
	return keptCov, keptPaths
}

// latinFallbackUnits 提取兜底单元中的拉丁词/型号（仅字母、数字、-、_，长度≥2）。
func latinFallbackUnits(units []string) []string {
	var out []string
	for _, u := range units {
		if len(u) < 2 {
			continue
		}
		ok := true
		for _, r := range u {
			switch {
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			default:
				ok = false
			}
		}
		if ok {
			out = append(out, u)
		}
	}
	return out
}

// containsAllLatin 判断路径是否包含全部拉丁单元（大小写不敏感）。
func containsAllLatin(path string, units []string) bool {
	if len(units) == 0 {
		return true
	}
	lower := strings.ToLower(path)
	for _, u := range units {
		if !strings.Contains(lower, strings.ToLower(u)) {
			return false
		}
	}
	return true
}

// ftsQueryTokens 提取查询中的有效分词（与 buildFTSQuery 的分词口径一致）。
// 返回长度 < 2 表示覆盖度无区分度，不需要重排：
//   - 含引号（用户精确意图）或空查询；
//   - 纯非中文查询（buildFTSQuery 走 AND 语义，全命中是必然，覆盖度恒等于 token 数）。
func ftsQueryTokens(query string) []string {
	if query == "" || strings.Contains(query, "\"") {
		return nil
	}
	terms := strings.Fields(query)
	if len(terms) == 0 {
		return nil
	}
	hasCJK := false
	for _, t := range terms {
		if containsCJK(t) {
			hasCJK = true
			break
		}
	}
	if !hasCJK {
		return nil
	}
	seen := make(map[string]struct{}, len(terms))
	var tokens []string
	for _, t := range terms {
		if containsCJK(t) {
			for _, tok := range dropFTSStopTokens(TokenizeToSlice(t)) {
				if _, dup := seen[tok]; !dup {
					seen[tok] = struct{}{}
					tokens = append(tokens, tok)
				}
			}
		} else if _, dup := seen[t]; !dup {
			seen[t] = struct{}{}
			tokens = append(tokens, t)
		}
	}
	if len(tokens) < 2 {
		return nil
	}
	return tokens
}

// coverageScores 统计基准结果集中每个路径命中的分词数（与 paths 一一对应）。
// 逐 token 流式遍历命中集（不设 LIMIT），任一 token 查询失败时返回 nil，调用方回退原序。
func (idx *FTSIndex) coverageScores(paths []string, tokens []string) []int {
	baseIdx := make(map[string]int, len(paths))
	for i, p := range paths {
		baseIdx[p] = i
	}
	coverage := make([]int, len(paths))
	for _, tok := range tokens {
		rows, err := idx.readDB.Query(
			`SELECT path FROM files_fts WHERE files_fts MATCH ?`,
			fmt.Sprintf(`%s*`, escapeFTS(tok)),
		)
		if err != nil {
			return nil
		}
		for rows.Next() {
			var p string
			if err := rows.Scan(&p); err != nil {
				rows.Close()
				return nil
			}
			if i, ok := baseIdx[p]; ok {
				coverage[i]++
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil
		}
		rows.Close()
	}
	return coverage
}

// filesFTSBM25Rank files_fts 的 BM25 列权重排序表达式（P1）。
// 列顺序固定为 name / path / ext：文件名命中最重（10.0），路径次之（2.0），
// 扩展名几乎不参与（0.5）。旧实现三列等权，路径里的目录词会把"正文里蹭到查询词
// 的碎片文件"顶到文件名全匹配之前，与用户直觉相反。
const filesFTSBM25Rank = "bm25(files_fts, 10.0, 2.0, 0.5)"

// searchWithQuery 执行单次 FTS5 查询
func (idx *FTSIndex) searchWithQuery(ftsQuery string, limit int) ([]string, error) {
	var rows *sql.Rows
	var err error

	if limit > 0 {
		rows, err = idx.readDB.Query(
			`SELECT path FROM files_fts WHERE files_fts MATCH ? ORDER BY `+filesFTSBM25Rank+` LIMIT ?`,
			ftsQuery, limit,
		)
	} else {
		rows, err = idx.readDB.Query(
			`SELECT path FROM files_fts WHERE files_fts MATCH ? ORDER BY `+filesFTSBM25Rank,
			ftsQuery,
		)
	}
	if err != nil {
		return nil, fmt.Errorf("fts5 search: %w", err)
	}
	defer rows.Close()

	var paths []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return nil, fmt.Errorf("fts5 scan: %w", err)
		}
		paths = append(paths, path)
	}

	return paths, rows.Err()
}

// SearchWithSnippet 执行全文搜索，返回匹配的路径和内容片段（用于高亮显示）。
// 与 Search 一致：多词查询按覆盖度稳定重排（命中更多分词的文档排前）；
// 主查询 0 命中时触发 P4 单字/词兜底（口径同 SearchWithCoverage）。
func (idx *FTSIndex) SearchWithSnippet(query string, limit int) ([]SearchHit, error) {
	if query == "" {
		return nil, nil
	}

	ftsQuery := buildFTSQuery(query)
	hits, err := idx.searchWithSnippetQuery(ftsQuery, limit)
	if err != nil {
		return nil, err
	}

	// P4 单字/词兜底：多词查询 0 命中时拆为单字（CJK）/整词（非 CJK 连续串）
	// 以 OR 语义重查（见 SearchWithCoverage）。
	fbUnits := charFallbackUnits(query)
	fbUsed := false
	if len(hits) == 0 && len(fbUnits) >= 2 {
		fbQuery := buildORPrefixQuery(fbUnits)
		if fbQuery != ftsQuery {
			hits, err = idx.searchWithSnippetQuery(fbQuery, limit)
			if err != nil {
				return nil, err
			}
			fbUsed = true
			// 与 SearchWithCoverage 同一套兜底门槛（覆盖度 + 拉丁型号精确命中），
			// 否则同一查询在"带高亮"与"不带高亮"两条路径上召回的集合不一致。
			if len(hits) > 0 {
				paths := make([]string, len(hits))
				for i, h := range hits {
					paths[i] = h.Path
				}
				keptCov, keptPaths := idx.filterFallbackHits(paths, fbUnits)
				if keptCov != nil {
					kept := make(map[string]struct{}, len(keptPaths))
					for _, p := range keptPaths {
						kept[p] = struct{}{}
					}
					filtered := hits[:0]
					for _, h := range hits {
						if _, ok := kept[h.Path]; ok {
							filtered = append(filtered, h)
						}
					}
					hits = filtered
				}
			}
		}
	}

	// P5 中文子串兜底（口径同 SearchWithCoverage）：FTS 三级全部 0 命中时按 bigram LIKE 召回。
	if len(hits) == 0 && containsCJK(query) {
		subHits, subErr := idx.searchCJKSubstringWithSnippet(query, limit)
		if subErr != nil {
			return nil, subErr
		}
		if len(subHits) > 0 {
			return subHits, nil
		}
	}

	// 多词覆盖度重排（与 Search 保持一致）；兜底命中时改用单字单元统计。
	if len(hits) >= 2 {
		tokens := ftsQueryTokens(query)
		if fbUsed {
			tokens = fbUnits
		}
		if len(tokens) >= 2 {
			paths := make([]string, len(hits))
			for i, h := range hits {
				paths[i] = h.Path
			}
			coverage := idx.coverageScores(paths, tokens)
			if len(coverage) == len(hits) {
				sort.SliceStable(hits, func(i, j int) bool {
					return coverage[i] > coverage[j]
				})
			}
		}
	}

	return hits, nil
}

// searchWithSnippetQuery 执行单次带高亮片段的 FTS5 查询（主查询与 P4 兜底共用）。
func (idx *FTSIndex) searchWithSnippetQuery(ftsQuery string, limit int) ([]SearchHit, error) {
	rows, err := idx.readDB.Query(
		`SELECT path, name, snippet(files_fts, 1, '<mark>', '</mark>', '...', 32) as sn
		 FROM files_fts WHERE files_fts MATCH ? ORDER BY `+filesFTSBM25Rank+` LIMIT ?`,
		ftsQuery, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("fts5 search with snippet: %w", err)
	}
	defer rows.Close()

	var hits []SearchHit
	for rows.Next() {
		var hit SearchHit
		if err := rows.Scan(&hit.Path, &hit.Name, &hit.Snippet); err != nil {
			return nil, fmt.Errorf("fts5 scan snippet: %w", err)
		}
		hits = append(hits, hit)
	}
	return hits, rows.Err()
}

// RebuildFromRecords 从文件记录批量重建整个 FTS5 索引
// 先清空所有数据，再逐条插入
func (idx *FTSIndex) RebuildFromRecords(records []FileRecord) error {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	// 清空 FTS5 内容表（保留虚拟表结构）
	if _, err := idx.writeDB.Exec(`DELETE FROM files_fts`); err != nil {
		return fmt.Errorf("clear fts5: %w", err)
	}

	tx, err := idx.writeDB.Begin()
	if err != nil {
		return fmt.Errorf("begin rebuild tx: %w", err)
	}
	defer tx.Rollback()

	for i, r := range records {
		_, err := tx.Exec(
			`INSERT OR REPLACE INTO files_fts (rowid, name, path, ext) VALUES (?, ?, ?, ?)`,
			hashString(r.FileID), r.Name, r.Path, r.Ext,
		)
		if err != nil {
			return fmt.Errorf("rebuild index file %s at %d: %w", r.Path, i, err)
		}
	}

	return tx.Commit()
}

// GetCount 获取 FTS5 索引中的文件数量
func (idx *FTSIndex) GetCount() (int, error) {
	var count int
	err := idx.readDB.QueryRow(`SELECT COUNT(*) FROM files_fts`).Scan(&count)
	return count, err
}

// HasAny 检查 FTS5 索引中是否存在记录（供巡检跳过空表全量扫描，避免无谓的差集对比）
func (idx *FTSIndex) HasAny() (bool, error) {
	var one int
	err := idx.readDB.QueryRow(`SELECT 1 FROM files_fts LIMIT 1`).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// GetAllPaths 游标分页获取 FTS5 中全部 path（供巡检做幽灵 ID 差集检测）。
// cursorRowID: 上一页返回的游标；0 表示从头开始（内部自动落到最小 rowid，
// 兼容负 rowid——hashString 结果是有符号 64 位，可负）。
// 返回本次 path 列表与下一页游标；next==0 表示已遍历完。
func (idx *FTSIndex) GetAllPaths(cursorRowID int64, limit int) ([]string, int64, error) {
	if limit <= 0 {
		limit = 1000
	}
	start := cursorRowID
	if start == 0 {
		start = math.MinInt64
	}

	rows, err := idx.readDB.Query(
		`SELECT path, rowid FROM files_fts WHERE rowid > ? ORDER BY rowid LIMIT ?`,
		start, limit,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("fts5 get all paths: %w", err)
	}
	defer rows.Close()

	var paths []string
	lastRowID := int64(0)
	for rows.Next() {
		var path string
		var rowid int64
		if err := rows.Scan(&path, &rowid); err != nil {
			return nil, 0, fmt.Errorf("fts5 scan path: %w", err)
		}
		paths = append(paths, path)
		lastRowID = rowid
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}

	next := int64(0)
	if len(paths) >= limit {
		next = lastRowID // 可能还有下一页
	}
	return paths, next, nil
}

// ExportSnapshot 用 VACUUM INTO 把当前数据库导出为紧凑的单文件快照（逻辑备份）。
//
// VACUUM INTO 基于 SQLite backup API：WAL 模式下与其他读写连接并发安全，
// 产出的快照是某一时刻的一致性视图，且自动收缩空闲页（比文件拷贝更小）。
// 全程持写锁串行化（与其他写操作互斥），调用方应避免在高频路径使用。
//
// 同时返回 files_fts / file_chunks 行数供备份 manifest 记录（恢复侧可比对）。
// destPath 已存在时先删除（VACUUM INTO 要求目标不存在）。
func (idx *FTSIndex) ExportSnapshot(destPath string) (ftsRows, chunkRows int64, err error) {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	// 行数统计在导出前完成（同一写连接下与快照同一逻辑时刻，供 manifest 对账）
	if cerr := idx.writeDB.QueryRow(`SELECT COUNT(*) FROM files_fts`).Scan(&ftsRows); cerr != nil {
		return 0, 0, fmt.Errorf("count files_fts: %w", cerr)
	}
	if cerr := idx.writeDB.QueryRow(`SELECT COUNT(*) FROM file_chunks`).Scan(&chunkRows); cerr != nil {
		return 0, 0, fmt.Errorf("count file_chunks: %w", cerr)
	}

	_ = os.Remove(destPath) // VACUUM INTO 要求目标文件不存在；残留旧快照直接清掉

	// destPath 由主进程内部生成（备份目录下固定命名），非用户输入；单引号转义防注入
	safePath := strings.ReplaceAll(destPath, "'", "''")
	if _, verr := idx.writeDB.Exec(fmt.Sprintf(`VACUUM INTO '%s'`, safePath)); verr != nil {
		return 0, 0, fmt.Errorf("vacuum into snapshot: %w", verr)
	}
	return ftsRows, chunkRows, nil
}

// Close 关闭 FTS5 数据库（写连接池 + 读连接池）
func (idx *FTSIndex) Close() error {
	werr := idx.writeDB.Close()
	derr := idx.readDB.Close()
	if werr != nil {
		return werr
	}
	return derr
}

// ftsStopTokens 无检索价值的中文虚词。
// 这些单字被 jieba 切成独立 token 后会变成 `的*` 这类通配项，
// 既不贡献相关性，又会把结果集放大到大量无关路径（并拖慢 BM25 排序）。
var ftsStopTokens = map[string]struct{}{
	"的": {}, "地": {}, "得": {}, "了": {}, "着": {}, "过": {},
	"是": {}, "在": {}, "和": {}, "与": {}, "及": {}, "或": {}, "等": {},
	"为": {}, "对": {}, "把": {}, "被": {}, "从": {}, "就": {}, "都": {},
	"而": {}, "也": {}, "这": {}, "那": {}, "之": {}, "其": {}, "并": {},
	"我": {}, "你": {}, "他": {}, "她": {}, "它": {}, "吗": {}, "呢": {}, "啊": {}, "吧": {},
	// 疑问/填充词：口语化提问里几乎不具备区分度，参与 OR 召回只会放大噪声
	// （“如何优化后台，避免哪些方法”曾因此把无关文档带进结果）。
	"如何": {}, "怎么": {}, "怎样": {}, "怎么样": {}, "哪些": {}, "哪个": {},
	"什么": {}, "为什么": {}, "为何": {}, "是否": {}, "能否": {}, "请问": {},
	"帮我": {}, "一下": {}, "可以": {}, "应该": {}, "需要": {}, "方法": {},
	"方式": {}, "办法": {}, "避免": {}, "达到": {},
}

// dropFTSStopTokens 过滤虚词 token（去重后返回）。
// 同时剔除「多字实词旁边的单字碎片」：gse 对未登录专名常切成「极/飞/科技」，
// 单字前缀（极*、飞*）几乎不具区分度，只会放大结果集。
// 全部被过滤时保留原分词，避免「的」这类单词查询直接失效。
func dropFTSStopTokens(tokens []string) []string {
	if len(tokens) <= 1 {
		return tokens
	}
	// 是否存在多字实词：有则单字碎片视为噪声
	hasMultiRune := false
	for _, tok := range tokens {
		if len([]rune(tok)) >= 2 {
			hasMultiRune = true
			break
		}
	}
	kept := make([]string, 0, len(tokens))
	seen := make(map[string]struct{}, len(tokens))
	for _, tok := range tokens {
		if _, stop := ftsStopTokens[tok]; stop {
			continue
		}
		if hasMultiRune && len([]rune(tok)) == 1 {
			continue
		}
		if _, dup := seen[tok]; dup {
			continue
		}
		seen[tok] = struct{}{}
		kept = append(kept, tok)
	}
	if len(kept) == 0 {
		return tokens
	}
	return kept
}

// charFallbackUnits P4 单字/词兜底单元：CJK 逐字拆单字，非 CJK 的字母/数字连续串
// 保持整词（避免 "X150" 拆成 5 个单字符放大噪声）；标点/分隔符丢弃。
// 去重保序；上限 32 个单元（长查询防爆）。返回 <2 表示不适用兜底。
func charFallbackUnits(query string) []string {
	if query == "" || strings.Contains(query, "\"") {
		return nil
	}
	seen := make(map[string]struct{})
	units := make([]string, 0, 16)
	add := func(u string) {
		if u == "" || len(units) >= 32 {
			return
		}
		if _, dup := seen[u]; dup {
			return
		}
		seen[u] = struct{}{}
		units = append(units, u)
	}
	for _, term := range strings.Fields(query) {
		var runBuf []rune
		flush := func() {
			if len(runBuf) > 0 {
				add(string(runBuf))
				runBuf = nil
			}
		}
		for _, r := range term {
			switch {
			case r >= 0x4E00 && r <= 0x9FFF:
				flush()
				add(string(r))
			case unicode.IsLetter(r) || unicode.IsDigit(r):
				runBuf = append(runBuf, r)
			default:
				flush()
			}
		}
		flush()
	}
	if len(units) < 2 {
		return nil
	}
	return units
}

// buildORPrefixQuery 把兜底单元拼为 OR 语义的前缀查询（"超* OR 时* OR 风* OR 暴*"）。
func buildORPrefixQuery(units []string) string {
	var sb strings.Builder
	for i, u := range units {
		if i > 0 {
			sb.WriteString(" OR ")
		}
		sb.WriteString(escapeFTS(u))
		sb.WriteByte('*')
	}
	return sb.String()
}

// buildFTSQuery 将用户搜索词转换为 FTS5 查询语法
// 输入: "项目报告 2024"
// 中文查询使用 jieba 词语级分词：将"安全实施"分词为"安全"+"实施"，
// 多词时按"整体前缀 OR 分词 AND"收紧（避免单字裂变 OR 放大噪声），
// BM25 排序保证相关性。非中文查询保持 AND 精确匹配语义。
func buildFTSQuery(query string) string {
	// 如果包含引号，保持用户意图
	if strings.Contains(query, "\"") {
		return query
	}

	// 多词查询：空格分隔
	terms := strings.Fields(query)
	if len(terms) == 0 {
		return ""
	}

	// 检测是否包含中文（任意 term 中含 CJK 字符）
	hasCJK := false
	for _, t := range terms {
		if containsCJK(t) {
			hasCJK = true
			break
		}
	}

	var parts []string
	for _, t := range terms {
		escaped := escapeFTS(t)

		if hasCJK && containsCJK(t) {
			// 中文查询：jieba 词语级分词 + 前缀匹配
			// 例: "安全实施" → jieba: ["安全", "实施"] → "(安全实施* OR (安全* AND 实施*))"
			// 虚词（的/了/是…）会被剔除，避免 `的*` 放大结果集、污染相关性
			tokens := dropFTSStopTokens(TokenizeToSlice(t))
			if len(tokens) == 0 {
				// 分词无结果（罕见情况），降级为前缀匹配
				parts = append(parts, fmt.Sprintf(`%s*`, escaped))
			} else if len(tokens) == 1 {
				// 单 token：用分词结果做前缀匹配（可能比原查询更干净，如剔除了虚词）
				parts = append(parts, fmt.Sprintf(`%s*`, escapeFTS(tokens[0])))
			} else {
				// 多词：整体前缀优先 + 分词 AND 收紧
				// 例: "安全狗" → jieba: ["安全","狗"] → "(安全狗* OR (安全* AND 狗*))"
				// 整体前缀命中"安全狗云…"类连续 token（unicode61 下 CJK 连串为单 token）；
				// AND 组只收"安全…狗…"分散命中，相比旧版 OR 连接（安全* OR 狗*）
				// 大幅收窄未收录词裂变单字后的误召回（如"玩客云"→玩/客/云 三单字）。
				var tokenParts []string
				for _, tok := range tokens {
					tokenParts = append(tokenParts, fmt.Sprintf(`%s*`, escapeFTS(tok)))
				}
				parts = append(parts, fmt.Sprintf(`(%s* OR (%s))`,
					escaped, strings.Join(tokenParts, " AND ")))
			}
		} else {
			// 非中文：前缀匹配
			parts = append(parts, fmt.Sprintf(`%s*`, escaped))
		}
	}

	if len(parts) == 1 {
		return parts[0]
	}
	// 多词：中文用 OR，非中文用 AND
	if hasCJK {
		return strings.Join(parts, " OR ")
	}
	return strings.Join(parts, " AND ")
}

// containsCJK 判断字符串是否包含 CJK 字符
func containsCJK(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// cjkBigramUnits 提取查询中连续中文段的 bigram（去重保序，上限 24）。
// 用于 P5 子串兜底：unicode61 下连续中文是单个 token，只有 bigram 才能跨 token 边界命中。
func cjkBigramUnits(query string) []string {
	const maxUnits = 24
	units := make([]string, 0, 12)
	seen := make(map[string]struct{}, 12)
	add := func(s string) {
		if len(units) >= maxUnits {
			return
		}
		if _, dup := seen[s]; dup {
			return
		}
		seen[s] = struct{}{}
		units = append(units, s)
	}
	for _, term := range strings.Fields(query) {
		var run []rune
		flush := func() {
			for i := 0; i+1 < len(run); i++ {
				add(string(run[i : i+2]))
			}
			run = nil
		}
		for _, r := range term {
			if r >= 0x4E00 && r <= 0x9FFF {
				run = append(run, r)
			} else {
				flush()
			}
		}
		flush()
	}
	if len(units) == 0 {
		return nil
	}
	return units
}

// cjkLikeWhere 把 bigram 单元拼成 name/path 的 LIKE OR 条件。
func cjkLikeWhere(units []string) (string, []interface{}) {
	conds := make([]string, 0, len(units))
	args := make([]interface{}, 0, len(units)*2)
	for _, u := range units {
		conds = append(conds, "(name LIKE ? OR path LIKE ?)")
		pat := "%" + u + "%"
		args = append(args, pat, pat)
	}
	return strings.Join(conds, " OR "), args
}

// rankCJKSubstringHits 按命中 bigram 数降序排序并截断；覆盖度不足 2 的候选视为噪声丢弃
// （单元数 ≤2 时放宽到 1，避免两个字的正常查询被误删）。
func rankCJKSubstringHits(paths, names, units []string, limit int) ([]string, []int) {
	minCov := 2
	if len(units) <= 2 {
		minCov = 1
	}
	type item struct {
		path string
		cov  int
	}
	items := make([]item, 0, len(paths))
	for i := range paths {
		hay := paths[i] + " " + names[i]
		cov := 0
		for _, u := range units {
			if strings.Contains(hay, u) {
				cov++
			}
		}
		if cov < minCov {
			continue
		}
		items = append(items, item{path: paths[i], cov: cov})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].cov > items[j].cov })
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	outPaths := make([]string, len(items))
	outCov := make([]int, len(items))
	for i, it := range items {
		outPaths[i] = it.path
		outCov[i] = it.cov
	}
	return outPaths, outCov
}

// searchCJKSubstring P5 中文子串兜底（无高亮）：bigram LIKE 召回 + 覆盖度排序。
func (idx *FTSIndex) searchCJKSubstring(query string, limit int) ([]string, []int, error) {
	units := cjkBigramUnits(query)
	if len(units) == 0 {
		return nil, nil, nil
	}
	where, args := cjkLikeWhere(units)
	scanLimit := limit * 10
	if scanLimit < 100 {
		scanLimit = 100
	}
	if scanLimit > 1000 {
		scanLimit = 1000
	}
	args = append(args, scanLimit)
	rows, err := idx.readDB.Query(
		`SELECT path, name FROM files_fts WHERE `+where+` LIMIT ?`, args...,
	)
	if err != nil {
		return nil, nil, fmt.Errorf("fts5 cjk substring search: %w", err)
	}
	defer rows.Close()

	var paths, names []string
	for rows.Next() {
		var p, n string
		if err := rows.Scan(&p, &n); err != nil {
			return nil, nil, fmt.Errorf("fts5 cjk substring scan: %w", err)
		}
		paths = append(paths, p)
		names = append(names, n)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	rankedPaths, rankedCov := rankCJKSubstringHits(paths, names, units, limit)
	return rankedPaths, rankedCov, nil
}

// searchCJKSubstringWithSnippet P5 中文子串兜底（带高亮片段）。
func (idx *FTSIndex) searchCJKSubstringWithSnippet(query string, limit int) ([]SearchHit, error) {
	units := cjkBigramUnits(query)
	if len(units) == 0 {
		return nil, nil
	}
	where, args := cjkLikeWhere(units)
	scanLimit := limit * 10
	if scanLimit < 100 {
		scanLimit = 100
	}
	if scanLimit > 1000 {
		scanLimit = 1000
	}
	args = append(args, scanLimit)
	rows, err := idx.readDB.Query(
		`SELECT path, name, snippet(files_fts, 1, '<mark>', '</mark>', '...', 32) as sn
		 FROM files_fts WHERE `+where+` LIMIT ?`, args...,
	)
	if err != nil {
		return nil, fmt.Errorf("fts5 cjk substring snippet search: %w", err)
	}
	defer rows.Close()

	type rawHit struct {
		path, name, snippet string
	}
	var raws []rawHit
	var paths, names []string
	for rows.Next() {
		var h rawHit
		if err := rows.Scan(&h.path, &h.name, &h.snippet); err != nil {
			return nil, fmt.Errorf("fts5 cjk substring snippet scan: %w", err)
		}
		raws = append(raws, h)
		paths = append(paths, h.path)
		names = append(names, h.name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rankedPaths, _ := rankCJKSubstringHits(paths, names, units, limit)
	if len(rankedPaths) == 0 {
		return nil, nil
	}
	byPath := make(map[string]SearchHit, len(raws))
	for _, h := range raws {
		byPath[h.path] = SearchHit{Path: h.path, Name: h.name, Snippet: h.snippet}
	}
	hits := make([]SearchHit, 0, len(rankedPaths))
	for _, p := range rankedPaths {
		if h, ok := byPath[p]; ok {
			hits = append(hits, h)
		}
	}
	return hits, nil
}

// escapeFTS 转义 FTS5 保留字符
// 含 FTS5 特殊字符（- : ^ * ( ) + 等）的 token 必须整体用双引号包裹成短语查询：
// 裸 token 中的连字符会被解析为语法符号（如 "SEC-"* 触发 fts5: syntax error near "*"）；
// 引号内的文本由分词器自然切分，前缀匹配语义不变（"SEC-"* 等价于 SEC 前缀匹配）。
func escapeFTS(s string) string {
	escaped := strings.NewReplacer(
		"\"", "\"\"",
	).Replace(s)
	if strings.ContainsAny(escaped, "\"-+:^*()") {
		return `"` + escaped + `"`
	}
	return escaped
}

// hashString 将字符串转换为 int64 hash（用于 FTS5 rowid）
// 使用 xxhash64 确定性映射：同一输入永远得到同一输出，且 64 位全空间分布
// 远优于旧的简单累加 hash（碰撞概率大幅降低，杜绝 FTS5 rowid 冲突导致的索引串写）
func hashString(s string) int64 {
	// xxhash.Sum64String 返回值按位转换为 int64（SQLite rowid 为有符号 64 位整数，
	// 负 rowid 合法且仍保持确定性映射）
	return int64(xxhash.Sum64String(s))
}

// FileRecord 文件记录（用于批量索引）
type FileRecord struct {
	FileID string // PebbleDB 路径（用作 rowid）
	Name   string // 文件名
	Path   string // 完整路径
	Ext    string // 扩展名
}

// SearchHit 搜索结果项（含高亮片段）
type SearchHit struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	Snippet string `json:"snippet"` // HTML 高亮片段，用 <mark> 标记关键词
}
