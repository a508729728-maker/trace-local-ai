package plugin

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// appHostBinarySuffix 应用型插件宿主二进制命名：<id>-plugin.exe（商城包契约）
const appHostBinarySuffix = "-plugin.exe"

// mgmtPortFileName 拾趣宿主写入的管理端口文件（供主程序发现 /app/show|hide|quit 端点）
const mgmtPortFileName = "mgmt.port"

// AppPlugin 应用型插件（拾趣套件）：独立 Wails 窗口进程。
// 与 RemotePlugin（无窗口 RPC 宿主）不同，AppPlugin 的进程即窗口本身，
// 按需启动（抽屉点击）、关窗即退，可手动设置常驻后台（关窗驻留托盘）。
type AppPlugin struct {
	info *PluginInfo
	dir  string // plugins/<id> 绝对路径
	mgr  *Manager

	mu        sync.Mutex
	cmd       *exec.Cmd
	running   bool
	mgmtPort  int
	mgmtToken string
	rpcToken  string // 下发给宿主的父进程 RPC 会话令牌（进程退出时撤销）
}

// ==================== Plugin 接口实现 ====================

func (p *AppPlugin) ID() string          { return p.info.ID }
func (p *AppPlugin) Name() string        { return p.info.Name }
func (p *AppPlugin) Version() string     { return p.info.Version }
func (p *AppPlugin) Description() string { return p.info.Description }
func (p *AppPlugin) Author() string      { return p.info.Author }
func (p *AppPlugin) Category() string    { return p.info.Category }
func (p *AppPlugin) Dependencies() []string {
	return p.info.Dependencies
}

// Init 应用型插件无需 RPC host / hooks，仅校验插件目录存在
func (p *AppPlugin) Init(_ *PluginContext, _ map[string]interface{}) error {
	return nil
}

// RegisterHooks 应用型插件不注册业务钩子（窗口即全部）
func (p *AppPlugin) RegisterHooks(_ *HookManager) {}

// Start 启动应用型插件（窗口进程）；已运行时唤起窗口到前台
func (p *AppPlugin) Start() error {
	return p.mgr.LaunchAppPlugin(p.info.ID)
}

// Stop 关闭应用型插件（优雅退出，超时强杀）
func (p *AppPlugin) Stop() error {
	return p.mgr.CloseAppPlugin(p.info.ID)
}

// ==================== 运行状态 ====================

func (p *AppPlugin) IsRunning() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.running
}

// getMgmtEndpoint 返回管理端口与鉴权 token（聚合搜索等主程序内部 HTTP 调用使用）。
// ok=false 表示管理端口尚未就绪（进程未运行/仍在启动），调用方应直接跳过本插件。
func (p *AppPlugin) getMgmtEndpoint() (port int, token string, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.running || p.mgmtPort <= 0 {
		return 0, "", false
	}
	return p.mgmtPort, p.mgmtToken, true
}

// ==================== Manager 集成 ====================

// RegisterAppPlugin 注册应用型插件（拾趣套件）
func (m *Manager) RegisterAppPlugin(pluginDir string, cfg *PluginConfigFile) error {
	info := &PluginInfo{
		ID:              cfg.ID,
		InternalID:      cfg.InternalID,
		Name:            cfg.Name,
		Version:         cfg.Version,
		Description:     cfg.Description,
		Author:          cfg.Author,
		Category:        cfg.Category,
		Dependencies:    cfg.Dependencies,
		UIConfig:        cfg.UIConfig,
		Binary:          cfg.Binary,
		Enabled:         cfg.Enabled,
		Variant:         cfg.Variant,
		UIMode:          cfg.UIMode,
		AutoStart:       cfg.AutoStart,
		DefaultResident: cfg.DefaultResident,
		Window:          cfg.Window,
		Icon:            cfg.Icon,
	}

	app := &AppPlugin{info: info, dir: filepath.Join(pluginDir, cfg.ID), mgr: m}

	if err := m.registry.Register(app, info); err != nil {
		return fmt.Errorf("register app plugin: %w", err)
	}

	m.logger.Infof("[AppPlugin] App-type plugin registered: %s v%s (window, resident=%v)",
		info.Name, info.Version, m.IsAppPluginResident(cfg.ID))
	return nil
}

// registerPluginByType 按插件类型统一注册：应用型→AppPlugin(窗口)，服务型→RemotePlugin(RPC宿主)
func (m *Manager) registerPluginByType(pluginDir string, cfg *PluginConfigFile) error {
	if cfg.UIMode == "window" {
		return m.RegisterAppPlugin(pluginDir, cfg)
	}
	return m.RegisterRemotePlugin(pluginDir, cfg)
}

// isAppPluginEntry 判断注册条目是否为应用型
func isAppPluginEntry(entry *PluginEntry) bool {
	return entry != nil && entry.Info != nil && entry.Info.UIMode == "window"
}

// IsAppPluginResident 计算应用型插件常驻后台的生效值：用户手动覆盖 ?? 插件默认值
func (m *Manager) IsAppPluginResident(pluginID string) bool {
	pluginID = m.resolvePluginID(pluginID)
	if override := m.configManager.GetPluginResident(pluginID); override != nil {
		return *override
	}
	entry, ok := m.registry.Get(pluginID)
	if !ok || entry.Info == nil {
		return false
	}
	return entry.Info.DefaultResident
}

// SetAppPluginResident 设置应用型插件常驻后台标记（持久化到 app_config.json，重启保留）
// resident=true 且插件已启用时立即启动（后台常驻）；resident=false 仅持久化（当前窗口由用户关闭）
func (m *Manager) SetAppPluginResident(pluginID string, resident bool) error {
	pluginID = m.resolvePluginID(pluginID)

	entry, ok := m.registry.Get(pluginID)
	if !ok {
		return m.errNotInstalled(pluginID)
	}
	if !isAppPluginEntry(entry) {
		return pkgerrors.NewUserFacing(fmt.Errorf("该插件不是应用型插件，无法设置常驻后台"))
	}

	m.configManager.SetPluginResident(pluginID, &resident)
	m.logger.Infof("[AppPlugin] %s resident set to %v", pluginID, resident)

	// 开启常驻且插件已启用但未运行 → 立即启动到后台（窗口最小化驻留）
	if resident && entry.Info.Enabled && entry.State != StateRunning {
		go func() {
			if err := m.LaunchAppPlugin(pluginID); err != nil {
				m.logger.Errorf("[AppPlugin] %s auto-start for resident failed: %v", pluginID, err)
			}
		}()
	}
	return nil
}

// AppPluginInfo 应用型插件抽屉展示 DTO
type AppPluginInfo struct {
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	Version     string           `json:"version"`
	Description string           `json:"description"`
	Category    string           `json:"category"`
	Icon        string           `json:"icon"`
	Enabled     bool             `json:"enabled"`
	Running     bool             `json:"running"`
	Resident    bool             `json:"resident"`
	AutoStart   bool             `json:"auto_start"`
	Window      *AppWindowConfig `json:"window,omitempty"`
}

// ListAppPlugins 列出所有应用型插件（拾趣套件，供抽屉展示）
func (m *Manager) ListAppPlugins() []*AppPluginInfo {
	entries := m.registry.ListAll()
	result := make([]*AppPluginInfo, 0, len(entries))
	for _, entry := range entries {
		if !isAppPluginEntry(entry) {
			continue
		}
		app, _ := entry.Plugin.(*AppPlugin)
		running := false
		if app != nil {
			running = app.IsRunning()
		}
		result = append(result, &AppPluginInfo{
			ID:          entry.Plugin.ID(),
			Name:        entry.Plugin.Name(),
			Version:     entry.Plugin.Version(),
			Description: entry.Info.Description,
			Category:    entry.Info.Category,
			Icon:        entry.Info.Icon,
			Enabled:     entry.Info.Enabled,
			Running:     running,
			Resident:    m.IsAppPluginResident(entry.Plugin.ID()),
			AutoStart:   entry.Info.AutoStart,
			Window:      entry.Info.Window,
		})
	}
	return result
}

// ==================== 启动 / 关闭 ====================

// LaunchAppPlugin 启动应用型插件窗口；已运行时唤起窗口到前台（不重复 spawn）
func (m *Manager) LaunchAppPlugin(pluginID string) error {
	pluginID = m.resolvePluginID(pluginID)

	entry, ok := m.registry.Get(pluginID)
	if !ok {
		return m.errNotInstalled(pluginID)
	}
	app, ok := entry.Plugin.(*AppPlugin)
	if !ok {
		return pkgerrors.NewUserFacing(fmt.Errorf("该插件不是应用型插件，无法启动窗口"))
	}

	// 1. 已在运行 → 唤起窗口到前台
	if app.IsRunning() {
		if err := m.appMgmtCall(app, "/app/show"); err != nil {
			m.logger.Warnf("[AppPlugin] %s bring-to-front failed: %v", pluginID, err)
		} else {
			m.logger.Infof("[AppPlugin] %s already running, window brought to front", pluginID)
		}
		return nil
	}

	// 1.5 孤儿实例探测接管：主程序崩溃/强杀时，常驻插件的窗口进程会存活下来；
	// 重启后 running 是内存态必为 false，若直接删 mgmt.port 并重新拉起，
	// 会与存活实例双开——双份 WebView/OCR 内存叠加、两进程共写同一 runtime_cache/history.db
	// （SQLite 锁竞争 → 历史写入失败），用户侧表现为"插件不可用 + 内存暴涨"。
	// 因此拉起前先按端口文件探活，存活则接管运行态并唤起其窗口，不重复 spawn。
	if m.adoptOrphanAppInstance(app) {
		if err := m.appMgmtCall(app, "/app/show"); err != nil {
			m.logger.Warnf("[AppPlugin] %s adopted instance bring-to-front failed: %v", pluginID, err)
		}
		m.registry.SetState(pluginID, StateRunning)
		m.logger.Infof("[AppPlugin] %s adopted existing (orphan) instance", pluginID)
		return nil
	}

	// 2. 确保宿主二进制存在（无则从主程序内嵌资源释放）
	if err := m.ensureAppPluginBinary(app); err != nil {
		// 二进制缺失属"程序无法启动"：技术细节入日志与状态 reason，用户侧统一 10110 指引重装
		m.logger.Errorf("[AppPlugin] %s host binary missing (technical detail): %v", pluginID, err)
		m.registry.SetStateWithReason(pluginID, StateError, err.Error())
		code := pkgerrors.ErrPluginBinaryBroken
		return pkgerrors.WrapWithCode(fmt.Errorf("%s", pkgerrors.ErrorMessage(code)), code)
	}

	// 3. 以可见窗口方式启动（GUI 程序，无控制台黑框）
	binPath := m.resolveAppPluginBin(app)
	resident := m.IsAppPluginResident(pluginID)
	// --plugin-id 传商城注册表键（用于定位插件目录 plugins/<id>/），
	// --internal-id 传工厂 id（如 nav/vector，用于插件内部行为判定与配置查找）。
	// 商城安装后注册表键为数字（如 5），工厂 id 仍为 nav，必须分开传否则插件内
	// "if PluginID == nav" 等分支全部失效（热榜面板不创建、AI 分类找不到 vector 配置）。
	internalID := app.info.InternalID
	if internalID == "" {
		internalID = pluginID
	}
	args := []string{
		"--app-launch",
		"--plugin-id=" + pluginID,
		"--internal-id=" + internalID,
		"--plugins-dir=" + m.configManager.pluginsDir,
		"--resident=" + fmt.Sprintf("%v", resident),
	}
	// 双向 RPC：主程序为唯一权威数据源，宿主据此拉取全局大模型配置等动态数据
	// （与 RemotePlugin 子进程同机制）；未下发地址时宿主降级直读配置文件。
	rpcToken := ""
	if srv := m.GetParentRPCServer(); srv != nil {
		// 绑定工厂 id（internalID）：data.push/data.ack 的 plugin_id 与 data_scopes 均按工厂 id 校验，
		// 商城安装后的数字注册键（pluginID）不能作为数据域身份。
		rpcToken = srv.NewTokenForPlugin(internalID)
		args = append(args, "--parent-rpc="+srv.Addr(), "--session-token="+rpcToken)
	}
	cmd := exec.Command(binPath, args...)
	cmd.Dir = app.dir
	cmd.SysProcAttr = utils.HiddenSysProcAttr()
	// 会话令牌优先经环境变量传递（避免长期驻留命令行被进程列表窥探）
	if rpcToken != "" {
		cmd.Env = append(os.Environ(), "HCJ_PARENT_SESSION_TOKEN="+rpcToken)
	}

	// 清理上一轮残留的 mgmt.port：若不删除，waitAppMgmtPort 会立刻读到旧进程端口
	// 造成假 ready，后续 /app/show 全部连接拒绝（窗口无法唤起）
	// N-2：删除失败不得静默——Windows 文件占用可能瞬态持锁，重试 3 次后仍失败记 Warn，
	// 让假就绪风险在日志中可追踪（项目铁律：插件就绪 = mgmt.port + HTTP 健康探测）
	removeMgmtPortFile(filepath.Join(app.dir, "runtime_cache", mgmtPortFileName), pluginID, m.logger)

	// stdout/stderr 重定向到插件日志（防闪框 + 可追踪）
	logDir := filepath.Join(app.dir, "runtime_cache", "logs")
	if err := os.MkdirAll(logDir, 0755); err != nil {
		m.logger.Warnf("[AppPlugin] %s failed to create log dir: %v", pluginID, err)
	}
	logFile := filepath.Join(logDir, "app-launch.log")
	if f, err := os.OpenFile(logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644); err == nil {
		cmd.Stdout = f
		cmd.Stderr = f
	} else {
		m.logger.Warnf("[AppPlugin] %s failed to open log file: %v", pluginID, err)
	}

	if err := cmd.Start(); err != nil {
		// 启动进程失败：技术细节入日志与状态 reason，用户侧统一 10110；
		// 命中智能应用控制（SAC）拦截特征时，用户文案换成可自救的指引（10110 的「二进制损坏」会误导排查方向）
		m.logger.Errorf("[AppPlugin] %s start process failed (technical detail): %v", pluginID, err)
		m.registry.SetStateWithReason(pluginID, StateError, "start process: "+err.Error())
		code := pkgerrors.ErrPluginBinaryBroken
		if utils.IsSACBlockError(err) {
			m.logger.Warnf("[AppPlugin] %s blocked by Smart App Control (SAC): %s", pluginID, utils.SACBlockHint())
			m.registry.SetStateWithReason(pluginID, StateError, "SAC blocked: "+err.Error())
			return pkgerrors.WrapWithCode(fmt.Errorf("插件程序被 Windows 智能应用控制拦截：%s", utils.SACBlockHint()), code)
		}
		return pkgerrors.WrapWithCode(fmt.Errorf("%s", pkgerrors.ErrorMessage(code)), code)
	}

	app.mu.Lock()
	app.cmd = cmd
	app.running = true
	app.rpcToken = rpcToken
	app.mu.Unlock()

	m.registry.SetState(pluginID, StateRunning)
	m.logger.Infof("[AppPlugin] %s launched (pid=%d, resident=%v)", pluginID, cmd.Process.Pid, resident)

	// 异步：等待窗口进程退出 → 标记停止（关窗即退属正常，不视为故障）
	go func() {
		err := cmd.Wait()
		if cmd.Stdout != nil {
			if f, ok := cmd.Stdout.(*os.File); ok {
				f.Close()
			}
		}

		app.mu.Lock()
		token := app.rpcToken
		app.rpcToken = ""
		app.running = false
		app.mgmtPort = 0
		app.mgmtToken = ""
		app.cmd = nil
		app.mu.Unlock()

		// 进程已退出：撤销下发给宿主的父进程 RPC 会话令牌，避免令牌泄漏
		if token != "" {
			if srv := m.GetParentRPCServer(); srv != nil {
				srv.RevokeToken(token)
			}
		}

		m.registry.SetState(pluginID, StateUnloaded)
		if err != nil {
			m.logger.Warnf("[AppPlugin] %s process exited: %v", pluginID, err)
		} else {
			m.logger.Infof("[AppPlugin] %s window closed (process exited)", pluginID)
		}
	}()

	// 4. 等待宿主管理端口就绪（用于后续 /app/show|hide|quit 与状态查询）
	go m.waitAppMgmtPort(app, pluginID)
	return nil
}

// adoptOrphanAppInstance 探测接管残留的存活实例（主程序崩溃/强杀后窗口进程仍在）。
// 端口文件存在且 /health 探测通过才判定存活；命中时填充 app 的 mgmt 端点与运行态
// 并返回 true（app.cmd 保持 nil：进程非本会话启动，无句柄，关闭走 mgmt /app/quit）；
// 未命中（无文件 / 解析失败 / 进程已死）返回 false，走正常拉起。
// 时机在 removeMgmtPortFile 之前——文件一旦被删，后续谁也无法再发现存活实例。
func (m *Manager) adoptOrphanAppInstance(app *AppPlugin) bool {
	data, err := os.ReadFile(filepath.Join(app.dir, "runtime_cache", mgmtPortFileName))
	if err != nil {
		return false
	}
	var info struct {
		Port  int    `json:"port"`
		Token string `json:"token"`
	}
	if json.Unmarshal(data, &info) != nil || info.Port <= 0 || !probeAppMgmt(info.Port, info.Token) {
		return false
	}
	app.mu.Lock()
	app.mgmtPort = info.Port
	app.mgmtToken = info.Token
	app.running = true
	app.mu.Unlock()
	return true
}

// CloseAppPlugin 关闭应用型插件窗口（优雅退出，超时强杀）
func (m *Manager) CloseAppPlugin(pluginID string) error {
	pluginID = m.resolvePluginID(pluginID)

	entry, ok := m.registry.Get(pluginID)
	if !ok {
		return m.errNotInstalled(pluginID)
	}
	app, ok := entry.Plugin.(*AppPlugin)
	if !ok {
		return pkgerrors.NewUserFacing(fmt.Errorf("该插件不是应用型插件，无法关闭窗口"))
	}

	app.mu.Lock()
	cmd := app.cmd
	running := app.running
	port := app.mgmtPort
	token := app.mgmtToken
	app.mu.Unlock()
	if !running {
		return nil // 已停止，幂等
	}

	// 先优雅请求退出，再兜底强杀
	m.appMgmtCall(app, "/app/quit")

	// 接管的孤儿实例（cmd==nil）：无进程句柄，以 mgmt 端点消失视为退出完成。
	// 超时不视为失败——进程残留会在下次启动时被 adoptOrphanAppInstance 再次接管。
	if cmd == nil {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if !probeAppMgmt(port, token) {
				return nil
			}
			time.Sleep(200 * time.Millisecond)
		}
		m.logger.Warnf("[AppPlugin] %s adopted instance not exited within timeout, left for re-adoption", pluginID)
		return nil
	}

	waitCh := make(chan struct{})
	go func() {
		cmd.Wait()
		close(waitCh)
	}()
	select {
	case <-waitCh:
		return nil
	case <-time.After(3 * time.Second):
		if cmd.Process != nil {
			if err := cmd.Process.Kill(); err != nil {
				// 强杀失败：技术细节只入日志，用户侧统一 10113
				m.logger.Errorf("[AppPlugin] %s kill process failed (technical detail): %v", pluginID, err)
				code := pkgerrors.ErrPluginStopFail
				return pkgerrors.WrapWithCode(fmt.Errorf("%s", pkgerrors.ErrorMessage(code)), code)
			}
		}
	}
	return nil
}

// ==================== 宿主二进制与管理通道 ====================

// ensureAppPluginBinary 确保应用型插件宿主二进制可用。
// 拾趣插件完全通过商城安装（zip 自包含宿主二进制），主程序不内置宿主：
// 二进制由安装流程写入插件目录，缺失时提示重新安装。
func (m *Manager) ensureAppPluginBinary(app *AppPlugin) error {
	if bin := m.findAppPluginBin(app); bin != "" {
		return nil
	}
	_, missing := m.appPluginBinCandidates(app)
	return fmt.Errorf("app host binary missing: %s (请重新安装插件，商城包自带宿主二进制)", missing)
}

// resolveAppPluginBin 应用型插件启动二进制（主路径，供启动参数与状态展示）
func (m *Manager) resolveAppPluginBin(app *AppPlugin) string {
	if bin := m.findAppPluginBin(app); bin != "" {
		return bin
	}
	// 未命中时回退首选项，保持调用方拿到非空路径（真实缺失由 ensureAppPluginBinary 拦截）
	return filepath.Join(app.dir, app.info.ID+appHostBinarySuffix)
}

// appPluginBinCandidates 按优先级返回 (命中的二进制, 首选期望路径)。
// 查找策略（与 RemotePlugin.locatePluginBinary 对齐）：
//  1. manifest 声明的 binary（plugin.json.binary，商城包内为工厂命名如 nav-plugin.exe——
//     商城安装后注册键为数字 id（如 10），<id>-plugin.exe 契约命名不成立，必须以 manifest 为准）
//  2. <注册键>-plugin.exe（本地安装/标准构建契约）
//  3. <工厂id>-plugin.exe（兜底：旧商城包缺 binary 字段时按工厂命名命中）
func (m *Manager) findAppPluginBin(app *AppPlugin) string {
	bin, _ := m.appPluginBinCandidates(app)
	return bin
}

func (m *Manager) appPluginBinCandidates(app *AppPlugin) (found string, preferred string) {
	preferred = filepath.Join(app.dir, app.info.ID+appHostBinarySuffix)
	candidates := make([]string, 0, 3)
	if app.info.Binary != "" {
		candidates = append(candidates, filepath.Join(app.dir, app.info.Binary))
	}
	candidates = append(candidates, preferred)
	if internalID := app.info.InternalID; internalID != "" && internalID != app.info.ID {
		candidates = append(candidates, filepath.Join(app.dir, internalID+appHostBinarySuffix))
	}
	for _, bin := range candidates {
		if _, err := os.Stat(bin); err == nil {
			return bin, preferred
		}
	}
	return "", preferred
}

// waitAppMgmtPort 轮询宿主管理端口文件（宿主写 runtime_cache/mgmt.port，含 port/token）。
// 文件端口可能是上一轮残留的旧值，必须 HTTP 探测通过才算真正就绪；探测失败继续轮询，
// 新进程覆盖写新端口后自动自愈。
func (m *Manager) waitAppMgmtPort(app *AppPlugin, pluginID string) {
	portFile := filepath.Join(app.dir, "runtime_cache", mgmtPortFileName)
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(portFile)
		if err == nil {
			var info struct {
				Port  int    `json:"port"`
				Token string `json:"token"`
			}
			if json.Unmarshal(data, &info) == nil && info.Port > 0 && probeAppMgmt(info.Port, info.Token) {
				app.mu.Lock()
				app.mgmtPort = info.Port
				app.mgmtToken = info.Token
				app.mu.Unlock()
				m.logger.Infof("[AppPlugin] %s mgmt endpoint ready on port %d", pluginID, info.Port)
				return
			}
		}
		time.Sleep(300 * time.Millisecond)
	}
	m.logger.Warnf("[AppPlugin] %s mgmt endpoint not ready within timeout", pluginID)
}

// probeAppMgmt 探测宿主管理端点是否真正在监听（/health 返回 200）
func probeAppMgmt(port int, token string) bool {
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/health", port), nil)
	if err != nil {
		return false
	}
	if token != "" {
		req.Header.Set("X-Auth-Token", token)
	}
	client := &http.Client{Timeout: 1 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// appMgmtCall 向应用型插件宿主发送管理命令（/app/show|hide|quit），幂等容错
func (m *Manager) appMgmtCall(app *AppPlugin, path string) error {
	app.mu.Lock()
	port := app.mgmtPort
	token := app.mgmtToken
	app.mu.Unlock()
	if port <= 0 {
		return fmt.Errorf("mgmt port not ready")
	}

	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), nil)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("X-Auth-Token", token)
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return nil
}

// FetchAppPluginJSON 向应用型插件管理端点发起 GET，并把 JSON 响应解码到 out。
// 供主程序只读消费插件数据（如笔记预览 /app/note）；插件未运行、端点未就绪时返回错误，
// 由调用方降级，不重试、不拉起插件。
func (m *Manager) FetchAppPluginJSON(pluginID, path string, out any) error {
	entry, err := m.GetPlugin(pluginID)
	if err != nil {
		return err
	}
	app, ok := entry.Plugin.(*AppPlugin)
	if !ok {
		return fmt.Errorf("plugin %s is not an app plugin", pluginID)
	}
	port, token, ok := app.getMgmtEndpoint()
	if !ok {
		return fmt.Errorf("mgmt endpoint not ready")
	}
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), nil)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("X-Auth-Token", token)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// removeMgmtPortFile 删除残留的 mgmt.port 文件（N-2）。
// 旧值会导致 waitAppMgmtPort 读到上一轮端口造成假 ready（后续 /app/show 连接拒绝）。
// Windows 下文件可能瞬态持锁，重试 3 次（间隔 100ms）；仍失败记 Warn 不静默——
// 假就绪风险可追踪，最终由 waitAppMgmtPort 的 HTTP 健康探测兜底防误判。
func removeMgmtPortFile(path, pluginID string, logger *utils.Logger) {
	for i := 0; i < 3; i++ {
		err := os.Remove(path)
		if err == nil || os.IsNotExist(err) {
			return
		}
		if i < 2 {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		logger.Warnf("[AppPlugin] %s remove stale mgmt.port failed after 3 retries: %v (假就绪风险，依赖 HTTP 探测兜底)", pluginID, err)
	}
}
