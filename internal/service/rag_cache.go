package service

import (
	"container/list"
	"crypto/md5"
	"encoding/hex"
	"sync"
	"time"
)

// cacheEntry 缓存条目
type cacheEntry struct {
	key       string
	value     any
	expiresAt time.Time
}

// RAGCache 检索结果 LRU 缓存（带 TTL）
// §4.4 d-edge：值类型泛化为 any（兼容 []model.Reference 与 AI RAG 检索文本），
// 由调用方按用途存取；Capacity 默认 256，TTL 默认 5 分钟。
type RAGCache struct {
	mu       sync.RWMutex
	capacity int
	ttl      time.Duration
	items    map[string]*list.Element
	lruList  *list.List
}

// NewRAGCache 创建 LRU 缓存
// capacity: 最大条目数（默认 256）
// ttl: 过期时间（默认 5 分钟）
func NewRAGCache(capacity int, ttl time.Duration) *RAGCache {
	if capacity <= 0 {
		capacity = 256
	}
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return &RAGCache{
		capacity: capacity,
		ttl:      ttl,
		items:    make(map[string]*list.Element),
		lruList:  list.New(),
	}
}

// CacheKey 根据查询文本生成缓存 key（MD5 hash）
func CacheKey(query string) string {
	h := md5.Sum([]byte(query))
	return hex.EncodeToString(h[:])
}

// Get 从缓存获取检索结果
func (c *RAGCache) Get(key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	elem, ok := c.items[key]
	if !ok {
		return nil, false
	}

	entry := elem.Value.(*cacheEntry)
	// 检查是否过期
	if time.Now().After(entry.expiresAt) {
		c.lruList.Remove(elem)
		delete(c.items, key)
		return nil, false
	}

	// 移到链表头部（最近使用）
	c.lruList.MoveToFront(elem)
	return entry.value, true
}

// Set 将检索结果存入缓存
func (c *RAGCache) Set(key string, value any) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// 如果已存在，更新
	if elem, ok := c.items[key]; ok {
		c.lruList.MoveToFront(elem)
		entry := elem.Value.(*cacheEntry)
		entry.value = value
		entry.expiresAt = time.Now().Add(c.ttl)
		return
	}

	// 容量检查：淘汰最久未使用
	if c.lruList.Len() >= c.capacity {
		oldest := c.lruList.Back()
		if oldest != nil {
			c.lruList.Remove(oldest)
			delete(c.items, oldest.Value.(*cacheEntry).key)
		}
	}

	entry := &cacheEntry{
		key:       key,
		value:     value,
		expiresAt: time.Now().Add(c.ttl),
	}
	elem := c.lruList.PushFront(entry)
	c.items[key] = elem
}

// Clear 清空缓存
func (c *RAGCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items = make(map[string]*list.Element)
	c.lruList.Init()
}

// Size 返回当前缓存条目数
func (c *RAGCache) Size() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lruList.Len()
}

// CleanExpired 清理过期条目（可定时调用）
func (c *RAGCache) CleanExpired() {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := time.Now()
	for key, elem := range c.items {
		entry := elem.Value.(*cacheEntry)
		if now.After(entry.expiresAt) {
			c.lruList.Remove(elem)
			delete(c.items, key)
		}
	}
}
