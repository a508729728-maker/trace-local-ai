package notification

import (
	"sync"
	"time"
)

// ===== 防抖与限流（内存态，可单测，无 IO） =====

const (
	// bucketCapacity 每来源令牌桶容量
	bucketCapacity = 10
	// bucketWindow 令牌桶窗口（10 条 / 5 秒）
	bucketWindow = 5 * time.Second
	// limiterCleanupIdle 空闲条目清理阈值
	limiterCleanupIdle = 10 * time.Minute
)

// Limiter 负责「同源同事件合并」与「每来源令牌桶限流」。
type Limiter struct {
	mu      sync.Mutex
	windows map[string]*windowEntry
	buckets map[string]*bucketEntry
}

type windowEntry struct {
	id    string
	last  time.Time
	count int
}

type bucketEntry struct {
	tokens float64
	last   time.Time
}

// NewLimiter 创建限流器。
func NewLimiter() *Limiter {
	return &Limiter{
		windows: make(map[string]*windowEntry),
		buckets: make(map[string]*bucketEntry),
	}
}

// Merge 尝试命中合并窗口：命中返回已有通知 ID 与 true。
// 未命中时调用方插入新记录后必须调用 Remember 登记。
func (l *Limiter) Merge(key string, now time.Time, window time.Duration) (string, bool) {
	if l == nil || key == "" || window <= 0 {
		return "", false
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	l.cleanupLocked(now)
	entry, ok := l.windows[key]
	if !ok || entry.id == "" || now.Sub(entry.last) > window {
		return "", false
	}
	entry.last = now
	entry.count++
	return entry.id, true
}

// Remember 登记新通知，供后续 Merge 命中。
func (l *Limiter) Remember(key, id string, now time.Time) {
	if l == nil || key == "" || id == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.windows[key] = &windowEntry{id: id, last: now, count: 1}
}

// Allow 每来源令牌桶：容量 10，窗口 5 秒（2 条/秒补充）。
// 令牌耗尽时调用方应把新事件降为 P1（只入库不弹窗）。
func (l *Limiter) Allow(source string, now time.Time) bool {
	if l == nil {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	b, ok := l.buckets[source]
	if !ok {
		l.buckets[source] = &bucketEntry{tokens: bucketCapacity - 1, last: now}
		return true
	}

	elapsed := now.Sub(b.last).Seconds()
	if elapsed > 0 {
		refill := elapsed * (float64(bucketCapacity) / bucketWindow.Seconds())
		b.tokens += refill
		if b.tokens > bucketCapacity {
			b.tokens = bucketCapacity
		}
		b.last = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// cleanupLocked 清理过期条目，防止长期运行内存膨胀（调用方需持锁）。
func (l *Limiter) cleanupLocked(now time.Time) {
	if len(l.windows) <= 1024 && len(l.buckets) <= 1024 {
		return
	}
	for key, entry := range l.windows {
		if now.Sub(entry.last) > limiterCleanupIdle {
			delete(l.windows, key)
		}
	}
	for key, bucket := range l.buckets {
		if now.Sub(bucket.last) > limiterCleanupIdle {
			delete(l.buckets, key)
		}
	}
}
