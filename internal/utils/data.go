package utils

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32DLL                  = windows.NewLazySystemDLL("kernel32.dll")
	procCreateToolhelp32Snapshot = kernel32DLL.NewProc("CreateToolhelp32Snapshot")
	procProcess32First           = kernel32DLL.NewProc("Process32FirstW")
	procProcess32Next            = kernel32DLL.NewProc("Process32NextW")
	procOpenProcess              = kernel32DLL.NewProc("OpenProcess")
	procTerminateProcess         = kernel32DLL.NewProc("TerminateProcess")
	procCloseHandle              = kernel32DLL.NewProc("CloseHandle")
)

const (
	th32csSnapProcess = 0x00000002
	processTerminate  = 0x0001
)

type processEntry32 struct {
	Size              uint32
	CntUsage          uint32
	ProcessID         uint32
	DefaultHeapID     uintptr
	ModuleID          uint32
	CntThreads        uint32
	ParentProcessID   uint32
	PriorityClassBase int32
	Flags             uint32
	ExeFile           [260]uint16
}

// isMSIXPackage 检测当前是否运行在 MSIX 打包环境中
// 判断依据：可执行文件路径是否位于 "WindowsApps" 目录下
func isMSIXPackage() bool {
	execPath, err := os.Executable()
	if err != nil {
		return false
	}
	absPath, err := filepath.Abs(execPath)
	if err != nil {
		return false
	}
	return strings.Contains(absPath, "\\WindowsApps\\")
}

// GetAppDataRoot 获取应用数据根目录（MSIX 安全 → portable 原始路径）
// MSIX 环境下应用目录只读，所有可写数据须放在 %LOCALAPPDATA%\hechugui-xunji\
// 便携版环境下保持原有行为（exe 所在目录）
func GetAppDataRoot() string {
	if isMSIXPackage() {
		localAppData := os.Getenv("LOCALAPPDATA")
		if localAppData == "" {
			localAppData = filepath.Join(os.Getenv("USERPROFILE"), "AppData", "Local")
		}
		return filepath.Join(localAppData, "hechugui-xunji")
	}

	execPath, err := os.Executable()
	if err != nil {
		wd, _ := os.Getwd()
		return wd
	}
	return filepath.Dir(execPath)
}

// GetDataDirectory 获取固定数据目录
func GetDataDirectory() string {
	return filepath.Join(GetAppDataRoot(), "data")
}

// GetOldDataDirectories 获取旧的可能数据目录（用于迁移）
func GetOldDataDirectories() []string {
	currentDir, _ := os.Getwd()
	return []string{
		filepath.Join(currentDir, "data"),
		filepath.Join(currentDir, ".data"),
		filepath.Join(os.Getenv("APPDATA"), "hechugui-xunji", "data"),
	}
}

var killChildOnce sync.Once

// KillChildWebView2Processes 清理 WebView2 子进程
// 通过 Windows API 遍历进程树，终止当前进程的所有 msedgewebview2.exe 子进程
func KillChildWebView2Processes() error {
	killChildOnce.Do(func() {
		killWebView2Processes()
	})
	return nil
}

func killWebView2Processes() {
	currentPID := uint32(os.Getpid())

	snapshot, _, _ := procCreateToolhelp32Snapshot.Call(th32csSnapProcess, 0)
	if snapshot == 0 || snapshot == uintptr(windows.InvalidHandle) {
		return
	}
	defer procCloseHandle.Call(snapshot)

	var pe32 processEntry32
	pe32.Size = uint32(unsafe.Sizeof(pe32))

	ret, _, _ := procProcess32First.Call(snapshot, uintptr(unsafe.Pointer(&pe32)))
	if ret == 0 {
		return
	}

	var childPIDs []uint32

	for {
		exeName := syscall.UTF16ToString(pe32.ExeFile[:])
		if pe32.ParentProcessID == currentPID && exeName == "msedgewebview2.exe" {
			childPIDs = append(childPIDs, pe32.ProcessID)
		}

		pe32.Size = uint32(unsafe.Sizeof(pe32))
		ret, _, _ = procProcess32Next.Call(snapshot, uintptr(unsafe.Pointer(&pe32)))
		if ret == 0 {
			break
		}
	}

	for _, pid := range childPIDs {
		hProcess, _, _ := procOpenProcess.Call(processTerminate, 0, uintptr(pid))
		if hProcess != 0 {
			procTerminateProcess.Call(hProcess, 0)
			procCloseHandle.Call(hProcess)
		}
	}

	cmd := exec.Command("taskkill", "/F", "/IM", "msedgewebview2.exe")
	cmd.SysProcAttr = HiddenSysProcAttr()
	cmd.Run()
}

// IsProcessAlive 检查指定 PID 的进程是否存活
func IsProcessAlive(pid int) bool {
	hProcess, _, _ := procOpenProcess.Call(0x1000 /* PROCESS_QUERY_LIMITED_INFORMATION */, 0, uintptr(pid))
	if hProcess == 0 {
		return false
	}
	procCloseHandle.Call(hProcess)
	return true
}

// TerminateProcessByPID 通过 Windows API 强制终止指定 PID 的进程
func TerminateProcessByPID(pid int) error {
	if pid <= 0 {
		return nil
	}
	hProcess, _, _ := procOpenProcess.Call(processTerminate|0x1000, 0, uintptr(pid))
	if hProcess == 0 {
		return nil // 进程已不存在
	}
	defer procCloseHandle.Call(hProcess)

	_, _, _ = procTerminateProcess.Call(hProcess, 1)
	return nil
}
