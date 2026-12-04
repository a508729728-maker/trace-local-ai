package pickup

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// ClipboardSettings 剪贴板插件设置（plugin_config/clipboard.json）
type ClipboardSettings struct {
	MaxKeep   int  `json:"max_keep"`   // 非置顶条目保留上限（写入后自动裁剪）
	CleanDays int  `json:"clean_days"` // 自动清理 N 天前记录（0=关闭）
	OCRSearch bool `json:"ocr_search"` // 图片 OCR 文字入库供搜索
}

const (
	clipboardSettingsFile = "clipboard.json"
	clipboardMaxCleanDays = 365
)

// clipboardKeepTiers 保留条数可选档位（设置页三档，默认第一档 50）
var clipboardKeepTiers = []int{50, 200, 500}

// clipboardSettingsPath 设置文件路径
func (r *Runtime) clipboardSettingsPath() string {
	return filepath.Join(r.ConfigDir(), clipboardSettingsFile)
}

// LoadClipboardSettings 读取设置（缺省：容量 50 / 不按天数清理 / OCR 检索开启）
func (r *Runtime) LoadClipboardSettings() ClipboardSettings {
	st := ClipboardSettings{MaxKeep: HistoryDefaultMaxKeep, CleanDays: 0, OCRSearch: true}
	if data, err := os.ReadFile(r.clipboardSettingsPath()); err == nil {
		_ = json.Unmarshal(data, &st)
	}
	st.MaxKeep = clampClipboardKeep(st.MaxKeep)
	st.CleanDays = clampClipboardCleanDays(st.CleanDays)
	return st
}

// SaveClipboardSettings 保存设置（写入前夹紧取值范围）
func (r *Runtime) SaveClipboardSettings(st ClipboardSettings) error {
	st.MaxKeep = clampClipboardKeep(st.MaxKeep)
	st.CleanDays = clampClipboardCleanDays(st.CleanDays)
	if err := os.MkdirAll(r.ConfigDir(), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(&st, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(r.clipboardSettingsPath(), data, 0644)
}

// clampClipboardKeep 容量夹紧到预设档位（0 回落默认；旧版自定义值取最接近的档位）
func clampClipboardKeep(n int) int {
	if n <= 0 {
		return clipboardKeepTiers[0]
	}
	best := clipboardKeepTiers[0]
	for _, tier := range clipboardKeepTiers {
		if absInt(n-tier) < absInt(n-best) {
			best = tier
		}
	}
	return best
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// clampClipboardCleanDays 清理天数夹紧（0~365，负数视为关闭）
func clampClipboardCleanDays(n int) int {
	if n <= 0 {
		return 0
	}
	if n > clipboardMaxCleanDays {
		return clipboardMaxCleanDays
	}
	return n
}
