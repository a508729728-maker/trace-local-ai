/**
 * useAIStream - AI 助手流式响应 composable
 *
 * 封装 Wails Events 事件监听，将后端推送的流式分片实时拼接到前端展示。
 * 支持：开始/分片/完成/错误四种事件，自动清理监听器。
 */

import { ref, onBeforeUnmount } from 'vue'
import { EventsOn, EventsOff } from '../../wailsjs/runtime/runtime'
import { ChatStream, CancelChatStream } from '../../wailsjs/go/app/AIService'
import { model } from '../../wailsjs/go/models'
import { handleAIError, formatErrorWithFeedback } from './useErrorHandler'
import { t } from '../i18n'

/** 流式状态 */
export interface AIStreamState {
  /** 是否正在接收流式数据 */
  streaming: ReturnType<typeof ref<boolean>>
  /** 当前累积的流式内容 */
  content: ReturnType<typeof ref<string>>
  /** 流式完成后的引用来源 */
  references: ReturnType<typeof ref<model.Reference[]>>
  /**
   * 引用编号重排映射（ai-stream-done 下发）：remap[旧Index] = 新Index（0-based；-1=未保留）。
   * 流式正文已实时发出，后端无法回改，前端在 done 时按此映射把正文旧标注 [来源N]
   * 同步替换为新编号，与压缩后的 references 编号对齐；null 表示无需替换。
   */
  referenceRemap: ReturnType<typeof ref<number[] | null>>
  /** 流式错误信息 */
  error: ReturnType<typeof ref<string>>
  /** 当前处理状态提示文字 */
  status: ReturnType<typeof ref<string>>
  /** 结构化状态（ai-stream-status-v2）：step / message / duration 等 */
  statusV2: ReturnType<typeof ref<AIStreamStatusV2 | null>>
  /** 模型思考过程累积文本（ai-stream-reasoning，独立通道） */
  reasoning: ReturnType<typeof ref<string>>
}

/** ai-stream-status-v2 结构化状态载荷 */
export interface AIStreamStatusV2 {
  step: string
  message: string
  timestamp: number
  duration: number
  round: number
  tool_name: string
}

/** AI 流事件公共载荷（与后端 ai_service.go 的 EventsEmit 结构对齐） */
interface AIStreamBase {
  streamId: string
}
/** ai-stream-status 事件载荷 */
interface AIStatusEvent extends AIStreamBase { status: string }
/** ai-stream-status-v2 事件载荷 */
interface AIStatusV2Event extends AIStreamBase, AIStreamStatusV2 {}
/** ai-stream-chunk 事件载荷 */
interface AIChunkEvent extends AIStreamBase { content: string }
/** ai-stream-reasoning 事件载荷 */
interface AIReasoningEvent extends AIStreamBase { content: string }
/** ai-stream-done 事件载荷 */
export interface AIDoneEvent extends AIStreamBase {
  references?: model.Reference[]
  /** 旧→新引用编号映射（0-based；-1=未保留），null/缺省表示无需替换 */
  referenceRemap?: number[]
}
/** ai-stream-error 事件载荷 */
interface AIErrorEvent extends AIStreamBase { error?: string }

/** useAIStream 返回值 */
export interface AIStreamReturn {
  state: AIStreamState
  /** 启动流式对话，返回 streamId */
  startStream: (messages: Array<{ role: string; content: string }>) => Promise<string | null>
  /** 取消当前流 */
  cancelStream: () => void
}

/**
 * 创建 AI 流式响应控制器
 *
 * 用法：
 * ```ts
 * const { state, startStream, cancelStream } = useAIStream()
 * state.content  // 实时累积的流式文本
 * state.streaming // 是否正在接收
 * await startStream([{ role: 'user', content: '你好' }])
 * ```
 */
export function useAIStream(): AIStreamReturn {
  const streaming = ref(false)
  const content = ref('')
  const references = ref<model.Reference[]>([])
  const referenceRemap = ref<number[] | null>(null)
  const error = ref('')
  const status = ref('')
  const statusV2 = ref<AIStreamStatusV2 | null>(null)
  const reasoning = ref('')

  let currentStreamId: string | null = null
  let unsubChunk: (() => void) | null = null
  let unsubDone: (() => void) | null = null
  let unsubError: (() => void) | null = null
  let unsubStatus: (() => void) | null = null
  let unsubStatusV2: (() => void) | null = null
  let unsubReasoning: (() => void) | null = null
  /** 会话令牌：取消/新开流都会自增，用于丢弃「取消后才返回」的迟到 streamId */
  let streamToken = 0
  /**
   * ChatStream 返回 streamId 之前的早到事件暂存。
   * 后端可能在本调用返回前就推送 chunk/done/error（同一问题命中缓存、极短回答、立即报错），
   * 若等拿到 streamId 才注册监听，这些事件会永久丢失——done 丢失会让 loading 卡死。
   * 这里先注册监听、按 streamId 暂存，拿到本流 id 后回放匹配事件，其余丢弃。
   */
  let pendingEvents: Array<{ kind: StreamEventKind; data: AIStreamBase }> = []
  const MAX_PENDING_EVENTS = 256

  /** 清理当前流的所有事件监听 */
  function cleanupListeners() {
    if (unsubChunk) { unsubChunk(); unsubChunk = null }
    if (unsubDone) { unsubDone(); unsubDone = null }
    if (unsubError) { unsubError(); unsubError = null }
    if (unsubStatus) { unsubStatus(); unsubStatus = null }
    if (unsubStatusV2) { unsubStatusV2(); unsubStatusV2 = null }
    if (unsubReasoning) { unsubReasoning(); unsubReasoning = null }
    pendingEvents = []
    EventsOff('ai-stream-chunk', 'ai-stream-done', 'ai-stream-error', 'ai-stream-status', 'ai-stream-status-v2', 'ai-stream-reasoning')
  }

  type StreamEventKind = 'status' | 'status-v2' | 'reasoning' | 'chunk' | 'done' | 'error'

  /** 各类流事件的落地逻辑（注册监听与回放早到事件共用同一份，避免两套行为漂移） */
  const handlers: Record<StreamEventKind, (data: AIStreamBase) => void> = {
    status: (data) => {
      status.value = (data as AIStatusEvent).status
    },
    'status-v2': (data) => {
      const d = data as AIStatusV2Event
      statusV2.value = {
        step: d.step,
        message: d.message,
        timestamp: d.timestamp,
        duration: d.duration,
        round: d.round,
        tool_name: d.tool_name,
      }
    },
    reasoning: (data) => {
      reasoning.value += (data as AIReasoningEvent).content
    },
    chunk: (data) => {
      content.value += (data as AIChunkEvent).content
    },
    done: (data) => {
      streaming.value = false
      references.value = (data as AIDoneEvent).references || []
      referenceRemap.value = (data as AIDoneEvent).referenceRemap || null
      status.value = ''
      cleanupListeners()
      currentStreamId = null
    },
    error: (data) => {
      streaming.value = false
      status.value = ''
      // 注意：必须传字符串本身。此前误包成 { message: ... } 对象，
      // handleAIError 内 String(对象) 会得到 "[object Object]"，真实错误类型全部丢失
      const hint = handleAIError((data as AIErrorEvent).error || t('aiStream.unknownStreamError'))
      error.value = formatErrorWithFeedback(hint)
      cleanupListeners()
      currentStreamId = null
    },
  }

  /**
   * 注册流事件监听（必须在 ChatStream 之前调用，才能接住早到事件）。
   * - 尚未拿到本流 streamId：按到达顺序暂存；
   * - 已拿到：只处理本流事件，其他流的迟到数据直接丢弃。
   */
  function listenStreamEvent(kind: StreamEventKind, event: string): () => void {
    return EventsOn(event, (data: AIStreamBase) => {
      if (!data || typeof data.streamId !== 'string') return
      if (currentStreamId === null) {
        if (pendingEvents.length >= MAX_PENDING_EVENTS) pendingEvents.shift()
        pendingEvents.push({ kind, data })
        return
      }
      if (data.streamId !== currentStreamId) return
      handlers[kind](data)
    })
  }

  /** 拿到 streamId 后回放早到事件：只回放本流，done/error 即终止回放 */
  function replayPendingEvents(streamId: string) {
    const backlog = pendingEvents
    pendingEvents = []
    for (const item of backlog) {
      if (item.data.streamId !== streamId) continue
      handlers[item.kind](item.data)
      if (item.kind === 'done' || item.kind === 'error') return
    }
  }

  /** 启动流式对话 */
  async function startStream(messages: Array<{ role: string; content: string }>): Promise<string | null> {
    // 新提问前先掐断上一个流：本地搜索很快、AI 很慢，
    // 用户可能在旧回答结束前就敲了新的搜索词，必须终止旧流避免界面串台。
    if (currentStreamId) cancelStream()
    const token = ++streamToken

    // 重置状态
    streaming.value = true
    content.value = ''
    references.value = []
    referenceRemap.value = null
    error.value = ''
    status.value = ''
    statusV2.value = null
    reasoning.value = ''

    // 清理之前的监听器与暂存事件
    cleanupListeners()
    pendingEvents = []

    // 监听必须先于 ChatStream 注册：后端可能在本调用返回前就推送 chunk/done/error，
    // 早到事件按 streamId 暂存，拿到本流 id 后回放（否则 done 丢失 → loading 永久卡住）
    unsubStatus = listenStreamEvent('status', 'ai-stream-status')
    unsubStatusV2 = listenStreamEvent('status-v2', 'ai-stream-status-v2')
    unsubReasoning = listenStreamEvent('reasoning', 'ai-stream-reasoning')
    unsubChunk = listenStreamEvent('chunk', 'ai-stream-chunk')
    unsubDone = listenStreamEvent('done', 'ai-stream-done')
    unsubError = listenStreamEvent('error', 'ai-stream-error')

    try {
      // 构建 ChatRequest
      const req = new model.ChatRequest({
        messages: messages.map(m => new model.ChatMessage({
          role: m.role,
          content: m.content
        }))
      })

      // 调用后端流式接口，获取 streamId
      const streamId = await ChatStream(req)
      // 请求返回前用户已取消/发起新请求：立即取消这个迟到的流，不接管当前界面
      if (token !== streamToken) {
        CancelChatStream(streamId).catch(() => {})
        cleanupListeners()
        return null
      }
      currentStreamId = streamId

      // 回放早到事件：命中 done/error 时 handlers 内已清理监听并置空 currentStreamId
      replayPendingEvents(streamId)

      return streamId
    } catch (err) {
      // 已被新请求取代：不覆盖新会话的状态
      if (token !== streamToken) return null
      streaming.value = false
      status.value = ''
      const hint = handleAIError(err)
      error.value = formatErrorWithFeedback(hint)
      cleanupListeners()
      currentStreamId = null
      return null
    }
  }

  /** 取消当前流：先通知后端掐断在途 LLM 请求，再解绑本地事件监听 */
  function cancelStream() {
    const streamId = currentStreamId
    streamToken++
    streaming.value = false
    currentStreamId = null
    cleanupListeners()
    if (streamId) {
      CancelChatStream(streamId).catch((err) => {
        console.warn('取消 AI 流式会话失败:', err)
      })
    }
  }

  onBeforeUnmount(() => {
    cleanupListeners()
  })

  return {
    state: { streaming, content, references, referenceRemap, error, status, statusV2, reasoning },
    startStream,
    cancelStream
  }
}