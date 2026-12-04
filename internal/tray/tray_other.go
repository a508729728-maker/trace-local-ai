//go:build !windows

package tray

import "github.com/getlantern/systray"

// 非 Windows 平台沿用 getlantern/systray（托盘菜单能力足够，且无需 Win32 实现）。
func startPlatform(t *Tray) {
	go func() {
		defer func() {
			// 托盘初始化异常（图标资源缺失等）不阻断主程序
			_ = recover()
		}()
		systray.Run(t.onReady, func() {})
	}()
}

func (t *Tray) onReady() {
	systray.SetIcon(t.icon)
	systray.SetTooltip("合橱瑰・寻迹")

	mShow := systray.AddMenuItem("打开主界面", "从托盘恢复主窗口")
	systray.AddSeparator()
	mQuit := systray.AddMenuItem("退出", "完全退出程序")

	for {
		select {
		case <-mShow.ClickedCh:
			t.showWindow()
		case <-mQuit.ClickedCh:
			t.quitApp()
		case <-t.quit:
			return
		}
	}
}

func stopPlatform() {
	systray.Quit()
}
