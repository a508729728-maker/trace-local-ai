//go:build windows

package utils

import (
	"fmt"
	"runtime"
	"strings"
	"time"

	"golang.org/x/sys/windows/registry"
)

// InstallType 返回当前安装方式（MSIX 打包 / 便携版）
func InstallType() string {
	if isMSIXPackage() {
		return "msix"
	}
	return "portable"
}

// CollectSysInfo 采集当前环境信息（Windows：从注册表读取系统名称与版本）。
// 采集失败时静默降级为基础字段，绝不因环境采集阻塞日志上报。
func CollectSysInfo() SysInfo {
	info := SysInfo{
		OS:          "Windows",
		Arch:        runtime.GOARCH,
		Runtime:     runtime.Version(),
		Timezone:    time.Now().Location().String(),
		InstallType: InstallType(),
	}

	k, err := registry.OpenKey(registry.LOCAL_MACHINE,
		`SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE)
	if err != nil {
		return info
	}
	defer k.Close()

	if product, _, err := k.GetStringValue("ProductName"); err == nil && strings.TrimSpace(product) != "" {
		info.OS = product
	}
	display, _, _ := k.GetStringValue("DisplayVersion") // Win11: 23H2；旧版可能缺失
	build, _, _ := k.GetStringValue("CurrentBuild")     // 如 22631
	ubr, _, _ := k.GetIntegerValue("UBR")               // 修订号

	switch {
	case display != "" && build != "":
		info.OSVersion = fmt.Sprintf("%s (Build %s.%d)", display, build, ubr)
	case build != "":
		info.OSVersion = fmt.Sprintf("Build %s.%d", build, ubr)
	}
	return info
}
