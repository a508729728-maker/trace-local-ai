// Package metrics 轻量进程内指标聚合器（EventBus 事件驱动，原子计数，无锁读）。
// 满足 Phase 4.3 验收「缓存命中率可观测（metrics）」：搜索/缓存/索引指标均有聚合出口。
// Prometheus/Grafana 集成：ExportPrometheusText 输出标准文本格式，可挂到任意 HTTP
// 端点（如内置端口 /metrics）由 Prometheus 抓取，无需引入 client_golang 直依赖。
package metrics

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Collector 指标聚合器
type Collector struct {
	// 搜索
	searchTotal      atomic.Int64
	searchDurationMs atomic.Int64 // 总和（平均耗时 = sum/total）
	searchMaxMs      atomic.Int64
	searchHitsTotal  atomic.Int64
	// 缓存（PerfV2 搜索结果缓存）
	cacheHits   atomic.Int64
	cacheMisses atomic.Int64
	// 语义结果复用缓存（HybridSearcher.semCache）
	semCacheHits   atomic.Int64
	semCacheMisses atomic.Int64
	// 索引
	indexTotal   atomic.Int64
	indexedTotal atomic.Int64
	indexErrors  atomic.Int64
	// AI 首 Token 时间（TTFT，P1 验收：首字符响应 ≤ 1.5s）
	ttftTotalMs atomic.Int64
	ttftCount   atomic.Int64

	// 搜索耗时样本（FIFO 环形缓冲，用于 P95 分位估算，容量见 searchSampleCap）
	samplesMu sync.Mutex
	samples   []int64

	lastEventAt atomic.Int64 // Unix 毫秒
}

// searchSampleCap 搜索耗时样本容量（保留最近 1024 次，足够估算 P95）
const searchSampleCap = 1024

// New 创建指标聚合器
func New() *Collector {
	return &Collector{}
}

// RecordSearch 记录一次混合搜索完成事件（来自 EventBus search:completed）
func (c *Collector) RecordSearch(total, durationMs, hits int64, cacheHits, cacheMisses, semHits, semMiss int64) {
	c.searchTotal.Add(1)
	c.searchDurationMs.Add(durationMs)
	c.searchHitsTotal.Add(hits)
	c.cacheHits.Add(cacheHits)
	c.cacheMisses.Add(cacheMisses)
	c.semCacheHits.Add(semHits)
	c.semCacheMisses.Add(semMiss)
	if durationMs > c.searchMaxMs.Load() {
		c.searchMaxMs.Store(durationMs)
	}
	c.pushSample(durationMs)
	c.touch()
}

// RecordTTFT 记录一次 AI 首 Token 响应时间（真流式首帧到达）
func (c *Collector) RecordTTFT(durationMs int64) {
	if durationMs < 0 {
		durationMs = 0
	}
	c.ttftTotalMs.Add(durationMs)
	c.ttftCount.Add(1)
	c.touch()
}

// pushSample 追加搜索耗时样本（FIFO，超出容量丢最旧）
func (c *Collector) pushSample(durationMs int64) {
	c.samplesMu.Lock()
	defer c.samplesMu.Unlock()
	if len(c.samples) == searchSampleCap {
		c.samples = append(c.samples[1:], durationMs)
		return
	}
	c.samples = append(c.samples, durationMs)
}

// percentile 计算最近样本的百分位耗时（nearest-rank 法，未满容量时全量参与）
func percentile(values []int64, p float64) int64 {
	n := len(values)
	if n == 0 {
		return 0
	}
	sorted := make([]int64, n)
	copy(sorted, values)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	idx := int(float64(p)/100*float64(n)+0.5) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= n {
		idx = n - 1
	}
	return sorted[idx]
}

// RecordIndex 记录一次索引构建完成事件（来自 EventBus index:completed）
func (c *Collector) RecordIndex(indexed, duration int64, errMsg string) {
	c.indexTotal.Add(1)
	c.indexedTotal.Add(indexed)
	if errMsg != "" {
		c.indexErrors.Add(1)
	}
	c.touch()
}

func (c *Collector) touch() {
	c.lastEventAt.Store(nowUnixMillis())
}

// Summary 聚合快照（JSON 友好，供前端展示）
type Summary struct {
	SearchTotal     int64   `json:"search_total"`
	SearchAvgMs     float64 `json:"search_avg_ms"`
	SearchMaxMs     int64   `json:"search_max_ms"`
	SearchP95Ms     int64   `json:"search_p95_ms"`     // 最近 1024 次搜索耗时 P95
	SearchHitsTotal int64   `json:"search_hits_total"`
	CacheHitRate    float64 `json:"cache_hit_rate"`     // PerfV2 搜索缓存命中率（0~1，无样本时为 0）
	SemHitRate      float64 `json:"sem_cache_hit_rate"` // 语义结果复用缓存命中率（0~1，无样本时为 0）
	IndexTotal      int64   `json:"index_total"`
	IndexedTotal    int64   `json:"indexed_total"`
	IndexErrors     int64   `json:"index_errors"`
	TTFTAvgMs       float64 `json:"ai_ttft_avg_ms"` // AI 首 Token 平均耗时（无样本时为 0）
	TTFTCount       int64   `json:"ai_ttft_count"`  // AI 首 Token 采样次数
	LastEventAt     int64   `json:"last_event_at"`  // Unix 毫秒，0=尚无事件
}

// Snapshot 返回当前聚合快照
func (c *Collector) Snapshot() Summary {
	total := c.searchTotal.Load()
	avg := float64(0)
	if total > 0 {
		avg = float64(c.searchDurationMs.Load()) / float64(total)
	}
	ttftCount := c.ttftCount.Load()
	ttftAvg := float64(0)
	if ttftCount > 0 {
		ttftAvg = float64(c.ttftTotalMs.Load()) / float64(ttftCount)
	}
	return Summary{
		SearchTotal:     total,
		SearchAvgMs:     avg,
		SearchMaxMs:     c.searchMaxMs.Load(),
		SearchP95Ms:     percentile(c.sampleCopy(), 95),
		SearchHitsTotal: c.searchHitsTotal.Load(),
		CacheHitRate:    hitRate(c.cacheHits.Load(), c.cacheMisses.Load()),
		SemHitRate:      hitRate(c.semCacheHits.Load(), c.semCacheMisses.Load()),
		IndexTotal:      c.indexTotal.Load(),
		IndexedTotal:    c.indexedTotal.Load(),
		IndexErrors:     c.indexErrors.Load(),
		TTFTAvgMs:       ttftAvg,
		TTFTCount:       ttftCount,
		LastEventAt:     c.lastEventAt.Load(),
	}
}

// sampleCopy 拷贝最近搜索耗时样本（避免持锁参与排序）
func (c *Collector) sampleCopy() []int64 {
	c.samplesMu.Lock()
	defer c.samplesMu.Unlock()
	out := make([]int64, len(c.samples))
	copy(out, c.samples)
	return out
}

// hitRate 命中率 = hits/(hits+misses)，无样本返回 0
func hitRate(hits, misses int64) float64 {
	sum := hits + misses
	if sum <= 0 {
		return 0
	}
	return float64(hits) / float64(sum)
}

// ExportPrometheusText 渲染 Prometheus 文本格式（v0.0.4），供 /metrics 端点抓取。
// 指标名与 Summary 字段一一对应，命名遵循 *_total / _rate 约定。
func (c *Collector) ExportPrometheusText() string {
	s := c.Snapshot()
	var b strings.Builder
	writeCounter := func(name, help string, v int64) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s counter\n%s %d\n", name, help, name, name, v)
	}
	writeGauge := func(name, help string, v float64) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s gauge\n%s %v\n", name, help, name, name, v)
	}
	writeCounter("search_total", "混合搜索请求总数", s.SearchTotal)
	writeCounter("search_hits_total", "搜索命中文件总数", s.SearchHitsTotal)
	writeGauge("search_duration_avg_ms", "搜索平均耗时(毫秒)", s.SearchAvgMs)
	writeGauge("search_duration_max_ms", "搜索最大耗时(毫秒)", float64(s.SearchMaxMs))
	writeGauge("search_duration_p95_ms", "搜索P95耗时(毫秒)", float64(s.SearchP95Ms))
	writeGauge("search_cache_hit_rate", "PerfV2搜索缓存命中率", s.CacheHitRate)
	writeGauge("sem_cache_hit_rate", "语义结果复用缓存命中率", s.SemHitRate)
	writeCounter("index_total", "索引构建次数", s.IndexTotal)
	writeCounter("indexed_total", "索引文件总数", s.IndexedTotal)
	writeCounter("index_errors", "索引失败次数", s.IndexErrors)
	writeCounter("ai_ttft_total", "AI首Token响应采样次数", s.TTFTCount)
	writeGauge("ai_ttft_avg_ms", "AI首Token平均耗时(毫秒)", s.TTFTAvgMs)
	fmt.Fprintf(&b, "# TYPE search_last_event_timestamp gauge\nsearch_last_event_timestamp %d\n", s.LastEventAt)
	return b.String()
}

// nowUnixMillis 当前 Unix 毫秒（可替换注入测试）
var nowUnixMillis = func() int64 { return time.Now().UnixMilli() }
