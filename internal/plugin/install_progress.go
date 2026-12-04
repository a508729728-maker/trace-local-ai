package plugin

import "time"

// InstallProgress 插件安装/升级进度事件。
// 大包（13MB–800MB）安装期间前端原本只有"安装中…"静态文案，无法判断是否卡死；
// 这里把「下载 → 验签 → 解压 → 注册 → 加载」五个阶段与下载百分比推给 UI。
type InstallProgress struct {
	PluginID string `json:"plugin_id"`
	Variant  string `json:"variant,omitempty"`
	// Stage 取值：download / verify / extract / register / load / done / failed
	Stage   string `json:"stage"`
	Percent int    `json:"percent"` // 0-100；failed 时为 -1
	Message string `json:"message,omitempty"`
	Ts      int64  `json:"ts"`
}

// SetInstallProgressEmitter 注入安装进度回调（由 Kernel 转发为 Wails 事件）。
func (m *Manager) SetInstallProgressEmitter(fn func(InstallProgress)) {
	m.installProgressMu.Lock()
	m.installProgressFn = fn
	m.installProgressMu.Unlock()
}

// emitInstallProgress 推送一条安装进度（未注入回调时静默跳过）。
func (m *Manager) emitInstallProgress(p InstallProgress) {
	m.installProgressMu.RLock()
	fn := m.installProgressFn
	m.installProgressMu.RUnlock()
	if fn == nil {
		return
	}
	p.Ts = time.Now().UnixMilli()
	fn(p)
}
