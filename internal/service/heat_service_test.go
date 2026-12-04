package service

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/database"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/repository"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

func newTestHeatService(t *testing.T) (*HeatService, *repository.HeatRepo, *model.HeatConfig) {
	t.Helper()
	db, err := database.NewDB(filepath.Join(t.TempDir(), "heat.db"))
	if err != nil {
		t.Fatalf("open pebble: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	cfg := model.DefaultHeatConfig()
	cfg.Enabled = true
	repo := repository.NewHeatRepo(db)
	svc := NewHeatService(repo, func() model.HeatConfig { return cfg.Normalize() }, utils.NewLogger())
	t.Cleanup(svc.Stop) // LIFO：先 Stop（落盘）后关库
	return svc, repo, &cfg
}

func TestHeatService_DisabledNoop(t *testing.T) {
	db, err := database.NewDB(filepath.Join(t.TempDir(), "heat.db"))
	if err != nil {
		t.Fatalf("open pebble: %v", err)
	}
	defer db.Close()

	cfg := model.DefaultHeatConfig() // Enabled=false
	svc := NewHeatService(repository.NewHeatRepo(db), func() model.HeatConfig { return cfg }, utils.NewLogger())
	svc.Start()
	defer svc.Stop()

	svc.RecordOpen(`D:\docs\a.md`, "SERIAL")
	svc.RecordExposure([]string{`D:\docs\a.md`})
	if got := svc.HotFiles(0, 0); len(got) != 0 {
		t.Errorf("disabled service returned %d hot files, want 0", len(got))
	}
}

func TestHeatService_RecordOpenBeatsExposure(t *testing.T) {
	svc, _, _ := newTestHeatService(t)
	svc.Start()

	svc.RecordOpen(`D:\docs\opened.md`, "SERIAL1")
	svc.RecordExposure([]string{`D:\docs\exposed.md`})

	items := svc.HotFiles(0, 0)
	if len(items) != 2 {
		t.Fatalf("hot files = %d, want 2", len(items))
	}
	byKey := map[string]HeatHotFile{}
	for _, it := range items {
		byKey[it.ID] = it
	}
	open := byKey[repository.CanonicalKey(`D:\docs\opened.md`)]
	exposed := byKey[repository.CanonicalKey(`D:\docs\exposed.md`)]
	if open.Score <= exposed.Score {
		t.Errorf("open score %.6f should exceed exposure score %.6f", open.Score, exposed.Score)
	}
	if len(open.Paths) != 1 || open.Paths[0] != `D:\docs\opened.md` {
		t.Errorf("paths variant missing in hot file: %+v", open)
	}
}

func TestHeatService_WindowTruncation(t *testing.T) {
	svc, _, cfg := newTestHeatService(t)
	svc.Start()

	for i := 0; i < cfg.K+5; i++ {
		svc.RecordOpen(`D:\docs\hot.md`, "")
	}
	svc.mu.Lock()
	e := svc.entries[repository.CanonicalKey(`D:\docs\hot.md`)]
	svc.mu.Unlock()
	if e == nil {
		t.Fatal("entry not recorded")
	}
	if len(e.times) != cfg.K || len(e.weights) != cfg.K {
		t.Errorf("LRU-K window = (%d,%d), want %d", len(e.times), len(e.weights), cfg.K)
	}
}

func TestHeatService_FlushAndReload(t *testing.T) {
	svc, repo, _ := newTestHeatService(t)
	svc.Start()
	svc.RecordOpen(`D:\docs\persist.md`, "SERIAL9")
	svc.Stop()

	entry, err := repo.Get(repository.CanonicalKey(`D:\docs\persist.md`))
	if err != nil || entry == nil {
		t.Fatalf("entry not flushed: %v", err)
	}
	if entry.VolumeSerial != "SERIAL9" || len(entry.Times) != 1 {
		t.Errorf("persisted entry = %+v", entry)
	}

	// 重启后加载：热清单仍然可用（不依赖本次内存）
	cfg := model.DefaultHeatConfig()
	cfg.Enabled = true
	svc2 := NewHeatService(repo, func() model.HeatConfig { return cfg.Normalize() }, utils.NewLogger())
	svc2.Start()
	defer svc2.Stop()
	items := svc2.HotFiles(0, 0)
	if len(items) != 1 || items[0].ID != repository.CanonicalKey(`D:\docs\persist.md`) {
		t.Errorf("reloaded hot files = %+v", items)
	}
}

func TestHeatService_QuantileKeepsTop20Percent(t *testing.T) {
	svc, _, cfg := newTestHeatService(t)

	now := time.Now().UnixMilli()
	svc.mu.Lock()
	for i := 0; i < 300; i++ {
		p := fmt.Sprintf(`D:\q\%03d.md`, i)
		e := &heatMem{
			key:     repository.CanonicalKey(p),
			paths:   []string{p},
			times:   []int64{now - int64(300-i)*86400000, now},
			weights: []float32{1, 1},
		}
		e.score = computeHeatScore(e, now, cfg.Normalize())
		svc.entries[e.key] = e
	}
	svc.mu.Unlock()

	items := svc.HotFiles(0, 0)
	if len(items) < 50 || len(items) > 70 {
		t.Fatalf("P80 kept %d of 300 entries, want ≈60 (top 20%%)", len(items))
	}
	// 分位裁剪后仍按分数降序
	for i := 1; i < len(items); i++ {
		if items[i-1].Score < items[i].Score {
			t.Fatalf("hot files not sorted at %d: %f < %f", i, items[i-1].Score, items[i].Score)
		}
	}
}

// seedRankingHeat 造 10 条热度递增的条目（打开次数 1..10，平均间隔相同），
// 返回对应路径（分数升序）。阶段三 §2.6：HeatScores 只应返回 Top 20%。
func seedRankingHeat(t *testing.T, svc *HeatService) []string {
	t.Helper()
	now := time.Now().UnixMilli()
	paths := make([]string, 0, 10)
	svc.mu.Lock()
	for i := 0; i < 10; i++ {
		p := fmt.Sprintf(`D:\rank\%02d.md`, i)
		e := &heatMem{key: repository.CanonicalKey(p), paths: []string{p}}
		for j := 0; j <= i; j++ {
			e.times = append(e.times, now-int64(j)*60000)
			e.weights = append(e.weights, 1)
		}
		svc.entries[e.key] = e
		paths = append(paths, p)
	}
	svc.mu.Unlock()
	return paths
}

func TestHeatScores_TopQuantileAndNormalize(t *testing.T) {
	svc, _, _ := newTestHeatService(t)
	paths := seedRankingHeat(t, svc)

	scores := svc.HeatScores(paths)
	if len(scores) != 2 {
		t.Fatalf("10 条候选的 Top 20%% 应为 2 条，实际 %d：%v", len(scores), scores)
	}
	hottest := paths[len(paths)-1]
	if got := scores[hottest]; got <= 0 || got > 1.0000001 {
		t.Fatalf("最热条目应归一化为 1，实际 %v", got)
	}
	if got := scores[hottest]; got < 0.999 {
		t.Fatalf("最热条目归一化值应接近 1，实际 %v", got)
	}
	for _, p := range paths[:len(paths)-2] {
		if _, ok := scores[p]; ok {
			t.Fatalf("非 Top 20%% 的条目不应参与平手裁决：%s", p)
		}
	}
}

func TestHeatScores_CanonicalVariantHits(t *testing.T) {
	svc, _, _ := newTestHeatService(t)
	seedRankingHeat(t, svc)

	// 热度按 canonical key 存储，搜索结果里的 path 大小写/斜杠写法不同也要能命中
	scores := svc.HeatScores([]string{`d:/RANK/09.MD`})
	if len(scores) != 1 {
		t.Fatalf("路径变体未命中：%v", scores)
	}
	if got := scores[`d:/RANK/09.MD`]; got < 0.999 {
		t.Fatalf("变体命中但分值异常：%v", got)
	}
}

func TestHeatScores_UnknownOrEmptyPathsReturnsNil(t *testing.T) {
	svc, _, _ := newTestHeatService(t)

	if scores := svc.HeatScores(nil); scores != nil {
		t.Fatalf("空候选集应返回 nil，实际 %v", scores)
	}
	if scores := svc.HeatScores([]string{`D:\nowhere\x.md`}); scores != nil {
		t.Fatalf("无热度命中应返回 nil，实际 %v", scores)
	}
}

func TestHeatScores_DisabledReturnsNil(t *testing.T) {
	db, err := database.NewDB(filepath.Join(t.TempDir(), "heat.db"))
	if err != nil {
		t.Fatalf("open pebble: %v", err)
	}
	defer db.Close()

	cfg := model.DefaultHeatConfig() // Enabled=false
	svc := NewHeatService(repository.NewHeatRepo(db), func() model.HeatConfig { return cfg }, utils.NewLogger())
	if scores := svc.HeatScores([]string{`D:\docs\a.md`}); scores != nil {
		t.Fatalf("热度关闭时应返回 nil，实际 %v", scores)
	}
}
