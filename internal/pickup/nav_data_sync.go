package pickup

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/data"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
)

// ==================== 网址导航 → 主程序统一数据面（data.push / data.ack） ====================
// 数据流：nav 本地变更 → outbox.jsonl（磁盘持久化）→ 主程序在线时批量 data.push
//         → 成功后按行 id 删除 outbox 行 + data.ack 清理幂等回执。
//
// 关键约束（《插件数据统一存储与主库唯一真相源_v1.1.md》§7）：
//   - 插件绝不直连 app.db；写入只能走 ParentRPC data.push；
//   - 主程序离线时只追加 outbox，UI 不受影响；启动/重连后自动补齐（开机延迟 3s，闲置 30s 轮询）；
//   - 先确认落库再删队列，失败保留待下次重试（1s→60s 指数退避，10 次后降级为慢重试并告警）；
//   - 单批 ≤100 条、单秒 ≤20 批（批间留 60ms），与主库限流对齐。

const (
	navDataIdleInterval   = 30 * time.Second
	navDataBootDelay      = 3 * time.Second
	navDataMaxBackoff     = 60 * time.Second
	navDataMaxFastRetries = 10
	navDataBatchGap       = 60 * time.Millisecond
	navDataPullGap        = 10 * time.Millisecond
)

// StartNavDataSync 启动 outbox 推送循环（幂等；主程序离线时静默退避）。
func (s *HostService) StartNavDataSync() {
	s.navDataMu.Lock()
	if s.navDataStarted {
		s.navDataMu.Unlock()
		return
	}
	s.navDataStarted = true
	kick := make(chan struct{}, 1)
	stop := make(chan struct{})
	s.navDataKick = kick
	s.navDataStop = stop
	s.navDataMu.Unlock()

	go s.navDataLoop(kick, stop)
}

// kickNavDataSync 唤醒一次即时推送（本地变更后调用；队列满则忽略，由循环兜底）。
// 同时失效在线全量视图，保证下一次列表读取能看到本地新变更（outbox 覆盖层兜底）。
func (s *HostService) kickNavDataSync() {
	s.navRemoteInvalidate()
	s.navDataMu.Lock()
	kick := s.navDataKick
	s.navDataMu.Unlock()
	if kick == nil {
		return
	}
	select {
	case kick <- struct{}{}:
	default:
	}
}

func (s *HostService) stopNavDataSync() {
	s.navDataMu.Lock()
	stop := s.navDataStop
	s.navDataStop = nil
	s.navDataKick = nil
	s.navDataStarted = false
	s.navDataMu.Unlock()
	if stop != nil {
		close(stop)
	}
}

func (s *HostService) navDataLoop(kick <-chan struct{}, stop <-chan struct{}) {
	failures := 0
	timer := time.NewTimer(navDataBootDelay)
	defer timer.Stop()
	for {
		select {
		case <-stop:
			return
		case <-kick:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(0)
			continue
		case <-timer.C:
		}

		pushed, err := s.navDataFlush()
		if err != nil {
			failures++
			if failures == navDataMaxFastRetries {
				s.rt.Emit("nav:data-sync", map[string]interface{}{
					"status":   "degraded",
					"failures": failures,
					"message":  err.Error(),
				})
				if s.rt.Logger != nil {
					s.rt.Logger.Warnf("[NavData] push degraded after %d failures: %v", failures, err)
				}
			}
			timer.Reset(navDataBackoff(failures))
			continue
		}
		if failures > 0 && s.rt.Logger != nil {
			s.rt.Logger.Infof("[NavData] push recovered after %d failure(s)", failures)
		}
		failures = 0
		if pushed > 0 && s.rt.Logger != nil {
			s.rt.Logger.Infof("[NavData] pushed %d record(s) to main db", pushed)
		}
		if pushed > 0 {
			s.navRemoteInvalidate()
		}
		// 推送成功后增量拉取主库变更（多端/重装恢复）；离线失败不参与退避计数。
		if err := s.navDataPull(); err != nil && s.rt.Logger != nil {
			s.rt.Logger.Debugf("[NavData] pull skipped: %v", err)
		}
		timer.Reset(navDataIdleInterval)
	}
}

func navDataBackoff(failures int) time.Duration {
	return outboxBackoff(failures, navDataMaxBackoff)
}

// navDataFlush 把 outbox 中每个 local_id 的最新状态推送到主库。
// 返回值 pushed 为服务端 applied+skipped 数量；err 非空表示本次未完成（保留剩余队列）。
func (s *HostService) navDataFlush() (int, error) {
	s.navDataPushMu.Lock()
	defer s.navDataPushMu.Unlock()

	ns := s.rt.Nav()
	if ns == nil {
		return 0, fmt.Errorf("导航库未初始化")
	}
	entries, err := ns.PendingOutbox()
	if err != nil {
		return 0, err
	}
	if len(entries) == 0 {
		return 0, nil
	}
	client := s.rt.parentRPC()
	if client == nil {
		return 0, fmt.Errorf("主程序未连接")
	}

	pluginID := s.rt.InternalID
	if pluginID == "" {
		pluginID = "nav"
	}
	selected := navSelectLatest(entries)
	covered := navCoveredIDs(entries, selected)

	pushed := 0
	for _, entity := range []string{navEntityCategory, navEntityLink} {
		group := make([]navOutboxEntry, 0, len(selected))
		for _, e := range selected {
			if e.Entity == entity {
				group = append(group, e)
			}
		}
		for start := 0; start < len(group); start += data.MaxBatchRecords {
			end := start + data.MaxBatchRecords
			if end > len(group) {
				end = len(group)
			}
			records := make([]data.Record, 0, end-start)
			ids := make([]int64, 0, end-start)
			for _, e := range group[start:end] {
				records = append(records, navRecordFromOutbox(e))
				ids = append(ids, covered[navOutboxKey(e)]...)
			}
			key := fmt.Sprintf("nav-%d-%d", time.Now().UnixNano(), start)
			reply, err := client.PushPluginData(pluginID, entity, key, records)
			if err != nil {
				// 连接可能已断开（主程序重启/超时）：丢弃客户端，下一轮重新拨号
				s.rt.resetParentRPC()
				return pushed, err
			}
			if reply.Conflicts > 0 && s.rt.Logger != nil {
				s.rt.Logger.Warnf("[NavData] %d conflict(s) on entity=%s, server kept", reply.Conflicts, entity)
			}
			// 先确认落库，再删本地队列（铁律：不得先清队列后推送）
			if err := ns.RemoveOutboxEntries(ids); err != nil {
				return pushed, err
			}
			// 队列清理后再回填：否则 ApplyRemote 会因 outbox 优先而跳过冲突记录。
			if reply.Conflicts > 0 {
				s.navResolveConflicts(client, pluginID, entity, group[start:end], reply.ConflictDetail)
			}
			ns.ApplyServerRevs(entity, reply.ServerRev)
			pushed += reply.Applied + reply.Skipped
			if _, ackErr := client.AckPluginData(pluginID, entity, []string{key}, ""); ackErr != nil && s.rt.Logger != nil {
				s.rt.Logger.Debugf("[NavData] ack failed (non-fatal): %v", ackErr)
			}
			if end < len(group) {
				time.Sleep(navDataBatchGap)
			}
		}
	}
	if pushed > 0 {
		if err := ns.PruneCache(); err != nil && s.rt.Logger != nil {
			s.rt.Logger.Warnf("[NavData] prune cache failed: %v", err)
		}
	}
	return pushed, nil
}

// navDataPull 从主库按实体游标分页拉取变更并合并本地缓存。
// 首次启动/重装（游标为空）退化为全量拉取；失败由调用方降级为本地缓存读取。
func (s *HostService) navDataPull() error {
	ns := s.rt.Nav()
	if ns == nil {
		return fmt.Errorf("导航库未初始化")
	}
	client := s.rt.parentRPC()
	if client == nil {
		return fmt.Errorf("主程序未连接")
	}
	pluginID := s.rt.InternalID
	if pluginID == "" {
		pluginID = "nav"
	}

	pulled := 0
	for _, entity := range []string{navEntityCategory, navEntityLink} {
		cursor := ns.PullCursor(entity)
		for page := 0; page < navRemoteMaxPages; page++ {
			reply, err := client.PullPluginData(pluginID, entity, cursor, navRemotePageSize)
			if err != nil {
				// 连接可能已断开：丢弃客户端，下一轮重新拨号
				s.rt.resetParentRPC()
				return err
			}
			if len(reply.Records) > 0 {
				if _, _, err := ns.ApplyRemote(entity, reply.Records, reply.NextCursor); err != nil {
					return err
				}
				pulled += len(reply.Records)
			}
			if !reply.HasMore || reply.NextCursor == "" || reply.NextCursor == cursor {
				break
			}
			cursor = reply.NextCursor
			time.Sleep(navDataPullGap)
		}
	}
	if pulled > 0 && s.rt.Logger != nil {
		s.rt.Logger.Debugf("[NavData] pulled %d record(s) from main db", pulled)
	}
	return nil
}

// navResolveConflicts 冲突后用 data.pull(local_ids) 精准回填主库版本，避免全量重拉。
func (s *HostService) navResolveConflicts(client *plugin.ParentRPCClient, pluginID, entity string, batch []navOutboxEntry, details []data.ConflictDetail) {
	ids := make([]string, 0, len(batch))
	if len(details) > 0 {
		for _, d := range details {
			if d.LocalID != "" {
				ids = append(ids, d.LocalID)
			}
		}
	}
	if len(ids) == 0 {
		for _, e := range batch {
			ids = append(ids, e.LocalID)
		}
	}
	if len(ids) == 0 {
		return
	}
	reply, err := client.PullPluginDataByIDs(pluginID, entity, ids)
	if err != nil {
		if s.rt.Logger != nil {
			s.rt.Logger.Warnf("[NavData] conflict refill failed (entity=%s): %v", entity, err)
		}
		return
	}
	ns := s.rt.Nav()
	if ns == nil {
		return
	}
	if _, _, err := ns.ApplyRemote(entity, reply.Records, ""); err != nil && s.rt.Logger != nil {
		s.rt.Logger.Warnf("[NavData] conflict refill merge failed (entity=%s): %v", entity, err)
	}
}

// navSelectLatest 每个 entity+local_id 只保留最后一条（upsert 后 delete 以 delete 为准）。
func navSelectLatest(entries []navOutboxEntry) []navOutboxEntry {
	latest := make(map[string]int, len(entries))
	for i := range entries {
		latest[navOutboxKey(entries[i])] = i
	}
	selected := make([]navOutboxEntry, 0, len(latest))
	for i := range entries {
		if latest[navOutboxKey(entries[i])] == i {
			selected = append(selected, entries[i])
		}
	}
	sort.SliceStable(selected, func(i, j int) bool { return selected[i].ID < selected[j].ID })
	return selected
}

// navCoveredIDs 每条选中记录对应的全部历史行 id（推送成功后一并清理）。
func navCoveredIDs(entries []navOutboxEntry, selected []navOutboxEntry) map[string][]int64 {
	sel := make(map[string]struct{}, len(selected))
	for _, e := range selected {
		sel[navOutboxKey(e)] = struct{}{}
	}
	out := make(map[string][]int64, len(selected))
	for _, e := range entries {
		k := navOutboxKey(e)
		if _, ok := sel[k]; ok {
			out[k] = append(out[k], e.ID)
		}
	}
	return out
}

func navOutboxKey(e navOutboxEntry) string { return e.Entity + "|" + e.LocalID }

// navRecordFromOutbox 把 outbox 行转换为 data.Record（字段上限按主库约束预裁剪）。
func navRecordFromOutbox(e navOutboxEntry) data.Record {
	rec := data.Record{
		LocalID:   e.LocalID,
		Op:        e.Op,
		Rev:       e.Rev,
		CreatedAt: e.Payload.CreatedAt,
		UpdatedAt: e.Payload.UpdatedAt,
	}
	if e.Op == data.OpDelete {
		return rec
	}
	rec.Title = truncateNavRunes(e.Payload.Title, data.MaxFieldRunes)
	rec.Body = truncateNavRunes(e.Payload.Body, data.MaxFieldRunes)
	rec.Tags = truncateNavRunes(e.Payload.Tags, data.MaxTagsRunes)
	if len(e.Payload.Meta) > 0 && json.Valid(e.Payload.Meta) {
		rec.Meta = e.Payload.Meta
	}
	return rec
}
