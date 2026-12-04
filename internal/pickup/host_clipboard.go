package pickup

import (
	"encoding/base64"
)

// ==================== 剪贴板设置 ====================

// ClipboardSettingsGet 读取剪贴板设置（容量/清理天数/OCR 检索开关）
func (s *HostService) ClipboardSettingsGet() ClipboardSettings {
	return s.rt.LoadClipboardSettings()
}

// ClipboardSettingsSave 保存设置并立即生效（按新容量裁剪 + 按天数清理过期记录）
func (s *HostService) ClipboardSettingsSave(st ClipboardSettings) error {
	if err := s.rt.SaveClipboardSettings(st); err != nil {
		return err
	}
	if hs := s.rt.History(); hs != nil {
		hs.SetMaxKeep(st.MaxKeep)
		if n, err := hs.PruneOlderThan(st.CleanDays); err != nil {
			s.rt.Logger.Warnf("[Clipboard] PruneOlderThan failed: %v", err)
		} else if n > 0 {
			s.rt.Logger.Infof("[Clipboard] Settings cleanup removed %d item(s) older than %dd", n, st.CleanDays)
		}
	}
	return nil
}

// ==================== 剪贴板 ====================

// ClipboardCopyText 复制文本到系统剪贴板
func (s *HostService) ClipboardCopyText(text string) error {
	return CopyText(text)
}

// ClipboardCopyImageFromPath 将历史图片复制到系统剪贴板
func (s *HostService) ClipboardCopyImageFromPath(path string) error {
	return CopyImageFromPath(path)
}

// ClipboardReadText 读取当前剪贴板文本（OCR 粘贴识别用）
func (s *HostService) ClipboardReadText() (string, error) {
	return ReadText()
}

// ClipboardSetPaused 暂停/恢复剪贴板历史采集
func (s *HostService) ClipboardSetPaused(paused bool) {
	if s.clip != nil {
		s.clip.setPaused(paused)
	}
}

// ClipboardIsPaused 剪贴板采集是否暂停
func (s *HostService) ClipboardIsPaused() bool {
	if s.clip == nil {
		return false
	}
	return s.clip.isPaused()
}

// ReadText 读取剪贴板文本（无内容返回空串）
func ReadText() (string, error) {
	if err := clipboardInit(); err != nil {
		return "", err
	}
	return string(clipboardReadText()), nil
}

// ClipboardReadImage 读取剪贴板图片（PNG），非图片返回空串
func (s *HostService) ClipboardReadImage() (string, error) {
	data, err := clipboardReadImage()
	if err != nil || len(data) == 0 {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(data), nil
}
