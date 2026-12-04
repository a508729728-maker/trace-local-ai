package service

import (
	"time"
)

// retryConfig 重试配置
type retryConfig struct {
	maxRetries int           // 最大重试次数
	baseDelay  time.Duration // 基础延迟
	maxDelay   time.Duration // 最大延迟
}

// ParallelFileReadResult 并行文件读取结果
type ParallelFileReadResult struct {
	Path    string
	Content string
	Error   error
}
