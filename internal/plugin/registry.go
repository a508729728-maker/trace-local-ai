package plugin

import (
	"fmt"
	"sync"

	pkgerrors "github.com/a508729728-maker/trace-local-ai/internal/errors"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// PluginState 插件状态
type PluginState int

const (
	StateUnloaded PluginState = iota
	StateLoaded
	StateRunning
	StateError
	// StateStopped 用户手动停止（Manual Stop）：与 StateError（异常崩溃 Crashed）完全独立。
	// 进入条件：仅用户在前端点击「停止」（StopPluginByUser）。
	// 语义：Patrol 巡逻兵与 HookRecovery 容灾恢复在此状态一律静默，绝不自动拉起；
	// 只有用户再次点击「启动」（StartPluginByUser）才会离开本状态并清除手动停止标记。
	StateStopped
)

func (s PluginState) String() string {
	switch s {
	case StateUnloaded:
		return "unloaded"
	case StateLoaded:
		return "loaded"
	case StateRunning:
		return "running"
	case StateError:
		return "error"
	case StateStopped:
		return "stopped"
	default:
		return "unknown"
	}
}

// Registry 插件注册表
type Registry struct {
	plugins map[string]*PluginEntry
	order   []string
	mu      sync.RWMutex
	logger  *utils.Logger
}

// PluginEntry 插件注册条目
type PluginEntry struct {
	Plugin Plugin
	Info   *PluginInfo
	State  PluginState
	Config map[string]interface{}
	Ctx    *PluginContext // 插件上下文（持有日志文件句柄，卸载/关闭时释放）
}

// NewRegistry 创建插件注册表实例
func NewRegistry(logger *utils.Logger) *Registry {
	return &Registry{
		plugins: make(map[string]*PluginEntry),
		order:   make([]string, 0),
		logger:  logger,
	}
}

// Register 注册插件
func (r *Registry) Register(plugin Plugin, info *PluginInfo) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.plugins[plugin.ID()]; exists {
		return fmt.Errorf("plugin already registered: %s", plugin.ID())
	}

	entry := &PluginEntry{
		Plugin: plugin,
		Info:   info,
		State:  StateUnloaded,
		Config: make(map[string]interface{}),
	}

	r.plugins[plugin.ID()] = entry
	r.order = append(r.order, plugin.ID())
	r.logger.Infof("[Registry] Plugin registered: %s (%s v%s)", plugin.ID(), plugin.Name(), plugin.Version())
	return nil
}

// Unregister 注销插件
// 死锁修复：不得在持有写锁期间调用 entry.Plugin.Stop()——AppPlugin.Stop 链路
// （CloseAppPlugin → resolvePluginID → Registry.ResolveKey）会回调 r.mu.RLock()，
// 同一 goroutine 持写锁再请求读锁会永久阻塞，表现为卸载 App 型插件（剪贴板/拾趣）时
// 前端永远停在「卸载中…」。因此先在锁内摘除注册表条目，释放锁后再调幂等 Stop 清理进程。
func (r *Registry) Unregister(pluginID string) error {
	r.mu.Lock()

	pluginID = r.resolveKeyLocked(pluginID)

	entry, exists := r.plugins[pluginID]
	if !exists {
		r.mu.Unlock()
		return fmt.Errorf("plugin not found: %s", pluginID)
	}

	// P1-8：对任意状态都要幂等 Stop()（cancel ctx + 关闭 RPC + 杀进程树），
	// 确保卸载时非 Running 状态残留的子进程/连接被清理，不留孤儿进程；
	// 但必须在锁外执行（见函数注释的死锁链）
	delete(r.plugins, pluginID)
	for i, id := range r.order {
		if id == pluginID {
			r.order = append(r.order[:i], r.order[i+1:]...)
			break
		}
	}
	r.mu.Unlock()

	if err := entry.Plugin.Stop(); err != nil {
		// 升级/重装链路会先 stop 再注册：插件侧返回"未安装"属幂等清理的正常结果，
		// 记为 info；其它 stop 失败仍是 error，避免真实故障被降噪掩盖。
		if pkgerrors.GetCode(err) == pkgerrors.ErrPluginNotInstalled {
			r.logger.Infof("[Registry] Plugin %s already uninstalled, stop cleanup skipped: %v", pluginID, err)
		} else {
			r.logger.Errorf("[Registry] Failed to stop plugin %s: %v", pluginID, err)
		}
	}

	// 注销必须同步关闭插件上下文：Ctx 的 logger（ownsLogger）持有
	// plugins/<id>/runtime_cache/logs 下日志文件的写句柄，仅 delete(entry) 而不 Close
	// 会把句柄泄漏到主进程退出——此后对该插件目录的 RemoveAll/rename 全部
	// "Access is denied"，且卸载路径的 configManager.Delete 会把未上锁文件
	// （含 lancedb_go.dll）先行删掉形成半删除目录（2026-11-13 智能工坊卸载重装事故根因）。
	// 升级链路已先经 releasePluginContext（TakeCtx 置空 entry.Ctx）时此处为幂等 no-op。
	if entry.Ctx != nil {
		entry.Ctx.Close()
		entry.Ctx = nil
	}

	r.logger.Infof("[Registry] Plugin unregistered: %s", pluginID)
	return nil
}

// ResolveKey 将外部插件标识（注册键或内部工厂 id）解析为注册表权威键。
// 商城安装后注册键为商店行 id（如 4），但主程序/前端仍可能以工厂 id（如 vector/preview）引用，
// 统一在此归一化，避免 "plugin not found: vector" 导致功能不可用。
func (r *Registry) ResolveKey(pluginID string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.resolveKeyLocked(pluginID)
}

// resolveKeyLocked 内部实现（调用方必须持有读锁或写锁）
func (r *Registry) resolveKeyLocked(pluginID string) string {
	if _, ok := r.plugins[pluginID]; ok {
		return pluginID
	}
	for _, entry := range r.plugins {
		if entry.Info != nil && entry.Info.InternalID == pluginID {
			return entry.Plugin.ID()
		}
	}
	return pluginID
}

// Get 获取插件条目（支持注册键与内部工厂 id 双向查找）
func (r *Registry) Get(pluginID string) (*PluginEntry, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	entry, ok := r.plugins[r.resolveKeyLocked(pluginID)]
	return entry, ok
}

// StateOf 原子读取插件状态（CONC-001 调用方封口）。
// 返回值拷贝，不暴露 entry 指针，调用方无需也不得再自行读 entry.State。
func (r *Registry) StateOf(pluginID string) PluginState {
	r.mu.RLock()
	defer r.mu.RUnlock()

	entry, ok := r.plugins[r.resolveKeyLocked(pluginID)]
	if !ok {
		return StateUnloaded
	}
	return entry.State
}

// CtxOf 原子读取插件上下文（只读用途，不返回可写引用）。
func (r *Registry) CtxOf(pluginID string) *PluginContext {
	r.mu.RLock()
	defer r.mu.RUnlock()

	entry, ok := r.plugins[r.resolveKeyLocked(pluginID)]
	if !ok {
		return nil
	}
	return entry.Ctx
}

// SetCtx 原子替换插件上下文（替代裸 entry.Ctx = ctx 的无锁写）。
func (r *Registry) SetCtx(pluginID string, ctx *PluginContext) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	pluginID = r.resolveKeyLocked(pluginID)
	entry, ok := r.plugins[pluginID]
	if !ok {
		return false
	}
	entry.Ctx = ctx
	return true
}

// TakeCtx 原子摘取并清空插件上下文，返回旧值。
// 调用方必须在锁外对返回值 Close()：Close 会做文件句柄释放（IO），
// 不得在持有 registry 写锁期间执行。
func (r *Registry) TakeCtx(pluginID string) *PluginContext {
	r.mu.Lock()
	defer r.mu.Unlock()

	pluginID = r.resolveKeyLocked(pluginID)
	entry, ok := r.plugins[pluginID]
	if !ok || entry.Ctx == nil {
		return nil
	}
	ctx := entry.Ctx
	entry.Ctx = nil
	return ctx
}

// SetState 设置插件状态
func (r *Registry) SetState(pluginID string, state PluginState) {
	r.SetStateWithReason(pluginID, state, "")
}

// SetStateWithReason 设置插件状态并附带错误原因（供前端展示和日志排查）
func (r *Registry) SetStateWithReason(pluginID string, state PluginState, reason string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	pluginID = r.resolveKeyLocked(pluginID)

	if entry, ok := r.plugins[pluginID]; ok {
		entry.State = state
		if reason != "" && state == StateError {
			r.logger.Errorf("[Registry] Plugin state changed: %s -> %s (reason: %s)", pluginID, state.String(), reason)
		} else {
			r.logger.Infof("[Registry] Plugin state changed: %s -> %s", pluginID, state.String())
		}
	}
}

// SetConfig 设置插件配置
func (r *Registry) SetConfig(pluginID string, config map[string]interface{}) {
	r.mu.Lock()
	defer r.mu.Unlock()

	pluginID = r.resolveKeyLocked(pluginID)

	if entry, ok := r.plugins[pluginID]; ok {
		entry.Config = config
	}
}

// PluginEntryDTO 插件条目数据传输对象（用于前端序列化）
type PluginEntryDTO struct {
	Plugin interface{}            `json:"Plugin"`
	Info   *PluginInfo            `json:"Info"`
	State  PluginState            `json:"State"`
	Config map[string]interface{} `json:"Config"`
}

// ListAll 列出所有已注册插件（内部使用，按注册顺序返回）
func (r *Registry) ListAll() []*PluginEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()

	entries := make([]*PluginEntry, 0, len(r.plugins))
	for _, pluginID := range r.order {
		entry, ok := r.plugins[pluginID]
		if !ok {
			continue
		}
		entries = append(entries, entry)
	}
	return entries
}

// ListAllDTO 列出所有已注册插件（用于前端，按注册顺序返回）
func (r *Registry) ListAllDTO() []*PluginEntryDTO {
	r.mu.RLock()
	defer r.mu.RUnlock()

	entries := make([]*PluginEntryDTO, 0, len(r.plugins))
	for _, pluginID := range r.order {
		entry, ok := r.plugins[pluginID]
		if !ok {
			continue
		}
		entries = append(entries, &PluginEntryDTO{
			Plugin: map[string]string{
				"id":      entry.Plugin.ID(),
				"name":    entry.Plugin.Name(),
				"version": entry.Plugin.Version(),
			},
			Info:   entry.Info,
			State:  entry.State,
			Config: entry.Config,
		})
	}
	return entries
}

func (r *Registry) resolveDependencyRecursive(pluginID string, visited map[string]bool, resolved *[]string) error {
	if visited[pluginID] {
		return fmt.Errorf("circular dependency detected: %s", pluginID)
	}

	entry, exists := r.plugins[pluginID]
	if !exists {
		return fmt.Errorf("dependency not satisfied: %s", pluginID)
	}

	visited[pluginID] = true

	for _, depID := range entry.Plugin.Dependencies() {
		if !visited[depID] {
			if err := r.resolveDependencyRecursive(depID, visited, resolved); err != nil {
				return err
			}
		}
	}

	delete(visited, pluginID)
	*resolved = append(*resolved, pluginID)
	return nil
}
