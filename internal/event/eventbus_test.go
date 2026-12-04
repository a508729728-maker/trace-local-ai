package event

import (
	"sync/atomic"
	"testing"
)

// Phase 5 接口契约测试：EventBus 订阅/发布/取消/优先级/panic 隔离契约。

// TestSubscribePublish 契约：订阅者按优先级升序执行同一主题事件
func TestSubscribePublish(t *testing.T) {
	bus := NewBus()
	var order []string
	bus.Subscribe("t", func(string, interface{}) { order = append(order, "low") }, 10)
	bus.Subscribe("t", func(string, interface{}) { order = append(order, "high") }, 0)
	bus.Publish("t", "data")
	if len(order) != 2 || order[0] != "high" || order[1] != "low" {
		t.Fatalf("priority order wrong: %v", order)
	}
}

// TestPublishNoSubscriber 契约：零订阅发布不 panic、不阻塞
func TestPublishNoSubscriber(t *testing.T) {
	bus := NewBus()
	bus.Publish("no-sub-topic", struct{}{})
}

// TestUnsubscribe 契约：取消订阅后不再收到事件；重复取消安全
func TestUnsubscribe(t *testing.T) {
	bus := NewBus()
	var n atomic.Int64
	sub := bus.Subscribe("t", func(string, interface{}) { n.Add(1) }, 0)
	bus.Publish("t", nil)
	sub.Unsubscribe()
	bus.Publish("t", nil)
	if n.Load() != 1 {
		t.Fatalf("expected 1 call after unsubscribe, got %d", n.Load())
	}
	sub.Unsubscribe() // 重复取消不 panic
}

// TestSubscriberPanicIsolated 契约：单个订阅者 panic 不影响其他订阅者
func TestSubscriberPanicIsolated(t *testing.T) {
	bus := NewBus()
	var n atomic.Int64
	bus.Subscribe("t", func(string, interface{}) { panic("boom") }, 0)
	bus.Subscribe("t", func(string, interface{}) { n.Add(1) }, 10)
	bus.Publish("t", nil)
	if n.Load() != 1 {
		t.Fatalf("second subscriber should still run, got %d", n.Load())
	}
}

// TestSubscriberCount 契约：订阅计数与订阅/取消同步
func TestSubscriberCount(t *testing.T) {
	bus := NewBus()
	if got := bus.SubscriberCount("t"); got != 0 {
		t.Fatalf("expected 0, got %d", got)
	}
	s := bus.Subscribe("t", func(string, interface{}) {}, 0)
	if got := bus.SubscriberCount("t"); got != 1 {
		t.Fatalf("expected 1, got %d", got)
	}
	s.Unsubscribe()
	if got := bus.SubscriberCount("t"); got != 0 {
		t.Fatalf("expected 0 after unsubscribe, got %d", got)
	}
}

// TestEventCarriesTypedPayload 契约：Phase 4 事件主题可承载强类型载荷
func TestEventCarriesTypedPayload(t *testing.T) {
	bus := NewBus()
	var got SearchCompletedEvent
	bus.Subscribe(TopicSearchCompleted, func(_ string, data interface{}) {
		e, ok := data.(SearchCompletedEvent)
		if !ok {
			t.Fatalf("payload type = %T, want SearchCompletedEvent", data)
		}
		got = e
	}, 0)
	bus.Publish(TopicSearchCompleted, SearchCompletedEvent{Query: "q", DurationMs: 30, Hits: 5, SemCacheHits: 2})
	if got.Query != "q" || got.DurationMs != 30 || got.SemCacheHits != 2 {
		t.Fatalf("typed payload mismatch: %+v", got)
	}
}
