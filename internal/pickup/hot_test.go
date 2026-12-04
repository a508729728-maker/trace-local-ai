package pickup

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// mockURL 临时把端点变量指向 httptest server，用例结束自动还原
func mockURL(t *testing.T, p *string, srv *httptest.Server) {
	t.Helper()
	old := *p
	*p = srv.URL
	t.Cleanup(func() { *p = old })
}

func serveContent(t *testing.T, body string, status int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Write([]byte(body))
	}))
}

// ===== 各适配器 =====

func TestFetchZhihu(t *testing.T) {
	body := `{"data":[{"target":{"id":123,"title":"知乎问题A","answer_count":12345}},
	{"target":{"id":456,"title":"知乎问题B","answer_count":800}}]}`
	srv := serveContent(t, body, 200)
	defer srv.Close()
	mockURL(t, &urlZhihu, srv)

	items, err := fetchZhihu(nil)
	if err != nil {
		t.Fatalf("fetchZhihu error: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("len=%d want 2", len(items))
	}
	if items[0].URL != "https://www.zhihu.com/question/123" {
		t.Errorf("url=%s", items[0].URL)
	}
	if items[0].Hot != "1.2万回答" {
		t.Errorf("hot=%q want 1.2万回答", items[0].Hot)
	}
	if items[1].Hot != "800回答" {
		t.Errorf("hot=%q want 800回答", items[1].Hot)
	}
}

func TestFetchBilibili(t *testing.T) {
	body := `{"code":0,"data":{"trending":{"list":[
	{"show_name":"B站热点","keyword":"B站热点","heat_score":3226618},
	{"show_name":"","keyword":"仅关键词","heat_score":500}]}}}`
	srv := serveContent(t, body, 200)
	defer srv.Close()
	mockURL(t, &urlBili, srv)

	items, err := fetchBilibili(nil)
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("len=%d want 2", len(items))
	}
	if items[0].Title != "B站热点" || items[1].Title != "仅关键词" {
		t.Errorf("title fallback: %+v", items)
	}
	if items[0].Hot != "322.7万" {
		t.Errorf("hot=%q", items[0].Hot)
	}
	if items[0].URL != "https://search.bilibili.com/all?keyword=B%E7%AB%99%E7%83%AD%E7%82%B9" {
		t.Errorf("url=%s", items[0].URL)
	}
}

func TestFetchBaidu(t *testing.T) {
	// 含嵌套 content（置顶组）+ 普通条目 + 重复词
	body := `{"data":{"cards":[{"content":[
	{"word":"置顶组","url":"https://g","content":[{"word":"嵌套词1","url":"https://y1"},{"word":"嵌套词2","url":"https://y2"}]},
	{"word":"普通词","url":"https://z"},
	{"word":"嵌套词1","url":"https://dup"}]}]}}`
	srv := serveContent(t, body, 200)
	defer srv.Close()
	mockURL(t, &urlBaidu, srv)

	items, err := fetchBaidu(nil)
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("len=%d want 3 (nested flattened + dup removed)", len(items))
	}
	// 顺序：嵌套词先展开
	if items[0].Title != "嵌套词1" || items[2].Title != "普通词" {
		t.Errorf("order: %+v", items)
	}
}

func TestFetch36Kr(t *testing.T) {
	body := `{"data":{"hotRankList":[{"itemId":40037,"templateMaterial":{"widgetTitle":"氪文A","statRead":33941}},
	{"itemId":40038,"templateMaterial":{"widgetTitle":"氪文B","statRead":900}}]}}`
	srv := serveContent(t, body, 200)
	defer srv.Close()
	mockURL(t, &url36Kr, srv)

	items, err := fetch36Kr(nil)
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("len=%d want 2", len(items))
	}
	if items[0].URL != "https://36kr.com/p/40037" || items[0].Hot != "3.4万阅读" {
		t.Errorf("item: %+v", items[0])
	}
}

func TestFetchITHome(t *testing.T) {
	xmlBody := `<?xml version="1.0" encoding="utf-8"?>
<rss version="2.0"><channel>
<item><title><![CDATA[IT新闻A]]></title><url><![CDATA[/0/673/535.htm]]></url></item>
<item><title><![CDATA[IT新闻B]]></title><url><![CDATA[/0/674/001.htm]]></url></item>
</channel></rss>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(xmlBody))
	}))
	defer srv.Close()
	mockURL(t, &urlITHome, srv)

	items, err := fetchITHome(http.DefaultClient)
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("len=%d want 2", len(items))
	}
	if items[0].Title != "IT新闻A" || items[0].URL != "https://www.ithome.com/0/673/535.htm" {
		t.Errorf("item: %+v", items[0])
	}
}

func TestFetchThePaper(t *testing.T) {
	body := `{"data":{"hotNews":[
	{"name":"澎湃文A","contId":"34166473","praiseTimes":"1802"},
	{"name":"澎湃文B","contId":"34166474","praiseTimes":"0"}]}}`
	srv := serveContent(t, body, 200)
	defer srv.Close()
	mockURL(t, &urlThePaper, srv)

	items, err := fetchThePaper(nil)
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("len=%d want 2", len(items))
	}
	if items[0].URL != "https://www.thepaper.cn/newsDetail_34166473" || items[0].Hot != "1802赞" {
		t.Errorf("item: %+v", items[0])
	}
	if items[1].Hot != "" {
		t.Errorf("zero hot should be empty, got %q", items[1].Hot)
	}
}

func TestFetchToutiao(t *testing.T) {
	body := `{"data":[{"Title":"头条文A","Url":"https://tt/1"},{"Title":"头条文B","Url":"https://tt/2"}]}`
	srv := serveContent(t, body, 200)
	defer srv.Close()
	mockURL(t, &urlToutiao, srv)

	items, err := fetchToutiao(nil)
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if len(items) != 2 || items[0].Title != "头条文A" {
		t.Errorf("items: %+v", items)
	}
}

func TestFetchAggregate(t *testing.T) {
	body := `{"code":200,"data":[
	{"title":"微博题","url":"","mobileUrl":"https://wb/1","hot":"123万"},
	{"title":"双地址","url":"https://d/2","mobileUrl":"https://m/2","hot":"1万"}]}`
	srv := serveContent(t, body, 200)
	defer srv.Close()

	items, err := fetchAggregate(http.DefaultClient, HotCustomSource{
		ID: "weibo", Name: "微博", Base: srv.URL,
	})
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("len=%d want 2", len(items))
	}
	// url 空时回落 mobileUrl
	if items[0].URL != "https://wb/1" || items[0].Hot != "123万" {
		t.Errorf("mobile fallback: %+v", items[0])
	}
	if items[1].URL != "https://d/2" {
		t.Errorf("url priority: %+v", items[1])
	}

	// 500 报错
	bad := serveContent(t, "", http.StatusInternalServerError)
	defer bad.Close()
	if _, err := fetchAggregate(http.DefaultClient, HotCustomSource{ID: "x", Base: bad.URL}); err == nil {
		t.Error("500 should error")
	}
}

// ===== 刷新行为 =====

func TestHotRefreshSuccessAndCache(t *testing.T) {
	dir := t.TempDir()
	srv := serveContent(t, `{"data":[{"target":{"id":1,"title":"缓存题","answer_count":1}}]}`, 200)
	defer srv.Close()
	mockURL(t, &urlZhihu, srv)

	svc, err := NewHotService(dir, dir, nil)
	if err != nil {
		t.Fatalf("NewHotService: %v", err)
	}
	cfg := HotConfig{Enabled: []string{"zhihu"}, Limit: map[string]int{}, PanelVisible: true}
	if err := svc.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	boards := svc.Refresh()
	if len(boards) != 1 || !boards[0].OK || len(boards[0].Items) != 1 {
		t.Fatalf("boards: %+v", boards)
	}
	if boards[0].Items[0].Rank != 1 {
		t.Error("rank should start at 1")
	}

	// 新服务从缓存恢复
	svc2, err := NewHotService(dir, dir, nil)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	got := svc2.Boards()
	if len(got) != 1 || got[0].Items[0].Title != "缓存题" {
		t.Errorf("cache not restored: %+v", got)
	}
}

func TestHotRefreshFailureKeepsOld(t *testing.T) {
	dir := t.TempDir()
	ok := serveContent(t, `{"data":[{"target":{"id":1,"title":"旧题","answer_count":1}}]}`, 200)
	mockURL(t, &urlZhihu, ok)
	svc, _ := NewHotService(dir, dir, nil)
	svc.SaveConfig(HotConfig{Enabled: []string{"zhihu"}, PanelVisible: true})
	svc.Refresh()
	ok.Close()

	// 端点失效后刷新：保留旧 items，标记错误，不丢内容
	boards := svc.Refresh()
	if len(boards) != 1 {
		t.Fatalf("boards len=%d", len(boards))
	}
	if boards[0].OK || boards[0].Error == "" {
		t.Errorf("failed board should be marked: %+v", boards[0])
	}
	if len(boards[0].Items) != 1 || boards[0].Items[0].Title != "旧题" {
		t.Errorf("old items should be kept: %+v", boards[0].Items)
	}
}

// ===== 配置默认值与排名截断 =====

func TestHotDefaultConfig(t *testing.T) {
	svc, err := NewHotService(t.TempDir(), t.TempDir(), nil)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	cfg := svc.GetConfig()
	if len(cfg.Enabled) != 5 || !cfg.PanelVisible {
		t.Errorf("default config: %+v", cfg)
	}
	if cfg.Limit["anything"] != 0 {
		t.Error("limit map should be empty")
	}
}

func TestRankAndLimit(t *testing.T) {
	items := []HotItem{{Title: "a"}, {Title: "b"}, {Title: "c"}}
	got := rankAndLimit(items, 2)
	if len(got) != 2 || got[0].Rank != 1 || got[1].Rank != 2 {
		t.Errorf("rank/limit: %+v", got)
	}
	// n<=0 不截断
	all := rankAndLimit([]HotItem{{}, {}}, 0)
	if len(all) != 2 || all[1].Rank != 2 {
		t.Errorf("no-truncate: %+v", all)
	}
}
