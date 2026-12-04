package metrics

import "testing"

// Phase 5 性能基线：指标聚合开销（原子计数路径，验证不影响搜索主链路）。
// 运行：go test ./internal/metrics/ -bench . -benchmem -run '^$'

// BenchmarkRecordSearch 每次搜索完成时的指标记录（6 次原子累加）。
func BenchmarkRecordSearch(b *testing.B) {
	c := New()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.RecordSearch(1, 30, 5, 1, 0, 0, 1)
	}
}

// BenchmarkSnapshot 快照聚合（前端展示/导出 Prometheus 文本时调用）。
func BenchmarkSnapshot(b *testing.B) {
	c := New()
	for i := 0; i < 1000; i++ {
		c.RecordSearch(1, 30, 5, 1, 0, 0, 1)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.Snapshot()
	}
}

// BenchmarkExportPrometheusText Prometheus 文本渲染。
func BenchmarkExportPrometheusText(b *testing.B) {
	c := New()
	for i := 0; i < 1000; i++ {
		c.RecordSearch(1, 30, 5, 1, 0, 0, 1)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = c.ExportPrometheusText()
	}
}
