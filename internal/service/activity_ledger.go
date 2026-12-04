package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ============================================================================
// 智能化阶梯四：文件活动台账（智能晨报的数据来源）
//
// 复用文件监控事件流（collector 的按路径合并后的最终事件），做「按天」的轻量累加，
// 为晨报提供「今天/昨天新增、修改、删除了多少文件、集中在哪些目录/类型」的事实。
//
// 资源纪律（对应「禁止过度消耗资源」与「待机 200MB 底座」）：
//  1. 内存：只保留最近 activityRetentionDays 天，每天一个定长结构 + 有硬上限的 map（防词表爆炸）；
//  2. 磁盘：每天一个 JSON 快照（<data>/activity/YYYY-MM-DD.json，约 1KB/天），
//     由外部 ticker 每 5 分钟调一次 Flush（不是每个文件事件落盘）；
//  3. 采集：Record 为 O(1) 加锁累加，无 IO、无分配热点，可安全放在监控回调里；
//  4. 失败姿势：任何 IO 失败只记日志并返回错误，绝不影响文件监控与索引主链路。
// ============================================================================

const (
	// activityRetentionDays 台账保留天数（超过的日期在内存与磁盘上都被清理）
	activityRetentionDays = 30
	// activityMaxDirsPerDay 单日目录分布的最大条目数（超出丢弃，防止大目录树撑爆内存）
	activityMaxDirsPerDay = 200
	// activityMaxExtsPerDay 单日扩展名分布的最大条目数
	activityMaxExtsPerDay = 100
	// activityDirDepth 目录聚合深度：盘符 + 前两级目录（如 D:\工作\项目A）
	activityDirDepth = 2
	// activityDateLayout 日期键格式（同时也是快照文件名）
	activityDateLayout = "2006-01-02"
)

// DayActivity 单日的文件活动累加统计（可直接序列化为快照 JSON）
type DayActivity struct {
	Date     string         `json:"date"`
	Created  int            `json:"created"`
	Modified int            `json:"modified"`
	Deleted  int            `json:"deleted"`
	Renamed  int            `json:"renamed"`
	Dirs     map[string]int `json:"dirs,omitempty"` // 目录 → 事件数
	Exts     map[string]int `json:"exts,omitempty"` // 扩展名（小写，含点）→ 事件数
}

// Total 当日事件总数
func (d *DayActivity) Total() int {
	if d == nil {
		return 0
	}
	return d.Created + d.Modified + d.Deleted + d.Renamed
}

// clone 深拷贝（对外返回快照，避免调用方读到正在被采集协程改写的 map）
func (d *DayActivity) clone() *DayActivity {
	if d == nil {
		return nil
	}
	cp := &DayActivity{
		Date:     d.Date,
		Created:  d.Created,
		Modified: d.Modified,
		Deleted:  d.Deleted,
		Renamed:  d.Renamed,
	}
	if len(d.Dirs) > 0 {
		cp.Dirs = make(map[string]int, len(d.Dirs))
		for k, v := range d.Dirs {
			cp.Dirs[k] = v
		}
	}
	if len(d.Exts) > 0 {
		cp.Exts = make(map[string]int, len(d.Exts))
		for k, v := range d.Exts {
			cp.Exts[k] = v
		}
	}
	return cp
}

// FileActivityLedger 文件活动台账
type FileActivityLedger struct {
	mu     sync.Mutex
	days   map[string]*DayActivity
	dirty  map[string]bool // 待落盘的日期（避免每次刷盘都重写全部 30 天）
	dir    string          // 快照目录；为空表示不落盘（纯内存模式，单测用）
	logger *utils.Logger
	now    func() time.Time // 可注入时钟（单测跨天/跨保留期用）
}

// NewFileActivityLedger 创建活动台账。baseDir 为空时退化为纯内存台账（不落盘）。
func NewFileActivityLedger(baseDir string, logger *utils.Logger) *FileActivityLedger {
	return &FileActivityLedger{
		days:   make(map[string]*DayActivity),
		dirty:  make(map[string]bool),
		dir:    strings.TrimSpace(baseDir),
		logger: logger,
		now:    time.Now,
	}
}

// Load 从磁盘加载最近快照（启动时调用一次）。目录缺失/文件损坏只跳过并记日志。
func (l *FileActivityLedger) Load() {
	if l == nil || l.dir == "" {
		return
	}
	entries, err := os.ReadDir(l.dir)
	if err != nil {
		if !os.IsNotExist(err) {
			l.warnf("[ActivityLedger] 读取活动快照目录失败（忽略）：%v", err)
		}
		return
	}

	cutoff := l.now().AddDate(0, 0, -activityRetentionDays).Format(activityDateLayout)
	loaded := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		date := strings.TrimSuffix(entry.Name(), ".json")
		if _, perr := time.Parse(activityDateLayout, date); perr != nil {
			continue
		}
		if date < cutoff {
			continue // 超出保留期：不加载（后续 Flush 也不会重写）
		}
		raw, rerr := os.ReadFile(filepath.Join(l.dir, entry.Name()))
		if rerr != nil {
			l.warnf("[ActivityLedger] 读取快照 %s 失败（忽略）：%v", entry.Name(), rerr)
			continue
		}
		var day DayActivity
		if uerr := json.Unmarshal(raw, &day); uerr != nil {
			l.warnf("[ActivityLedger] 解析快照 %s 失败（忽略）：%v", entry.Name(), uerr)
			continue
		}
		day.Date = date
		l.mu.Lock()
		l.days[date] = &day
		l.mu.Unlock()
		loaded++
	}
	if loaded > 0 {
		l.infof("[ActivityLedger] 已加载 %d 天文件活动快照", loaded)
	}
}

// Record 记录一次文件活动（由文件监控事件回调调用，必须轻量）。
// eventType 取值与 file_source.FileEventType 一致：created/modified/deleted/renamed。
func (l *FileActivityLedger) Record(eventType, path string) {
	if l == nil || path == "" {
		return
	}
	switch eventType {
	case "created", "modified", "deleted", "renamed":
	default:
		return
	}

	now := l.nowTime()
	key := now.Format(activityDateLayout)

	l.mu.Lock()
	defer l.mu.Unlock()

	day := l.days[key]
	if day == nil {
		// 新的一天：先开新桶再清理过期桶（清理基于「今天」而不是被记录事件的日期）
		day = &DayActivity{Date: key}
		l.days[key] = day
		l.pruneLocked(now)
	}
	// 分布 map 延迟初始化（快照里无分布时反序列化得到 nil，直接自增会静默丢弃）
	if day.Dirs == nil {
		day.Dirs = make(map[string]int)
	}
	if day.Exts == nil {
		day.Exts = make(map[string]int)
	}

	switch eventType {
	case "created":
		day.Created++
	case "modified":
		day.Modified++
	case "deleted":
		day.Deleted++
	case "renamed":
		day.Renamed++
	}

	if dirKey := activityDirKey(path); dirKey != "" {
		incrCapped(day.Dirs, dirKey, activityMaxDirsPerDay)
	}
	if ext := strings.ToLower(filepath.Ext(path)); ext != "" {
		incrCapped(day.Exts, ext, activityMaxExtsPerDay)
	}

	l.dirty[key] = true
}

// Flush 把「自上次刷盘以来有变更」的日期快照原子写入磁盘（tmp + rename）。
// 由外部 ticker 周期调用，应用退出前调用一次做最终落盘。
func (l *FileActivityLedger) Flush() error {
	if l == nil || l.dir == "" {
		return nil
	}

	l.mu.Lock()
	if len(l.dirty) == 0 {
		l.mu.Unlock()
		return nil
	}
	pending := make(map[string]*DayActivity, len(l.dirty))
	for date := range l.dirty {
		pending[date] = l.days[date].clone()
	}
	l.dirty = make(map[string]bool)
	l.mu.Unlock()

	if err := os.MkdirAll(l.dir, 0o755); err != nil {
		l.warnf("[ActivityLedger] 创建活动快照目录失败：%v", err)
		return err
	}

	var firstErr error
	for date, day := range pending {
		if day == nil {
			continue
		}
		if err := writeActivitySnapshot(filepath.Join(l.dir, date+".json"), day); err != nil {
			l.warnf("[ActivityLedger] 写入快照 %s 失败：%v", date, err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// Day 返回指定日期的活动快照（副本；无记录时返回零值结构，Date 已填）
func (l *FileActivityLedger) Day(date string) *DayActivity {
	if l == nil {
		return &DayActivity{Date: date}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if day, ok := l.days[date]; ok {
		return day.clone()
	}
	return &DayActivity{Date: date}
}

// RecentDays 返回最近 n 天（从今天倒推）的日期键，[0] 为今天
func (l *FileActivityLedger) RecentDays(n int) []string {
	if n <= 0 {
		return nil
	}
	now := l.nowTime()
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, now.AddDate(0, 0, -i).Format(activityDateLayout))
	}
	return out
}

// HasData 是否已有任何活动记录（用于晨报区分「监控未开启/无数据」与「有数据但为 0」）
func (l *FileActivityLedger) HasData() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, day := range l.days {
		if day.Total() > 0 {
			return true
		}
	}
	return false
}

// pruneLocked 清理超出保留期的日期桶（调用方须持锁）
func (l *FileActivityLedger) pruneLocked(now time.Time) {
	cutoff := now.AddDate(0, 0, -activityRetentionDays).Format(activityDateLayout)
	for date := range l.days {
		if date < cutoff {
			delete(l.days, date)
			delete(l.dirty, date)
		}
	}
}

func (l *FileActivityLedger) nowTime() time.Time {
	if l.now == nil {
		return time.Now()
	}
	return l.now()
}

func (l *FileActivityLedger) infof(format string, args ...interface{}) {
	if l != nil && l.logger != nil {
		l.logger.Infof(format, args...)
	}
}

func (l *FileActivityLedger) warnf(format string, args ...interface{}) {
	if l != nil && l.logger != nil {
		l.logger.Warnf(format, args...)
	}
}

// writeActivitySnapshot 原子写快照：先写 .tmp 再改名，避免进程中断留下半截 JSON
func writeActivitySnapshot(path string, day *DayActivity) error {
	data, err := json.Marshal(day)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// incrCapped 对 map 计数 +1，但 key 数量受硬上限约束（超出后不再接受新 key）
func incrCapped(m map[string]int, key string, max int) {
	if key == "" || m == nil {
		return
	}
	if _, ok := m[key]; ok {
		m[key]++
		return
	}
	if len(m) < max {
		m[key] = 1
	}
}

// activityDirKey 把文件路径归一到「盘符 + 前两级目录」，作为目录聚合键。
// 例：D:\工作\项目A\src\main.go → D:\工作\项目A；/home/u/a/b.txt → /home/u
func activityDirKey(path string) string {
	dir := filepath.Dir(path)
	if dir == "" || dir == "." || dir == string(filepath.Separator) {
		return dir
	}
	vol := filepath.VolumeName(dir)
	rest := strings.TrimPrefix(dir, vol)
	rest = strings.TrimLeft(rest, `\/`)
	if rest == "" {
		if vol == "" {
			return dir
		}
		return vol + string(filepath.Separator)
	}
	segs := strings.Split(rest, string(filepath.Separator))
	if len(segs) > activityDirDepth {
		segs = segs[:activityDirDepth]
	}
	parts := append([]string{vol + string(filepath.Separator)}, segs...)
	return filepath.Join(parts...)
}

// topGroups 把计数 map 转成按计数降序的展示列表（计数相同按 key 升序，保证结果稳定）
func topGroups(counts map[string]int, limit int) []groupCount {
	if len(counts) == 0 || limit <= 0 {
		return nil
	}
	out := make([]groupCount, 0, len(counts))
	for k, v := range counts {
		out = append(out, groupCount{Key: k, Count: v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Key < out[j].Key
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// groupCount 内部分组计数（由调用方映射为展示结构）
type groupCount struct {
	Key   string
	Count int
}
