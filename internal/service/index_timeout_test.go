package service

import "testing"

// BIZ-011：索引超时必须收敛到安全区间——0 沿用默认 3600，负数不得立即取消，超大值不得长期占用。
func TestNormalizeIndexTimeout(t *testing.T) {
	cases := map[int]int{
		-100:    1,
		-1:      1,
		0:       3600,
		1:       1,
		1800:    1800,
		3600:    3600,
		99999:   3600,
		1 << 30: 3600,
	}
	for in, want := range cases {
		if got := normalizeIndexTimeout(in); got != want {
			t.Errorf("normalizeIndexTimeout(%d) = %d, want %d", in, got, want)
		}
	}
}
