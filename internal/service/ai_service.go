package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sirupsen/logrus"

	"github.com/a508729728-maker/trace-local-ai/internal/infra/health"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin"
	"github.com/a508729728-maker/trace-local-ai/internal/service/archassist"
	"github.com/a508729728-maker/trace-local-ai/internal/skills"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

const (
	defaultHTTPTimeout = 120 * time.Second
	maxFileReadSize    = 500 * 1024
	maxAnalyzeFiles    = 5

	// 插件 Chat 熔断配置：防止插件故障导致 AI 助手持续超时
	pluginChatFailureThreshold = 3                 // 连续失败次数触发熔断（容忍偶发抖动）
	pluginChatCooldownDuration = 30 * time.Second  // 熔断冷却时间（30秒快速自愈）
	pluginChatTimeout          = 120 * time.Second // RPC 兜底超时（P6：与 HTTP 直连 180s 分层，避免长回答被提前掐断）
)

// FCUnsupportedError 表示当前 LLM 模型不支持 Function Calling
// 此错误不应触发降级路径，应直接返回友好提示给前端
type FCUnsupportedError struct {
	innerErr error
}

func (e *FCUnsupportedError) Error() string {
	return e.innerErr.Error()
}

func (e *FCUnsupportedError) Unwrap() error {
	return e.innerErr
}

// IsFCUnsupportedError 判断错误是否为模型不支持 FC
func IsFCUnsupportedError(err error) bool {
	_, ok := err.(*FCUnsupportedError)
	return ok
}

// ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
// 带链路追踪的日志辅助：trace_id 经 context.Context 传递，
// 正式版日志显示 [ID:xxxx] 短标识，测试版诊断日志可按 trace_id 串联完整链路。
// ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━

func (s *AIService) logD(ctx context.Context, format string, args ...interface{}) {
	s.logAt(logrus.DebugLevel, ctx, format, args...)
}

func (s *AIService) logI(ctx context.Context, format string, args ...interface{}) {
	s.logAt(logrus.InfoLevel, ctx, format, args...)
}

func (s *AIService) logW(ctx context.Context, format string, args ...interface{}) {
	s.logAt(logrus.WarnLevel, ctx, format, args...)
}

func (s *AIService) logE(ctx context.Context, format string, args ...interface{}) {
	s.logAt(logrus.ErrorLevel, ctx, format, args...)
}

func (s *AIService) logAt(level logrus.Level, ctx context.Context, format string, args ...interface{}) {
	if s.logger == nil {
		return
	}
	fields := logrus.Fields{}
	if tid := utils.TraceIDFromContext(ctx); tid != "" {
		fields["trace_id"] = tid
	}
	s.logger.EntryAt(level, fields, format, args...)
}

// AIService AI对话服务
type AIService struct {
	client           *http.Client
	logger           *utils.Logger
	pluginManager    *plugin.Manager
	searchService    *SearchService // 降级搜索服务，插件不可用时使用
	configService    *ConfigService // 配置服务，用于读取流式配置
	chunkReader      ChunkReader    // 切片正文库（P0 §3.5 检索回填；nil = 不启用）
	ragCache         *RAGCache      // §4.4 d-edge：RAG 检索结果 LRU 缓存（超时结果写缓存复用）
	lastKbReferences []model.Reference
	lastKbConfidence float64
	// lastFloorFiltered P3：本轮向量召回曾命中但全部被引用相似度下限（0.6）过滤。
	// searchForTool 据此在"所有通道均无可用素材"时输出弱素材信号（忽略素材、按通用知识作答）。
	lastFloorFiltered bool
	// lastRelevanceGate 本轮混合检索 Top1 相似度低于相关性熔断阈值（默认 0.45）。
	// 与 lastFloorFiltered 的区别：熔断发生在融合结果层（TopScore），
	// 命中后整轮素材作废，searchForTool 直接输出 weakLocalMatchSignal。
	lastRelevanceGate bool
	// lastHealthReason 本轮向量插件健康探测失败的具体原因（超时/未就绪/未注册/错误）。
	// 供关键词降级时把"为什么语义不可用"透出到模型提示与日志，避免只看到笼统的"暂不可用"。
	lastHealthReason string
	lastArch         *archassist.Enrichment // 架构辅助模式富集（方案 v1.1 P0）；nil=非 arch 模式。无锁实例字段，仿 lastKbReferences 先例

	// 插件 Chat 熔断器（2-16：复用通用熔断器 infra/health.CircuitBreaker，消除手写实现）
	pluginChatCB *health.CircuitBreaker

	// P1 监控：AI 首 Token 时间记录器（由 app 层注入 metrics.Collector.RecordTTFT；nil=不采集）
	ttftRecorder func(durationMs int64)

	// 阶段三阶梯三：高危动作确认闸门（由 NewAIService 初始化 + app 层注入 emitter）。
	// nil = 未经标准构造（如测试直接 &AIService{}）→ 跳过确认以保持既有行为。
	actionGate *ActionGate

	// uiActionHandler 主程序前端 UI 动作执行器（由 app 层注入，供 open_ui 工具调用）。
	// 未注入时 open_ui 返回不可用，不影响其它工具。
	uiActionHandler func(action, params string) bool

	// skillProvider 技能管理插件托管的技能来源（由 SetPluginManager 注入）。
	// nil / 插件未安装时 getToolDefs 不暴露 use_skill，AI 行为与现状一致。
	skillProvider skills.RemoteProvider
}

// NewAIService 创建AI服务实例
func NewAIService(logger *utils.Logger) *AIService {
	return &AIService{
		client:       &http.Client{Timeout: defaultHTTPTimeout},
		logger:       logger,
		pluginChatCB: health.NewCircuitBreaker(pluginChatFailureThreshold, pluginChatCooldownDuration),
		ragCache:     NewRAGCache(256, 5*time.Minute), // §4.4 d-edge：RAG 检索结果缓存（容量 256，TTL 5 分钟）
		actionGate:   NewActionGate(defaultActionConfirmTimeout),
	}
}

// SetActionPlanEmitter 注入动作确认请求的推送器（由 app 层接 Wails EventsEmit）。
// 未注入时确认闸门 fail-closed：写类动作一律不执行，防未授权落盘。
func (s *AIService) SetActionPlanEmitter(fn func(ActionPlan)) {
	if s.actionGate != nil {
		s.actionGate.SetEmitter(fn)
	}
}

// ResolveActionPlan 处理前端回传的动作确认决策；返回 false 表示计划不存在或已过期。
func (s *AIService) ResolveActionPlan(planID string, approved bool) bool {
	if s.actionGate == nil {
		return false
	}
	return s.actionGate.Resolve(planID, approved)
}

// SetUIActionHandler 注入主程序前端 UI 动作执行器（供 open_ui 工具使用）。
func (s *AIService) SetUIActionHandler(fn func(action, params string) bool) {
	s.uiActionHandler = fn
}

// SetPluginManager 设置插件管理器
func (s *AIService) SetPluginManager(pm *plugin.Manager) {
	s.pluginManager = pm
	if pm != nil {
		s.skillProvider = newPluginSkillProvider(pm)
	}
}

// SetSearchService 设置降级搜索服务（插件不可用时用于本地文件检索）
func (s *AIService) SetSearchService(ss *SearchService) {
	s.searchService = ss
}

// SetConfigService 设置配置服务（用于读取流式配置等）
func (s *AIService) SetConfigService(cs *ConfigService) {
	s.configService = cs
}

// SetTTFTRecorder 设置 AI 首 Token 时间记录器（P1 监控，metrics.Collector.RecordTTFT；nil 可取消采集）
func (s *AIService) SetTTFTRecorder(fn func(durationMs int64)) {
	s.ttftRecorder = fn
}

// getMaxToolRounds 获取工具调用最大轮次（从配置读取，默认8）
func (s *AIService) getMaxToolRounds() int {
	if s.configService != nil {
		cfg := s.configService.GetStreamConfig()
		if cfg.MaxToolRounds > 0 {
			return cfg.MaxToolRounds
		}
	}
	return 8
}

// getContextWindowRounds 获取上下文滑动窗口轮数（从配置读取，默认4）
func (s *AIService) getContextWindowRounds() int {
	if s.configService != nil {
		cfg := s.configService.GetStreamConfig()
		if cfg.ContextWindowRounds > 0 {
			return cfg.ContextWindowRounds
		}
	}
	return 4
}

// Chat 发送对话请求并返回回复
func (s *AIService) Chat(messages []model.ChatMessage) (string, []model.Reference, float64, error) {
	// trace_id 全链路串接：Chat 可被 App 层直接调用，入口即生成；ChatStream 有自己的入口 trace
	ctx := utils.ContextWithTraceID(context.Background(), utils.GenerateTraceID())
	// 引用收集器随 ctx 传递：FC 多轮检索只增不覆盖，并发会话互不污染
	ctx = withTurnCitations(ctx)

	s.lastKbReferences = nil
	s.lastKbConfidence = 0

	// 2-13：空指令校验——空消息直接报错，避免静默成功或无效请求
	if err := validateChatMessages(messages); err != nil {
		return "", nil, 0, err
	}

	// 上下文滑动窗口：避免旧对话无限膨胀
	messages = s.trimContextWindow(messages)

	// 记录失败原因，用于降级失败时暴露真实错误
	var pluginFailReason string

	if s.pluginManager != nil {
		// 检查插件 Chat 熔断器状态
		if s.isPluginChatBroken() {
			pluginFailReason = "智能工坊暂时不可用"
			if s.logger != nil {
				s.logger.Warn("[AI] Plugin chat circuit breaker is open, skipping plugin chat")
			}
		} else {
			// 优先使用 HTTP 直连通道（避免 RPC 30s 超时，HTTP 有 120s 超时）
			reply, err := s.chatViaPluginHTTP(ctx, messages, nil, nil)
			if err == nil {
				s.recordPluginChatSuccess()
				turnRefs, conf := s.finalTurnRefs(ctx)
				refs := filterCitedReferences(reply, turnRefs)
				// 回答自述本地未找到/未使用本地资料时，来源列表不下发
				if declinesLocalRefs(reply) {
					refs = nil
				}
				reply = sanitizeAnswerCitations(reply, turnRefs)
				// 编号压缩为连续 + 正文标注同步替换（非流式正文未发出，后端可直接替换）
				if len(refs) > 0 {
					var remap []int
					refs, remap = RenumberCitedReferences(reply, refs)
					reply = remapAnswerSourceLabels(reply, remap)
				}
				return reply, refs, conf, nil
			}
			// 模型不支持 FC 时，放弃所有降级路径，直接返回友好提示
			if IsFCUnsupportedError(err) {
				if s.logger != nil {
					s.logger.Errorf("[AI] Model does not support Function Calling, skipping all fallbacks")
				}
				return "", nil, 0, fmt.Errorf("当前模型不支持 Function Calling（工具调用）功能。\n\n请切换到支持工具调用的模型，例如：\n• Kimi-K2.6\n• GLM-5.1\n• DeepSeek-V4-Flash\n\n在「设置 → AI 模型」中切换后即可正常使用智能工坊的全部功能。")
			}
			pluginFailReason = fmt.Sprintf("HTTP 直连失败: %v", err)
			s.logger.Warnf("[AI] HTTP chat via plugin failed, trying RPC fallback: %v", err)

			// HTTP 失败，尝试 RPC 兜底（RPC 可能因 ONNX 推理阻塞而超时）
			reply, err = s.chatViaPluginWithTimeout(ctx, messages, pluginChatTimeout)
			if err == nil {
				s.recordPluginChatSuccess()
				turnRefs, conf := s.finalTurnRefs(ctx)
				refs := filterCitedReferences(reply, turnRefs)
				// 回答自述本地未找到/未使用本地资料时，来源列表不下发
				if declinesLocalRefs(reply) {
					refs = nil
				}
				reply = sanitizeAnswerCitations(reply, turnRefs)
				// 编号压缩为连续 + 正文标注同步替换（非流式正文未发出，后端可直接替换）
				if len(refs) > 0 {
					var remap []int
					refs, remap = RenumberCitedReferences(reply, refs)
					reply = remapAnswerSourceLabels(reply, remap)
				}
				return reply, refs, conf, nil
			}
			if model.IsPermanentError(err) {
				if s.logger != nil {
					s.logger.Errorf("AI Chat permanent error, skip fallback: %v", err)
				}
				return "", nil, 0, err
			}
			pluginFailReason = err.Error()
			s.recordPluginChatFailure(err)
			if s.logger != nil {
				s.logger.Warnf("AI Chat via plugin failed: %v", err)
			}
		}
	}

	// 插件全部通道失败：LLM 主链路（插件 HTTP/RPC 直连上游 API）已覆盖全部场景，
	// 此处直接返回插件失败原因。
	if pluginFailReason != "" {
		return "", nil, 0, fmt.Errorf("AI 助手暂不可用：%s。（搜索功能不受影响）", pluginFailReason)
	}
	return "", nil, 0, fmt.Errorf("AI 助手暂不可用：智能工坊插件未响应。（搜索功能不受影响）")
}

// chatViaPluginWithTimeout 带超时保护的插件调用
// 注意：LLM 聊天仅需 HTTP 调用硅基流动 API，不依赖 ONNX 推理，
// 因此不会因向量索引（ONNX 繁忙）而阻塞。仅在插件完全不可用时才降级。
func (s *AIService) chatViaPluginWithTimeout(ctx context.Context, messages []model.ChatMessage, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type result struct {
		reply string
		err   error
	}
	resultCh := make(chan result, 1)
	go func() {
		reply, err := s.chatViaPlugin(ctx, messages)
		resultCh <- result{reply, err}
	}()

	select {
	case r := <-resultCh:
		return r.reply, r.err
	case <-ctx.Done():
		s.logE(ctx, "插件聊天超时（%v），正在切换备用通道", timeout)
		return "", fmt.Errorf("plugin chat timeout after %v", timeout)
	}
}

// chatViaPlugin 通过向量插件的LLM发送对话
func (s *AIService) chatViaPlugin(ctx context.Context, messages []model.ChatMessage) (string, error) {
	// P3-1：走 Manager 薄转发（HasHooks），不直连 hookManager
	if s.pluginManager == nil || !s.pluginManager.HasHooks(plugin.HookVectorChat) {
		return "", fmt.Errorf("vector plugin LLM not available")
	}

	userMsg := messages[len(messages)-1].Content

	systemPrompt := s.buildSystemPrompt(ctx, userMsg)

	params, _ := json.Marshal(map[string]interface{}{
		"message": userMsg,
		"system":  systemPrompt,
	})
	result := s.pluginManager.TriggerHook(plugin.HookVectorChat, params)

	var resp struct {
		Reply  string `json:"reply"`
		Error  string `json:"error"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(result, &resp); err != nil {
		return "", fmt.Errorf("parse plugin response: %w", err)
	}
	if resp.Error != "" {
		if resp.Status == "permanent_error" {
			if strings.Contains(resp.Error, "余额不足") {
				return "", fmt.Errorf("%w: %s", model.PermErrBalanceInsufficient, resp.Error)
			}
			if strings.Contains(resp.Error, "认证失败") {
				return "", fmt.Errorf("%w: %s", model.PermErrAuthFailed, resp.Error)
			}
		}
		return "", fmt.Errorf("plugin error: %s", resp.Error)
	}
	if resp.Reply == "" {
		return "", fmt.Errorf("plugin returned empty reply")
	}

	// V1 修复：移除 LLM 回复文本的自动执行（旧实现扫描 {"action"...} JSON 自动执行命令）。
	// 该路径是 prompt injection 的 RCE 入口：恶意文档可诱导 LLM 在回复中输出 execute JSON 而无条件执行。
	// 命令执行仅保留两条受控路径：① FC 工具调用（ai_tool_exec 的 create_file/delete_file 等，
	// 已做路径白名单 + 安全模式校验）；② 用户在前端显式触发的技能/操作。
	//
	// 正文里的工具调用 JSON 既不执行也不下发：直接剥离，避免用户在气泡里看到原始 JSON。
	clean, leaked := stripLeakedToolCalls(resp.Reply)
	if leaked {
		s.logW(ctx, "已拦截回复正文中的工具调用 JSON（不执行、不下发前端）")
	}
	if strings.TrimSpace(clean) == "" {
		return blockedToolCallNotice, nil
	}
	return clean, nil
}

// ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
// 核心：LLM 自主决策的聊天流程（Function Calling 循环）
// 用户消息 → LLM 决定是否调工具 → 系统执行 → 回传结果 → LLM 最终回复
// ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━

// llmMsg 标准 OpenAI 格式消息（用于 /chat/tools）
type llmMsg struct {
	Role             string                   `json:"role"`
	Content          string                   `json:"content,omitempty"`
	ToolCalls        []map[string]interface{} `json:"tool_calls,omitempty"`
	ToolCallID       string                   `json:"tool_call_id,omitempty"`
	ReasoningContent string                   `json:"reasoning_content,omitempty"`
}

// statusEvent 构造 FC 状态事件：Timestamp 取当前毫秒，Duration 取距本轮起点的毫秒数。
// start 传 time.Now() 即得到 Duration=0 的瞬时事件（与既有语义一致）。
func statusEvent(step, msg string, round int, start time.Time) model.FCStatusEvent {
	return model.FCStatusEvent{
		Step:      step,
		Message:   msg,
		Timestamp: time.Now().UnixMilli(),
		Duration:  time.Since(start).Milliseconds(),
		Round:     round,
	}
}

// chatTransport 插件 Chat HTTP 通道适配器：业务代码只依赖语义化方法，
// 插件 ID 与 Manager 的具体调用名收敛在此处。
type chatTransport struct {
	manager *plugin.Manager
}

func (t chatTransport) chatTools(ctx context.Context, params []byte) ([]byte, error) {
	return t.manager.CallPluginHTTPChatToolsContext(ctx, plugin.PluginIDVector, params)
}

func (t chatTransport) chatStream(ctx context.Context, params []byte) (io.ReadCloser, error) {
	return t.manager.CallPluginHTTPChatStreamContext(ctx, plugin.PluginIDVector, params)
}

func (s *AIService) chatTransport() chatTransport {
	return chatTransport{manager: s.pluginManager}
}

// normalizeToolCalls 补齐 tool_call 的 type 字段（OpenAI 规范要求）。
// 某些 API 提供商可能省略 type 字段，导致后续轮次请求被拒绝。
func normalizeToolCalls(toolCalls []map[string]interface{}) []map[string]interface{} {
	for _, tc := range toolCalls {
		if _, hasType := tc["type"]; !hasType || tc["type"] == "" {
			tc["type"] = "function"
		}
	}
	return toolCalls
}

// confirmAndExecute 执行本轮工具调用并把结果回填到会话：
// 写类动作已在 confirmActionPlan 中统一确认，未获批的只回填拒绝说明；
// 返回更新后的会话、提前终止回答（done=true 表示 ask_user 请求用户补充信息）
// 与工具执行累计耗时（供逐轮埋点归因）。
func (s *AIService) confirmAndExecute(
	ctx context.Context,
	toolCalls []map[string]interface{},
	confirm actionConfirmation,
	round int,
	startTime time.Time,
	onStatus func(string),
	onFCStatus func(model.FCStatusEvent),
	conversation []llmMsg,
) ([]llmMsg, string, time.Duration, bool) {
	var toolDur time.Duration
	// 执行每个工具并追加 tool 结果消息
	for _, tc := range toolCalls {
		id, _ := tc["id"].(string)
		fn, _ := tc["function"].(map[string]interface{})
		name, _ := fn["name"].(string)
		args, _ := fn["arguments"].(string)

		// 测试版诊断：记录工具名+参数；正式版 InfoLevel 自动丢弃，用户查询词不落盘
		s.logD(ctx, "执行工具：%s(%s)", name, args)

		// 阶段三阶梯三：未经用户确认的写类动作一律不执行（红线）。
		// 不推送「正在执行」状态、不做任何落盘，只把拒绝事实回传 LLM。
		if confirm.enabled && isConfirmRequiredTool(name) && !confirm.approved[id] {
			s.logW(ctx, "工具「%s」未获用户确认，已跳过执行", name)
			conversation = append(conversation, llmMsg{
				Role:       "tool",
				ToolCallID: id,
				Content:    "用户已拒绝执行该操作（未经确认），本次未做任何改动，请勿重试。请向用户说明您原本打算做什么，并征求明确指示后再继续。",
			})
			continue
		}

		// 状态更新：告知前端当前在执行哪个工具
		if onStatus != nil {
			onStatus(fmt.Sprintf("🔧 正在执行：%s", name))
		}
		if onFCStatus != nil {
			ev := statusEvent("searching", fmt.Sprintf("🔧 正在执行：%s", name), round, startTime)
			ev.ToolName = name
			onFCStatus(ev)
		}

		// 技能调用可见：检索链路只有字符串 onStatus，这里用 context 注入回调，
		// 让本地读取技能执行时以 ai-stream-status-v2（Step=skill）实时回传前端，
		// 用户能看到「调用了哪个技能、正在做什么」。
		toolCtx := ctx
		if onFCStatus != nil {
			toolCtx = withSkillStatusHandler(ctx, func(skill, detail string) {
				ev := statusEvent("skill", fmt.Sprintf("🛠 技能 %s：%s", skill, detail), round, startTime)
				ev.ToolName = skill
				onFCStatus(ev)
			})
		}

		toolStart := time.Now()
		toolResult := s.dispatchTool(toolCtx, name, args, onStatus)
		toolDur += time.Since(toolStart)

		// G2: 检测 ask_user 返回的特殊标记，提前终止循环并返回提问给用户
		if strings.HasPrefix(toolResult, "ASK_USER:") {
			question := strings.TrimPrefix(toolResult, "ASK_USER:")
			finalReply := fmt.Sprintf("❓ %s\n\n（请回复以继续，我将基于您的回答完成任务。）", question)
			s.logD(ctx, "工具调用暂停：模型请求用户补充信息")
			return conversation, finalReply, toolDur, true
		}

		// 2-13：工具执行失败时推送状态事件，前端展示 Toast/状态提示而非静默
		if isToolFailureResult(toolResult) {
			s.logW(ctx, "工具「%s」执行失败：%s", name, toolResult)
			if onStatus != nil {
				onStatus(fmt.Sprintf("⚠️ 工具「%s」执行失败，正在请求模型重新处理...", name))
			}
			if onFCStatus != nil {
				ev := statusEvent("tool_error", fmt.Sprintf("⚠️ 工具「%s」执行失败", name), round, startTime)
				ev.ToolName = name
				onFCStatus(ev)
			}
		}

		conversation = append(conversation, llmMsg{
			Role:       "tool",
			ToolCallID: id,
			Content:    toolResult,
		})
	}
	return conversation, "", toolDur, false
}

// actionConfirmation 本轮动作确认结果
type actionConfirmation struct {
	enabled  bool            // 闸门是否启用；false = 跳过确认（内部构造路径，保持既有行为）
	approved map[string]bool // toolCallID → 是否已获用户批准
}

// confirmActionPlan 阶段三阶梯三：把一轮内的所有写类动作合并为一个计划，交给用户
// 整体预览并二次确认（红线要求）。任一环节不通过（未注入通道/用户拒绝/超时）都按
// 「未获批」处理——未获批的动作不执行，仅回传拒绝说明让 LLM 调整策略。
func (s *AIService) confirmActionPlan(ctx context.Context, query string, toolCalls []map[string]interface{}, onFCStatus func(model.FCStatusEvent), round int, startTime time.Time) actionConfirmation {
	res := actionConfirmation{}
	if s.actionGate == nil {
		return res // 未经标准构造（测试/内部路径）→ 跳过确认
	}
	res.enabled = true
	res.approved = make(map[string]bool)

	var actions []PlannedAction
	for _, tc := range toolCalls {
		id, _ := tc["id"].(string)
		fn, _ := tc["function"].(map[string]interface{})
		name, _ := fn["name"].(string)
		args, _ := fn["arguments"].(string)
		if action, need := describePlannedAction(id, name, args); need {
			actions = append(actions, action)
		}
	}
	if len(actions) == 0 {
		return res
	}

	if onFCStatus != nil {
		onFCStatus(statusEvent("awaiting_confirm", fmt.Sprintf("🔐 需要您确认 %d 项操作后才会执行", len(actions)), round, startTime))
	}

	// 用户决策时长不受单次 LLM 调用超时约束（保留 trace 值，去掉取消/超时）
	planCtx := context.WithoutCancel(ctx)
	ok, err := s.actionGate.Request(planCtx, ActionPlan{Query: query, Actions: actions})
	if err != nil {
		s.logW(ctx, "动作确认未完成（%d 项操作未执行）：%v", len(actions), err)
		return res
	}
	if !ok {
		s.logI(ctx, "用户拒绝了 %d 项写操作，已跳过执行", len(actions))
		return res
	}
	for _, a := range actions {
		res.approved[a.ToolCallID] = true
	}
	return res
}

func (s *AIService) chatViaPluginHTTP(ctx context.Context, messages []model.ChatMessage, onStatus func(string), onFCStatus func(model.FCStatusEvent)) (string, error) {
	userMsg := messages[len(messages)-1].Content
	startTime := time.Now()
	// 逐轮耗时埋点（P1）：此前只有一条总耗时（实测 35.6s），无法归因模型还是工具。
	// 输出一行即可判断 llm / tool 各占多少，指导下一轮优化对象。
	var (
		llmTotal  time.Duration
		toolTotal time.Duration
		turns     int
	)
	defer func() {
		if turns > 0 {
			s.logI(ctx, "[AI] turn stats: turns=%d llm=%dms tool=%dms total=%dms",
				turns, llmTotal.Milliseconds(), toolTotal.Milliseconds(), time.Since(startTime).Milliseconds())
		}
	}()

	// 构建基础 system prompt（不预加载 RAG，让 LLM 自主决定是否需要搜索）
	basePrompt := s.buildBaseSystemPrompt(userMsg)
	// 架构辅助模式（方案 §5.3）：追加 arch 提示词 + 编号资料段（s.lastArch 由 ChatStream 入口构建）
	if s.lastArch != nil {
		basePrompt += s.buildArchAssistPrompt(archassist.FormatExcerptSection(s.lastArch.Excerpts))
	}

	// 只传递当前用户消息，让 LLM 自主决策
	conversation := []llmMsg{
		{Role: "user", Content: userMsg},
	}

	tools := s.getToolDefs()

	s.logD(ctx, "工具定义已加载：%d 个", len(tools))

	// 🔄 工具调用循环（轮次上限从配置读取，默认 8）
	maxRounds := s.getMaxToolRounds()
	// 模型把工具调用写成正文 JSON 时，只纠正一次，避免反复空转
	leakNudged := false
	for round := 0; round < maxRounds; round++ {
		// 用户已切换查询（前端取消）→ 立即终止旧回答，不再发起新的 LLM 请求
		if err := ctx.Err(); err != nil {
			s.logD(ctx, "工具调用循环已取消：%v", err)
			return "", err
		}
		s.logD(ctx, "工具调用第 %d/%d 轮（历史消息 %d 条）", round+1, maxRounds, len(conversation))

		// 状态更新：告知前端当前在等待 LLM 思考
		if onStatus != nil {
			if round == 0 {
				onStatus("🤔 正在分析问题，决定下一步操作...")
			} else {
				onStatus(fmt.Sprintf("🤔 正在思考第 %d 轮...", round+1))
			}
		}
		if onFCStatus != nil {
			onFCStatus(statusEvent("thinking", fmt.Sprintf("🤔 正在分析问题（第 %d/%d 轮）", round+1, maxRounds), round, startTime))
		}

		params, _ := json.Marshal(map[string]interface{}{
			"messages": conversation,
			"tools":    tools,
			"system":   basePrompt,
		})

		s.logD(ctx, "发送参数到插件：%d 字符", len(params))

		llmStart := time.Now()
		result, err := s.chatTransport().chatTools(ctx, params)
		llmTotal += time.Since(llmStart)
		turns++
		if err != nil {
			// 检测模型不支持 Function Calling 的情况，放弃兜底，直接返回友好提示
			if strings.Contains(err.Error(), "Function call is not supported") || strings.Contains(err.Error(), "20037") {
				if s.logger != nil {
					s.logger.Errorf("[AI] Model does not support Function Calling, aborting (no fallback): %v", err)
				}
				return "", &FCUnsupportedError{innerErr: err}
			}
			return "", fmt.Errorf("HTTP chat/tools call failed: %w", err)
		}

		// 解析响应
		var resp struct {
			Code             int                      `json:"code"`
			Reply            string                   `json:"reply"`
			Error            string                   `json:"error"`
			Status           string                   `json:"status"`
			FinishReason     string                   `json:"finish_reason"`
			ToolCalls        []map[string]interface{} `json:"tool_calls"`
			ReasoningContent string                   `json:"reasoning_content"`
		}
		if err := json.Unmarshal(result, &resp); err != nil {
			return "", fmt.Errorf("parse chat/tools response: %w", err)
		}
		if resp.Error != "" {
			return "", fmt.Errorf("chat/tools error: %s", resp.Error)
		}

		// ✅ LLM 返回了最终答案（纯 FC 模式，不再检查旧格式 JSON）
		if resp.FinishReason == "stop" && resp.Reply != "" {
			// 正文里混入工具调用 JSON：拦截后按情况处理（不下发前端、不执行）
			cleanReply, leaked := stripLeakedToolCalls(resp.Reply)
			if leaked {
				s.logW(ctx, "模型把工具调用写成了正文 JSON，已拦截（不执行、不下发前端）")
				if strings.TrimSpace(cleanReply) != "" {
					return cleanReply, nil
				}
				// 只纠正一次，避免反复空转
				if leakNudged {
					return blockedToolCallNotice, nil
				}
				leakNudged = true
				if onStatus != nil {
					onStatus("🔍 正在检索本地索引...")
				}
				if onFCStatus != nil {
					ev := statusEvent("searching", "🔍 正在检索本地索引...", round, time.Now())
					ev.ToolName = "search_files"
					onFCStatus(ev)
				}
				conversation = append(conversation,
					llmMsg{Role: "assistant", Content: resp.Reply},
					llmMsg{Role: "user", Content: toolCallProtocolNudge},
				)
				continue
			}

			s.logD(ctx, "工具调用完成，共 %d 轮", round+1)
			// 状态更新：开始生成回答
			if onStatus != nil {
				onStatus("📝 正在生成回答...")
			}
			if onFCStatus != nil {
				onFCStatus(statusEvent("generating", "📝 正在生成回答...", round, startTime))
			}
			return resp.Reply, nil
		}

		// 🔧 LLM 决定调用工具
		if resp.FinishReason == "tool_calls" && len(resp.ToolCalls) > 0 {
			resp.ToolCalls = normalizeToolCalls(resp.ToolCalls)

			// 追加 assistant 消息（含 tool_calls 和 reasoning_content）
			// thinking 模型（如 Kimi-K2.6）要求多轮对话中 assistant 消息必须携带 reasoning_content
			conversation = append(conversation, llmMsg{
				Role:             "assistant",
				ToolCalls:        resp.ToolCalls,
				ReasoningContent: resp.ReasoningContent,
			})

			// 阶段三阶梯三：写类动作批量预览 + 用户二次确认（红线）。
			// 一轮内的全部写类动作合并为一个计划一次性预览，用户一次决策覆盖整批；
			// 读类工具不进入确认流程，行为与既有一致。
			confirmStart := time.Now()
			confirm := s.confirmActionPlan(ctx, userMsg, resp.ToolCalls, onFCStatus, round, startTime)
			toolTotal += time.Since(confirmStart)

			var (
				earlyReply string
				toolDur    time.Duration
				done       bool
			)
			conversation, earlyReply, toolDur, done = s.confirmAndExecute(ctx, resp.ToolCalls, confirm, round, startTime, onStatus, onFCStatus, conversation)
			toolTotal += toolDur
			if done {
				return earlyReply, nil
			}
			continue
		}

		// ⚠️ 意外情况：LLM 既没有返回最终答案也没有 tool_calls
		if resp.Reply != "" {
			if clean, _ := stripLeakedToolCalls(resp.Reply); strings.TrimSpace(clean) != "" {
				return clean, nil
			}
		}
		return "", fmt.Errorf("chat/tools returned unexpected finish_reason: %s", resp.FinishReason)
	}

	// 🛬 软着陆：轮数耗尽时不直接报错，追加收口指令并以空工具集再调一次，
	// 强制 LLM 基于已收集的信息生成最终回答（语义搜索单次可达 12-16s，低轮数下多轮检索常撞上限）
	if err := ctx.Err(); err != nil {
		return "", err
	}
	s.logW(ctx, "工具调用轮数已达上限（%d），正在基于已收集信息生成最终回答", maxRounds)
	if onStatus != nil {
		onStatus("📝 正在基于已收集的信息生成回答...")
	}
	conversation = append(conversation, llmMsg{
		Role:    "user",
		Content: "工具调用轮数已达上限，请不要再调用任何工具。请直接基于以上已收集到的信息给出最终回答；若信息不足以完整回答，请说明当前结论并指出还缺少哪些信息。",
	})
	params, _ := json.Marshal(map[string]interface{}{
		"messages": conversation,
		"tools":    []interface{}{},
		"system":   basePrompt,
	})
	result, err := s.chatTransport().chatTools(ctx, params)
	if err == nil {
		var finalResp struct {
			Reply string `json:"reply"`
			Error string `json:"error"`
		}
		if json.Unmarshal(result, &finalResp) == nil && finalResp.Error == "" && finalResp.Reply != "" {
			clean, _ := stripLeakedToolCalls(finalResp.Reply)
			if strings.TrimSpace(clean) == "" {
				clean = blockedToolCallNotice
			}
			s.logD(ctx, "已基于收集信息生成最终回答")
			return clean, nil
		}
	}
	return "", fmt.Errorf("AI 处理轮数已达上限（%d 轮）且未能生成总结回答，请重试或简化问题", maxRounds)
}

func readFileContent(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("无法访问文件: %w", err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("是目录")
	}
	if info.Size() > maxFileReadSize {
		return "", fmt.Errorf("文件过大 (%d bytes)", info.Size())
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("读取失败: %w", err)
	}

	if !utf8.Valid(data) {
		return "[二进制文件，无法读取文本内容]", nil
	}

	content := string(data)
	if len(content) > 3000 {
		content = content[:3000] + "\n...(内容已截断)"
	}
	return content, nil
}

func joinFileContents(contents []string) string {
	result := ""
	for i, c := range contents {
		if i > 0 {
			result += "\n"
		}
		result += c
	}
	return result
}

// trimContextWindow 上下文滑动窗口：保留最近 N 轮完整消息，避免旧对话无限膨胀
// 每一轮 = 一条 user 消息 + 对应的 assistant 回复
// 保留 system 消息（如有），截断超出窗口的旧轮次
func (s *AIService) trimContextWindow(messages []model.ChatMessage) []model.ChatMessage {
	maxRounds := s.getContextWindowRounds()
	if len(messages) <= maxRounds*2+1 {
		return messages
	}

	// 找到第一条 user 消息的位置（跳过 system）
	firstUserIdx := 0
	for i, msg := range messages {
		if msg.Role == "user" {
			firstUserIdx = i
			break
		}
	}

	// 保留 system 消息 + 最后 maxRounds 轮
	keepFrom := len(messages) - maxRounds*2
	if keepFrom < firstUserIdx {
		keepFrom = firstUserIdx
	}

	result := make([]model.ChatMessage, 0, firstUserIdx+maxRounds*2)
	// 保留 system 消息
	result = append(result, messages[:firstUserIdx]...)
	// 保留最后 maxRounds 轮
	result = append(result, messages[keepFrom:]...)

	if s.logger != nil && len(messages) != len(result) {
		s.logger.Infof("[AI] Context window trimmed: %d -> %d messages (%d rounds)", len(messages), len(result), maxRounds)
	}
	return result
}
