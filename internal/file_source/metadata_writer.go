package file_source

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// IndexStore 索引存储接口（MetadataWriter 依赖此接口而非具体类型，便于单元测试 mock）
type IndexStore interface {
	Set(record *model.FileIndexRecord) error
	Delete(path string) error
	// MarkDeleted 写入墓碑标记（软删除）。
	// 删除流程约定：先写墓碑（Pebble 落盘）→ 再清 FTS5/LanceDB 二级索引 → 巡检兜底物理清理。
	// 崩溃后墓碑仍在，读侧回查 Pebble 时墓碑记录被丢弃，不会产生幽灵 ID。
	MarkDeleted(path string) error
}

// SearchCache 搜索缓存接口（MetadataWriter 需要通知缓存失效）
type SearchCache interface {
	InvalidateFileCount()
}

// GenerationGuard 索引代次守卫（由 repository.IndexGeneration 实现）。
// 增量写入在任务开始快照代次，落盘前校验；代次推进说明期间发生全量重建，
// 此时陈旧写入直接丢弃，防止把已删文件/旧元数据写回。
type GenerationGuard interface {
	Current() uint64
	IsStale(snapshot uint64) bool
}

// MetadataWriter 文件元数据写入器
// 将扫描/监控发现的文件元数据写入持久层（PebbleDB）
type MetadataWriter struct {
	indexRepo         IndexStore
	searchRepo        SearchCache
	logger            *utils.Logger
	afterWriteFn      func(path string) error
	afterDeleteFn     func(path string) error
	onCacheInvalidate func(path string) // P1-5：文件变更后定向失效搜索缓存
	generation        GenerationGuard   // 索引代次守卫（可选；nil 时不做代次校验）
}

// NewMetadataWriter 创建文件元数据写入器实例
func NewMetadataWriter(indexRepo IndexStore, searchRepo SearchCache, logger *utils.Logger) *MetadataWriter {
	return &MetadataWriter{
		indexRepo:  indexRepo,
		searchRepo: searchRepo,
		logger:     logger,
	}
}

// SetAfterWriteHook 设置写入后回调（用于触发向量索引增量更新等）
func (mw *MetadataWriter) SetAfterWriteHook(fn func(path string) error) {
	mw.afterWriteFn = fn
}

// SetAfterDeleteHook 设置删除后回调（用于触发向量索引增量删除等，P1-5）
func (mw *MetadataWriter) SetAfterDeleteHook(fn func(path string) error) {
	mw.afterDeleteFn = fn
}

// SetCacheInvalidateHook 设置缓存失效回调（P1-5）
// 文件写入/删除成功后通知上层按路径定向失效搜索缓存，保证「文件变更后缓存即时失效」。
func (mw *MetadataWriter) SetCacheInvalidateHook(fn func(path string)) {
	mw.onCacheInvalidate = fn
}

// SetGenerationGuard 注入索引代次守卫（Watcher 构造时从 IndexService 取同一实例）。
func (mw *MetadataWriter) SetGenerationGuard(g GenerationGuard) {
	mw.generation = g
}

// maxIncrementalFileSize 增量索引单文件大小上限（超过视为超大二进制，跳过元数据与向量化）
const maxIncrementalFileSize int64 = 200 << 20 // 200MB

// WriteFile 写入文件元数据
// 调用 os.Stat 获取文件信息，构造 FileIndexRecord 写入 IndexRepo
func (mw *MetadataWriter) WriteFile(path string) error {
	// 代次快照：必须在任何慢操作（os.Stat/卷序列号/批量队列延迟）之前取，
	// 这样才能识别「任务开始后发生过全量重建」的陈旧写入。
	var genSnapshot uint64
	if mw.generation != nil {
		genSnapshot = mw.generation.Current()
	}

	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			// 文件已不存在，写入墓碑标记（软删除，等巡检物理清理）
			return mw.indexRepo.MarkDeleted(path)
		}
		return err
	}

	// 跳过 0B 文件，无实际内容可索引
	if info.Size() == 0 {
		if mw.logger != nil {
			mw.logger.Debugf("MetadataWriter: skipping 0B file: %s", path)
		}
		return nil
	}

	// 跳过超大文件（安装包/虚拟磁盘等），防止增量向量化拖垮内存
	if info.Size() > maxIncrementalFileSize {
		if mw.logger != nil {
			mw.logger.Debugf("MetadataWriter: skipping oversize file (%d bytes): %s", info.Size(), path)
		}
		return nil
	}

	ext := strings.ToLower(filepath.Ext(path))
	drive := utils.GetDriveLetter(path)
	volumeSerial := utils.GetVolumeSerial(path)

	record := model.FileIndexRecord{
		Path:         path,
		Name:         info.Name(),
		LowerPath:    strings.ToLower(path),
		LowerName:    strings.ToLower(info.Name()),
		Size:         info.Size(),
		ModifiedTime: info.ModTime().UnixMilli(),
		CreatedTime:  info.ModTime().UnixMilli(),
		FileType:     "file",
		Extension:    ext,
		Attributes:   0,
		Drive:        drive,
		VolumeSerial: volumeSerial,
		IndexedAt:    time.Now().UnixMilli(),
	}

	if mw.generation != nil && mw.generation.IsStale(genSnapshot) {
		// 期间已触发全量重建：本次基于旧快照的写入作废，交由重建扫描统一写入
		if mw.logger != nil {
			mw.logger.Debugf("MetadataWriter: drop stale write (generation advanced): %s", path)
		}
		return nil
	}

	if err := mw.indexRepo.Set(&record); err != nil {
		return err
	}

	if mw.searchRepo != nil {
		mw.searchRepo.InvalidateFileCount()
	}

	if mw.onCacheInvalidate != nil {
		mw.onCacheInvalidate(path)
	}

	if mw.logger != nil {
		mw.logger.Debugf("MetadataWriter: written %s", path)
	}

	if mw.afterWriteFn != nil {
		_ = mw.afterWriteFn(path)
	}

	return nil
}

// DeleteFile 删除文件元数据（软删除：写入墓碑标记）
// 墓碑先落盘，二级索引（FTS5/LanceDB）由上层清理，巡检兜底物理删除。
func (mw *MetadataWriter) DeleteFile(path string) error {
	if err := mw.indexRepo.MarkDeleted(path); err != nil {
		return err
	}

	if mw.searchRepo != nil {
		mw.searchRepo.InvalidateFileCount()
	}

	if mw.onCacheInvalidate != nil {
		mw.onCacheInvalidate(path)
	}

	if mw.logger != nil {
		mw.logger.Debugf("MetadataWriter: deleted %s", path)
	}

	if mw.afterDeleteFn != nil {
		_ = mw.afterDeleteFn(path)
	}

	return nil
}
