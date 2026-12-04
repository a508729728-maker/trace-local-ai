package pickup

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// Runtime 拾趣宿主运行时：解析命令行参数 → 目录/日志/历史库/管理HTTP
// 一个拾趣宿主进程服务一个应用型插件（--plugin-id 指定），进程即插件窗口。
type Runtime struct {
	PluginID   string // 商城注册表键（数字，如 5），用于定位插件目录
	InternalID string // 工厂 id（如 nav/vector），用于行为判定与配置查找
	PluginsDir string
	PluginDir  string // plugins/<id> 绝对路径
	Resident   bool
	Standalone bool // 独立运行（双击 exe 裸跑，无主程序参数）
	Version    string
	Logger     *utils.Logger

	// PreCloseFlush 开启后，非驻留窗口关闭时先请前端落盘再放行（笔记等自动保存类插件）
	PreCloseFlush bool

	wailsCtx       context.Context
	mu             sync.Mutex
	forceQuit      bool
	closeFlushSent bool // 已拦截过一次关闭并等待前端回执
	token          string
	port           int
	mgmtSrv        *http.Server
	history        *HistoryStore
	nav            *NavStore
	notes          *NotesStore
	closed         bool
	windowHidden   bool      // 窗口当前是否被隐藏（常驻插件隐藏时前端释放列表/图片内存）
	lastFreeAt     time.Time // 上次归还堆内存时间（节流，避免截图等高频隐藏/显示触发频繁 GC）

	// 全局屏幕取色会话状态（ColorPicker）
	pickMu     sync.Mutex
	picking    bool
	pickCancel bool
	pickTick   atomic.Int64 // 取色轮询心跳（ms），用于异常会话自愈

	// 全屏遮罩截图会话状态（ShotOverlay）
	shotMu     sync.Mutex
	shooting   bool
	shotCancel bool
	shotTick   atomic.Int64

	// 父进程 RPC（主程序权威数据源通道）：主程序启动宿主时下发地址 + 会话令牌，
	// 宿主据此拉取全局大模型配置等动态数据；独立裸跑时为空 → 降级为本地配置读取。
	parentRPCAddr  string
	parentRPCToken string
	rpcMu          sync.Mutex
	rpcClient      *plugin.ParentRPCClient

	// 全局快捷键（截图插件）：注册状态与启动参数的原始驻留值。
	// 快捷键需要进程常驻才能全局生效，启用成功后接管 Resident；关闭时恢复 residentOrig。
	hotkeyMu      sync.Mutex
	hotkeyReg     *hotkeyRegistration
	hotkeyEnabled bool
	hotkeyAccel   string
	residentOrig  bool

	// 主程序激活聚合搜索结果的"待打开条目"（冷启动竞态兜底）：
	// mgmt HTTP 就绪早于 Wails 前端 EventsOn 绑定，直接 Emit 会丢事件；
	// 这里缓存最近一条，前端初始化完成后经 ConsumePendingOpenItem 主动取走。
	pendingMu   sync.Mutex
	pendingItem map[string]string
}

// AppVersion 笔记插件版本号（窗口标题与前端品牌区显示）。
// 单一版本源 = internal/plugin/version.go 的 VersionNotesPlugin，打包脚本据此校验一致性。
const AppVersion = plugin.VersionNotesPlugin

// NewFromArgs 解析启动参数并构建运行时（不做 IO）。
// 主程序托管：--plugin-id / --plugins-dir 必传（<插件id>-plugin.exe 约定拉起）。
// 独立运行（双击 exe 裸跑）：缺参时回落 defaultPluginID + exe 所在目录，
// 数据落在 <exe目录>/<插件id>/，保证插件包解压即可用。
func NewFromArgs(args []string, defaultPluginID string) (*Runtime, error) {
	rt := &Runtime{Version: AppVersion}
	for _, arg := range args[1:] {
		switch {
		case strings.HasPrefix(arg, "--plugin-id="):
			rt.PluginID = strings.TrimPrefix(arg, "--plugin-id=")
		case strings.HasPrefix(arg, "--internal-id="):
			rt.InternalID = strings.TrimPrefix(arg, "--internal-id=")
		case strings.HasPrefix(arg, "--plugins-dir="):
			rt.PluginsDir = strings.TrimPrefix(arg, "--plugins-dir=")
		case strings.HasPrefix(arg, "--resident="):
			rt.Resident = strings.TrimPrefix(arg, "--resident=") == "true"
		case strings.HasPrefix(arg, "--parent-rpc="):
			rt.parentRPCAddr = strings.TrimPrefix(arg, "--parent-rpc=")
		case strings.HasPrefix(arg, "--session-token="):
			rt.parentRPCToken = strings.TrimPrefix(arg, "--session-token=")
		}
	}
	// 会话令牌优先从环境变量读取（避免长期驻留命令行被进程列表窥探），
	// 命令行 --session-token 仅为兼容旧版主程序。
	if v := os.Getenv("HCJ_PARENT_SESSION_TOKEN"); v != "" {
		rt.parentRPCToken = v
	}
	if rt.PluginID == "" {
		if defaultPluginID == "" {
			return nil, fmt.Errorf("拾趣宿主缺少 --plugin-id 参数")
		}
		rt.PluginID = defaultPluginID
		rt.Standalone = true
	}
	// 工厂 id 缺省时回退 PluginID（独立运行/旧版主程序未传 --internal-id 场景）
	if rt.InternalID == "" {
		rt.InternalID = rt.PluginID
	}
	if rt.PluginsDir == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("独立运行定位 exe 目录失败: %w", err)
		}
		rt.PluginsDir = filepath.Dir(exe)
	}
	rt.PluginDir = filepath.Join(rt.PluginsDir, rt.PluginID)
	rt.residentOrig = rt.Resident
	return rt, nil
}

// ErrSingleInstance 独立模式单实例冲突：既有实例窗口已被激活，调用方应静默退出
var ErrSingleInstance = errors.New("pickup: standalone single instance already running")

// Init 初始化：目录/日志/历史库/管理HTTP，并写入 mgmt.port 供主程序发现
func (r *Runtime) Init() error {
	r.ensureDirs()

	// 1. 日志（插件独立日志目录）
	logDir := r.LogDir()
	r.Logger = utils.NewLoggerWithDir(logDir)
	r.Logger.Infof("[Pickup] Host starting: plugin=%s internal=%s resident=%v", r.PluginID, r.InternalID, r.Resident)

	// 2. 独立模式单实例保护：必须先于管理 HTTP——startMgmtServer 会覆盖写 mgmt.port，
	// 第二实例若晚于它退出，会把第一实例的端口文件覆盖成无效端口（外部探活/退出脚本失联）。
	// 冲突时激活既有窗口并返回 ErrSingleInstance。
	if r.Standalone && !AcquireSingleInstance(r.PluginDir, pluginDisplayName(r.InternalID)) {
		r.Logger.Infof("[Pickup] standalone: existing instance active, window re-activated, exiting")
		return ErrSingleInstance
	}

	// 3. 历史库
	hs, err := OpenHistory(r.CacheDir())
	if err != nil {
		r.Logger.Warnf("[Pickup] History store init failed (degraded): %v", err)
	} else {
		hs.SetLogger(r.Logger) // N-3：DB 写失败可追踪
		r.history = hs
		r.Logger.Infof("[Pickup] History store ready: %s", r.CacheDir())
	}

	// 4. 管理 HTTP 服务（主程序 /app/show|hide|quit + 健康探针）
	if err := r.startMgmtServer(); err != nil {
		r.Logger.Warnf("[Pickup] Mgmt server failed (degraded): %v", err)
	}
	return nil
}

func (r *Runtime) ensureDirs() {
	for _, d := range []string{r.PluginDir, r.ModelDir(), r.ConfigDir(), r.CacheDir(), r.LogDir()} {
		_ = os.MkdirAll(d, 0755)
	}
}

// ==================== 路径 ====================

func (r *Runtime) ModelDir() string  { return filepath.Join(r.PluginDir, "model") }
func (r *Runtime) ConfigDir() string { return filepath.Join(r.PluginDir, "plugin_config") }
func (r *Runtime) CacheDir() string  { return filepath.Join(r.PluginDir, "runtime_cache") }
func (r *Runtime) LogDir() string    { return filepath.Join(r.PluginDir, "runtime_cache", "logs") }
func (r *Runtime) HistoryDir() string {
	return filepath.Join(r.PluginDir, "runtime_cache", "history")
}

// sharedOCRDir 全插件共享的 OCR 资源根目录（模型 + 引擎选择）。
// 托管模式：<主程序根>/data/ocr_models —— 插件卸载不影响共享资源，避免重复下载；
// 独立裸跑：<exe目录>/ocr_models（此时各 exe 目录本就相互独立）。
func (r *Runtime) sharedOCRDir() string {
	if r.PluginsDir == "" {
		return "ocr_models"
	}
	if r.Standalone {
		return filepath.Join(r.PluginsDir, "ocr_models")
	}
	return filepath.Join(filepath.Dir(r.PluginsDir), "data", "ocr_models")
}

// ==================== Wails 上下文 ====================

func (r *Runtime) SetWailsCtx(ctx context.Context) {
	r.mu.Lock()
	r.wailsCtx = ctx
	r.mu.Unlock()
}

func (r *Runtime) WailsCtx() context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.wailsCtx
}

// Emit 向前端推送事件（nil ctx 时静默丢弃）
func (r *Runtime) Emit(event string, data interface{}) {
	if ctx := r.WailsCtx(); ctx != nil {
		runtime.EventsEmit(ctx, event, data)
	}
}

// ==================== 窗口控制（供 mgmt 与 API 调用） ====================

func (r *Runtime) ShowWindow() {
	if ctx := r.WailsCtx(); ctx != nil {
		r.mu.Lock()
		r.windowHidden = false
		r.mu.Unlock()
		runtime.WindowShow(ctx)
		r.Logger.Infof("[Pickup] Window shown")
		// 通知前端重建列表：隐藏期间剪贴板事件只标记脏状态，不在后台渲染
		r.Emit("pickup:window-shown", nil)
	}
}

func (r *Runtime) HideWindow() {
	if ctx := r.WailsCtx(); ctx != nil {
		r.mu.Lock()
		r.windowHidden = true
		freeHeap := time.Since(r.lastFreeAt) > time.Minute // 节流：截图等高频隐藏场景不反复触发全量 GC
		if freeHeap {
			r.lastFreeAt = time.Now()
		}
		r.mu.Unlock()
		runtime.WindowHide(ctx)
		r.Logger.Infof("[Pickup] Window hidden (resident)")
		// 通知前端释放列表 DOM 与图片引用：常驻隐藏时仍保留上百张已解码图片是常驻内存大头
		r.Emit("pickup:window-hidden", nil)
		// 隐藏后主动归还空闲堆：图像/OCR 处理过的高水位堆若不归还，常驻进程会在任务管理器
		// 长期显示数百 MB 占用。异步执行避免阻塞隐藏动作。
		if freeHeap {
			go debug.FreeOSMemory()
		}
	}
}

// WindowHidden 窗口是否处于隐藏态（前端初始化时主动查询，兜底漏发的事件）
func (r *Runtime) WindowHidden() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.windowHidden
}

// 关窗落盘：主程序先拦截关闭并通知前端保存，前端保存完成后回执放行
const (
	closeFlushEvent   = "pickup:before-close" // 请求前端落盘的事件名
	flushCloseMaxWait = 1500 * time.Millisecond
)

// RequestQuit 请求退出（先置 forceQuit 再 Quit，绕过 OnBeforeClose 拦截）
func (r *Runtime) RequestQuit() { r.ForceQuit() }

// ForceQuit 置位退出标记并退出进程（不再触发关窗拦截）
func (r *Runtime) ForceQuit() {
	r.mu.Lock()
	r.forceQuit = true
	ctx := r.wailsCtx
	r.mu.Unlock()
	if ctx != nil {
		runtime.Quit(ctx)
	} else {
		os.Exit(0)
	}
}

// ReadyToClose 前端完成关窗落盘后回执：确认退出（常驻/未在关窗流程中时为无操作）
func (r *Runtime) ReadyToClose() {
	r.mu.Lock()
	needQuit := r.closeFlushSent && !r.forceQuit
	r.mu.Unlock()
	if needQuit {
		r.ForceQuit()
	}
}

// ShouldBlockClose 判断窗口关闭事件是否拦截：
//   - 常驻模式：隐藏窗口并请前端落盘，进程驻留；
//   - 非驻留且开启 PreCloseFlush：首次拦截并请求前端保存，保存完成后由
//     ReadyToClose 放行；前端无响应时 flushCloseMaxWait 后强制放行，避免关不掉窗口；
//   - 其余情况：直接放行。
func (r *Runtime) ShouldBlockClose() bool {
	r.mu.Lock()
	if r.forceQuit {
		r.mu.Unlock()
		return false
	}
	if r.Resident {
		ctx := r.wailsCtx
		r.mu.Unlock()
		if ctx != nil {
			runtime.EventsEmit(ctx, closeFlushEvent)
		}
		go r.HideWindow()
		return true
	}
	if !r.PreCloseFlush || r.closeFlushSent {
		r.mu.Unlock()
		return false
	}
	r.closeFlushSent = true
	ctx := r.wailsCtx
	r.mu.Unlock()
	if ctx == nil {
		return false
	}
	runtime.EventsEmit(ctx, closeFlushEvent)
	time.AfterFunc(flushCloseMaxWait, func() { r.ForceQuit() })
	return true
}

func (r *Runtime) History() *HistoryStore { return r.history }

// Nav 惰性打开导航库（仅网址导航插件使用；失败返回 nil，由绑定层报"导航库未初始化"）
func (r *Runtime) Nav() *NavStore {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.nav != nil {
		return r.nav
	}
	ns, err := OpenNavStore(r.CacheDir())
	if err != nil {
		if r.Logger != nil {
			r.Logger.Warnf("[Pickup] Nav store init failed: %v", err)
		}
		return nil
	}
	r.nav = ns
	if r.Logger != nil {
		r.Logger.Infof("[Pickup] Nav store ready: %s", ns.Path())
	}
	return ns
}

// Notes 惰性打开笔记库（仅桌面笔记插件使用；失败返回 nil，由绑定层报"笔记库未初始化"）
func (r *Runtime) Notes() *NotesStore {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.notes != nil {
		return r.notes
	}
	st, err := OpenNotes(r.CacheDir())
	if err != nil {
		if r.Logger != nil {
			r.Logger.Warnf("[Pickup] Notes store init failed: %v", err)
		}
		return nil
	}
	r.notes = st
	if r.Logger != nil {
		r.Logger.Infof("[Pickup] Notes store ready: %s", st.Path())
	}
	return st
}

// ==================== 父进程 RPC ====================

// parentRPC 返回父进程 RPC 客户端（惰性拨号并缓存）。
// 主程序未下发地址（独立裸跑）或拨号失败时返回 nil，由调用方降级为本地配置读取。
// 拨号失败不缓存：主程序可能尚未就绪（冷启动竞态），下次调用重试。
func (r *Runtime) parentRPC() *plugin.ParentRPCClient {
	if r.parentRPCAddr == "" {
		return nil
	}
	r.rpcMu.Lock()
	defer r.rpcMu.Unlock()
	if r.rpcClient != nil {
		return r.rpcClient
	}
	client, err := plugin.NewParentRPCClient(r.parentRPCAddr, r.parentRPCToken)
	if err != nil {
		if r.Logger != nil {
			r.Logger.Warnf("[Pickup] parent RPC dial failed (will retry): %v", err)
		}
		return nil
	}
	r.rpcClient = client
	if r.Logger != nil {
		r.Logger.Infof("[Pickup] parent RPC connected: %s", r.parentRPCAddr)
	}
	return client
}

// resetParentRPC 丢弃已失效的连接（调用失败后由数据同步触发，下次重拨）。
// 不重置令牌/地址：同一主程序会话内重连可复用；主程序重启后需由主程序重新拉起插件。
func (r *Runtime) resetParentRPC() {
	r.rpcMu.Lock()
	defer r.rpcMu.Unlock()
	if r.rpcClient != nil {
		_ = r.rpcClient.Close()
		r.rpcClient = nil
	}
}

// ==================== 管理 HTTP ====================

// ActivateExistingInstance 托管模式下检测本插件是否已有存活实例：
// 存活则唤起其窗口并返回 true（调用方应直接退出当前进程）。
// 背景：快捷键启用后插件常驻后台，此时主程序重启或用户重复启动会造成多开——
// 新实例注册快捷键必然冲突，且 mgmt.port 被覆盖导致主程序失联，故启动前先做防重。
func (r *Runtime) ActivateExistingInstance() bool {
	if r.Standalone || r.PluginsDir == "" {
		return false
	}
	data, err := os.ReadFile(filepath.Join(r.CacheDir(), "mgmt.port"))
	if err != nil {
		return false
	}
	var info struct {
		Port  int    `json:"port"`
		Token string `json:"token"`
	}
	if json.Unmarshal(data, &info) != nil || info.Port == 0 {
		return false
	}
	call := func(path string) bool {
		req, err := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d%s", info.Port, path), nil)
		if err != nil {
			return false
		}
		req.Header.Set("X-Auth-Token", info.Token)
		client := &http.Client{Timeout: 800 * time.Millisecond}
		resp, err := client.Do(req)
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	}
	// 健康探测失败 = 端口文件是崩溃残留，按正常启动处理
	if !call("/health") {
		return false
	}
	call("/app/show")
	if r.Logger != nil {
		r.Logger.Infof("[Pickup] existing instance alive on :%d, activated and exiting", info.Port)
	}
	return true
}

func (r *Runtime) startMgmtServer() error {
	tokenBytes := make([]byte, 16)
	if _, err := rand.Read(tokenBytes); err != nil {
		return err
	}
	r.token = hex.EncodeToString(tokenBytes)

	mux := http.NewServeMux()
	mux.HandleFunc("/health", r.auth(func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	mux.HandleFunc("/live", r.auth(func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	mux.HandleFunc("/ready", r.auth(func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	mux.HandleFunc("/app/show", r.auth(func(w http.ResponseWriter, req *http.Request) {
		go r.ShowWindow()
		w.WriteHeader(http.StatusOK)
	}))
	mux.HandleFunc("/app/hide", r.auth(func(w http.ResponseWriter, req *http.Request) {
		go r.HideWindow()
		w.WriteHeader(http.StatusOK)
	}))
	mux.HandleFunc("/app/quit", r.auth(func(w http.ResponseWriter, req *http.Request) {
		go r.RequestQuit()
		w.WriteHeader(http.StatusOK)
	}))
	// 主程序聚合搜索：仅注册了本地搜索能力的插件（InternalID 命中 appSearchProviders）返回 200，
	// 未注册插件由 handler 返回 404，主程序静默跳过，不产生任何日志噪音。
	mux.HandleFunc("/app/search", r.auth(r.handleAppSearch))
	// 主程序激活搜索结果：唤起窗口并把定位请求（笔记 ID 等）转发给插件前端
	mux.HandleFunc("/app/open-item", r.auth(r.handleAppOpenItem))
	// 主程序只读预览：返回单篇笔记标题与 Markdown 正文（笔记数据归插件所有，主程序不直连笔记库）
	mux.HandleFunc("/app/note", r.auth(r.handleAppNote))

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	r.port = ln.Addr().(*net.TCPAddr).Port

	r.mgmtSrv = &http.Server{Handler: mux}
	go r.mgmtSrv.Serve(ln)

	// 写入端口文件供主程序发现（runtime_cache/mgmt.port）
	portInfo, _ := json.Marshal(map[string]interface{}{"port": r.port, "token": r.token})
	_ = os.WriteFile(filepath.Join(r.CacheDir(), "mgmt.port"), portInfo, 0644)
	r.Logger.Infof("[Pickup] Mgmt server on 127.0.0.1:%d", r.port)
	return nil
}

func (r *Runtime) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		if r.token != "" {
			// 恒定时间比较：避免逐字符提前返回带来的时序侧信道（SEC-010）
			got := req.Header.Get("X-Auth-Token")
			if subtle.ConstantTimeCompare([]byte(got), []byte(r.token)) != 1 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}
		next(w, req)
	}
}

// ==================== 关闭 ====================

func (r *Runtime) Close() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	mgmt := r.mgmtSrv
	hs := r.history
	nav := r.nav
	notes := r.notes
	r.mu.Unlock()

	r.rpcMu.Lock()
	rpc := r.rpcClient
	r.rpcClient = nil
	r.rpcMu.Unlock()

	if mgmt != nil {
		_ = mgmt.Close()
	}
	if rpc != nil {
		_ = rpc.Close()
	}
	// 删除 mgmt.port 防残留：否则主程序下次启动会读到本进程的死端口，造成假 ready
	_ = os.Remove(filepath.Join(r.CacheDir(), "mgmt.port"))
	if hs != nil {
		_ = hs.Close()
	}
	if nav != nil {
		_ = nav.Close()
	}
	if notes != nil {
		_ = notes.Close()
	}
	if r.Logger != nil {
		r.Logger.Info("[Pickup] Host shutting down")
		r.Logger.Close()
	}
}
