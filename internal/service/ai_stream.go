package service

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/a508729728-maker/trace-local-ai/internal/audit"
	"github.com/a508729728-maker/trace-local-ai/internal/model"
	"github.com/a508729728-maker/trace-local-ai/internal/service/archassist"
	"github.com/a508729728-maker/trace-local-ai/internal/utils"
)

// 正文来源标注：[来源N]（工具检索输出标记）与 [N]（架构辅助资料编号）。
var (
	sourceTagPattern = regexp.MustCompile(`\[来源\s*(\d+)\]`)
	bareRefPattern   = regexp.MustCompile(`\[(\d{1,2})\]`)
)

// filterCitedReferences 仅保留正文中真正被引用的来源。
// 编号约定：[来源N] / [N] 对应 references[N-1]（与 addSourceLabels 一致）。
// 正文完全没有来源标注时返回 nil —— 模型既已判定本地无相关资料，
// 就不能再向前端下发「来源文件」，否则回答与来源自相矛盾。
func filterCitedReferences(answer string, refs []model.Reference) []model.Reference {
	if len(refs) == 0 {
		return nil
	}
	cited := make(map[int]bool)
	for _, m := range sourceTagPattern.FindAllStringSubmatch(answer, -1) {
		if n, convErr := strconv.Atoi(m[1]); convErr == nil {
			cited[n] = true
		}
	}
	if len(cited) == 0 {
		for _, m := range bareRefPattern.FindAllStringSubmatch(answer, -1) {
			if n, convErr := strconv.Atoi(m[1]); convErr == nil {
				cited[n] = true
			}
		}
	}
	if len(cited) == 0 {
		return nil
	}
	kept := make([]model.Reference, 0, len(refs))
	for _, r := range refs {
		if cited[r.Index+1] {
			kept = append(kept, r)
		}
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}

// selectReferences 决定下发给前端的引用来源：
//   - 正文带 [来源N] / [N] 标注时，只保留真正被引用的条目；
//   - 正文完全没有标注时，保留本轮检索命中的素材清单，让用户仍能看到「参考了哪些文件」。
//
// 检索本身无命中时 refs 为空，因此不会出现「本地无资料却挂着来源」的情况。
func selectReferences(answer string, refs []model.Reference) []model.Reference {
	if len(refs) == 0 {
		return nil
	}
	if cited := filterCitedReferences(answer, refs); len(cited) > 0 {
		return cited
	}
	return refs
}

// RenumberCitedReferences 把引用编号压缩为连续编号，并返回旧→新下标映射。
// 输入 refs 已经过引用过滤（selectReferences/filterCitedReferences），条数变少但
// Index 仍保留原编号（出现空洞）。remap 必须按「最大 Index+1」开辟而非按条数——
// 否则被正文引用的大编号（如 [来源4]）会因越界被丢弃，正文标注罩不到，
// 复发「正文引 [来源4]、卡片只有 1 个」的悬空引用。
// 输出 refs 的 Index 重排为 0..n-1 连续，前端来源卡 1-based 显示编号即 1..n。
// remap[oldIndex] = newIndex（0-based；-1 表示该条未被正文引用、未保留）。
// 正文没有来源标注时编号不变，remap 返回 nil（前端无需替换正文标注）。
func RenumberCitedReferences(answer string, refs []model.Reference) ([]model.Reference, []int) {
	if len(refs) == 0 {
		return refs, nil
	}
	cited := make(map[int]bool)
	for _, m := range sourceTagPattern.FindAllStringSubmatch(answer, -1) {
		if n, convErr := strconv.Atoi(m[1]); convErr == nil {
			cited[n] = true
		}
	}
	if len(cited) == 0 {
		for _, m := range bareRefPattern.FindAllStringSubmatch(answer, -1) {
			if n, convErr := strconv.Atoi(m[1]); convErr == nil {
				cited[n] = true
			}
		}
	}
	if len(cited) == 0 {
		return refs, nil
	}
	maxIdx := 0
	for _, r := range refs {
		if r.Index > maxIdx {
			maxIdx = r.Index
		}
	}
	remap := make([]int, maxIdx+1)
	for i := range remap {
		remap[i] = -1
	}
	kept := make([]model.Reference, 0, len(refs))
	for _, r := range refs {
		old := r.Index
		if old < 0 || old >= len(remap) || !cited[old+1] {
			continue
		}
		r.Index = len(kept)
		remap[old] = len(kept)
		kept = append(kept, r)
	}
	return kept, remap
}

// remapAnswerSourceLabels 按重排映射替换正文 [来源N] 标注（非流式链路后端直接替换正文）。
// 流式正文已实时发出、后端无法替换，由前端按 ai-stream-done 下发的 referenceRemap 做同一替换。
// remap[i] 为旧编号 i+1 对应的新编号（0-based Index；-1 表示未保留，对应标注已由 sanitize 删除）。
func remapAnswerSourceLabels(answer string, remap []int) string {
	if len(remap) == 0 || answer == "" {
		return answer
	}
	return sourceTagPattern.ReplaceAllStringFunc(answer, func(m string) string {
		sub := sourceTagPattern.FindStringSubmatch(m)
		n, convErr := strconv.Atoi(sub[1])
		if convErr != nil || n < 1 || n > len(remap) || remap[n-1] < 0 {
			return m
		}
		return "[来源" + strconv.Itoa(remap[n-1]+1) + "]"
	})
}

// declinesLocalRefs 回答明确声明本地未找到/未使用本地资料时返回 true。
// 检索素材没被采纳，来源列表继续展示只会造成"AI 说没有、下面列一堆文件"的割裂。
func declinesLocalRefs(answer string) bool {
	if strings.TrimSpace(answer) == "" {
		return false
	}
	for _, marker := range []string{
		"未找到本地", "没有找到本地", "本地未找到", "本地资料中未", "资料中未提及",
		"未在本地", "未使用本地", "本地知识库中未", "没有相关的本地", "本地没有找到",
	} {
		if strings.Contains(answer, marker) {
			return true
		}
	}
	return false
}

// sanitizeAnswerCitations 剥离正文中指向 refs 之外的引用编号。
// 编号约定：[来源N] / [N] 对应 refs 中 Index == N-1（Index 为后端分配的 0-based 序号）。
// 用途：多轮检索共享实例字段被覆盖时，正文可能残留上一轮分配的 [来源7]，
// 而 refs 只剩最后 2 条——这里把无对应来源的标注直接删掉，避免正文与底部来源对不上。
func sanitizeAnswerCitations(answer string, refs []model.Reference) string {
	if answer == "" {
		return answer
	}
	valid := make(map[int]struct{}, len(refs))
	for _, r := range refs {
		valid[r.Index+1] = struct{}{}
	}
	hasSourceTag := sourceTagPattern.MatchString(answer)

	answer = sourceTagPattern.ReplaceAllStringFunc(answer, func(m string) string {
		n, convErr := strconv.Atoi(sourceTagPattern.FindStringSubmatch(m)[1])
		if convErr != nil {
			return ""
		}
		if _, ok := valid[n]; !ok {
			return ""
		}
		return "[来源" + strconv.Itoa(n) + "]"
	})

	// 裸 [N] 仅在全文没有 [来源N] 体系时处理，避免误删代码片段/脚注。
	if !hasSourceTag {
		answer = bareRefPattern.ReplaceAllStringFunc(answer, func(m string) string {
			n, convErr := strconv.Atoi(bareRefPattern.FindStringSubmatch(m)[1])
			if convErr != nil {
				return ""
			}
			if _, ok := valid[n]; !ok {
				return ""
			}
			return m
		})
	}
	return answer
}

// ==================== 流式响应 ====================

// streamBuffer 流式文本缓冲器，负责语义分片
// 首帧快速输出开篇内容，后续按句末标点或换行自然断句，超长文本兜底截断
// delay 控制分片间的最小间隔，确保前端 JS 事件循环能够逐个处理并渲染，避免批量合并
type streamBuffer struct {
	buf     strings.Builder
	onChunk func(string)
	flushed bool
	delay   time.Duration
	ctx     context.Context // 非 nil 时：取消后立即停止分片与延迟，避免继续向前端吐字
}

// newStreamBuffer 创建流式缓冲器
// delay 为分片间最小间隔，0 表示无延迟（适用于 SSE 等天然流式场景）
func newStreamBuffer(onChunk func(string), delay time.Duration) *streamBuffer {
	return &streamBuffer{onChunk: onChunk, delay: delay}
}

// newStreamBufferContext 创建可取消的流式缓冲器：ctx 取消后停止一切分片输出
func newStreamBufferContext(ctx context.Context, onChunk func(string), delay time.Duration) *streamBuffer {
	return &streamBuffer{onChunk: onChunk, delay: delay, ctx: ctx}
}

// canceled 判断调用方是否已取消（用户切换了新的搜索词）
func (sb *streamBuffer) canceled() bool {
	return sb.ctx != nil && sb.ctx.Err() != nil
}

// Write 写入字符，自动按语义分片触发 onChunk
func (sb *streamBuffer) Write(s string) {
	for _, r := range s {
		if sb.canceled() {
			return
		}
		sb.buf.WriteRune(r)
		// 首帧快速输出：累积到 50 字符时立即推送
		if !sb.flushed && sb.buf.Len() >= 50 {
			sb.doFlush()
			sb.flushed = true
			continue
		}
		// 语义断句：遇到句末标点或换行时推送一个完整语义块
		if sb.flushed && (r == '。' || r == '！' || r == '？' || r == '\n' || r == '.' || r == '!') {
			sb.doFlush()
			continue
		}
		// 兜底截断：超过 120 字符无断点时强制推送
		if sb.flushed && sb.buf.Len() >= 120 {
			sb.doFlush()
		}
	}
}

// Flush 推送缓冲区剩余内容
func (sb *streamBuffer) Flush() {
	if sb.canceled() {
		return
	}
	if sb.buf.Len() > 0 {
		sb.doFlush()
	}
}

func (sb *streamBuffer) doFlush() {
	if sb.canceled() {
		return
	}
	if sb.buf.Len() > 0 {
		sb.onChunk(sb.buf.String())
		sb.buf.Reset()
		// 分片间延迟：确保前端 JS 事件循环能逐个处理分片，触发 Vue 响应式渲染
		// 避免多个分片在同一 JS tick 内被 Vue 批量合并为单次 DOM 更新
		if sb.delay > 0 {
			if sb.ctx == nil {
				time.Sleep(sb.delay)
				return
			}
			// 可取消的延迟：用户切换查询时立刻返回，不再等待
			timer := time.NewTimer(sb.delay)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-sb.ctx.Done():
			}
		}
	}
}

// ChatStream 流式对话，通过 onChunk 回调实时推送语义分片后的文本块
// onReasoning 回调单独推送模型的思考过程（reasoning_content），与正文分通道，避免混入回复内容
// 返回值: references（引用来源列表，编号已压缩为连续）、refRemap（旧→新编号映射，供前端替换正文标注）、
// confidence（置信度）、error
// ctx 由调用方持有取消权：用户切换新的搜索词时取消旧流，整条链路（LLM 请求 / 分片输出）立即停止。
func (s *AIService) ChatStream(ctx context.Context, messages []model.ChatMessage, onChunk func(chunk string), onStatus func(status string), onFCStatus func(event model.FCStatusEvent), onReasoning func(reasoning string)) (refs []model.Reference, refRemap []int, conf float64, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// 入口生成 trace_id，随 context 贯穿 工具调用→搜索→插件执行 全链路
	ctx = utils.ContextWithTraceID(ctx, utils.GenerateTraceID())
	// 引用收集器随 ctx 传递：FC 多轮检索只增不覆盖，并发会话互不污染
	ctx = withTurnCitations(ctx)

	start := time.Now()
	defer func() {
		if err != nil {
			s.logE(ctx, "回答生成失败：%v（耗时 %dms）", err, time.Since(start).Milliseconds())
		} else {
			s.logI(ctx, "回答生成完成（耗时 %dms）", time.Since(start).Milliseconds())
		}
	}()

	s.lastKbReferences = nil
	s.lastKbConfidence = 0
	s.lastArch = nil // 架构辅助富集每轮重建（方案 v1.1）

	// 引用后置校验：优先只保留正文 [来源N] 标注到的条目；模型未标注时保留本轮
	// 检索命中的素材清单（用户需要看到参考了哪些文件），检索无命中则 refs 本就为空。
	var answerBuf strings.Builder
	if onChunk != nil {
		innerOnChunk := onChunk
		onChunk = func(chunk string) {
			answerBuf.WriteString(chunk)
			innerOnChunk(chunk)
		}
	}
	defer func() {
		if err == nil && s.lastArch == nil {
			refs = selectReferences(answerBuf.String(), refs)
			// AI 明确声明本地没有/未使用本地资料：不再下发来源，
			// 避免"正文说本地未找到、底部却列了 5 个代码文档"。
			if declinesLocalRefs(answerBuf.String()) {
				refs = nil
			}
			// 编号重排：正文只引了部分来源时 refs 编号有空洞，下发前压缩为连续编号；
			// refRemap 随 ai-stream-done 下发，前端用它把正文旧标注 [来源N] 同步替换为新编号。
			refs, refRemap = RenumberCitedReferences(answerBuf.String(), refs)
		}
	}()

	// 2-13：空指令校验——空消息直接报错，避免静默成功或无效请求
	if err := validateChatMessages(messages); err != nil {
		return nil, nil, 0, err
	}

	// 用户已取消（例如又敲了新的搜索词）→ 不再启动任何后续链路
	if err := ctx.Err(); err != nil {
		s.logD(ctx, "流式对话在开始前被取消：%v", err)
		return nil, nil, 0, err
	}

	s.logI(ctx, "收到提问，开始处理")

	// 上下文滑动窗口：避免旧对话无限膨胀
	messages = s.trimContextWindow(messages)

	// 架构辅助模式（方案 §7/§9.1 P0）：命中 arch 查询时构建白名单富集。
	// s.lastArch 由 chatViaPluginHTTP 注入提示词、由 postProcessArchReply 消费。
	archUserMsg := messages[len(messages)-1].Content
	s.logD(ctx, "查询意图判定：%s", classifyQueryIntent(archUserMsg).Kind)
	if archassist.IsArchQuery(archUserMsg) {
		s.lastArch = archassist.BuildEnrichment(archUserMsg)
		s.logD(ctx, "架构辅助模式命中，资料段 %d 条", len(s.lastArch.Excerpts))
	}

	var pluginFailReason string

	if onStatus != nil {
		onStatus("🧠 正在理解你的问题...")
	}

	if s.pluginManager != nil {
		// 工具定位约束：无工具的真流式通道无法保证「回答依据来自本地检索」，
		// 且会绕过相关性熔断与非文本过滤，故不再作为问答入口（仅保留实现供后续带检索的流式复用）。
		// 所有回答统一走 FC 工具链，由模型决定是否检索、检索结果经 searchForTool 过滤后进入上下文。

		// 优先使用 HTTP 直连通道（HTTP 有 120s 超时，避免 RPC 30s 超时）
		refs, conf, err := s.chatStreamViaPluginHTTP(ctx, messages, onChunk, onStatus, onFCStatus)
		if err == nil {
			return refs, nil, conf, nil
		}
		// 模型不支持 FC 时，放弃所有降级路径，直接返回友好提示
		if IsFCUnsupportedError(err) {
			s.logE(ctx, "当前模型不支持 Function Calling，放弃所有降级路径")
			return nil, nil, 0, fmt.Errorf("当前模型不支持 Function Calling（工具调用）功能。\n\n请切换到支持工具调用的模型，例如：\n• Kimi-K2.6\n• GLM-5.1\n• DeepSeek-V4-Flash\n\n在「设置 → AI 模型」中切换后即可正常使用智能工坊的全部功能。")
		}
		pluginFailReason = fmt.Sprintf("HTTP 直连流式失败: %v", err)
		s.logW(ctx, "HTTP 直连流式失败，切换备用通道：%v", err)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, nil, 0, ctxErr
		}

		// HTTP 失败，尝试 RPC 兜底
		refs, conf, err = s.chatStreamViaPluginWithTimeout(ctx, messages, onChunk, onStatus, onFCStatus, pluginChatTimeout)
		if err == nil {
			return refs, nil, conf, nil
		}
		if model.IsPermanentError(err) {
			s.logE(ctx, "AI 流式对话出现不可恢复错误，跳过降级：%v", err)
			return nil, nil, 0, err
		}
		pluginFailReason = err.Error()
		s.logW(ctx, "AI 流式对话失败：%v", err)
	}

	// 插件全部通道失败：直接返回插件失败原因。
	if pluginFailReason != "" {
		return nil, nil, 0, fmt.Errorf("AI 助手暂不可用：%s。（搜索功能不受影响）", pluginFailReason)
	}
	return nil, nil, 0, fmt.Errorf("AI 助手暂不可用：智能工坊插件未响应。（搜索功能不受影响）")
}

// postProcessArchReply 架构辅助后处理流水线（方案 §3.4/§3.6/§5.2，P0）：
// ParseArchContextJSON → ValidateFields（置信度归一）→ RenderContextMarkdown → RefCheck。
// 仅在 arch 模式（s.lastArch != nil）生效，其余回复原样返回。
// JSON 解析失败按 §3.6 携带错误重试 1 次，仍失败则 DegradeReply 降级。
func (s *AIService) postProcessArchReply(ctx context.Context, reply string, messages []model.ChatMessage) string {
	if s.lastArch == nil {
		return reply
	}

	fields, prose, err := archassist.ParseArchContextJSON(reply)
	if err != nil {
		// §3.6：JSON 不合法 → 携带具体解析错误重试 1 次
		if retried, rerr := s.retryArchReply(ctx, messages, err); rerr == nil {
			if f2, p2, e2 := archassist.ParseArchContextJSON(retried); e2 == nil {
				fields, prose, err = f2, p2, nil
				reply = retried
			} else {
				s.logW(ctx, "架构辅助：重试后 arch_context JSON 仍不合法：%v", e2)
			}
		}
	}
	if err != nil {
		s.logW(ctx, "架构辅助：arch_context JSON 不合法，降级为纯文本回答：%v", err)
		return archassist.DegradeReply(reply)
	}

	// 置信度归一（不做来源白名单/引文逐字校验，避免误伤跨项目引用与改写）
	validated := archassist.ValidateFields(fields)
	prose = archassist.ApplyRendered(prose, archassist.RenderContextMarkdown(validated))

	// §5.2 引用四步流水线：摘除保护→解析→重排→再渲染
	rc := archassist.RefCheck(prose, s.lastArch.SourceIDs())
	s.recordRefFixAudit(rc.Changes)
	// 重排后的来源列表随 references 下发（下标 i 对应正文 [i+1]），
	// 复用前端现有引用卡片渲染，协议零改动。
	// arch 引用是独立编号体系，用覆盖语义写入本次请求的收集器。
	s.replaceTurnRefs(ctx, archassist.BuildArchReferences(s.lastArch.Excerpts, rc.CitedIDs))
	return rc.Text
}

// retryArchReply §3.6 JSON 解析失败重试：原始问题 + 解析错误合并为单条用户消息重发
func (s *AIService) retryArchReply(ctx context.Context, messages []model.ChatMessage, parseErr error) (string, error) {
	if s.pluginManager == nil || len(messages) == 0 {
		return "", fmt.Errorf("retry unavailable")
	}
	orig := messages[len(messages)-1].Content
	retryMsg := orig + "\n\n[系统提示] 你上一次回答中的 arch_context JSON 块不合法（" + parseErr.Error() + "）。请重新输出完整回答：正文 + 严格符合系统提示结构的 ```arch_context JSON 块。"
	return s.chatViaPluginHTTP(ctx, []model.ChatMessage{{Role: "user", Content: retryMsg}}, nil, nil)
}

// recordRefFixAudit 记录引用修正轨迹（方案 §5.2 步 4：修改轨迹写入审计）
func (s *AIService) recordRefFixAudit(changes []string) {
	if len(changes) == 0 {
		return
	}
	detail := strings.Join(changes, "; ")
	if runes := []rune(detail); len(runes) > 500 {
		detail = string(runes[:500])
	}
	audit.Append(audit.Entry{
		Category: archassist.AuditCategoryArchCtx,
		Skill:    "archassist",
		Action:   archassist.AuditActionRefFix,
		Detail:   detail,
		Result:   "ok",
	})
}

// chatStreamViaPluginWithTimeout 带超时保护的插件流式调用
// 注意：LLM 流式聊天仅需 HTTP，不依赖 ONNX，不会因向量索引阻塞
func (s *AIService) chatStreamViaPluginWithTimeout(ctx context.Context, messages []model.ChatMessage, onChunk func(chunk string), onStatus func(status string), onFCStatus func(model.FCStatusEvent), timeout time.Duration) ([]model.Reference, float64, error) {
	parent := ctx
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	type result struct {
		refs []model.Reference
		conf float64
		err  error
	}
	resultCh := make(chan result, 1)
	go func() {
		refs, conf, err := s.chatStreamViaPlugin(ctx, messages, onChunk, onStatus, onFCStatus)
		resultCh <- result{refs, conf, err}
	}()

	select {
	case r := <-resultCh:
		return r.refs, r.conf, r.err
	case <-ctx.Done():
		// 父级取消（用户切换查询）优先于本地超时，避免把取消误报成超时
		if parent.Err() != nil {
			return nil, 0, parent.Err()
		}
		s.logE(ctx, "插件流式聊天超时（%v），正在切换备用通道", timeout)
		return nil, 0, fmt.Errorf("plugin stream chat timeout after %v", timeout)
	}
}

// chatStreamViaPlugin 通过 Function Calling 流程生成回答，再用 streamBuffer 分片模拟流式
// 直接流式 SSE 与 Function Calling 不兼容（工具调用需要多轮 API 交互），
// 因此统一走 function calling 流程，拿到最终回复后再分片推流
func (s *AIService) chatStreamViaPlugin(ctx context.Context, messages []model.ChatMessage, onChunk func(chunk string), onStatus func(status string), onFCStatus func(model.FCStatusEvent)) ([]model.Reference, float64, error) {
	// 走 Function Calling 流程（非流式），拿到最终回复后分片推流
	reply, err := s.chatViaPluginHTTP(ctx, messages, onStatus, onFCStatus)
	if err != nil {
		return nil, 0, err
	}

	// 开始输出内容前，更新状态为"正在生成"
	if onStatus != nil {
		onStatus("📝 正在生成回答...")
	}
	if onFCStatus != nil {
		onFCStatus(statusEvent("generating", "📝 正在生成回答...", 0, time.Now()))
	}

	reply = s.postProcessArchReply(ctx, reply, messages)
	if s.lastArch == nil {
		// 用本次提问的累计引用（随 ctx）校验，避免并发会话共享实例字段串号
		turnRefs, _ := s.finalTurnRefs(ctx)
		reply = sanitizeAnswerCitations(reply, turnRefs)
	}
	sb := newStreamBufferContext(ctx, onChunk, 80*time.Millisecond)
	sb.Write(reply)
	sb.Flush()

	refs, conf := s.finalTurnRefs(ctx)
	return refs, conf, nil
}

// isStreamV2Enabled 检查是否启用真流式 V2
func (s *AIService) isStreamV2Enabled() bool {
	if s.configService != nil {
		return s.configService.GetStreamConfig().EnableStreamV2
	}
	return false
}

// chatStreamTrueViaPlugin 真流式对话：直接调用 LLM API 流式端点（不经过 FC 循环）
// 适用于简单问答场景，token 逐字推送到前端
// 若模型返回 tool_calls 或流式失败，则降级到 FC 路径
func (s *AIService) chatStreamTrueViaPlugin(ctx context.Context, messages []model.ChatMessage, onChunk func(chunk string), onStatus func(status string), onFCStatus func(model.FCStatusEvent), onReasoning func(reasoning string)) ([]model.Reference, float64, error) {
	if s.pluginManager == nil {
		return nil, 0, fmt.Errorf("plugin manager not available")
	}

	if onStatus != nil {
		onStatus("🔍 正在分析问题...")
	}

	// 构建请求参数（无 tools，纯文本流式）
	userMsg := messages[len(messages)-1].Content
	basePrompt := s.buildBaseSystemPrompt(userMsg)

	type streamMsg struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}

	params, _ := json.Marshal(map[string]interface{}{
		"messages": []streamMsg{{Role: "user", Content: userMsg}},
		"system":   basePrompt,
		"stream":   true,
	})

	// 尝试真流式请求
	streamStart := time.Now()
	body, err := s.chatTransport().chatStream(ctx, params)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, 0, ctxErr
		}
		s.logW(ctx, "真流式失败，切换备用通道：%v", err)
		// 降级到 FC 路径
		return s.chatStreamViaPluginHTTP(ctx, messages, onChunk, onStatus, onFCStatus)
	}
	defer body.Close()

	if onStatus != nil {
		onStatus("📝 生成回答中...")
	}

	// 逐 token 读取 SSE 事件
	sb := newStreamBufferContext(ctx, onChunk, 0) // SSE 天然流式，无需额外延迟
	// 正文过滤器：模型若把工具调用写成正文 JSON（如 {"action":"execute",...}），
	// 在此拦截，绝不作为回答文本下发前端
	filter := newToolCallFilter()
	scanner := bufio.NewScanner(body)
	hasToolCalls := false
	ttftRecorded := false // P1 监控：每个流式会话仅记录一次首 Token 时间

	for scanner.Scan() {
		// 用户切换查询 → 停止读取旧流并关闭连接（defer body.Close）
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		if data == "[DONE]" {
			break
		}

		var chunk struct {
			Choices []struct {
				Delta struct {
					Content          string            `json:"content"`
					ReasoningContent string            `json:"reasoning_content"`
					ToolCalls        []json.RawMessage `json:"tool_calls"`
				} `json:"delta"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}

		if len(chunk.Choices) > 0 {
			delta := chunk.Choices[0].Delta
			// 检测 tool_calls：流式中间出现工具调用，降级到 FC
			if len(delta.ToolCalls) > 0 {
				hasToolCalls = true
				break
			}
			if delta.Content != "" {
				if !ttftRecorded {
					ttftRecorded = true
					if s.ttftRecorder != nil {
						s.ttftRecorder(time.Since(streamStart).Milliseconds())
					}
				}
				if safe := filter.Write(delta.Content); safe != "" {
					sb.Write(safe)
				}
			}
			// 思考过程独立推送，与正文分通道（不混入回复内容）
			if delta.ReasoningContent != "" && onReasoning != nil {
				onReasoning(delta.ReasoningContent)
			}
		}
	}
	// 流结束：把过滤器中未决的尾部文本判定后放行
	if tail := filter.Flush(); tail != "" {
		sb.Write(tail)
	}
	sb.Flush()

	// 正文里出现工具调用 JSON（模型没走 function calling）→ 已拦截，改走受控 FC 通道
	if filter.Leaked() {
		hasToolCalls = true
		s.logW(ctx, "正文中出现工具调用 JSON，已拦截并切换受控执行通道")
	}

	// 如果检测到 tool_calls，降级到 FC 完整路径
	if hasToolCalls {
		s.logD(ctx, "真流式检测到工具调用，切换 FC 处理路径")
		if onStatus != nil {
			onStatus("🔍 正在检索本地索引...")
		}
		if onFCStatus != nil {
			ev := statusEvent("searching", "🔍 正在检索本地索引...", 0, time.Now())
			ev.ToolName = "search_files"
			onFCStatus(ev)
		}
		return s.chatStreamViaPluginHTTP(ctx, messages, onChunk, onStatus, onFCStatus)
	}

	s.logD(ctx, "真流式回答完成")
	refs, conf := s.finalTurnRefs(ctx)
	return refs, conf, nil
}

// chatStreamViaPluginHTTP 插件索引期间使用 HTTP /chat 端点进行流式 AI 对话（绕过 RPC 管道）
// HTTP 返回非流式 JSON，使用 streamBuffer 做语义分片模拟流式输出
func (s *AIService) chatStreamViaPluginHTTP(ctx context.Context, messages []model.ChatMessage, onChunk func(chunk string), onStatus func(status string), onFCStatus func(model.FCStatusEvent)) ([]model.Reference, float64, error) {
	// 通过 HTTP 获取同步回复（FC 循环中会通过 onStatus 回调实时更新状态）
	reply, err := s.chatViaPluginHTTP(ctx, messages, onStatus, onFCStatus)
	if err != nil {
		return nil, 0, err
	}

	// 开始输出内容前，更新状态为"正在生成"
	if onStatus != nil {
		onStatus("📝 正在生成回答...")
	}
	if onFCStatus != nil {
		onFCStatus(statusEvent("generating", "📝 正在生成回答...", 0, time.Now()))
	}

	reply = s.postProcessArchReply(ctx, reply, messages)
	if s.lastArch == nil {
		// 用本次提问的累计引用（随 ctx）校验，避免并发会话共享实例字段串号
		turnRefs, _ := s.finalTurnRefs(ctx)
		reply = sanitizeAnswerCitations(reply, turnRefs)
	}
	sb := newStreamBufferContext(ctx, onChunk, 80*time.Millisecond)
	sb.Write(reply)
	sb.Flush()

	refs, conf := s.finalTurnRefs(ctx)
	return refs, conf, nil
}
