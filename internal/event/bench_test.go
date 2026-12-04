package event

import "testing"

// Phase 5 性能基线：EventBus 发布开销。
// 论证「零订阅时发布近乎零开销」（Phase 4 EventBus 预留接口的前提）。
// 运行：go test ./internal/event/ -bench . -benchmem -run '^$'

// BenchmarkPublishNoSubscriber 零订阅发布（每个事件仅拷贝空订阅表后返回）。
func BenchmarkPublishNoSubscriber(b *testing.B) {
	bus := NewBus()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		bus.Publish("topic", nil)
	}
}

// BenchmarkPublishOneSubscriber 单订阅者同步分发。
func BenchmarkPublishOneSubscriber(b *testing.B) {
	bus := NewBus()
	bus.Subscribe("topic", func(string, interface{}) {}, 0)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		bus.Publish("topic", "data")
	}
}

// BenchmarkSubscribeUnsubscribe 订阅/取消订阅循环（插件生命周期高频操作场景）。
func BenchmarkSubscribeUnsubscribe(b *testing.B) {
	bus := NewBus()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s := bus.Subscribe("topic", func(string, interface{}) {}, 0)
		s.Unsubscribe()
	}
}
