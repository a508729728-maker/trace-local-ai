// Package search 搜索执行引擎
// 从 SearchService 中提取关键词搜索、语义搜索、混合搜索逻辑，
// 实现"执行系统与文件源系统独立"的架构优化。
package search

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/execution"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/repository"
	fts "github.com/a508729728-maker/trace-local-ai/internal/search"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// KeywordSearcher 关键词搜索引擎
// 实现三层降级：L1 FTS5全文搜索 → L2 PebbleDB前缀索引 → L3 全表扫描
type KeywordSearcher struct {
	repo     *repository.SearchRepo
	ftsIndex *fts.FTSIndex
	ranker   *execution.Ranker
	logger   *utils.Logger
	heat     execution.HeatProvider // 阶段三 §2.6：同覆盖度内的平手裁决
}

// NewKeywordSearcher 创建关键词搜索引擎实例
func NewKeywordSearcher(repo *repository.SearchRepo, ftsIndex *fts.FTSIndex, ranker *execution.Ranker, logger *utils.Logger) *KeywordSearcher {
	return &KeywordSearcher{
		repo:     repo,
		ftsIndex: ftsIndex,
		ranker:   ranker,
		logger:   logger,
	}
}

// SetFTSIndex 设置 FTS5 索引（由外部在初始化完成后注入）
func (ks *KeywordSearcher) SetFTSIndex(idx *fts.FTSIndex) {
	ks.ftsIndex = idx
}

// SetHeatProvider 注入热度提供者（阶段三 §2.6，nil 表示不做热度加权）。
func (ks *KeywordSearcher) SetHeatProvider(p execution.HeatProvider) {
	ks.heat = p
}

// KeywordResult 关键词搜索结果
type KeywordResult struct {
	Files []model.FileInfo
	Total int
}

// Search 执行关键词搜索（三层降级），返回分页后的搜索结果。
// 当 req.SortBy 为 "relevance" 或空时使用三层降级 + 排序器权重排序；
// 其他排序类型（name/size/modified）直接走全表扫描。
func (ks *KeywordSearcher) Search(ctx context.Context, req *model.SearchRequest) (*KeywordResult, error) {
	if req.SortBy == "relevance" || req.SortBy == "" {
		// 三层降级取全量（MaxSearchResults 上限），再权重排序 + 内存分页
		files, total, coverage, err := ks.searchWithDegradation(ctx, req, execution.MaxSearchResults, 0)
		if err != nil {
			return nil, fmt.Errorf("keyword search failed: %w", err)
		}
		ks.applyRelevanceRanking(files, coverage, req.Query)
		return ks.paginateKeywordResult(files, total, req), nil
	}

	// 非相关性排序（name/size/modified）：FastSearch 不支持排序，直接用全表扫描
	files, total, err := ks.repo.Search(ctx, req.Query, req.Filters, req.SortBy, req.SortOrder, req.Limit, req.Offset)
	if err != nil {
		return nil, fmt.Errorf("keyword search failed: %w", err)
	}
	for i := range files {
		files[i].From = "keyword"
	}
	return &KeywordResult{Files: files, Total: total}, nil
}

// SearchWithFallback 执行关键词搜索（含 FTS5 短路路径，用于混合搜索内部调用）。
// 混合搜索需要独立的 fallback 链路，且分页逻辑与独立 Search 不同。
// 返回 (files, total, error)。
func (ks *KeywordSearcher) SearchWithFallback(ctx context.Context, req *model.SearchRequest) ([]model.FileInfo, int, error) {
	files, total, coverage, err := ks.searchWithDegradation(ctx, req, req.Limit, req.Offset)
	if err != nil {
		return nil, 0, err
	}
	// FTS 命中路径时用覆盖度排序（影响混合搜索 RRF 融合的排名输入）
	ks.applyRelevanceRanking(files, coverage, req.Query)
	for i := range files {
		files[i].From = "keyword"
	}
	return files, total, nil
}

// applyRelevanceRanking 相关性排序：有 FTS 覆盖度时以覆盖度为主因子（命中更多
// 分词的文档排前），同覆盖度内按权重降序；无覆盖度（L2/L3 降级路径）按权重排序。
//
// 阶段三 §2.6：同覆盖度/同权重内的平手裁决引入 heatBoost = 1 + α × normalizedHeat
// （仅候选集 Top 20% 有值）。热度不可用时 heat 为 nil，行为与阶段二逐字一致。
func (ks *KeywordSearcher) applyRelevanceRanking(files []model.FileInfo, coverage map[string]int, query string) {
	if len(files) < 2 {
		return
	}
	heat := ks.heatScores(files)
	if coverage == nil && heat == nil {
		ks.ranker.SortByWeight(files, query)
		return
	}
	type ranked struct {
		file model.FileInfo
		tier int
		cov  int
		w    float64
	}
	rankedFiles := make([]ranked, len(files))
	for i, f := range files {
		w := ks.ranker.CalcFileWeight(query, f)
		if h, ok := heat[f.Path]; ok {
			w *= 1 + execution.HeatRankBoost*h
		}
		rankedFiles[i] = ranked{file: f, tier: execution.FilenameTier(query, f.Path), cov: coverage[f.Path], w: w}
	}
	sort.SliceStable(rankedFiles, func(i, j int) bool {
		// P1 档位前置：文件名命中优先，再按原覆盖度/权重决胜负
		if rankedFiles[i].tier != rankedFiles[j].tier {
			return rankedFiles[i].tier > rankedFiles[j].tier
		}
		if rankedFiles[i].cov != rankedFiles[j].cov {
			return rankedFiles[i].cov > rankedFiles[j].cov
		}
		if rankedFiles[i].w != rankedFiles[j].w {
			return rankedFiles[i].w > rankedFiles[j].w
		}
		return rankedFiles[i].file.Path < rankedFiles[j].file.Path
	})
	for i, rf := range rankedFiles {
		files[i] = rf.file
	}
}

// heatScores 批量取候选集热度。未注入/无候选/提供方返回空时均为 nil（退化为纯权重排序）。
func (ks *KeywordSearcher) heatScores(files []model.FileInfo) map[string]float64 {
	if ks.heat == nil || len(files) == 0 {
		return nil
	}
	paths := make([]string, len(files))
	for i := range files {
		paths[i] = files[i].Path
	}
	if scores := ks.heat.HeatScores(paths); len(scores) > 0 {
		return scores
	}
	return nil
}

// searchWithDegradation 三层降级核心（§4.4 重复逻辑合并：Search / SearchWithFallback 双降级链共用）。
// L1: FTS5 全文搜索（支持中文分词 + BM25 + 覆盖度）→ L2: PebbleDB 前缀索引（FastSearch）→ L3: 全表扫描兜底。
// limit/offset 由调用方传入：Search 取全量（MaxSearchResults）后内存分页，SearchWithFallback 直接数据库分页。
// coverage 为 FTS 多词覆盖度（path → 命中分词数），仅 L1 命中时非 nil。
func (ks *KeywordSearcher) searchWithDegradation(ctx context.Context, req *model.SearchRequest, limit, offset int) ([]model.FileInfo, int, map[string]int, error) {
	// L1: FTS5 全文搜索
	if ks.ftsIndex != nil && req.Query != "" {
		files, total, coverage, err := ks.FTSSearch(ctx, req)
		if err == nil && len(files) > 0 {
			return files, total, coverage, nil
		}
		if err != nil {
			ks.logger.Debugf("[Search] FTS5 search failed, falling back to prefix index: %v", err)
		}
	}

	// L2: PebbleDB 前缀索引加速（FastSearch）
	files, total, err := ks.repo.FastSearch(ctx, req.Query, req.Filters, limit, offset)
	if err != nil || len(files) == 0 {
		if err != nil {
			ks.logger.Debugf("[Search] FastSearch failed, falling back to full scan: %v", err)
		}
		// L3: 全表扫描兜底
		files, total, err = ks.repo.Search(ctx, req.Query, req.Filters, req.SortBy, req.SortOrder, limit, offset)
	}
	return files, total, nil, err
}

// FTSSearch 执行 FTS5 全文搜索，返回 FileInfo 列表、总数和多词覆盖度。
// 耗时分解日志：区分 fts（FTS5 查询+扫描）/ fetch（PebbleDB 回表）/ filter（过滤）三段，
// 并输出 matched→hit→miss 数量，用于定位"匹配多但返回 0"类问题。
func (ks *KeywordSearcher) FTSSearch(ctx context.Context, req *model.SearchRequest) ([]model.FileInfo, int, map[string]int, error) {
	ks.logger.Infof("[FTS5] Search query: %s", req.Query)

	t0 := time.Now()
	paths, coverageSlice, err := ks.ftsIndex.SearchWithCoverage(req.Query, execution.MaxSearchResults)
	ftsDur := time.Since(t0)
	if err != nil {
		ks.logger.Warnf("[FTS5] Search failed: %v", err)
		return nil, 0, nil, err
	}
	ks.logger.Infof("[FTS5] Search results: %d paths matched (fts=%dms)", len(paths), ftsDur.Milliseconds())

	// 诊断：FTS5 返回 0 结果时，打印 FTS5 表总行数用于排查
	if len(paths) == 0 {
		if count, countErr := ks.ftsIndex.GetCount(); countErr == nil {
			ks.logger.Warnf("[FTS5] 0 results returned, FTS5 table has %d total rows — check tokenizer/query compatibility", count)
		}
		return nil, 0, nil, nil
	}

	// 覆盖度 slice → map（按 path 键控，回表 miss 的路径自然被跳过）
	var coverage map[string]int
	if len(coverageSlice) == len(paths) {
		coverage = make(map[string]int, len(paths))
		for i, p := range paths {
			coverage[p] = coverageSlice[i]
		}
	}

	// 从 PebbleDB 获取匹配路径的完整文件元数据（保持 FTS 相关性顺序）
	t1 := time.Now()
	files, err := ks.repo.GetFilesByPaths(ctx, paths)
	fetchDur := time.Since(t1)
	if err != nil {
		return nil, 0, nil, err
	}

	// 应用过滤器
	t2 := time.Now()
	filtered := make([]model.FileInfo, 0, len(files))
	for _, f := range files {
		if !ks.repo.FilterFile(f.Path, req.Filters) {
			continue
		}
		filtered = append(filtered, f)
	}
	filterDur := time.Since(t2)

	ks.logger.Infof("[FTS5] breakdown: query=%q, fts=%dms, fetch=%dms(matched=%d,hit=%d,miss=%d), filter=%dms, afterFilter=%d",
		req.Query, ftsDur.Milliseconds(), fetchDur.Milliseconds(), len(paths), len(files), len(paths)-len(files), filterDur.Milliseconds(), len(filtered))

	return filtered, len(filtered), coverage, nil
}

// paginateKeywordResult 分页并标注来源为 "keyword"。
func (ks *KeywordSearcher) paginateKeywordResult(files []model.FileInfo, total int, req *model.SearchRequest) *KeywordResult {
	// 分页参数防御：前端可直接传负数，负 offset/limit 会触发切片越界 panic
	start := req.Offset
	if start < 0 {
		start = 0
	}
	if start > len(files) {
		start = len(files)
	}
	limit := req.Limit
	if limit < 0 {
		limit = 0
	}
	if limit > execution.MaxSearchResults {
		limit = execution.MaxSearchResults
	}
	end := start + limit
	if end > len(files) {
		end = len(files)
	}
	files = files[start:end]
	for i := range files {
		files[i].From = "keyword"
	}
	return &KeywordResult{Files: files, Total: total}
}
