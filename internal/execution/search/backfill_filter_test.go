package search

import (
	"testing"
)

// TestBackfillEligibleHits 病灶A回归：迟到语义回填必须过相关性下限（0.7），
// 低分命中不得推送到前端列表尾部。
func TestBackfillEligibleHits(t *testing.T) {
	hits := map[string]float64{
		`E:\a\strong.md`:   0.93,
		`E:\a\borderline.md`: backfillMinScore, // 恰好等于阈值必须保留
		`E:\a\weak.md`:      0.69,
		`E:\a\garbage.md`:   0.12,
	}

	got := backfillEligibleHits(hits)

	if len(got) != 2 {
		t.Fatalf("期望保留 2 条（强相关 + 阈值临界），实际保留 %d 条: %v", len(got), got)
	}
	if _, ok := got[`E:\a\strong.md`]; !ok {
		t.Error("强命中 0.93 被误杀")
	}
	if _, ok := got[`E:\a\borderline.md`]; !ok {
		t.Errorf("阈值临界值 %.2f 应保留", backfillMinScore)
	}
	if _, ok := got[`E:\a\weak.md`]; ok {
		t.Error("弱命中 0.69 未被过滤（病灶A未生效）")
	}
	if _, ok := got[`E:\a\garbage.md`]; ok {
		t.Error("废料命中 0.12 未被过滤（病灶A未生效）")
	}

	// 入参不可被修改：过滤必须是纯函数
	if len(hits) != 4 {
		t.Errorf("过滤函数修改了入参，原命中数应为 4，实际 %d", len(hits))
	}
}

// TestBackfillEligibleHitsAllFiltered 全部低于阈值时应返回空集（不推送任何回填）。
func TestBackfillEligibleHitsAllFiltered(t *testing.T) {
	got := backfillEligibleHits(map[string]float64{`E:\a\x.md`: 0.3, `E:\a\y.md`: 0.5})
	if len(got) != 0 {
		t.Fatalf("全部弱命中应返回空集，实际 %v", got)
	}
}
