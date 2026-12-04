package main

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/cespare/xxhash/v2"
	"github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/sys/windows"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// ==================== 单实例优雅退出（4-2） ====================
// 旧实例启动时监听命名管道，新实例检测到旧实例存活后向管道发送退出通知，
// 旧实例收到通知后走 Wails 正常退出流程（触发 OnShutdown 完整清理），
// 不再直接强杀进程，避免数据/索引中断。
// 兜底：新实例等待超时后仍未退出，才退回强杀。

// externalExitRequested 标记退出由外部（新实例）请求触发，
// 使 OnBeforeClose 跳过关闭行为询问直接放行。
var externalExitRequested atomic.Bool

// instancePipeName 生成单实例退出通知管道名
// 基于数据目录 hash，避免多用户/多副本数据目录冲突导致误通知。
func instancePipeName() string {
	dataDir := utils.GetDataDirectory()
	return fmt.Sprintf(`\\.\pipe\hechugui-xunji-%x`, xxhash.Sum64String(dataDir))
}

// instanceActivatePipeName 生成「唤起已有窗口」通知管道名。
// 单独一条管道：老版本只监听退出管道，新实例唤醒失败时可安全回退到退出流程，
// 不会把 "activate" 消息发给不认识它的旧进程。
func instanceActivatePipeName() string {
	dataDir := utils.GetDataDirectory()
	return fmt.Sprintf(`\\.\pipe\hechugui-xunji-%x-activate`, xxhash.Sum64String(dataDir))
}

// exitRequestMessage 管道内传输的退出请求消息
const exitRequestMessage = "exit"

// activateRequestMessage 管道内传输的「唤起窗口」消息
const activateRequestMessage = "activate"

// startExitListener 后台监听退出通知管道（在 OnStartup 中启动）
// 收到 "exit" 消息后设置外部退出标志并调用 Wails Quit，走正常关闭流程。
func startExitListener(ctx context.Context) {
	go servePipe(instancePipeName(), func(msg string) bool {
		if msg != exitRequestMessage {
			return false
		}
		externalExitRequested.Store(true)
		runtime.Quit(ctx)
		return true
	})
}

// startActivateListener 后台监听「唤起窗口」通知管道（在 OnStartup 中启动）。
// 二次双击启动时由新进程发送 activate，本实例还原并显示窗口，新进程立即退出，
// 避免「杀旧实例 + 重新启动」带来的 5~7 秒等待。
func startActivateListener(ctx context.Context, onActivate func()) {
	go servePipe(instanceActivatePipeName(), func(msg string) bool {
		if msg == activateRequestMessage && onActivate != nil {
			onActivate()
		}
		return false
	})
}

// servePipe 在指定命名管道上循环接收消息；handle 返回 true 时结束监听。
// 单实例信号量 1：同一时刻只允许一个客户端连接，处理完继续下一轮。
func servePipe(name string, handle func(msg string) bool) {
	namePtr, _ := windows.UTF16PtrFromString(name)
	for {
		pipe, err := windows.CreateNamedPipe(
			namePtr,
			windows.PIPE_ACCESS_DUPLEX,
			windows.PIPE_TYPE_MESSAGE|windows.PIPE_READMODE_MESSAGE|windows.PIPE_WAIT,
			1,
			256, 256,
			0,
			nil,
		)
		if err != nil {
			time.Sleep(time.Second)
			continue
		}

		err = windows.ConnectNamedPipe(pipe, nil)
		if err != nil && err != windows.ERROR_PIPE_CONNECTED {
			windows.CloseHandle(pipe)
			time.Sleep(time.Millisecond * 100)
			continue
		}

		var buf [16]byte
		var n uint32
		_ = windows.ReadFile(pipe, buf[:], &n, nil)
		windows.DisconnectNamedPipe(pipe)
		windows.CloseHandle(pipe)

		if n > 0 && handle(string(buf[:n])) {
			return
		}
	}
}

// notifyOldInstanceExit 向旧实例发送优雅退出通知，返回是否成功送达
// 旧实例未运行（无监听）或管道不可达时返回 false，由调用方决定是否强杀。
func notifyOldInstanceExit() bool {
	return writePipeMessage(instancePipeName(), exitRequestMessage)
}

// notifyOldInstanceActivate 向旧实例发送「唤起窗口」通知，返回是否成功送达。
// 旧版本没有该管道 → 立即返回 false，调用方回退到退出流程。
func notifyOldInstanceActivate() bool {
	return writePipeMessage(instanceActivatePipeName(), activateRequestMessage)
}

// writePipeMessage 向指定命名管道写入一条消息
func writePipeMessage(name, message string) bool {
	namePtr, _ := windows.UTF16PtrFromString(name)
	handle, err := windows.CreateFile(
		namePtr,
		windows.GENERIC_WRITE,
		0,
		nil,
		windows.OPEN_EXISTING,
		0,
		0,
	)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(handle)

	var written uint32
	err = windows.WriteFile(handle, []byte(message), &written, nil)
	return err == nil && written == uint32(len(message))
}

// waitForOldInstanceExit 等待旧实例退出，最长 wait 时长
func waitForOldInstanceExit(pid int, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if !utils.IsProcessAlive(pid) {
			return true
		}
		time.Sleep(150 * time.Millisecond)
	}
	return !utils.IsProcessAlive(pid)
}
