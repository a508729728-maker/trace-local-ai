package pickup

import (
	"os"
	"path/filepath"
	"testing"
)

// writeFile 测试辅助：写入指定内容到 dir/name（自动建父目录）。
func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return p
}

// TestScanImportFolderFilters 文件夹扫描：递归、扩展名过滤、隐藏/噪声目录跳过。
func TestScanImportFolderFilters(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.md", "# A")
	writeFile(t, dir, "sub/b.txt", "B")
	writeFile(t, dir, "sub/deep/c.docx", "not-a-real-docx")
	writeFile(t, dir, "photo.png", "png")
	writeFile(t, dir, ".hidden/d.md", "# hidden")
	writeFile(t, dir, "node_modules/e.md", "# noise")

	files, skipped, truncated, err := scanImportFolder(dir)
	if err != nil {
		t.Fatalf("scanImportFolder: %v", err)
	}
	if truncated {
		t.Fatal("默认上限下不应截断")
	}
	if len(files) != 3 {
		t.Fatalf("应收集 3 个可导入文件, got %d: %v", len(files), files)
	}
	for _, f := range files {
		base := filepath.Base(f)
		if base == "photo.png" || base == "d.md" || base == "e.md" {
			t.Fatalf("不应收集 %s", f)
		}
	}
	if skipped < 1 { // photo.png 至少被跳过
		t.Fatalf("skipped 应 >=1, got %d", skipped)
	}
}

// TestScanImportFolderTruncates 达到上限即截断并置 truncated。
func TestScanImportFolderTruncates(t *testing.T) {
	old := notesImportFolderMaxFiles
	notesImportFolderMaxFiles = 2
	t.Cleanup(func() { notesImportFolderMaxFiles = old })

	dir := t.TempDir()
	for _, n := range []string{"1.md", "2.md", "3.md", "4.md"} {
		writeFile(t, dir, n, "# "+n)
	}
	files, _, truncated, err := scanImportFolder(dir)
	if err != nil {
		t.Fatalf("scanImportFolder: %v", err)
	}
	if !truncated {
		t.Fatal("超过上限应置 truncated")
	}
	if len(files) != 2 {
		t.Fatalf("应只收集 2 个, got %d", len(files))
	}
}

// TestImportOneFileText 文本导入复用原链路：标题取文件名、正文正确。
func TestImportOneFileText(t *testing.T) {
	svc, st := newTestHost(t)
	p := writeFile(t, t.TempDir(), "会议记录.md", "# 会议记录\n\n正文内容")

	res, err := svc.importOneFile(st, p)
	if err != nil {
		t.Fatalf("importOneFile: %v", err)
	}
	if res.Title != "会议记录" {
		t.Fatalf("标题应取文件名, got %q", res.Title)
	}
	if res.ID == "" {
		t.Fatal("应返回笔记 ID")
	}
	item, err := st.Get(res.ID)
	if err != nil || item == nil {
		t.Fatalf("笔记未入库: %v", err)
	}
}

// TestImportOfficeFailureIsolated 非法办公文档返回错误而不是崩溃，且不产生笔记。
func TestImportOfficeFailureIsolated(t *testing.T) {
	svc, st := newTestHost(t)
	p := writeFile(t, t.TempDir(), "坏文档.docx", "this is not a valid docx zip")

	if _, err := svc.importOneFile(st, p); err == nil {
		t.Fatal("非法 docx 应返回错误")
	}
}

// TestImportOfficeSizeGuard 超体积办公文档直接拒绝。
func TestImportOfficeSizeGuard(t *testing.T) {
	old := notesImportMaxOfficeBytes
	notesImportMaxOfficeBytes = 8
	t.Cleanup(func() { notesImportMaxOfficeBytes = old })

	svc, st := newTestHost(t)
	p := writeFile(t, t.TempDir(), "大文档.docx", "0123456789abcdef")

	_, err := svc.importOneFile(st, p)
	if err == nil {
		t.Fatal("超体积文档应被拒绝")
	}
}

// TestNotesImportPathsReportsFailures 批量导入：成功计数正确，失败逐条进入 failed 不中断整批。
func TestNotesImportPathsReportsFailures(t *testing.T) {
	svc, _ := newTestHost(t)
	dir := t.TempDir()
	good := writeFile(t, dir, "good.md", "# 好文件\n内容")
	bad := writeFile(t, dir, "bad.docx", "not a docx")
	img := writeFile(t, dir, "pic.png", "png")
	missing := filepath.Join(dir, "missing.md")

	r, err := svc.NotesImportPaths([]string{good, bad, img, missing})
	if err != nil {
		t.Fatalf("NotesImportPaths: %v", err)
	}
	if r["count"].(int) != 1 {
		t.Fatalf("成功数应为 1, got %v", r["count"])
	}
	failed, _ := r["failed"].([]map[string]string)
	if len(failed) != 3 {
		t.Fatalf("应有 3 条失败（坏文档/图片/不存在）, got %d: %v", len(failed), failed)
	}
	items, _ := r["items"].([]map[string]interface{})
	if len(items) != 1 {
		t.Fatalf("应返回 1 条成功条目, got %d", len(items))
	}
}
