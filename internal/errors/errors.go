package errors

import (
	"errors"
	"fmt"
)

var (
	ErrIndexNotReady        = errors.New("index not ready")
	ErrIndexingInProgress   = errors.New("indexing in progress")
	ErrFileAccessDenied     = errors.New("file access denied")
	ErrServiceUnavailable   = errors.New("service unavailable")
	ErrCircuitBroken        = errors.New("circuit broken: component is in cooldown period")
	ErrComponentUnavailable = errors.New("component unavailable: plugin state error")
)

// NewFileAccessError 创建文件访问错误
func NewFileAccessError(err error) error {
	if err != nil {
		return fmt.Errorf("%w: %v", ErrFileAccessDenied, err)
	}
	return ErrFileAccessDenied
}

// userFacingError 标记错误消息已面向用户（无需再做错误码翻译），
// 用于安装/升级等链路：明确可读的业务错误直接透传，技术错误才走统一翻译。
type userFacingError struct {
	err error
}

func (e *userFacingError) Error() string { return e.err.Error() }
func (e *userFacingError) Unwrap() error { return e.err }

// NewUserFacing 包装一个已面向用户可读的错误，标记其无需再做技术翻译
func NewUserFacing(err error) error {
	return &userFacingError{err: err}
}

// IsUserFacing 判断错误是否已标记为面向用户
func IsUserFacing(err error) bool {
	if err == nil {
		return false
	}
	var ue *userFacingError
	return errors.As(err, &ue)
}
