package utils

import "time"

// Timer 计时器
type Timer struct {
	startTime time.Time
}

// NewTimer 创建计时器
func NewTimer() *Timer {
	return &Timer{
		startTime: time.Now(),
	}
}

// ElapsedMilliseconds 返回经过的毫秒数
func (t *Timer) ElapsedMilliseconds() int64 {
	return time.Since(t.startTime).Milliseconds()
}

// Reset 重置计时器
func (t *Timer) Reset() {
	t.startTime = time.Now()
}
