package app

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime/debug"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/a508729728-maker/trace-local-ai/internal/feedback"
	"github.com/a508729728-maker/trace-local-ai/internal/kernel"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/service"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// AIService AI助手服务 Wails 绑定
type AIService struct {
	svc *service.AIService
	k   *kernel.Kernel

	// AI 回答反馈（👍/👎，RLHF 原始信号）：只落聚合计数，不存对话原文。
	aiFeedback *feedback.AIStore

	// 进行中的流式会话取消表：streamId → cancel。
	// 用户输入新查询时前端调用 CancelChatStream 掐断旧流，避免慢回答覆盖新界面。
	mu      sync.Mutex
	cancels map[string]context.CancelFunc
}

// NewAIService 创建AI助手服务
func NewAIService(k *kernel.Kernel) *AIService {
	logger := k.GetLogger()
	if logger == nil {
		logger = utils.NewLogger()
	}
	aiService := service.NewAIService(logger)
	// P3-7 C3：kernel Getter 现返回"消费侧接口"，service.AIService 的 Set* 仍接收具体类型，
	// 此处将 getter 返回值断言回具体实现后注入；断言失败（nil/未初始化）按原 nil 语义传入 nil。
	aiService.SetPluginManager(asPluginManager(k.GetPluginManager()))
	aiService.SetSearchService(asSearchService(k.GetSearchService()))
	aiService.SetConfigService(asConfigService(k.GetConfigService()))
	// 大文件流水线 P0 §3.5：切片正文库检索回填（FTS5 未就绪时 getter 返回 nil，回填自动跳过）。
	aiService.SetChunkReader(k.GetChunkStore())
	// P1 监控：注入 AI 首 Token 时间记录器（真流式首帧到达即上报，供 /metrics 导出 TTFT）。
	// kernel.metrics 未初始化（GetMetrics()==nil）时按 AIService 约定"nil=不采集"跳过注入。
	if mc := k.GetMetrics(); mc != nil {
		aiService.SetTTFTRecorder(mc.RecordTTFT)
	}

	// 阶段三阶梯三：高危动作确认闸门的通道接线——
	// ① 确认请求经 Wails 事件推送前端弹窗；② open_ui 工具复用 Kernel 插件 UI 动作执行器。
	// wailsCtx 未就绪时 Kernel.EmitAIActionPlan 静默丢弃，闸门超时后按拒绝处理（fail-closed）。
	aiService.SetActionPlanEmitter(k.EmitAIActionPlan)
	aiService.SetUIActionHandler(k.RunUIAction)

	return &AIService{
		svc:        aiService,
		k:          k,
		aiFeedback: feedback.NewAIStore(filepath.Join(utils.GetDataDirectory(), "ai_feedback.json")),
		cancels:    make(map[string]context.CancelFunc),
	}
}

// RecordAnswerFeedback 记录 AI 回答反馈（👍/👎，RLHF 原始信号）。
// 仅落本地聚合计数（赞/踩），不存对话原文，与搜索反馈同一隐私口径。
func (s *AIService) RecordAnswerFeedback(action string) error {
	if s.aiFeedback == nil {
		return fmt.Errorf("AI 反馈存储未初始化")
	}
	if !s.aiFeedback.Record(action) {
		return fmt.Errorf("非法反馈动作: %s（仅支持 like/dislike）", action)
	}
	return nil
}

// CancelChatStream 取消指定流式会话（前端切换搜索词时调用）。
// 取消后：在途 LLM 请求被中止，后端不再向前端推送该 streamId 的任何事件。
func (s *AIService) CancelChatStream(streamID string) {
	if streamID == "" {
		return
	}
	s.mu.Lock()
	cancel := s.cancels[streamID]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
		s.k.GetLogger().Infof("[AIService.ChatStream] Stream canceled: %s", streamID)
	}
}

// RespondActionPlan 前端回传动作确认决策（阶段三阶梯三）。
// approved=false 表示用户拒绝，对应批次写操作一律不执行。
func (s *AIService) RespondActionPlan(planID string, approved bool) error {
	if !s.svc.ResolveActionPlan(planID, approved) {
		return fmt.Errorf("动作确认已失效或不存在：%s", planID)
	}
	return nil
}

// SinkWiki 把当前 AI 回复沉淀为知识库文档（AI 对话底部的「沉淀为 Wiki」）。
//
// 两段式交互：
//   - 首次调用 Mode 为空：先做一次 Top1 RAG 判重，相似度 > 0.85 直接返回
//     Status=conflict + 已有文档信息，前端弹「覆盖 / 追加 / 新建」；
//   - 用户选定后带 Mode（new/overwrite/append）+ DocID 再次调用完成写入。
//
// 写入走 rag.create_document（doc_id 幂等 upsert），插件侧只对这篇文档重新
// 分块与向量化，即对新文章做增量索引，无需重建整库。
func (s *AIService) SinkWiki(req model.WikiSinkRequest) (*model.WikiSinkResult, error) {
	svc := s.k.GetWikiSinkService()
	if svc == nil {
		return nil, fmt.Errorf("知识库沉淀服务未初始化")
	}
	return svc.Sink(req)
}

// ChatStream 流式对话，通过 Wails Events 向前端实时推送语义分片后的文本块
// @version v1.1
// 事件列表：
//   - ai-stream-start:  {streamId}                 流式开始
//   - ai-stream-status: {streamId, status}         处理状态更新（字符串）
//   - ai-stream-status-v2: {streamId, step, message, timestamp, duration, round, tool_name}  结构化状态更新
//   - ai-stream-chunk:  {streamId, content}        语义文本块
//   - ai-stream-reasoning: {streamId, content}     模型思考过程（独立通道，不混入正文）
//   - ai-stream-done:   {streamId, fullReply, references, confidence}  流式完成
//   - ai-stream-error:  {streamId, error}          流式错误
func (s *AIService) ChatStream(req model.ChatRequest) string {
	ctx := s.k.GetWailsContext()
	streamID := fmt.Sprintf("stream-%d", time.Now().UnixNano())

	// 每个流一个可取消 ctx：前端切换搜索词时通过 CancelChatStream 掐断旧流
	streamCtx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.cancels[streamID] = cancel
	s.mu.Unlock()

	// 取消后不再向前端推送任何事件（前端已解绑该 streamId 的监听）
	emit := func(event string, payload map[string]interface{}) {
		if streamCtx.Err() != nil {
			return
		}
		runtime.EventsEmit(ctx, event, payload)
	}

	// 发射开始事件
	emit("ai-stream-start", map[string]interface{}{
		"streamId": streamID,
	})

	// 在 goroutine 中执行流式请求
	go func() {
		// 会话结束（完成/失败/取消）统一注销取消表并释放 ctx
		defer func() {
			s.mu.Lock()
			delete(s.cancels, streamID)
			s.mu.Unlock()
			cancel()
		}()
		// H-9：goroutine 首行 defer recover——panic 不崩溃应用，
		// 记录堆栈日志并向前端推送 ai-stream-error，避免前端永久等待
		defer func() {
			if r := recover(); r != nil {
				stack := debug.Stack()
				s.k.GetLogger().Errorf("[AIService.ChatStream] Panic recovered: %v\n%s", r, stack)
				emit("ai-stream-error", map[string]interface{}{
					"streamId": streamID,
					"error":    fmt.Sprintf("AI 处理异常: %v", r),
				})
			}
		}()

		refs, refRemap, conf, err := s.svc.ChatStream(streamCtx, req.Messages, func(chunk string) {
			emit("ai-stream-chunk", map[string]interface{}{
				"streamId": streamID,
				"content":  chunk,
			})
		}, func(status string) {
			emit("ai-stream-status", map[string]interface{}{
				"streamId": streamID,
				"status":   status,
			})
		}, func(event model.FCStatusEvent) {
			emit("ai-stream-status-v2", map[string]interface{}{
				"streamId":  streamID,
				"step":      event.Step,
				"message":   event.Message,
				"timestamp": event.Timestamp,
				"duration":  event.Duration,
				"round":     event.Round,
				"tool_name": event.ToolName,
			})
		}, func(reasoning string) {
			emit("ai-stream-reasoning", map[string]interface{}{
				"streamId": streamID,
				"content":  reasoning,
			})
		})

		// 用户已取消：静默退出，不向前端发错误/完成事件
		if streamCtx.Err() != nil {
			return
		}

		if err != nil {
			emit("ai-stream-error", map[string]interface{}{
				"streamId": streamID,
				"error":    err.Error(),
			})
			return
		}

		emit("ai-stream-done", map[string]interface{}{
			"streamId":       streamID,
			"references":     refsToMap(refs),
			// 旧→新引用编号映射（0-based Index；-1=未保留）：前端用它把流式正文中的
			// 旧标注 [来源N] 同步替换为新编号，与压缩后的 references 对齐。
			"referenceRemap": refRemap,
			"confidence":     conf,
		})

		// f4 AI 参考文件反向注入：把回答引用的源文件（已索引部分）推送到搜索列表，
		// 与 f3 语义回填共用同一前端事件（同 query 校验 + path 去重由前端统一处理）。
		if len(refs) > 0 {
			s.emitAIRefAugment(lastUserMessage(req), refs)
		}
	}()

	return streamID
}

// refsToMap 将 model.Reference 切片转换为前端友好的 map 切片
func refsToMap(refs []model.Reference) []map[string]interface{} {
	if refs == nil {
		return nil
	}
	result := make([]map[string]interface{}, len(refs))
	for i, ref := range refs {
		result[i] = map[string]interface{}{
			"index":       ref.Index,
			"source_file": ref.SourceFile,
			"chunk_id":    ref.ChunkID,
			"content":     ref.Content,
			"score":       ref.Score,
			"line_start":  ref.LineStart,
			"line_end":    ref.LineEnd,
		}
	}
	return result
}

// aiRefAugmentMax AI 参考文件反向注入的文件数上限（refs 已按相关性排序，取头部即可）
const aiRefAugmentMax = 10

// lastUserMessage 取请求消息中最后一条用户消息内容（即本次搜索查询词），供前端事件相关性校验
func lastUserMessage(req model.ChatRequest) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" {
			return req.Messages[i].Content
		}
	}
	return ""
}

// emitAIRefAugment 将 AI 回答引用的源文件反向注入搜索列表（f4）：
// 去重后的 source_file 批量回查已索引 FileInfo（幽灵/墓碑自动跳过），
// 经 search:results-augment 事件推送前端（同 query 才合并、按 path 去重、前置插入）。
func (s *AIService) emitAIRefAugment(query string, refs []model.Reference) {
	if query == "" {
		return
	}
	seen := make(map[string]struct{}, len(refs))
	paths := make([]string, 0, len(refs))
	for _, ref := range refs {
		if ref.SourceFile == "" {
			continue
		}
		if _, dup := seen[ref.SourceFile]; dup {
			continue
		}
		seen[ref.SourceFile] = struct{}{}
		paths = append(paths, ref.SourceFile)
		if len(paths) >= aiRefAugmentMax {
			break
		}
	}
	if len(paths) == 0 {
		return
	}
	searchSvc := asSearchService(s.k.GetSearchService())
	if searchSvc == nil {
		return
	}
	files := searchSvc.GetFilesByPaths(paths)
	if len(files) == 0 {
		return
	}
	if ctx := s.k.GetWailsContext(); ctx != nil {
		runtime.EventsEmit(ctx, "search:results-augment", map[string]interface{}{
			"query":  query,
			"source": "ai_ref",
			"files":  files,
		})
		s.k.GetLogger().Infof("[AIService.ChatStream] AI reference files injected into search list: query=%q, refs=%d, indexed=%d", query, len(paths), len(files))
	}
}

// ===== P3-7 C3：kernel Getter 消费侧接口 → service 具体类型断言辅助 =====

// asPluginManager 断言 plugin.PluginManagerPort 为 *plugin.Manager；失败返回 nil（原 nil 语义）
func asPluginManager(p plugin.PluginManagerPort) *plugin.Manager {
	if m, ok := p.(*plugin.Manager); ok {
		return m
	}
	return nil
}

// asSearchService 断言 service.SearchServicePort 为 *service.SearchService；失败返回 nil（原 nil 语义）
func asSearchService(p service.SearchServicePort) *service.SearchService {
	if s, ok := p.(*service.SearchService); ok {
		return s
	}
	return nil
}

// asConfigService 断言 service.ConfigServicePort 为 *service.ConfigService；失败返回 nil（原 nil 语义）
func asConfigService(p service.ConfigServicePort) *service.ConfigService {
	if c, ok := p.(*service.ConfigService); ok {
		return c
	}
	return nil
}
