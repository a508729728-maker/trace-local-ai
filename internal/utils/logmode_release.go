//go:build !devlog

package utils

// DevLogEnabled 开发诊断日志开关（正式交付版默认构建）。
// 测试版通过 `go build -tags devlog` 置为 true（见 logmode_dev.go）。
const DevLogEnabled = false
