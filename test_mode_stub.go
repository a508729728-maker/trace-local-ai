//go:build !devlog

package main

import "fmt"

// runTestMode 正式版桩：--test 索引压测模式会删除本地数据库，仅在 devlog
// 诊断构建中编译进二进制，正式版传入 --test 时直接拒绝，避免误触删库。
func runTestMode() {
	fmt.Println("测试模式仅在诊断构建（-tags devlog）中可用，正式版已禁用。")
}
