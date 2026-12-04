package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// getLockFilePath 返回锁文件路径（放在数据目录下）
func getLockFilePath() string {
	dataDir := utils.GetDataDirectory()
	return filepath.Join(dataDir, ".app.lock")
}

// ensureSingleInstance 确保单实例运行（4-2 优雅退出版 + 窗口唤起）：
//  1. 如果锁文件存在且对应进程存活 → 优先发送「唤起窗口」通知并让本进程直接退出
//     （毫秒级，不再杀掉旧实例重启，避免二次双击等 5~7 秒）；
//  2. 旧实例不支持唤起（老版本无 activate 管道 / 监听未就绪）→ 退回原流程：
//     请求优雅退出，超时未退出（旧版本未实现管道监听）再强杀兜底，然后继续；
//  3. 如果锁文件不存在或对应进程已死 → 写入当前 PID 后继续。
//
// 返回值 handedOff=true 表示已有实例被唤起，本进程应立即退出，
// 且不得写/删锁文件（锁仍归旧实例所有）。
func ensureSingleInstance(lockPath string) (handedOff bool, err error) {
	// 确保目录存在
	dir := filepath.Dir(lockPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return false, fmt.Errorf("create lock dir: %w", err)
	}

	// 读取旧锁文件
	oldPIDStr, err := os.ReadFile(lockPath)
	if err == nil && len(oldPIDStr) > 0 {
		oldPID, parseErr := strconv.ParseInt(string(oldPIDStr), 10, 64)
		if parseErr == nil && oldPID > 0 {
			// 检查旧进程是否还活着
			if utils.IsProcessAlive(int(oldPID)) {
				println("[LockFile] Previous instance still running (PID:", string(oldPIDStr), "), trying to activate it...")
				// 优先唤起已有窗口。等待窗口短暂重试：旧实例可能刚启动、监听尚未就绪。
				if waitAndNotifyActivate(int(oldPID), 1500*time.Millisecond) {
					println("[LockFile] Previous instance activated, exiting current process")
					return true, nil
				}
				println("[LockFile] Activate unavailable, requesting graceful exit...")
				// 退回：通知优雅退出（旧实例监听管道后自行走 OnShutdown 清理）
				if notifyOldInstanceExit() {
					println("[LockFile] Exit notification sent, waiting for graceful shutdown...")
					if waitForOldInstanceExit(int(oldPID), 5*time.Second) {
						println("[LockFile] Previous instance exited gracefully")
					} else {
						println("[LockFile] Graceful exit timed out, force terminating previous instance...")
						utils.TerminateProcessByPID(int(oldPID))
						time.Sleep(500 * time.Millisecond) // 给旧进程时间退出
					}
				} else {
					// 旧实例可能未实现管道监听（老版本）→ 直接强杀兜底
					println("[LockFile] Exit notification unavailable, force terminating previous instance...")
					utils.TerminateProcessByPID(int(oldPID))
					time.Sleep(500 * time.Millisecond)
				}
			} else {
				println("[LockFile] Stale lock file found (PID", string(oldPIDStr), "not alive), cleaning up")
			}
		}
	}

	// 写入当前 PID
	currentPID := strconv.Itoa(os.Getpid())
	if err := os.WriteFile(lockPath, []byte(currentPID), 0644); err != nil {
		return false, fmt.Errorf("write lock file: %w", err)
	}

	println("[LockFile] Lock acquired, PID:", currentPID)
	return false, nil
}

// waitAndNotifyActivate 在 wait 时间内重试向旧实例发送「唤起窗口」通知。
// 旧实例刚启动时 activate 管道可能尚未创建，短暂重试避免误判为「不支持唤起」
// 而退回杀掉旧实例重启；进程已退出或始终无法送达则返回 false。
func waitAndNotifyActivate(pid int, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for {
		if !utils.IsProcessAlive(pid) {
			return false
		}
		if notifyOldInstanceActivate() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(150 * time.Millisecond)
	}
}

// removeLockFile 删除锁文件
func removeLockFile(lockPath string) {
	os.Remove(lockPath)
	println("[LockFile] Lock released")
}
