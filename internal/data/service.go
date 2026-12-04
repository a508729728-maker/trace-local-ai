package data

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/a508729728-maker/trace-local-ai/internal/audit"
	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// Service 插件数据面唯一写入口：校验 → 限流 → 落库 → 审计。
//
// 上层（ParentRPC data.push/data.ack）只负责鉴权与参数搬运，
// 任何插件都不得绕过本服务直接触达 app.db（铁律一 / 铁律四）。
type Service struct {
	repo    *Repository
	logger  *utils.Logger
	limiter *pushLimiter
}

// NewService 构造数据服务（repo 为 nil 时返回 nil，调用方跳过注入）。
func NewService(repo *Repository, logger *utils.Logger) *Service {
	if repo == nil {
		return nil
	}
	return &Service{
		repo:    repo,
		logger:  logger,
		limiter: newPushLimiter(),
	}
}

// Close 关闭底层数据库。
func (s *Service) Close() error {
	if s == nil {
		return nil
	}
	return s.repo.Close()
}

// Push 校验并写入一批插件业务数据。
// scopes 为调用方插件在 plugin.json 中声明的 data_scopes；未授予写权限直接拒绝。
func (s *Service) Push(req PushRequest, scopes []string) (PushResult, error) {
	if s == nil {
		return PushResult{}, pkgerrors.WrapWithCode(fmt.Errorf("插件数据服务未初始化"), pkgerrors.ErrParentRPCFail)
	}
	if err := validatePushRequest(&req, scopes); err != nil {
		s.appendAudit(req, PushResult{}, "denied")
		return PushResult{}, err
	}
	if !s.limiter.allow(req.PluginID, MaxPushPerSecond) {
		err := pkgerrors.WrapWithCode(
			fmt.Errorf("插件 %s 写入频率超过 %d 次/秒", req.PluginID, MaxPushPerSecond),
			pkgerrors.ErrRateLimited)
		s.appendAudit(req, PushResult{}, "denied")
		return PushResult{}, err
	}

	res, replayed, err := s.repo.Push(req)
	if err != nil {
		s.appendAudit(req, PushResult{}, "error")
		return PushResult{}, err
	}
	s.appendAudit(req, res, "ok")
	if s.logger != nil {
		if replayed {
			s.logger.Debugf("[PluginData] push replay: plugin=%s entity=%s key=%s", req.PluginID, req.Entity, req.IdempotencyKey)
		} else {
			s.logger.Debugf("[PluginData] push: plugin=%s entity=%s applied=%d skipped=%d conflicts=%d",
				req.PluginID, req.Entity, res.Applied, res.Skipped, res.Conflicts)
		}
	}
	return res, nil
}

// Ack 清理本插件已消费的幂等回执。
func (s *Service) Ack(req AckRequest) (AckResult, error) {
	if s == nil {
		return AckResult{}, pkgerrors.WrapWithCode(fmt.Errorf("插件数据服务未初始化"), pkgerrors.ErrParentRPCFail)
	}
	req.PluginID = strings.TrimSpace(req.PluginID)
	if !validPluginID(req.PluginID) {
		return AckResult{}, pkgerrors.WrapWithCode(
			fmt.Errorf("invalid plugin_id %q", req.PluginID), pkgerrors.ErrDataSchemaInvalid)
	}
	req.Entity = strings.TrimSpace(req.Entity)
	if req.Entity != "" && TableForEntity(req.Entity) == "" {
		return AckResult{}, pkgerrors.WrapWithCode(
			fmt.Errorf("unknown entity %q", req.Entity), pkgerrors.ErrDataSchemaInvalid)
	}

	res, err := s.repo.Ack(req)
	if err != nil {
		return AckResult{}, err
	}
	audit.Append(audit.Entry{
		Category: "plugin_data",
		Skill:    req.PluginID,
		Action:   "data.ack",
		Detail:   fmt.Sprintf("entity=%s removed=%d", req.Entity, res.Removed),
		Result:   "ok",
	})
	return res, nil
}

// Pull 只读分页拉取本插件域内数据（data.pull）。
// 鉴权口径与写入一致：plugin_id 来自 Token 绑定值，data_scopes 必须授予读能力。
func (s *Service) Pull(req PullRequest, scopes []string) (PullResult, error) {
	if s == nil {
		return PullResult{}, pkgerrors.WrapWithCode(fmt.Errorf("插件数据服务未初始化"), pkgerrors.ErrParentRPCFail)
	}
	req.PluginID = strings.TrimSpace(req.PluginID)
	if !validPluginID(req.PluginID) {
		return PullResult{}, pkgerrors.WrapWithCode(
			fmt.Errorf("invalid plugin_id %q", req.PluginID), pkgerrors.ErrDataSchemaInvalid)
	}
	req.Entity = strings.TrimSpace(req.Entity)
	if TableForEntity(req.Entity) == "" {
		return PullResult{}, pkgerrors.WrapWithCode(
			fmt.Errorf("unknown entity %q", req.Entity), pkgerrors.ErrDataSchemaInvalid)
	}
	if !HasReadScope(scopes, req.Entity) {
		return PullResult{}, pkgerrors.WrapWithCode(
			fmt.Errorf("插件 %s 未声明 %s 读权限，拒绝读取 %s", req.PluginID, ScopeForEntity(req.Entity), req.Entity),
			pkgerrors.ErrDataSchemaInvalid)
	}
	req.Cursor = strings.TrimSpace(req.Cursor)
	if utf8.RuneCountInString(req.Cursor) > MaxPullCursorRunes {
		return PullResult{}, pkgerrors.WrapWithCode(
			fmt.Errorf("pull cursor exceeds %d runes", MaxPullCursorRunes), pkgerrors.ErrDataSchemaInvalid)
	}
	if len(req.LocalIDs) > MaxBatchRecords {
		return PullResult{}, pkgerrors.WrapWithCode(
			fmt.Errorf("%d local ids exceeds limit %d", len(req.LocalIDs), MaxBatchRecords),
			pkgerrors.ErrDataBatchTooLarge)
	}
	for i := range req.LocalIDs {
		id := strings.TrimSpace(req.LocalIDs[i])
		if !validLocalID(id) || utf8.RuneCountInString(id) > MaxLocalIDRunes {
			return PullResult{}, pkgerrors.WrapWithCode(
				fmt.Errorf("invalid local_id %q", id), pkgerrors.ErrDataSchemaInvalid)
		}
		req.LocalIDs[i] = id
	}

	res, err := s.repo.Pull(req)
	if err != nil {
		return PullResult{}, err
	}
	if s.logger != nil {
		s.logger.Debugf("[PluginData] pull: plugin=%s entity=%s records=%d has_more=%v",
			req.PluginID, req.Entity, len(res.Records), res.HasMore)
	}
	return res, nil
}

// appendAudit 记录一次 data.push 审计事件（失败静默，不阻断业务）。
func (s *Service) appendAudit(req PushRequest, res PushResult, result string) {
	audit.Append(audit.Entry{
		Category: "plugin_data",
		Skill:    req.PluginID,
		Action:   "data.push",
		Detail: fmt.Sprintf("entity=%s key=%s records=%d applied=%d skipped=%d conflicts=%d",
			req.Entity, req.IdempotencyKey, len(req.Records), res.Applied, res.Skipped, res.Conflicts),
		Result: result,
	})
}

// validatePushRequest 校验并规范化请求（时间/空 meta/默认 op 在此收敛）。
// 任何一条不合法都整批拒绝，绝不部分写入（规范 §4.4）。
func validatePushRequest(req *PushRequest, scopes []string) error {
	req.PluginID = strings.TrimSpace(req.PluginID)
	if !validPluginID(req.PluginID) {
		return pkgerrors.WrapWithCode(fmt.Errorf("invalid plugin_id %q", req.PluginID), pkgerrors.ErrDataSchemaInvalid)
	}

	req.Entity = strings.TrimSpace(req.Entity)
	if TableForEntity(req.Entity) == "" {
		return pkgerrors.WrapWithCode(fmt.Errorf("unknown entity %q", req.Entity), pkgerrors.ErrDataSchemaInvalid)
	}
	if !HasWriteScope(scopes, req.Entity) {
		return pkgerrors.WrapWithCode(
			fmt.Errorf("插件 %s 未声明 %s:rw，拒绝写入 %s", req.PluginID, ScopeForEntity(req.Entity), req.Entity),
			pkgerrors.ErrDataSchemaInvalid)
	}

	req.IdempotencyKey = strings.TrimSpace(req.IdempotencyKey)
	if !validIdempotencyKey(req.IdempotencyKey) {
		return pkgerrors.WrapWithCode(
			fmt.Errorf("invalid idempotency_key %q", req.IdempotencyKey), pkgerrors.ErrDataSchemaInvalid)
	}

	if len(req.Records) > MaxBatchRecords {
		return pkgerrors.WrapWithCode(
			fmt.Errorf("%d records exceeds batch limit %d", len(req.Records), MaxBatchRecords),
			pkgerrors.ErrDataBatchTooLarge)
	}

	return normalizeRecords(req.Records)
}

// normalizeRecords 逐条校验字段长度/字符集/JSON/时间，并就地规范化。
func normalizeRecords(records []Record) error {
	now := time.Now().Format(time.RFC3339Nano)
	seen := make(map[string]struct{}, len(records))

	for i := range records {
		rec := &records[i]

		rec.LocalID = strings.TrimSpace(rec.LocalID)
		if !validLocalID(rec.LocalID) || utf8.RuneCountInString(rec.LocalID) > MaxLocalIDRunes {
			return pkgerrors.WrapWithCode(
				fmt.Errorf("invalid local_id %q", rec.LocalID), pkgerrors.ErrDataSchemaInvalid)
		}
		if _, dup := seen[rec.LocalID]; dup {
			return pkgerrors.WrapWithCode(
				fmt.Errorf("duplicate local_id %q in one batch", rec.LocalID), pkgerrors.ErrDataSchemaInvalid)
		}
		seen[rec.LocalID] = struct{}{}

		rec.Op = strings.TrimSpace(rec.Op)
		if rec.Op == "" {
			rec.Op = OpUpsert
		}
		if rec.Op != OpUpsert && rec.Op != OpDelete {
			return pkgerrors.WrapWithCode(
				fmt.Errorf("invalid op %q for local_id %q", rec.Op, rec.LocalID), pkgerrors.ErrDataSchemaInvalid)
		}
		if rec.Rev < 0 {
			return pkgerrors.WrapWithCode(
				fmt.Errorf("negative rev for local_id %q", rec.LocalID), pkgerrors.ErrDataSchemaInvalid)
		}

		if utf8.RuneCountInString(rec.Title) > MaxFieldRunes {
			return pkgerrors.WrapWithCode(
				fmt.Errorf("title exceeds %d runes for local_id %q", MaxFieldRunes, rec.LocalID),
				pkgerrors.ErrDataSchemaInvalid)
		}
		if utf8.RuneCountInString(rec.Body) > MaxFieldRunes {
			return pkgerrors.WrapWithCode(
				fmt.Errorf("body exceeds %d runes for local_id %q", MaxFieldRunes, rec.LocalID),
				pkgerrors.ErrDataSchemaInvalid)
		}
		if len(rec.Content) > MaxContentBytes {
			return pkgerrors.WrapWithCode(
				fmt.Errorf("content exceeds %d bytes for local_id %q", MaxContentBytes, rec.LocalID),
				pkgerrors.ErrDataSchemaInvalid)
		}
		if utf8.RuneCountInString(rec.Tags) > MaxTagsRunes {
			return pkgerrors.WrapWithCode(
				fmt.Errorf("tags exceeds %d runes for local_id %q", MaxTagsRunes, rec.LocalID),
				pkgerrors.ErrDataSchemaInvalid)
		}

		if len(rec.Meta) == 0 {
			rec.Meta = json.RawMessage("{}")
		} else {
			if len(rec.Meta) > MaxMetaBytes {
				return pkgerrors.WrapWithCode(
					fmt.Errorf("meta exceeds %d bytes for local_id %q", MaxMetaBytes, rec.LocalID),
					pkgerrors.ErrDataSchemaInvalid)
			}
			if !json.Valid(rec.Meta) {
				return pkgerrors.WrapWithCode(
					fmt.Errorf("meta is not valid JSON for local_id %q", rec.LocalID),
					pkgerrors.ErrDataSchemaInvalid)
			}
		}

		updatedAt, err := normalizeTime(rec.UpdatedAt, now)
		if err != nil {
			return pkgerrors.WrapWithCode(
				fmt.Errorf("invalid updated_at for local_id %q: %w", rec.LocalID, err), pkgerrors.ErrDataSchemaInvalid)
		}
		rec.UpdatedAt = updatedAt

		createdAt, err := normalizeTime(rec.CreatedAt, rec.UpdatedAt)
		if err != nil {
			return pkgerrors.WrapWithCode(
				fmt.Errorf("invalid created_at for local_id %q: %w", rec.LocalID, err), pkgerrors.ErrDataSchemaInvalid)
		}
		rec.CreatedAt = createdAt
	}
	return nil
}

// normalizeTime 解析 RFC3339（含纳秒）；空值回落到 fallback。
// 统一格式化为 RFC3339Nano，保证同一时刻在不同批次间可稳定比较。
func normalizeTime(value, fallback string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback, nil
	}
	t, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return "", err
	}
	return t.Format(time.RFC3339Nano), nil
}

// validPluginID 校验插件工厂 id：小写字母/数字/下划线/短横线。
func validPluginID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

// validIdempotencyKey 校验幂等键：非空、长度受限、无空白与路径分隔符。
func validIdempotencyKey(key string) bool {
	if key == "" || utf8.RuneCountInString(key) > MaxIdempotencyKeyRunes {
		return false
	}
	return validIDChars(key)
}

// pushLimiter 单插件写入频率限制（令牌桶，20 次/秒）。
type pushLimiter struct {
	mu      sync.Mutex
	buckets map[string]*limiterBucket
}

type limiterBucket struct {
	tokens float64
	last   time.Time
}

func newPushLimiter() *pushLimiter {
	return &pushLimiter{buckets: make(map[string]*limiterBucket)}
}

// allow 消耗一个令牌；插件数量有限（本地单机），不做过期清理。
func (l *pushLimiter) allow(pluginID string, qps float64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	b, ok := l.buckets[pluginID]
	if !ok {
		b = &limiterBucket{tokens: qps, last: now}
		l.buckets[pluginID] = b
	}
	b.tokens += now.Sub(b.last).Seconds() * qps
	if b.tokens > qps {
		b.tokens = qps
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
