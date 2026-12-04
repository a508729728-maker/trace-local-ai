package search

import "testing"

// TestClassifyQueryKind 查询类型分类必须与精确编号路由、短查询路由口径一致。
func TestClassifyQueryKind(t *testing.T) {
	cases := []struct {
		query string
		want  QueryKind
	}{
		{"14-007-00387", QueryKindExactCode},
		{"P200", QueryKindExactCode},
		{"电池", QueryKindShort},
		{"电池均衡仪怎么校准才不会报错", QueryKindLong},
		{"", QueryKindShort},
	}
	for _, tc := range cases {
		if got := ClassifyQueryKind(tc.query); got != tc.want {
			t.Errorf("ClassifyQueryKind(%q)=%q, want %q", tc.query, got, tc.want)
		}
	}
}
