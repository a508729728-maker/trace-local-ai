package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// Init 初始化远程插件（启动子进程）
// 策略：使用插件目录内的独立插件二进制（商城包内 manifest binary / {id}-plugin.exe）。
// 主程序已不再内置插件工厂：二进制缺失时直接报错，不再降级到主程序 --plugin-host 模式。
func (p *RemotePlugin) Init(ctx *PluginContext, config map[string]interface{}) error {
	// 锁纪律（CONC-006）：锁内只做参数登记与二进制定位（O(1)）；
	// 进程创建 + init RPC（最长 30s，含插件侧模型加载）由 startProcessAndInit
	// 在锁外完成，避免加载期间 isRunning/GetHealthPort 等全部阻塞。
	p.mu.Lock()

	// 获取父进程 RPC 地址和令牌（子进程启动后通过双向 RPC 拉取数据）
	if ctx != nil {
		p.pluginCtx = ctx
		if mgr := ctx.Manager(); mgr != nil {
			if srv := mgr.GetParentRPCServer(); srv != nil {
				p.parentRPCAddr = srv.Addr()
				// 绑定插件身份：data.push/data.ack 以 Token 绑定值作为权威 plugin_id
				p.parentRPCToken = srv.NewTokenForPlugin(p.pluginID)
				p.logger.Debugf("[RemotePlugin] Parent RPC: %s, token generated", p.parentRPCAddr)
			}
		}
	}

	// 外置插件二进制文件查找策略（按优先级）：
	// 1. manifest 声明的 binary（商城包契约：plugin.json.binary）
	// 2. plugins/{pluginID}/{pluginID}-plugin.exe  -- 标准构建产物
	// 3. plugins/{pluginID}/vector-plugin.exe      -- 兼容旧布局（仅 vector）
	pluginExe := p.locatePluginBinary()
	p.mu.Unlock()

	if pluginExe == "" {
		return fmt.Errorf("plugin binary not found for %s in %s", p.pluginID, p.pluginDir)
	}

	return p.startProcessAndInit(pluginExe, ctx, config)
}

// startProcessAndInit 启动插件子进程并执行 init RPC
// 锁纪律（CONC-006）：进程创建（毫秒级）在锁内完成并一次性登记 cmd/client/forensics；
// init RPC（最长 30s）在锁外执行，完成后仅在世代未变且 client 未被摘除时提交状态。
func (p *RemotePlugin) startProcessAndInit(pluginExe string, ctx *PluginContext, config map[string]interface{}) error {
	p.mu.Lock()

	p.generation++ // 递增世代号，使旧 monitorProcess goroutine 失效
	gen := p.generation

	// 如果 context 已被取消（之前被 Stop/Kill 调用 p.cancel()），重新创建
	// 否则 exec.CommandContext 会立即失败，导致重启时 context canceled 错误
	select {
	case <-p.ctx.Done():
		p.ctx, p.cancel = context.WithCancel(context.Background())
	default:
	}

	// 插件宿主子进程（独立插件二进制）需要 --plugin-id/--plugins-dir 定位
	// plugin.json；若缺失这些参数，RunPluginHost 会因 pluginID 为空直接
	// os.Exit(1)，导致父进程 RPC 读到 EOF。
	args := []string{
		"--plugin-id=" + p.pluginID,
		"--plugins-dir=" + p.pluginDir,
	}
	// 父进程 RPC 参数必须传递给插件子进程：
	// 子进程通过 ParentRPC.GetVectorData 拉取最新文件列表/搜索历史来构建向量索引；
	// 若缺参，host.handleInit 不会创建 ParentRPCClient → GetVectorData 返回空缓存 →
	// autoRebuildIndex 始终 0 文件 → 向量索引为空 → 插件安装启用后不生效。
	if p.parentRPCAddr != "" {
		args = append(args, "--parent-rpc="+p.parentRPCAddr)
		// V6：会话令牌改经环境变量传递（避免长期驻留命令行、被进程列表窥探）；
		// 仍保留 --session-token 命令行参数仅为兼容旧版独立插件二进制（旧编译只认命令行）。
		// 新编译的子进程优先从环境变量读取。
		args = append(args, "--session-token="+p.parentRPCToken)
	}
	cmd := exec.CommandContext(p.ctx, pluginExe, args...)
	cmd.SysProcAttr = utils.HiddenSysProcAttr()
	// V6：token 优先经环境变量传递给子进程
	cmd.Env = append(os.Environ(), "HCJ_PARENT_SESSION_TOKEN="+p.parentRPCToken)

	p.logger.Debugf("[RemotePlugin] Starting plugin process: %s %v", cmd.Path, args)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		p.mu.Unlock()
		return fmt.Errorf("create stdin pipe: %w", err)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		p.mu.Unlock()
		return fmt.Errorf("create stdout pipe: %w", err)
	}

	stderr, err := cmd.StderrPipe()
	if err != nil {
		p.mu.Unlock()
		return fmt.Errorf("create stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		p.mu.Unlock()
		if utils.IsSACBlockError(err) {
			// 智能应用控制拦截：给出可自救指引，避免被上层误判为插件损坏
			return fmt.Errorf("start plugin process: 插件程序被 Windows 智能应用控制拦截：%s", utils.SACBlockHint())
		}
		return fmt.Errorf("start plugin process: %w", err)
	}

	client := NewRPCClient(stdin, stdout)
	p.cmd = cmd
	p.client = client

	if p.forensics == nil {
		p.forensics = newPluginForensics()
	} else {
		p.forensics.reset() // 新世代：清空上一代的采样曲线与 stderr 留存
	}

	ctxDTO := ctx.ToDTO()
	p.mu.Unlock()

	go p.monitorStderr(stderr)
	go p.monitorProcess()
	go p.startMemorySampler(cmd, gen)

	// init RPC 锁外执行：插件侧可能加载 ONNX 模型，最长数十秒。
	resp, err := client.Call("init", map[string]interface{}{
		"config":  config,
		"context": ctxDTO,
	})
	if err != nil {
		p.mu.Lock()
		p.killProcess()
		if p.client == client {
			p.client = nil
		}
		p.mu.Unlock()
		return err
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	// 初始化期间被 Stop（client 已摘除）或被新一轮 Init 取代：丢弃本次结果，
	// 不能把已停机的插件"复活"为 running。
	if p.generation != gen || p.client != client {
		p.logger.Warnf("[RemotePlugin] %s init result discarded (stopped or superseded during initialization)", p.pluginID)
		return fmt.Errorf("plugin %s initialization superseded or stopped", p.pluginID)
	}

	if err := json.Unmarshal(resp.Result, &p.info); err != nil {
		p.killProcess()
		p.client = nil
		return fmt.Errorf("unmarshal init result: %w", err)
	}

	p.running = true
	// 新世代开始：清除上一轮的停机意图，否则下次真实崩溃会被误判为"按请求停机"
	p.stopRequested = false
	// P2-1：新子进程已就绪，作废旧健康端口/令牌缓存（旧进程端口可能已被释放或复用，
	// 若不重置将导致 GetHealthPort 返回失效端口，健康检查与 /chat 通道全部失联）。
	p.cachedHealthPort = 0
	p.cachedHealthToken = ""
	p.logger.Debugf("[RemotePlugin] Plugin process started: %s (PID: %d)", p.pluginID, cmd.Process.Pid)
	return nil
}

// Start 启动远程插件（默认按用户来源，RPC 超时 120 秒，向量插件启动含模型加载等重操作）
func (p *RemotePlugin) Start() error {
	return p.StartWithSource(StartSourceUserStart)
}

// StartWithSource 启动远程插件并声明来源。
// 来源经 start RPC 的 params 透传给插件宿主（{"source": "..."}），
// 旧版插件忽略未知 params，协议保持兼容。插件返回待配置（10116）时，
// 宿主侧 Host 以 "code=10116 ..." 文本回传，这里还原为带码错误。
func (p *RemotePlugin) StartWithSource(source StartSource) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.client == nil {
		return fmt.Errorf("plugin not initialized: %s", p.pluginID)
	}

	var params interface{}
	if source != "" {
		params = map[string]string{"source": source.String()}
	}
	_, err := p.client.CallWithTimeout("start", params, 120*time.Second)
	if err != nil {
		if reason, _, ok := parseNeedsConfigReason(err.Error()); ok {
			return pkgerrors.WrapWithCode(fmt.Errorf("插件待配置：%s", reason), pkgerrors.ErrVectorNeedsConfig)
		}
		return fmt.Errorf("start remote plugin: %w", err)
	}

	p.logger.Infof("[RemotePlugin] 插件 %s 已启动 (source=%s)", p.pluginID, source)
	return nil
}

// needsConfigMarker 插件宿主回传待配置错误的文本标记（RPC 只保留错误字符串，
// 这里以显式 code 前缀承载结构化错误码，避免自然语言匹配）。
const needsConfigMarker = "code=10116"

// parseNeedsConfigReason 从宿主回传的错误文本中提取待配置原因与配置指纹。
func parseNeedsConfigReason(msg string) (reason, fingerprint string, ok bool) {
	if !strings.Contains(msg, needsConfigMarker) {
		return "", "", false
	}
	const (
		reasonKey = "reason="
		fpKey     = "fingerprint="
	)
	reason, fingerprint = msg, ""
	if i := strings.Index(msg, reasonKey); i >= 0 {
		rest := msg[i+len(reasonKey):]
		if j := strings.Index(rest, " "+fpKey); j >= 0 {
			fingerprint = strings.TrimSpace(rest[j+1+len(fpKey):])
			rest = rest[:j]
		}
		reason = strings.TrimSpace(rest)
	} else if i := strings.Index(msg, fpKey); i >= 0 {
		fingerprint = strings.TrimSpace(msg[i+len(fpKey):])
	}
	return reason, fingerprint, true
}

// isRunning 检查子进程是否实际存活（双重判断：running 标志 + 进程退出状态）
// 调用方无需持有锁，内部使用读锁
func (p *RemotePlugin) isRunning() bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.running {
		return false
	}

	// 检查进程是否已退出
	if p.cmd != nil && p.cmd.ProcessState != nil && p.cmd.ProcessState.Exited() {
		return false
	}

	return true
}

// IsRunningFlag 返回远程插件的运行标志（running=true 表示 Manager 期望其持续运行）。
// 用户手动 Stop 后 running=false；进程崩溃时 running 仍为 true。
// 供 Patrol 区分「用户手动停止（进程消失是预期）」与「真僵尸（运行中崩溃）」。
func (p *RemotePlugin) IsRunningFlag() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.running
}

// NeedsReinit 判断插件是否需要重新初始化（RPC client 为空或子进程已退出）。
// 场景：子进程静默死亡后业务层做过 Stop 清理（client 置 nil），但注册表状态仍为 loaded
// （config retained），此时直接 Start 会报 "plugin not initialized"，
// Manager 侧 StartLoadedPlugin 依据本方法先 Unload→Load 重建进程与连接（自愈）。
func (p *RemotePlugin) NeedsReinit() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.client == nil {
		return true
	}
	return p.cmd != nil && p.cmd.ProcessState != nil && p.cmd.ProcessState.Exited()
}

// Stop 停止远程插件
// 策略：先优雅停止 RPC（5s 超时）→ 关闭 RPC 连接（stdin EOF）→ 取消 context 兜底
// → 强制杀进程树 → 等待子进程真正退出（最多 5s）：确保 exe 文件句柄释放，
//
//	避免卸载/重装时 os.RemoveAll / os.Rename 因文件被占用报 Access denied。
func (p *RemotePlugin) Stop() error {
	// 锁纪律（CONC-005）：p.mu 只做状态标记、令牌撤销与引用摘取（O(1)）。
	// 5s 优雅停止等待、client.Close、3s 退出等待全部锁外执行，
	// 否则停机期间 isRunning/IsRunningFlag/GetHealthPort/TriggerHook 全部被阻塞。
	p.mu.Lock()

	p.running = false
	// 停机意图先落标记：此后 monitorProcess 读到的任何退出码（含强杀的 exit 1）
	// 都按「正常停机」记录，避免热更新/卸载时把主动停止误报成异常退出。
	p.stopRequested = true

	// 撤销父进程 RPC 令牌
	if p.parentRPCToken != "" && p.pluginCtx != nil {
		if mgr := p.pluginCtx.Manager(); mgr != nil {
			if srv := mgr.GetParentRPCServer(); srv != nil {
				srv.RevokeToken(p.parentRPCToken)
			}
		}
	}

	client := p.client
	pid := 0
	if p.cmd != nil && p.cmd.Process != nil {
		pid = p.cmd.Process.Pid
	}
	// 先摘除引用再解锁：并发 TriggerHook/GetHealthPort 读到 nil 即视为未初始化，
	// 不再与 Stop 的置空写构成竞争。
	p.client = nil
	p.mu.Unlock()

	if client != nil {
		p.logger.Debugf("[RemotePlugin] Sending stop RPC to plugin %s (PID: %d)...", p.pluginID, pid)

		// 步骤1：尝试优雅停止（5s 超时，避免被 inflight RPC 长时间阻塞）。
		// ⚠️ 必须先于 cancel()！exec.CommandContext 未自定义 cmd.Cancel 时，
		// Go 默认 Cancel=Kill：Windows 上 cancel() 即 TerminateProcess 强杀子进程，
		// 插件内 Stop() 的优雅收尾（flush-on-stop / workers 排空）完全无机会执行，
		// 且 Stop RPC 必然返回 EOF（进程已死）——2026-10-10 日志实证 3 插件 Stop RPC 全部 EOF。
		stopDone := make(chan struct{})
		go func() {
			_, err := client.CallWithTimeout("stop", nil, 5*time.Second)
			if err != nil {
				p.logger.Warnf("[RemotePlugin] Stop RPC for %s returned error: %v", p.pluginID, err)
			} else {
				p.logger.Debugf("[RemotePlugin] Stop RPC for %s succeeded", p.pluginID)
			}
			close(stopDone)
		}()
		select {
		case <-stopDone:
			p.logger.Debugf("[RemotePlugin] Plugin %s responded to stop RPC", p.pluginID)
		case <-time.After(5 * time.Second):
			// 5s 超时：若 inflight RPC 占用连接，停止等待，直接杀进程
			p.logger.Warnf("[RemotePlugin] Stop RPC for %s timed out after 5s, force killing", p.pluginID)
		}

		// 步骤2：关闭 RPC 连接（触发子进程 stdin EOF → 子进程退出 → reader goroutine 退出）
		client.Close()
	}

	// 步骤3：关闭 RPC 连接后先给子进程一个自然退出的窗口。
	// 插件宿主在 stdin EOF 后走正常收尾路径并以 0 退出；此窗口内若主动 cancel()/强杀，
	// 退出码会变成 1，被上层误判为崩溃（热更新日志里的 "exit status 1" 即由此而来）。
	const gracefulStopWait = 3 * time.Second
	if p.waitProcessExit(gracefulStopWait) {
		p.logger.Infof("[RemotePlugin] 插件 %s 已停止（优雅退出，退出码已由 monitorProcess 记录）", p.pluginID)
		return nil
	}

	p.logger.Warnf("[RemotePlugin] Plugin %s did not exit within %v after stop RPC, forcing termination", p.pluginID, gracefulStopWait)

	// 步骤4：兜底取消 context（RPC/Close 后子进程仍未退出则由系统终止）
	p.mu.Lock()
	if p.cancel != nil {
		p.cancel()
	}
	p.killProcess()
	p.mu.Unlock()

	p.waitProcessExit(2 * time.Second)

	p.logger.Infof("[RemotePlugin] 插件 %s 已停止", p.pluginID)
	return nil
}

// waitProcessExit 等待子进程真正退出，超时返回 false。
// 调用方不得持有 p.mu（monitorProcess 在 cmd.Wait() 返回后需持锁更新状态）。
func (p *RemotePlugin) waitProcessExit(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		p.mu.Lock()
		exited := p.cmd == nil || (p.cmd.ProcessState != nil && p.cmd.ProcessState.Exited())
		p.mu.Unlock()
		if exited {
			return true
		}
		if time.Now().After(deadline) {
			p.logger.Warnf("[RemotePlugin] Plugin %s process did not exit within %v, continuing", p.pluginID, timeout)
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// handleUnexpectedExit 子进程意外退出时的清理逻辑
func (p *RemotePlugin) handleUnexpectedExit() {
	p.mu.Lock()
	p.running = false
	onExit := p.onExit
	p.mu.Unlock()

	if onExit != nil {
		onExit(p.pluginID, false)
	}
}

// monitorProcess 监控子进程退出
func (p *RemotePlugin) monitorProcess() {
	p.mu.Lock()
	cmd := p.cmd
	gen := p.generation // 捕获当前世代号，防止旧 goroutine 覆盖新进程状态
	p.mu.Unlock()

	if cmd == nil {
		return
	}

	err := cmd.Wait()

	p.mu.Lock()
	// 关键修复：只有当前世代匹配时才更新状态
	if p.generation != gen {
		p.logger.Debugf("[RemotePlugin] Ignoring monitorProcess result for generation %d (current: %d)", gen, p.generation)
		p.mu.Unlock()
		return
	}
	wasRunning := p.running
	stopRequested := p.stopRequested
	p.running = false
	onExit := p.onExit
	onCrash := p.onCrash
	p.mu.Unlock()

	// 取证 v0.2.25：无论是否意外退出，cmd.Wait() 返回的退出码都必须落日志。
	// 此前盲区：死亡时序「RPC EOF → 业务层 Stop 先置 running=false」导致
	// wasRunning=false，退出码（含 0xC0000005 等 NTSTATUS 定罪信息）永远无人读取。
	exitCode, codeKnown := -1, false
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
			codeKnown = true
		}
	} else if cmd.ProcessState != nil {
		exitCode = cmd.ProcessState.ExitCode()
		codeKnown = true
	}

	if stopRequested {
		// 主动停机（Stop/热更新/卸载/退出应用）：退出码只做取证记录，不上报"意外退出"。
		// 插件宿主在收到 stdin EOF/stop RPC 后会正常收尾；即便被强杀（exit 1）也属预期行为。
		if codeKnown {
			p.logger.Infof("[RemotePlugin] Plugin %s stopped on request (PID: %d), exit code: %d → %s",
				p.pluginID, cmd.Process.Pid, exitCode, exitCodeVerdict(exitCode))
		} else {
			p.logger.Infof("[RemotePlugin] Plugin %s stopped on request (PID: %d), error: %v", p.pluginID, cmd.Process.Pid, err)
		}
		if onExit != nil {
			onExit(p.pluginID, true)
		}
	} else if wasRunning && err != nil {
		p.logger.Errorf("[RemotePlugin] Plugin process exited unexpectedly: %s (PID: %d, error: %v)", p.pluginID, cmd.Process.Pid, err)
		if codeKnown {
			p.logger.Errorf("[RemotePlugin] Plugin %s exit code: %d → %s", p.pluginID, exitCode, exitCodeVerdict(exitCode))
		}
		p.writeCrashReport(exitCode, codeKnown, "monitorProcess: unexpected exit")
		if onExit != nil {
			onExit(p.pluginID, false)
		}
		// P2-1：致命崩溃（exit code 2 = Go fatal error）交给 Manager 做有限次自愈重启
		if onCrash != nil && codeKnown && exitCode == 2 {
			onCrash(p.pluginID, exitCode)
		}
	} else if wasRunning {
		p.logger.Debugf("[RemotePlugin] Plugin process exited: %s (PID: %d)", p.pluginID, cmd.Process.Pid)
		if onExit != nil {
			onExit(p.pluginID, false)
		}
	} else {
		// 业务层已发起 Stop/Kill（wasRunning=false）：退出码降级为 Info，
		// 修复「死亡后业务 Stop 抢先、退出码丢失」的取证盲区（taskkill 强杀常规为 1）
		if codeKnown {
			p.logger.Infof("[RemotePlugin] Plugin %s process reaped (PID: %d), exit code: %d → %s", p.pluginID, cmd.Process.Pid, exitCode, exitCodeVerdict(exitCode))
		} else {
			p.logger.Infof("[RemotePlugin] Plugin %s process reaped (PID: %d), error: %v", p.pluginID, cmd.Process.Pid, err)
		}
	}
}

// killProcess 强制终止子进程
func (p *RemotePlugin) killProcess() {
	if p.cancel != nil {
		p.cancel()
	}
	if p.cmd != nil && p.cmd.Process != nil {
		pid := p.cmd.Process.Pid
		p.logger.Debugf("[RemotePlugin] Force killing plugin %s process tree (PID: %d)...", p.pluginID, pid)
		// 先杀进程树（Windows taskkill /T），防止子进程成为孤儿进程长期吃内存
		p.killProcessTree(pid)
		// 再杀主进程兜底
		p.cmd.Process.Kill()
		time.AfterFunc(3*time.Second, func() {
			p.cmd.Process.Release()
		})
		p.logger.Debugf("[RemotePlugin] Plugin %s process tree killed (PID: %d)", p.pluginID, pid)
	}
}

// killProcessTree 清理进程树（Windows 上用 taskkill /T，Linux/macOS 上用 kill 信号）
func (p *RemotePlugin) killProcessTree(pid int) {
	if pid <= 0 {
		return
	}
	pidStr := fmt.Sprintf("%d", pid)
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		// taskkill /T /F /PID: 递归杀死进程及其所有子进程
		cmd = exec.Command("taskkill", "/T", "/F", "/PID", pidStr)
	} else {
		// Unix: kill 整个进程组
		cmd = exec.Command("kill", "-TERM", "--", "-"+pidStr)
	}
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	cmd.SysProcAttr = utils.HiddenSysProcAttr()
	if err := cmd.Run(); err != nil {
		// exit status 128 表示进程已退出（Windows taskkill 常见），255 表示进程不存在或已终止
		// 均属正常情况，降级为 debug
		if exitErr, ok := err.(*exec.ExitError); ok {
			code := exitErr.ExitCode()
			if code == 128 || code == 255 {
				p.logger.Debugf("[RemotePlugin] killProcessTree: process %d already exited (exit code %d, expected)", pid, code)
			} else {
				p.logger.Warnf("[RemotePlugin] Failed to kill process tree for PID %d: %v", pid, err)
			}
		} else {
			p.logger.Warnf("[RemotePlugin] Failed to kill process tree for PID %d: %v", pid, err)
		}
	}
}

// IsProcessAlive 检查子进程是否存活
// 两层检测：1) ProcessState 确认进程是否已退出 2) context 确认是否已取消
func (p *RemotePlugin) IsProcessAlive() bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.cmd == nil || p.cmd.Process == nil {
		return false
	}

	// 第一层：ProcessState 在进程退出后被填充，非 nil 且 Exited()=true 表示已退出
	if p.cmd.ProcessState != nil && p.cmd.ProcessState.Exited() {
		return false
	}

	// 第二层：context 兜底检测
	select {
	case <-p.ctx.Done():
		return false
	default:
		return true
	}
}

// ProcessID 获取子进程 PID
func (p *RemotePlugin) ProcessID() int {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.cmd != nil && p.cmd.Process != nil {
		return p.cmd.Process.Pid
	}
	return 0
}

// locatePluginBinary 在插件目录中查找可执行的插件二进制文件
// 查找策略（按优先级）：
//  1. plugins/{id}/{binary}                -- manifest 声明的二进制（商城包契约）
//  2. plugins/{id}/{id}-plugin.exe         -- 标准外置插件二进制
//  3. plugins/{id}/vector-plugin.exe       -- 旧版兼容（仅 vector）
func (p *RemotePlugin) locatePluginBinary() string {
	// 二进制统一在插件子目录 plugins/{pluginID}/ 下查找（与自动发现/打包规范一致）
	pluginSubDir := filepath.Join(p.pluginDir, p.pluginID)

	// 策略1：manifest 声明的 binary（商城包契约：plugin.json.binary 为 zip 内相对路径）
	if p.info != nil && p.info.Binary != "" {
		// 安全校验：binary 必须为插件目录内的相对路径，拒绝 .. 穿越与绝对路径（C-1 防御双保险）
		if !isSafeRelativeSubpath(pluginSubDir, p.info.Binary) {
			p.logger.Warnf("[RemotePlugin] Reject unsafe manifest binary %q for plugin %s", p.info.Binary, p.pluginID)
		} else {
			manifestPath := filepath.Join(pluginSubDir, p.info.Binary)
			if _, err := os.Stat(manifestPath); err == nil {
				p.logger.Debugf("[RemotePlugin] Found manifest plugin binary: %s", manifestPath)
				return manifestPath
			}
		}
	}

	// 策略2：标准外置插件二进制命名 plugins/{id}/{id}-plugin.exe
	stdPath := filepath.Join(pluginSubDir, p.pluginID+"-plugin.exe")
	if _, err := os.Stat(stdPath); err == nil {
		p.logger.Debugf("[RemotePlugin] Found standard plugin binary: %s", stdPath)
		return stdPath
	}

	// 策略3：兼容旧版的 vector-plugin.exe 命名
	legacyPath := filepath.Join(pluginSubDir, "vector-plugin.exe")
	if _, err := os.Stat(legacyPath); err == nil {
		p.logger.Debugf("[RemotePlugin] Found legacy plugin binary: %s", legacyPath)
		return legacyPath
	}

	p.logger.Errorf("[RemotePlugin] No plugin binary found for %s in %s", p.pluginID, p.pluginDir)
	return ""
}
