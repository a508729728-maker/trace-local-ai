package utils

// 进程内存软上限推导（P4 内存治理）
//
// 为什么不在插件 main 里写死 debug.SetMemoryLimit(1536 << 20)：
//   - SetMemoryLimit 是「软上限」：Go 为守住上限会更积极 GC，但存活堆若长期高于
//     上限，GC 会持续空转（抖动）——CPU 打满，吞吐反而更低。
//   - 宿主可用内存跨度极大（1.5G ~ 32G）。固定值在低配机上就是抖动源，
//     在高配机上又几乎没有约束意义。
//
// 因此按「当前可用内存 × 70%」自适应，并夹在 [1024MB, 8192MB]：
//   - 下限 1024MB：低于该值时宁可让 OS 多管一层，也不把软上限压到存活堆以下
//     制造 GC 抖动（用户明确要求：宿主内存很小时不能因软上限过低而频繁 GC）；
//   - 上限 8192MB：插件（LanceDB 建索引 2GB 预判 + ONNX 会话 + Go 堆）正常工作集
//     远低于此，设更大没有收益。

const (
	// processMemoryFloorMB 软上限下限（MB）：低于此值不再下探，避免 GC 抖动
	processMemoryFloorMB = 1024
	// processMemoryCeilMB 软上限上限（MB）：超过此值不再抬升
	processMemoryCeilMB = 8192
	// processMemoryAllocPercent 分配给插件的可用内存比例（与 ResourcePolicy 的
	// AllocatePercent 同口径：预留 30% 给系统与其它进程）
	processMemoryAllocPercent = 70
)

// RecommendProcessMemoryLimitMB 按宿主当前可用内存推荐 Go 运行时堆软上限。
// 返回：
//   limitMB      建议上限（MB）
//   availableMB  当前可用物理内存（MB，读取失败时由 getSystemAvailableMemoryMB 回退）
//   clamped      是否被下限抬高（true 表示宿主可用内存偏小，已按下限兜底）
func RecommendProcessMemoryLimitMB() (limitMB int64, availableMB int64, clamped bool) {
	availableMB = int64(getSystemAvailableMemoryMB())
	limitMB, clamped = clampProcessMemoryLimitMB(availableMB)
	return limitMB, availableMB, clamped
}

// clampProcessMemoryLimitMB 由可用内存推导软上限（纯函数，便于表驱动测试）。
func clampProcessMemoryLimitMB(availableMB int64) (limitMB int64, clamped bool) {
	limitMB = availableMB * processMemoryAllocPercent / 100
	if limitMB < processMemoryFloorMB {
		limitMB = processMemoryFloorMB
		clamped = true
	}
	if limitMB > processMemoryCeilMB {
		limitMB = processMemoryCeilMB
	}
	return limitMB, clamped
}
