package pickup

// 全局快捷键（截图插件）：
//   - 配置持久化于插件自己的 plugin_config/hotkey.json（仅截图插件使用）；
//   - 注册由 hotkey_windows.go 在独立锁 OS 线程上完成（RegisterHotKey + 消息循环）；
//   - 触发后向前端 Emit "shot:trigger" 事件，由前端复用 startShot 流程进入全屏遮罩；
//   - 快捷键要求插件进程常驻才能全局生效，因此启用成功后接管驻留行为
//     （点 ✕ 隐藏到后台），关闭快捷键时恢复启动参数的原始驻留值。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// hotkeyEventTrigger 快捷键触发时推送给前端的事件名
const hotkeyEventTrigger = "shot:trigger"

// hotkeyDefaultAccelerator 默认建议的组合键（仅作 UI 占位提示，不落盘）
const hotkeyDefaultAccelerator = "Ctrl+Shift+A"

// hotkeySettings 快捷键配置（持久化）
type hotkeySettings struct {
	Enabled     bool   `json:"enabled"`
	Accelerator string `json:"accelerator"` // 规范形如 "Ctrl+Shift+A"；空 = 未设置
}

func (r *Runtime) hotkeySettingsPath() string {
	return filepath.Join(r.ConfigDir(), "hotkey.json")
}

// LoadHotkeySettings 读取快捷键配置（文件缺失/损坏时返回零值 = 关闭且未设置）
func (r *Runtime) LoadHotkeySettings() hotkeySettings {
	var st hotkeySettings
	data, err := os.ReadFile(r.hotkeySettingsPath())
	if err != nil {
		return st
	}
	_ = json.Unmarshal(data, &st)
	return st
}

// SaveHotkeySettings 持久化快捷键配置（原子写，避免并发写坏 JSON）
func (r *Runtime) SaveHotkeySettings(st hotkeySettings) error {
	if err := os.MkdirAll(r.ConfigDir(), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(r.hotkeySettingsPath(), data)
}

// ==================== 启停管理 ====================

// ApplyHotkeySettings 启动时应用持久化的快捷键配置：启用则注册并接管驻留
func (r *Runtime) ApplyHotkeySettings() {
	st := r.LoadHotkeySettings()
	if err := r.hotkeyApply(st.Enabled, st.Accelerator); err != nil && r.Logger != nil {
		r.Logger.Warnf("[Hotkey] apply failed: %v", err)
	}
}

// hotkeyApply 应用快捷键配置：先注销旧注册，再按需注册。
// 启用成功后 Resident=true（快捷键需要常驻后台才能全局生效）；关闭时恢复原始驻留值。
// 注册失败（被其他程序占用等）返回错误，配置已由调用方落盘，用户排除冲突后可重试。
func (r *Runtime) hotkeyApply(enabled bool, accelerator string) error {
	r.hotkeyMu.Lock()
	defer r.hotkeyMu.Unlock()

	if r.hotkeyReg != nil {
		r.hotkeyReg.stop()
		r.hotkeyReg = nil
	}
	r.hotkeyEnabled = false
	r.hotkeyAccel = ""

	if !enabled {
		r.Resident = r.residentOrig
		if r.Logger != nil {
			r.Logger.Info("[Hotkey] disabled, resident restored")
		}
		return nil
	}

	combo, err := ParseHotkeyCombo(accelerator)
	if err != nil {
		return err
	}
	accel := NormalizeAccelerator(accelerator)
	reg, err := registerGlobalHotkey(combo, func() { r.onHotkeyTrigger() })
	if err != nil {
		return err
	}
	r.hotkeyReg = reg
	r.hotkeyEnabled = true
	r.hotkeyAccel = accel
	r.Resident = true
	if r.Logger != nil {
		r.Logger.Infof("[Hotkey] registered: %s (resident enabled)", accel)
	}
	return nil
}

// onHotkeyTrigger 快捷键触发：通知前端进入截图流程（前端自行去重，遮罩激活时忽略）
func (r *Runtime) onHotkeyTrigger() {
	r.hotkeyMu.Lock()
	accel := r.hotkeyAccel
	r.hotkeyMu.Unlock()
	if r.WailsCtx() == nil {
		if r.Logger != nil {
			r.Logger.Warnf("[Hotkey] triggered (%s) but window context not ready", accel)
		}
		return
	}
	if r.Logger != nil {
		r.Logger.Infof("[Hotkey] triggered: %s", accel)
	}
	r.Emit(hotkeyEventTrigger, nil)
}

// ==================== 加速键解析 ====================

// hotkeyCombo 解析后的组合键（平台无关；VK 映射见 hotkey_windows.go）
type hotkeyCombo struct {
	Ctrl, Shift, Alt, Win bool
	Key                   string // "A" / "0" / "F5" / "Space" / "PrintScreen"
}

// ParseHotkeyCombo 解析 "Ctrl+Shift+A" 形式的加速键。
// 修饰键：Ctrl/Control、Shift、Alt、Win/Super/Meta；
// 主键：A-Z、0-9、F1-F12、Space、PrintScreen。
// F1-F12 与 PrintScreen 可单独使用，其余主键必须搭配至少一个修饰键。
func ParseHotkeyCombo(s string) (hotkeyCombo, error) {
	var c hotkeyCombo
	s = strings.TrimSpace(s)
	if s == "" {
		return c, fmt.Errorf("快捷键不能为空")
	}
	parts := strings.Split(s, "+")
	key := strings.TrimSpace(parts[len(parts)-1])
	norm, ok := normalizeHotkeyKey(key)
	if !ok {
		return c, fmt.Errorf("不支持的按键：%s", key)
	}
	c.Key = norm
	for _, p := range parts[:len(parts)-1] {
		switch strings.ToLower(strings.TrimSpace(p)) {
		case "ctrl", "control":
			c.Ctrl = true
		case "shift":
			c.Shift = true
		case "alt":
			c.Alt = true
		case "win", "super", "meta":
			c.Win = true
		default:
			return c, fmt.Errorf("不支持的修饰键：%s", strings.TrimSpace(p))
		}
	}
	if !c.Ctrl && !c.Shift && !c.Alt && !c.Win && !isModifierFreeKey(c.Key) {
		return c, fmt.Errorf("单个按键 %s 需搭配 Ctrl / Alt / Win 等修饰键", c.Key)
	}
	return c, nil
}

// NormalizeAccelerator 规范化加速键显示顺序：Ctrl+Shift+Alt+Win+主键。
// 解析失败时原样返回。
func NormalizeAccelerator(s string) string {
	c, err := ParseHotkeyCombo(s)
	if err != nil {
		return s
	}
	var parts []string
	if c.Ctrl {
		parts = append(parts, "Ctrl")
	}
	if c.Shift {
		parts = append(parts, "Shift")
	}
	if c.Alt {
		parts = append(parts, "Alt")
	}
	if c.Win {
		parts = append(parts, "Win")
	}
	return strings.Join(append(parts, c.Key), "+")
}

// normalizeHotkeyKey 主键名规范化（字母/数字大写，识别 Space、PrintScreen、F1-F12）
func normalizeHotkeyKey(k string) (string, bool) {
	k = strings.TrimSpace(k)
	switch strings.ToLower(k) {
	case " ", "space", "spacebar":
		return "Space", true
	case "printscreen", "print screen", "prtsc", "prtscn", "prscr":
		return "PrintScreen", true
	}
	if len(k) == 1 {
		u := strings.ToUpper(k)
		b := u[0]
		if (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') {
			return u, true
		}
		return "", false
	}
	u := strings.ToUpper(k)
	if isModifierFreeKey(u) {
		return u, true
	}
	return "", false
}

// isModifierFreeKey 可单独使用（无需修饰键）的按键：F1-F12、PrintScreen
func isModifierFreeKey(key string) bool {
	if strings.EqualFold(key, "PrintScreen") {
		return true
	}
	if len(key) >= 2 && key[0] == 'F' {
		n := 0
		for _, ch := range key[1:] {
			if ch < '0' || ch > '9' {
				return false
			}
			n = n*10 + int(ch-'0')
		}
		return n >= 1 && n <= 12
	}
	return false
}
