package utils

import "testing"

// TestClampProcessMemoryLimitMB 表驱动校验软上限推导（P4）：
// 宿主可用内存跨度极大，软上限必须落在 [1024MB, 8192MB]，
// 小内存机被下限兜底（否则存活堆高于软上限 → GC 持续空转/抖动）。
func TestClampProcessMemoryLimitMB(t *testing.T) {
	tests := []struct {
		name        string
		availableMB int64
		wantLimitMB int64
		wantClamped bool
	}{
		{name: "极小内存 512MB 兜底到下限", availableMB: 512, wantLimitMB: 1024, wantClamped: true},
		{name: "1.5G 可用 按 70% 正常推导", availableMB: 1536, wantLimitMB: 1075, wantClamped: false},
		{name: "8G 可用 按 70% 正常推导", availableMB: 8192, wantLimitMB: 5734, wantClamped: false},
		{name: "16G 可用 受上限夹取", availableMB: 16384, wantLimitMB: 8192, wantClamped: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotLimit, gotClamped := clampProcessMemoryLimitMB(tt.availableMB)
			if gotLimit != tt.wantLimitMB {
				t.Fatalf("limit=%dMB, want %dMB", gotLimit, tt.wantLimitMB)
			}
			if gotClamped != tt.wantClamped {
				t.Fatalf("clamped=%v, want %v", gotClamped, tt.wantClamped)
			}
		})
	}
}

// TestRecommendProcessMemoryLimitMBRealHost 真实宿主机读取路径：仅校验不变量。
func TestRecommendProcessMemoryLimitMBRealHost(t *testing.T) {
	limitMB, availableMB, _ := RecommendProcessMemoryLimitMB()
	if availableMB <= 0 {
		t.Fatalf("available memory should be positive, got %dMB", availableMB)
	}
	if limitMB < processMemoryFloorMB || limitMB > processMemoryCeilMB {
		t.Fatalf("limit %dMB out of range [%d, %d]", limitMB, processMemoryFloorMB, processMemoryCeilMB)
	}
}
