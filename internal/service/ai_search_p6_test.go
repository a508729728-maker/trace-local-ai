package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// TestRetrievalSignalTexts 校验三档降级信号与应答规则的文案口径。
// 模型只有看到「以下结果来自关键词匹配」这类明确指令，才会如实告知用户，
// 因此这里把关键措辞固化为契约，防止后续改动悄悄弱化。
func TestRetrievalSignalTexts(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		mustHave []string
	}{
		{
			name:     "fallback",
			text:     retrievalFallbackSignal,
			mustHave: []string{"[RETRIEVAL_FALLBACK]", "以下结果来自关键词匹配", "不得编造"},
		},
		{
			name:     "unavailable",
			text:     retrievalUnavailableSignal,
			mustHave: []string{"[RETRIEVAL_UNAVAILABLE]", "不得编造"},
		},
		{
			name:     "async",
			text:     retrievalAsyncNote,
			mustHave: []string{"[RETRIEVAL_ASYNC]", "异步补入", "非本轮实时结果"},
		},
		{
			name:     "rules",
			text:     retrievalSignalRules,
			mustHave: []string{"[RETRIEVAL_FALLBACK]", "[RETRIEVAL_UNAVAILABLE]", "[RETRIEVAL_ASYNC]", "[NO_LOCAL_MATCH]", "以下结果来自关键词匹配"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if strings.TrimSpace(tt.text) == "" {
				t.Fatalf("%s 文案不能为空", tt.name)
			}
			for _, want := range tt.mustHave {
				if !strings.Contains(tt.text, want) {
					t.Errorf("%s 文案缺少关键措辞 %q：%s", tt.name, want, tt.text)
				}
			}
		})
	}
}

// TestSearchForTool_NoDeps 无插件、无搜索服务时：不得卡在语义通道，
// 且必须落到 [NO_LOCAL_MATCH]（而不是 [RETRIEVAL_UNAVAILABLE]，避免模型声称检索失败）。
func TestSearchForTool_NoDeps(t *testing.T) {
	s := &AIService{ragCache: NewRAGCache(8, time.Minute)}

	done := make(chan string, 1)
	go func() { done <- s.searchForTool(context.Background(), "架构设计", nil) }()

	select {
	case got := <-done:
		if got != noLocalMatchSignal {
			t.Fatalf("期望 [NO_LOCAL_MATCH]，实际：%q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("searchForTool 在依赖缺失时未能快速返回（疑似阻塞在语义通道）")
	}
	if len(s.lastKbReferences) != 0 {
		t.Fatalf("无命中不应留下引用：%v", s.lastKbReferences)
	}
}

// TestSearchKnowledgeBaseWithTimeout_AsyncCachePrefix 异步补入的缓存条目命中时，
// 必须在素材前插入 [RETRIEVAL_ASYNC] 标记（P6：迟到结果只用于下一轮，且必须显著标注）。
func TestSearchKnowledgeBaseWithTimeout_AsyncCachePrefix(t *testing.T) {
	s := &AIService{ragCache: NewRAGCache(8, time.Minute)}
	refs := []model.Reference{{Index: 1, SourceFile: "/tmp/a.md", Score: 0.8}}
	s.ragCache.Set(CacheKey("异步查询"), ragCacheValue{
		Text:  "素材正文",
		Refs:  refs,
		Async: true,
	})

	got, state := s.searchKnowledgeBaseWithTimeout(context.Background(), "异步查询", nil)
	if state != semanticOK {
		t.Fatalf("缓存命中应返回 semanticOK，实际 %d", state)
	}
	if !strings.HasPrefix(got, retrievalAsyncNote+"\n") {
		t.Fatalf("异步缓存命中必须前置 [RETRIEVAL_ASYNC]，实际：%q", got)
	}
	if !strings.Contains(got, "素材正文") {
		t.Fatalf("缓存正文丢失：%q", got)
	}
	if len(s.lastKbReferences) != 1 || s.lastKbReferences[0].SourceFile != "/tmp/a.md" {
		t.Fatalf("缓存命中应恢复引用，实际：%v", s.lastKbReferences)
	}
	if s.lastKbConfidence != 0.8 {
		t.Fatalf("缓存命中应恢复置信度 0.8，实际 %v", s.lastKbConfidence)
	}
}

// TestSearchKnowledgeBaseWithTimeout_SyncCacheNoPrefix 非异步缓存命中不得附加任何降级标记。
func TestSearchKnowledgeBaseWithTimeout_SyncCacheNoPrefix(t *testing.T) {
	s := &AIService{ragCache: NewRAGCache(8, time.Minute)}
	s.ragCache.Set(CacheKey("普通查询"), ragCacheValue{Text: "素材正文"})

	got, state := s.searchKnowledgeBaseWithTimeout(context.Background(), "普通查询", nil)
	if state != semanticOK {
		t.Fatalf("缓存命中应返回 semanticOK，实际 %d", state)
	}
	if got != "素材正文" {
		t.Fatalf("正常缓存命中不应改写正文，实际：%q", got)
	}
}

// TestCacheKBResult_CopiesRefs 缓存写入必须复制引用切片，
// 避免调用方后续改动（如重建 references 时复用底层数组）污染缓存。
func TestCacheKBResult_CopiesRefs(t *testing.T) {
	s := &AIService{ragCache: NewRAGCache(8, time.Minute)}
	refs := []model.Reference{{Index: 1, SourceFile: "/tmp/a.md", Score: 0.9}}
	s.cacheKBResult("拷贝查询", "正文", refs, true)
	refs[0].SourceFile = "/tmp/mutated.md"

	v, ok := s.ragCache.Get(CacheKey("拷贝查询"))
	if !ok {
		t.Fatal("缓存未写入")
	}
	got, isOK := v.(ragCacheValue)
	if !isOK {
		t.Fatalf("缓存类型错误：%T", v)
	}
	if got.Refs[0].SourceFile != "/tmp/a.md" {
		t.Fatalf("引用未被复制，缓存被外部修改污染：%v", got.Refs)
	}
	if !got.Async {
		t.Fatal("异步标记丢失")
	}
}

// TestCacheKBResult_EmptyTextIgnored 空正文不入缓存（避免缓存住「无命中」导致后续同 query 永远拿不到结果）。
func TestCacheKBResult_EmptyTextIgnored(t *testing.T) {
	s := &AIService{ragCache: NewRAGCache(8, time.Minute)}
	s.cacheKBResult("空正文", "", nil, false)
	if _, ok := s.ragCache.Get(CacheKey("空正文")); ok {
		t.Fatal("空正文不应写入缓存")
	}
}

// TestSearchForTool_StatusCallbackNotCalledOnFastPath 语义通道不可用时属于快速失败，
// 不应触发软截止状态提示（15s 提示只给「真的在等」的场景用）。
func TestSearchForTool_StatusCallbackNotCalledOnFastPath(t *testing.T) {
	s := &AIService{ragCache: NewRAGCache(8, time.Minute)}
	var statuses []string
	_ = s.searchForTool(context.Background(), "架构设计", func(st string) { statuses = append(statuses, st) })
	if len(statuses) != 0 {
		t.Fatalf("快速失败路径不应推送状态提示，实际：%v", statuses)
	}
}

// TestIsVectorPluginQuickAvailable_ReadinessGate P3 就绪门禁回归：health = 存活（liveness
// 语义），语义通道是否就绪另看 busy/embedder_ready——插件忙（建索引/初始化/合并，ONNX 推理
// 占满 CPU）或嵌入模型未加载时必须返回 false，让上层秒降级 FTS5，而不是发起语义 RPC
// 挂到 30s 硬截止干等（AI 首问 27s 卡顿的根因）。
func TestIsVectorPluginQuickAvailable_ReadinessGate(t *testing.T) {
	cases := []struct {
		name    string
		resp    string
		want    bool
		wantWhy []string // 不可用时 lastHealthReason 必须包含的片段
	}{
		{name: "就绪放行", resp: `{"healthy":true,"busy":false,"embedder_ready":true,"status":"ready"}`, want: true},
		{name: "插件忙-建索引中", resp: `{"healthy":true,"busy":true,"embedder_ready":true,"status":"building"}`, want: false, wantWhy: []string{"忙", "building"}},
		{name: "嵌入模型未就绪", resp: `{"healthy":true,"busy":false,"embedder_ready":false,"status":"ready"}`, want: false, wantWhy: []string{"嵌入模型未就绪"}},
		{name: "进程不健康", resp: `{"healthy":false,"busy":false,"embedder_ready":true,"status":"error"}`, want: false, wantWhy: []string{"healthy=false"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// 每个子用例独立 Manager，避免同一 hook 重复注册的语义歧义
			logger := utils.NewLoggerWithDir("./tmp-test-logs")
			t.Cleanup(logger.Close)
			mgr := plugin.NewManager("./tmp-test-plugins", logger)
			s := NewAIService(logger)
			s.SetPluginManager(mgr)

			mgr.RegisterHook(plugin.HookVectorHealth, func(_ context.Context, _ []byte) ([]byte, error) {
				return []byte(tc.resp), nil
			}, 0, "vector")

			got := s.isVectorPluginQuickAvailable()
			if got != tc.want {
				t.Fatalf("isVectorPluginQuickAvailable = %v, want %v（reason=%s）", got, tc.want, s.lastHealthReason)
			}
			if !tc.want {
				for _, frag := range tc.wantWhy {
					if !strings.Contains(s.lastHealthReason, frag) {
						t.Errorf("lastHealthReason = %q, want contains %q", s.lastHealthReason, frag)
					}
				}
			}
		})
	}
}
