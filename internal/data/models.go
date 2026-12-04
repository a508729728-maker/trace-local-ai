// Package data 插件业务数据的权威存储（data/app.db）。
//
// 定位（见 docs/01-架构设计/系统架构/插件数据统一存储与主库唯一真相源_v1.1.md）：
//   - app.db 是插件 A 类数据（笔记/链接/待办/历史/分类）的权威副本，独立于可重建的 fts_index.db；
//   - 所有插件写入经 ParentRPC data.push 进入本包，插件进程绝不直连数据库（铁律一）；
//   - 本包只做落库与幂等/冲突判定，不做搜索投影（plugin_items_fts 属 P3，触发器届时同库维护）。
package data

import (
	"encoding/json"
	"strings"
	"unicode"
)

// 实体标识（data.push 的 entity 字段，白名单）
const (
	EntityNote         = "note"
	EntityLink         = "link"
	EntityTodo         = "todo"
	EntityHistory      = "history"
	EntityLinkCategory = "link_category"
)

// 记录操作类型
const (
	OpUpsert = "upsert"
	OpDelete = "delete"
)

// 容量与字段上限（《插件数据统一存储规范_v1.1.md》§4.4）
const (
	// MaxBatchRecords 单批记录数上限；超限整批拒绝（42902）
	MaxBatchRecords = 100
	// MaxFieldRunes title/body 单字段上限（rune 计）
	MaxFieldRunes = 2048
	// MaxTagsRunes tags 字段上限（rune 计）
	MaxTagsRunes = 1024
	// MaxLocalIDRunes 插件侧主键长度上限
	MaxLocalIDRunes = 128
	// MaxMetaBytes meta JSON 字节上限（A 类小数据，超过说明放错了地方）
	MaxMetaBytes = 64 << 10
	// MaxContentBytes 正文大字段上限（字节）。笔记正文可达数 MB，单独存 plugin_bodies，
	// 不占用 meta/body 的小字段额度，也不参与 MaxFieldRunes 的 rune 校验。
	MaxContentBytes = 8 << 20
	// MaxIdempotencyKeyRunes 幂等键长度上限
	MaxIdempotencyKeyRunes = 128
	// MaxRowsPerPluginEntity 单插件单实体行数上限；超限整批拒绝（42901）
	MaxRowsPerPluginEntity = 20000
	// MaxPushPerSecond 单插件 data.push 调用频率上限
	MaxPushPerSecond = 20
	// DefaultPullPageSize data.pull 默认页大小
	DefaultPullPageSize = 200
	// MaxPullPageSize data.pull 单页上限（与插件缓存/单帧体积折中）
	MaxPullPageSize = 500
	// MaxPullCursorRunes 游标长度上限（防止异常串拼进 SQL 参数）
	MaxPullCursorRunes = 512
)

// entityTables 实体 → 业务表名。
// 表名只能来自本映射，禁止由请求参数拼接 SQL（防注入）。
var entityTables = map[string]string{
	EntityNote:         "plugin_notes",
	EntityLink:         "plugin_links",
	EntityTodo:         "plugin_todos",
	EntityHistory:      "plugin_history",
	EntityLinkCategory: "plugin_link_categories",
}

// entityScopes 实体 → data_scopes 前缀。
// link_category 与 link 同域（分类是链接的从属数据），共用 links 能力声明。
var entityScopes = map[string]string{
	EntityNote:         "notes",
	EntityLink:         "links",
	EntityTodo:         "todos",
	EntityHistory:      "history",
	EntityLinkCategory: "links",
}

// TableForEntity 返回实体对应的业务表名；未登记实体返回空串。
func TableForEntity(entity string) string {
	return entityTables[strings.TrimSpace(entity)]
}

// ScopeForEntity 返回实体对应的 data_scopes 前缀；未登记实体返回空串。
func ScopeForEntity(entity string) string {
	return entityScopes[strings.TrimSpace(entity)]
}

// HasWriteScope 判断 data_scopes 是否授予该实体的写权限。
// 声明形式：["notes:rw", "links:r"]；不带后缀（如 "notes"）视为 rw。
func HasWriteScope(scopes []string, entity string) bool {
	key := ScopeForEntity(entity)
	if key == "" {
		return false
	}
	for _, raw := range scopes {
		scope := strings.TrimSpace(raw)
		name, perm := scope, "rw"
		if idx := strings.IndexByte(scope, ':'); idx >= 0 {
			name, perm = strings.TrimSpace(scope[:idx]), strings.TrimSpace(scope[idx+1:])
		}
		if !strings.EqualFold(name, key) {
			continue
		}
		if strings.EqualFold(perm, "rw") || strings.EqualFold(perm, "w") {
			return true
		}
	}
	return false
}

// HasReadScope 判断 data_scopes 是否授予该实体的读权限。
// data.pull 只需要读能力：":r" 与 ":rw" 均可，纯 ":w" 不允许读回。
func HasReadScope(scopes []string, entity string) bool {
	key := ScopeForEntity(entity)
	if key == "" {
		return false
	}
	for _, raw := range scopes {
		scope := strings.TrimSpace(raw)
		name, perm := scope, "rw"
		if idx := strings.IndexByte(scope, ':'); idx >= 0 {
			name, perm = strings.TrimSpace(scope[:idx]), strings.TrimSpace(scope[idx+1:])
		}
		if !strings.EqualFold(name, key) {
			continue
		}
		if strings.EqualFold(perm, "rw") || strings.EqualFold(perm, "r") {
			return true
		}
	}
	return false
}

// Record 一条插件业务记录（data.push 的 records[] 元素）。
// Meta 保持原始 JSON，避免主程序理解实体私有字段。
// Content 为大正文（笔记全文），单独落 plugin_bodies，delete 时随之清理。
type Record struct {
	LocalID   string          `json:"local_id"`
	Op        string          `json:"op"`
	Title     string          `json:"title,omitempty"`
	Body      string          `json:"body,omitempty"`
	Content   string          `json:"content,omitempty"`
	Tags      string          `json:"tags,omitempty"`
	Meta      json.RawMessage `json:"meta,omitempty"`
	Rev       int64           `json:"rev,omitempty"`
	CreatedAt string          `json:"created_at,omitempty"`
	UpdatedAt string          `json:"updated_at,omitempty"`
}

// PushRequest 一次批量写入请求（PluginID 由传输层按 Token 绑定值填充，插件不可自证）。
type PushRequest struct {
	PluginID       string
	Entity         string
	IdempotencyKey string
	Records        []Record
}

// ConflictDetail 冲突留痕（主库保留、客户端据此覆盖本地）。
type ConflictDetail struct {
	LocalID   string `json:"local_id"`
	ClientRev int64  `json:"client_rev"`
	ServerRev int64  `json:"server_rev"`
	Reason    string `json:"reason"`
}

// PushResult data.push 的回执（幂等重放返回同一结果）。
type PushResult struct {
	Applied        int              `json:"applied"`
	Skipped        int              `json:"skipped"`
	Conflicts      int              `json:"conflicts"`
	ServerRev      map[string]int64 `json:"server_rev"`
	ConflictDetail []ConflictDetail `json:"conflict_detail"`
}

// AckRequest 回执清理请求。
// 优先按键删除；未给键时按 Before（RFC3339）删除更早的回执；两者皆空则清空本插件全部回执。
type AckRequest struct {
	PluginID        string
	Entity          string
	IdempotencyKeys []string
	Before          string
}

// AckResult data.ack 的回执清理结果。
type AckResult struct {
	Removed int64 `json:"removed"`
}

// PullRequest 一次只读增量拉取请求（data.pull）。
// Cursor 为服务端签发的不透明游标；空串表示从头开始（重装/首次启动重建缓存）。
type PullRequest struct {
	PluginID string
	Entity   string
	Cursor   string
	Limit    int
	// LocalIDs 非空时按 id 精确拉取（冲突回填，≤100 条），忽略 Cursor 且不返回下一页游标。
	LocalIDs []string
}

// PullRecord 主库返回的一条记录（含软删标记与 server_rev）。
type PullRecord struct {
	LocalID   string          `json:"local_id"`
	Title     string          `json:"title,omitempty"`
	Body      string          `json:"body,omitempty"`
	Content   string          `json:"content,omitempty"`
	Tags      string          `json:"tags,omitempty"`
	Meta      json.RawMessage `json:"meta,omitempty"`
	Rev       int64           `json:"rev"`
	Deleted   bool            `json:"deleted,omitempty"`
	CreatedAt string          `json:"created_at,omitempty"`
	UpdatedAt string          `json:"updated_at,omitempty"`
}

// PullResult data.pull 的一页结果。
type PullResult struct {
	Records    []PullRecord `json:"records"`
	NextCursor string       `json:"next_cursor,omitempty"`
	HasMore    bool         `json:"has_more"`
}

// validLocalID 校验 local_id 字符集：字母/数字/中日韩文字 + -_.:@#
// （插件侧主键多为数字、UUID 或 slug；禁止空白、路径分隔符与控制字符）。
func validLocalID(id string) bool {
	if id == "" {
		return false
	}
	for _, r := range id {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r):
		case r == '-' || r == '_' || r == '.' || r == ':' || r == '@' || r == '#':
		default:
			return false
		}
	}
	return true
}

// validIDChars 校验幂等键等标识字符集（比 local_id 更严格：无空白、无路径符）。
func validIDChars(s string) bool {
	for _, r := range s {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r):
		case r == '-' || r == '_' || r == '.' || r == ':':
		default:
			return false
		}
	}
	return true
}
