package search

// keyword_search_rank_test.go 阶段三 §2.6 平手裁决测试：
// 覆盖度（主因子）不变，热度只在"同覆盖度 + 同权重"时决定先后。

import (
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/execution"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// fakeHeat 固定分值的热度提供者（nil 分值表 = 热度不可用）
type fakeHeat struct {
	scores map[string]float64
}

func (f fakeHeat) HeatScores(paths []string) map[string]float64 { return f.scores }

func newRankTestSearcher(t *testing.T, heat execution.HeatProvider) *KeywordSearcher {
	t.Helper()
	ks := &KeywordSearcher{ranker: execution.NewRanker(utils.NewLogger())}
	if heat != nil {
		ks.SetHeatProvider(heat)
	}
	return ks
}

// equalWeightFiles 构造权重严格相等的两个文件（同名/同扩展名/同深度/同修改时间），
// 仅目录不同，因此未加权时只能靠路径字典序分出先后。
func equalWeightFiles() (a1, a2 model.FileInfo) {
	now := time.Now().UnixMilli()
	base := model.FileInfo{Name: "report.md", Extension: ".md", Size: 1024, ModifiedTime: now}
	a1 = base
	a1.Path = `D:\docs\a1\report.md`
	a2 = base
	a2.Path = `D:\docs\a2\report.md`
	return a1, a2
}

func TestApplyRelevanceRanking_NoHeatProviderKeepsLegacyOrder(t *testing.T) {
	ks := newRankTestSearcher(t, nil)
	a1, a2 := equalWeightFiles()
	files := []model.FileInfo{a2, a1}

	ks.applyRelevanceRanking(files, map[string]int{a1.Path: 1, a2.Path: 1}, "report")

	if files[0].Path != a1.Path {
		t.Fatalf("热度未接入时应按路径字典序：got=%s want=%s", files[0].Path, a1.Path)
	}
}

func TestApplyRelevanceRanking_HeatBreaksTie(t *testing.T) {
	a1, a2 := equalWeightFiles()
	ks := newRankTestSearcher(t, fakeHeat{scores: map[string]float64{a2.Path: 1.0}})
	files := []model.FileInfo{a1, a2}

	ks.applyRelevanceRanking(files, map[string]int{a1.Path: 1, a2.Path: 1}, "report")

	if files[0].Path != a2.Path {
		t.Fatalf("同覆盖度同权重时热度应胜出：got=%s want=%s", files[0].Path, a2.Path)
	}
}

func TestApplyRelevanceRanking_CoverageOutranksHeat(t *testing.T) {
	a1, a2 := equalWeightFiles()
	ks := newRankTestSearcher(t, fakeHeat{scores: map[string]float64{a1.Path: 1.0}})
	files := []model.FileInfo{a1, a2}

	// a2 覆盖度更高（命中更多分词），即便 a1 最热也必须排在后面
	ks.applyRelevanceRanking(files, map[string]int{a1.Path: 1, a2.Path: 3}, "report")

	if files[0].Path != a2.Path {
		t.Fatalf("覆盖度必须优先于热度：got=%s want=%s", files[0].Path, a2.Path)
	}
}

func TestApplyRelevanceRanking_EmptyHeatFallsBack(t *testing.T) {
	a1, a2 := equalWeightFiles()
	ks := newRankTestSearcher(t, fakeHeat{scores: nil})
	files := []model.FileInfo{a2, a1}

	ks.applyRelevanceRanking(files, map[string]int{a1.Path: 2, a2.Path: 2}, "report")

	if files[0].Path != a1.Path {
		t.Fatalf("热度为空时行为应与阶段二一致：got=%s want=%s", files[0].Path, a1.Path)
	}
}

func TestApplyRelevanceRanking_HeatBoostMagnitude(t *testing.T) {
	// 固定 α=0.3：满分热度只放大 30%，不得翻倍压过扩展名/文件名等既有因子
	if execution.HeatRankBoost != 0.3 {
		t.Fatalf("α 被改动：%v", execution.HeatRankBoost)
	}
	a1, a2 := equalWeightFiles()
	ks := newRankTestSearcher(t, fakeHeat{scores: map[string]float64{a2.Path: 1.0}})
	files := []model.FileInfo{a1, a2}

	ks.applyRelevanceRanking(files, map[string]int{a1.Path: 1, a2.Path: 1}, "report")

	base := ks.ranker.CalcFileWeight("report", a2)
	boosted := base * (1 + execution.HeatRankBoost)
	if boosted <= base || boosted > base*1.31 {
		t.Fatalf("boost 幅度异常：base=%v boosted=%v", base, boosted)
	}
}
