//go:build !localimport

package plugin

// LocalImportEnabled 本地插件导入功能开关（正式版构建默认关闭）。
// 对应 `-tags localimport` 的测试版构建见 feature_localimport.go。
// 注意：方法 InstallFromLocalZip 始终编译进程序（保证前端绑定一致），
// 正式版由本开关返回友好错误并让前端隐藏入口。
const LocalImportEnabled = false
