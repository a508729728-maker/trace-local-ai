package search

import (
	"os"
	"strings"
	"testing"
)

// TestMultiTokenCoverageFloor 多词查询覆盖率闸的档位（≥3 词才启用，避免短查询误杀）。
func TestMultiTokenCoverageFloor(t *testing.T) {
	cases := []struct {
		tokens int
		want   int
	}{
		{0, 0}, {1, 0}, {2, 0}, {3, 2}, {4, 2}, {5, 2}, {7, 3}, {10, 4},
	}
	for _, c := range cases {
		if got := multiTokenCoverageFloor(c.tokens); got != c.want {
			t.Errorf("multiTokenCoverageFloor(%d) = %d, want %d", c.tokens, got, c.want)
		}
	}
}

// TestDropFTSStopTokens_Interrogative 疑问/填充词不得参与 OR 召回。
func TestDropFTSStopTokens_Interrogative(t *testing.T) {
	got := dropFTSStopTokens([]string{"如何", "优化", "后台", "避免", "哪些", "方法"})
	want := []string{"优化", "后台"}
	if len(got) != len(want) {
		t.Fatalf("dropFTSStopTokens = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("dropFTSStopTokens = %v, want %v", got, want)
		}
	}
}

// TestFTSSearchCJKLongQueryWithoutSpaces 中文长问句（无空格）必须能召回：
// 历史故障为「FTS5 表有 9918 行但长问句 0 结果」，加空格才恢复。
// 覆盖 buildFTSQuery 分词 → 原始前缀回退 → 单字 OR 兜底三级链路。
func TestFTSSearchCJKLongQueryWithoutSpaces(t *testing.T) {
	dbPath := "test_fts_cjk_long.db"
	defer os.Remove(dbPath)

	idx, err := NewFTSIndex(dbPath)
	if err != nil {
		t.Fatalf("NewFTSIndex: %v", err)
	}
	defer idx.Close()

	files := []string{
		`D:\docs\炸机间隔检查表.md`,
		`D:\docs\脚架日常检查记录.pdf`,
	}
	for _, p := range files {
		name := p[strings.LastIndex(p, `\`)+1:]
		ext := p[strings.LastIndex(p, "."):]
		if err := idx.IndexFile(p, name, p, ext); err != nil {
			t.Fatalf("IndexFile(%s): %v", p, err)
		}
	}

	cases := []struct {
		query string
		want  string
	}{
		{"炸机间隔", `D:\docs\炸机间隔检查表.md`},
		{"炸机间隔多久需要检查一次", `D:\docs\炸机间隔检查表.md`},
		{"脚架 检查", `D:\docs\脚架日常检查记录.pdf`},
	}
	for _, c := range cases {
		paths, err := idx.Search(c.query, 10)
		if err != nil {
			t.Fatalf("Search(%q): %v", c.query, err)
		}
		found := false
		for _, p := range paths {
			if p == c.want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("Search(%q) = %v, want contains %q", c.query, paths, c.want)
		}
	}
}

// TestFTSIndexBasic 测试 FTS5 基础索引和搜索
func TestFTSIndexBasic(t *testing.T) {
	dbPath := "test_fts_basic.db"

	idx, err := NewFTSIndex(dbPath)
	if err != nil {
		t.Fatalf("NewFTSIndex: %v", err)
	}
	defer idx.Close()

	// 索引文件
	err = idx.IndexFile("C:\\Users\\Test\\documents\\项目报告.pdf", "项目报告.pdf", "C:\\Users\\Test\\documents\\项目报告.pdf", ".pdf")
	if err != nil {
		t.Fatalf("IndexFile: %v", err)
	}
	err = idx.IndexFile("C:\\Users\\Test\\documents\\年度总结.docx", "年度总结.docx", "C:\\Users\\Test\\documents\\年度总结.docx", ".docx")
	if err != nil {
		t.Fatalf("IndexFile: %v", err)
	}
	err = idx.IndexFile("C:\\Users\\Test\\desktop\\readme.txt", "readme.txt", "C:\\Users\\Test\\desktop\\readme.txt", ".txt")
	if err != nil {
		t.Fatalf("IndexFile: %v", err)
	}

	// 验证计数
	count, err := idx.GetCount()
	if err != nil {
		t.Fatalf("GetCount: %v", err)
	}
	if count != 3 {
		t.Fatalf("expected 3 files, got %d", count)
	}

	// 搜索
	paths, err := idx.Search("项目报告", 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(paths) == 0 {
		t.Fatal("expected results for 项目报告")
	}
	found := false
	for _, p := range paths {
		if p == "C:\\Users\\Test\\documents\\项目报告.pdf" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected 项目报告.pdf in results, got %v", paths)
	}
}

// TestFTSIndexSearchWithSnippet 测试带高亮的搜索
func TestFTSIndexSearchWithSnippet(t *testing.T) {
	dbPath := "test_fts_snippet.db"
	defer os.Remove(dbPath)

	idx, err := NewFTSIndex(dbPath)
	if err != nil {
		t.Fatalf("NewFTSIndex: %v", err)
	}
	defer idx.Close()

	idx.IndexFile("C:\\test\\hello.txt", "hello.txt", "C:\\test\\hello.txt", ".txt")

	hits, err := idx.SearchWithSnippet("hello", 10)
	if err != nil {
		t.Fatalf("SearchWithSnippet: %v", err)
	}
	if len(hits) == 0 {
		t.Fatal("expected results for hello")
	}
	if hits[0].Path != "C:\\test\\hello.txt" {
		t.Errorf("expected C:\\test\\hello.txt, got %s", hits[0].Path)
	}
}

// TestFTSIndexDelete 测试删除功能
func TestFTSIndexDelete(t *testing.T) {
	dbPath := "test_fts_delete.db"
	defer os.Remove(dbPath)

	idx, err := NewFTSIndex(dbPath)
	if err != nil {
		t.Fatalf("NewFTSIndex: %v", err)
	}
	defer idx.Close()

	idx.IndexFile("C:\\test\\a.txt", "a.txt", "C:\\test\\a.txt", ".txt")
	idx.IndexFile("C:\\test\\b.txt", "b.txt", "C:\\test\\b.txt", ".txt")

	count, _ := idx.GetCount()
	if count != 2 {
		t.Fatalf("expected 2, got %d", count)
	}

	err = idx.DeleteFile("C:\\test\\a.txt")
	if err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}

	count, _ = idx.GetCount()
	if count != 1 {
		t.Fatalf("expected 1 after delete, got %d", count)
	}
}

// TestFTSIndexBatchIndex 测试批量索引
func TestFTSIndexBatchIndex(t *testing.T) {
	dbPath := "test_fts_batch.db"
	defer os.Remove(dbPath)

	idx, err := NewFTSIndex(dbPath)
	if err != nil {
		t.Fatalf("NewFTSIndex: %v", err)
	}
	defer idx.Close()

	records := make([]FileRecord, 50)
	for i := 0; i < 50; i++ {
		records[i] = FileRecord{
			FileID: "C:\\test\\file" + string(rune('0'+i%10)) + ".txt",
			Name:   "file" + string(rune('0'+i%10)) + ".txt",
			Path:   "C:\\test\\file" + string(rune('0'+i%10)) + ".txt",
			Ext:    ".txt",
		}
	}

	err = idx.BatchIndexFiles(records)
	if err != nil {
		t.Fatalf("BatchIndexFiles: %v", err)
	}

	count, _ := idx.GetCount()
	// 注意：hash 可能有碰撞，所以用 >= 而不是 ==
	if count < 5 {
		t.Fatalf("expected at least 5 unique files, got %d", count)
	}
}

// TestFTSIndexSearchEnglish 测试英文搜索
func TestFTSIndexSearchEnglish(t *testing.T) {
	dbPath := "test_fts_en.db"
	defer os.Remove(dbPath)

	idx, err := NewFTSIndex(dbPath)
	if err != nil {
		t.Fatalf("NewFTSIndex: %v", err)
	}
	defer idx.Close()

	idx.IndexFile("C:\\test\\annual_report.pdf", "annual_report.pdf", "C:\\test\\annual_report.pdf", ".pdf")
	idx.IndexFile("C:\\test\\budget.xlsx", "budget.xlsx", "C:\\test\\budget.xlsx", ".xlsx")

	paths, err := idx.Search("annual", 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(paths) == 0 {
		t.Fatal("expected results for 'annual'")
	}
}

// TestFTSIndexRebuild 测试重建索引
func TestFTSIndexRebuild(t *testing.T) {
	dbPath := "test_fts_rebuild.db"
	defer os.Remove(dbPath)

	idx, err := NewFTSIndex(dbPath)
	if err != nil {
		t.Fatalf("NewFTSIndex: %v", err)
	}
	defer idx.Close()

	// 先添加一些数据
	idx.IndexFile("C:\\test\\old.txt", "old.txt", "C:\\test\\old.txt", ".txt")

	// 重建
	err = idx.RebuildFromRecords([]FileRecord{
		{FileID: "C:\\test\\new1.txt", Name: "new1.txt", Path: "C:\\test\\new1.txt", Ext: ".txt"},
		{FileID: "C:\\test\\new2.txt", Name: "new2.txt", Path: "C:\\test\\new2.txt", Ext: ".txt"},
	})
	if err != nil {
		t.Fatalf("RebuildFromRecords: %v", err)
	}

	count, _ := idx.GetCount()
	if count != 2 {
		t.Fatalf("expected 2 after rebuild, got %d", count)
	}

	// 确认旧数据不存在
	paths, _ := idx.Search("old", 10)
	if len(paths) > 0 {
		t.Error("old data should not exist after rebuild")
	}
}

// TestBuildFTSQuery 测试查询语法构建
func TestBuildFTSQuery(t *testing.T) {
	tests := []struct {
		input    string
		contains string
	}{
		{"hello", "hello*"},
		// 多词 CJK：整体前缀优先 + 分词 AND 收紧（避免单字裂变 OR 放大噪声）
		{"项目报告", `(项目报告* OR (项目* AND 报告*))`},
		{"hello world test", `hello* AND world* AND test*`},
		{`"exact phrase"`, `"exact phrase"`},
		// 连字符等 FTS5 特殊字符必须包裹为短语查询，否则触发 syntax error near "*"
		{"SEC- 修复 加固", `"SEC-"*`},
		{"v1.2-final", `"v1.2-final"*`},
	}

	for _, tt := range tests {
		result := buildFTSQuery(tt.input)
		if result != tt.contains && !containsStr(result, tt.contains) {
			t.Errorf("buildFTSQuery(%q) = %q, expected to contain %q", tt.input, result, tt.contains)
		}
	}
}

// TestEscapeFTS 测试 FTS5 保留字符转义：特殊字符 token 整体引号包裹，普通 token 原样
func TestEscapeFTS(t *testing.T) {
	cases := []struct{ in, want string }{
		{"hello", "hello"},
		{"安全实施", "安全实施"},
		{"SEC-", `"SEC-"`},
		{"v1.2-final", `"v1.2-final"`},
		{"a:b", `"a:b"`},
		{`say "hi"`, `"say ""hi"""`},
	}
	for _, c := range cases {
		if got := escapeFTS(c.in); got != c.want {
			t.Errorf("escapeFTS(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestBuildFTSQueryDropsStopTokens 验证中文虚词不会生成 `的*` 这类通配项，
// 避免「极飞科技的年度报告」把大量无关路径带进结果集。
func TestBuildFTSQueryDropsStopTokens(t *testing.T) {
	q := buildFTSQuery("极飞科技的年度报告")
	if strings.Contains(q, "的*") {
		t.Errorf("buildFTSQuery 应剔除虚词「的」, got %q", q)
	}
	if !strings.Contains(q, "科技") || !strings.Contains(q, "年度报告") {
		t.Errorf("buildFTSQuery 应保留有效实词, got %q", q)
	}

	// 整句仅由虚词构成时应保留原分词，不能返回空查询
	if got := buildFTSQuery("的"); got == "" {
		t.Error("单字查询「的」不应被过滤为空")
	}
}

func containsStr(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || findSubstr(s, substr))
}

func findSubstr(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// TestCharFallbackUnits P4：单字/词兜底单元拆分规则
func TestCharFallbackUnits(t *testing.T) {
	cases := []struct {
		name  string
		query string
		want  []string
	}{
		{"CJK逐字", "超时风暴", []string{"超", "时", "风", "暴"}},
		{"混排整词保留", "X150 超时", []string{"X150", "超", "时"}},
		{"去重保序", "超能 超能", []string{"超", "能"}},
		{"标点分隔丢弃", "超时-风暴_v2", []string{"超", "时", "风", "暴", "v2"}},
		{"单单元不适用", "超", nil},
		{"引号精确意图不适用", "\"超时风暴\"", nil},
		{"空查询不适用", "", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := charFallbackUnits(tc.query)
			if len(got) != len(tc.want) {
				t.Fatalf("charFallbackUnits(%q) = %v, want %v", tc.query, got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("charFallbackUnits(%q)[%d] = %q, want %q", tc.query, i, got[i], tc.want[i])
				}
			}
		})
	}
}

// TestSearchCharFallback P4：多词查询主链路（jieba AND + 原始前缀）均 0 命中时，
// 降级为单字 OR 兜底重查；再用覆盖率门槛过滤（≥40% 且至少 2 个单元）：
// 6 个单字单元 → 门槛 3，仅 doc1（覆盖 3）保留，doc2（2）/doc3（1）作为弱相关噪声丢弃。
func TestSearchCharFallback(t *testing.T) {
	dbPath := "test_fts_char_fallback.db"
	defer os.Remove(dbPath)

	idx, err := NewFTSIndex(dbPath)
	if err != nil {
		t.Fatalf("NewFTSIndex: %v", err)
	}
	defer idx.Close()

	// unicode61 下连续 CJK 为单 token：查询「接线方案说明」的 jieba 分词作为前缀
	// 均无法命中以下文档的 run 起始（接/接收/接线说明…），主查询必然 0 命中；
	// 单字 OR 兜底按各文档 run 起始命中的单字数区分覆盖度，再按门槛过滤。
	doc1 := "D:\\docs\\接 方 说.pdf" // run 起始命中 接/方/说 → 覆盖度 3（≥门槛）
	doc2 := "D:\\docs\\接收 方案.pdf" // run 起始命中 接/方 → 覆盖度 2（<门槛，丢弃）
	doc3 := "D:\\docs\\接线说明.pdf"  // run 起始仅命中 接 → 覆盖度 1（<门槛，丢弃）
	// 故意按覆盖度逆序插入，验证排序来自覆盖度而非插入序/BM25
	for i, p := range []string{doc3, doc2, doc1} {
		name := p[strings.LastIndex(p, "\\")+1:]
		if err := idx.IndexFile(p, name, p, ".pdf"); err != nil {
			t.Fatalf("IndexFile %d: %v", i, err)
		}
	}

	query := "接线方案说明"
	want := []string{doc1}

	paths, coverage, err := idx.SearchWithCoverage(query, 10)
	if err != nil {
		t.Fatalf("SearchWithCoverage: %v", err)
	}
	if len(paths) != len(want) {
		t.Fatalf("expected %d fallback hits, got %v", len(want), paths)
	}
	for i, p := range want {
		if paths[i] != p {
			t.Fatalf("coverage order mismatch: got %v, want %v", paths, want)
		}
	}
	if len(coverage) != len(paths) || coverage[0] != 3 {
		t.Fatalf("unexpected coverage: paths=%v coverage=%v", paths, coverage)
	}

	// Search 同样按覆盖度排序
	paths2, err := idx.Search(query, 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(paths2) != 1 || paths2[0] != doc1 {
		t.Fatalf("Search order mismatch: %v", paths2)
	}

	// SearchWithSnippet 同款兜底 + 覆盖度重排
	hits, err := idx.SearchWithSnippet(query, 10)
	if err != nil {
		t.Fatalf("SearchWithSnippet: %v", err)
	}
	if len(hits) != 1 || hits[0].Path != doc1 {
		t.Fatalf("SearchWithSnippet order mismatch: %+v", hits)
	}
}
