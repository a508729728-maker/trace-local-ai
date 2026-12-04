package sysload

// Logger 是本包的最小日志接口，不依赖业务侧 utils.Logger。
type Logger interface {
	Info(msg string, args ...any)
	Warn(msg string, args ...any)
}

// nopLogger 在未注入日志器时静默。
type nopLogger struct{}

func (nopLogger) Info(string, ...any) {}

func (nopLogger) Warn(string, ...any) {}
