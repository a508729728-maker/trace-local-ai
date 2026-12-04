//go:build devlog

package utils

// DevLogEnabled 开发诊断日志开关（测试版构建开启，正式版关闭）。
// 通过构建标记控制：`go build -tags devlog`（测试版）→ true，日志为
// DebugLevel + logrus TextFormatter 全量诊断输出；
// 默认构建（正式交付版）→ false（见 logmode_release.go），日志为
// InfoLevel + 中文友好格式，仅保留用户可读的关键事件。
const DevLogEnabled = true
