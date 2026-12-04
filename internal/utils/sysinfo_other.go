//go:build !windows

package utils

import (
	"runtime"
	"time"
)

// InstallType 返回当前安装方式（非 Windows 语义下无 MSIX，固定 portable）
func InstallType() string {
	return "portable"
}

// CollectSysInfo 采集当前环境信息（非 Windows 兜底实现）：
// 不依赖注册表，仅返回跨平台可用字段，保证交叉编译/非 Windows 环境下不报错。
func CollectSysInfo() SysInfo {
	return SysInfo{
		OS:          runtime.GOOS,
		OSVersion:   "",
		Arch:        runtime.GOARCH,
		Runtime:     runtime.Version(),
		Timezone:    time.Now().Location().String(),
		InstallType: InstallType(),
	}
}
