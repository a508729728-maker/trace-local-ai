package search

import (
	"strconv"
	"sync"
	"testing"
)

// Phase 5 性能基线 benchmark（可运行，纯内存，无需 FTS5 索引/向量插件环境）。
// 硬约束对照（见 project_memory）：
//   - 缓存命中场景 P95 ≤ 2ms → BenchmarkSemanticCacheHitPath（命中路径单次微秒级）
//   - 语义向量检索 ≤ 20ms / 混合搜索 P95 ≤ 30ms / FTS5 ≤ 5ms → 需真实索引与插件环境，
//     不在本文件（见 Phase5 文档「真实环境基准」一节）
//
// 运行：go test ./internal/execution/search/ -bench . -benchmem -run '^$'

// BenchmarkSemanticCacheHitPath 语义结果复用缓存命中路径。
// 命中 = 一次查表 + 结果拷贝，验证缓存命中 P95 ≤ 2ms 的硬约束对应场景。
func BenchmarkSemanticCacheHitPath(b *testing.B) {
	hs := &HybridSearcher{
		cacheMu:  sync.Mutex{},
		semCache: make(map[string]*semanticCacheEntry),
	}
	hs.putSemanticCache("benchmark query", map[string]float64{"f1": 0.91, "f2": 0.82, "f3": 0.73}, nil, true, "")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if e := hs.getSemanticCache("benchmark query"); e == nil {
			b.Fatal("unexpected cache miss")
		}
	}
}

// BenchmarkSemanticCacheMissPath 语义结果复用缓存未命中路径（查表未中 + 删除过期键）。
func BenchmarkSemanticCacheMissPath(b *testing.B) {
	hs := &HybridSearcher{
		cacheMu:  sync.Mutex{},
		semCache: make(map[string]*semanticCacheEntry),
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if e := hs.getSemanticCache("benchmark query miss"); e != nil {
			b.Fatal("unexpected cache hit")
		}
	}
}

// BenchmarkSemanticCacheEvict 缓存容量超限淘汰最旧条目路径（semanticCacheMax=200）。
func BenchmarkSemanticCacheEvict(b *testing.B) {
	hs := &HybridSearcher{
		cacheMu:  sync.Mutex{},
		semCache: make(map[string]*semanticCacheEntry),
	}
	for i := 0; i < semanticCacheMax; i++ {
		hs.putSemanticCache("k"+strconv.Itoa(i), map[string]float64{"f": 0.5}, nil, true, "")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		hs.putSemanticCache("k"+strconv.Itoa(i), map[string]float64{"f": 0.5}, nil, true, "")
	}
}
