package service

// 文件热度服务（冷热分离阶段一，方案 §2.2 / §2.13）。
//
// 职责：
//   - 内存累计"曝光（结果展示）/ 打开"信号，LRU-K 保留最近 K 次事件；
//   - 批量落盘 Pebble（脏条目阈值 / 定时 / 退出兜底），搜索路径零 DB 写；
//   - 启动时按 VolumeSerial 重写 key（移动盘换盘符后热度不丢）；
//   - 按分位数（默认 P80）产出热清单，供插件拉取。

import (
	"math"
	"sort"
	"sync"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/execution"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/repository"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// 编译期契约：热度服务同时提供"热清单"（插件侧）与"排序加分"（主程序侧）
var _ execution.HeatProvider = (*HeatService)(nil)

const (
	// heatMinSpanMs 平均间隔下限：只有一次事件时避免除零并把分数放大成天文数字
	heatMinSpanMs = int64(60 * 1000)
	// heatMinQuantileSample 样本不足该数量时不做分位裁剪（全部视为热）
	heatMinQuantileSample = 200
	// heatFlushTickSec 落盘巡检间隔（实际是否落盘仍由配置的脏阈值/间隔决定）
	heatFlushTickSec = 30
)

// HeatHotFile 热清单条目（下发给插件的三元组）
type HeatHotFile struct {
	ID    string   // canonicalHash（插件建 map 用）
	Paths []string // 原始路径变体（LanceDB where 展开用）
	Score float64  // 衰减后热度
}

// heatMem 内存热度条目
type heatMem struct {
	key          string
	paths        []string
	drive        string
	volumeSerial string
	relPath      string
	times        []int64
	weights      []float32
	score        float64
	updatedAt    int64
	offline      bool
	dirty        bool
}

// HeatService 热度服务（线程安全）
type HeatService struct {
	repo        *repository.HeatRepo
	cfgProvider func() model.HeatConfig
	logger      *utils.Logger

	mu      sync.Mutex
	entries map[string]*heatMem
	dirty   int
	inited  bool

	flushMu   sync.Mutex // 串行化落盘，避免定时与退出 flush 并发写同一批条目
	lastFlush time.Time

	// stateMu 串行化启动/关闭状态迁移：支持"启动时空转、运行中再开启"（用户手动开热度开关）
	stateMu    sync.Mutex
	loaded     bool // 已完成历史加载 + 落盘协程启动
	stopped    bool
	idleLogged bool

	stopOnce sync.Once
	stopCh   chan struct{}
	wg       sync.WaitGroup
}

// NewHeatService 创建热度服务；cfgProvider 每次读取最新配置（支持运行时开关）
func NewHeatService(repo *repository.HeatRepo, cfgProvider func() model.HeatConfig, logger *utils.Logger) *HeatService {
	if repo == nil {
		panic("NewHeatService: repo is nil")
	}
	if cfgProvider == nil {
		panic("NewHeatService: cfgProvider is nil")
	}
	if logger == nil {
		panic("NewHeatService: logger is nil")
	}
	return &HeatService{
		repo:        repo,
		cfgProvider: cfgProvider,
		logger:      logger,
		entries:     make(map[string]*heatMem),
		stopCh:      make(chan struct{}),
	}
}

// Start 启动：加载历史热度 → VolumeSerial 重映射 → 后台落盘协程。
// 幂等；建议在后台初始化中调用（含一次前缀扫描，不阻塞窗口可见）。
// 关闭态只记一次日志、不消耗启动机会：用户随后在设置里打开热度开关时
// 仍可通过 Enable 完成历史加载（人工操作优先，无需重启软件）。
func (s *HeatService) Start() { s.startOrIdle() }

// Enable 运行中开启热度（配置已置 Enabled=true 后调用）：
// 完成历史加载并启动落盘协程，与 Start 共用同一幂等入口。
func (s *HeatService) Enable() { s.startOrIdle() }

// startOrIdle 配置开启才真正初始化；关闭态仅记录日志并保持待命。
func (s *HeatService) startOrIdle() {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.loaded || s.stopped {
		return
	}
	if !s.cfgProvider().Normalize().Enabled {
		if !s.idleLogged {
			s.idleLogged = true
			s.logger.Info("[Heat] disabled by config, service idle")
		}
		return
	}
	s.load()
	s.remapVolumes()
	s.wg.Add(1)
	go s.flushLoop()
	s.loaded = true
	s.logger.Info("[Heat] service started")
}

// Stop 停止后台协程并强制落盘（退出兜底）
func (s *HeatService) Stop() {
	s.stateMu.Lock()
	s.stopped = true
	s.stateMu.Unlock()
	s.stopOnce.Do(func() { close(s.stopCh) })
	s.wg.Wait()
	s.flush(true)
}

// load 前缀扫描全部热度条目
func (s *HeatService) load() {
	start := time.Now()
	list, err := s.repo.ScanAll()
	if err != nil {
		s.logger.Warnf("[Heat] scan heat entries failed: %v", err)
	}
	mem := make(map[string]*heatMem, len(list))
	for _, e := range list {
		if e.Key == "" {
			continue
		}
		mem[e.Key] = &heatMem{
			key:          e.Key,
			paths:        e.Paths,
			drive:        e.Drive,
			volumeSerial: e.VolumeSerial,
			relPath:      e.RelPath,
			times:        e.Times,
			weights:      e.Weights,
			score:        e.Score,
			updatedAt:    e.UpdatedAt,
			offline:      e.Offline,
		}
	}
	s.mu.Lock()
	s.entries = mem
	s.inited = true
	s.mu.Unlock()
	s.logger.Infof("[Heat] loaded %d entries in %v", len(mem), time.Since(start))
}

// flushLoop 定时检查落盘
func (s *HeatService) flushLoop() {
	defer s.wg.Done()
	ticker := time.NewTicker(heatFlushTickSec * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
			s.flush(false)
		}
	}
}

// RecordExposure 记录曝光信号（搜索结果被展示）；paths 由调用方截断到配置条数
func (s *HeatService) RecordExposure(paths []string) {
	cfg := s.cfgProvider().Normalize()
	if !cfg.Enabled {
		return
	}
	s.record(paths, cfg.ExposureWeight, "", cfg)
}

// RecordOpen 记录打开信号（唯一的强信号）；volumeSerial 由调用方复用已有查询结果
func (s *HeatService) RecordOpen(path, volumeSerial string) {
	cfg := s.cfgProvider().Normalize()
	if !cfg.Enabled {
		return
	}
	s.record([]string{path}, cfg.OpenWeight, volumeSerial, cfg)
}

// record 更新内存条目（只改内存，不写库）
func (s *HeatService) record(paths []string, weight float64, volumeSerial string, cfg model.HeatConfig) {
	now := time.Now().UnixMilli()
	window := cfg.K
	if window <= 0 {
		window = 10
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.inited {
		return
	}
	for _, p := range paths {
		if p == "" {
			continue
		}
		key := repository.CanonicalKey(p)
		if key == "" {
			continue
		}
		e := s.entries[key]
		if e == nil {
			e = &heatMem{key: key, drive: "", relPath: ""}
			s.entries[key] = e
		}
		if newPaths, added, overflow := repository.AppendHeatVariant(e.paths, p); added {
			e.paths = newPaths
			if len(e.paths) == 1 {
				e.drive, e.relPath = repository.SplitVolumePath(p)
			}
		} else if overflow {
			s.logger.Warnf("[Heat] path variants overflow key=%s n=%d, drop %s", key, len(e.paths), p)
		}
		e.times = append(e.times, now)
		e.weights = append(e.weights, float32(weight))
		if len(e.times) > window {
			e.times = e.times[len(e.times)-window:]
			e.weights = e.weights[len(e.weights)-window:]
		}
		if volumeSerial != "" && e.volumeSerial == "" {
			e.volumeSerial = volumeSerial
		}
		if e.volumeSerial != "" && e.drive == "" && len(e.paths) > 0 {
			e.drive, e.relPath = repository.SplitVolumePath(e.paths[0])
		}
		e.updatedAt = now
		e.score = computeHeatScore(e, now, cfg)
		e.offline = false
		if !e.dirty {
			e.dirty = true
			s.dirty++
		}
	}
}

// HotFiles 按分位数产出热清单（降序、上限截断）
func (s *HeatService) HotFiles(limit int, quantile float64) []HeatHotFile {
	cfg := s.cfgProvider().Normalize()
	if !cfg.Enabled {
		return nil
	}
	if limit <= 0 {
		limit = cfg.HotListLimit
	}
	if quantile < 0.5 || quantile > 0.99 {
		quantile = cfg.HotQuantile
	}

	now := time.Now().UnixMilli()
	s.mu.Lock()
	items := make([]HeatHotFile, 0, len(s.entries))
	for _, e := range s.entries {
		if len(e.times) == 0 {
			continue
		}
		score := computeHeatScore(e, now, cfg)
		if score <= 0 {
			continue
		}
		items = append(items, HeatHotFile{
			ID:    e.key,
			Paths: append([]string(nil), e.paths...),
			Score: score,
		})
	}
	s.mu.Unlock()

	sort.Slice(items, func(i, j int) bool {
		if items[i].Score != items[j].Score {
			return items[i].Score > items[j].Score
		}
		return items[i].ID < items[j].ID
	})

	// 样本不足：全部视为热，避免冷启动阶段热区为空。
	// items 已按分数降序，P80 阈值即"从高分端数 20% 处"的分值（保留 top 20%）。
	if len(items) >= heatMinQuantileSample {
		idx := int((1 - quantile) * float64(len(items)-1))
		if idx < 0 {
			idx = 0
		}
		if idx >= len(items) {
			idx = len(items) - 1
		}
		threshold := items[idx].Score
		filtered := items[:0]
		for _, it := range items {
			if it.Score >= threshold {
				filtered = append(filtered, it)
			}
		}
		items = filtered
	}
	if len(items) > limit {
		items = items[:limit]
	}
	return items
}

// HeatScores 搜索排序用的热度归一化分值（阶段三，方案 v1.2 §2.6）。
//
// 只对"候选集中热门前 (1 - HotQuantile)"（默认 Top 20%）返回 0~1 的归一化分数，
// 其余路径不返回——避免处于噪声区间的热度参与平手裁决造成结果抖动。
// 热度关闭、无任何命中时返回 nil，调用方退化为纯权重排序。
//
// 性能：仅内存查表（路径 canonical 化 + map 命中），不做 DB 访问；候选集上限为
// 单次搜索返回条数（≤ MaxSearchResults），单次开销在百微秒级。
func (s *HeatService) HeatScores(paths []string) map[string]float64 {
	cfg := s.cfgProvider().Normalize()
	if !cfg.Enabled || len(paths) == 0 {
		return nil
	}
	now := time.Now().UnixMilli()

	type cand struct {
		path  string
		score float64
	}
	cands := make([]cand, 0, len(paths))
	maxScore := 0.0

	s.mu.Lock()
	seen := make(map[string]struct{}, len(paths))
	for _, p := range paths {
		key := repository.CanonicalKey(p)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		e, ok := s.entries[key]
		if !ok || len(e.times) == 0 {
			continue
		}
		score := computeHeatScore(e, now, cfg)
		if score <= 0 {
			continue
		}
		cands = append(cands, cand{path: p, score: score})
		if score > maxScore {
			maxScore = score
		}
	}
	s.mu.Unlock()

	if len(cands) == 0 || maxScore <= 0 {
		return nil
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		return cands[i].path < cands[j].path
	})

	top := int(math.Ceil(float64(len(cands)) * (1 - cfg.HotQuantile)))
	if top < 1 {
		top = 1
	}
	if top > len(cands) {
		top = len(cands)
	}
	out := make(map[string]float64, top)
	for _, c := range cands[:top] {
		out[c.path] = c.score / maxScore
	}
	return out
}

// flush 落盘脏条目。force=true 时忽略阈值与时间间隔（退出/手动）。
func (s *HeatService) flush(force bool) {
	s.flushMu.Lock()
	defer s.flushMu.Unlock()

	cfg := s.cfgProvider().Normalize()
	s.mu.Lock()
	if s.dirty == 0 {
		s.mu.Unlock()
		return
	}
	if !force {
		if s.dirty < cfg.FlushDirtyThreshold &&
			time.Since(s.lastFlush) < time.Duration(cfg.FlushIntervalSec)*time.Second {
			s.mu.Unlock()
			return
		}
	}
	puts := make([]*repository.HeatEntry, 0, s.dirty)
	marked := make([]*heatMem, 0, s.dirty)
	for _, e := range s.entries {
		if !e.dirty {
			continue
		}
		puts = append(puts, &repository.HeatEntry{
			Key:          e.key,
			Paths:        e.paths,
			Drive:        e.drive,
			VolumeSerial: e.volumeSerial,
			RelPath:      e.relPath,
			Times:        e.times,
			Weights:      e.weights,
			Score:        e.score,
			UpdatedAt:    e.updatedAt,
			Offline:      e.offline,
		})
		marked = append(marked, e)
	}
	s.mu.Unlock()

	// 超上限淘汰：按当前分数保留 Top MaxEntries（只在新条目溢出时才发生）
	deletes := s.collectOverflow(cfg.MaxEntries)

	start := time.Now()
	err := s.repo.Apply(puts, deletes)
	s.mu.Lock()
	if err != nil {
		// 落盘失败：保持脏标记，下轮重试
		s.logger.Warnf("[Heat] flush %d entries failed: %v", len(puts), err)
	} else {
		for _, e := range marked {
			e.dirty = false
			s.dirty--
		}
		s.lastFlush = time.Now()
		s.logger.Debugf("[Heat] flushed %d entries (%d evicted) in %v", len(puts), len(deletes), time.Since(start))
	}
	s.mu.Unlock()
}

// collectOverflow 返回需要删除的 key（全局条目超过上限时按分数淘汰低分项），并同步移出内存
func (s *HeatService) collectOverflow(maxEntries int) []string {
	if maxEntries <= 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	excess := len(s.entries) - maxEntries
	if excess <= 0 {
		return nil
	}
	lowest := make([]*heatMem, 0, len(s.entries))
	for _, e := range s.entries {
		lowest = append(lowest, e)
	}
	sort.Slice(lowest, func(i, j int) bool { return lowest[i].score < lowest[j].score })
	if excess > len(lowest) {
		excess = len(lowest)
	}
	deletes := make([]string, 0, excess)
	for _, e := range lowest[:excess] {
		deletes = append(deletes, e.key)
		if e.dirty {
			s.dirty--
		}
		delete(s.entries, e.key)
	}
	return deletes
}

// remapVolumes 启动时按 VolumeSerial 重写 key（移动盘换盘符场景）。
// 卷不在线时仅标记 offline，绝不清零热度。
func (s *HeatService) remapVolumes() {
	// 无带卷序列号的条目时不必探测盘符（枚举盘符在异常设备上可能耗时数秒）
	s.mu.Lock()
	needProbe := false
	for _, e := range s.entries {
		if e.volumeSerial != "" && len(e.paths) > 0 {
			needProbe = true
			break
		}
	}
	s.mu.Unlock()
	if !needProbe {
		return
	}
	driveMap := utils.GetVolumeToDriveMap()
	if len(driveMap) == 0 {
		return
	}

	s.mu.Lock()
	scanned := len(s.entries)
	rewritten := 0
	offline := 0
	deletes := make([]string, 0)
	for key, e := range s.entries {
		if e.volumeSerial == "" || len(e.paths) == 0 {
			continue
		}
		currentDrive, ok := driveMap[e.volumeSerial]
		if !ok {
			offline++
			if !e.offline {
				e.offline = true
				e.dirty = true
				s.dirty++
			}
			continue
		}
		wasOffline := e.offline
		e.offline = false
		newPath := utils.RemapPath(e.paths[0], e.volumeSerial, currentDrive)
		newKey := repository.CanonicalKey(newPath)
		if newKey == "" || newKey == key {
			// 盘符未变：卷重新上线时要把 offline=false 落盘
			if wasOffline && !e.dirty {
				e.dirty = true
				s.dirty++
			}
			continue
		}
		delete(s.entries, key)
		if e.dirty {
			s.dirty--
		}
		if target, exists := s.entries[newKey]; exists {
			// 目标 key 已存在（新盘符下已被记录过）：合并事件后删旧 key
			target.times = append(target.times, e.times...)
			target.weights = append(target.weights, e.weights...)
			if len(target.times) > 100 {
				target.times = target.times[len(target.times)-100:]
				target.weights = target.weights[len(target.weights)-100:]
			}
			if merged, added, _ := repository.AppendHeatVariant(target.paths, newPath); added {
				target.paths = merged
			}
			target.dirty = true
			s.dirty++
		} else {
			e.key = newKey
			e.paths = []string{newPath}
			e.drive, e.relPath = repository.SplitVolumePath(newPath)
			e.dirty = true
			s.dirty++
			s.entries[newKey] = e
		}
		deletes = append(deletes, key)
		rewritten++
	}

	if rewritten == 0 && offline == 0 {
		s.mu.Unlock()
		return
	}
	// 迁移量小（仅盘符变化的条目），全部重写一次即可
	puts := make([]*repository.HeatEntry, 0, len(s.entries))
	for _, e := range s.entries {
		puts = append(puts, &repository.HeatEntry{
			Key: e.key, Paths: e.paths, Drive: e.drive, VolumeSerial: e.volumeSerial,
			RelPath: e.relPath, Times: e.times, Weights: e.weights, Score: e.score,
			UpdatedAt: e.updatedAt, Offline: e.offline,
		})
	}
	s.mu.Unlock()

	if err := s.repo.Apply(puts, deletes); err != nil {
		s.logger.Warnf("[Heat] remap flush failed: %v", err)
	} else {
		s.mu.Lock()
		for _, e := range s.entries {
			e.dirty = false
		}
		s.dirty = 0
		s.mu.Unlock()
	}
	s.logger.Infof("[Heat] remap done: scanned=%d rewritten=%d offline=%d", scanned, rewritten, offline)
}

// computeHeatScore 热度 = 加权次数 / 平均间隔（下限 60s）/ 全局衰减
func computeHeatScore(e *heatMem, now int64, cfg model.HeatConfig) float64 {
	n := len(e.times)
	if n == 0 {
		return 0
	}
	var weightSum float64
	for _, w := range e.weights {
		weightSum += float64(w)
	}
	if weightSum <= 0 {
		return 0
	}
	span := e.times[n-1] - e.times[0]
	if span < heatMinSpanMs {
		span = heatMinSpanMs
	}
	halfLifeDays := cfg.HalfLifeDays
	if halfLifeDays <= 0 {
		halfLifeDays = 7
	}
	age := now - e.times[n-1]
	if age < 0 {
		age = 0
	}
	return weightSum / float64(span) / (1 + float64(age)/(halfLifeDays*86400000))
}
