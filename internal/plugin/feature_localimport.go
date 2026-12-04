//go:build localimport

package plugin

// LocalImportEnabled 本地插件导入功能开关（测试版构建开启，正式版关闭）。
// 通过构建标记控制：`go build -tags localimport`（测试版）→ true；
// 默认构建（正式版）→ false（见 feature_localimport_stub.go）。
const LocalImportEnabled = true
