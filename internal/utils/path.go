package utils

import (
	"path/filepath"
	"strings"
)

// GetDriveLetter 获取驱动器字母
func GetDriveLetter(path string) string {
	// 对于 Windows 路径，返回驱动器字母
	if len(path) >= 2 && path[1] == ':' {
		return strings.ToUpper(path[:2])
	}
	return ""
}

// GetFileName 获取文件名
func GetFileName(path string) string {
	return filepath.Base(path)
}
