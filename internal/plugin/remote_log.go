package plugin

import (
	"bufio"
	"fmt"
	"io"

	"github.com/sirupsen/logrus"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// monitorStderr 监听子进程的 stderr 输出。
// 插件 stderr 为 logrus 文本格式（time=... level=xxx msg=...），逐行解析级别后
// 按原级别转发，修复"插件 info 被主程序一律打成 warning"的级别失真；
// 插件诊断信息（info/debug）仅在开发/测试版输出，正式交付版不刷屏；
// 非 logrus 格式的输出（panic、原生报错等）按 Warn 兜底（stderr 输出大概率是异常）。
func (p *RemotePlugin) monitorStderr(stderr io.ReadCloser) {
	scanner := bufio.NewScanner(stderr)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		// 取证 v0.2.25：原始行留存尾部窗口，意外退出时进 crash 报告
		//（Go runtime "out of memory" fatal 与 panic 均写 stderr，是 OOM 定罪金标准）
		p.forensics.recordStderrLine(scanner.Text())
		p.forwardPluginLog(scanner.Text())
	}
}

// forwardPluginLog 按插件 stderr 行内 level= 标记分级转发到主程序日志
func (p *RemotePlugin) forwardPluginLog(line string) {
	msg := fmt.Sprintf("[RemotePlugin:%s] %s", p.pluginID, line)
	lvl, ok := utils.ParseLogrusLevel(line)
	if !ok {
		// 非 logrus 格式（如 holomedia 的 [timestamp] [component] msg 格式）：
		// 子进程正常输出通常是 info 级，不应默认标 warning 淹没真实告警
		p.logger.Info(msg)
		return
	}
	switch lvl {
	case logrus.ErrorLevel, logrus.FatalLevel, logrus.PanicLevel:
		p.logger.Error(msg)
	case logrus.WarnLevel:
		p.logger.Warn(msg)
	default:
		// info/debug/trace：插件诊断信息，正式版 InfoLevel 下自动丢弃
		p.logger.Debug(msg)
	}
}
