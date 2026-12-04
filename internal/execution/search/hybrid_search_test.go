package search

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/repository"
)

// ——— §6.2 回归测试：RRF 混合搜索排序稳定性（P3-9 主链融合算法） ———
//
// 覆盖整改验收点：
//  1. 双路命中文档得分叠加（Σ w_channel·1/(k+rank)），天然优于单路命中；
//  2. 三级决胜规则：同分时关键词榜存在者优先 → 关键词排名靠前者优先 → 路径字典序；
//  3. 同 query 多次融合结果顺序稳定（map 迭代随机不得影响输出序）；
//  4. 降级通道标注（语义不可用/失败）与纯单路端点（alpha=0 / beta=0）。

// newRRFTestSearcher 构造无外部依赖的 HybridSearcher。
// repo=nil：mergeRRFResults 跳过 Pebble 幽灵回查，语义独有文档走防御兜底元数据，
// 无需真实索引环境即可验证融合与排序逻辑。
func newRRFTestSearcher() *HybridSearcher {
	return &HybridSearcher{
		cacheMu:  sync.Mutex{},
		semCache: make(map[string]*semanticCacheEntry),
	}
}

// kwResult 按传入顺序构造关键词榜单（列表位置即 BM25 排名）
func kwResult(paths ...string) *model.SearchResult {
	files := make([]model.FileInfo, 0, len(paths))
	for _, p := range paths {
		files = append(files, model.FileInfo{Path: p, Name: p, From: "keyword"})
	}
	return &model.SearchResult{Files: files}
}

func resultPaths(r *model.SearchResult) []string {
	paths := make([]string, 0, len(r.Files))
	for _, f := range r.Files {
		paths = append(paths, f.Path)
	}
	return paths
}

// TestRRFDualHitBoost 双路命中得分叠加，天然优于单路命中。
//
// k=60, alpha=beta=0.5，关键词榜 [a(rank1) b(rank2) c(rank3)]，语义榜 b(0.9) d(0.8) a(0.7)：
//
//	a = 0.5/61 + 0.5/63 ≈ 0.016133（双路）	b = 0.5/62 + 0.5/61 ≈ 0.016261（双路，最高）
//	d = 0.5/62 ≈ 0.008065（纯语义）		c = 0.5/63 ≈ 0.007937（纯关键词，最低）
//
// 期望序：b > a > d > c。
func TestRRFDualHitBoost(t *testing.T) {
	hs := newRRFTestSearcher()
	kw := kwResult(
		`D:\doc\a.txt`,
		`D:\doc\b.txt`,
		`D:\doc\c.txt`,
	)
	sem := map[string]float64{
		`D:\doc\b.txt`: 0.9, // sem rank1
		`D:\doc\d.txt`: 0.8, // sem rank2
		`D:\doc\a.txt`: 0.7, // sem rank3
	}

	got := hs.mergeRRFResults(kw, sem, 0.5, 0.5, true, "", "", 0)

	wantOrder := []string{`D:\doc\b.txt`, `D:\doc\a.txt`, `D:\doc\d.txt`, `D:\doc\c.txt`}
	gotOrder := resultPaths(got)
	if !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Fatalf("RRF 排序不符合双路叠加预期\n got:  %v\n want: %v", gotOrder, wantOrder)
	}

	// From 标注：双路命中 hybrid；语义独有走防御兜底（repo=nil）；纯关键词保持 keyword
	wantFrom := map[string]string{
		`D:\doc\b.txt`: "hybrid",
		`D:\doc\a.txt`: "hybrid",
		`D:\doc\d.txt`: "semantic",
		`D:\doc\c.txt`: "keyword",
	}
	for _, f := range got.Files {
		if f.From != wantFrom[f.Path] {
			t.Fatalf("%s From=%q, 期望 %q", f.Path, f.From, wantFrom[f.Path])
		}
	}
	if got.Total != len(wantOrder) {
		t.Fatalf("Total=%d, 期望 %d", got.Total, len(wantOrder))
	}
	if got.HybridInfo != "混合搜索（关键词 + 语义 · RRF 融合）" {
		t.Fatalf("HybridInfo=%q", got.HybridInfo)
	}
}

// TestRRFTieBreakers 三级决胜规则前两级（路径字典序为纯语义同分防御分支，无法自然构造，不覆盖）
func TestRRFTieBreakers(t *testing.T) {
	t.Run("同分时kw榜存在者优先于纯语义", func(t *testing.T) {
		// X 仅关键词 rank1 → 1/61；Y 仅语义 rank1 → 1/61，alpha=beta=1 时同分
		hs := newRRFTestSearcher()
		kw := kwResult(`D:\x.txt`)
		sem := map[string]float64{`D:\y.txt`: 0.95}
		got := hs.mergeRRFResults(kw, sem, 1.0, 1.0, true, "", "", 0)
		wantOrder := []string{`D:\x.txt`, `D:\y.txt`}
		if gotOrder := resultPaths(got); !reflect.DeepEqual(gotOrder, wantOrder) {
			t.Fatalf("kw 榜存在者应排前\n got:  %v\n want: %v", gotOrder, wantOrder)
		}
	})

	t.Run("同分同在kw榜时排名靠前者优先", func(t *testing.T) {
		// X: kw rank1 + sem rank3；Y: kw rank3 + sem rank1 → 1/61+1/63（浮点加法交换，严格同分）
		// Z: kw rank2 + sem rank2 → 2/62 ≈ 0.0322581，略低于 X/Y ≈ 0.0322664
		hs := newRRFTestSearcher()
		kw := kwResult(`D:\x.txt`, `D:\z.txt`, `D:\y.txt`)
		sem := map[string]float64{`D:\y.txt`: 0.95, `D:\z.txt`: 0.85, `D:\x.txt`: 0.75}
		got := hs.mergeRRFResults(kw, sem, 1.0, 1.0, true, "", "", 0)
		wantOrder := []string{`D:\x.txt`, `D:\y.txt`, `D:\z.txt`}
		if gotOrder := resultPaths(got); !reflect.DeepEqual(gotOrder, wantOrder) {
			t.Fatalf("同分时应按 kw 排名决胜\n got:  %v\n want: %v", gotOrder, wantOrder)
		}
	})
}

// TestSemanticSaturationBoostsKeywordChannel 语义分数压扁（纯英文文档在中文模型上
// 相似度都 >0.9 且差值 <0.02）时，融合权重自动倾向 FTS5 关键词通道。
func TestSemanticSaturationBoostsKeywordChannel(t *testing.T) {
	hs := newRRFTestSearcher()
	kw := kwResult(`D:\doc\a.txt`, `D:\doc\b.txt`, `D:\doc\c.txt`)

	// 压扁：Top1=0.96、Top3=0.94，差值 0.02，语义名次已无区分度
	saturated := map[string]float64{
		`D:\doc\x.txt`: 0.96, // 语义 rank1
		`D:\doc\y.txt`: 0.95, // 语义 rank2
		`D:\doc\b.txt`: 0.94, // 语义 rank3，同时是关键词 rank2
	}
	if !semanticScoresSaturated(saturated) {
		t.Fatal("saturated scores should be detected")
	}
	alpha, beta := hs.adjustFusionWeightsForSemanticSaturation(0.5, 0.5, saturated)
	if alpha != 1.0 || beta != 0.25 {
		t.Fatalf("adjusted weights = (%.2f, %.2f), want (1.00, 0.25)", alpha, beta)
	}

	got := hs.mergeResults(kw, saturated, 0.5, 0.5, true, "", "english report", model.HybridConfig{}, nil)
	order := resultPaths(got)
	// 关键词 rank3 的 c 必须压过「语义 rank1 但唯一命中」的 x
	if indexOfPath(order, `D:\doc\c.txt`) > indexOfPath(order, `D:\doc\x.txt`) {
		t.Fatalf("saturated semantic scores should yield FTS-first order\n got: %v", order)
	}

	// 非压扁：语义分差明显，保持原有均权融合（语义 rank1 的 x 仍排在关键词 rank3 的 c 前）
	normal := map[string]float64{
		`D:\doc\x.txt`: 0.95,
		`D:\doc\y.txt`: 0.60,
		`D:\doc\b.txt`: 0.55,
	}
	if semanticScoresSaturated(normal) {
		t.Fatal("normal score spread must not be treated as saturated")
	}
	gotNormal := hs.mergeResults(kw, normal, 0.5, 0.5, true, "", "english report", model.HybridConfig{}, nil)
	orderNormal := resultPaths(gotNormal)
	if indexOfPath(orderNormal, `D:\doc\x.txt`) > indexOfPath(orderNormal, `D:\doc\c.txt`) {
		t.Fatalf("normal semantic scores should keep semantic rank1 ahead of keyword rank3\n got: %v", orderNormal)
	}
}

func indexOfPath(paths []string, want string) int {
	for i, p := range paths {
		if p == want {
			return i
		}
	}
	return -1
}

// TestRRFRepeatedInvocationStable 同 query 多次融合输出顺序稳定。
// map 迭代顺序随机，若排序比较器不完备（同分无决胜）会在此暴露顺序漂移。
func TestRRFRepeatedInvocationStable(t *testing.T) {
	hs := newRRFTestSearcher()
	kw := kwResult(
		`D:\doc\a.txt`,
		`D:\doc\b.txt`,
		`D:\doc\c.txt`,
		`D:\doc\e.txt`,
	)
	newSem := func() map[string]float64 {
		// 每轮重建，防止单次调用内的原位修改跨轮污染（与生产调用模式一致）
		return map[string]float64{
			`D:\doc\b.txt`: 0.9,
			`D:\doc\d.txt`: 0.8,
			`D:\doc\a.txt`: 0.7,
			`D:\doc\e.txt`: 0.6,
		}
	}

	first := resultPaths(hs.mergeRRFResults(kw, newSem(), 0.5, 0.5, true, "", "", 0))
	if len(first) == 0 {
		t.Fatal("首播结果为空")
	}
	for i := 0; i < 30; i++ {
		got := resultPaths(hs.mergeRRFResults(kw, newSem(), 0.5, 0.5, true, "", "", 0))
		if !reflect.DeepEqual(got, first) {
			t.Fatalf("第 %d 次调用顺序漂移\n got:  %v\n want: %v", i+1, got, first)
		}
	}
}

// TestRRFFilenameTierFirst 档位第三路加成（C3）：RRF 综合分相同的场景下，文件名命中 query 的
// 文档凭借第三路加成排到纯关键词/纯语义文档之前；加成是"加分项"，不再做事后整体重排。
func TestRRFFilenameTierFirst(t *testing.T) {
	hs := newRRFTestSearcher()
	// 审计报告仅关键词 rank1；01-架构设计方案 仅语义 rank1 → 两者 RRF 分相同，
	// 按原有决胜规则（关键词榜存在者优先）审计报告在前。
	kw := kwResult(`E:\docs\审计报告.md`)
	sem := map[string]float64{`E:\docs\01-架构设计方案.md`: 0.9}

	got := hs.mergeRRFResults(kw, sem, 0.5, 0.5, true, "", "架构设计", 0.2)
	want := []string{`E:\docs\01-架构设计方案.md`, `E:\docs\审计报告.md`}
	if gotOrder := resultPaths(got); !reflect.DeepEqual(gotOrder, want) {
		t.Fatalf("文件名命中者应档位前置\n got:  %v\n want: %v", gotOrder, want)
	}
}

// TestRRFDegradedAndEndpointChannels 降级标注与单路端点
func TestRRFDegradedAndEndpointChannels(t *testing.T) {
	t.Run("语义成功但无命中标注语义不可用", func(t *testing.T) {
		hs := newRRFTestSearcher()
		got := hs.mergeRRFResults(kwResult(`D:\a.txt`), map[string]float64{}, 0.5, 0.5, true, "", "", 0)
		if got.HybridInfo != "关键词搜索（语义搜索不可用）" {
			t.Fatalf("HybridInfo=%q", got.HybridInfo)
		}
		if len(got.Files) != 1 || got.Files[0].Path != `D:\a.txt` {
			t.Fatalf("应仅保留关键词结果: %v", resultPaths(got))
		}
	})

	t.Run("语义失败标注降级原因", func(t *testing.T) {
		hs := newRRFTestSearcher()
		got := hs.mergeRRFResults(kwResult(`D:\a.txt`), map[string]float64{}, 0.5, 0.5, false, "向量插件超时", "", 0)
		if got.HybridInfo != "关键词搜索（语义降级: 向量插件超时）" {
			t.Fatalf("HybridInfo=%q", got.HybridInfo)
		}
	})

	t.Run("alpha为0纯语义端点", func(t *testing.T) {
		// alpha=0：关键词榜不参与融合，仅语义文档输出
		hs := newRRFTestSearcher()
		got := hs.mergeRRFResults(
			kwResult(`D:\kw_only.txt`),
			map[string]float64{`D:\sem_a.txt`: 0.9, `D:\sem_b.txt`: 0.8},
			0, 0.5, true, "", "", 0,
		)
		wantOrder := []string{`D:\sem_a.txt`, `D:\sem_b.txt`}
		if gotOrder := resultPaths(got); !reflect.DeepEqual(gotOrder, wantOrder) {
			t.Fatalf("纯语义端点应只输出语义榜\n got:  %v\n want: %v", gotOrder, wantOrder)
		}
	})

	t.Run("beta为0纯关键词端点", func(t *testing.T) {
		// beta=0：语义榜不构建，仅关键词文档输出
		hs := newRRFTestSearcher()
		got := hs.mergeRRFResults(
			kwResult(`D:\kw_a.txt`, `D:\kw_b.txt`),
			map[string]float64{`D:\sem_a.txt`: 0.9},
			0.5, 0, true, "", "", 0,
		)
		wantOrder := []string{`D:\kw_a.txt`, `D:\kw_b.txt`}
		if gotOrder := resultPaths(got); !reflect.DeepEqual(gotOrder, wantOrder) {
			t.Fatalf("纯关键词端点应只输出关键词榜\n got:  %v\n want: %v", gotOrder, wantOrder)
		}
	})
}

// ——— G2：融合后统一分页（深候选 → 融合 → 按请求窗口截断） ———

// poolFiles 构造 n 条有序候选（路径按序号升序，便于断言窗口边界）。
func poolFiles(n int) []model.FileInfo {
	files := make([]model.FileInfo, 0, n)
	for i := 0; i < n; i++ {
		files = append(files, model.FileInfo{Path: fmt.Sprintf(`D:\doc\%02d.txt`, i)})
	}
	return files
}

func TestPaginateResultWindow(t *testing.T) {
	hs := newRRFTestSearcher()
	const total = 45

	// 第 1 页：Total 取候选池大小（不是本页条数）
	got := hs.paginateResult(&model.SearchResult{Files: poolFiles(total), Total: total},
		&model.SearchRequest{Limit: 20, Offset: 0})
	if len(got.Files) != 20 || got.Total != total {
		t.Fatalf("第1页应返回20条且Total=%d, got len=%d total=%d", total, len(got.Files), got.Total)
	}
	if got.Files[0].Path != `D:\doc\00.txt` {
		t.Fatalf("第1页首条应为 00, got %s", got.Files[0].Path)
	}

	// 第 3 页：offset=40 只应剩 5 条，且首条为 40（同一候选池，不重新召回）
	got = hs.paginateResult(&model.SearchResult{Files: poolFiles(total), Total: total},
		&model.SearchRequest{Limit: 20, Offset: 40})
	if len(got.Files) != 5 || got.Total != total {
		t.Fatalf("末页应返回5条且Total=%d, got len=%d total=%d", total, len(got.Files), got.Total)
	}
	if got.Files[0].Path != `D:\doc\40.txt` {
		t.Fatalf("末页首条应为 40, got %s", got.Files[0].Path)
	}

	// 越界页：空列表但 Total 保持候选池大小（前端可据此收敛页码）
	got = hs.paginateResult(&model.SearchResult{Files: poolFiles(total), Total: total},
		&model.SearchRequest{Limit: 20, Offset: total})
	if len(got.Files) != 0 || got.Total != total {
		t.Fatalf("越界页应为空且Total=%d, got len=%d total=%d", total, len(got.Files), got.Total)
	}
}

// ——— G10：语义缓存键必须包含 Filters（不同过滤条件不得串用命中集） ———

func TestSemanticCacheKeyIncludesFilters(t *testing.T) {
	noFilter := semanticCacheKey("报告", 50, semanticFiltersKey(model.SearchFilters{}))
	typed := semanticCacheKey("报告", 50, semanticFiltersKey(model.SearchFilters{FileTypes: []string{"pdf"}}))
	if noFilter == typed {
		t.Fatal("不同 Filters 必须产生不同缓存键")
	}
	again := semanticCacheKey("报告", 50, semanticFiltersKey(model.SearchFilters{}))
	if noFilter != again {
		t.Fatalf("相同输入应产生稳定缓存键\n got:  %s\n want: %s", again, noFilter)
	}
	largerTopK := semanticCacheKey("报告", 10, semanticFiltersKey(model.SearchFilters{}))
	if noFilter == largerTopK {
		t.Fatal("不同 TopK 必须产生不同缓存键")
	}
}

// ——— C1：RRF 名次归一 ———

// TestRRFNormalizedRank 深榜单名次按参考深度压缩，浅榜单原样返回。
func TestRRFNormalizedRank(t *testing.T) {
	cases := []struct {
		rank, depth int
		want        float64
	}{
		{1, 50, 1},        // 深 50、第 1 名：两路榜首等价
		{50, 50, 50},      // 深度<=100：原样返回
		{100, 100, 100},   // 边界：深度恰好等于参考深度
		{5, 200, 3},       // 1 + (5-1)*100/200
		{100, 200, 50.5},  // 1 + 99*0.5
		{200, 200, 100.5}, // 1 + 199*0.5
	}
	for _, tc := range cases {
		got := rrfNormalizedRank(tc.rank, tc.depth)
		if diff := got - tc.want; diff > 1e-9 || diff < -1e-9 {
			t.Errorf("rrfNormalizedRank(%d,%d)=%v, want %v", tc.rank, tc.depth, got, tc.want)
		}
	}

	// 单调不减：名次越往后归一值越大
	prev := 0.0
	for rank := 1; rank <= 200; rank++ {
		cur := rrfNormalizedRank(rank, 200)
		if cur < prev {
			t.Fatalf("归一值应随名次单调递增：rank=%d cur=%v prev=%v", rank, cur, prev)
		}
		prev = cur
	}
	// 深度 200 的末尾不再按"第 200 名"计分（否则贡献 0.5/260 会被语义第 50 名全面压制）
	if contrib := 0.5 / (rrfK + rrfNormalizedRank(200, 200)); contrib < 0.003 {
		t.Fatalf("深度 200 第 200 名贡献=%v，归一未生效", contrib)
	}
}

// TestMergeRRFDepthSymmetry 深度不对称修复：语义第 50 名不再压过关键词第 50 之后的所有项。
func TestMergeRRFDepthSymmetry(t *testing.T) {
	hs := newRRFTestSearcher()
	kwPaths := make([]string, 0, 200)
	for i := 0; i < 200; i++ {
		kwPaths = append(kwPaths, fmt.Sprintf(`D:\kw\%03d.txt`, i))
	}
	semHits := make(map[string]float64, 50)
	semPaths := make([]string, 0, 50)
	for i := 0; i < 50; i++ {
		p := fmt.Sprintf(`D:\sem\%03d.txt`, i)
		semPaths = append(semPaths, p)
		semHits[p] = 0.95 - float64(i)*0.01
	}

	got := hs.mergeRRFResults(kwResult(kwPaths...), semHits, 0.5, 0.5, true, "", "", 0)
	pos := make(map[string]int, len(got.Files))
	for i, f := range got.Files {
		pos[f.Path] = i
	}

	// 关键词第 50 名：归一后 25.5 → 贡献 0.00585，高于语义第 50 名（0.00455）
	if pos[kwPaths[49]] > pos[semPaths[49]] {
		t.Fatalf("关键词第50名应排在语义第50名之前\n kw50=%d sem50=%d", pos[kwPaths[49]], pos[semPaths[49]])
	}
	// 关键词尾部（第 150 名）仍应落在语义第 50 名之后
	if pos[kwPaths[149]] < pos[semPaths[49]] {
		t.Fatalf("关键词第150名不应压过语义第50名\n kw150=%d sem50=%d", pos[kwPaths[149]], pos[semPaths[49]])
	}
	// 旧算法下关键词第 51~200 名会全部落后；归一后应有一批（>=30）重新排到语义第 50 名之前
	ahead := 0
	for i := 50; i < 200; i++ {
		if pos[kwPaths[i]] < pos[semPaths[49]] {
			ahead++
		}
	}
	if ahead < 30 {
		t.Fatalf("归一后关键词 51~200 名中仅 %d 条领先语义第50名，尾部偏置仍存在", ahead)
	}
}

// ——— 相关性熔断：TopScore 透传 ———

// TestMergeResultTopScore 融合结果必须透传语义榜首相似度（供上层判定是否熔断）；
// 无语义命中的纯关键词路径为 0，上层据此跳过余弦熔断。
func TestMergeResultTopScore(t *testing.T) {
	hs := newRRFTestSearcher()

	rrf := hs.mergeRRFResults(kwResult(`D:\doc\a.txt`),
		map[string]float64{`D:\doc\a.txt`: 0.9, `D:\doc\b.txt`: 0.8},
		0.5, 0.5, true, "", "", 0)
	if rrf.TopScore != 0.9 {
		t.Fatalf("RRF TopScore=%v, want 0.9", rrf.TopScore)
	}

	weighted := hs.mergeWeightedResults(kwResult(`D:\doc\a.txt`),
		map[string]float64{`D:\doc\b.txt`: 0.62},
		0.5, 0.5, true, "", "")
	if weighted.TopScore != 0.62 {
		t.Fatalf("加权融合 TopScore=%v, want 0.62", weighted.TopScore)
	}

	kwOnly := hs.mergeRRFResults(kwResult(`D:\doc\a.txt`), map[string]float64{},
		0.5, 0, true, "", "", 0)
	if kwOnly.TopScore != 0 {
		t.Fatalf("纯关键词路径 TopScore=%v, want 0（不得误熔断）", kwOnly.TopScore)
	}
}

// ——— C2：语义相对质量闸 ———

// TestPruneSemanticHitsRelative 榜首 0.9 时按 0.75 相对比例剪枝；relRatio=0 只保留绝对地板。
func TestPruneSemanticHitsRelative(t *testing.T) {
	hits := map[string]float64{
		`D:\a.txt`: 0.9,
		`D:\b.txt`: 0.8, // 0.8 >= 0.675，保留
		`D:\c.txt`: 0.6, // 0.6 < 0.675 且 >= 地板，剪掉
	}
	pruned := pruneSemanticHits(hits, 0.75, 0)
	if pruned != 1 || len(hits) != 2 {
		t.Fatalf("pruned=%d left=%d, want 1/2 (hits=%v)", pruned, len(hits), hits)
	}
	if _, ok := hits[`D:\c.txt`]; ok {
		t.Fatalf("0.6 应被相对质量闸剪掉: %v", hits)
	}

	// relRatio<=0：不按比例剪枝，只保留绝对地板（0.42）
	// 0.35 < 0.42 被地板剪掉，剩 0.9 / 0.6
	all := map[string]float64{`D:\a.txt`: 0.9, `D:\b.txt`: 0.35, `D:\c.txt`: 0.6}
	if pruned := pruneSemanticHits(all, 0, 0); pruned != 1 || len(all) != 2 {
		t.Fatalf("relRatio=0 只应剪掉低于地板(0.42)的命中: pruned=%d left=%d", pruned, len(all))
	}

	// 榜首偏低（0.4 < 地板 0.42）时整批检索结果均不可信，全部剪空
	low := map[string]float64{`D:\a.txt`: 0.4, `D:\b.txt`: 0.32, `D:\c.txt`: 0.1}
	if pruned := pruneSemanticHits(low, 0.75, 0); pruned != 3 || len(low) != 0 {
		t.Fatalf("榜首 0.4 低于地板 0.42，应全部剪掉: pruned=%d hits=%v", pruned, low)
	}

	// 长文本（≥20 字）把绝对地板抬到 0.55：0.45 的跨领域命中必须剔除，0.62 保留
	long := map[string]float64{`D:\code.ts`: 0.45, `D:\novel.md`: 0.62}
	longQuery := "色工程塑料外壳与ThinkPad经典造型的细节评测描写" // 24 字
	if floor := semanticFloorForQuery(longQuery); floor != semanticLongQueryFloor {
		t.Fatalf("长文本地板应为 %.2f，got %.2f", semanticLongQueryFloor, floor)
	}
	if pruned := pruneSemanticHits(long, 0, semanticFloorForQuery(longQuery)); pruned != 1 || len(long) != 1 {
		t.Fatalf("长文本地板应剪掉 0.45 的跨领域命中: pruned=%d hits=%v", pruned, long)
	}
}

// ——— C3：档位第三路榜单 ———

// TestTierThirdListOrdering 档位作为第三路加成：能越过微弱分差，但不越过明显分差；
// gamma=0 时退化为纯 RRF。
func TestTierThirdListOrdering(t *testing.T) {
	const query = "项目 报告"
	buildKw := func() []string {
		paths := make([]string, 0, 200)
		for i := 0; i < 200; i++ {
			paths = append(paths, fmt.Sprintf(`D:\kw\%03d.txt`, i))
		}
		paths[99] = `E:\docs\项目总结100.txt`  // 第 100 名，tier=1（仅命中"项目"）
		paths[119] = `E:\docs\项目总结120.txt` // 第 120 名，tier=1
		return paths
	}
	buildSem := func() map[string]float64 {
		sem := make(map[string]float64, 6)
		for i := 0; i < 6; i++ {
			sem[fmt.Sprintf(`D:\sem\%02d.txt`, i)] = 0.99 - float64(i)*0.01
		}
		return sem
	}
	kwPaths := buildKw()
	const (
		kw100 = `E:\docs\项目总结100.txt`
		kw120 = `E:\docs\项目总结120.txt`
		sem5  = `D:\sem\04.txt` // 语义第 5 名（0.5/65≈0.00769）
		sem6  = `D:\sem\05.txt` // 语义第 6 名（0.5/66≈0.00758）
	)

	positions := func(gamma float64) map[string]int {
		got := newRRFTestSearcher().mergeRRFResults(kwResult(kwPaths...), buildSem(), 0.5, 0.5, true, "", query, gamma)
		pos := make(map[string]int, len(got.Files))
		for i, f := range got.Files {
			pos[f.Path] = i
		}
		return pos
	}

	t.Run("gamma=0.5 档位命中越过微弱分差", func(t *testing.T) {
		pos := positions(0.5)
		// k=20：kw100 0.5/120≈0.00417 + 0.5/21≈0.02381 = 0.02798 > sem6 0.5/26≈0.01923
		if pos[kw100] > pos[sem6] {
			t.Fatalf("档位加成应让 kw100 越过 sem6\n kw100=%d sem6=%d", pos[kw100], pos[sem6])
		}
	})
	t.Run("gamma=0 退化为纯 RRF", func(t *testing.T) {
		pos := positions(0)
		// 无档位加成：kw100 0.00417 < sem6 0.01923
		if pos[kw100] < pos[sem6] {
			t.Fatalf("gamma=0 时不应有档位加成\n kw100=%d sem6=%d", pos[kw100], pos[sem6])
		}
	})
	t.Run("档位加成不越过明显分差", func(t *testing.T) {
		pos := positions(0.2)
		// kw120：0.5/121≈0.00413 + 0.2/21≈0.00952 = 0.01365 < sem5 0.5/25=0.02
		if pos[kw120] < pos[sem5] {
			t.Fatalf("档位加成不应让 kw120 压过语义第5名\n kw120=%d sem5=%d", pos[kw120], pos[sem5])
		}
	})
}

// TestNoPostFusionTierSort 融合后不再做档位整体重排：gamma=0 时同分仍按关键词榜优先。
func TestNoPostFusionTierSort(t *testing.T) {
	hs := newRRFTestSearcher()
	kw := kwResult(`E:\docs\审计报告.md`)
	sem := map[string]float64{`E:\docs\01-架构设计方案.md`: 0.9}
	got := hs.mergeRRFResults(kw, sem, 0.5, 0.5, true, "", "架构设计", 0)
	want := []string{`E:\docs\审计报告.md`, `E:\docs\01-架构设计方案.md`}
	if gotOrder := resultPaths(got); !reflect.DeepEqual(gotOrder, want) {
		t.Fatalf("档位不得在融合后整体重排（gamma=0）\n got:  %v\n want: %v", gotOrder, want)
	}
}

// ——— C4：语义同分稳定 ———

// TestMergeRRFResults_ChannelAttribution 通道归因：sources / source_ranks / source_scores
// 必须与 From 口径一致（双路命中含两个来源），且不得影响融合排序。
func TestMergeRRFResults_ChannelAttribution(t *testing.T) {
	hs := newRRFTestSearcher()
	kw := kwResult(`D:\doc\a.txt`, `D:\doc\b.txt`)
	sem := map[string]float64{
		`D:\doc\b.txt`: 0.9, // 语义 rank1
		`D:\doc\c.txt`: 0.8, // 语义 rank2
	}

	got := hs.mergeRRFResults(kw, sem, 0.5, 0.5, true, "", "", 0)

	wantOrder := []string{`D:\doc\b.txt`, `D:\doc\a.txt`, `D:\doc\c.txt`}
	if gotOrder := resultPaths(got); !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Fatalf("通道归因不得改变融合排序\n got:  %v\n want: %v", gotOrder, wantOrder)
	}

	byPath := make(map[string]model.FileInfo, len(got.Files))
	for _, f := range got.Files {
		byPath[f.Path] = f
	}

	// a：仅关键词通道，rank1
	a := byPath[`D:\doc\a.txt`]
	if !reflect.DeepEqual(a.Sources, []string{model.SourceChannelKeyword}) {
		t.Fatalf("a sources=%v", a.Sources)
	}
	if a.SourceRanks[model.SourceChannelKeyword] != 1 {
		t.Fatalf("a ranks=%v", a.SourceRanks)
	}

	// b：双路命中，关键词 rank2 + 语义 rank1，语义分保留原始余弦值
	b := byPath[`D:\doc\b.txt`]
	if !reflect.DeepEqual(b.Sources, []string{model.SourceChannelKeyword, model.SourceChannelSemantic}) {
		t.Fatalf("b sources=%v", b.Sources)
	}
	if b.SourceRanks[model.SourceChannelKeyword] != 2 || b.SourceRanks[model.SourceChannelSemantic] != 1 {
		t.Fatalf("b ranks=%v", b.SourceRanks)
	}
	if b.SourceScores[model.SourceChannelSemantic] != 0.9 {
		t.Fatalf("b semantic score=%v, want 0.9", b.SourceScores[model.SourceChannelSemantic])
	}

	// c：仅语义通道，rank2
	c := byPath[`D:\doc\c.txt`]
	if !reflect.DeepEqual(c.Sources, []string{model.SourceChannelSemantic}) {
		t.Fatalf("c sources=%v", c.Sources)
	}
	if c.SourceRanks[model.SourceChannelSemantic] != 2 {
		t.Fatalf("c ranks=%v", c.SourceRanks)
	}
}

// TestApplyResultBias_OnlyWithinSameScoreCluster 文件级重排严格不跨 RRF 同分簇。
func TestApplyResultBias_OnlyWithinSameScoreCluster(t *testing.T) {
	hs := &HybridSearcher{}
	hs.SetResultBiasProvider(func(_, _, fileKey string) float64 {
		if fileKey == repository.CanonicalKey(`D:\doc\b.txt`) || fileKey == repository.CanonicalKey(`D:\doc\c.txt`) {
			return 1.03
		}
		return 1.0
	})
	files := []model.FileInfo{
		{Path: `D:\doc\a.txt`},
		{Path: `D:\doc\b.txt`},
		{Path: `D:\doc\c.txt`},
	}
	scores := map[string]float64{
		`D:\doc\a.txt`: 0.05,
		`D:\doc\b.txt`: 0.05, // 与 a 同档：可互换
		`D:\doc\c.txt`: 0.04, // 不同档：倍率再高也不得跨档
	}

	hs.applyResultBias(files, scores, "架构设计")

	want := []string{`D:\doc\b.txt`, `D:\doc\a.txt`, `D:\doc\c.txt`}
	if got := resultPaths(&model.SearchResult{Files: files}); !reflect.DeepEqual(got, want) {
		t.Fatalf("同分簇内重排结果错误\n got:  %v\n want: %v", got, want)
	}
	for _, f := range files {
		if f.FileKey == "" {
			t.Fatalf("重排后必须补齐 FileKey: %+v", f)
		}
	}
}

// TestApplyResultBias_NeutralKeepsOrder 无 provider / 倍率恒 1 时顺序与接入前完全一致。
func TestApplyResultBias_NeutralKeepsOrder(t *testing.T) {
	paths := []string{`D:\doc\a.txt`, `D:\doc\b.txt`, `D:\doc\c.txt`}
	scores := map[string]float64{paths[0]: 0.05, paths[1]: 0.05, paths[2]: 0.05}

	noProvider := &HybridSearcher{}
	files := []model.FileInfo{{Path: paths[0]}, {Path: paths[1]}, {Path: paths[2]}}
	noProvider.applyResultBias(files, scores, "架构设计")
	if got := resultPaths(&model.SearchResult{Files: files}); !reflect.DeepEqual(got, paths) {
		t.Fatalf("nil provider 改变了顺序: %v", got)
	}

	neutral := &HybridSearcher{}
	neutral.SetResultBiasProvider(func(_, _, _ string) float64 { return 1.0 })
	files = []model.FileInfo{{Path: paths[0]}, {Path: paths[1]}, {Path: paths[2]}}
	neutral.applyResultBias(files, scores, "架构设计")
	if got := resultPaths(&model.SearchResult{Files: files}); !reflect.DeepEqual(got, paths) {
		t.Fatalf("中性倍率改变了顺序: %v", got)
	}
}

// TestSemanticRankTieStable 同分命中名次由路径字典序决定，多次调用顺序一致。
func TestSemanticRankTieStable(t *testing.T) {
	hs := newRRFTestSearcher()
	sem := make(map[string]float64, 20)
	want := make([]string, 0, 20)
	for i := 0; i < 20; i++ {
		p := fmt.Sprintf(`D:\sem\%02d.txt`, i)
		sem[p] = 0.8 // 全部同分
		want = append(want, p)
	}
	sort.Strings(want)

	for round := 0; round < 20; round++ {
		copied := make(map[string]float64, len(sem))
		for k, v := range sem {
			copied[k] = v
		}
		got := resultPaths(hs.mergeRRFResults(&model.SearchResult{}, copied, 0, 0.5, true, "", "", 0))
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("第 %d 轮同分名次漂移\n got:  %v\n want: %v", round+1, got, want)
		}
	}
}

// ——— C7：精确命中秒回 / 语义硬超时 ———

// TestExactFilenameFastReturn Top N 内的文件名精确命中（tier=2）才触发秒回。
func TestExactFilenameFastReturn(t *testing.T) {
	files := []model.FileInfo{
		{Path: `E:\docs\项目验收报告.docx`},
		{Path: `E:\docs\其他材料.txt`},
	}
	if !exactFilenameHit(files, "项目验收报告", exactHitFastReturnTopN) {
		t.Fatal("文件名精确命中应触发秒回")
	}
	if exactFilenameHit(files, "无关查询词", exactHitFastReturnTopN) {
		t.Fatal("无文件名命中时不应触发秒回")
	}

	// 精确命中排在第 6 位：超出 Top5 窗口，不触发
	outside := make([]model.FileInfo, 0, 6)
	for i := 0; i < 5; i++ {
		outside = append(outside, model.FileInfo{Path: fmt.Sprintf(`E:\docs\无关%02d.txt`, i)})
	}
	outside = append(outside, model.FileInfo{Path: `E:\docs\项目验收报告.docx`})
	if exactFilenameHit(outside, "项目验收报告", exactHitFastReturnTopN) {
		t.Fatal("Top5 之外的精确命中不应触发秒回")
	}
}

// ——— 1-10b：料号/型号精确查询走 FTS5 ———

// TestIsExactCodeQuery 纯编号/型号查询判定（含中文即交给混合检索）。
func TestIsExactCodeQuery(t *testing.T) {
	cases := []struct {
		query string
		want  bool
	}{
		{"14-007-00387", true},
		{"AB-12", true},
		{"72V", true},
		{"14 007", true},
		{"电池均衡仪", false},
		{"14-007-00387 电池均衡仪", false},
		{"如何优化后台，避免哪些方法", false},
		{"", false},
		{"PDF", false},
	}
	for _, c := range cases {
		if got := isExactCodeQuery(c.query); got != c.want {
			t.Errorf("isExactCodeQuery(%q) = %v, want %v", c.query, got, c.want)
		}
	}
}

// TestModelQueryWeights_HyphenatedCode 带连字符的料号必须判定为型号查询并加权到 FTS5。
func TestModelQueryWeights_HyphenatedCode(t *testing.T) {
	a, b, ok := modelQueryWeights("14-007-00387", 0.5, 0.5)
	if !ok || a != 0.75 || b != 0.25 {
		t.Fatalf("modelQueryWeights(14-007-00387) = (%v, %v, %v), want (0.75, 0.25, true)", a, b, ok)
	}
	// 含中文的混合查询同样识别出料号单元（加权保留，语义仍参与）
	a, b, ok = modelQueryWeights("14-007-00387 电池均衡仪", 0.5, 0.5)
	if !ok || a != 0.75 || b != 0.25 {
		t.Fatalf("modelQueryWeights(混合查询) = (%v, %v, %v), want (0.75, 0.25, true)", a, b, ok)
	}
	// 纯中文问句不得触发自动覆盖，继续尊重用户滑块
	if a, b, ok := modelQueryWeights("如何优化后台，避免哪些方法", 0.5, 0.5); ok || a != 0.5 || b != 0.5 {
		t.Fatalf("中文问句不应加权: got (%v, %v, isModel=%v)", a, b, ok)
	}
}

// TestSemanticRPCBudget C7：语义硬超时常量必须大于合并宽限期，否则宽限期形同虚设。
func TestSemanticRPCBudget(t *testing.T) {
	if semanticRPCBudget != 4000*time.Millisecond {
		t.Fatalf("semanticRPCBudget=%v, want 4000ms", semanticRPCBudget)
	}
	if semanticMergeGraceDefault != 3000*time.Millisecond {
		t.Fatalf("semanticMergeGraceDefault=%v, want 3000ms", semanticMergeGraceDefault)
	}
	if semanticRPCBudget <= semanticMergeGraceDefault {
		t.Fatalf("语义硬超时(%v)必须大于合并宽限期(%v)", semanticRPCBudget, semanticMergeGraceDefault)
	}
	if semanticRPCWatchdogMargin <= 0 {
		t.Fatalf("看门狗余量必须为正，got %v", semanticRPCWatchdogMargin)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	<-ctx.Done()
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("超时 ctx 应返回 DeadlineExceeded，got %v", ctx.Err())
	}
}
