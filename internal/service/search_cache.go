package service

import (
	"container/list"
	"crypto/md5"
	"fmt"
	"sync"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// SearchCache 混合搜索结果缓存（LRU + TTL）
// 完全相同的查询参数直接返回缓存结果，目标耗时 ≤2ms
type SearchCache struct {
	mu        sync.RWMutex
	capacity  int
	ttl       time.Duration
	items     map[string]*list.Element
	lruList   *list.List
	logger    *utils.Logger
	hitCount  int64
	missCount int64
}

type searchCacheEntry struct {
	key       string
	value     *model.SearchResult
	expiresAt time.Time
	queryHash string // 用于相似度匹配的查询文本 hash
}

// NewSearchCache 创建搜索缓存实例
func NewSearchCache(capacity int, ttlMinutes int, logger *utils.Logger) *SearchCache {
	return &SearchCache{
		capacity: capacity,
		ttl:      time.Duration(ttlMinutes) * time.Minute,
		items:    make(map[string]*list.Element),
		lruList:  list.New(),
		logger:   logger,
	}
}

// CacheKey 生成缓存键（基于查询参数 + 影响结果的相关参数，2-9）
// 混合搜索权重（Alpha/Beta）、TopK、阈值等变化必须使缓存失效，避免命中旧结果
func (c *SearchCache) CacheKey(query string, params ...interface{}) string {
	raw := fmt.Sprintf("%s|%v", query, params)
	return fmt.Sprintf("%x", md5.Sum([]byte(raw)))
}

// Get 从缓存获取搜索结果
func (c *SearchCache) Get(key string) (*model.SearchResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	elem, ok := c.items[key]
	if !ok {
		c.missCount++
		return nil, false
	}

	entry := elem.Value.(*searchCacheEntry)
	if time.Now().After(entry.expiresAt) {
		c.lruList.Remove(elem)
		delete(c.items, key)
		c.missCount++
		return nil, false
	}

	c.lruList.MoveToFront(elem)
	c.hitCount++
	if c.logger != nil {
		c.logger.Debugf("[SearchCache] Hit: key=%s (hits=%d, misses=%d)", key[:8], c.hitCount, c.missCount)
	}
	return entry.value, true
}

// Set 存入搜索结果到缓存（query 为查询文本，用于失效清理，2-9）
func (c *SearchCache) Set(key, query string, value *model.SearchResult) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// 已存在则更新
	if elem, ok := c.items[key]; ok {
		c.lruList.MoveToFront(elem)
		entry := elem.Value.(*searchCacheEntry)
		entry.value = value
		entry.queryHash = query
		entry.expiresAt = time.Now().Add(c.ttl)
		return
	}

	// 容量满则淘汰最久未使用的
	for c.lruList.Len() >= c.capacity {
		oldest := c.lruList.Back()
		if oldest != nil {
			oldEntry := oldest.Value.(*searchCacheEntry)
			delete(c.items, oldEntry.key)
			c.lruList.Remove(oldest)
		}
	}

	entry := &searchCacheEntry{
		key:       key,
		queryHash: query,
		value:     value,
		expiresAt: time.Now().Add(c.ttl),
	}
	c.items[key] = c.lruList.PushFront(entry)
}

// InvalidateByPath 使结果集中包含指定路径的缓存条目失效（P1-5 文件变更后的定向失效）。
// 相比 Clear 全量清空，仅影响受变更文件影响的查询，保留其他查询的缓存命中。
// 由 watcher 增量路径调用：MetadataWriter 变更事件 → SearchService.InvalidateSearchCacheByPath。
func (c *SearchCache) InvalidateByPath(path string) {
	if path == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, elem := range c.items {
		entry := elem.Value.(*searchCacheEntry)
		if containsFilePath(entry.value, path) {
			c.lruList.Remove(elem)
			delete(c.items, key)
		}
	}
}

// containsFilePath 判断缓存结果集中是否包含指定路径
func containsFilePath(result *model.SearchResult, path string) bool {
	if result == nil {
		return false
	}
	for i := range result.Files {
		if result.Files[i].Path == path {
			return true
		}
	}
	return false
}

// Clear 清空所有缓存
func (c *SearchCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items = make(map[string]*list.Element)
	c.lruList.Init()
	c.hitCount = 0
	c.missCount = 0
}

// Stats 返回缓存统计信息
func (c *SearchCache) Stats() (hits, misses int64, size int) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.hitCount, c.missCount, c.lruList.Len()
}
