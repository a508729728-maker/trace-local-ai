package index

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/repository"
	fts "github.com/a508729728-maker/trace-local-ai/internal/search"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// vectorYieldDelay 向量重建期间 FTS 构建每批让路时长：
// 让出 CPU 给 ONNX 推理，FTS 作为补偿性后台任务晚完成无业务影响
const vectorYieldDelay = 2 * time.Second

// FTSBuilder FTS5 全文搜索索引构建器
// 从 PebbleDB 中遍历所有已索引文件，双写：PebbleDB 前缀索引 + FTS5 全文索引
type FTSBuilder struct {
	repo            *repository.SearchRepo
	ftsIndex        *fts.FTSIndex
	logger          *utils.Logger
	indexBuilt      bool
	indexBuilding   bool
	pendingRebuild  bool // 构建中被要求补增量：结束后自动再跑一轮
	mu              sync.RWMutex
	cancelFunc      context.CancelFunc
	vectorBusyCheck func() bool // 向量重建状态检测（须在 BuildAsync 前注入），非 nil 且返回 true 时每批让路
}

// NewFTSBuilder 创建 FTS 索引构建器
func NewFTSBuilder(repo *repository.SearchRepo, ftsIndex *fts.FTSIndex, logger *utils.Logger) *FTSBuilder {
	return &FTSBuilder{
		repo:     repo,
		ftsIndex: ftsIndex,
		logger:   logger,
	}
}

// SetVectorBusyCheck 注入向量重建状态检测回调（须在 BuildAsync 前调用）。
// 返回 true 表示向量插件正处于 initializing/building/merging 重算力阶段，
// FTS 构建每批写完后让出 CPU，避免挤占 ONNX 推理。
func (fb *FTSBuilder) SetVectorBusyCheck(fn func() bool) {
	fb.vectorBusyCheck = fn
}

// BuildAsync 异步构建 FTS5 + 搜索前缀索引
// 遍历所有已索引文件，每 1000 条批量写入一次。
// 不阻塞普通搜索（普通搜索直接遍历 file: 记录即可）。
// 来源：service/search_service.go BuildIndexAsync
func (fb *FTSBuilder) BuildAsync() {
	fb.mu.Lock()
	if fb.indexBuilding || fb.indexBuilt {
		fb.mu.Unlock()
		return
	}
	fb.indexBuilding = true
	fb.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	fb.mu.Lock()
	fb.cancelFunc = cancel
	fb.mu.Unlock()

	go func() {
		startTime := time.Now()
		var records []model.FileIndexRecord
		var buildErr error

		defer func() {
			if r := recover(); r != nil {
				fb.logger.Errorf("[FTSBuilder.BuildAsync] Panic recovered: %v", r)
			}
			cancel()
			fb.mu.Lock()
			fb.indexBuilding = false
			fb.cancelFunc = nil
			// 构建期间被要求补增量：本轮成功后清完成标记再跑一轮（只补新文件）
			pending := fb.pendingRebuild && buildErr == nil
			if pending {
				fb.pendingRebuild = false
				fb.indexBuilt = false
			}
			fb.mu.Unlock()
			fb.logger.Infof("[FTSBuilder.BuildAsync] FTS index goroutine exit: indexBuilding=false, elapsed=%v, records=%d, err=%v",
				time.Since(startTime), len(records), buildErr)
			if pending {
				fb.logger.Info("[FTSBuilder.BuildAsync] pending incremental rebuild detected, restarting")
				fb.BuildAsync()
			}
		}()

		fb.logger.Info("[FTSBuilder.BuildAsync] Starting FTS5 full-text index building")

		// 增量构建判定：FTSIndexed 状态位持久化于 PebbleDB（BatchMarkFTSIndexed 回写），
		// 正常重启时 FTS5 数据与状态位俱在，仅需补增量（通常为 0 条），数秒完成；
		// FTS5 空表（首次运行 / 数据库损坏或被删）时忽略状态位走全量重建，
		// 避免"状态位 true 但 FTS 数据缺失"的永久漏洞。遗漏兜底：reconcile 巡检
		// backfillFTS 精准补 FTSIndexed=false，cleanGhosts 清幽灵。
		fullRebuild := true
		if fb.ftsIndex != nil {
			if rows, err := fb.ftsIndex.GetCount(); err == nil && rows > 0 {
				fullRebuild = false
			}
		}
		if fullRebuild {
			fb.logger.Info("[FTSBuilder.BuildAsync] FTS5 empty/absent -> full rebuild (ignore FTSIndexed flags)")
		} else {
			fb.logger.Info("[FTSBuilder.BuildAsync] FTS5 data present -> incremental build (skip FTSIndexed files)")
		}
		skipped := 0

		// FTS5 批量记录缓冲区（双写：PebbleDB 前缀索引 + FTS5 全文索引）
		var ftsRecords []fts.FileRecord
		// 已成功写入 FTS5 的路径（成功后回写 FTSIndexed 状态位，巡检无需重复补）
		var ftsIndexedPaths []string

		collectPaths := func(rs []model.FileIndexRecord) []string {
			paths := make([]string, 0, len(rs))
			for i := range rs {
				paths = append(paths, rs[i].Path)
			}
			return paths
		}

		iterateErr := fb.repo.IterateAllWithFTSStatus(ctx, func(fileInfo model.FileInfo, ftsIndexed bool) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			// 增量模式跳过已建索引的文件：状态位 true 意味着当年
			// 前缀索引 + FTS5 双写均已成功，重复分词与写入纯属浪费，
			// 且与向量重建争抢 CPU。文件变更走 watcher 增量路径重置状态。
			if !fullRebuild && ftsIndexed {
				skipped++
				return nil
			}

			// 跳过 0B 文件，无实际内容可索引
			if fileInfo.Size == 0 {
				return nil
			}

			record := model.FileIndexRecord{
				Path:         fileInfo.Path,
				Name:         fileInfo.Name,
				LowerPath:    strings.ToLower(fileInfo.Path),
				LowerName:    strings.ToLower(fileInfo.Name),
				Size:         fileInfo.Size,
				ModifiedTime: fileInfo.ModifiedTime,
				CreatedTime:  fileInfo.CreatedTime,
				FileType:     "file",
				Extension:    fileInfo.Extension,
				Attributes:   0,
				Drive:        utils.GetDriveLetter(fileInfo.Path),
				IndexedAt:    time.Now().UnixMilli(),
			}
			records = append(records, record)

			// 收集 FTS5 记录（含 jieba 中文分词增强）
			if fb.ftsIndex != nil {
				// 将文件名进行中文分词后附加到 name 列，使 FTS5 能按中文词语匹配
				// 例: "项目报告.pdf" → name 含 "项目报告.pdf 项目 报告"，搜索"报告"可命中
				// 注意：分词只进 name 列、path 列保持纯净，否则 Search 返回的路径带分词后缀，
				// 会导致 GetFilesByPaths 无法在 PebbleDB 命中（"45 条匹配但返回 0 条" 的根因）。
				indexName := record.Name
				if tokenized := fts.TokenizeChinese(record.Name); tokenized != "" {
					indexName = record.Name + " " + tokenized
				}
				ftsRecords = append(ftsRecords, fts.FileRecord{
					FileID: record.Path,
					Name:   indexName,
					Path:   record.Path,
					Ext:    record.Extension,
				})
			}

			if len(records) >= 1000 {
				if err := fb.repo.BuildSearchIndex(records); err != nil {
					fb.logger.Errorf("[FTSBuilder.BuildAsync] Failed to build search prefix batch: %v", err)
					buildErr = err
				}
				// FTS5 双写
				if fb.ftsIndex != nil && len(ftsRecords) > 0 {
					if err := fb.ftsIndex.BatchIndexFiles(ftsRecords); err != nil {
						fb.logger.Errorf("[FTSBuilder.BuildAsync] Failed to build FTS5 batch: %v", err)
						buildErr = err
					} else {
						// 双写成功，回写 FTSIndexed 状态位（幂等）
						batchPaths := collectPaths(records)
						if err := fb.repo.MarkFTSIndexed(batchPaths); err != nil {
							fb.logger.Warnf("[FTSBuilder.BuildAsync] Failed to mark FTSIndexed batch: %v", err)
						}
						ftsIndexedPaths = append(ftsIndexedPaths, batchPaths...)
					}
					ftsRecords = ftsRecords[:0]
				}
				records = records[:0]

				// 向量优先让路：向量插件重建（initializing/building/merging）时，
				// 每批写完让出 CPU 数秒，避免 jieba 分词 + FTS5 批量写挤占 ONNX
				// 推理算力（实测并发时向量 ETA 暴涨至 6.7 小时）。FTS 是补偿性
				// 后台任务（reconcile 巡检兜底），晚完成无业务影响。
				if fb.vectorBusyCheck != nil && fb.vectorBusyCheck() {
					select {
					case <-time.After(vectorYieldDelay):
					case <-ctx.Done():
						return ctx.Err()
					}
				}
			}

			return nil
		})

		if iterateErr != nil {
			if ctx.Err() != nil {
				fb.logger.Info("[FTSBuilder.BuildAsync] Iteration cancelled by context")
			} else {
				fb.logger.Errorf("[FTSBuilder.BuildAsync] Failed to iterate files: %v", iterateErr)
			}
			buildErr = iterateErr
		}

		if len(records) > 0 {
			if err := fb.repo.BuildSearchIndex(records); err != nil {
				fb.logger.Errorf("[FTSBuilder.BuildAsync] Failed to build final search prefix batch: %v", err)
				buildErr = err
			}
			// FTS5 最终批量写入
			if fb.ftsIndex != nil && len(ftsRecords) > 0 {
				if err := fb.ftsIndex.BatchIndexFiles(ftsRecords); err != nil {
					fb.logger.Errorf("[FTSBuilder.BuildAsync] Failed to build final FTS5 batch: %v", err)
					buildErr = err
				} else {
					// 最终批量双写成功，回写 FTSIndexed 状态位
					finalPaths := collectPaths(records)
					if err := fb.repo.MarkFTSIndexed(finalPaths); err != nil {
						fb.logger.Warnf("[FTSBuilder.BuildAsync] Failed to mark final FTSIndexed batch: %v", err)
					}
					ftsIndexedPaths = append(ftsIndexedPaths, finalPaths...)
				}
			}
		}

		fb.mu.Lock()
		// P0-1：仅在构建全链路成功时才标记完成；失败保持 indexBuilt=false，
		// 下次 BuildAsync 可重跑（避免"失败伪装成功导致永久跳过"）
		if buildErr == nil {
			fb.indexBuilt = true
		}
		fb.mu.Unlock()

		duration := time.Since(startTime)
		fb.logger.Infof("[FTSBuilder.BuildAsync] FTS index %s in %v, records=%d, skipped(already indexed)=%d, fullRebuild=%v, err=%v",
			map[bool]string{true: "completed", false: "FAILED"}[buildErr == nil], duration, len(records), skipped, fullRebuild, buildErr)

		// 诊断日志：验证 FTS5 表实际行数
		if fb.ftsIndex != nil {
			if count, countErr := fb.ftsIndex.GetCount(); countErr == nil {
				fb.logger.Infof("[FTSBuilder.BuildAsync] FTS5 table row count verified: %d rows", count)
				if count == 0 {
					fb.logger.Errorf("[FTSBuilder.BuildAsync] WARNING: FTS5 table is empty after build! Data may not have been inserted.")
				}
			} else {
				fb.logger.Errorf("[FTSBuilder.BuildAsync] Failed to verify FTS5 row count: %v", countErr)
			}
		}
	}()
}

// IsBuilding 检查是否正在构建
func (fb *FTSBuilder) IsBuilding() bool {
	fb.mu.RLock()
	defer fb.mu.RUnlock()
	return fb.indexBuilding
}

// Cancel 取消构建
func (fb *FTSBuilder) Cancel() {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if fb.cancelFunc != nil {
		fb.cancelFunc()
		fb.cancelFunc = nil
	}
}

// IsBuilt 检查是否已构建完成
func (fb *FTSBuilder) IsBuilt() bool {
	fb.mu.RLock()
	defer fb.mu.RUnlock()
	return fb.indexBuilt
}

// ResetBuilt 允许后续再次增量构建。
// 全量/强制索引把新文件写入 Pebble 时不会同步写 FTS5（FTSIndexed 保持 false），
// 而 FTSBuilder 原设计是"整个进程只构建一次"——不重置的话，同一次会话内新索引的
// 文件关键词搜不到，只能等下次启动 30s 后的 Reconcile 巡检 backfill（日志表现为
// "Backfilled N missing FTS records"）。重置后下一次 BuildAsync 按状态位只补新文件。
// 构建进行中不打断当前构建，改为结束后自动补一轮增量。
func (fb *FTSBuilder) ResetBuilt() {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if fb.indexBuilding {
		fb.pendingRebuild = true
		return
	}
	fb.indexBuilt = false
}
