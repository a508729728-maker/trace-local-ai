package service

import (
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// 构造一个包含指定路径的结果
func newCacheResult(paths ...string) *model.SearchResult {
	files := make([]model.FileInfo, 0, len(paths))
	for _, p := range paths {
		files = append(files, model.FileInfo{Path: p, Name: p})
	}
	return &model.SearchResult{Files: files, Total: len(files)}
}

func TestSearchCache_InvalidateByPath(t *testing.T) {
	cache := NewSearchCache(100, 5, utils.NewLogger())

	// 三个查询命中缓存，其中 q1 与 q2 的结果包含同一文件 C:\a.txt
	cache.Set(cache.CacheKey("q1", 1), "q1", newCacheResult(`C:\a.txt`, `C:\b.txt`))
	cache.Set(cache.CacheKey("q2", 1), "q2", newCacheResult(`C:\a.txt`, `C:\c.txt`))
	cache.Set(cache.CacheKey("q3", 1), "q3", newCacheResult(`C:\d.txt`))

	// 文件 C:\a.txt 变更 → 仅失效包含它的 q1/q2，q3 保留
	cache.InvalidateByPath(`C:\a.txt`)

	if _, ok := cache.Get(cache.CacheKey("q1", 1)); ok {
		t.Error("q1 cache should be invalidated (contains C:\\a.txt)")
	}
	if _, ok := cache.Get(cache.CacheKey("q2", 1)); ok {
		t.Error("q2 cache should be invalidated (contains C:\\a.txt)")
	}
	if _, ok := cache.Get(cache.CacheKey("q3", 1)); !ok {
		t.Error("q3 cache should be retained (does not contain C:\\a.txt)")
	}

	// 空路径 / 未命中路径不误伤
	cache.InvalidateByPath("")
	cache.InvalidateByPath(`C:\not_exist.txt`)
	if _, ok := cache.Get(cache.CacheKey("q3", 1)); !ok {
		t.Error("q3 cache should still be retained after no-op invalidation")
	}
}
