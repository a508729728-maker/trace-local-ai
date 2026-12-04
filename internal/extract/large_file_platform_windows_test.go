//go:build windows

package extract

// Windows 进程内存/IO 采样（P0 §4 验收：峰值 RSS < 1.5GB、media 零解压）。
// 只用 kernel32 的两个只读查询，不引入额外依赖。

import (
	"syscall"
	"unsafe"
)

// processMemoryCounters 对应 PROCESS_MEMORY_COUNTERS。
type processMemoryCounters struct {
	CB                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

// processIOCounters 对应 IO_COUNTERS。
type processIOCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

var (
	kernel32DLL              = syscall.NewLazyDLL("kernel32.dll")
	procGetProcessMemoryInfo = kernel32DLL.NewProc("K32GetProcessMemoryInfo")
	procGetProcessIOInfo     = kernel32DLL.NewProc("GetProcessIoCounters")
)

// peakWorkingSetBytes 当前进程峰值工作集（字节）；查询失败返回 0。
func peakWorkingSetBytes() uint64 {
	var c processMemoryCounters
	c.CB = uint32(unsafe.Sizeof(c))
	r, _, _ := procGetProcessMemoryInfo.Call(
		currentProcessHandle(),
		uintptr(unsafe.Pointer(&c)),
		uintptr(c.CB),
	)
	if r == 0 {
		return 0
	}
	return uint64(c.PeakWorkingSetSize)
}

// processIOReadBytes 进程累计读入字节数（含文件读取），用于验证 media 未被解压；查询失败返回 0。
func processIOReadBytes() uint64 {
	var c processIOCounters
	r, _, _ := procGetProcessIOInfo.Call(currentProcessHandle(), uintptr(unsafe.Pointer(&c)))
	if r == 0 {
		return 0
	}
	return c.ReadTransferCount
}

// currentProcessHandle 当前进程伪句柄（取不到返回 0）。
func currentProcessHandle() uintptr {
	h, err := syscall.GetCurrentProcess()
	if err != nil {
		return 0
	}
	return uintptr(h)
}
