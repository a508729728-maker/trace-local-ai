package pickup

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ==================== 热点榜单服务（v0.2.0） ====================
// Go 直连各平台官方端点（无 key），normalize 为统一结构；JSON 文件配置与缓存，不进 SQLite。

// HotItem 热点条目
type HotItem struct {
	Rank  int    `json:"rank"`
	Title string `json:"title"`
	URL   string `json:"url"`
	Hot   string `json:"hot"` // 展示用热度文本（可空）
}

// HotBoard 单个平台榜单
type HotBoard struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Icon      string    `json:"icon"`
	Items     []HotItem `json:"items"`
	UpdatedAt string    `json:"updated_at"`
	OK        bool      `json:"ok"`
	Error     string    `json:"error,omitempty"`
}

// HotCustomSource 聚合源（DailyHotApi 兼容：GET {base}/{id} → {code:200,data:[{title,url/mobileUrl,hot}]}）
type HotCustomSource struct {
	ID   string `json:"id"` // DailyHotApi 调用名，如 weibo / juejin
	Name string `json:"name"`
	Icon string `json:"icon"`
	Base string `json:"base"` // 实例基址
}

// HotConfig 热点面板配置（plugin_config/hot.json）
type HotConfig struct {
	Enabled       []string          `json:"enabled"`        // 排序后的源 id
	Limit         map[string]int    `json:"limit"`          // 每源条数（缺省 10）
	PanelVisible  bool              `json:"panel_visible"`  // 右栏是否展开
	CustomSources []HotCustomSource `json:"custom_sources"` // 用户自加聚合源
}

const (
	hotConfigName = "hot.json"
	hotCacheName  = "hot_cache.json"
	hotDefaultN   = 10
	hotFetchTO    = 6 * time.Second
	hotRefreshGap = 20 * time.Minute
)

// HotService 热点服务
type HotService struct {
	configDir string
	cacheDir  string
	logger    *utils.Logger

	mu     sync.RWMutex
	config HotConfig
	boards map[string]HotBoard
	client *http.Client

	autoStop chan struct{}
}

// NewHotService 创建服务：加载配置与缓存（不发网络请求）
func NewHotService(configDir, cacheDir string, logger *utils.Logger) (*HotService, error) {
	s := &HotService{
		configDir: configDir,
		cacheDir:  cacheDir,
		logger:    logger,
		boards:    make(map[string]HotBoard),
		client:    &http.Client{Timeout: hotFetchTO},
	}
	if err := s.loadConfig(); err != nil {
		return nil, err
	}
	s.loadCache() // 缓存缺失不致命
	return s, nil
}

// ==================== 默认值 / 配置 ====================

var hotDefaultEnabled = []string{"zhihu", "bilibili", "baidu", "36kr", "ithome"}

func defaultHotConfig() HotConfig {
	return HotConfig{
		Enabled:      append([]string{}, hotDefaultEnabled...),
		Limit:        map[string]int{},
		PanelVisible: true,
	}
}

func (s *HotService) configPath() string { return filepath.Join(s.configDir, hotConfigName) }
func (s *HotService) cachePath() string  { return filepath.Join(s.cacheDir, hotCacheName) }

func (s *HotService) loadConfig() error {
	cfg := defaultHotConfig()
	data, err := os.ReadFile(s.configPath())
	if err == nil {
		if err := json.Unmarshal(data, &cfg); err != nil {
			return fmt.Errorf("解析热点配置失败: %w", err)
		}
	}
	if cfg.Enabled == nil {
		cfg.Enabled = hotDefaultEnabled
	}
	if cfg.Limit == nil {
		cfg.Limit = map[string]int{}
	}
	s.config = cfg
	return nil
}

// GetConfig 返回配置副本（前端设置弹窗用）
func (s *HotService) GetConfig() HotConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cp := s.config
	cp.Enabled = append([]string{}, s.config.Enabled...)
	cp.CustomSources = append([]HotCustomSource{}, s.config.CustomSources...)
	return cp
}

// SaveConfig 保存配置（启用列表/条数/面板开关/聚合源）
func (s *HotService) SaveConfig(cfg HotConfig) error {
	if cfg.Limit == nil {
		cfg.Limit = map[string]int{}
	}
	s.mu.Lock()
	s.config = cfg
	s.mu.Unlock()
	if err := os.MkdirAll(s.configDir, 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.configPath(), data, 0644)
}

func (s *HotService) limitFor(id string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if n := s.config.Limit[id]; n > 0 {
		return n
	}
	return hotDefaultN
}

// ==================== 缓存 ====================

func (s *HotService) loadCache() {
	data, err := os.ReadFile(s.cachePath())
	if err != nil {
		return
	}
	var cached map[string]HotBoard
	if err := json.Unmarshal(data, &cached); err != nil {
		return
	}
	s.mu.Lock()
	for id, b := range cached {
		b.OK = true // 缓存本身可读，后续刷新失败时据此展示旧内容
		s.boards[id] = b
	}
	s.mu.Unlock()
	if s.logger != nil {
		s.logger.Info("[Hot] Loaded cached boards")
	}
}

func (s *HotService) writeCacheLocked() {
	data, err := json.MarshalIndent(s.boards, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(s.cacheDir, 0755)
	if err := os.WriteFile(s.cachePath(), data, 0644); err != nil && s.logger != nil {
		s.logger.Warnf("[Hot] write cache failed: %v", err)
	}
}

// ==================== 源注册表 ====================

type hotSourceDef struct {
	id, name, icon string
	fetch          func(c *http.Client) ([]HotItem, error)
}

const hotDesktopUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36"
const hotiPhoneUA = "Mozilla/5.0 (iPhone; CPU iPhone OS 16_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/16.0 Mobile/15E148 Safari/604.1"

// builtinHotSources 内置官方端点源（2026-09-29 实测可用）
// 端点用包级变量，便于单测替换为 httptest mock
var (
	urlZhihu    = "https://api.zhihu.com/topstory/hot-list?limit=30"
	urlBili     = "https://api.bilibili.com/x/web-interface/search/square?limit=20"
	urlBaidu    = "https://top.baidu.com/api/board?platform=wise&tab=realtime"
	url36Kr     = "https://gateway.36kr.com/api/mis/nav/home/nav/rank/hot"
	urlITHome   = "https://api.ithome.com/xml/newslist/news.xml"
	urlThePaper = "https://cache.thepaper.cn/contentapi/wwwIndex/rightSidebar"
	urlToutiao  = "https://www.toutiao.com/hot-event/hot-board/?origin=toutiao_pc"
)

var builtinHotSources = []hotSourceDef{
	{"zhihu", "知乎热榜", "🟦", fetchZhihu},
	{"bilibili", "B站热搜", "📺", fetchBilibili},
	{"baidu", "百度热搜", "🔍", fetchBaidu},
	{"36kr", "36氪热榜", "📰", fetch36Kr},
	{"ithome", "IT之家", "💻", fetchITHome},
	{"thepaper", "澎湃新闻", "🌊", fetchThePaper},
	{"toutiao", "今日头条", "📱", fetchToutiao},
}

func builtinSource(id string) *hotSourceDef {
	for i := range builtinHotSources {
		if builtinHotSources[i].id == id {
			return &builtinHotSources[i]
		}
	}
	return nil
}

// ==================== HTTP 基础 ====================

func hotRequest(ctx context.Context, method, url, ua string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	// JSON 请求体必须显式带 Content-Type：36氪网关等对缺失该头的 POST 直接返回
	// HTTP 500 / 空响应，前端表现为"unexpected end of JSON input"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return http.DefaultClient.Do(req)
}

func hotDoJSON(method, url, ua string, body io.Reader, v interface{}) error {
	ctx, cancel := context.WithTimeout(context.Background(), hotFetchTO)
	defer cancel()
	resp, err := hotRequest(ctx, method, url, ua, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	// 上游偶发返回 200 + 空体：直接报可读原因，避免暴露 json 的
	// "unexpected end of JSON input" 这类无上下文报错
	if len(strings.TrimSpace(string(raw))) == 0 {
		return fmt.Errorf("响应内容为空（对方可能拒绝该请求）")
	}
	return json.Unmarshal(raw, v)
}

// rankAndLimit 排名并截断
func rankAndLimit(items []HotItem, n int) []HotItem {
	if n > 0 && len(items) > n {
		items = items[:n]
	}
	for i := range items {
		items[i].Rank = i + 1
	}
	return items
}

func formatHot(n int64, suffix string) string {
	if n <= 0 {
		return ""
	}
	if n >= 10000 {
		return strconv.FormatFloat(float64(n)/10000, 'f', 1, 64) + "万" + suffix
	}
	return strconv.FormatInt(n, 10) + suffix
}

// ==================== 各源适配器 ====================

// 知乎：data[].target{id,title,answer_count}；链接 api 域替换为网页域
func fetchZhihu(_ *http.Client) ([]HotItem, error) {
	var resp struct {
		Data []struct {
			Target struct {
				ID          int64  `json:"id"`
				Title       string `json:"title"`
				AnswerCount int64  `json:"answer_count"`
			} `json:"target"`
		} `json:"data"`
	}
	if err := hotDoJSON("GET", urlZhihu, hotDesktopUA, nil, &resp); err != nil {
		return nil, err
	}
	out := make([]HotItem, 0, len(resp.Data))
	for _, d := range resp.Data {
		if d.Target.Title == "" || d.Target.ID == 0 {
			continue
		}
		out = append(out, HotItem{
			Title: d.Target.Title,
			URL:   "https://www.zhihu.com/question/" + strconv.FormatInt(d.Target.ID, 10),
			Hot:   formatHot(d.Target.AnswerCount, "回答"),
		})
	}
	return out, nil
}

// B站：data.trending.list[]{show_name,keyword,heat_score}；uri 多为空，拼搜索页
func fetchBilibili(_ *http.Client) ([]HotItem, error) {
	var resp struct {
		Data struct {
			Trending struct {
				List []struct {
					ShowName  string `json:"show_name"`
					Keyword   string `json:"keyword"`
					HeatScore int64  `json:"heat_score"`
				} `json:"list"`
			} `json:"trending"`
		} `json:"data"`
	}
	if err := hotDoJSON("GET", urlBili, hotDesktopUA, nil, &resp); err != nil {
		return nil, err
	}
	out := make([]HotItem, 0, len(resp.Data.Trending.List))
	for _, d := range resp.Data.Trending.List {
		name := d.ShowName
		if name == "" {
			name = d.Keyword
		}
		if name == "" {
			continue
		}
		out = append(out, HotItem{
			Title: name,
			URL:   "https://search.bilibili.com/all?keyword=" + url.QueryEscape(d.Keyword),
			Hot:   formatHot(d.HeatScore, ""),
		})
	}
	return out, nil
}

// 百度：data.cards[].content[]（部分条目再嵌一层 content）
type baiduEntry struct {
	Word    string       `json:"word"`
	URL     string       `json:"url"`
	Content []baiduEntry `json:"content"`
}

func fetchBaidu(_ *http.Client) ([]HotItem, error) {
	var resp struct {
		Data struct {
			Cards []struct {
				Content []baiduEntry `json:"content"`
			} `json:"cards"`
		} `json:"data"`
	}
	if err := hotDoJSON("GET", urlBaidu, hotiPhoneUA, nil, &resp); err != nil {
		return nil, err
	}
	var out []HotItem
	seen := map[string]bool{}
	add := func(e baiduEntry) {
		if e.Word == "" || seen[e.Word] {
			return
		}
		seen[e.Word] = true
		out = append(out, HotItem{Title: e.Word, URL: e.URL})
	}
	for _, card := range resp.Data.Cards {
		for _, e := range card.Content {
			if len(e.Content) > 0 {
				for _, sub := range e.Content {
					add(sub)
				}
			} else {
				add(e)
			}
		}
	}
	return out, nil
}

// 36氪：data.hotRankList[]{itemId,templateMaterial{widgetTitle,statRead}}
func fetch36Kr(_ *http.Client) ([]HotItem, error) {
	var resp struct {
		Data struct {
			HotRankList []struct {
				ItemID           int64 `json:"itemId"`
				TemplateMaterial struct {
					WidgetTitle string `json:"widgetTitle"`
					StatRead    int64  `json:"statRead"`
				} `json:"templateMaterial"`
			} `json:"hotRankList"`
		} `json:"data"`
	}
	body := strings.NewReader(`{"partner_id":"web","param":{"siteId":1,"platformId":2}}`)
	if err := hotDoJSON("POST", url36Kr, hotDesktopUA, body, &resp); err != nil {
		return nil, err
	}
	out := make([]HotItem, 0, len(resp.Data.HotRankList))
	for _, d := range resp.Data.HotRankList {
		if d.TemplateMaterial.WidgetTitle == "" {
			continue
		}
		out = append(out, HotItem{
			Title: d.TemplateMaterial.WidgetTitle,
			URL:   "https://36kr.com/p/" + strconv.FormatInt(d.ItemID, 10),
			Hot:   formatHot(d.TemplateMaterial.StatRead, "阅读"),
		})
	}
	return out, nil
}

// IT之家：RSS XML，url 为相对路径
func fetchITHome(c *http.Client) ([]HotItem, error) {
	ctx, cancel := context.WithTimeout(context.Background(), hotFetchTO)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", urlITHome, nil)
	req.Header.Set("User-Agent", hotDesktopUA)
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var doc struct {
		Channel struct {
			Items []struct {
				Title string `xml:"title"`
				URL   string `xml:"url"`
			} `xml:"item"`
		} `xml:"channel"`
	}
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	out := make([]HotItem, 0, len(doc.Channel.Items))
	for _, d := range doc.Channel.Items {
		if d.Title == "" {
			continue
		}
		out = append(out, HotItem{
			Title: d.Title,
			URL:   "https://www.ithome.com" + d.URL,
		})
	}
	return out, nil
}

// 澎湃：data.hotNews[]{name,contId,praiseTimes}
func fetchThePaper(_ *http.Client) ([]HotItem, error) {
	var resp struct {
		Data struct {
			HotNews []struct {
				Name        string `json:"name"`
				ContID      string `json:"contId"`
				PraiseTimes string `json:"praiseTimes"`
			} `json:"hotNews"`
		} `json:"data"`
	}
	if err := hotDoJSON("GET", urlThePaper, hotDesktopUA, nil, &resp); err != nil {
		return nil, err
	}
	out := make([]HotItem, 0, len(resp.Data.HotNews))
	for _, d := range resp.Data.HotNews {
		if d.Name == "" || d.ContID == "" {
			continue
		}
		hot := ""
		if n, err := strconv.ParseInt(d.PraiseTimes, 10, 64); err == nil {
			hot = formatHot(n, "赞")
		}
		out = append(out, HotItem{
			Title: d.Name,
			URL:   "https://www.thepaper.cn/newsDetail_" + d.ContID,
			Hot:   hot,
		})
	}
	return out, nil
}

// 今日头条：data[]{Title,Url}
func fetchToutiao(_ *http.Client) ([]HotItem, error) {
	var resp struct {
		Data []struct {
			Title string `json:"Title"`
			URL   string `json:"Url"`
		} `json:"data"`
	}
	if err := hotDoJSON("GET", urlToutiao, hotDesktopUA, nil, &resp); err != nil {
		return nil, err
	}
	out := make([]HotItem, 0, len(resp.Data))
	for _, d := range resp.Data {
		if d.Title == "" {
			continue
		}
		out = append(out, HotItem{Title: d.Title, URL: d.URL})
	}
	return out, nil
}

// fetchAggregate 聚合源：GET {base}/{id} → DailyHotApi 规范
func fetchAggregate(c *http.Client, src HotCustomSource) ([]HotItem, error) {
	ctx, cancel := context.WithTimeout(context.Background(), hotFetchTO)
	defer cancel()
	endpoint := strings.TrimRight(src.Base, "/") + "/" + strings.TrimLeft(src.ID, "/")
	req, _ := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	req.Header.Set("User-Agent", hotDesktopUA)
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var out struct {
		Code int `json:"code"`
		Data []struct {
			Title     string `json:"title"`
			URL       string `json:"url"`
			MobileURL string `json:"mobileUrl"`
			Hot       string `json:"hot"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	items := make([]HotItem, 0, len(out.Data))
	for _, d := range out.Data {
		u := d.URL
		if u == "" {
			u = d.MobileURL
		}
		if d.Title == "" || u == "" {
			continue
		}
		items = append(items, HotItem{Title: d.Title, URL: u, Hot: d.Hot})
	}
	return items, nil
}

// ==================== 刷新 / 查询 ====================

// Refresh 并发拉取全部启用源（失败隔离），写缓存
func (s *HotService) Refresh() []HotBoard {
	s.mu.RLock()
	enabled := append([]string{}, s.config.Enabled...)
	customs := append([]HotCustomSource{}, s.config.CustomSources...)
	s.mu.RUnlock()

	var wg sync.WaitGroup
	for _, id := range enabled {
		var def *hotSourceDef
		var custom *HotCustomSource
		if def = builtinSource(id); def == nil {
			for i := range customs {
				if customs[i].ID == id {
					custom = &customs[i]
					break
				}
			}
			if custom == nil {
				continue
			}
		}
		n := s.limitFor(id)
		wg.Add(1)
		go func(def *hotSourceDef, custom *HotCustomSource, id string, n int) {
			defer wg.Done()
			var items []HotItem
			var err error
			if def != nil {
				items, err = def.fetch(s.client)
			} else {
				items, err = fetchAggregate(s.client, *custom)
			}
			now := time.Now().Format(time.RFC3339)
			b := HotBoard{UpdatedAt: now}
			if def != nil {
				b.ID, b.Name, b.Icon = def.id, def.name, def.icon
			} else {
				b.ID, b.Name, b.Icon = custom.ID, custom.Name, custom.Icon
			}
			if err != nil {
				b.Error = err.Error()
				// 失败时保留旧内容（缓存或上次成功结果），仅标记不可用
				s.mu.RLock()
				old, had := s.boards[id]
				s.mu.RUnlock()
				if had {
					b.Items = old.Items
				}
			} else {
				b.OK = true
				b.Items = rankAndLimit(items, n)
			}
			s.mu.Lock()
			s.boards[id] = b
			s.mu.Unlock()
		}(def, custom, id, n)
	}
	wg.Wait()

	s.mu.Lock()
	s.writeCacheLocked()
	s.mu.Unlock()
	return s.Boards()
}

// Boards 按配置 Enabled 顺序返回当前榜单
func (s *HotService) Boards() []HotBoard {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]HotBoard, 0, len(s.config.Enabled))
	for _, id := range s.config.Enabled {
		if b, ok := s.boards[id]; ok {
			out = append(out, b)
		}
	}
	return out
}

// ==================== 自动刷新 ====================

// StartAutoRefresh 启动定时刷新（仅面板可见时实际请求）
func (s *HotService) StartAutoRefresh() {
	s.mu.Lock()
	if s.autoStop != nil {
		s.mu.Unlock()
		return
	}
	stop := make(chan struct{})
	s.autoStop = stop
	s.mu.Unlock()

	go func() {
		ticker := time.NewTicker(hotRefreshGap)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				s.mu.RLock()
				visible := s.config.PanelVisible
				s.mu.RUnlock()
				if !visible {
					continue
				}
				s.Refresh()
			}
		}
	}()
}

// StopAutoRefresh 停止定时刷新
func (s *HotService) StopAutoRefresh() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.autoStop != nil {
		close(s.autoStop)
		s.autoStop = nil
	}
}
