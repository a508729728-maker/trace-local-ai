package pickup

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

// ===== 36氪 Content-Type 回归（v0.3.2） =====

// TestFetch36KrSendsContentType 36氪网关对缺失 Content-Type 的 POST 返回 500/空响应，
// 该用例锁定"JSON 请求体必须带 Content-Type"这一修复点。
func TestFetch36KrSendsContentType(t *testing.T) {
	var gotCT string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCT = r.Header.Get("Content-Type")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Write([]byte(`{"data":{"hotRankList":[{"itemId":1,"templateMaterial":{"widgetTitle":"氪文","statRead":100}}]}}`))
	}))
	defer srv.Close()
	mockURL(t, &url36Kr, srv)

	items, err := fetch36Kr(nil)
	if err != nil {
		t.Fatalf("fetch36Kr error: %v", err)
	}
	if gotCT != "application/json" {
		t.Errorf("Content-Type=%q want application/json", gotCT)
	}
	if len(items) != 1 {
		t.Errorf("items=%d want 1", len(items))
	}
}

func TestHotDoJSONEmptyBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK) // 200 + 空体：应给出可读错误而非 json 解析报错
	}))
	defer srv.Close()

	var v map[string]interface{}
	err := hotDoJSON("GET", srv.URL, hotDesktopUA, nil, &v)
	if err == nil {
		t.Fatal("empty body should error")
	}
	if err.Error() == "unexpected end of JSON input" {
		t.Errorf("error should be readable, got %q", err.Error())
	}
}

// ===== 单网址探测 =====

func TestProbeNavURL(t *testing.T) {
	cases := []struct {
		name        string
		code        int
		wantInvalid bool
	}{
		{"200 正常", 200, false},
		{"403 反爬不算失效", 403, false},
		{"429 限流不算失效", 429, false},
		{"405 方法限制不算失效", 405, false},
		{"404 判定无效", 404, true},
		{"410 判定无效", 410, true},
		{"500 判定无效", 500, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(c.code)
			}))
			defer srv.Close()
			bad, reason := probeNavURL(srv.URL)
			if bad != c.wantInvalid {
				t.Errorf("invalid=%v want %v (reason=%q)", bad, c.wantInvalid, reason)
			}
			if bad && reason == "" {
				t.Error("invalid result should carry a reason")
			}
		})
	}
}

func TestProbeNavURLBadFormat(t *testing.T) {
	if bad, _ := probeNavURL(""); !bad {
		t.Error("empty url should be invalid")
	}
	if bad, _ := probeNavURL("http://"); !bad {
		t.Error("hostless url should be invalid")
	}
}

// ===== 导入前校验（仅格式，无网络） =====

func TestFilterInvalidOnImportFormatOnly(t *testing.T) {
	folders := []NetscapeFolder{
		{Name: "工具", Items: []NetscapeItem{
			{Title: "GitHub", URL: "github.com"},
			{Title: "坏网址", URL: "http://"},
			{Title: "空", URL: "   "},
		}},
	}
	out, skipped := FilterInvalidOnImport(folders, false, nil)
	if skipped != 2 {
		t.Errorf("skipped=%d want 2", skipped)
	}
	if len(out) != 1 || len(out[0].Items) != 1 {
		t.Fatalf("out=%+v", out)
	}
	if out[0].Items[0].URL != "https://github.com" {
		t.Errorf("url should be normalized, got %s", out[0].Items[0].URL)
	}
	if out[0].Items[0].Title != "GitHub" {
		t.Errorf("title lost: %+v", out[0].Items[0])
	}
}

func TestFilterInvalidOnImportNetwork(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer ok.Close()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer bad.Close()

	folders := []NetscapeFolder{{Name: "测试", Items: []NetscapeItem{
		{Title: "有效", URL: ok.URL},
		{Title: "无效", URL: bad.URL},
	}}}
	out, skipped := FilterInvalidOnImport(folders, true, nil)
	if skipped != 1 {
		t.Errorf("skipped=%d want 1", skipped)
	}
	if len(out) != 1 || len(out[0].Items) != 1 || out[0].Items[0].Title != "有效" {
		t.Errorf("out=%+v", out)
	}
}

// ===== 设置读写 =====

func TestNavSettingsDefaultsAndClamp(t *testing.T) {
	rt := &Runtime{PluginDir: t.TempDir()}

	st := rt.LoadNavSettings()
	if len(st.Engines) != 4 || st.CheckIntervalDays != 7 || !st.CheckEnabled {
		t.Fatalf("defaults wrong: %+v", st)
	}

	// 周期越界夹紧 + 引擎去空 + 空引擎回落默认
	if err := rt.SaveNavSettings(NavSettings{CheckIntervalDays: 0, Engines: []NavEngine{{Name: "", URL: "x"}}}); err != nil {
		t.Fatalf("save: %v", err)
	}
	got := rt.LoadNavSettings()
	if got.CheckIntervalDays != 7 {
		t.Errorf("interval=%d want 7 (0 clamped)", got.CheckIntervalDays)
	}
	if len(got.Engines) != 4 {
		t.Errorf("empty engines should fall back to defaults, got %+v", got.Engines)
	}

	if err := rt.SaveNavSettings(NavSettings{CheckIntervalDays: 9999, Engines: []NavEngine{{Name: "自定义", URL: "example.com/s?q="}}}); err != nil {
		t.Fatalf("save: %v", err)
	}
	got = rt.LoadNavSettings()
	if got.CheckIntervalDays != 365 {
		t.Errorf("interval=%d want 365", got.CheckIntervalDays)
	}
	if len(got.Engines) != 1 || got.Engines[0].URL != "https://example.com/s?q=" {
		t.Errorf("engine normalize wrong: %+v", got.Engines)
	}
}

// ===== 校验结果落库与清理 =====

func TestNavStoreCheckFlow(t *testing.T) {
	ns, err := OpenNavStore(t.TempDir())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer ns.Close()

	catID, _ := ns.EnsureCategory("测试")
	id1, _ := ns.UpsertSite(catID, "正常站", "https://a.com", "", "")
	id2, _ := ns.UpsertSite(catID, "坏站", "https://b.com", "", "")

	if err := ns.SetSiteCheck(id2, NavSiteInvalid, "HTTP 404"); err != nil {
		t.Fatalf("SetSiteCheck: %v", err)
	}
	if n, _ := ns.CountInvalidSites(); n != 1 {
		t.Errorf("invalid count=%d want 1", n)
	}
	list, err := ns.ListInvalidSites()
	if err != nil || len(list) != 1 {
		t.Fatalf("ListInvalidSites: %+v err=%v", list, err)
	}
	if list[0].ID != id2 || list[0].LastError != "HTTP 404" || list[0].CheckedAt == "" {
		t.Errorf("invalid row wrong: %+v", list[0])
	}

	// 站点列表需带出校验字段（前端展示无效标记）
	sites, _ := ns.ListSites(0)
	if len(sites) != 2 {
		t.Fatalf("sites=%d want 2", len(sites))
	}
	statusOf := map[int64]int{}
	for _, s := range sites {
		statusOf[s.ID] = s.Status
	}
	if statusOf[id1] != NavSiteOK || statusOf[id2] != NavSiteInvalid {
		t.Errorf("status column wrong: %+v", statusOf)
	}

	n, err := ns.DeleteInvalidSites()
	if err != nil || n != 1 {
		t.Fatalf("DeleteInvalidSites=%d err=%v", n, err)
	}
	if left, _ := ns.CountSites(); left != 1 {
		t.Errorf("sites left=%d want 1", left)
	}
}

// TestNavStoreImportsLegacyDB 旧库（无 status/checked_at/last_error 列）首次打开应导入本地快照并标记迁移
func TestNavStoreImportsLegacyDB(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "nav.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy: %v", err)
	}
	stmts := []string{
		`CREATE TABLE categories (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE,
			icon TEXT NOT NULL DEFAULT '', sort INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE sites (id INTEGER PRIMARY KEY AUTOINCREMENT, category_id INTEGER NOT NULL,
			title TEXT NOT NULL, url TEXT NOT NULL UNIQUE, desc TEXT NOT NULL DEFAULT '',
			favicon TEXT NOT NULL DEFAULT '', sort INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL)`,
		`INSERT INTO categories(id, name, icon, sort) VALUES(3, '工具', '🔧', 1)`,
		`INSERT INTO sites(id, category_id, title, url, desc, favicon, sort, created_at)
			VALUES(7, 3, '示例站', 'https://example.com', '演示', '', 1, '2025-01-01T00:00:00Z')`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			t.Fatalf("seed legacy: %v", err)
		}
	}
	db.Close()

	ns, err := OpenNavStore(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	cats, _ := ns.ListCategories()
	if len(cats) != 1 || cats[0].ID != 3 || cats[0].Name != "工具" {
		t.Fatalf("categories=%+v", cats)
	}
	sites, _ := ns.ListSites(0)
	if len(sites) != 1 || sites[0].ID != 7 || sites[0].URL != "https://example.com" {
		t.Fatalf("sites=%+v", sites)
	}
	if sites[0].Status != NavSiteOK || sites[0].CheckedAt != "" {
		t.Errorf("legacy check columns not defaulted: %+v", sites[0])
	}
	if _, err := os.Stat(dbPath + ".migrated"); err != nil {
		t.Errorf("legacy db should be renamed to .migrated: %v", err)
	}
	entries, err := ns.PendingOutbox()
	if err != nil || len(entries) != 2 {
		t.Fatalf("outbox entries=%d err=%v want 2 (category+site)", len(entries), err)
	}
	if err := ns.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	// 重新打开：读取 cache.json，不重复导入
	reopened, err := OpenNavStore(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	if n, _ := reopened.CountSites(); n != 1 {
		t.Errorf("sites after reopen=%d want 1", n)
	}
}
