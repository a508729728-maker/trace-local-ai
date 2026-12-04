// Package event 全局事件总线
// 提供轻量级进程内发布-订阅机制，使模块间通过事件通信而非直接引用。
// 与 Wails Events (EventsEmit/EventsOn) 区分：eventbus 用于 Go 进程内解耦。
package event

import (
	"sync"
)

// Handler 事件处理函数
type Handler func(topic string, data interface{})

// Subscription 订阅句柄，用于取消订阅
type Subscription struct {
	id    int64
	topic string
	bus   *Bus
}

// Unsubscribe 取消订阅
func (s *Subscription) Unsubscribe() {
	if s.bus != nil {
		s.bus.unsubscribeByID(s.topic, s.id)
		s.bus = nil
	}
}

// subscriber 订阅者信息
type subscriber struct {
	id       int64
	handler  Handler
	priority int // 数字越小越优先
}

// Bus 事件总线
type Bus struct {
	mu          sync.RWMutex
	subscribers map[string][]*subscriber
	nextID      int64
}

// NewBus 创建事件总线实例
func NewBus() *Bus {
	return &Bus{
		subscribers: make(map[string][]*subscriber),
	}
}

// Subscribe 订阅指定主题的事件
// priority 数字越小越优先（0 最高优先）
func (b *Bus) Subscribe(topic string, handler Handler, priority int) *Subscription {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.nextID++
	sub := &subscriber{id: b.nextID, handler: handler, priority: priority}
	subs := b.subscribers[topic]

	// 按 priority 升序插入
	idx := len(subs)
	for i, s := range subs {
		if priority < s.priority {
			idx = i
			break
		}
	}
	newSubs := make([]*subscriber, len(subs)+1)
	copy(newSubs, subs[:idx])
	newSubs[idx] = sub
	copy(newSubs[idx+1:], subs[idx:])
	b.subscribers[topic] = newSubs

	return &Subscription{id: sub.id, topic: topic, bus: b}
}

// unsubscribeByID 通过 ID 取消订阅
func (b *Bus) unsubscribeByID(topic string, id int64) {
	b.mu.Lock()
	defer b.mu.Unlock()

	subs := b.subscribers[topic]
	for i, s := range subs {
		if s.id == id {
			b.subscribers[topic] = append(subs[:i], subs[i+1:]...)
			if len(b.subscribers[topic]) == 0 {
				delete(b.subscribers, topic)
			}
			return
		}
	}
}

// Publish 发布事件到指定主题（同步执行所有订阅者）
// 每个订阅者都有 recover 保护，单个订阅者 panic 不影响其他订阅者
func (b *Bus) Publish(topic string, data interface{}) {
	b.mu.RLock()
	subs := b.subscribers[topic]
	// 复制一份引用，避免在回调中修改订阅列表时持有锁
	handlers := make([]*subscriber, len(subs))
	copy(handlers, subs)
	b.mu.RUnlock()

	for _, sub := range handlers {
		func() {
			defer func() {
				if r := recover(); r != nil {
					// 单个订阅者 panic 不影响其他订阅者
				}
			}()
			sub.handler(topic, data)
		}()
	}
}

// SubscriberCount 返回指定主题的订阅者数量
func (b *Bus) SubscriberCount(topic string) int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.subscribers[topic])
}
