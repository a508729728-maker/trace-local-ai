package pickup

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ==================== 网址导航设置 + 网址有效性校验（v0.3.2） ====================
// 设置文件 plugin_config/nav.json：搜索引擎列表 + 校验开关/周期/自动清理 + 上次校验时间。
// 校验能力：
//   导入校验 —— 格式校验（纯本地，必做）+ 可选网络探测剔除无效网址（并发，带进度）
//   定期校验 —— 默认 7 天一次（可配置 1~365 天），到点后台自动执行
// 设计取舍：默认"只标记不删除"，清理入口交还用户（设置里可显式开启"自动清理"），
// 避免反爬误判（403/429/超时）导致有效网址被系统单方面删除。

const (
	navDefaultCheckDays = 7
	navMinCheckDays     = 1
	navMaxCheckDays     = 365

	navCheckWorkers   = 8
	navCheckTimeout   = 8 * time.Second
	navCheckReadLimit = 64 << 10
	navCheckErrMaxLen = 120

	// navCheckProgressEvery 进度事件节流：每 N 条推送一次，避免大批量刷屏
	navCheckProgressEvery = 5
	navScheduleBootDelay  = 3 * time.Minute
	navScheduleTick       = time.Hour

	// NavCheckEventProgress 校验进度事件（{done,total,running}）
	NavCheckEventProgress = "nav:check-progress"
	// NavCheckEventDone 校验完成事件（{checked,invalid,removed,error?}）
	NavCheckEventDone = "nav:check-done"
)

// NavEngine 搜索引擎（设置中可增改；URL 为关键词前缀）
type NavEngine struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// NavSettings 导航插件设置（plugin_config/nav.json）
type NavSettings struct {
	Engines           []NavEngine `json:"engines"`
	CheckEnabled      bool        `json:"check_enabled"`       // 定期校验开关
	CheckIntervalDays int         `json:"check_interval_days"` // 校验周期（天），默认 7
	AutoRemoveInvalid bool        `json:"auto_remove_invalid"` // 校验后自动清理无效网址
	LastCheckAt       string      `json:"last_check_at"`       // 上次校验完成时间（RFC3339）
	// SyncEnabled 搜索同步开关（推送到主程序全局搜索，默认开启）。
	// 指针类型区分"未设置"与"显式关闭"：nil=默认开启，保证旧设置文件升级后行为不变。
	SyncEnabled *bool `json:"sync_enabled,omitempty"`
}

// navDefaultEngines 默认搜索引擎（与旧版前端内置列表一致，保证升级后行为不变）
var navDefaultEngines = []NavEngine{
	{Name: "百度", URL: "https://www.baidu.com/s?wd="},
	{Name: "必应", URL: "https://www.bing.com/search?q="},
	{Name: "谷歌", URL: "https://www.google.com/search?q="},
	{Name: "DuckDuckGo", URL: "https://duckduckgo.com/?q="},
}

func defaultNavSettings() NavSettings {
	return NavSettings{
		Engines:           append([]NavEngine{}, navDefaultEngines...),
		CheckEnabled:      true,
		CheckIntervalDays: navDefaultCheckDays,
	}
}

func (r *Runtime) navSettingsPath() string { return filepath.Join(r.ConfigDir(), "nav.json") }

// LoadNavSettings 读取设置（缺失/损坏回落默认值；周期夹紧到合法区间）
func (r *Runtime) LoadNavSettings() NavSettings {
	st := defaultNavSettings()
	if data, err := os.ReadFile(r.navSettingsPath()); err == nil {
		if err := json.Unmarshal(data, &st); err != nil {
			return defaultNavSettings()
		}
	}
	st.Engines = normalizeNavEngines(st.Engines)
	st.CheckIntervalDays = clampCheckDays(st.CheckIntervalDays)
	return st
}

// SaveNavSettings 保存设置（引擎去空白、周期夹紧）
func (r *Runtime) SaveNavSettings(st NavSettings) error {
	st.Engines = normalizeNavEngines(st.Engines)
	st.CheckIntervalDays = clampCheckDays(st.CheckIntervalDays)
	if err := os.MkdirAll(r.ConfigDir(), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(&st, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(r.navSettingsPath(), data, 0644)
}

func clampCheckDays(n int) int {
	if n < navMinCheckDays {
		return navDefaultCheckDays
	}
	if n > navMaxCheckDays {
		return navMaxCheckDays
	}
	return n
}

// normalizeNavEngines 清理引擎列表（去空白、丢弃空项、URL 补协议；清空则回落默认）
func normalizeNavEngines(in []NavEngine) []NavEngine {
	out := make([]NavEngine, 0, len(in))
	for _, e := range in {
		name := strings.TrimSpace(e.Name)
		u := strings.TrimSpace(e.URL)
		if name == "" || u == "" {
			continue
		}
		if !strings.Contains(u, "://") {
			u = "https://" + u
		}
		out = append(out, NavEngine{Name: name, URL: u})
	}
	if len(out) == 0 {
		return append([]NavEngine{}, navDefaultEngines...)
	}
	return out
}

// ==================== 单网址探测 ====================

// navCheckClient 校验专用 HTTP 客户端（独立超时，不复用热榜客户端的 6s 设置）
var navCheckClient = &http.Client{
	Timeout: navCheckTimeout,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return http.ErrUseLastResponse
		}
		return nil
	},
}

// probeNavURL 探测单个网址；判定无效时返回原因（可直接展示给用户）
func probeNavURL(rawURL string) (invalid bool, reason string) {
	u, err := normalizeBookmarkURL(rawURL)
	if err != nil {
		return true, "网址格式不正确"
	}
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return true, "请求构造失败"
	}
	req.Header.Set("User-Agent", hotDesktopUA)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	resp, err := navCheckClient.Do(req)
	if err != nil {
		return true, trimNavCheckErr(err)
	}
	defer resp.Body.Close()
	// 只读少量内容即可判定可达性，随后主动断开（避免整页下载拖慢批量校验）
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, navCheckReadLimit))
	if resp.StatusCode < 400 {
		return false, ""
	}
	// 401/403/405/429/451：反爬拦截、需鉴权、方法限制、法律屏蔽，
	// 均不代表网址本身失效，归为"无法判定"，避免误删有效站点
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusMethodNotAllowed,
		http.StatusTooManyRequests, http.StatusUnavailableForLegalReasons:
		return false, ""
	}
	return true, "HTTP " + strconv.Itoa(resp.StatusCode)
}

func trimNavCheckErr(err error) string {
	msg := strings.TrimSpace(err.Error())
	if len(msg) > navCheckErrMaxLen {
		msg = msg[:navCheckErrMaxLen] + "…"
	}
	return msg
}

// probeMany 并发探测一组 URL，返回与输入同序的无效原因（空串=有效或无法判定）。
// ok=false 表示被取消，调用方应丢弃结果。
func probeMany(urls []string, onProgress func(done, total int), stop <-chan struct{}) (reasons []string, ok bool) {
	total := len(urls)
	reasons = make([]string, total)
	if total == 0 {
		return reasons, true
	}
	jobs := make(chan int)
	var wg sync.WaitGroup
	var done int64
	var cancelled int32

	for i := 0; i < navCheckWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if atomic.LoadInt32(&cancelled) == 1 {
					return
				}
				if bad, reason := probeNavURL(urls[idx]); bad {
					reasons[idx] = reason
				}
				n := int(atomic.AddInt64(&done, 1))
				if onProgress != nil && (n%navCheckProgressEvery == 0 || n == total) {
					onProgress(n, total)
				}
			}
		}()
	}

	send := func() bool {
		for i := range urls {
			select {
			case <-stop:
				atomic.StoreInt32(&cancelled, 1)
				return false
			case jobs <- i:
			}
		}
		return true
	}
	completed := send()
	close(jobs)
	wg.Wait()
	return reasons, completed && atomic.LoadInt32(&cancelled) == 0
}

// ==================== 批量校验执行器 ====================

// navChecker 全量校验执行器（单实例，防重复启动；带进度推送、可取消、可定期调度）
type navChecker struct {
	rt    *Runtime
	store *NavStore

	// onRemoved 定期校验自动清理无效网址后的联动回调（搜索同步全量对账）
	onRemoved func(n int)

	mu       sync.Mutex
	running  bool
	total    int
	done     int
	stop     chan struct{}
	schedOff chan struct{}
}

func newNavChecker(rt *Runtime, store *NavStore) *navChecker {
	return &navChecker{rt: rt, store: store, schedOff: make(chan struct{})}
}

// Status 校验状态快照（设置弹窗展示：进度 / 上次校验时间 / 无效数量）
func (c *navChecker) Status() map[string]interface{} {
	c.mu.Lock()
	running, done, total := c.running, c.done, c.total
	c.mu.Unlock()
	invalid, _ := c.store.CountInvalidSites()
	st := c.rt.LoadNavSettings()
	return map[string]interface{}{
		"running":       running,
		"done":          done,
		"total":         total,
		"invalid_count": invalid,
		"last_check_at": st.LastCheckAt,
		"check_enabled": st.CheckEnabled,
		"interval_days": st.CheckIntervalDays,
		"auto_remove":   st.AutoRemoveInvalid,
	}
}

// Start 启动一次全量校验；已在运行返回 false（前端据此提示"校验进行中"）
func (c *navChecker) Start() bool {
	c.mu.Lock()
	if c.running {
		c.mu.Unlock()
		return false
	}
	c.running = true
	c.total = 0
	c.done = 0
	stop := make(chan struct{})
	c.stop = stop
	c.mu.Unlock()

	go c.runAll(stop)
	return true
}

// Cancel 取消进行中的校验（仅停止后续探测，已落库的结果保留）
func (c *navChecker) Cancel() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.running && c.stop != nil {
		close(c.stop)
		c.stop = nil
	}
}

func (c *navChecker) runAll(stop chan struct{}) {
	sites, err := c.store.ListSites(0)
	if err != nil {
		c.finish(0, 0, 0, err)
		return
	}
	c.mu.Lock()
	c.total = len(sites)
	c.mu.Unlock()
	c.rt.Emit(NavCheckEventProgress, map[string]interface{}{"done": 0, "total": len(sites), "running": true})

	urls := make([]string, len(sites))
	for i, s := range sites {
		urls[i] = s.URL
	}
	reasons, completed := probeMany(urls, func(done, total int) {
		c.mu.Lock()
		c.done = done
		c.mu.Unlock()
		c.rt.Emit(NavCheckEventProgress, map[string]interface{}{"done": done, "total": total, "running": true})
	}, stop)

	if !completed {
		c.finish(0, 0, 0, nil) // 用户取消：不落库、不更新校验时间
		return
	}

	invalid := 0
	c.store.BeginBulk()
	for i, s := range sites {
		status := NavSiteOK
		if reasons[i] != "" {
			status = NavSiteInvalid
			invalid++
		}
		_ = c.store.SetSiteCheck(s.ID, status, reasons[i])
	}
	c.store.EndBulk()

	removed := 0
	if c.rt.LoadNavSettings().AutoRemoveInvalid {
		removed, _ = c.store.DeleteInvalidSites()
	}
	if removed > 0 && c.onRemoved != nil {
		c.onRemoved(removed)
	}
	// 记录校验完成时间：作为定期校验的到期基准（取消时不更新）
	st := c.rt.LoadNavSettings()
	st.LastCheckAt = time.Now().Format(time.RFC3339)
	_ = c.rt.SaveNavSettings(st)

	c.finish(len(sites), invalid, removed, nil)
}

func (c *navChecker) finish(checked, invalid, removed int, err error) {
	c.mu.Lock()
	c.running = false
	c.stop = nil
	c.mu.Unlock()
	payload := map[string]interface{}{"checked": checked, "invalid": invalid, "removed": removed}
	if err != nil {
		payload["error"] = err.Error()
	}
	c.rt.Emit(NavCheckEventDone, payload)
}

// StartSchedule 启动定期校验巡检：启动后延迟一次，此后每小时判断是否到期
func (c *navChecker) StartSchedule() {
	go func() {
		timer := time.NewTimer(navScheduleBootDelay)
		defer timer.Stop()
		for {
			select {
			case <-c.schedOff:
				return
			case <-timer.C:
			}
			if c.dueForCheck() {
				c.Start()
			}
			timer.Reset(navScheduleTick)
		}
	}()
}

// StopSchedule 停止定期校验巡检（插件退出时调用）
func (c *navChecker) StopSchedule() {
	select {
	case <-c.schedOff:
	default:
		close(c.schedOff)
	}
}

// dueForCheck 是否已到下次校验时间（未校验过=立即到期）
func (c *navChecker) dueForCheck() bool {
	st := c.rt.LoadNavSettings()
	if !st.CheckEnabled {
		return false
	}
	if st.LastCheckAt == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339, st.LastCheckAt)
	if err != nil {
		return true
	}
	return time.Since(t) >= time.Duration(st.CheckIntervalDays)*24*time.Hour
}

// ==================== 导入前校验 ====================

// FilterInvalidOnImport 导入前剔除无效网址，返回过滤后的文件夹与剔除条数。
// validate=false 仅做本地格式校验（秒级）；true 额外做网络探测（并发，较慢但更准）。
// onProgress 仅在网络校验阶段回调（done/total）。
func FilterInvalidOnImport(folders []NetscapeFolder, validate bool, onProgress func(done, total int)) ([]NetscapeFolder, int) {
	type ref struct{ folder, item int }

	cleaned := make([]NetscapeFolder, 0, len(folders))
	refs := make([]ref, 0)
	skipped := 0

	// 1) 格式校验 + URL 归一化（纯本地，必做）
	for _, f := range folders {
		nf := NetscapeFolder{Name: f.Name, Items: make([]NetscapeItem, 0, len(f.Items))}
		for _, it := range f.Items {
			u, err := normalizeBookmarkURL(it.URL)
			if err != nil {
				skipped++
				continue
			}
			it.URL = u
			if strings.TrimSpace(it.Title) == "" {
				it.Title = u
			}
			nf.Items = append(nf.Items, it)
			refs = append(refs, ref{folder: len(cleaned), item: len(nf.Items) - 1})
		}
		cleaned = append(cleaned, nf)
	}
	if !validate || len(refs) == 0 {
		return cleaned, skipped
	}

	// 2) 网络校验（并发探测）
	urls := make([]string, len(refs))
	for i, r := range refs {
		urls[i] = cleaned[r.folder].Items[r.item].URL
	}
	reasons, completed := probeMany(urls, onProgress, nil)
	if !completed {
		return cleaned, skipped
	}

	out := make([]NetscapeFolder, len(cleaned))
	for i, f := range cleaned {
		out[i] = NetscapeFolder{Name: f.Name, Items: make([]NetscapeItem, 0, len(f.Items))}
	}
	keep := make([]bool, len(refs))
	for i := range refs {
		keep[i] = reasons[i] == ""
		if !keep[i] {
			skipped++
		}
	}
	for i, r := range refs {
		if keep[i] {
			out[r.folder].Items = append(out[r.folder].Items, cleaned[r.folder].Items[r.item])
		}
	}
	return out, skipped
}
