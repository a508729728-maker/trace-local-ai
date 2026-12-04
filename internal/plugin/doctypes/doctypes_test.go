package doctypes

import (
	"sort"
	"strings"
	"testing"
)

// TestKindPredicates 表驱动遍历注册表：每个扩展名对所有能力位的判定结果
// 必须与注册表掩码一致，且大小写无关；非文档名必须全部返回 false。
func TestKindPredicates(t *testing.T) {
	predicates := []struct {
		name string
		bit  Kind
		fn   func(string) bool
	}{
		{"Extract", Extract, SupportsExtract},
		{"Outline", Outline, SupportsOutline},
		{"Chunk", Chunk, SupportsChunk},
		{"Refresh", Refresh, SupportsRefresh},
	}

	reg := Registry()
	if len(reg) == 0 {
		t.Fatal("注册表为空")
	}
	for ext, mask := range reg {
		if ext != strings.ToLower(ext) || !strings.HasPrefix(ext, ".") {
			t.Errorf("注册扩展名口径错误（应小写带点）: %q", ext)
		}
		for _, p := range predicates {
			want := mask&p.bit != 0
			if got := p.fn(ext); got != want {
				t.Errorf("%s(%q) = %v, want %v", p.name, ext, got, want)
			}
			if got := p.fn(strings.ToUpper(ext)); got != want {
				t.Errorf("%s(%q) = %v, want %v（扩展名判定应大小写无关）", p.name, strings.ToUpper(ext), got, want)
			}
		}
	}

	notDocs := []string{"", "pdf", "a.exe", ".exe", ".zip", ".txt", ".md", ".epub", ".docm", ".xlsm"}
	for _, name := range notDocs {
		for _, p := range predicates {
			if p.fn(name) {
				t.Errorf("%s(%q) = true, want false（非文档名）", p.name, name)
			}
		}
	}
}

// TestRefreshCoversExtract 防漂移：Refresh 必须覆盖全部 Extract 扩展名，
// 否则"支持正文提取但存量降级向量不重建"的缺口会再次出现（xlsx/pptx 历史漂移）。
func TestRefreshCoversExtract(t *testing.T) {
	var missing []string
	for ext := range Registry() {
		if SupportsExtract(ext) && !SupportsRefresh(ext) {
			missing = append(missing, ext)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("Refresh 未覆盖 Extract 扩展名: %v", missing)
	}
}

// TestOutlineSet 锁定大纲提取的精确集合（PDF 页目录 / DOCX heading / PPTX 幻灯片）。
func TestOutlineSet(t *testing.T) {
	want := map[string]bool{".pdf": true, ".docx": true, ".pptx": true}
	for ext := range Registry() {
		if got, expect := SupportsOutline(ext), want[ext]; got != expect {
			t.Errorf("SupportsOutline(%q) = %v, want %v", ext, got, expect)
		}
	}
}
