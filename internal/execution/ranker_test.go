package execution

import (
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// TestFilenameTier 表驱动校验文件名档位（P1）：
// 归一化只剔除分隔符，`+` `#` 等语义字符必须保留，否则 C++ / C# 会互相误命中。
func TestFilenameTier(t *testing.T) {
	tests := []struct {
		name  string
		query string
		path  string
		want  int
	}{
		{name: "分隔符文件名 子串命中", query: "架构设计", path: `E:\docs\01-架构设计方案.md`, want: 2},
		{name: "全角/半角空格分词 全命中", query: "架构 设计", path: `E:\docs\01-架构设计方案.md`, want: 2},
		{name: "单词全命中", query: "方案", path: `E:\docs\01-架构设计方案.md`, want: 2},
		{name: "部分 token 命中", query: "架构 支付", path: `E:\docs\01-架构设计方案.md`, want: 1},
		{name: "未命中", query: "审计", path: `E:\docs\01-架构设计方案.md`, want: 0},
		{name: "完整文件名带扩展名", query: "01-架构设计方案.md", path: `E:\docs\01-架构设计方案.md`, want: 2},
		{name: "大小写不敏感", query: "README", path: `E:\docs\readme.MD`, want: 2},
		{name: "C++ 精确命中", query: "C++", path: `E:\docs\C++实战指南.md`, want: 2},
		{name: "C# 精确命中", query: "C#", path: `E:\docs\C#高级编程.pdf`, want: 2},
		{name: "C# 不误伤 C++ 文件", query: "C#", path: `E:\docs\C++实战指南.md`, want: 0},
		{name: "C++ 不误伤 C# 文件", query: "C++", path: `E:\docs\C#高级编程.pdf`, want: 0},
		{name: "空查询", query: "", path: `E:\docs\a.md`, want: 0},
		{name: "空路径", query: "架构", path: "", want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := FilenameTier(tt.query, tt.path); got != tt.want {
				t.Fatalf("FilenameTier(%q, %q)=%d, want %d", tt.query, tt.path, got, tt.want)
			}
		})
	}
}

// TestSortByFilenameTier 档位前置：仅把命中者前移，档位内保持原有（分数）顺序。
func TestSortByFilenameTier(t *testing.T) {
	files := []model.FileInfo{
		{Path: `E:\docs\审计报告.md`},      // tier 0，原序 1
		{Path: `E:\docs\06-支付设计.md`},   // tier 1（仅"设计"命中）
		{Path: `E:\docs\01-架构设计方案.md`}, // tier 2
		{Path: `E:\docs\02-架构设计说明.md`}, // tier 2
	}
	SortByFilenameTier(files, "架构 设计")

	want := []string{
		`E:\docs\01-架构设计方案.md`,
		`E:\docs\02-架构设计说明.md`,
		`E:\docs\06-支付设计.md`,
		`E:\docs\审计报告.md`,
	}
	for i := range want {
		if files[i].Path != want[i] {
			t.Fatalf("第 %d 位=%q, want %q (全部结果: %+v)", i, files[i].Path, want[i], files)
		}
	}
}

// TestSortByWeightTierFirst 权重排序也必须先比档位：文件名命中者不能被扩展名/时效因子反超。
func TestSortByWeightTierFirst(t *testing.T) {
	r := NewRanker(nil)
	files := []model.FileInfo{
		// 高权重候选：docx 扩展名 + 极短文件名（query 占比 > 0.8）+ 刚修改
		{Path: `E:\docs\ab.docx`, Name: "ab.docx", Extension: ".docx"},
		// 文件名命中 query 但扩展名/文件名长度都不占优
		{Path: `E:\docs\01-架构设计方案.md`, Name: "01-架构设计方案.md", Extension: ".md"},
	}
	r.SortByWeight(files, "架构设计")
	if files[0].Path != `E:\docs\01-架构设计方案.md` {
		t.Fatalf("文件名命中者应排第一, got %q", files[0].Path)
	}
}
