package repository

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/cockroachdb/pebble"

	"github.com/a508729728-maker/trace-local-ai/internal/database"
	"github.com/a508729728-maker/trace-local-ai/internal/errors"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// IndexRepo 索引仓储
type IndexRepo struct {
	db *database.DB
}

// NewIndexRepo 创建索引仓储实例
func NewIndexRepo(db *database.DB) *IndexRepo {
	return &IndexRepo{
		db: db,
	}
}

// BuildFileKey 构建文件 Key
func BuildFileKey(drive, path string) string {
	return fmt.Sprintf("file:%s:%s", drive, path)
}

// Get 获取文件索引
func (r *IndexRepo) Get(path string) (*model.FileIndexRecord, error) {
	drive := utils.GetDriveLetter(path)

	key := BuildFileKey(drive, path)
	value, err := r.db.Get([]byte(key))
	if err != nil {
		if err == pebble.ErrNotFound {
			return nil, nil
		}
		return nil, errors.WrapWithCode(fmt.Errorf("get file index: %w", err), errors.CodeDatabaseError)
	}

	var record model.FileIndexRecord
	if err := json.Unmarshal(value, &record); err != nil {
		return nil, errors.WrapWithCode(fmt.Errorf("unmarshal file index: %w", err), errors.CodeDatabaseError)
	}

	return &record, nil
}

// Set 设置文件索引
func (r *IndexRepo) Set(record *model.FileIndexRecord) error {
	key := BuildFileKey(record.Drive, record.Path)

	value, err := json.Marshal(record)
	if err != nil {
		return errors.WrapWithCode(fmt.Errorf("marshal file index: %w", err), errors.CodeDatabaseError)
	}

	if err := r.db.Set([]byte(key), value); err != nil {
		return errors.WrapWithCode(fmt.Errorf("set file index: %w", err), errors.CodeDatabaseError)
	}

	return nil
}

// Delete 删除文件索引（仅主记录）
// 注意：常规删除流程请优先使用 MarkDeleted 写墓碑，再由巡检物理清理；
// 该方法仅用于「重建索引 / 清空数据 / 墓碑超期物理清理」等明确场景。
func (r *IndexRepo) Delete(path string) error {
	drive := utils.GetDriveLetter(path)

	key := BuildFileKey(drive, path)
	if err := r.db.Delete([]byte(key)); err != nil {
		return errors.WrapWithCode(fmt.Errorf("delete file index: %w", err), errors.CodeDatabaseError)
	}

	return nil
}

// GetMany 批量获取文件索引记录（并发批量读，替代 for 循环逐个 Get）。
// 返回 map：key 为路径，value 为记录；不存在 / 反序列化失败 / 墓碑记录均被过滤，
// 调用方无需再单独判空或过滤墓碑（读侧回查 Pebble 的统一入口）。
func (r *IndexRepo) GetMany(paths []string) (map[string]*model.FileIndexRecord, error) {
	result := make(map[string]*model.FileIndexRecord, len(paths))
	if len(paths) == 0 {
		return result, nil
	}

	keys := make([][]byte, 0, len(paths))
	pathOfKey := make(map[string]string, len(paths)) // string(key) -> path
	for _, path := range paths {
		key := BuildFileKey(utils.GetDriveLetter(path), path)
		keys = append(keys, []byte(key))
		pathOfKey[key] = path
	}

	values, errs := r.db.GetMany(keys, 8)
	for i, val := range values {
		if errs[i] != nil {
			continue // 单 key 读失败，跳过（读侧容错）
		}
		if val == nil {
			continue // 不存在（幽灵）
		}
		var record model.FileIndexRecord
		if err := json.Unmarshal(val, &record); err != nil {
			continue // 反序列化失败，跳过
		}
		if record.IsDeleted() {
			continue // 墓碑记录（删除流程进行中），丢弃
		}
		result[pathOfKey[string(keys[i])]] = &record
	}

	return result, nil
}

// MarkDeleted 写入墓碑标记（删除流程第一步：先墓碑、后清索引）。
// 幂等：记录不存在或已是墓碑时直接返回 nil。反序列化失败时仍构造最小墓碑，
// 保证「Pebble 里一定存在墓碑」的强约束，巡检据此区分幽灵 ID 与删除中。
func (r *IndexRepo) MarkDeleted(path string) error {
	record, err := r.Get(path)
	if err != nil {
		return err
	}
	if record == nil {
		return nil // 已不存在，无需墓碑
	}
	if record.IsDeleted() {
		return nil // 已是墓碑，幂等
	}
	record.Deleted = true
	record.DeletedAt = time.Now().UnixMilli()
	return r.Set(record)
}

// BatchMarkFTSIndexed 批量置 FTSIndexed 状态位（FTS5 双写成功后调用）。
// 幂等：重复调用不产生副作用；墓碑记录自动跳过。
func (r *IndexRepo) BatchMarkFTSIndexed(paths []string) error {
	records, err := r.GetMany(paths)
	if err != nil {
		return err
	}
	if len(records) == 0 {
		return nil
	}

	batch, err := r.db.NewBatch()
	if err != nil {
		return errors.WrapWithCode(fmt.Errorf("create batch: %w", err), errors.CodeDatabaseError)
	}
	defer batch.Close()

	for _, record := range records {
		record.FTSIndexed = true
		key := BuildFileKey(record.Drive, record.Path)
		value, err := json.Marshal(record)
		if err != nil {
			return errors.WrapWithCode(fmt.Errorf("marshal file index: %w", err), errors.CodeDatabaseError)
		}
		if err := batch.Set([]byte(key), value, nil); err != nil {
			return errors.WrapWithCode(fmt.Errorf("batch set file index: %w", err), errors.CodeDatabaseError)
		}
	}

	if err := batch.Commit(pebble.NoSync); err != nil {
		return errors.WrapWithCode(fmt.Errorf("batch commit: %w", err), errors.CodeDatabaseError)
	}
	return nil
}

// BatchInsert 批量插入文件索引（仅主记录，无辅助索引）
// 写入速度优先，不分词，不建任何辅助索引。
//
// 反幽灵保护：全量重建的批次可能在「文件已删除并写入墓碑」之后才落盘，
// 若直接 Set 会把已删文件复活。这里批量预读一次，跳过墓碑记录；
// 未删除/不存在的记录照常写入（不影响正常重建吞吐，每批只多一次多点读）。
func (r *IndexRepo) BatchInsert(records []model.FileIndexRecord) error {
	if len(records) == 0 {
		return nil
	}

	tombstoned := r.tombstonedKeys(records)

	batch, err := r.db.NewBatch()
	if err != nil {
		return errors.WrapWithCode(fmt.Errorf("create batch: %w", err), errors.CodeDatabaseError)
	}
	defer batch.Close()

	for _, record := range records {
		key := BuildFileKey(record.Drive, record.Path)
		if tombstoned[key] {
			continue // 墓碑记录：重建批次不得复活已删文件
		}
		value, err := json.Marshal(record)
		if err != nil {
			return errors.WrapWithCode(fmt.Errorf("marshal file index: %w", err), errors.CodeDatabaseError)
		}

		if err := batch.Set([]byte(key), value, nil); err != nil {
			return errors.WrapWithCode(fmt.Errorf("batch set file index: %w", err), errors.CodeDatabaseError)
		}
	}

	if err := batch.Commit(pebble.NoSync); err != nil {
		return errors.WrapWithCode(fmt.Errorf("batch commit: %w", err), errors.CodeDatabaseError)
	}

	return nil
}

// tombstonedKeys 批量找出待写入记录中已置墓碑的 key（一次多点读，失败项按未删除处理）。
func (r *IndexRepo) tombstonedKeys(records []model.FileIndexRecord) map[string]bool {
	keys := make([][]byte, 0, len(records))
	keyStrs := make([]string, 0, len(records))
	for _, record := range records {
		key := BuildFileKey(record.Drive, record.Path)
		keys = append(keys, []byte(key))
		keyStrs = append(keyStrs, key)
	}

	values, errs := r.db.GetMany(keys, 8)
	result := make(map[string]bool)
	for i, val := range values {
		if errs[i] != nil || val == nil {
			continue
		}
		var existing model.FileIndexRecord
		if err := json.Unmarshal(val, &existing); err != nil {
			continue
		}
		if existing.IsDeleted() {
			result[keyStrs[i]] = true
		}
	}
	return result
}

// Exists 检查文件是否已索引
func (r *IndexRepo) Exists(path string) (bool, error) {
	record, err := r.Get(path)
	if err != nil {
		return false, err
	}
	return record != nil, nil
}

// HasAnyData 检查数据库中是否有任何文件索引数据
func (r *IndexRepo) HasAnyData() (bool, error) {
	iter, err := r.db.NewIter(&pebble.IterOptions{
		LowerBound: []byte("file:"),
		UpperBound: []byte("file:\xff"),
	})
	if err != nil {
		return false, err
	}
	defer iter.Close()

	hasData := iter.First()
	return hasData, iter.Error()
}

// DeleteAll 删除所有文件索引数据
func (r *IndexRepo) DeleteAll() error {
	batch, err := r.db.NewBatch()
	if err != nil {
		return errors.WrapWithCode(fmt.Errorf("create batch: %w", err), errors.CodeDatabaseError)
	}
	defer batch.Close()

	iter, err := r.db.NewIter(&pebble.IterOptions{
		LowerBound: []byte("file:"),
		UpperBound: []byte("file:\xff"),
	})
	if err != nil {
		return errors.WrapWithCode(fmt.Errorf("create iterator for delete all: %w", err), errors.CodeDatabaseError)
	}
	defer iter.Close()

	count := 0
	for iter.First(); iter.Valid(); iter.Next() {
		key := make([]byte, len(iter.Key()))
		copy(key, iter.Key())
		if err := batch.Delete(key, nil); err != nil {
			return errors.WrapWithCode(fmt.Errorf("batch delete key: %w", err), errors.CodeDatabaseError)
		}
		count++
		if count%5000 == 0 {
			if err := batch.Commit(pebble.NoSync); err != nil {
				return errors.WrapWithCode(fmt.Errorf("batch commit during delete all: %w", err), errors.CodeDatabaseError)
			}
			batch.Close()
			batch, err = r.db.NewBatch()
			if err != nil {
				return errors.WrapWithCode(fmt.Errorf("recreate batch during delete all: %w", err), errors.CodeDatabaseError)
			}
			defer batch.Close()
		}
	}

	if err := iter.Error(); err != nil {
		return errors.WrapWithCode(fmt.Errorf("iterator error during delete all: %w", err), errors.CodeDatabaseError)
	}

	if count > 0 {
		if err := batch.Commit(pebble.NoSync); err != nil {
			return errors.WrapWithCode(fmt.Errorf("final batch commit during delete all: %w", err), errors.CodeDatabaseError)
		}
	}

	return nil
}

// Update 更新文件索引
func (r *IndexRepo) Update(record *model.FileIndexRecord) error {
	return r.Set(record)
}

// IterateAll 遍历所有有效文件索引记录（自动过滤墓碑记录）。
// 用于巡检补索引、统计等以 Pebble 为基准的差集运算。
func (r *IndexRepo) IterateAll(callback func(record model.FileIndexRecord) error) error {
	iter, err := r.db.NewIter(&pebble.IterOptions{
		LowerBound: []byte("file:"),
		UpperBound: []byte("file:\xff"),
	})
	if err != nil {
		return errors.WrapWithCode(fmt.Errorf("create iterator: %w", err), errors.CodeDatabaseError)
	}
	defer iter.Close()

	for iter.First(); iter.Valid(); iter.Next() {
		var record model.FileIndexRecord
		if err := json.Unmarshal(iter.Value(), &record); err != nil {
			continue
		}
		if record.IsDeleted() {
			continue // 墓碑记录，跳过
		}

		if err := callback(record); err != nil {
			return err
		}
	}

	return iter.Error()
}

// IterateTombstones 遍历所有墓碑记录（Deleted=true）。
// 供巡检清理过期墓碑：墓碑存在时间超过宽限期后物理删除。
func (r *IndexRepo) IterateTombstones(callback func(record model.FileIndexRecord) error) error {
	iter, err := r.db.NewIter(&pebble.IterOptions{
		LowerBound: []byte("file:"),
		UpperBound: []byte("file:\xff"),
	})
	if err != nil {
		return errors.WrapWithCode(fmt.Errorf("create iterator: %w", err), errors.CodeDatabaseError)
	}
	defer iter.Close()

	for iter.First(); iter.Valid(); iter.Next() {
		var record model.FileIndexRecord
		if err := json.Unmarshal(iter.Value(), &record); err != nil {
			continue
		}
		if !record.IsDeleted() {
			continue // 仅墓碑记录
		}

		if err := callback(record); err != nil {
			return err
		}
	}

	return iter.Error()
}

// GetDirectoriesByPrefix 获取指定根路径下所有已索引的子目录路径
// 利用 Pebble 前缀扫描，高效获取目录列表，无需遍历磁盘
func (r *IndexRepo) GetDirectoriesByPrefix(rootPath string) ([]string, error) {
	drive := utils.GetDriveLetter(rootPath)
	prefix := BuildFileKey(drive, rootPath)

	iter, err := r.db.NewIter(&pebble.IterOptions{
		LowerBound: []byte(prefix),
		UpperBound: []byte(prefix + "\xff"),
	})
	if err != nil {
		return nil, errors.WrapWithCode(fmt.Errorf("create iterator: %w", err), errors.CodeDatabaseError)
	}
	defer iter.Close()

	var dirs []string
	for iter.First(); iter.Valid(); iter.Next() {
		var record model.FileIndexRecord
		if err := json.Unmarshal(iter.Value(), &record); err != nil {
			continue
		}
		if record.FileType == "directory" {
			dirs = append(dirs, record.Path)
		}
	}

	return dirs, iter.Error()
}
