package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/cockroachdb/pebble"

	"github.com/a508729728-maker/trace-local-ai/internal/database"
	"github.com/a508729728-maker/trace-local-ai/internal/errors"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// SearchRepo 搜索仓储
type SearchRepo struct {
	db          *database.DB
	ir          *IndexRepo // 复用单一 IndexRepo 实例（替代原方法内 5 处临时构造）
	cachedCount atomic.Int64
	countDirty  atomic.Bool
}

// NewSearchRepo 创建搜索仓储实例
func NewSearchRepo(db *database.DB) *SearchRepo {
	return &SearchRepo{
		db: db,
		ir: NewIndexRepo(db),
	}
}

// AddToHistory 添加搜索历史
func (r *SearchRepo) AddToHistory(query string) error {
	// 限制历史记录数量
	history, err := r.GetHistory(9)
	if err != nil {
		return err
	}

	// 移除重复的查询
	var newHistory []string
	for _, item := range history {
		if item != query {
			newHistory = append(newHistory, item)
		}
	}

	// 添加新查询到开头
	newHistory = append([]string{query}, newHistory...)

	// 保存历史记录
	historyData, err := json.Marshal(newHistory)
	if err != nil {
		return err
	}

	return r.db.Set([]byte("history:queries"), historyData)
}

// GetHistory 获取搜索历史
func (r *SearchRepo) GetHistory(limit int) ([]string, error) {
	value, err := r.db.Get([]byte("history:queries"))
	if err != nil {
		if err == pebble.ErrNotFound {
			return []string{}, nil
		}
		return nil, err
	}

	var history []string
	if err := json.Unmarshal(value, &history); err != nil {
		return nil, err
	}

	if limit > 0 && len(history) > limit {
		history = history[:limit]
	}

	return history, nil
}

// ClearHistory 清除搜索历史
func (r *SearchRepo) ClearHistory() error {
	return r.db.Delete([]byte("history:queries"))
}

// RemoveHistory 移除单条搜索历史
func (r *SearchRepo) RemoveHistory(query string) error {
	history, err := r.GetHistory(0)
	if err != nil {
		return err
	}

	var newHistory []string
	for _, item := range history {
		if item != query {
			newHistory = append(newHistory, item)
		}
	}

	historyData, err := json.Marshal(newHistory)
	if err != nil {
		return err
	}

	return r.db.Set([]byte("history:queries"), historyData)
}

// IterateAll 遍历所有文件记录（流式处理，不累积到切片）
func (r *SearchRepo) IterateAll(ctx context.Context, callback func(model.FileInfo) error) error {
	return r.IterateAllWithFTSStatus(ctx, func(fi model.FileInfo, _ bool) error {
		return callback(fi)
	})
}

// IterateAllWithFTSStatus 遍历所有活跃文件记录并附带 FTSIndexed 状态位。
// 状态位持久化于 PebbleDB 唯一真相源（FileIndexRecord.FTSIndexed），
// 供 FTS 构建器增量跳过已建索引的文件；墓碑记录同样跳过。
func (r *SearchRepo) IterateAllWithFTSStatus(ctx context.Context, callback func(model.FileInfo, bool) error) error {
	iter, err := r.db.NewIter(&pebble.IterOptions{
		LowerBound: []byte("file:"),
		UpperBound: []byte("file:\xff"),
	})
	if err != nil {
		return err
	}
	defer iter.Close()

	for iter.First(); iter.Valid(); iter.Next() {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		var record model.FileIndexRecord
		if err := json.Unmarshal(iter.Value(), &record); err != nil {
			continue
		}
		if record.IsDeleted() {
			continue // 墓碑记录（删除流程进行中），不作为数据源
		}

		fileInfo := model.FileInfo{
			Path:         record.Path,
			Name:         record.Name,
			Size:         record.Size,
			ModifiedTime: record.ModifiedTime,
			CreatedTime:  record.CreatedTime,
			Extension:    record.Extension,
			IsDirectory:  record.FileType == "directory",
			VolumeSerial: record.VolumeSerial,
		}

		if err := callback(fileInfo, record.FTSIndexed); err != nil {
			return err
		}
	}

	return iter.Error()
}

// Search 执行搜索 - 遍历 file: Key，先做 key 字节匹配，命中后才 JSON 反序列化
func (r *SearchRepo) Search(ctx context.Context, query string, filters model.SearchFilters, sortBy string, sortOrder string, limit, offset int) ([]model.FileInfo, int, error) {
	iter, err := r.db.NewIter(&pebble.IterOptions{
		LowerBound: []byte("file:"),
		UpperBound: []byte("file:\xff"),
	})
	if err != nil {
		return nil, 0, err
	}
	defer iter.Close()

	var allResults = make([]model.FileInfo, 0)
	lowerQuery := strings.ToLower(query)
	queryBytes := []byte(lowerQuery)

	for iter.First(); iter.Valid(); iter.Next() {
		if ctx.Err() != nil {
			return allResults, 0, ctx.Err()
		}

		if query != "" {
			if !keyContainsQuery(iter.Key(), queryBytes) {
				continue
			}
		}

		var record model.FileIndexRecord
		if err := json.Unmarshal(iter.Value(), &record); err != nil {
			continue
		}
		if record.IsDeleted() {
			continue // 墓碑记录，不进搜索结果
		}

		if query != "" {
			if !strings.Contains(record.LowerName, lowerQuery) && !strings.Contains(record.LowerPath, lowerQuery) {
				continue
			}
		}

		if !r.filterFile(record, "", filters) {
			continue
		}

		allResults = append(allResults, model.FileInfo{
			Path:         record.Path,
			Name:         record.Name,
			Size:         record.Size,
			ModifiedTime: record.ModifiedTime,
			CreatedTime:  record.CreatedTime,
			Extension:    record.Extension,
			IsDirectory:  record.FileType == "directory",
			VolumeSerial: record.VolumeSerial,
		})
	}

	if err := iter.Error(); err != nil {
		return nil, 0, err
	}

	r.SortResults(allResults, sortBy, sortOrder)

	total := len(allResults)

	// 分页参数防御：Wails 绑定层可直接传入负数，负 offset/limit 会导致切片越界 panic
	start := clampPageOffset(offset, total)
	limit = clampPageLimit(limit)
	end := start + limit
	if end > total {
		end = total
	}

	return allResults[start:end], total, nil
}

const maxSearchPageSize = 10000

func clampPageOffset(offset, total int) int {
	if offset < 0 {
		return 0
	}
	if offset > total {
		return total
	}
	return offset
}

func clampPageLimit(limit int) int {
	if limit < 0 {
		return 0
	}
	if limit > maxSearchPageSize {
		return maxSearchPageSize
	}
	return limit
}

// keyContainsQuery 在 Pebble key 字节上做大小写不敏感的 contains 检查
// key 格式 file:{drive}:{path}，包含了完整路径和文件名，无需 JSON 反序列化即可匹配
func keyContainsQuery(key, query []byte) bool {
	if len(query) == 0 {
		return true
	}
	if len(query) > len(key) {
		return false
	}
	for i := 0; i <= len(key)-len(query); i++ {
		match := true
		for j := 0; j < len(query); j++ {
			kc := key[i+j]
			qc := query[j]
			if kc >= 'A' && kc <= 'Z' {
				kc += 32
			}
			if kc != qc {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

var excludedPathPatterns = []string{
	`$recycle.bin`,
	`system volume information`,
	`\appdata\local\temp`,
	`\appdata\local\packages`,
	`\appdata\local\microsoft\windows\explorer`,
	`\appdata\local\crashdumps`,
	`\appdata\local\d3dscache`,
	`\appdata\local\fontcache`,
	`\appdata\locallow`,
	`\appdata\roaming\microsoft\windows\recent`,
	`\appdata\local\microsoft\windows\inetcache`,
	`\appdata\local\google\chrome\user data\default\cache`,
	`\appdata\local\microsoft\edge\user data\default\cache`,
	`\appdata\local\mozilla\firefox\profiles`,
	`\appdata\local\microsoft\windows\history`,
	`\appdata\local\microsoft\windows\temporary internet files`,
	`\windows\prefetch`,
	`\windows\temp`,
	`\windows\serviceprofiles`,
	`ntuser.dat`,
	`\usrdat`,
	`\usrclass.dat`,
	`thumbcache`,
	`iconcache`,
	`\appdata\local\iconcache`,
}

var cacheFileExtensions = map[string]bool{
	".tmp":        true,
	".temp":       true,
	".log":        true,
	".bak":        true,
	".cache":      true,
	".thumbs.db":  true,
	".ds_store":   true,
	".swp":        true,
	".swo":        true,
	".~":          true,
	".part":       true,
	".crdownload": true,
	".download":   true,
}

// filterFile 过滤文件
func (r *SearchRepo) filterFile(record model.FileIndexRecord, query string, filters model.SearchFilters) bool {
	lowerPath := strings.ToLower(record.Path)
	for _, pattern := range excludedPathPatterns {
		if strings.Contains(lowerPath, pattern) {
			return false
		}
	}

	lowerExt := strings.ToLower(record.Extension)
	if cacheFileExtensions[lowerExt] {
		return false
	}

	if query != "" {
		if !strings.Contains(record.LowerName, strings.ToLower(query)) {
			return false
		}
	}

	// 文件类型过滤
	if len(filters.FileTypes) > 0 {
		extension := strings.ToLower(record.Extension)
		found := false
		for _, ext := range filters.FileTypes {
			if extension == strings.ToLower(ext) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}

	// 大小过滤
	if filters.MinSize > 0 && record.Size < filters.MinSize {
		return false
	}
	if filters.MaxSize > 0 && record.Size > filters.MaxSize {
		return false
	}

	// 时间过滤
	if filters.DateFrom > 0 && record.ModifiedTime < filters.DateFrom {
		return false
	}
	if filters.DateTo > 0 && record.ModifiedTime > filters.DateTo {
		return false
	}

	// 驱动器过滤
	if len(filters.Drives) > 0 {
		found := false
		for _, drive := range filters.Drives {
			if record.Drive == drive {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}

	return true
}

func (r *SearchRepo) SortResults(results []model.FileInfo, sortBy string, sortOrder string) {
	if len(results) == 0 {
		return
	}

	desc := sortOrder != "asc"

	switch sortBy {
	case "name":
		sort.SliceStable(results, func(i, j int) bool {
			if results[i].Name != results[j].Name {
				if desc {
					return results[i].Name > results[j].Name
				}
				return results[i].Name < results[j].Name
			}
			return results[i].Path < results[j].Path
		})
	case "size":
		sort.SliceStable(results, func(i, j int) bool {
			if results[i].Size != results[j].Size {
				if desc {
					return results[i].Size > results[j].Size
				}
				return results[i].Size < results[j].Size
			}
			return results[i].Path < results[j].Path
		})
	case "modified":
		sort.SliceStable(results, func(i, j int) bool {
			if results[i].ModifiedTime != results[j].ModifiedTime {
				if desc {
					return results[i].ModifiedTime > results[j].ModifiedTime
				}
				return results[i].ModifiedTime < results[j].ModifiedTime
			}
			return results[i].Path < results[j].Path
		})
	default:
		sort.SliceStable(results, func(i, j int) bool {
			if results[i].ModifiedTime != results[j].ModifiedTime {
				if desc {
					return results[i].ModifiedTime > results[j].ModifiedTime
				}
				return results[i].ModifiedTime < results[j].ModifiedTime
			}
			return results[i].Path < results[j].Path
		})
	}
}

// GetFileCount 获取文件数量
func (r *SearchRepo) GetFileCount() (int, error) {
	if !r.countDirty.Load() {
		if cached := r.cachedCount.Load(); cached > 0 {
			return int(cached), nil
		}
	}

	iter, err := r.db.NewIter(&pebble.IterOptions{
		LowerBound: []byte("file:"),
		UpperBound: []byte("file:\xff"),
	})
	if err != nil {
		return 0, err
	}
	defer iter.Close()

	count := 0
	for iter.First(); iter.Valid(); iter.Next() {
		// 墓碑记录不计入文件总数（与索引状态栏"已索引文件数"保持一致）
		var record model.FileIndexRecord
		if err := json.Unmarshal(iter.Value(), &record); err != nil {
			continue
		}
		if record.IsDeleted() {
			continue
		}
		count++
	}
	if err := iter.Error(); err != nil {
		return 0, err
	}

	r.cachedCount.Store(int64(count))
	r.countDirty.Store(false)
	return count, nil
}

// InvalidateFileCount 标记文件计数缓存失效
func (r *SearchRepo) InvalidateFileCount() {
	r.countDirty.Store(true)
}

// GetFilesByPaths 根据路径获取文件信息（批量回查 Pebble）
// 方案要求：读侧回查必须批量 Get（Pebble 并发读），替代 for 循环逐个 Get。
// GetMany 内部已过滤幽灵（Pebble 不存在）与墓碑记录，天然防幽灵 ID 进结果。
func (r *SearchRepo) GetFilesByPaths(ctx context.Context, paths []string) ([]model.FileInfo, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if len(paths) == 0 {
		return []model.FileInfo{}, nil
	}

	records, err := r.ir.GetMany(paths)
	if err != nil {
		return nil, err
	}

	// 保持输入顺序输出（FTS 命中的相关性顺序），批量回查后按原序组装
	results := make([]model.FileInfo, 0, len(records))
	for _, path := range paths {
		if ctx != nil && ctx.Err() != nil {
			return results, ctx.Err()
		}
		record, ok := records[path]
		if !ok {
			continue // 幽灵或墓碑
		}
		results = append(results, model.FileInfo{
			Path:         record.Path,
			Name:         record.Name,
			Size:         record.Size,
			ModifiedTime: record.ModifiedTime,
			CreatedTime:  record.CreatedTime,
			Extension:    record.Extension,
			IsDirectory:  record.FileType == "directory",
			VolumeSerial: record.VolumeSerial,
		})
	}

	return results, nil
}

// FilterFile 公开的过滤器方法（供 SearchService 调用）
func (r *SearchRepo) FilterFile(path string, filters model.SearchFilters) bool {
	indexRepo := NewIndexRepo(r.db)
	record, err := indexRepo.Get(path)
	if err != nil || record == nil {
		return false
	}
	return r.filterFile(*record, "", filters)
}

// BuildSearchIndex 为文件记录构建 Pebble 前缀搜索索引
func (r *SearchRepo) BuildSearchIndex(records []model.FileIndexRecord) error {
	if len(records) == 0 {
		return nil
	}

	const subBatchSize = 100

	for i := 0; i < len(records); i += subBatchSize {
		end := i + subBatchSize
		if end > len(records) {
			end = len(records)
		}
		subRecords := records[i:end]

		batch, batchErr := r.db.NewBatch()
		if batchErr != nil {
			return errors.WrapWithCode(fmt.Errorf("create batch search index: %w", batchErr), errors.CodeDatabaseError)
		}

		for _, record := range subRecords {
			nameTerms := tokenizeForRepo(record.Name)
			for _, term := range nameTerms {
				if len(term) < 1 {
					continue
				}
				key := []byte(fmt.Sprintf("search:%s:%s", term, record.Path))
				if err := batch.Set(key, []byte{}, nil); err != nil {
					batch.Close()
					return errors.WrapWithCode(fmt.Errorf("batch set search index: %w", err), errors.CodeDatabaseError)
				}
			}

			pathTerms := tokenizePathForRepo(record.Path)
			for _, term := range pathTerms {
				if len(term) < 1 {
					continue
				}
				key := []byte(fmt.Sprintf("search:path:%s:%s", term, record.Path))
				if err := batch.Set(key, []byte{}, nil); err != nil {
					batch.Close()
					return errors.WrapWithCode(fmt.Errorf("batch set search index: %w", err), errors.CodeDatabaseError)
				}
			}
		}

		if err := batch.Commit(pebble.NoSync); err != nil {
			batch.Close()
			return errors.WrapWithCode(fmt.Errorf("batch commit search index: %w", err), errors.CodeDatabaseError)
		}
		batch.Close()
	}

	return nil
}

// SearchByPrefix 通过前缀扫描搜索文件路径列表
// 注意：仅测试专用（tests/search_test.go 使用），无生产调用方（§4.4 冗余清理 A-1-9）。
func (r *SearchRepo) SearchByPrefix(query string, limit int) ([]string, error) {
	lowerQuery := strings.ToLower(query)
	prefix := []byte("search:" + lowerQuery)
	upperBound := prefixNext(prefix)

	iter, err := r.db.NewIter(&pebble.IterOptions{
		LowerBound: prefix,
		UpperBound: upperBound,
	})
	if err != nil {
		return nil, err
	}
	defer iter.Close()

	seen := make(map[string]bool)
	var paths []string

	for iter.First(); iter.Valid(); iter.Next() {
		key := string(iter.Key())
		if !strings.HasPrefix(key, "search:") {
			continue
		}
		rest := key[len("search:"):]
		colonIdx := strings.Index(rest, ":")
		if colonIdx < 0 {
			continue
		}
		filePath := rest[colonIdx+1:]
		if seen[filePath] {
			continue
		}
		seen[filePath] = true
		paths = append(paths, filePath)
		if limit > 0 && len(paths) >= limit {
			break
		}
	}

	return paths, iter.Error()
}

// prefixNext 计算前缀扫描的上界
func prefixNext(prefix []byte) []byte {
	next := make([]byte, len(prefix))
	copy(next, prefix)
	for i := len(next) - 1; i >= 0; i-- {
		next[i]++
		if next[i] != 0 {
			return next
		}
	}
	return append(prefix, 0xff)
}

// tokenizeForRepo 分词（Repository 层使用）
func tokenizeForRepo(text string) []string {
	words := strings.FieldsFunc(text, func(r rune) bool {
		return r == ' ' || r == '_' || r == '-' || r == '.' ||
			r == '(' || r == ')' || r == '[' || r == ']' ||
			r == '{' || r == '}' || r == ',' || r == ';' ||
			r == ':' || r == '!' || r == '?'
	})

	filtered := make([]string, 0, len(words))
	for _, word := range words {
		if word != "" {
			filtered = append(filtered, strings.ToLower(word))
		}
	}
	return filtered
}

// tokenizePathForRepo 路径分词（Repository 层使用）
func tokenizePathForRepo(path string) []string {
	sep := []string{"/", "\\"}
	result := []string{path}

	for _, s := range sep {
		var temp []string
		for _, word := range result {
			temp = append(temp, strings.Split(word, s)...)
		}
		result = temp
	}

	filtered := make([]string, 0, len(result))
	for _, word := range result {
		if word != "" {
			filtered = append(filtered, strings.ToLower(word))
		}
	}
	return filtered
}

// FastSearch 基于前缀索引的快速搜索
func (r *SearchRepo) FastSearch(ctx context.Context, query string, filters model.SearchFilters, limit int, offset int) ([]model.FileInfo, int, error) {
	if query == "" {
		return r.Search(ctx, "", filters, "", "", limit, offset)
	}

	terms := tokenizeForRepo(query)
	if len(terms) == 0 {
		return []model.FileInfo{}, 0, nil
	}

	candidates := r.prefixScan(terms[0])
	if len(candidates) == 0 {
		return []model.FileInfo{}, 0, nil
	}

	for i := 1; i < len(terms); i++ {
		termCandidates := r.prefixScan(terms[i])
		candidates = intersect(candidates, termCandidates)
		if len(candidates) == 0 {
			return []model.FileInfo{}, 0, nil
		}
	}

	return r.fetchResults(ctx, candidates, filters, limit, offset)
}

// prefixScan 扫描前缀索引获取候选路径
func (r *SearchRepo) prefixScan(term string) map[string]bool {
	prefix := []byte("search:" + term + ":")
	upperBound := prefixNext(prefix)

	iter, err := r.db.NewIter(&pebble.IterOptions{
		LowerBound: prefix,
		UpperBound: upperBound,
	})
	if err != nil {
		return map[string]bool{}
	}
	defer iter.Close()

	results := make(map[string]bool)
	for iter.First(); iter.Valid(); iter.Next() {
		key := string(iter.Key())
		// key 格式: search:{term}:{path}
		// 使用 SplitN(3) 避免路径中冒号（如 C:）被拆分
		parts := strings.SplitN(key, ":", 3)
		if len(parts) >= 3 {
			results[parts[2]] = true
		}
	}
	return results
}

// intersect 求两个集合的交集
func intersect(a, b map[string]bool) map[string]bool {
	result := make(map[string]bool)
	for k := range a {
		if b[k] {
			result[k] = true
		}
	}
	return result
}

// fetchResults 获取候选路径对应的文件信息并应用过滤（批量回查 Pebble）
// 方案要求：读侧回查批量 Get。GetMany 已过滤幽灵与墓碑，后续过滤仅做业务过滤。
func (r *SearchRepo) fetchResults(ctx context.Context, candidates map[string]bool, filters model.SearchFilters, limit int, offset int) ([]model.FileInfo, int, error) {
	results := make([]model.FileInfo, 0, limit)
	skipped := 0

	sortedPaths := make([]string, 0, len(candidates))
	for path := range candidates {
		sortedPaths = append(sortedPaths, path)
	}
	sort.Strings(sortedPaths)

	// 一次性批量回查全部候选，避免逐个 Get 的串行 IO
	records, err := r.ir.GetMany(sortedPaths)
	if err != nil {
		return nil, len(candidates), err
	}

	for _, path := range sortedPaths {
		if ctx != nil && ctx.Err() != nil {
			return results, len(candidates), ctx.Err()
		}

		record, ok := records[path]
		if !ok {
			continue // 幽灵或墓碑，跳过
		}

		if !r.filterFile(*record, "", filters) {
			continue
		}

		if skipped < offset {
			skipped++
			continue
		}

		results = append(results, model.FileInfo{
			Path:         record.Path,
			Name:         record.Name,
			Size:         record.Size,
			ModifiedTime: record.ModifiedTime,
			CreatedTime:  record.CreatedTime,
			Extension:    record.Extension,
			IsDirectory:  record.FileType == "directory",
			VolumeSerial: record.VolumeSerial,
		})

		if len(results) >= limit {
			break
		}
	}

	return results, len(candidates), nil
}

// MarkFTSIndexed 批量置 FTSIndexed 状态位（委托 IndexRepo，供 FTS 构建器回写状态）
func (r *SearchRepo) MarkFTSIndexed(paths []string) error {
	return r.ir.BatchMarkFTSIndexed(paths)
}

// GetMany 批量回查 Pebble 主存储（过滤幽灵与墓碑记录）。
// 供混合搜索语义结果过滤使用：语义索引只存 ID，命中后必须回查 Pebble 才能确认文件真实存在。
func (r *SearchRepo) GetMany(paths []string) map[string]*model.FileIndexRecord {
	records, _ := r.ir.GetMany(paths)
	return records
}
