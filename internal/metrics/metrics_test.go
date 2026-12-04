package metrics

import (
	"strings"
	"testing"
)

// Phase 5 接口契约测试：指标聚合器记录/快照/命中率/Prometheus 文本契约。

func TestRecordSearchAggregation(t *testing.T) {
	c := New()
	c.RecordSearch(1, 10, 3, 1, 1, 2, 1)
	c.RecordSearch(1, 30, 7, 1, 1, 1, 0) // cacheHits=2, cacheMisses=2 → 命中率 0.5；semHits=3, semMiss=1 → 0.75
	s := c.Snapshot()
	if s.SearchTotal != 2 {
		t.Fatalf("SearchTotal=%d, want 2", s.SearchTotal)
	}
	if s.SearchAvgMs != 20 {
		t.Fatalf("SearchAvgMs=%v, want 20", s.SearchAvgMs)
	}
	if s.SearchMaxMs != 30 {
		t.Fatalf("SearchMaxMs=%d, want 30", s.SearchMaxMs)
	}
	if s.SearchHitsTotal != 10 {
		t.Fatalf("SearchHitsTotal=%d, want 10", s.SearchHitsTotal)
	}
	if s.CacheHitRate != 0.5 {
		t.Fatalf("CacheHitRate=%v, want 0.5", s.CacheHitRate)
	}
	if s.SemHitRate != 0.75 {
		t.Fatalf("SemHitRate=%v, want 0.75", s.SemHitRate)
	}
	if s.LastEventAt == 0 {
		t.Fatal("LastEventAt should be set after records")
	}
}

func TestRecordIndexAggregation(t *testing.T) {
	c := New()
	c.RecordIndex(100, 5000, "")
	c.RecordIndex(50, 3000, "boom")
	s := c.Snapshot()
	if s.IndexTotal != 2 || s.IndexedTotal != 150 || s.IndexErrors != 1 {
		t.Fatalf("index stats wrong: %+v", s)
	}
}

func TestHitRateNoSample(t *testing.T) {
	c := New()
	s := c.Snapshot()
	if s.CacheHitRate != 0 || s.SemHitRate != 0 {
		t.Fatalf("expected 0 hit rates with no samples: %+v", s)
	}
}

func TestExportPrometheusText(t *testing.T) {
	c := New()
	c.RecordSearch(1, 30, 5, 1, 1, 0, 0) // 命中率 0.5
	text := c.ExportPrometheusText()
	for _, want := range []string{
		"# HELP search_total 混合搜索请求总数",
		"# TYPE search_total counter",
		"search_total 1",
		"search_cache_hit_rate 0.5",
		"# TYPE sem_cache_hit_rate gauge",
		"# TYPE index_total counter",
		"# TYPE search_duration_p95_ms gauge",
		"# TYPE ai_ttft_avg_ms gauge",
		"# TYPE ai_ttft_total counter",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("Prometheus text missing %q:\n%s", want, text)
		}
	}
}

// P1 验收：混合搜索 P95 + AI TTFT 可观测
func TestSearchP95AndTTFT(t *testing.T) {
	c := New()
	// 耗时样本 10..19，P95 应取排序后第 95 百分位（≈19）
	for i := int64(10); i < 20; i++ {
		c.RecordSearch(1, i, 1, 0, 0, 0, 0)
	}
	s := c.Snapshot()
	if s.SearchP95Ms < 18 || s.SearchP95Ms > 19 {
		t.Fatalf("SearchP95Ms=%d, want 18~19 (nearest-rank of 10..19)", s.SearchP95Ms)
	}
	if s.SearchMaxMs != 19 {
		t.Fatalf("SearchMaxMs=%d, want 19", s.SearchMaxMs)
	}

	// TTFT：两次采样 1000ms / 3000ms → 平均 2000ms
	c.RecordTTFT(1000)
	c.RecordTTFT(3000)
	s = c.Snapshot()
	if s.TTFTCount != 2 {
		t.Fatalf("TTFTCount=%d, want 2", s.TTFTCount)
	}
	if s.TTFTAvgMs != 2000 {
		t.Fatalf("TTFTAvgMs=%v, want 2000", s.TTFTAvgMs)
	}

	// 无样本时 P95/TTFT 均为 0
	empty := New().Snapshot()
	if empty.SearchP95Ms != 0 || empty.TTFTAvgMs != 0 || empty.TTFTCount != 0 {
		t.Fatalf("expected zero P95/TTFT with no samples: %+v", empty)
	}
}
