// Package feedback 搜索结果行为反馈（👍/👎/点击/隐式事件）的本地统计与调权建议。
//
// 设计边界：
//   - 长期只存聚合计数与「查询类型 × 文件摘要」的轻量画像，不存查询原文与明文路径；
//   - 纯本地 JSON 落盘（data/search_feedback.json），零网络、零大模型，带 version 便于演进；
//   - 通道级 ModalityBias 仍只消费 like/dislike，口径与历史保持一致；
//   - 文件级 ResultBias 只消费隐式事件，一期限幅 ±3%；open 只采集不参与（热度层独占）；
//   - 负信号（改写查询 / 秒关）只保留在当前会话内存中，不写长期画像。
package feedback

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// 反馈动作（与前端契约一致，AI 气泡赞踩与历史普通搜索点击共用）。
const (
	ActionClick   = "click"
	ActionLike    = "like"
	ActionDislike = "dislike"
)

// 隐式事件动作（普通搜索/语义搜索共用）。
const (
	// EventExposure 结果实际可见（IntersectionObserver 判定），权重 0，仅作会话索引与分母。
	EventExposure = "exposure"
	// EventClick 点击结果卡片（不打开）。
	EventClick = "click"
	// EventOpen 打开文件。一期只采集（Opens 计数），不参与 ResultBias。
	EventOpen = "open"
	// EventDwell 打开后停留超过阈值。
	EventDwell = "dwell"
	// EventCopy 复制文件内容/路径。
	EventCopy = "copy"
	// EventPreview 触发预览。
	EventPreview = "preview"
	// EventOpenDir 打开所在目录。
	EventOpenDir = "open_dir"
	// EventRewrite 改写查询再搜（负信号，仅会话内）。
	EventRewrite = "rewrite"
	// EventQuickClose 打开后立即关闭（负信号，仅会话内）。
	EventQuickClose = "quick_close"
)

// 通道级调权参数：样本太少不调（避免个别误点改变全局行为），倍率限制在 ±15%。
const (
	minBiasSamples = 6
	maxBias        = 1.15
	minBias        = 0.85
	biasStrength   = 0.30
)

// 文件级重排参数（一期）。
const (
	// ResultBiasMaxDelta 文件级重排最大偏移（±3%）：一期先保守，二期再评估放大。
	ResultBiasMaxDelta = 0.03
	// resultBiasMinSamples 文件画像样本 <2 不调权，避免单次误点改变排序。
	resultBiasMinSamples = 2
	// maxFileProfiles 文件画像总条数上限，超出按最近使用时间淘汰（近似 LRU）。
	maxFileProfiles = 5000
	// maxSessionQueries 会话内负信号最多保留的查询数，超出淘汰最早写入的。
	maxSessionQueries = 64
	// implicitFrontRank 位置归一化只统计前 N 位（名次从 1 起）。
	implicitFrontRank = 10
	// schemaVersion 落盘结构版本：旧版本（无 version 的扁平 map）仍可读取。
	schemaVersion = 1
)

// implicitWeights 隐式事件权重（乘位置归一化系数后累加到文件画像）。
// open 刻意不在此表：打开信号由热度层独占消费，本包只累计 Opens 供二期评估，
// 避免同一信号被 heat 与 resultBias 双重放大。
var implicitWeights = map[string]float64{
	EventClick:      1.0,
	EventDwell:      1.5,
	EventCopy:       2.0,
	EventPreview:    1.5,
	EventOpenDir:    1.0,
	EventQuickClose: -1.5,
	EventRewrite:    -1.0,
}

// Counters 单个「查询类型 × 结果模态」的累计计数。
type Counters struct {
	Clicks   int64 `json:"clicks"`
	Likes    int64 `json:"likes"`
	Dislikes int64 `json:"dislikes"`
}

// FileProfile 文件级行为画像（按查询类型分组存放）。
// Opens 只采集不参与排序，供二期评估「打开」信号的归属；
// Score 为位置归一化后的累积分，Samples 为参与计分的样本数。
type FileProfile struct {
	Score     float64 `json:"score"`
	Samples   int     `json:"samples"`
	Opens     int     `json:"opens,omitempty"`
	UpdatedAt int64   `json:"updated_at"`
}

// Event 一次隐式反馈事件。
// QueryKind 由上层按统一口径计算（ClassifyQueryKind），保证与通道级反馈分组一致；
// Query 仅用于会话内负信号定位与曝光索引，不落盘。
type Event struct {
	QueryKind string
	Query     string
	Action    string
	FileKey   string
	Rank      int
	// PrevQuery rewrite 事件携带上一轮查询：用于定位该轮已展示结果并施加会话内负分。
	PrevQuery string
}

// diskData 落盘结构（带 version，旧数据为扁平 counters map，可兼容读取）。
type diskData struct {
	Version  int                                `json:"version"`
	Counters map[string]*Counters               `json:"counters,omitempty"`
	Files    map[string]map[string]*FileProfile `json:"files,omitempty"`
}

// Store 行为反馈存储（并发安全；path 为空时退化为纯内存，便于测试）。
type Store struct {
	mu    sync.Mutex
	path  string
	data  map[string]*Counters
	files map[string]map[string]*FileProfile

	// 会话内负信号：查询（小写去空白）→ 文件摘要 → 累计负分（不落盘）。
	sessionNeg map[string]map[string]float64
	// 会话内曝光索引：查询 → 文件摘要 → 展示名次（供 rewrite 定位上一轮结果，不落盘）。
	sessionShown map[string]map[string]int
	// sessionOrder 会话查询的写入顺序，用于限制内存占用。
	sessionOrder []string

	loaded bool
}

// NewStore 创建存储；path 为空表示不落盘。
func NewStore(path string) *Store {
	return &Store{
		path:         path,
		data:         map[string]*Counters{},
		files:        map[string]map[string]*FileProfile{},
		sessionNeg:   map[string]map[string]float64{},
		sessionShown: map[string]map[string]int{},
	}
}

// counterKey 聚合键：查询类型 | 结果模态。
func counterKey(queryKind, modality string) string {
	return strings.TrimSpace(queryKind) + "|" + strings.TrimSpace(modality)
}

// Record 记录一次显式反馈（点击/赞/踩）；非法动作/模态直接忽略。
// 普通搜索的隐式事件走 RecordEvent，本方法保留给 AI 赞踩与历史调用方。
func (s *Store) Record(queryKind, modality, action string) {
	if s == nil || strings.TrimSpace(queryKind) == "" || strings.TrimSpace(modality) == "" {
		return
	}
	action = strings.ToLower(strings.TrimSpace(action))
	if action != ActionClick && action != ActionLike && action != ActionDislike {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()

	c := s.data[counterKey(queryKind, modality)]
	if c == nil {
		c = &Counters{}
		s.data[counterKey(queryKind, modality)] = c
	}
	switch action {
	case ActionClick:
		c.Clicks++
	case ActionLike:
		c.Likes++
	case ActionDislike:
		c.Dislikes++
	}
	s.saveLocked()
}

// RecordEvent 记录一次隐式事件。
//
// 长期画像只写 click/dwell/copy/preview/open_dir；open 只累计 Opens；
// rewrite/quick_close 只写会话内存，影响本会话内后续同查询展示，不落盘。
// 非法动作、空文件摘要、名次不在前 10 位的事件直接忽略（长尾噪声不进画像）。
func (s *Store) RecordEvent(ev Event) {
	if s == nil {
		return
	}
	action := strings.ToLower(strings.TrimSpace(ev.Action))
	queryKey := normalizeQuery(ev.Query)

	switch action {
	case EventExposure:
		if queryKey == "" || ev.FileKey == "" {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.loadLocked()
		s.trackSessionQueryLocked(queryKey)
		if s.sessionShown[queryKey] == nil {
			s.sessionShown[queryKey] = map[string]int{}
		}
		s.sessionShown[queryKey][ev.FileKey] = ev.Rank
		return

	case EventRewrite:
		prevKey := normalizeQuery(ev.PrevQuery)
		if prevKey == "" {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.loadLocked()
		s.trackSessionQueryLocked(prevKey)
		shown := s.sessionShown[prevKey]
		if len(shown) == 0 {
			return
		}
		if s.sessionNeg[prevKey] == nil {
			s.sessionNeg[prevKey] = map[string]float64{}
		}
		for fileKey, rank := range shown {
			s.sessionNeg[prevKey][fileKey] += implicitWeights[EventRewrite] * positionFactor(rank)
		}
		return
	}

	// open 不在权重表内：只采集 Opens，不产生分数贡献（热度层独占 open 信号）。
	isOpen := action == EventOpen
	weight, ok := implicitWeights[action]
	if !isOpen && !ok {
		return
	}
	if ev.FileKey == "" || strings.TrimSpace(ev.QueryKind) == "" {
		return
	}
	// 只统计前 10 位：名次缺失或超出窗口的事件不进入画像。
	if ev.Rank < 1 || ev.Rank > implicitFrontRank {
		return
	}
	var contribution float64
	if !isOpen {
		contribution = weight * positionFactor(ev.Rank)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()

	if action == EventQuickClose {
		if queryKey == "" {
			return
		}
		s.trackSessionQueryLocked(queryKey)
		if s.sessionNeg[queryKey] == nil {
			s.sessionNeg[queryKey] = map[string]float64{}
		}
		s.sessionNeg[queryKey][ev.FileKey] += contribution
		return // 负信号不写长期画像
	}

	profiles := s.files[ev.QueryKind]
	if profiles == nil {
		profiles = map[string]*FileProfile{}
		s.files[ev.QueryKind] = profiles
	}
	p := profiles[ev.FileKey]
	if p == nil {
		if s.fileProfileCountLocked() >= maxFileProfiles {
			s.evictOldestFileProfileLocked()
		}
		p = &FileProfile{}
		profiles[ev.FileKey] = p
	}
	if action == EventOpen {
		p.Opens++ // 只采集，不参与 ResultBias（heat 独占 open）
	} else {
		p.Score += contribution
		p.Samples++
	}
	p.UpdatedAt = time.Now().UnixMilli()
	s.saveLocked()
}

// ResultBias 返回文件级轻量重排倍率（1.0 = 不调），一期限幅 ±3%。
// 只读「queryKind × fileKey」长期画像 + 当前会话负信号；样本 <2 不调权。
// open 信号不计入（热度层独占），避免与 heat 双重放大。
func (s *Store) ResultBias(queryKind, query, fileKey string) float64 {
	if s == nil || strings.TrimSpace(queryKind) == "" || strings.TrimSpace(fileKey) == "" {
		return 1.0
	}
	s.mu.Lock()
	s.loadLocked()
	var delta float64
	if p := s.fileProfileLocked(queryKind, fileKey); p != nil && p.Samples >= resultBiasMinSamples {
		// 平均信号量纲约为 [-1.5, 2]，夹到 ±1 后再乘限幅，避免少量强信号直接顶满。
		avg := p.Score / float64(p.Samples)
		delta += ResultBiasMaxDelta * clampFloat(avg, -1, 1)
	}
	if queryKey := normalizeQuery(query); queryKey != "" {
		if neg := s.sessionNeg[queryKey][fileKey]; neg != 0 {
			delta += ResultBiasMaxDelta * clampFloat(neg, -1, 1)
		}
	}
	s.mu.Unlock()
	return 1 + clampFloat(delta, -ResultBiasMaxDelta, ResultBiasMaxDelta)
}

// ModalityBias 返回语义通道相对关键词通道的权重倍率（1.0 表示不调）。
// 只有「语义/关键词」两类反馈样本足够（点赞+点踩 ≥ minBiasSamples）时才生效。
func (s *Store) ModalityBias(queryKind string) float64 {
	if s == nil || strings.TrimSpace(queryKind) == "" {
		return 1.0
	}
	s.mu.Lock()
	s.loadLocked()
	sem := cloneCounters(s.data[counterKey(queryKind, "semantic")])
	kw := cloneCounters(s.data[counterKey(queryKind, "keyword")])
	s.mu.Unlock()

	if sem == nil && kw == nil {
		return 1.0
	}
	samples := int64(0)
	if sem != nil {
		samples += sem.Likes + sem.Dislikes
	}
	if kw != nil {
		samples += kw.Likes + kw.Dislikes
	}
	if samples < minBiasSamples {
		return 1.0
	}

	bias := 1.0 + biasStrength*(approvalRate(sem)-approvalRate(kw))
	if bias < minBias {
		return minBias
	}
	if bias > maxBias {
		return maxBias
	}
	return bias
}

// Snapshot 返回当前聚合计数副本（观测/测试用）。
func (s *Store) Snapshot() map[string]Counters {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	out := make(map[string]Counters, len(s.data))
	for k, v := range s.data {
		out[k] = *v
	}
	return out
}

// SnapshotFiles 返回文件画像副本（观测/测试用）。
func (s *Store) SnapshotFiles() map[string]map[string]FileProfile {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	out := make(map[string]map[string]FileProfile, len(s.files))
	for kind, profiles := range s.files {
		cp := make(map[string]FileProfile, len(profiles))
		for key, p := range profiles {
			if p != nil {
				cp[key] = *p
			}
		}
		out[kind] = cp
	}
	return out
}

// approvalRate 好评率：likes/(likes+dislikes)，无样本时返回中性 0.5。
func approvalRate(c *Counters) float64 {
	if c == nil {
		return 0.5
	}
	total := c.Likes + c.Dislikes
	if total <= 0 {
		return 0.5
	}
	return float64(c.Likes) / float64(total)
}

// cloneCounters 复制计数（避免解锁后继续读共享指针）。
func cloneCounters(c *Counters) *Counters {
	if c == nil {
		return nil
	}
	cp := *c
	return &cp
}

// normalizeQuery 会话内查询索引键：小写去首尾空白（仅内存使用，不落盘）。
func normalizeQuery(query string) string {
	return strings.ToLower(strings.TrimSpace(query))
}

// positionFactor 位置归一化系数 1/log2(1+rank)，rank 从 1 开始。
// 名次越靠后贡献越小，避免「第 10 位点击」被当成「第 1 位点击」。
func positionFactor(rank int) float64 {
	if rank < 1 {
		return 0
	}
	return 1 / math.Log2(1+float64(rank))
}

// clampFloat 把 v 限制在 [lo, hi]。
func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// trackSessionQueryLocked 登记会话查询并限制总数（调用方必须持有锁）。
func (s *Store) trackSessionQueryLocked(queryKey string) {
	if _, ok := s.sessionShown[queryKey]; ok {
		return
	}
	if _, ok := s.sessionNeg[queryKey]; ok {
		return
	}
	s.sessionOrder = append(s.sessionOrder, queryKey)
	for len(s.sessionOrder) > maxSessionQueries {
		evict := s.sessionOrder[0]
		s.sessionOrder = s.sessionOrder[1:]
		delete(s.sessionNeg, evict)
		delete(s.sessionShown, evict)
	}
}

// fileProfileLocked 读取指定分组下的文件画像（调用方必须持有锁）。
func (s *Store) fileProfileLocked(queryKind, fileKey string) *FileProfile {
	profiles := s.files[queryKind]
	if profiles == nil {
		return nil
	}
	return profiles[fileKey]
}

// fileProfileCountLocked 统计画像条目总数（调用方必须持有锁）。
func (s *Store) fileProfileCountLocked() int {
	n := 0
	for _, profiles := range s.files {
		n += len(profiles)
	}
	return n
}

// evictOldestFileProfileLocked 淘汰最久未更新的一个画像条目（近似 LRU，调用方必须持有锁）。
func (s *Store) evictOldestFileProfileLocked() {
	oldestKind, oldestKey := "", ""
	oldestAt := int64(1<<63 - 1)
	for kind, profiles := range s.files {
		for key, p := range profiles {
			if p == nil {
				continue
			}
			if p.UpdatedAt < oldestAt {
				oldestAt, oldestKind, oldestKey = p.UpdatedAt, kind, key
			}
		}
	}
	if oldestKind == "" {
		return
	}
	delete(s.files[oldestKind], oldestKey)
	if len(s.files[oldestKind]) == 0 {
		delete(s.files, oldestKind)
	}
}

// loadLocked 首次访问时读取磁盘（调用方必须持有锁）。
// 读取失败（首次运行无文件/文件损坏）按空数据继续，不让反馈文件影响搜索；
// 旧格式（无 version 的扁平 counters map）自动兼容。
func (s *Store) loadLocked() {
	if s.loaded {
		return
	}
	s.loaded = true
	if s.path == "" {
		return
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	var doc diskData
	if err := json.Unmarshal(raw, &doc); err == nil && (doc.Counters != nil || doc.Files != nil) {
		if doc.Counters != nil {
			s.data = doc.Counters
		}
		if doc.Files != nil {
			s.files = doc.Files
		}
		return
	}
	// 旧格式兼容：根节点直接是「查询类型|模态 → Counters」的扁平 map。
	var legacy map[string]*Counters
	if err := json.Unmarshal(raw, &legacy); err == nil && legacy != nil {
		s.data = legacy
	}
}

// saveLocked 落盘（调用方必须持有锁）。写失败静默：反馈是增强能力，不能影响搜索。
func (s *Store) saveLocked() {
	if s.path == "" {
		return
	}
	doc := diskData{Version: schemaVersion, Counters: s.data, Files: s.files}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, s.path)
}
