//go:build windows

package sysload

import (
	"os"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Win32 动态入口：x/sys/windows 未封装的 API 在本文件集中声明。
var (
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	user32   = windows.NewLazySystemDLL("user32.dll")

	procGetLastInputInfo     = user32.NewProc("GetLastInputInfo")
	procGetSystemTimes       = kernel32.NewProc("GetSystemTimes")
	procGlobalMemoryStatusEx = kernel32.NewProc("GlobalMemoryStatusEx")
	procGetSystemPowerStatus = kernel32.NewProc("GetSystemPowerStatus")
	procGetTickCount64       = kernel32.NewProc("GetTickCount64")
	procOpenInputDesktop     = user32.NewProc("OpenInputDesktop")
	procIsWindowVisible      = user32.NewProc("IsWindowVisible")
	procGetWindowRect        = user32.NewProc("GetWindowRect")
	procGetSystemMetrics     = user32.NewProc("GetSystemMetrics")
)

const (
	mb                    = 1024 * 1024
	desktopReadObjects    = 0x0001
	smCXScreen            = 0
	smCYScreen            = 1
	batteryPercentUnknown = 255
	acLineOffline         = 0
)

// lastInputInfo 对应 LASTINPUTINFO。
type lastInputInfo struct {
	CbSize uint32
	DwTime uint32
}

// memoryStatusEx 对应 MEMORYSTATUSEX。
type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

// systemPowerStatus 对应 SYSTEM_POWER_STATUS。
type systemPowerStatus struct {
	ACLineStatus        uint8
	BatteryFlag         uint8
	BatteryLifePercent  uint8
	SystemStatusFlag    uint8
	BatteryLifeTime     uint32
	BatteryFullLifeTime uint32
}

// winRect 对应 RECT。
type winRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

// winReader 是 Windows 采集实现，内部保存 CPU 累计计数用于差分。
type winReader struct {
	self windows.Handle

	lastAt         time.Time
	lastIdle       uint64
	lastKernel     uint64
	lastUser       uint64
	lastProcKernel uint64
	lastProcUser   uint64
	lastSelfCPU    float64
}

func newPlatformReader() SnapshotReader {
	handle, err := windows.GetCurrentProcess()
	if err != nil {
		handle = 0
	}
	return &winReader{self: handle}
}

// Read 采集一次系统快照；任一来源失败不影响其他字段，全部失败时 Valid=false。
func (r *winReader) Read() Snapshot {
	s := Snapshot{At: time.Now(), BatteryPercent: -1}
	ok := false

	if idle, err := readIdleDuration(); err == nil {
		s.IdleDuration = idle
		ok = true
	}
	if totalMB, availMB, err := readMemoryMB(); err == nil {
		s.MemTotalMB = totalMB
		s.MemAvailableMB = availMB
		ok = true
	}
	if power, err := readPowerStatus(); err == nil {
		s.OnBattery = power.ACLineStatus == acLineOffline
		if power.BatteryLifePercent == batteryPercentUnknown {
			s.BatteryPercent = -1
		} else {
			s.BatteryPercent = int(power.BatteryLifePercent)
		}
		ok = true
	}
	if freeMB, err := readSystemDiskFreeMB(); err == nil {
		s.DiskFreeMB = freeMB
		ok = true
	}
	if cpu, err := r.sysCPU(); err == nil {
		s.SysCPU = cpu
		ok = true
	}

	s.ScreenLocked = isScreenLocked()
	s.SelfForeground, s.FullscreenApp = foregroundState()
	s.Valid = ok
	return s
}

// sysCPU 返回扣掉本进程后的整机 CPU 使用率。
func (r *winReader) sysCPU() (float64, error) {
	var idle, kernel, user windows.Filetime
	ret, _, callErr := procGetSystemTimes.Call(
		uintptr(unsafe.Pointer(&idle)),
		uintptr(unsafe.Pointer(&kernel)),
		uintptr(unsafe.Pointer(&user)),
	)
	if ret == 0 {
		return 0, callErr
	}
	var creation, exit, procKernel, procUser windows.Filetime
	if err := windows.GetProcessTimes(r.self, &creation, &exit, &procKernel, &procUser); err != nil {
		return 0, err
	}

	now := time.Now()
	idleT := filetimeToUint64(idle)
	kernelT := filetimeToUint64(kernel)
	userT := filetimeToUint64(user)
	procK := filetimeToUint64(procKernel)
	procU := filetimeToUint64(procUser)

	prevAt := r.lastAt
	r.lastAt = now
	if prevAt.IsZero() {
		r.lastIdle, r.lastKernel, r.lastUser = idleT, kernelT, userT
		r.lastProcKernel, r.lastProcUser = procK, procU
		return r.lastSelfCPU, nil
	}

	dKernel := deltaUint64(kernelT, r.lastKernel)
	dUser := deltaUint64(userT, r.lastUser)
	dIdle := deltaUint64(idleT, r.lastIdle)
	dProcK := deltaUint64(procK, r.lastProcKernel)
	dProcU := deltaUint64(procU, r.lastProcUser)
	r.lastIdle, r.lastKernel, r.lastUser = idleT, kernelT, userT
	r.lastProcKernel, r.lastProcUser = procK, procU

	wall := uint64(now.Sub(prevAt) / (100 * time.Nanosecond))
	if wall == 0 || dKernel+dUser == 0 {
		return r.lastSelfCPU, nil
	}

	// kernel 已包含 idle，故 busy = kernel + user - idle；再扣掉本进程的 kernel+user。
	busy := float64(dKernel+dUser) - float64(dIdle)
	busy -= float64(dProcK + dProcU)
	cpu := busy / (float64(wall) * float64(runtime.NumCPU()))
	if cpu < 0 {
		cpu = 0
	}
	if cpu > 1 {
		cpu = 1
	}
	r.lastSelfCPU = cpu
	return cpu, nil
}

func readIdleDuration() (time.Duration, error) {
	var info lastInputInfo
	info.CbSize = uint32(unsafe.Sizeof(info))
	ret, _, err := procGetLastInputInfo.Call(uintptr(unsafe.Pointer(&info)))
	if ret == 0 {
		return 0, err
	}
	tick, _, _ := procGetTickCount64.Call()
	if tick == 0 {
		return 0, err
	}
	// dwTime 为 32 位，按无符号差值处理 49.7 天回绕。
	elapsed := uint32(uint64(tick) - uint64(info.DwTime))
	return time.Duration(elapsed) * time.Millisecond, nil
}

func readMemoryMB() (totalMB uint64, availMB uint64, err error) {
	var status memoryStatusEx
	status.Length = uint32(unsafe.Sizeof(status))
	ret, _, callErr := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&status)))
	if ret == 0 {
		return 0, 0, callErr
	}
	return status.TotalPhys / mb, status.AvailPhys / mb, nil
}

func readPowerStatus() (systemPowerStatus, error) {
	var status systemPowerStatus
	ret, _, callErr := procGetSystemPowerStatus.Call(uintptr(unsafe.Pointer(&status)))
	if ret == 0 {
		return status, callErr
	}
	return status, nil
}

func readSystemDiskFreeMB() (uint64, error) {
	root := os.Getenv("SystemDrive")
	if root == "" {
		root = "C:"
	}
	path, err := windows.UTF16PtrFromString(root + "\\")
	if err != nil {
		return 0, err
	}
	var freeToCaller, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(path, &freeToCaller, &total, &totalFree); err != nil {
		return 0, err
	}
	return freeToCaller / mb, nil
}

// isScreenLocked 通过打开输入桌面判断锁屏：锁屏时访问被拒绝。
func isScreenLocked() bool {
	handle, _, _ := procOpenInputDesktop.Call(0, 0, desktopReadObjects)
	if handle == 0 {
		return true
	}
	_ = windows.CloseHandle(windows.Handle(handle))
	return false
}

// foregroundState 返回前台窗口是否属于本进程、是否全屏。
func foregroundState() (selfForeground bool, fullscreen bool) {
	hwnd := windows.GetForegroundWindow()
	if hwnd == 0 {
		return false, false
	}
	var pid uint32
	if _, err := windows.GetWindowThreadProcessId(hwnd, &pid); err != nil {
		return false, false
	}
	if int(pid) == os.Getpid() {
		selfForeground = true
	}
	if visible, _, _ := procIsWindowVisible.Call(uintptr(hwnd)); visible == 0 {
		return selfForeground, false
	}
	var rect winRect
	if ok, _, _ := procGetWindowRect.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&rect))); ok == 0 {
		return selfForeground, false
	}
	screenW, _, _ := procGetSystemMetrics.Call(smCXScreen)
	screenH, _, _ := procGetSystemMetrics.Call(smCYScreen)
	if screenW == 0 || screenH == 0 {
		return selfForeground, false
	}
	width := rect.Right - rect.Left
	height := rect.Bottom - rect.Top
	fullscreen = width >= int32(screenW) && height >= int32(screenH)
	return selfForeground, fullscreen
}

func filetimeToUint64(ft windows.Filetime) uint64 {
	return uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime)
}

func deltaUint64(cur, prev uint64) uint64 {
	if cur < prev {
		return 0
	}
	return cur - prev
}
