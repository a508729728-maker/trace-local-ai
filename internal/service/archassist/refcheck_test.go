package archassist

import (
	"strings"
	"testing"
)

var refcheckSources = []string{
	"doc:docs/01-架构设计/a.md",
	"doc:docs/01-架构设计/b.md",
	"doc:docs/知识库/c.md",
}

// TestRefCheckRangeExpand 范围引用展开为独立单编号（用例 14，升序渲染）
func TestRefCheckRangeExpand(t *testing.T) {
	res := RefCheck("架构采用微内核 [1-3]。", refcheckSources)
	if got := res.Text; got != "架构采用微内核 [1][2][3]。" {
		t.Fatalf("text = %q", got)
	}
	if len(res.CitedIDs) != 3 || res.CitedIDs[0] != refcheckSources[0] {
		t.Fatalf("citedIDs = %v", res.CitedIDs)
	}
}

// TestRefCheckFenceAndLinkSafety 代码块/行内代码/链接内 [n] 不误伤（用例 14）
func TestRefCheckFenceAndLinkSafety(t *testing.T) {
	prose := "看代码：\n```go\nfmt.Println(\"[1]\")\n```\n行内 `arr[2]` 与 [文档](http://x/[3])，正文引用 [1]。\n"
	res := RefCheck(prose, refcheckSources)
	if !strings.Contains(res.Text, `fmt.Println("[1]")`) {
		t.Fatalf("fenced [1] must be untouched, text = %q", res.Text)
	}
	if !strings.Contains(res.Text, "`arr[2]`") {
		t.Fatalf("inline code [2] must be untouched, text = %q", res.Text)
	}
	if !strings.Contains(res.Text, "(http://x/[3])") {
		t.Fatalf("link [3] must be untouched, text = %q", res.Text)
	}
	// 正文仅引用旧 [1] → 重排后仍 [1]，其余来源剔除
	if len(res.CitedIDs) != 1 || res.CitedIDs[0] != refcheckSources[0] {
		t.Fatalf("citedIDs = %v, want only a.md", res.CitedIDs)
	}
}

// TestRefCheckReorder 按首次出现顺序重排 [1..N]（用例 8a：[n] 与列表一一对应）
func TestRefCheckReorder(t *testing.T) {
	res := RefCheck("先看 [3] 再看 [1]。", refcheckSources)
	if got := res.Text; got != "先看 [1] 再看 [2]。" {
		t.Fatalf("text = %q", got)
	}
	if len(res.CitedIDs) != 2 ||
		res.CitedIDs[0] != refcheckSources[2] || res.CitedIDs[1] != refcheckSources[0] {
		t.Fatalf("citedIDs = %v, want [c, a]", res.CitedIDs)
	}
	// 旧 [2] 未被引用 → 剔除轨迹
	joined := strings.Join(res.Changes, "\n")
	if !strings.Contains(joined, "未被正文引用") {
		t.Fatalf("changes should record uncited removal: %v", res.Changes)
	}
}

// TestRefCheckIllegalNumber 非法编号删标记保留正文（用例 9）
func TestRefCheckIllegalNumber(t *testing.T) {
	res := RefCheck("结论 [7] 如上。", refcheckSources)
	if got := res.Text; got != "结论  如上。" {
		t.Fatalf("text = %q", got)
	}
	if len(res.CitedIDs) != 0 {
		t.Fatalf("citedIDs = %v, want empty", res.CitedIDs)
	}
	joined := strings.Join(res.Changes, "\n")
	if !strings.Contains(joined, "剔除非法编号：[7]") {
		t.Fatalf("changes should record illegal removal: %v", res.Changes)
	}
}

// TestRefCheckRangeClamp 范围越界钳制到 maxN（用例 9/14）与 [3-1] 交换升序（用例 14）
func TestRefCheckRangeClamp(t *testing.T) {
	// [2-9] 越界钳制到 maxN=3 → 展开 [2,3]，重排后新编号 [1][2]
	res := RefCheck("引用 [2-9]。", refcheckSources)
	if got := res.Text; got != "引用 [1][2]。" {
		t.Fatalf("clamp text = %q", got)
	}
	if len(res.CitedIDs) != 2 {
		t.Fatalf("clamp citedIDs = %v", res.CitedIDs)
	}
	// [3-1] 交换视同 [1-3]，展开后按新编号升序渲染
	res2 := RefCheck("范围 [3-1]。", refcheckSources)
	if got := res2.Text; got != "范围 [1][2][3]。" {
		t.Fatalf("swap text = %q", got)
	}
}

// TestRefCheckGenericNormalize [Gn] 归一为（通用知识），两种标注不混用（用例 7）
func TestRefCheckGenericNormalize(t *testing.T) {
	res := RefCheck("CAP 定理 [G1]。", refcheckSources)
	if got := res.Text; got != "CAP 定理 （通用知识）。" {
		t.Fatalf("text = %q", got)
	}
	joined := strings.Join(res.Changes, "\n")
	if !strings.Contains(joined, "通用知识标记归一") {
		t.Fatalf("changes should record generic normalization: %v", res.Changes)
	}
}

// TestRefCheckAdjacentDedup 相邻重复去重，跨句重复保留
func TestRefCheckAdjacentDedup(t *testing.T) {
	res := RefCheck("要点 [1][1] 紧邻；另见 [2]。再提 [2] 跨句保留。", refcheckSources)
	if got := res.Text; got != "要点 [1] 紧邻；另见 [2]。再提 [2] 跨句保留。" {
		t.Fatalf("text = %q", got)
	}
	joined := strings.Join(res.Changes, "\n")
	if !strings.Contains(joined, "相邻重复引用去重") {
		t.Fatalf("changes should record adjacent dedup: %v", res.Changes)
	}
}

// TestRefCheckStripRefSection 剥离模型自写的文末参考来源列表段
func TestRefCheckStripRefSection(t *testing.T) {
	prose := "结论 [1]。\n\n参考文献\n[1] a.md\n[2] b.md\n"
	res := RefCheck(prose, refcheckSources)
	if strings.Contains(res.Text, "参考文献") || strings.Contains(res.Text, "b.md") {
		t.Fatalf("ref section must be stripped, text = %q", res.Text)
	}
	if !strings.HasPrefix(res.Text, "结论 [1]。") {
		t.Fatalf("text = %q", res.Text)
	}
}

// TestRefCheckCitedIDsAlignment 重排后编号与 CitedIDs 下标严格对应
func TestRefCheckCitedIDsAlignment(t *testing.T) {
	res := RefCheck("同时引用 [1] [3] [1-3]。", refcheckSources)
	// 首现顺序：旧1→新1、旧3→新2；[1-3] 展开时旧2 新分配→新3，渲染升序 [1][2][3]
	if got := res.Text; got != "同时引用 [1] [2] [1][2][3]。" {
		t.Fatalf("text = %q", got)
	}
	if len(res.CitedIDs) != 3 {
		t.Fatalf("citedIDs = %v", res.CitedIDs)
	}
	// CitedIDs 下标 i 对应新编号 [i+1]：a（旧1）、c（旧3）、b（旧2，经范围展开补位）
	want := []string{refcheckSources[0], refcheckSources[2], refcheckSources[1]}
	for i, id := range res.CitedIDs {
		if !strings.Contains(res.Text, "["+string(rune('1'+i))+"]") {
			t.Fatalf("text missing new number [%d]", i+1)
		}
		if id != want[i] {
			t.Fatalf("citedIDs[%d] = %s, want %s", i, id, want[i])
		}
	}
}
