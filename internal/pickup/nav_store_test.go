package pickup

import (
	"testing"
)

// openTestNavStore 打开临时导航库（每个用例独立 TempDir，互不污染）
func openTestNavStore(t *testing.T) *NavStore {
	t.Helper()
	ns, err := OpenNavStore(t.TempDir())
	if err != nil {
		t.Fatalf("OpenNavStore() error = %v", err)
	}
	t.Cleanup(func() { _ = ns.Close() })
	return ns
}

// TestNavEnsureCategory 按名取/建分类：重复名返回同一 id，不产生重复行
func TestNavEnsureCategory(t *testing.T) {
	ns := openTestNavStore(t)

	id1, err := ns.EnsureCategory("开发工具")
	if err != nil {
		t.Fatalf("EnsureCategory #1 error = %v", err)
	}
	id2, err := ns.EnsureCategory("开发工具")
	if err != nil {
		t.Fatalf("EnsureCategory #2 error = %v", err)
	}
	if id1 != id2 {
		t.Errorf("same name should reuse id: %d != %d", id1, id2)
	}

	cats, _ := ns.ListCategories()
	if len(cats) != 1 {
		t.Fatalf("ListCategories len = %d, want 1", len(cats))
	}
	if cats[0].Name != "开发工具" {
		t.Errorf("name = %q, want %q", cats[0].Name, "开发工具")
	}

	// 空名归入"未分类"
	emptyID, err := ns.EnsureCategory("   ")
	if err != nil {
		t.Fatalf("EnsureCategory(empty) error = %v", err)
	}
	if emptyID == 0 {
		t.Error("empty name should still create uncategorized category")
	}
	uncatID, _ := ns.EnsureCategory(uncategorizedFolderName)
	if emptyID != uncatID {
		t.Errorf("empty name should map to %q: %d != %d", uncategorizedFolderName, emptyID, uncatID)
	}
}

// TestNavUpsertSite 站点新增/更新：同 URL 更新元信息不新增；title 缺省取 URL
func TestNavUpsertSite(t *testing.T) {
	ns := openTestNavStore(t)
	catID, _ := ns.EnsureCategory("常用")

	id1, err := ns.UpsertSite(catID, "", "https://example.com", "示例站点", "")
	if err != nil {
		t.Fatalf("UpsertSite #1 error = %v", err)
	}
	sites, _ := ns.ListSites(catID)
	if len(sites) != 1 {
		t.Fatalf("ListSites len = %d, want 1", len(sites))
	}
	if sites[0].Title != "https://example.com" {
		t.Errorf("empty title should default to URL, got %q", sites[0].Title)
	}

	// 同 URL 再入库：更新而非新增
	id2, err := ns.UpsertSite(catID, "示例", "https://example.com", "新描述", "https://example.com/f.ico")
	if err != nil {
		t.Fatalf("UpsertSite #2 error = %v", err)
	}
	if id1 != id2 {
		t.Errorf("same URL should reuse id: %d != %d", id1, id2)
	}
	sites, _ = ns.ListSites(catID)
	if len(sites) != 1 {
		t.Fatalf("after upsert len = %d, want 1 (no duplicate)", len(sites))
	}
	if sites[0].Title != "示例" || sites[0].Desc != "新描述" {
		t.Errorf("upsert should update meta, got %+v", sites[0])
	}

	// 空 URL 拒绝
	if _, err := ns.UpsertSite(catID, "x", "   ", "", ""); err == nil {
		t.Error("UpsertSite(empty url) should fail")
	}
}

// TestNavListSitesFilter 分类过滤与全量列表
func TestNavListSitesFilter(t *testing.T) {
	ns := openTestNavStore(t)
	catA, _ := ns.EnsureCategory("A")
	catB, _ := ns.EnsureCategory("B")

	ns.UpsertSite(catA, "站点A1", "https://a1.com", "", "")
	ns.UpsertSite(catA, "站点A2", "https://a2.com", "", "")
	ns.UpsertSite(catB, "站点B1", "https://b1.com", "", "")

	onlyA, _ := ns.ListSites(catA)
	if len(onlyA) != 2 {
		t.Errorf("ListSites(A) len = %d, want 2", len(onlyA))
	}
	for _, s := range onlyA {
		if s.CategoryID != catA {
			t.Errorf("category filter leaked: site %d in cat %d", s.ID, s.CategoryID)
		}
	}
	all, _ := ns.ListSites(0)
	if len(all) != 3 {
		t.Errorf("ListSites(all) len = %d, want 3", len(all))
	}
}

// TestNavSearchSites 关键词搜索：命中 title/url/desc，空关键词返回全量
func TestNavSearchSites(t *testing.T) {
	ns := openTestNavStore(t)
	catID, _ := ns.EnsureCategory("搜索")

	ns.UpsertSite(catID, "GitHub 代码托管", "https://github.com", "程序员社区", "")
	ns.UpsertSite(catID, "百度", "https://baidu.com", "搜索引擎", "")
	ns.UpsertSite(catID, "本地工具", "https://tool.local", "GitHub 镜像加速", "")

	// title 命中
	r, err := ns.SearchSites("github 代码")
	if err != nil {
		t.Fatalf("SearchSites error = %v", err)
	}
	if len(r) != 1 || r[0].URL != "https://github.com" {
		t.Errorf("title search: got %+v", r)
	}
	// url 命中
	r, _ = ns.SearchSites("baidu.com")
	if len(r) != 1 || r[0].Title != "百度" {
		t.Errorf("url search: got %+v", r)
	}
	// desc 命中
	r, _ = ns.SearchSites("镜像加速")
	if len(r) != 1 || r[0].Title != "本地工具" {
		t.Errorf("desc search: got %+v", r)
	}
	// 大小写不敏感（LIKE 默认对 ASCII 不区分大小写）
	r, _ = ns.SearchSites("GITHUB")
	if len(r) != 2 {
		t.Errorf("case-insensitive search: got %d, want 2", len(r))
	}
	// 空关键词 = 全量
	r, _ = ns.SearchSites("  ")
	if len(r) != 3 {
		t.Errorf("empty keyword should list all: got %d", len(r))
	}
}

// TestNavMoveCategory 分类拖拽排序：摘出重插，其余顺移
func TestNavMoveCategory(t *testing.T) {
	ns := openTestNavStore(t)
	ids := make([]int64, 4)
	names := []string{"甲", "乙", "丙", "丁"}
	for i, n := range names {
		ids[i], _ = ns.EnsureCategory(n)
	}

	// 把"丁"移到最前
	if err := ns.MoveCategory(ids[3], 0); err != nil {
		t.Fatalf("MoveCategory error = %v", err)
	}
	cats, _ := ns.ListCategories()
	want := []string{"丁", "甲", "乙", "丙"}
	for i, c := range cats {
		if c.Name != want[i] {
			t.Errorf("order[%d] = %q, want %q", i, c.Name, want[i])
		}
	}

	// 越界钳制：移到末尾
	if err := ns.MoveCategory(ids[3], 99); err != nil {
		t.Fatalf("MoveCategory(oob) error = %v", err)
	}
	cats, _ = ns.ListCategories()
	if cats[3].Name != "丁" {
		t.Errorf("clamped move should be last, got %q", cats[3].Name)
	}

	// 不存在的分类
	if err := ns.MoveCategory(9999, 0); err == nil {
		t.Error("MoveCategory(nonexistent) should fail")
	}
}

// TestNavCategoryCRUD 重命名 / 改图标 / 删除级联
func TestNavCategoryCRUD(t *testing.T) {
	ns := openTestNavStore(t)
	catID, _ := ns.EnsureCategory("旧名")
	ns.UpsertSite(catID, "站点", "https://x.com", "", "")

	if err := ns.RenameCategory(catID, "新名"); err != nil {
		t.Fatalf("RenameCategory error = %v", err)
	}
	if err := ns.RenameCategory(catID, "  "); err == nil {
		t.Error("RenameCategory(empty) should fail")
	}
	if err := ns.UpdateCategoryIcon(catID, "📁"); err != nil {
		t.Fatalf("UpdateCategoryIcon error = %v", err)
	}
	cats, _ := ns.ListCategories()
	if cats[0].Name != "新名" || cats[0].Icon != "📁" {
		t.Errorf("rename/icon not applied: %+v", cats[0])
	}

	// 级联删除：分类删掉后站点一并消失
	if err := ns.DeleteCategory(catID); err != nil {
		t.Fatalf("DeleteCategory error = %v", err)
	}
	sites, _ := ns.ListSites(0)
	if len(sites) != 0 {
		t.Errorf("sites should cascade-delete with category, got %d", len(sites))
	}
}

// TestNavSiteCRUD 站点更新 / 移动排序 / 删除 / 计数
func TestNavSiteCRUD(t *testing.T) {
	ns := openTestNavStore(t)
	catID, _ := ns.EnsureCategory("排序组")
	catB, _ := ns.EnsureCategory("另一组")

	id1, _ := ns.UpsertSite(catID, "S1", "https://s1.com", "", "")
	id2, _ := ns.UpsertSite(catID, "S2", "https://s2.com", "", "")
	id3, _ := ns.UpsertSite(catID, "S3", "https://s3.com", "", "")

	// 更新站点（含换分类）
	if err := ns.UpdateSite(id1, catB, "S1改", "新描述"); err != nil {
		t.Fatalf("UpdateSite error = %v", err)
	}
	if err := ns.UpdateSite(id1, catB, "  ", ""); err == nil {
		t.Error("UpdateSite(empty title) should fail")
	}
	inB, _ := ns.ListSites(catB)
	if len(inB) != 1 || inB[0].Title != "S1改" {
		t.Errorf("site should move to catB: %+v", inB)
	}

	// 分类内移动：把 S3 移到最前
	if err := ns.MoveSite(id3, 0); err != nil {
		t.Fatalf("MoveSite error = %v", err)
	}
	inA, _ := ns.ListSites(catID)
	if len(inA) != 2 || inA[0].ID != id3 {
		t.Errorf("MoveSite order: got %+v", inA)
	}
	// 越界钳制
	if err := ns.MoveSite(id3, -5); err != nil {
		t.Fatalf("MoveSite(negative) error = %v", err)
	}
	// 不存在的站点
	if err := ns.MoveSite(9999, 0); err == nil {
		t.Error("MoveSite(nonexistent) should fail")
	}

	// 删除与计数
	if err := ns.DeleteSite(id2); err != nil {
		t.Fatalf("DeleteSite error = %v", err)
	}
	n, err := ns.CountSites()
	if err != nil {
		t.Fatalf("CountSites error = %v", err)
	}
	if n != 2 {
		t.Errorf("CountSites = %d, want 2", n)
	}
}
