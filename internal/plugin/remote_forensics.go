// 插件进程死亡取证机制（v0.2.25）。
//
// 背景：大库场景下插件进程曾两次静默死亡（无 panic 日志、无退出码记录、crash 日志为空），
// 无法定罪是否 OOM。根因有三个取证盲区：
//  1. 死亡时序「RPC EOF → 业务层 Stop 置 running=false」使 monitorProcess 的
//     wasRunning=false，cmd.Wait() 返回的退出码永远无人读取；
//  2. stderr 逐行转发后不保留原始尾部，Go runtime 的 "out of memory"/panic
//     输出无处可查；
//  3. 无内存采样，死亡前是否内存攀升完全空白。
//
// 本文件补齐三个盲区：Windows 退出码 NTSTATUS 翻译定罪 + 环形内存采样曲线 +
// stderr 尾部留存，进程意外退出时合成 crash 取证报告落盘插件 logs 目录。
package plugin

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	memSampleInterval   = 10 * time.Second // 内存采样周期
	memSampleCapacity   = 180              // 环形保留 180 点（30 分钟曲线）
	stderrTailCapacity  = 80               // stderr 尾部留存行数（OOM/panic 头部足够）
	crashReportCooldown = 5 * time.Second  // 防止 handleUnexpectedExit 与 monitorProcess 双写
)

// memSample 单个内存采样点
type memSample struct {
	at     time.Time
	rssMB  float64 // 工作集（物理内存占用）
	peakMB float64 // 峰值工作集
}

// pluginForensics 插件进程取证状态（每个 RemotePlugin 一份，随世代重置）
type pluginForensics struct {
	mu         sync.Mutex
	samples    []memSample // 环形内存曲线
	stderrTail []string    // stderr 原始尾部（FIFO）
	reportedAt time.Time   // 上次 crash 报告时间（防 monitorProcess/handleUnexpectedExit 双写）
}

func newPluginForensics() *pluginForensics {
	return &pluginForensics{
		samples:    make([]memSample, 0, memSampleCapacity),
		stderrTail: make([]string, 0, stderrTailCapacity),
	}
}

// reset 每个新世代（进程重启）时清空取证状态
func (f *pluginForensics) reset() {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.samples = f.samples[:0]
	f.stderrTail = f.stderrTail[:0]
	f.reportedAt = time.Time{}
}

// recordStderrLine 留存 stderr 原始行（FIFO 尾部窗口）
func (f *pluginForensics) recordStderrLine(line string) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stderrTail = append(f.stderrTail, line)
	if len(f.stderrTail) > stderrTailCapacity {
		f.stderrTail = f.stderrTail[len(f.stderrTail)-stderrTailCapacity:]
	}
}

// startMemorySampler 启动内存采样协程（每 10s 采样子进程工作集，进程死亡/世代失效自动退出）。
// Windows 专用：psapi.GetProcessMemoryInfo 读子进程内存计数器，主进程侧零侵入采集。
// 每次采样自行 OpenProcess/CloseHandle（不持有跨协程句柄），进程死亡时 OpenProcess
// 失败即退出，交由 monitorProcess 收尾。
func (p *RemotePlugin) startMemorySampler(cmd *exec.Cmd, gen int64) {
	pid := uint32(cmd.Process.Pid)
	go func() {
		for {
			time.Sleep(memSampleInterval)

			p.mu.Lock()
			stale := p.generation != gen
			p.mu.Unlock()
			if stale {
				return
			}

			handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
			if err != nil {
				return // 进程已死，交由 monitorProcess 收尾
			}

			var pmc processMemoryCounters
			pmc.cb = uint32(unsafe.Sizeof(pmc))
			r1, _, _ := procGetProcessMemoryInfo.Call(
				uintptr(handle),
				uintptr(unsafe.Pointer(&pmc)),
				unsafe.Sizeof(pmc),
			)
			windows.CloseHandle(handle)
			if r1 == 0 {
				return // 采样失败（进程已死）
			}

			s := memSample{
				at:     time.Now(),
				rssMB:  float64(pmc.WorkingSetSize) / (1 << 20),
				peakMB: float64(pmc.PeakWorkingSetSize) / (1 << 20),
			}

			f := p.forensics
			if f == nil {
				return
			}
			f.mu.Lock()
			f.samples = append(f.samples, s)
			if len(f.samples) > memSampleCapacity {
				f.samples = f.samples[len(f.samples)-memSampleCapacity:]
			}
			f.mu.Unlock()
		}
	}()
}

// processMemoryCounters 对应 psapi.h 的 PROCESS_MEMORY_COUNTERS（x/sys/windows 未封装）
type processMemoryCounters struct {
	cb                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

var (
	psapi                    = windows.NewLazySystemDLL("psapi.dll")
	procGetProcessMemoryInfo = psapi.NewProc("GetProcessMemoryInfo")
)

// exitCodeVerdict Windows 退出码定罪翻译（NTSTATUS 语义）。
// 返回人类可读的根因判定，用于日志与 crash 报告。
// 注意：Go 的 ExitCode() 返回有符号 int，NTSTATUS 高位码以负数表示
// （如 0xC0000005 = -1073741819），须先经 int32 符号还原再转 uint32，
// 直接 uint32(code) 会把 64 位补码高位截断成错误值。
func exitCodeVerdict(code int) string {
	nt := uint32(int32(code))
	// Go 侧约定：无 ExitError 时 ExitCode() 返回 -1
	switch nt {
	case 0xC0000005:
		return "ACCESS_VIOLATION 内存访问冲突（原生层/FFI 越界，非 Go panic）"
	case 0xC0000017:
		return "STATUS_NO_MEMORY 页面文件/虚拟内存不足（OOM 直接证据）"
	case 0xC00000FD:
		return "STACK_OVERFLOW 栈溢出（递归失控或深递归）"
	case 0xC0000409:
		return "STACK_BUFFER_OVERRUN/FAIL_FAST 原生缓冲保护触发"
	case 0xC0000142:
		return "DLL_INITIALIZATION_FAILED DLL 初始化失败（依赖损坏/被杀软拦截）"
	case 0x40000015:
		return "STATUS_FATAL_APP_EXIT 应用主动致命退出"
	case 0:
		return "正常退出 (exit 0)"
	}
	if code == -1 {
		return "退出码未捕获（进程句柄已释放或 Wait 尚未返回）"
	}
	if code > 0 && code < 256 {
		return fmt.Sprintf("应用退出码 %d（Go os.Exit 系；2 常见于 Go runtime fatal error，需结合 stderr 判定 OOM）", code)
	}
	return fmt.Sprintf("NTSTATUS 0x%08X（未收录，需查 Windows SDK）", nt)
}

// writeCrashReport 合成死亡取证报告并落盘插件 logs 目录。
// 内容：死亡时间线、退出码定罪、内存曲线（正文尾部 24 点 + 概要）、stderr 原始尾部。
// 文件名 crash-<plugin>-<时间戳>-host.log（-host 后缀区分于插件自写的 app-launch.log）。
// 幂等：cooldown 内的重复调用（handleUnexpectedExit 与 monitorProcess 竞争）直接跳过。
func (p *RemotePlugin) writeCrashReport(exitCode int, exitCodeKnown bool, trigger string) {
	f := p.forensics
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	now := time.Now()
	if !f.reportedAt.IsZero() && now.Sub(f.reportedAt) < crashReportCooldown {
		return
	}
	f.reportedAt = now

	var b []byte
	b = append(b, fmt.Sprintf("=== 插件进程死亡取证报告 (主进程侧合成 v0.2.25) ===\n时间: %s\n插件: %s | 触发源: %s\n", now.Format("2006-01-02 15:04:05.000"), p.pluginID, trigger)...)
	if exitCodeKnown {
		b = append(b, fmt.Sprintf("退出码: %d (0x%08X) → %s\n", exitCode, uint32(int32(exitCode)), exitCodeVerdict(exitCode))...)
	} else {
		b = append(b, "退出码: 未知（Wait 尚未返回，monitorProcess 日志稍后补记）\n"...)
	}

	// 内存曲线分析
	n := len(f.samples)
	b = append(b, fmt.Sprintf("\n--- 内存采样曲线 (%d 点, 每 %v 采样) ---\n", n, memSampleInterval)...)
	if n == 0 {
		b = append(b, "(无采样：进程存活不足 10s 或采样协程未启动)\n"...)
	} else {
		start := 0
		if n > 24 {
			start = n - 24 // 报告正文只放尾部 4 分钟
		}
		for _, s := range f.samples[start:] {
			b = append(b, fmt.Sprintf("  %s  RSS %.1f MB (峰值 %.1f MB)\n", s.at.Format("15:04:05"), s.rssMB, s.peakMB)...)
		}
		first, last := f.samples[0], f.samples[n-1]
		span := last.at.Sub(first.at).Seconds()
		if span > 60 {
			growth := last.rssMB - first.rssMB
			rate := growth / span * 60
			verdict := "平稳"
			switch {
			case growth > 200 && rate > 5:
				verdict = "持续快速攀升（疑似内存泄漏/缓冲堆积）"
			case growth > 50:
				verdict = "明显上升"
			}
			b = append(b, fmt.Sprintf("曲线概要: %.1fMB → %.1fMB (%.0fs, %+.1fMB, %+.1fMB/min) → %s\n",
				first.rssMB, last.rssMB, span, growth, rate, verdict)...)
		}
	}

	// stderr 原始尾部（Go runtime OOM fatal 与 panic 都写 stderr，此处是定罪金标准）
	b = append(b, fmt.Sprintf("\n--- stderr 尾部 (最近 %d 行) ---\n", len(f.stderrTail))...)
	if len(f.stderrTail) == 0 {
		b = append(b, "(空：进程无任何 stderr 输出——若退出码为 NTSTATUS 类，多为原生层直接死亡)\n"...)
	} else {
		for _, line := range f.stderrTail {
			b = append(b, line...)
			b = append(b, '\n')
		}
	}

	// 落盘：插件专属日志目录 plugins/<id>/logs/（与 app-launch.log 同目录，符合
	// 「插件日志在 plugins/<id>/logs」约定；注意 p.pluginDir 是 plugins 根目录，
	// 由 RegisterRemotePlugin 传入，需自行拼接插件 ID 子目录）
	logDir := filepath.Join(p.pluginDir, p.pluginID, "logs")
	if err := os.MkdirAll(logDir, 0o755); err == nil {
		name := fmt.Sprintf("crash-%s-%s-host.log", p.pluginID, now.Format("20060102-150405"))
		path := filepath.Join(logDir, name)
		if err := os.WriteFile(path, b, 0o644); err == nil {
			p.logger.Errorf("[RemotePlugin] 插件 %s 死亡取证报告已生成: %s", p.pluginID, path)
			return
		}
	}
	// 落盘失败兜底：报告内容直接进主日志（截断防刷屏）
	text := string(b)
	if len(text) > 4000 {
		text = text[:4000] + "\n... (截断)"
	}
	p.logger.Errorf("[RemotePlugin] 插件 %s 死亡取证报告写盘失败，内容如下:\n%s", p.pluginID, text)
}
