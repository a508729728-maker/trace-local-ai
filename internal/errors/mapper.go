package errors

import (
	stderrors "errors"
	"strings"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

// MapToCode 将 Go error 映射为标准错误码
// 规则优先级：PermanentError 标记 > 关键字匹配 > 兜底 UnknownError
func MapToCode(err error) int {
	if err == nil {
		return CodeSuccess
	}

	// 优先检查 PermanentError 标记（余额不足 / 认证失败 / 限流）
	if model.IsPermanentError(err) {
		msg := err.Error()
		if strings.Contains(msg, "余额不足") {
			return ErrBalanceInsufficient
		}
		if strings.Contains(msg, "认证失败") || strings.Contains(msg, "401") || strings.Contains(msg, "Unauthorized") {
			return ErrAuthFailed
		}
		if strings.Contains(msg, "频率超限") || strings.Contains(msg, "429") {
			return ErrRateLimited
		}
		if strings.Contains(msg, "invalid") || strings.Contains(msg, "Invalid") {
			return ErrAPIKeyInvalid
		}
	}

	// 按关键字匹配（兜底策略）
	s := err.Error()
	low := strings.ToLower(s)
	switch {
	// 系统层（存储服务不可用）：必须优先于协议层的 connection refused/EOF 匹配——
	// Qdrant 停止时底层同样是"连接被拒绝"，但语义是"存储不可用需挂起业务"，
	// 而非"插件进程/管道断裂"，两者处置完全不同（前者等用户决策，后者自动重连）
	case strings.Contains(s, "qdrant") || strings.Contains(s, "Qdrant") ||
		strings.Contains(s, "vector store"):
		return ErrVectorStoreUnavailable

	// 协议层
	case strings.Contains(s, "timeout") || strings.Contains(s, "Timeout") ||
		strings.Contains(s, "deadline exceeded") || strings.Contains(s, "context deadline"):
		return ErrRPCTimeout

	case strings.Contains(s, "connection refused") ||
		strings.Contains(s, "broken pipe") ||
		strings.Contains(s, "connection reset") ||
		strings.Contains(s, "EOF") ||
		strings.Contains(s, "closed"):
		return ErrRPCConnBroken

	case strings.Contains(s, "not registered") ||
		strings.Contains(s, "not loaded") ||
		strings.Contains(s, "plugin not found"):
		return ErrPluginNotLoaded

	// 业务层（LLM 凭证/额度）：插件自检拿到的上游错误只剩文本（error 链已在
	// candidateHealth 中展平为 LastError），此时 401/403/429 若不被识别会落入
	// CodeUnknownError，界面只能显示"未知错误"。这里按文本兜底识别。
	case strings.Contains(low, "余额不足") || strings.Contains(low, "insufficient balance") ||
		strings.Contains(low, "arrears") || strings.Contains(low, "quota exhausted"):
		return ErrBalanceInsufficient
	case strings.Contains(low, "认证失败") || strings.Contains(low, "鉴权失败") ||
		strings.Contains(low, "invalid api key") || strings.Contains(low, "invalid api-key") ||
		strings.Contains(low, "unauthorized") || strings.Contains(low, "authentication"):
		return ErrAuthFailed
	case strings.Contains(low, "频率超限") || strings.Contains(low, "rate limit") ||
		strings.Contains(low, "too many requests") || strings.Contains(low, "请求过于频繁"):
		return ErrRateLimited

	// 业务层（LLM 模型服务）：必须先于下方通用匹配——
	// 服务商 "has not activated the model" / "model does not exist" 含英文关键词，
	// 若落到后面的 "does not exist"（文件未找到）或 "chat"（对话失败）分支会落错码
	case strings.Contains(s, "has not activated") || strings.Contains(s, "not been activated"):
		return ErrModelNotActivated
	case strings.Contains(s, "model does not exist") || strings.Contains(s, "model not exist") ||
		strings.Contains(s, "model not found") || strings.Contains(s, "no such model"):
		return ErrModelNotFound

	// 业务层
	case strings.Contains(s, "search") || strings.Contains(s, "Search"):
		return ErrSearchFail
	case strings.Contains(s, "chat") || strings.Contains(s, "Chat"):
		return ErrChatFail
	case strings.Contains(s, "embedding") || strings.Contains(s, "Embedding") ||
		strings.Contains(s, "vector") || strings.Contains(s, "Vector"):
		return ErrEmbeddingFail
	case strings.Contains(s, "rag") || strings.Contains(s, "RAG") ||
		strings.Contains(s, "kb") || strings.Contains(s, "KB"):
		return ErrRAGChatFail
	case strings.Contains(s, "skill") || strings.Contains(s, "Skill"):
		return ErrSkillExecTimeout
	case strings.Contains(s, "rerank") || strings.Contains(s, "Rerank"):
		return ErrRerankFail

	// 管理层
	case strings.Contains(s, "config") || strings.Contains(s, "Config"):
		return ErrConfigReadFail
	case strings.Contains(s, "health") || strings.Contains(s, "Health"):
		return ErrHealthCheckFail
	case strings.Contains(s, "not running") || strings.Contains(s, "NotRunning"):
		return ErrPluginNotRunning

	// 系统层
	case strings.Contains(s, "rebuild") || strings.Contains(s, "Rebuild") ||
		strings.Contains(s, "index"):
		return ErrRebuildIndexFail
	case strings.Contains(s, "download") || strings.Contains(s, "Download"):
		return ErrModelDownloadFail
	case strings.Contains(s, "import") || strings.Contains(s, "Import"):
		return ErrModelImportFail

	// HTTP 层兼容
	case strings.Contains(s, "not found") ||
		strings.Contains(s, "no such file") ||
		strings.Contains(s, "does not exist"):
		return CodeFileNotFound
	case strings.Contains(s, "permission") ||
		strings.Contains(s, "denied") ||
		strings.Contains(s, "access"):
		return CodePermissionDenied

	default:
		return CodeUnknownError
	}
}

// WrapWithCode 包装 error 并附加错误码信息（用于日志和调试）
func WrapWithCode(err error, code int) error {
	if err == nil {
		return nil
	}
	return &codedError{err: err, code: code}
}

// codedError 带错误码的 error 包装
type codedError struct {
	err  error
	code int
}

func (e *codedError) Error() string {
	return e.err.Error()
}

func (e *codedError) Unwrap() error {
	return e.err
}

func (e *codedError) Code() int {
	return e.code
}

// GetCode 从 error 中提取错误码（若为 codedError）；否则按关键字映射
func GetCode(err error) int {
	var ce *codedError
	if stderrors.As(err, &ce) {
		return ce.code
	}
	return MapToCode(err)
}

// HasExplicitCode 判断 err 链中是否已显式携带 codedError。
// 区别于 GetCode（会对裸错误做关键字兜底映射），本函数只认显式包装：
// 翻译层（defer 收敛）用它防止对已带码错误二次翻译，也防止
// "plugin not found" 这类消息被 MapToCode 关键字误映射为协议层码。
func HasExplicitCode(err error) bool {
	var ce *codedError
	return stderrors.As(err, &ce)
}
