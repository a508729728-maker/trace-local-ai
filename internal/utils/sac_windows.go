//go:build windows

package utils

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"

	"golang.org/x/sys/windows/registry"
)

// SACState Windows 智能应用控制（Smart App Control）策略状态
type SACState int

const (
	SACOff         SACState = iota // 未启用 / 系统不支持（Win10、SAC 已关闭）
	SACEnforcement                 // 强制拦截：未签名且信誉不足的程序会被拒绝启动
	SACEvaluation                  // 评估模式：观察记录，一般不硬拦
	SACUnknown                     // 读取失败
)

// sacRegPath SAC 状态注册表位置（微软官方定义）
const (
	sacRegPath  = `SYSTEM\CurrentControlSet\Control\CI\Policy`
	sacRegValue = "VerifiedAndReputablePolicyState"
	sacFlagFile = "sac_warned.flag" // data 目录下的一次性提示标记
)

// GetSmartAppControlState 读取 SAC 策略状态。
// 注册表键不存在 = Win10 或 SAC 已关闭 → SACOff；读取出错 → SACUnknown。
func GetSmartAppControlState() SACState {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, sacRegPath, registry.QUERY_VALUE)
	if err != nil {
		return SACOff // 键不存在：不支持或已关闭
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue(sacRegValue)
	if err != nil {
		return SACUnknown
	}
	switch v {
	case 1:
		return SACEnforcement
	case 2:
		return SACEvaluation
	default:
		return SACOff
	}
}

// sacBlockErrnos SAC/WDAC 拦截进程启动时的典型 Win32 错误码
var sacBlockErrnos = map[syscall.Errno]bool{
	225: true, // ERROR_VIRUS_INFECTED：" Operation did not complete successfully ... virus might exist"
	226: true, // ERROR_VIRUS_DELETE_FAILED
}

// IsSACBlockError 判断「子进程启动失败」错误是否为智能应用控制/系统完整性策略拦截。
// 特征按可靠度排序：Win32 错误码（225/226）> NTSTATUS 0xC0000490（完整性策略违反）> 错误文本特征。
func IsSACBlockError(err error) bool {
	if err == nil {
		return false
	}
	var errno syscall.Errno
	if errors.As(err, &errno) && sacBlockErrnos[errno] {
		return true
	}
	// Start 失败时 Go 常把 CreateProcess 的 HRESULT/NTSTATUS 直接格式化进错误串
	msg := strings.ToLower(err.Error())
	for _, token := range []string{
		"0x800700e1", "0xc0000490", // HRESULT(ERROR_VIRUS_INFECTED) / STATUS_INTEGRITY_POLICY_VIOLATION
		"this app has been blocked", "app control", "智能应用控制",
	} {
		if strings.Contains(msg, token) {
			return true
		}
	}
	return false
}

// SACBlockHint 面向用户的关闭指引（中文，弹窗/错误消息共用）
func SACBlockHint() string {
	return "Windows 智能应用控制（Smart App Control）拦截了未签名程序的启动。" +
		"请前往「设置 → 隐私和安全性 → Windows 安全中心 → 应用和浏览器控制 → 智能应用控制设置」将其关闭后重试。" +
		"注意：SAC 一旦关闭将无法重新开启（微软设计如此），仅建议在信任本软件的前提下操作。"
}

// SACWarnedFlagPath 返回一次性提示标记文件路径；dataDir 为空时返回空串。
func SACWarnedFlagPath(dataDir string) string {
	if dataDir == "" {
		return ""
	}
	return fmt.Sprintf("%s\\%s", strings.TrimRight(dataDir, "\\/"), sacFlagFile)
}

// SACWarnedBefore 检查是否已经弹过 SAC 提示（标记文件存在）。
func SACWarnedBefore(dataDir string) bool {
	p := SACWarnedFlagPath(dataDir)
	if p == "" {
		return false
	}
	_, err := os.Stat(p)
	return err == nil
}

// MarkSACWarned 写入一次性提示标记；失败静默（下次启动再弹一次无伤大雅）。
func MarkSACWarned(dataDir string) {
	p := SACWarnedFlagPath(dataDir)
	if p == "" {
		return
	}
	_ = os.WriteFile(p, []byte("smart app control warning shown"), 0644)
}
