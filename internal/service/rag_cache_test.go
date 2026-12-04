package service

import (
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
)

func TestRAGCache_SetGet(t *testing.T) {
	cache := NewRAGCache(10, 1*time.Minute)

	key := CacheKey("test query")
	refs := []model.Reference{
		{SourceFile: "doc1.txt", Content: "content1", Score: 0.9},
		{SourceFile: "doc2.txt", Content: "content2", Score: 0.8},
	}

	cache.Set(key, refs)

	got, ok := cache.Get(key)
	if !ok {
		t.Fatal("cache miss after set")
	}
	refs, isRefs := got.([]model.Reference)
	if !isRefs {
		t.Fatal("cache value should be []model.Reference")
	}
	if len(refs) != 2 {
		t.Errorf("expected 2 refs, got %d", len(refs))
	}
	if refs[0].SourceFile != "doc1.txt" {
		t.Errorf("expected doc1.txt, got %s", refs[0].SourceFile)
	}
}

func TestRAGCache_Expiration(t *testing.T) {
	cache := NewRAGCache(10, 10*time.Millisecond)

	key := CacheKey("expire test")
	cache.Set(key, []model.Reference{{SourceFile: "x"}})

	time.Sleep(20 * time.Millisecond)

	_, ok := cache.Get(key)
	if ok {
		t.Error("cache should have expired")
	}
}

func TestRAGCache_LRUEviction(t *testing.T) {
	cache := NewRAGCache(3, 1*time.Minute)

	// 插入3个条目
	cache.Set(CacheKey("a"), []model.Reference{{SourceFile: "a"}})
	cache.Set(CacheKey("b"), []model.Reference{{SourceFile: "b"}})
	cache.Set(CacheKey("c"), []model.Reference{{SourceFile: "c"}})

	// 访问 a，使其成为最近使用
	_, ok := cache.Get(CacheKey("a"))
	if !ok {
		t.Fatal("a should be in cache")
	}

	// 插入第4个，应淘汰 b（最久未使用）
	cache.Set(CacheKey("d"), []model.Reference{{SourceFile: "d"}})

	if cache.Size() != 3 {
		t.Errorf("cache size should be 3, got %d", cache.Size())
	}

	_, ok = cache.Get(CacheKey("b"))
	if ok {
		t.Error("b should have been evicted")
	}
	_, ok = cache.Get(CacheKey("a"))
	if !ok {
		t.Error("a should still be in cache")
	}
}

func TestRAGCache_Clear(t *testing.T) {
	cache := NewRAGCache(10, 1*time.Minute)
	cache.Set(CacheKey("x"), []model.Reference{{SourceFile: "x"}})
	cache.Clear()

	if cache.Size() != 0 {
		t.Errorf("cache should be empty after clear, got %d", cache.Size())
	}
}

func TestRAGCache_CleanExpired(t *testing.T) {
	cache := NewRAGCache(10, 10*time.Millisecond)
	cache.Set(CacheKey("a"), []model.Reference{{SourceFile: "a"}})
	cache.Set(CacheKey("b"), []model.Reference{{SourceFile: "b"}})

	time.Sleep(20 * time.Millisecond)

	cache.CleanExpired()
	if cache.Size() != 0 {
		t.Errorf("all entries should be cleaned, got %d", cache.Size())
	}
}

func TestCacheKey_Deterministic(t *testing.T) {
	key1 := CacheKey("hello world")
	key2 := CacheKey("hello world")
	key3 := CacheKey("different")

	if key1 != key2 {
		t.Error("same query should produce same key")
	}
	if key1 == key3 {
		t.Error("different queries should produce different keys")
	}
}

func TestHTTPPoolClient_Singleton(t *testing.T) {
	c1 := GetHTTPPoolClient()
	c2 := GetHTTPPoolClient()
	if c1 != c2 {
		t.Error("HTTP pool client should be singleton")
	}
}

func TestGetHTTPPoolClient_Timeout(t *testing.T) {
	c := GetHTTPPoolClient()
	if c.Timeout != 120*time.Second {
		t.Errorf("expected 120s timeout, got %v", c.Timeout)
	}
}
