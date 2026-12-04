package utils

// SysInfo 客户端基础环境信息（仅用于日志上报排障，不含任何个人信息）。
// 平台相关字段（OS/OSVersion/InstallType）由 sysinfo_windows.go / sysinfo_other.go 分别采集。
type SysInfo struct {
	OS          string `json:"os"`           // 系统名，如 Windows 11 Pro
	OSVersion   string `json:"os_version"`   // 版本/构建号，如 23H2 (Build 22631.3155)
	Arch        string `json:"arch"`         // CPU 架构，如 amd64 / arm64
	Runtime     string `json:"runtime"`      // 运行时版本（桌面端为 Go）
	Timezone    string `json:"timezone"`     // 时区名
	InstallType string `json:"install_type"` // 安装方式：msix / portable
}
