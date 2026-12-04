//go:build devlog

package main

import (
	"fmt"
	"os"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/kernel"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// runTestMode 命令行索引性能测试模式（go run . --test）
func runTestMode() {
	fmt.Println("=== 索引性能测试模式 ===")
	fmt.Printf("目标: 150万文件在70秒内完成 (≈%.0f文件/秒)\n\n", 1500000.0/70.0)

	// 删除旧数据库，确保从头开始
	os.RemoveAll("data/pebble.db")
	fmt.Println("已清理旧数据库")

	// 初始化内核
	k := kernel.NewKernel()
	if err := k.Initialize(); err != nil {
		fmt.Printf("❌ 内核初始化失败: %v\n", err)
		return
	}
	defer k.Shutdown()

	// 获取索引服务
	indexSvc := k.GetIndexService()
	if indexSvc == nil {
		fmt.Println("❌ 索引服务未初始化")
		return
	}

	// 开始计时
	start := time.Now()

	// 执行索引
	req := &model.IndexRequest{
		Scope:      "all",
		Strategy:   "parallel",
		Timeout:    600, // 10分钟
		Foreground: true, // 测试模式为前台任务，跳过节奏节流
	}

	fmt.Println("开始索引...")
	result, err := indexSvc.ExecuteIndex(req)
	if err != nil {
		fmt.Printf("❌ 索引执行失败: %v\n", err)
		return
	}

	// 计算耗时
	elapsed := time.Since(start)

	// 输出结果
	fmt.Println()
	fmt.Println("=== 测试结果 ===")
	fmt.Printf("索引文件数: %d\n", result.IndexedFiles)
	fmt.Printf("耗时: %v\n", elapsed)

	if result.IndexedFiles > 0 {
		speed := float64(result.IndexedFiles) / elapsed.Seconds()
		fmt.Printf("处理速度: %.0f 文件/秒\n", speed)

		targetSpeed := 1500000.0 / 70.0 // ≈21400文件/秒
		if speed >= targetSpeed*0.9 {
			fmt.Printf("✅ 性能达标! (当前: %.0f文件/秒, 目标: %.0f文件/秒)\n", speed, targetSpeed)
		} else if speed >= targetSpeed*0.7 {
			fmt.Printf("⚠️  性能接近目标 (当前: %.0f文件/秒, 目标: %.0f文件/秒)\n", speed, targetSpeed)
		} else {
			fmt.Printf("❌ 性能未达标 (当前: %.0f文件/秒, 目标: %.0f文件/秒)\n", speed, targetSpeed)
		}
	}

	if result.Success {
		fmt.Println("\n✅ 索引完成!")
	} else {
		fmt.Printf("\n❌ 索引失败: %s\n", result.ErrorMessage)
	}
}
