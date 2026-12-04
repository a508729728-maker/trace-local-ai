//go:build !windows

package extract

// 非 Windows 平台不采样进程内存/IO：调用方拿到 0 后跳过对应断言。

// peakWorkingSetBytes 峰值工作集（非 Windows 不支持，返回 0）。
func peakWorkingSetBytes() uint64 { return 0 }

// processIOReadBytes 进程读入字节数（非 Windows 不支持，返回 0）。
func processIOReadBytes() uint64 { return 0 }
