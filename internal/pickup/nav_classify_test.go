package pickup

import (
	"testing"
)

// TestNavDomainCategory 域名规则匹配：精确域、子域、www 剥离、未命中
func TestNavDomainCategory(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"https://github.com/user/repo", "代码托管"},
		{"https://gitee.com/x", "代码托管"},
		{"https://gist.github.com/x", "代码托管"},      // 子域命中
		{"https://www.zhihu.com/question/1", "社交"}, // www 剥离
		{"https://pkg.go.dev/mod", "包管理"},          // 带端口/路径不影响
		{"https://chatgpt.com/", "AI 工具"},
		{"https://unknown-site.example.org/", ""}, // 未命中
		{"not a url at all", ""},                  // 畸形输入不 panic
		{"", ""},
	}
	for _, c := range cases {
		if got := navDomainCategory(c.raw); got != c.want {
			t.Errorf("navDomainCategory(%q) = %q, want %q", c.raw, got, c.want)
		}
	}
}

// TestNavClassifyTarget 两种模式的分类目标计算
func TestNavClassifyTarget(t *testing.T) {
	// folder 模式：原生文件夹名
	if got := NavClassifyTarget("前端收藏", "https://x.com", NavClassifyFolder); got != "前端收藏" {
		t.Errorf("folder mode: got %q", got)
	}
	// folder 模式：空文件夹名归未分类
	if got := NavClassifyTarget("  ", "https://x.com", NavClassifyFolder); got != uncategorizedFolderName {
		t.Errorf("folder mode empty: got %q", got)
	}
	// folder 模式为默认（未知 mode 回落）
	if got := NavClassifyTarget("书签栏", "https://github.com", "whatever"); got != "书签栏" {
		t.Errorf("default mode: got %q", got)
	}

	// domain 模式：规则命中优先于文件夹名
	if got := NavClassifyTarget("原生夹", "https://github.com", NavClassifyDomain); got != "代码托管" {
		t.Errorf("domain mode hit: got %q", got)
	}
	// domain 模式：未命中归未分类
	if got := NavClassifyTarget("原生夹", "https://whatever.example", NavClassifyDomain); got != uncategorizedFolderName {
		t.Errorf("domain mode miss: got %q", got)
	}
}

// TestApplyNavImport 两种模式端到端导入：分类创建、站点落库、跨文件夹同 URL 去重
func TestApplyNavImport(t *testing.T) {
	t.Run("folder模式", func(t *testing.T) {
		ns := openTestNavStore(t)
		folders := []NetscapeFolder{
			{Name: "开发", Items: []NetscapeItem{
				{Title: "GitHub", URL: "https://github.com"},
				{Title: "Gitee", URL: "https://gitee.com"},
			}},
			{Name: "娱乐", Items: []NetscapeItem{
				{Title: "B站", URL: "https://bilibili.com"},
			}},
		}
		n, err := ApplyNavImport(ns, folders, NavClassifyFolder)
		if err != nil {
			t.Fatalf("ApplyNavImport error = %v", err)
		}
		if n != 3 {
			t.Errorf("imported = %d, want 3", n)
		}
		cats, _ := ns.ListCategories()
		if len(cats) != 2 {
			t.Fatalf("categories = %d, want 2", len(cats))
		}
		dev, _ := ns.SearchSites("github.com")
		if len(dev) != 1 {
			t.Fatalf("site not imported: %v", dev)
		}
	})

	t.Run("domain模式与同URL去重", func(t *testing.T) {
		ns := openTestNavStore(t)
		folders := []NetscapeFolder{
			{Name: "夹A", Items: []NetscapeItem{
				{Title: "GitHub", URL: "https://github.com"},
			}},
			{Name: "夹B", Items: []NetscapeItem{
				{Title: "GitHub备份", URL: "https://github.com"}, // 同 URL 跨文件夹
			}},
			{Name: "夹C", Items: []NetscapeItem{
				{Title: "小众站", URL: "https://niche.example.org"},
			}},
		}
		n, err := ApplyNavImport(ns, folders, NavClassifyDomain)
		if err != nil {
			t.Fatalf("ApplyNavImport error = %v", err)
		}
		if n != 2 { // GitHub 去重后只算一条新增
			t.Errorf("imported = %d, want 2", n)
		}
		// GitHub 归"代码托管"，小众站归"未分类"
		dev, _ := ns.SearchSites("github.com")
		if len(dev) != 1 {
			t.Fatalf("github not imported: %v", dev)
		}
		catID, _ := ns.EnsureCategory("代码托管")
		sites, _ := ns.ListSites(catID)
		if len(sites) != 1 || sites[0].Title != "GitHub备份" { // 同 URL 后写覆盖
			t.Errorf("github category/content: %+v", sites)
		}
		uncat, _ := ns.EnsureCategory(uncategorizedFolderName)
		uc, _ := ns.ListSites(uncat)
		if len(uc) != 1 || uc[0].URL != "https://niche.example.org" {
			t.Errorf("niche site should fall into uncategorized: %+v", uc)
		}
	})

	t.Run("空输入与nil库", func(t *testing.T) {
		ns := openTestNavStore(t)
		n, err := ApplyNavImport(ns, nil, NavClassifyFolder)
		if err != nil || n != 0 {
			t.Errorf("empty import: n=%d err=%v", n, err)
		}
		if _, err := ApplyNavImport(nil, nil, NavClassifyFolder); err == nil {
			t.Error("nil store should fail")
		}
	})
}
