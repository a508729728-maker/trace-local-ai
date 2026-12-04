package service

import (
	"context"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/repository"
	"github.com/a508729728-maker/trace-local-ai/internal/search"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ReconcileService 索引一致性巡检服务
//
// 核心原则：Pebble 是唯一真相源，FTS5/LanceDB 只是挂靠在它身上的二级索引，
// 底层没有跨库事务兜底。程序崩溃/中断可能造成两类脏数据：
//   - 索引残缺（Pebble 有、FTS 无）→ 搜不到 → backfillFTS 补索引
//   - 幽灵 ID（FTS 有、Pebble 无）→ 搜到但读不到 → cleanGhosts 清幽灵
//
// 墓碑机制：删除流程先写墓碑（Deleted=true + DeletedAt），再清二级索引。
// 巡检据此区分「幽灵 ID（需清索引）」与「删除中（勿补索引）」；
// 墓碑超过宽限期后由 purgeTombstones 物理删除。
type ReconcileService struct {
	indexRepo      *repository.IndexRepo
	searchRepo     *repository.SearchRepo
	ftsIndex       *search.FTSIndex
	logger         *utils.Logger
	initialDelay   time.Duration // 启动延迟（等索引/搜索服务就绪）
	interval       time.Duration // 定时巡检间隔
	tombstoneGrace time.Duration // 墓碑宽限期（超期物理删除）
}

// NewReconcileService 创建索引一致性巡检服务
func NewReconcileService(indexRepo *repository.IndexRepo, searchRepo *repository.SearchRepo, ftsIndex *search.FTSIndex, logger *utils.Logger) *ReconcileService {
	return &ReconcileService{
		indexRepo:      indexRepo,
		searchRepo:     searchRepo,
		ftsIndex:       ftsIndex,
		logger:         logger,
		initialDelay:   30 * time.Second,
		interval:       6 * time.Hour,
		tombstoneGrace: 7 * 24 * time.Hour,
	}
}

// Run 启动巡检（阻塞运行，由调用方放入 goroutine）。
// 启动延迟后执行首次全量巡检，之后按 interval 定时巡检。
func (rs *ReconcileService) Run(ctx context.Context) {
	timer := time.NewTimer(rs.initialDelay)
	select {
	case <-ctx.Done():
		timer.Stop()
		return
	case <-timer.C:
	}

	rs.reconcileOnce(ctx)

	ticker := time.NewTicker(rs.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			rs.reconcileOnce(ctx)
		}
	}
}

// reconcileOnce 执行一轮巡检：补索引 → 清幽灵 → 清墓碑
func (rs *ReconcileService) reconcileOnce(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			rs.logger.Errorf("[Reconcile] Panic recovered: %v", r)
		}
	}()

	start := time.Now()
	rs.logger.Info("[Reconcile] Starting index consistency reconcile")

	rs.backfillFTS(ctx)
	rs.cleanGhosts(ctx)
	rs.purgeTombstones(ctx)

	rs.logger.Infof("[Reconcile] Reconcile completed in %v", time.Since(start))
}

// backfillFTS 补索引：遍历 Pebble 活跃记录，FTSIndexed=false 的补写 FTS5 并置位。
// 精准补索引，不盲扫（方案第 2 条「索引状态位」）。
func (rs *ReconcileService) backfillFTS(ctx context.Context) {
	if rs.ftsIndex == nil {
		return
	}

	var needIndex []search.FileRecord
	var paths []string
	var backfilled int

	flush := func() {
		if len(needIndex) == 0 {
			return
		}
		if err := rs.ftsIndex.BatchIndexFiles(needIndex); err != nil {
			rs.logger.Errorf("[Reconcile] Backfill FTS batch failed: %v", err)
			needIndex = needIndex[:0]
			paths = paths[:0]
			return
		}
		if err := rs.indexRepo.BatchMarkFTSIndexed(paths); err != nil {
			rs.logger.Warnf("[Reconcile] Backfill mark FTSIndexed failed: %v", err)
		}
		backfilled += len(paths)
		needIndex = needIndex[:0]
		paths = paths[:0]
	}

	err := rs.indexRepo.IterateAll(func(record model.FileIndexRecord) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if record.FTSIndexed {
			return nil // 已建，跳过
		}
		if record.Size <= 0 {
			return nil // 0B 文件无实际内容，与 FTSBuilder 一致不索引
		}

		// 与 FTSBuilder 保持一致：文件名附加中文分词增强 name 列
		indexName := record.Name
		if tokenized := search.TokenizeChinese(record.Name); tokenized != "" {
			indexName = record.Name + " " + tokenized
		}
		needIndex = append(needIndex, search.FileRecord{
			FileID: record.Path,
			Name:   indexName,
			Path:   record.Path,
			Ext:    record.Extension,
		})
		paths = append(paths, record.Path)

		if len(needIndex) >= 500 {
			flush()
		}
		return nil
	})
	flush()

	if err != nil && ctx.Err() == nil {
		rs.logger.Errorf("[Reconcile] Backfill FTS iterate failed: %v", err)
	}
	if backfilled > 0 {
		rs.logger.Infof("[Reconcile] Backfilled %d missing FTS records", backfilled)
	}
}

// cleanGhosts 清幽灵：FTS5 全量 path 与 Pebble 现有 key（含墓碑）做差集，
// 差集（Pebble 里完全不存在）是真正的幽灵 ID，从 FTS5 中删除。
func (rs *ReconcileService) cleanGhosts(ctx context.Context) {
	if rs.ftsIndex == nil {
		return
	}

	has, err := rs.ftsIndex.HasAny()
	if err != nil {
		rs.logger.Warnf("[Reconcile] FTS HasAny failed: %v", err)
		return
	}
	if !has {
		return // FTS 空表，无幽灵可清
	}

	// 收集 Pebble 现有 key 的 path 集合（活跃 + 墓碑都是有效 key，不算幽灵）
	pebblePaths := make(map[string]struct{})
	err = rs.indexRepo.IterateAll(func(record model.FileIndexRecord) error {
		pebblePaths[record.Path] = struct{}{}
		return nil
	})
	if err != nil {
		rs.logger.Warnf("[Reconcile] Collect active paths failed: %v", err)
		return
	}
	err = rs.indexRepo.IterateTombstones(func(record model.FileIndexRecord) error {
		pebblePaths[record.Path] = struct{}{}
		return nil
	})
	if err != nil {
		rs.logger.Warnf("[Reconcile] Collect tombstone paths failed: %v", err)
		return
	}

	// 游标分页遍历 FTS5 全量 path，差集收集幽灵
	var ghostCount int
	cursor := int64(0)
	for {
		if ctx.Err() != nil {
			return
		}
		paths, next, err := rs.ftsIndex.GetAllPaths(cursor, 1000)
		if err != nil {
			rs.logger.Warnf("[Reconcile] FTS GetAllPaths failed: %v", err)
			return
		}
		var toDelete []string
		for _, p := range paths {
			if _, ok := pebblePaths[p]; !ok {
				toDelete = append(toDelete, p)
			}
		}
		if len(toDelete) > 0 {
			if err := rs.ftsIndex.BatchDeleteFiles(toDelete); err != nil {
				rs.logger.Warnf("[Reconcile] Delete %d ghost FTS records failed: %v", len(toDelete), err)
			} else {
				ghostCount += len(toDelete)
			}
		}
		if next == 0 {
			break
		}
		cursor = next
	}
	if ghostCount > 0 {
		rs.logger.Infof("[Reconcile] Cleaned %d ghost FTS records", ghostCount)
	}
}

// purgeTombstones 清墓碑：墓碑存在时间超过宽限期后物理删除（Pebble + FTS5）。
func (rs *ReconcileService) purgeTombstones(ctx context.Context) {
	graceMs := int64(rs.tombstoneGrace.Milliseconds())
	now := time.Now().UnixMilli()
	var purged int

	err := rs.indexRepo.IterateTombstones(func(record model.FileIndexRecord) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if record.DeletedAt > 0 && now-record.DeletedAt < graceMs {
			return nil // 未到宽限期，保留
		}

		if err := rs.indexRepo.Delete(record.Path); err != nil {
			rs.logger.Warnf("[Reconcile] Failed to purge tombstone %s: %v", record.Path, err)
			return nil
		}
		if rs.ftsIndex != nil {
			if err := rs.ftsIndex.DeleteFile(record.Path); err != nil {
				rs.logger.Warnf("[Reconcile] Failed to purge FTS record for %s: %v", record.Path, err)
			}
		}
		purged++
		return nil
	})

	if err != nil && ctx.Err() == nil {
		rs.logger.Warnf("[Reconcile] Purge tombstones iterate failed: %v", err)
	}
	if purged > 0 {
		rs.logger.Infof("[Reconcile] Purged %d expired tombstones", purged)
	}
}
