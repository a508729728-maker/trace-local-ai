package service

import (
	"strings"
	"testing"
)

// TestParseTagList 标签解析容错：JSON 数组/代码块包裹/分隔符切分/序号清洗/去重/上限。
func TestParseTagList(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		max  int
		want []string
	}{
		{
			name: "json_array",
			raw:  `["Go","并发","GC"]`,
			max:  10,
			want: []string{"Go", "并发", "GC"},
		},
		{
			name: "json_in_codeblock",
			raw:  "好的，结果如下：\n```json\n[\"标签1\", \"标签2\"]\n```",
			max:  10,
			want: []string{"标签1", "标签2"},
		},
		{
			name: "comma_and_newline",
			raw:  " 数据库, MySQL，迁移\n备份、索引；优化",
			max:  10,
			want: []string{"数据库", "MySQL", "迁移", "备份", "索引", "优化"},
		},
		{
			name: "numbered_markers",
			raw:  "1. 性能\n2、稳定性\n- 安全\n* 成本",
			max:  10,
			want: []string{"性能", "稳定性", "安全", "成本"},
		},
		{
			name: "dedup_and_trim_quotes",
			raw:  `["报价", "报价", "\"合同\""]`,
			max:  10,
			want: []string{"报价", "合同"},
		},
		{
			name: "max_cap",
			raw:  "a,b,c,d,e",
			max:  3,
			want: []string{"a", "b", "c"},
		},
		{
			name: "empty",
			raw:  "   ",
			max:  5,
			want: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseTagList(tc.raw, tc.max)
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("got %v, want %v", got, tc.want)
				}
			}
		})
	}
}

// TestMatchCategory 类别回配：精确/归一化/包含/越界。
func TestMatchCategory(t *testing.T) {
	candidates := []string{"工作文档", "生活记录", "Learning Notes"}

	// 精确
	if c, err := matchCategory("工作文档", candidates); err != nil || c != "工作文档" {
		t.Errorf("exact = %q,%v", c, err)
	}
	// 模型输出带标点空白 → 归一化命中
	if c, err := matchCategory(" 工作文档。\n", candidates); err != nil || c != "工作文档" {
		t.Errorf("normalized = %q,%v", c, err)
	}
	// 大小写不敏感
	if c, err := matchCategory("learning notes", candidates); err != nil || c != "Learning Notes" {
		t.Errorf("case-insensitive = %q,%v", c, err)
	}
	// 输出把候选包在一句话里 → 包含匹配兜底
	if c, err := matchCategory("类别是：生活记录（仅供参考）", candidates); err != nil || c != "生活记录" {
		t.Errorf("contains = %q,%v", c, err)
	}
	// 越界 → 明确错误（调用方不接受幻觉类别）
	if _, err := matchCategory("nonexistent", candidates); err == nil {
		t.Error("out-of-candidates output must error")
	}
	// 空输出
	if _, err := matchCategory("  ", candidates); err == nil {
		t.Error("empty output must error")
	}
}

// TestParseEmbeddingsReply 向量响应解析：成功/业务错误码/空向量/数量不匹配/坏 JSON。
func TestParseEmbeddingsReply(t *testing.T) {
	okJSON := `{"code":0,"vectors":[[1,2,3],[4,5,6]],"count":2,"dimension":3}`
	vecs, dim, err := parseEmbeddingsReply([]byte(okJSON), 2)
	if err != nil {
		t.Fatalf("ok reply: %v", err)
	}
	if dim != 3 || len(vecs) != 2 || vecs[1][2] != 6 {
		t.Errorf("parsed = dim:%d vecs:%v", dim, vecs)
	}

	// dimension 缺省由首条长度推断
	if _, d, err := parseEmbeddingsReply([]byte(`{"code":0,"vectors":[[1,2]]}`), 1); err != nil || d != 2 {
		t.Errorf("dim infer = %d,%v", d, err)
	}

	// 业务错误码
	errJSON := `{"code":30106,"message":"embedding failed","detail":"embedder not initialized"}`
	if _, _, err := parseEmbeddingsReply([]byte(errJSON), 1); err == nil ||
		!strings.Contains(err.Error(), "embedder not initialized") {
		t.Errorf("biz error: %v", err)
	}

	// 空向量
	if _, _, err := parseEmbeddingsReply([]byte(`{"code":0,"vectors":[]}`), 0); err == nil {
		t.Error("empty vectors must error")
	}

	// 数量不匹配
	if _, _, err := parseEmbeddingsReply([]byte(okJSON), 3); err == nil {
		t.Error("count mismatch must error")
	}

	// 坏 JSON
	if _, _, err := parseEmbeddingsReply([]byte("not-json"), 1); err == nil {
		t.Error("bad json must error")
	}
}
