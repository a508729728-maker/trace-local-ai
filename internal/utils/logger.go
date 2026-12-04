package utils

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/sirupsen/logrus"
)

const (
	LogRetentionDays = 15
)

type Logger struct {
	logger        *logrus.Logger
	logDir        string
	currentDay    string
	retentionDays int
	currentFile   *os.File // 当前日志文件句柄（供 Close 关闭）
}

var (
	defaultLoggerOnce sync.Once
	defaultLogger     *Logger
)

// NewLogger 返回进程级共享日志器（sync.Once 单例）。
// 组合根经 NewLoggerWithDir 显式创建独立实例；本函数仅服务无注入场景的兜底获取，
// 单例复用避免每次调用新建 logrus 实例与日志文件句柄导致的句柄泄漏。
func NewLogger() *Logger {
	defaultLoggerOnce.Do(func() {
		defaultLogger = NewLoggerWithDir("./logs")
	})
	return defaultLogger
}

func NewLoggerWithDir(logDir string) *Logger {
	return NewLoggerWithDirAndRetention(logDir, LogRetentionDays)
}

func NewLoggerWithDirAndRetention(logDir string, retentionDays int) *Logger {
	if err := os.MkdirAll(logDir, 0755); err != nil {
		logrus.Warn("Failed to create log directory: ", err)
	}

	logger := logrus.New()
	if DevLogEnabled {
		// 开发/测试版：全量诊断日志（Debug 起步），level=/字段完整输出，便于开发排查
		logger.SetLevel(logrus.DebugLevel)
		logger.SetFormatter(&logrus.TextFormatter{
			TimestampFormat: "2006-01-02 15:04:05",
			FullTimestamp:   true,
		})
	} else {
		// 正式交付版：仅用户可见日志（Info 起步），中文友好格式，无内部字段噪音
		logger.SetLevel(logrus.InfoLevel)
		logger.SetFormatter(&userFriendlyFormatter{})
	}

	// 4-7: 挂载全局日志脱敏钩子，防止密钥/token/身份证等敏感信息落入日志
	logger.AddHook(&redactHook{})

	l := &Logger{
		logger:        logger,
		logDir:        logDir,
		currentDay:    time.Now().Format("2006-01-02"),
		retentionDays: retentionDays,
	}

	l.logger.SetOutput(io.Discard)
	if err := l.rotateLogFile(); err != nil {
		l.logger.SetOutput(os.Stderr)
		l.logger.Warn("Failed to open log file, falling back to stderr: ", err)
	}
	l.cleanupOldLogs()

	return l
}

func (l *Logger) getLogFilePath() string {
	return filepath.Join(l.logDir, "app-"+l.currentDay+".log")
}

func (l *Logger) rotateLogFile() error {
	newDay := time.Now().Format("2006-01-02")
	if newDay != l.currentDay {
		l.currentDay = newDay
	}

	logFile := l.getLogFilePath()
	// UTF-8 BOM：日志含中文（[警告]/[安装目录] 等），无 BOM 时记事本、PowerShell
	// 等 Windows 工具默认按 ANSI(GBK) 解码，中文全部显示为乱码。仅在文件为空
	// （新建/跨天轮转）时补一次 BOM，追加型写入不重复写。
	needBom := false
	if fi, statErr := os.Stat(logFile); statErr != nil || fi.Size() == 0 {
		needBom = true
	}
	file, err := os.OpenFile(logFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		l.logger.SetOutput(os.Stderr)
		l.logger.Warn("Failed to open log file: ", err)
		return err
	}
	if needBom {
		if _, err := file.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
			l.logger.SetOutput(os.Stderr)
			l.logger.Warn("Failed to write log BOM: ", err)
			return err
		}
	}

	multiWriter := io.MultiWriter(file, os.Stderr)
	l.logger.SetOutput(multiWriter)
	// 记录句柄供 Close 使用（切换日志文件时先关闭旧句柄）
	if l.currentFile != nil {
		l.currentFile.Close()
	}
	l.currentFile = file
	return nil
}

// Close 关闭当前日志文件句柄，释放文件占用（后续日志自动丢弃，避免写入已关闭文件报错）
func (l *Logger) Close() {
	if l.currentFile != nil {
		l.currentFile.Close()
		l.currentFile = nil
	}
	l.logger.SetOutput(io.Discard)
}

func (l *Logger) cleanupOldLogs() {
	// 统一日志生命周期策略（见 log_maintenance.go）：
	// 空 crash 取证文件即删 + 超 1 周归档到 archive/ + 归档超 3 个月删除。
	// 替代原"app 日志满 15 天直接删除"的粗放策略（日志更早归档、保留更久）。
	CleanEmptyCrashLogs(l.logDir)
	ArchiveOldLogs(l.logDir)
}

func (l *Logger) checkRotation() {
	newDay := time.Now().Format("2006-01-02")
	if newDay != l.currentDay {
		l.rotateLogFile()
		l.cleanupOldLogs()
	}
}

func (l *Logger) Info(args ...interface{}) {
	l.checkRotation()
	l.logger.Info(args...)
}

func (l *Logger) Infof(format string, args ...interface{}) {
	l.checkRotation()
	l.logger.Infof(format, args...)
}

func (l *Logger) Warn(args ...interface{}) {
	l.checkRotation()
	l.logger.Warn(args...)
}

func (l *Logger) Warnf(format string, args ...interface{}) {
	l.checkRotation()
	l.logger.Warnf(format, args...)
}

func (l *Logger) Error(args ...interface{}) {
	l.checkRotation()
	l.logger.Error(args...)
}

func (l *Logger) Errorf(format string, args ...interface{}) {
	l.checkRotation()
	l.logger.Errorf(format, args...)
}

func (l *Logger) Fatal(args ...interface{}) {
	l.checkRotation()
	l.logger.Fatal(args...)
}

func (l *Logger) Fatalf(format string, args ...interface{}) {
	l.checkRotation()
	l.logger.Fatalf(format, args...)
}

func (l *Logger) Debug(args ...interface{}) {
	l.checkRotation()
	l.logger.Debug(args...)
}

func (l *Logger) Debugf(format string, args ...interface{}) {
	l.checkRotation()
	l.logger.Debugf(format, args...)
}

func (l *Logger) WithFields(fields logrus.Fields) *logrus.Entry {
	return l.logger.WithFields(fields)
}

// GenerateTraceID 生成16位十六进制 trace_id（用于全链路追踪）
func GenerateTraceID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// WithTraceID 返回携带 trace_id 的结构化日志条目
// 用法: logger.WithTraceID(traceID).Info("请求开始")
func (l *Logger) WithTraceID(traceID string) *logrus.Entry {
	return l.logger.WithField("trace_id", traceID)
}

// Entry 返回基础日志条目（不附加字段），供调用方按需 WithField 链式扩展
func (l *Logger) Entry() *logrus.Entry {
	return logrus.NewEntry(l.logger)
}

// EntryAt 以指定级别写入一条携带自定义字段的日志（含跨天轮转检查）。
// 供服务层"带 trace_id 的便捷日志"使用，避免绕过 Logger 包装方法导致跨天不轮转。
func (l *Logger) EntryAt(level logrus.Level, fields logrus.Fields, format string, args ...interface{}) {
	l.checkRotation()
	e := l.logger.WithFields(fields)
	switch level {
	case logrus.DebugLevel:
		e.Debugf(format, args...)
	case logrus.WarnLevel:
		e.Warnf(format, args...)
	case logrus.ErrorLevel, logrus.FatalLevel, logrus.PanicLevel:
		e.Errorf(format, args...)
	default:
		e.Infof(format, args...)
	}
}

// ==================== 全局日志脱敏（4-7） ====================
//
// 通过 logrus Hook 对每条日志做统一脱敏，防御性兜底：即便某处日志
// 不小心输出了 JWT / 密钥 / 身份证号，也会在写入文件前被抹掉。
// 手机号/邮箱/6 位验证码不纳入通用规则（避免误伤订单号、时间戳等
// 正常数字），由具体点位精确脱敏。

var (
	// JWT 令牌（eyJ 开头的三段 base64url）
	jwtRedactRe = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
	// 18 位身份证号（含校验位 X/x）
	idCardRedactRe = regexp.MustCompile(`\b\d{17}[\dXx]\b`)
	// Authorization 头：值通常为 "Bearer <token>"，可能含空格，整段脱敏
	authRedactRe = regexp.MustCompile(`(?i)(["']?)([a-zA-Z0-9_]{0,40}?authorization)(["']?)(\s*[=:]\s*)(["']?)([^\n,;"]{4,})(["']?)`)
	// 敏感键值对（key 命中关键词时 value 一律替换；值排除 & [ ] 避免整串抹掉或二次匹配）
	kvRedactRe = regexp.MustCompile(`(?i)(["']?)([a-zA-Z0-9_]{0,40}?(?:api[_-]?key|client[_-]?secret|private[_-]?key|secret|token|password|passwd|authorization))(["']?)(\s*[=:]\s*)(["']?)([^"'\s,;}&\[\]{]{4,})(["']?)`)
)

// RedactSensitive 对日志文本做统一脱敏
func RedactSensitive(text string) string {
	if text == "" {
		return text
	}
	result := text
	// 1. JWT 令牌
	result = jwtRedactRe.ReplaceAllString(result, "[JWT_****]")
	// 2. Authorization 头整段脱敏
	result = authRedactRe.ReplaceAllString(result, "$1$2$3$4$5[****]$7")
	// 3. 其余敏感键值对
	result = kvRedactRe.ReplaceAllString(result, "$1$2$3$4$5[****]$7")
	// 4. 18 位身份证号
	result = idCardRedactRe.ReplaceAllString(result, "************[IDCARD_****]")
	return result
}

// redactHook 是 logrus 全局脱敏钩子，作用于所有日志级别
type redactHook struct{}

// Levels 返回需要应用钩子的所有日志级别
func (h *redactHook) Levels() []logrus.Level {
	return logrus.AllLevels
}

// Fire 在日志格式化前对 message 与字符串字段做脱敏
func (h *redactHook) Fire(entry *logrus.Entry) error {
	entry.Message = RedactSensitive(pathRedact(entry.Message))
	for k, v := range entry.Data {
		if s, ok := v.(string); ok {
			entry.Data[k] = RedactSensitive(pathRedact(s))
		}
	}
	return nil
}

// ==================== 本地路径归一化（仅正式版） ====================
//
// 交付版日志不得暴露用户的目录结构与项目名：
//   - 主程序安装目录 → [安装目录]
//   - 用户主目录     → [用户目录]
// 开发/测试版保留原路径，便于开发者直接定位文件。

var (
	pathRedactorOnce sync.Once
	pathRedactor     *strings.Replacer
)

func getPathRedactor() *strings.Replacer {
	pathRedactorOnce.Do(func() {
		pairs := []string{}
		// 原样 + 全小写双 pair：strings.Replacer 按注册顺序优先匹配原样路径
		if exe, err := os.Executable(); err == nil {
			dir := filepath.Dir(exe)
			pairs = append(pairs, dir, "[安装目录]", strings.ToLower(dir), "[安装目录]")
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			pairs = append(pairs, home, "[用户目录]", strings.ToLower(home), "[用户目录]")
		}
		if len(pairs) > 0 {
			pathRedactor = strings.NewReplacer(pairs...)
		}
	})
	return pathRedactor
}

// pathRedact 本地路径归一化：正式版替换安装目录/用户目录，开发版原样返回
func pathRedact(text string) string {
	if DevLogEnabled || text == "" {
		return text
	}
	r := getPathRedactor()
	if r == nil {
		return text
	}
	return r.Replace(text)
}

// ==================== logrus 行级别解析（供插件 stderr 转发） ====================

// ParseLogrusLevel 从一行 logrus 文本日志（time=... level=xxx msg=...）中解析级别。
// 返回 ok=false 表示不是 logrus 格式（panic、原生报错等），由调用方自行兜底。
func ParseLogrusLevel(line string) (logrus.Level, bool) {
	idx := strings.Index(line, "level=")
	if idx < 0 {
		// 插件侧 userFriendlyFormatter 不输出 level= 字段，异常只带中文前缀
		// （[警告]/[错误]/[调试]）。此前一律按 Info 转发，导致两轮日志中 25 类
		// 插件异常全部沉在 level=info，告警链路等于不存在（跨夜日志复证实证）。
		switch {
		case strings.Contains(line, "[错误]"), strings.Contains(line, "[致命]"):
			return logrus.ErrorLevel, true
		case strings.Contains(line, "[警告]"):
			return logrus.WarnLevel, true
		case strings.Contains(line, "[调试]"):
			return logrus.DebugLevel, true
		}
		return 0, false
	}
	rest := line[idx+len("level="):]
	token := rest
	if end := strings.IndexAny(rest, " \t"); end >= 0 {
		token = rest[:end]
	}
	token = strings.Trim(token, "\"'")
	switch strings.ToLower(token) {
	case "panic":
		return logrus.PanicLevel, true
	case "fatal":
		return logrus.FatalLevel, true
	case "error":
		return logrus.ErrorLevel, true
	case "warning", "warn":
		return logrus.WarnLevel, true
	case "info":
		return logrus.InfoLevel, true
	case "debug", "trace":
		return logrus.DebugLevel, true
	}
	return 0, false
}

// ==================== 正式交付版用户友好格式 ====================

// userFriendlyFormatter 正式交付版的用户友好日志格式，不输出 level=/字段噪音：
//
//	[2006-01-02 15:04:05] 消息内容
//	[2006-01-02 15:04:05] [警告] 消息内容
//	[2006-01-02 15:04:05] [错误] 消息内容
//	[2006-01-02 15:04:05] [ID:xxxx] 消息内容   ← 携带 trace_id 时显示短标识，
//	用户报障提供该 ID，技术支持可在测试版诊断日志中按 trace_id 串联完整链路。
type userFriendlyFormatter struct{}

func (f *userFriendlyFormatter) Format(entry *logrus.Entry) ([]byte, error) {
	var b strings.Builder
	b.WriteByte('[')
	b.WriteString(entry.Time.Format("2006-01-02 15:04:05"))
	b.WriteString("] ")

	switch entry.Level {
	case logrus.DebugLevel, logrus.TraceLevel:
		// 调试行带前缀：宿主 monitorStderr 才能识别并按 Debug 转发（正式版丢弃）。
		// 无前缀时会被当成 info 灌进主日志，是 88 行裸日志的来源（跨夜日志实证）。
		b.WriteString("[调试] ")
	case logrus.WarnLevel:
		b.WriteString("[警告] ")
	case logrus.ErrorLevel, logrus.FatalLevel, logrus.PanicLevel:
		b.WriteString("[错误] ")
	}

	if traceID, ok := entry.Data["trace_id"].(string); ok && traceID != "" {
		b.WriteString("[ID:")
		b.WriteString(traceID)
		b.WriteString("] ")
	}

	b.WriteString(entry.Message)
	b.WriteByte('\n')
	return []byte(b.String()), nil
}