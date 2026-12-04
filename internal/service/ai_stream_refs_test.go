package service

import (
	"context"
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// TestSanitizeAnswerCitations 正文编号必须与 refs 的 Index 一一对应，
// 越界/不存在的编号要剥离，合法编号保留原样。
func TestSanitizeAnswerCitations(t *testing.T) {
	refs := []model.Reference{
		{Index: 0, SourceFile: "/tmp/a.md"},
		{Index: 1, SourceFile: "/tmp/b.md"},
	}

	cases := []struct {
		name   string
		answer string
		want   string
	}{
		{"合法编号保留", "见 [来源1] 与 [来源2]", "见 [来源1] 与 [来源2]"},
		{"越界编号剥离", "旧轮回答 [来源7][来源8]，本轮 [来源1]", "旧轮回答 ，本轮 [来源1]"},
		{"无 refs 时全部剥离", "只有 [来源3]", "只有 "},
		{"裸编号越界剥离", "结论 [1] 与 [3]", "结论 [1] 与 "},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := refs
			if tc.name == "无 refs 时全部剥离" {
				input = nil
			}
			if got := sanitizeAnswerCitations(tc.answer, input); got != tc.want {
				t.Fatalf("清理结果不符：want %q, got %q", tc.want, got)
			}
		})
	}
}

// TestTurnCitationsAppend 多轮检索只增不覆盖，且每轮返回的映射指向全局递增编号。
func TestTurnCitationsAppend(t *testing.T) {
	svc := &AIService{}
	ctx := withTurnCitations(context.Background())

	m1 := svc.submitTurnRefs(ctx, []model.Reference{{SourceFile: "/tmp/a.md"}}, 0.8)
	m2 := svc.submitTurnRefs(ctx, []model.Reference{{SourceFile: "/tmp/b.md"}, {SourceFile: "/tmp/c.md"}}, 0.6)

	if len(m1) != 1 || m1[0] != 1 || len(m2) != 2 || m2[0] != 2 || m2[1] != 3 {
		t.Fatalf("轮次映射不符：want [1]/[2 3], got %v/%v", m1, m2)
	}
	refs, conf := svc.finalTurnRefs(ctx)
	if len(refs) != 3 {
		t.Fatalf("引用应累计 3 条，got %d", len(refs))
	}
	for i, r := range refs {
		if r.Index != i {
			t.Errorf("第 %d 条 Index 应为 %d，got %d", i, i, r.Index)
		}
	}
	if conf <= 0 || conf > 1 {
		t.Errorf("累计置信度应在 (0,1] 内，got %f", conf)
	}
}

// TestTurnCitationsDedup 跨轮重复文件（忽略大小写与首尾空白）复用旧编号，不重复追加；
// 全部重复的轮次不参与置信度累计。
func TestTurnCitationsDedup(t *testing.T) {
	svc := &AIService{}
	ctx := withTurnCitations(context.Background())

	svc.submitTurnRefs(ctx, []model.Reference{{SourceFile: "/tmp/a.md"}, {SourceFile: "/tmp/b.md"}}, 0.8)
	m2 := svc.submitTurnRefs(ctx, []model.Reference{{SourceFile: " /tmp/b.md "}, {SourceFile: "/TMP/c.md"}}, 0.6)
	if len(m2) != 2 || m2[0] != 2 || m2[1] != 3 {
		t.Fatalf("重复文件应复用旧编号：want [2 3], got %v", m2)
	}
	refs, conf := svc.finalTurnRefs(ctx)
	if len(refs) != 3 {
		t.Fatalf("去重后引用应只有 3 条，got %d (%v)", len(refs), refs)
	}
	if conf <= 0 || conf > 1 {
		t.Errorf("累计置信度应在 (0,1] 内，got %f", conf)
	}

	// 全部重复：无新增、编号全复用，置信度不再累计
	m3 := svc.submitTurnRefs(ctx, []model.Reference{{SourceFile: "/tmp/a.md"}}, 0.9)
	if len(m3) != 1 || m3[0] != 1 {
		t.Fatalf("重复读取应复用旧编号：want [1], got %v", m3)
	}
	refs3, _ := svc.finalTurnRefs(ctx)
	if len(refs3) != 3 {
		t.Fatalf("重复读取不应追加引用，got %d", len(refs3))
	}
}

// TestSelectReferences 引用下发口径：
//   - 正文有 [来源N]/[N] 标注 → 只保留被引用的条目；
//   - 正文完全未标注 → 保留本轮检索命中的素材清单（前端仍需展示「参考了哪些文件」）；
//   - 检索无命中 → 空。
func TestSelectReferences(t *testing.T) {
	refs := []model.Reference{
		{Index: 0, SourceFile: "/tmp/a.md"},
		{Index: 1, SourceFile: "/tmp/b.md"},
		{Index: 2, SourceFile: "/tmp/c.md"},
	}

	cases := []struct {
		name   string
		answer string
		want   []string
	}{
		{"检索无命中", "随便答", nil},
		{"正文标注来源1", "按资料 [来源1] 实现", []string{"/tmp/a.md"}},
		{"正文标注来源2和3", "见 [来源2] 与 [来源3]", []string{"/tmp/b.md", "/tmp/c.md"}},
		{"正文无标注时保留素材清单", "这是没有脚注的回答", []string{"/tmp/a.md", "/tmp/b.md", "/tmp/c.md"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := refs
			if len(tc.want) == 0 {
				input = nil
			}
			got := selectReferences(tc.answer, input)
			if len(got) != len(tc.want) {
				t.Fatalf("引用数量不符：want %d, got %d (%v)", len(tc.want), len(got), got)
			}
			for i, path := range tc.want {
				if got[i].SourceFile != path {
					t.Errorf("第 %d 条引用：want %s, got %s", i, path, got[i].SourceFile)
				}
			}
		})
	}
}

// TestRenumberCitedReferences 编号压缩：
//   - 正文标注 [来源1]/[来源4] → 过滤后重排为连续编号，remap[旧Index]=新Index、未保留为 -1；
//   - remapAnswerSourceLabels 按映射把正文旧标注替换为新编号（非流式后端替换口径）；
//   - 正文无标注 → 编号不变、remap 为 nil（前端无需替换）。
func TestRenumberCitedReferences(t *testing.T) {
	answer := "依据 [来源1] 和 [来源4] 说明。"
	refs := []model.Reference{
		{Index: 0, SourceFile: "/tmp/a.md"},
		{Index: 1, SourceFile: "/tmp/b.md"},
		{Index: 2, SourceFile: "/tmp/c.md"},
		{Index: 3, SourceFile: "/tmp/d.md"},
	}

	renumbered, remap := RenumberCitedReferences(answer, refs)
	if len(renumbered) != 2 || renumbered[0].Index != 0 || renumbered[1].Index != 1 {
		t.Fatalf("重排后应保留 2 条且 Index 连续：%v", renumbered)
	}
	wantRemap := []int{0, -1, -1, 1}
	if len(remap) != len(refs) {
		t.Fatalf("remap 长度应为 %d，got %d", len(refs), len(remap))
	}
	for i, w := range wantRemap {
		if remap[i] != w {
			t.Errorf("remap[%d]=%d, want %d", i, remap[i], w)
		}
	}

	if got := remapAnswerSourceLabels(answer, remap); got != "依据 [来源1] 和 [来源2] 说明。" {
		t.Fatalf("正文旧标注应替换为新编号：%q", got)
	}

	// 生产调用形态回归：调用点都是「先过滤（条数变少、Index 保留原编号出现空洞），
	// 再传入压缩」。remap 必须按最大 Index 开辟而不是按过滤后条数——否则被引大编号
	// 越界丢弃，正文残留悬空 [来源4]（悬空引用复发根因）。
	filtered := []model.Reference{
		{Index: 0, SourceFile: "/tmp/a.md"},
		{Index: 3, SourceFile: "/tmp/d.md"},
	}
	renumbered2, remap2 := RenumberCitedReferences(answer, filtered)
	if len(renumbered2) != 2 || renumbered2[0].Index != 0 || renumbered2[1].Index != 1 {
		t.Fatalf("过滤输入重排后应保留 2 条且 Index 连续：%v", renumbered2)
	}
	if len(remap2) != 4 || remap2[0] != 0 || remap2[1] != -1 || remap2[2] != -1 || remap2[3] != 1 {
		t.Fatalf("remap 应按最大 Index+1 开辟且罩住全部旧编号：got %v", remap2)
	}
	if got := remapAnswerSourceLabels(answer, remap2); got != "依据 [来源1] 和 [来源2] 说明。" {
		t.Fatalf("过滤输入下正文旧标注也应替换为新编号：%q", got)
	}

	kept, noRemap := RenumberCitedReferences("这是没有脚注的回答", refs)
	if len(kept) != len(refs) || noRemap != nil {
		t.Fatalf("正文无标注时编号应不变且 remap 为 nil：%v / %v", kept, noRemap)
	}
}
