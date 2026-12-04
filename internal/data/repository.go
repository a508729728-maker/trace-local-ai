package data

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"

	_ "modernc.org/sqlite"
)

// pullStampLayout data.pull 游标使用的主库变更时间格式。
// 固定 9 位纳秒 + UTC，保证 TEXT 字典序与时间序一致（synced_at 是游标键）。
const pullStampLayout = "2006-01-02T15:04:05.000000000Z"

// nowStamp 服务端变更戳（data.pull 增量游标基准）。
func nowStamp() string { return time.Now().UTC().Format(pullStampLayout) }

// Repository app.db 的数据访问层：单写连接 + 事务串行化（铁律四）。
// 所有写操作（Push/Ack）在进程内串行执行，避免插件并发批次互相抢锁。
type Repository struct {
	db       *sql.DB
	mu       sync.Mutex
	capacity int // 单插件单实体行数上限（测试可下调）
}

// Open 打开（必要时创建）权威库 app.db 并初始化结构。
func Open(dbPath string) (*Repository, error) {
	db, err := openSchema(dbPath)
	if err != nil {
		return nil, err
	}
	return &Repository{db: db, capacity: MaxRowsPerPluginEntity}, nil
}

// Close 关闭数据库连接。
func (r *Repository) Close() error {
	if r == nil || r.db == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.db.Close()
}

// existingRow 业务表中已存在的行（仅取冲突判定所需列）。
type existingRow struct {
	title     string
	body      string
	content   string
	tags      string
	meta      string
	rev       int64
	deletedAt string
	createdAt string
	updatedAt string
}

// Push 执行一次批量写入（单事务）。
//
// 返回 replayed=true 表示命中 idempotency_key，本次未写入任何数据，
// result 为首次执行时持久化的回执（幂等语义，见规范 §4.3）。
func (r *Repository) Push(req PushRequest) (PushResult, bool, error) {
	table := TableForEntity(req.Entity)
	if table == "" {
		return PushResult{}, false, pkgerrors.WrapWithCode(
			fmt.Errorf("unknown entity %q", req.Entity), pkgerrors.ErrDataSchemaInvalid)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	tx, err := r.db.Begin()
	if err != nil {
		return PushResult{}, false, pkgerrors.WrapWithCode(fmt.Errorf("begin push tx: %w", err), pkgerrors.ErrParentRPCFail)
	}
	defer tx.Rollback()

	// ===== 1. 幂等命中：直接返回首次结果，不重复写 =====
	var storedPlugin, storedEntity, storedResult string
	err = tx.QueryRow(
		`SELECT plugin_id, entity, result FROM plugin_sync_receipts WHERE idempotency_key = ?`,
		req.IdempotencyKey,
	).Scan(&storedPlugin, &storedEntity, &storedResult)
	switch {
	case err == nil:
		if storedPlugin != req.PluginID || storedEntity != req.Entity {
			return PushResult{}, false, pkgerrors.WrapWithCode(
				fmt.Errorf("idempotency key %q 已被其他插件/实体占用", req.IdempotencyKey),
				pkgerrors.ErrDataSchemaInvalid)
		}
		var prev PushResult
		if jsonErr := json.Unmarshal([]byte(storedResult), &prev); jsonErr == nil {
			if prev.ServerRev == nil {
				prev.ServerRev = map[string]int64{}
			}
			return prev, true, nil
		}
		// 回执损坏：按新请求重新执行，结尾 INSERT OR REPLACE 覆盖坏回执
	case err != sql.ErrNoRows:
		return PushResult{}, false, pkgerrors.WrapWithCode(fmt.Errorf("read receipt: %w", err), pkgerrors.ErrParentRPCFail)
	}

	// ===== 2. 容量基线 =====
	var rowCount int64
	if err := tx.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE plugin_id = ?`, req.PluginID).
		Scan(&rowCount); err != nil {
		return PushResult{}, false, pkgerrors.WrapWithCode(fmt.Errorf("count rows: %w", err), pkgerrors.ErrParentRPCFail)
	}

	now := time.Now().Format(time.RFC3339)
	stamp := nowStamp()
	res := PushResult{
		ServerRev:      make(map[string]int64, len(req.Records)),
		ConflictDetail: []ConflictDetail{},
	}
	newRows := 0

	for i := range req.Records {
		rec := &req.Records[i]
		gid := req.PluginID + ":" + rec.LocalID

		var cur existingRow
		err := tx.QueryRow(
			`SELECT t.title, t.body, COALESCE(b.content, ''), t.tags, t.meta, t.rev, t.deleted_at, t.created_at, t.updated_at
			 FROM `+table+` t LEFT JOIN plugin_bodies b ON b.gid = t.gid WHERE t.gid = ?`,
			gid,
		).Scan(&cur.title, &cur.body, &cur.content, &cur.tags, &cur.meta, &cur.rev, &cur.deletedAt, &cur.createdAt, &cur.updatedAt)
		exists := err == nil
		if err != nil && err != sql.ErrNoRows {
			return PushResult{}, false, pkgerrors.WrapWithCode(fmt.Errorf("read existing row: %w", err), pkgerrors.ErrParentRPCFail)
		}

		// ===== 2.1 不存在 =====
		if !exists {
			if rec.Op == OpDelete {
				// 删除一条从未同步过的记录：幂等空操作
				res.Skipped++
				res.ServerRev[rec.LocalID] = 0
				continue
			}
			if int64(newRows)+rowCount+1 > int64(r.capacity) {
				return PushResult{}, false, pkgerrors.WrapWithCode(
					fmt.Errorf("插件 %s 实体 %s 行数将超过上限 %d，整批拒绝", req.PluginID, req.Entity, r.capacity),
					pkgerrors.ErrDataCapacityExceeded)
			}
			rev := rec.Rev
			if rev < 1 {
				rev = 1
			}
			if _, err := tx.Exec(
				`INSERT INTO `+table+` (gid, plugin_id, local_id, title, body, tags, meta, rev, deleted_at, created_at, updated_at, synced_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, ?)`,
				gid, req.PluginID, rec.LocalID, rec.Title, rec.Body, rec.Tags, string(rec.Meta),
				rev, rec.CreatedAt, rec.UpdatedAt, stamp,
			); err != nil {
				return PushResult{}, false, pkgerrors.WrapWithCode(fmt.Errorf("insert row: %w", err), pkgerrors.ErrParentRPCFail)
			}
			if err := writeBody(tx, gid, req.PluginID, rec.LocalID, rec.Content, rec.UpdatedAt); err != nil {
				return PushResult{}, false, err
			}
			if err := upsertSearchRowTx(tx, req.PluginID, req.Entity, rec); err != nil {
				return PushResult{}, false, pkgerrors.WrapWithCode(err, pkgerrors.ErrParentRPCFail)
			}
			newRows++
			res.Applied++
			res.ServerRev[rec.LocalID] = rev
			continue
		}

		// ===== 2.2 已存在：删除幂等短路 =====
		if rec.Op == OpDelete && cur.deletedAt != "" {
			res.Skipped++
			res.ServerRev[rec.LocalID] = cur.rev
			continue
		}

		// ===== 2.3 冲突判定（updated_at → rev → 内容）=====
		cmp := compareUpdatedAt(rec.UpdatedAt, cur.updatedAt)
		if cmp < 0 || (cmp == 0 && rec.Rev < cur.rev) {
			// 客户端更旧：保留服务端，回执带 server_rev 供插件覆盖本地快照
			res.Skipped++
			res.ServerRev[rec.LocalID] = cur.rev
			continue
		}
		if cmp == 0 && rec.Rev == cur.rev {
			if rec.Op == OpDelete || sameContent(cur, rec) {
				res.Skipped++
				res.ServerRev[rec.LocalID] = cur.rev
				continue
			}
			// 时间与 rev 均相同但内容不同：服务端保留 + 留痕，不自动合并
			if _, err := tx.Exec(
				`INSERT INTO plugin_sync_conflicts (gid, plugin_id, entity, local_rev, server_rev, reason, created_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?)`,
				gid, req.PluginID, req.Entity, rec.Rev, cur.rev, "updated_at 与 rev 相同但内容不同", now,
			); err != nil {
				return PushResult{}, false, pkgerrors.WrapWithCode(fmt.Errorf("insert conflict: %w", err), pkgerrors.ErrParentRPCFail)
			}
			res.Conflicts++
			res.ConflictDetail = append(res.ConflictDetail, ConflictDetail{
				LocalID:   rec.LocalID,
				ClientRev: rec.Rev,
				ServerRev: cur.rev,
				Reason:    "updated_at 与 rev 相同但内容不同",
			})
			res.ServerRev[rec.LocalID] = cur.rev
			continue
		}

		// ===== 2.4 覆盖（rev = max(server, client) + 1）=====
		newRev := cur.rev
		if rec.Rev > newRev {
			newRev = rec.Rev
		}
		newRev++
		if rec.Op == OpDelete {
			if _, err := tx.Exec(
				`UPDATE `+table+` SET rev = ?, deleted_at = ?, updated_at = ?, synced_at = ? WHERE gid = ?`,
				newRev, now, rec.UpdatedAt, stamp, gid,
			); err != nil {
				return PushResult{}, false, pkgerrors.WrapWithCode(fmt.Errorf("soft delete row: %w", err), pkgerrors.ErrParentRPCFail)
			}
			// 软删即回收正文，避免已删笔记的长文本长期占用主库。
			if _, err := tx.Exec(`DELETE FROM plugin_bodies WHERE gid = ?`, gid); err != nil {
				return PushResult{}, false, pkgerrors.WrapWithCode(fmt.Errorf("delete body: %w", err), pkgerrors.ErrParentRPCFail)
			}
			if err := deleteSearchRowTx(tx, req.PluginID, rec.LocalID); err != nil {
				return PushResult{}, false, pkgerrors.WrapWithCode(err, pkgerrors.ErrParentRPCFail)
			}
		} else {
			createdAt := cur.createdAt
			if rec.CreatedAt != "" {
				createdAt = rec.CreatedAt
			}
			if _, err := tx.Exec(
				`UPDATE `+table+` SET title = ?, body = ?, tags = ?, meta = ?, rev = ?, deleted_at = '', created_at = ?, updated_at = ?, synced_at = ? WHERE gid = ?`,
				rec.Title, rec.Body, rec.Tags, string(rec.Meta), newRev, createdAt, rec.UpdatedAt, stamp, gid,
			); err != nil {
				return PushResult{}, false, pkgerrors.WrapWithCode(fmt.Errorf("update row: %w", err), pkgerrors.ErrParentRPCFail)
			}
			if err := writeBody(tx, gid, req.PluginID, rec.LocalID, rec.Content, rec.UpdatedAt); err != nil {
				return PushResult{}, false, err
			}
			if err := upsertSearchRowTx(tx, req.PluginID, req.Entity, rec); err != nil {
				return PushResult{}, false, pkgerrors.WrapWithCode(err, pkgerrors.ErrParentRPCFail)
			}
		}
		res.Applied++
		res.ServerRev[rec.LocalID] = newRev
	}

	// ===== 3. 落回执（先落库后回执，铁律：不得先回执后异步写）=====
	resultJSON, err := json.Marshal(res)
	if err != nil {
		return PushResult{}, false, pkgerrors.WrapWithCode(fmt.Errorf("marshal receipt: %w", err), pkgerrors.ErrParentRPCFail)
	}
	if _, err := tx.Exec(
		`INSERT OR REPLACE INTO plugin_sync_receipts (idempotency_key, plugin_id, entity, applied, result, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		req.IdempotencyKey, req.PluginID, req.Entity, res.Applied, string(resultJSON), now,
	); err != nil {
		return PushResult{}, false, pkgerrors.WrapWithCode(fmt.Errorf("write receipt: %w", err), pkgerrors.ErrParentRPCFail)
	}

	if err := tx.Commit(); err != nil {
		return PushResult{}, false, pkgerrors.WrapWithCode(fmt.Errorf("commit push tx: %w", err), pkgerrors.ErrParentRPCFail)
	}
	return res, false, nil
}

// Ack 清理已消费的幂等回执（幂等：重复清理只影响计数，不报错）。
func (r *Repository) Ack(req AckRequest) (AckResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	tx, err := r.db.Begin()
	if err != nil {
		return AckResult{}, pkgerrors.WrapWithCode(fmt.Errorf("begin ack tx: %w", err), pkgerrors.ErrParentRPCFail)
	}
	defer tx.Rollback()

	entityClause := ""
	args := []interface{}{req.PluginID}
	if req.Entity != "" {
		entityClause = " AND entity = ?"
		args = append(args, req.Entity)
	}

	var removed int64
	switch {
	case len(req.IdempotencyKeys) > 0:
		for _, key := range req.IdempotencyKeys {
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			rs, err := tx.Exec(
				`DELETE FROM plugin_sync_receipts WHERE plugin_id = ?`+entityClause+` AND idempotency_key = ?`,
				append(append([]interface{}{}, args...), key)...,
			)
			if err != nil {
				return AckResult{}, pkgerrors.WrapWithCode(fmt.Errorf("delete receipt: %w", err), pkgerrors.ErrParentRPCFail)
			}
			n, _ := rs.RowsAffected()
			removed += n
		}
	case req.Before != "":
		before, err := time.Parse(time.RFC3339Nano, req.Before)
		if err != nil {
			return AckResult{}, pkgerrors.WrapWithCode(
				fmt.Errorf("invalid before time %q: %w", req.Before, err), pkgerrors.ErrDataSchemaInvalid)
		}
		rs, err := tx.Exec(
			`DELETE FROM plugin_sync_receipts WHERE plugin_id = ?`+entityClause+` AND created_at < ?`,
			append(append([]interface{}{}, args...), before.Format(time.RFC3339Nano))...,
		)
		if err != nil {
			return AckResult{}, pkgerrors.WrapWithCode(fmt.Errorf("delete receipts before: %w", err), pkgerrors.ErrParentRPCFail)
		}
		removed, _ = rs.RowsAffected()
	default:
		rs, err := tx.Exec(`DELETE FROM plugin_sync_receipts WHERE plugin_id = ?`+entityClause, args...)
		if err != nil {
			return AckResult{}, pkgerrors.WrapWithCode(fmt.Errorf("delete all receipts: %w", err), pkgerrors.ErrParentRPCFail)
		}
		removed, _ = rs.RowsAffected()
	}

	if err := tx.Commit(); err != nil {
		return AckResult{}, pkgerrors.WrapWithCode(fmt.Errorf("commit ack tx: %w", err), pkgerrors.ErrParentRPCFail)
	}
	return AckResult{Removed: removed}, nil
}

// Pull 按插件 + 实体只读分页拉取记录（含软删标记），以 synced_at 作为增量游标。
//
// 游标采用 keyset（synced_at, gid），避免 OFFSET 在并发写入时漏行/重复；
// 软删行照常返回（deleted=true），由插件侧据此移除本地缓存。
func (r *Repository) Pull(req PullRequest) (PullResult, error) {
	table := TableForEntity(req.Entity)
	if table == "" {
		return PullResult{}, pkgerrors.WrapWithCode(
			fmt.Errorf("unknown entity %q", req.Entity), pkgerrors.ErrDataSchemaInvalid)
	}

	limit := req.Limit
	if limit <= 0 {
		limit = DefaultPullPageSize
	}
	if limit > MaxPullPageSize {
		limit = MaxPullPageSize
	}

	var (
		querySQL  string
		args      []interface{}
		byLocalID = len(req.LocalIDs) > 0
	)
	baseSQL := `SELECT t.gid, t.local_id, t.title, t.body, COALESCE(b.content, ''), t.tags, t.meta, t.rev, t.deleted_at, t.created_at, t.updated_at, t.synced_at ` +
		`FROM ` + table + ` t LEFT JOIN plugin_bodies b ON b.gid = t.gid WHERE t.plugin_id = ?`

	if byLocalID {
		// 冲突回填：按 local_id 精确拉取（≤100 条），避免动辄全量重拉。
		ids := make([]string, 0, len(req.LocalIDs))
		seen := make(map[string]struct{}, len(req.LocalIDs))
		for _, raw := range req.LocalIDs {
			id := strings.TrimSpace(raw)
			if id == "" {
				continue
			}
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
		if len(ids) == 0 {
			return PullResult{Records: []PullRecord{}}, nil
		}
		if len(ids) > MaxBatchRecords {
			return PullResult{}, pkgerrors.WrapWithCode(
				fmt.Errorf("%d local ids exceeds limit %d", len(ids), MaxBatchRecords),
				pkgerrors.ErrDataBatchTooLarge)
		}
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
		querySQL = baseSQL + ` AND t.local_id IN (` + placeholders + `) ORDER BY t.synced_at, t.gid`
		args = append(args, req.PluginID)
		for _, id := range ids {
			args = append(args, id)
		}
	} else {
		var cursorStamp, cursorGID string
		if c := strings.TrimSpace(req.Cursor); c != "" {
			stamp, gid, err := decodePullCursor(c)
			if err != nil {
				return PullResult{}, err
			}
			cursorStamp, cursorGID = stamp, gid
		}
		querySQL = baseSQL
		args = append(args, req.PluginID)
		if cursorStamp != "" {
			querySQL += ` AND (t.synced_at > ? OR (t.synced_at = ? AND t.gid > ?))`
			args = append(args, cursorStamp, cursorStamp, cursorGID)
		}
		querySQL += ` ORDER BY t.synced_at, t.gid LIMIT ?`
		args = append(args, limit)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	rows, err := r.db.Query(querySQL, args...)
	if err != nil {
		return PullResult{}, pkgerrors.WrapWithCode(fmt.Errorf("query pull rows: %w", err), pkgerrors.ErrParentRPCFail)
	}
	defer rows.Close()

	res := PullResult{Records: make([]PullRecord, 0, limit)}
	var lastStamp, lastGID string
	for rows.Next() {
		var (
			gid, localID, title, body, content, tags, meta string
			rev                                            int64
			deletedAt, createdAt, updatedAt, stamp         string
		)
		if err := rows.Scan(&gid, &localID, &title, &body, &content, &tags, &meta, &rev,
			&deletedAt, &createdAt, &updatedAt, &stamp); err != nil {
			return PullResult{}, pkgerrors.WrapWithCode(fmt.Errorf("scan pull row: %w", err), pkgerrors.ErrParentRPCFail)
		}
		res.Records = append(res.Records, PullRecord{
			LocalID:   localID,
			Title:     title,
			Body:      body,
			Content:   content,
			Tags:      tags,
			Meta:      json.RawMessage(meta),
			Rev:       rev,
			Deleted:   deletedAt != "",
			CreatedAt: createdAt,
			UpdatedAt: updatedAt,
		})
		lastStamp, lastGID = stamp, gid
	}
	if err := rows.Err(); err != nil {
		return PullResult{}, pkgerrors.WrapWithCode(fmt.Errorf("iterate pull rows: %w", err), pkgerrors.ErrParentRPCFail)
	}

	// 满页即认为可能还有下一页；下一页为空时游标不再前进，调用方按 HasMore 收敛。
	// 按 ID 精确拉取不分页、不返回游标（避免污染增量游标）。
	if !byLocalID && len(res.Records) == limit && lastStamp != "" {
		res.HasMore = true
		res.NextCursor = encodePullCursor(lastStamp, lastGID)
	}
	return res, nil
}

// encodePullCursor 把 (synced_at, gid) 编码为不透明游标（插件原样回传）。
func encodePullCursor(stamp, gid string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(stamp + "\x1f" + gid))
}

// decodePullCursor 解析游标；格式非法按 42905 拒绝，避免脏游标污染查询。
func decodePullCursor(cursor string) (string, string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", "", pkgerrors.WrapWithCode(fmt.Errorf("invalid pull cursor"), pkgerrors.ErrDataSchemaInvalid)
	}
	parts := strings.SplitN(string(raw), "\x1f", 2)
	if len(parts) != 2 || parts[0] == "" {
		return "", "", pkgerrors.WrapWithCode(fmt.Errorf("invalid pull cursor"), pkgerrors.ErrDataSchemaInvalid)
	}
	return parts[0], parts[1], nil
}

// compareUpdatedAt 比较客户端与服务端 updated_at：
// 返回 1（客户端更新）/ 0（相同）/ -1（客户端更旧）。
// 解析失败时退化为字符串比较，保证脏数据不会阻塞写入。
func compareUpdatedAt(client, server string) int {
	ct, cErr := time.Parse(time.RFC3339Nano, client)
	st, sErr := time.Parse(time.RFC3339Nano, server)
	if cErr == nil && sErr == nil {
		switch {
		case ct.After(st):
			return 1
		case ct.Before(st):
			return -1
		default:
			return 0
		}
	}
	return strings.Compare(client, server)
}

// sameContent 判断写入内容是否与库中一致（用于"同一版本重复推送"免写判定）。
func sameContent(cur existingRow, rec *Record) bool {
	meta := string(rec.Meta)
	if meta == "" {
		meta = "{}"
	}
	curMeta := cur.meta
	if curMeta == "" {
		curMeta = "{}"
	}
	return cur.title == rec.Title &&
		cur.body == rec.Body &&
		cur.content == rec.Content &&
		cur.tags == rec.Tags &&
		curMeta == meta
}

// writeBody 在同一事务内维护大正文：非空则 upsert，空串则清理（避免空行堆积）。
func writeBody(tx *sql.Tx, gid, pluginID, localID, content, updatedAt string) error {
	if content == "" {
		if _, err := tx.Exec(`DELETE FROM plugin_bodies WHERE gid = ?`, gid); err != nil {
			return pkgerrors.WrapWithCode(fmt.Errorf("clear body: %w", err), pkgerrors.ErrParentRPCFail)
		}
		return nil
	}
	if _, err := tx.Exec(
		`INSERT INTO plugin_bodies (gid, plugin_id, local_id, content, updated_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(gid) DO UPDATE SET content = excluded.content, updated_at = excluded.updated_at`,
		gid, pluginID, localID, content, updatedAt,
	); err != nil {
		return pkgerrors.WrapWithCode(fmt.Errorf("write body: %w", err), pkgerrors.ErrParentRPCFail)
	}
	return nil
}
