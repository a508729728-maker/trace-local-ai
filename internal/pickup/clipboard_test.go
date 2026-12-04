package pickup

import (
	"testing"

	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// newTestMonitor 构造仅用于文本记录逻辑的采集器（无 Wails 上下文，Emit 自动忽略）
func newTestMonitor(t *testing.T) (*clipboardMonitor, *HistoryStore) {
	t.Helper()
	hs := openTestHistory(t)
	logger := utils.NewLoggerWithDir(t.TempDir())
	// 先关日志文件再删临时目录（t.Cleanup 后注册先执行），避免 Windows 文件占用
	t.Cleanup(logger.Close)
	rt := &Runtime{Logger: logger}
	rt.history = hs
	return &clipboardMonitor{rt: rt}, hs
}

// TestObserveTextEventAndPollDedup 事件路径与兜底轮询不得重复记录同一文本
func TestObserveTextEventAndPollDedup(t *testing.T) {
	m, hs := newTestMonitor(t)

	m.observeText([]byte("hello"), false)
	// 兜底轮询读到同一内容：跳过，不重复入库
	m.observeText([]byte("hello"), true)

	items, err := hs.List("text", "", 0)
	if err != nil {
		t.Fatalf("List error = %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("len = %d, want 1 (poll must not duplicate event)", len(items))
	}

	// 复制 A → B → A：事件路径必须重新置顶 A
	m.observeText([]byte("world"), false)
	m.observeText([]byte("hello"), false)
	items, _ = hs.List("text", "", 0)
	if len(items) != 2 {
		t.Fatalf("len = %d, want 2 (text dedup)", len(items))
	}
	if items[0].Content != "hello" {
		t.Errorf("re-copied text should rank first, got %q", items[0].Content)
	}
}

// TestObserveTextPollRecoversMissedEvent 事件读取失败（库内会推进序号丢弃该次变更）时，
// 兜底轮询应能补采到文本，避免永久漏记。
func TestObserveTextPollRecoversMissedEvent(t *testing.T) {
	m, hs := newTestMonitor(t)

	// 模拟事件丢失：只有轮询观察到内容
	m.observeText([]byte("missed-event"), true)
	items, err := hs.List("text", "", 0)
	if err != nil {
		t.Fatalf("List error = %v", err)
	}
	if len(items) != 1 || items[0].Content != "missed-event" {
		t.Fatalf("poll should record missed text, got %+v", items)
	}

	// 下一轮轮询内容未变：不重复记录
	m.observeText([]byte("missed-event"), true)
	items, _ = hs.List("text", "", 0)
	if len(items) != 1 {
		t.Errorf("len = %d, want 1 (unchanged poll must be skipped)", len(items))
	}

	// 轮询到新内容：正常记录并置顶
	m.observeText([]byte("newer"), true)
	items, _ = hs.List("text", "", 0)
	if len(items) != 2 || items[0].Content != "newer" {
		t.Errorf("new polled content should be recorded and ranked first, got %+v", items)
	}
}

// TestObserveTextEmptySkipped 空文本（剪贴板被清空）不产生记录
func TestObserveTextEmptySkipped(t *testing.T) {
	m, hs := newTestMonitor(t)

	m.observeText(nil, false)
	m.observeText(nil, true)
	m.observeText([]byte(""), false)

	items, _ := hs.List("text", "", 0)
	if len(items) != 0 {
		t.Errorf("len = %d, want 0 for empty text", len(items))
	}
}
