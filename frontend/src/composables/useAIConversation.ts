/**
 * useAIConversation - 统一搜索框 AI 会话控制器。
 *
 * 单一职责：持有 AI 对话状态、流式输出、知识库问答路由与合规授权。
 * 视图层（AIChatPanel / 搜索框）只负责渲染与触发，不再各自维护一套 AI 逻辑。
 */

import { computed, ref, watch } from 'vue'
import { useAIStream } from './useAIStream'
import { remapSourceLabels } from '../utils/aiMarkdown'
import { listKnowledgeBases, chatKB, type Reference } from '../services/knowledgeBaseService'
import { handleError, formatErrorWithFeedback } from './useErrorHandler'
import { t } from '../i18n'

/** 会话消息（与 AIChatPanel 的展示契约） */
export interface AIMessage {
  role: 'user' | 'assistant' | 'system'
  content: string
  references?: Reference[]
  reasoning?: string
}

/** 知识库选项（AI 面板顶部的知识库选择器） */
export interface AIKnowledgeBase {
  id: string
  name: string
}

/** 默认隐私政策地址（后端返回 policy_url 时以远端为准） */
const DEFAULT_POLICY_URL = 'https://chajian.hechugui.top/yinsi/260816.html'

export function useAIConversation(): ReturnType<typeof createConversation> {
  // 应用内只有一个 AI 会话（首页搜索框 / 搜索页搜索框共用），
  // 用模块级单例保证跨页面切换后消息与知识库选择不丢失。
  if (!sharedConversation) sharedConversation = createConversation()
  return sharedConversation
}

let sharedConversation: ReturnType<typeof createConversation> | null = null

function createConversation() {
  const messages = ref<AIMessage[]>([])
  const analyzing = ref(false)
  const knowledgeBases = ref<AIKnowledgeBase[]>([])
  const selectedKBID = ref('')
  /** AI 失败信号：每次流式错误自增，供视图层触发本地搜索兜底 */
  const errorSignal = ref(0)

  /** 流式输出（本地文件 AI 助手） */
  const { state: streamState, startStream, cancelStream } = useAIStream()

  /** 请求序号：新提问会作废上一个知识库请求的迟到结果，避免旧答案覆盖新会话 */
  let requestSeq = 0

  const statusText = computed(
    () => streamState.statusV2.value?.message || streamState.status.value || t('app.aiThinking')
  )

  /** 执行中的工具：命中该步骤时视图层渲染「正在检索/执行」加载态（错误态仍走 statusText） */
  const TOOL_STEPS = ['searching', 'skill']

  /** 工具名 → 用户可读文案（绝不把工具参数/原始 JSON 展示给用户） */
  function toolLabelOf(name: string): string {
    switch (name) {
      case 'search_files':
        return t('app.aiToolSearchLocal')
      case 'search_media':
        return t('app.aiToolSearchMedia')
      case 'read_file':
        return t('app.aiToolReadFile')
      case 'create_file':
      case 'delete_file':
        return t('app.aiToolWriteFile')
      default:
        return t('app.aiToolRunning', { tool: name })
    }
  }

  const activeTool = computed<{ name: string; label: string } | null>(() => {
    const s = streamState.statusV2.value
    if (!s || !s.tool_name || !TOOL_STEPS.includes(s.step)) return null
    // 技能步骤的 message 已包含「技能名 + 正在做什么」，直接展示，不用工具兜底文案覆盖
    const label = s.step === 'skill' && s.message ? s.message : toolLabelOf(s.tool_name)
    return { name: s.tool_name, label }
  })

  // 流式正文 → 最后一条 assistant 消息
  watch(streamState.content, (content) => {
    if (!content) return
    const last = messages.value[messages.value.length - 1]
    if (last && last.role === 'assistant') last.content = content
  })

  // 思考过程（独立通道）→ 最后一条 assistant 消息
  watch(streamState.reasoning, (reasoning) => {
    if (!reasoning) return
    const last = messages.value[messages.value.length - 1]
    if (last && last.role === 'assistant') last.reasoning = reasoning
  })

  // 引用来源 → 最后一条 assistant 消息（由流式状态统一持有，避免再挂一个独立事件监听）
  watch(streamState.references, (refs) => {
    if (!refs || refs.length === 0) return
    const last = messages.value[messages.value.length - 1]
    if (last && last.role === 'assistant') last.references = refs
  })

  // 流式加载态 + 收尾：流式正文已实时发出、后端无法回改引用编号，
  // 正常 done 时（后端编号压缩 + referenceRemap 下发）由前端按映射把正文旧标注
  // [来源N] 同步替换为新编号，与来源卡对齐；error/cancel 不携带 remap，跳过。
  watch(streamState.streaming, (streaming) => {
    analyzing.value = streaming
    if (streaming) return
    const remap = streamState.referenceRemap.value
    if (remap && remap.length > 0) {
      const last = messages.value[messages.value.length - 1]
      if (last && last.role === 'assistant' && last.content) {
        last.content = remapSourceLabels(last.content, remap)
      }
      streamState.referenceRemap.value = null // 一次性消费
    }
  })

  // 流式错误：作为系统消息展示（错误卡本身已是完整 HTML）
  watch(streamState.error, (err) => {
    if (!err) return
    messages.value.push({ role: 'system', content: err })
    errorSignal.value++
  })

  // ===== AI 分项授权（合规 opt-in，所有主题/入口共用同一授权源） =====
  const consentVisible = ref(false)
  const consentChecked = ref(false)
  const consentBusy = ref(false)
  const policyURL = ref(DEFAULT_POLICY_URL)
  let consented = false
  let pendingMessage = ''

  async function ensureConsent(text: string): Promise<boolean> {
    if (consented) return true
    try {
      const PrivacyService = await import('../../wailsjs/go/app/PrivacyService')
      const st = await PrivacyService.GetStatus()
      consented = !!st.ai_consented
      if (st.policy_url) policyURL.value = st.policy_url
    } catch (err) {
      console.error('Failed to load AI consent status:', err)
    }
    if (!consented) {
      pendingMessage = text
      consentChecked.value = false
      consentVisible.value = true
      return false
    }
    return true
  }

  async function confirmConsent() {
    if (!consentChecked.value || consentBusy.value) return
    consentBusy.value = true
    try {
      const PrivacyService = await import('../../wailsjs/go/app/PrivacyService')
      await PrivacyService.ConsentFeature('ai')
      consented = true
      consentVisible.value = false
      const pending = pendingMessage
      pendingMessage = ''
      if (pending) await send(pending)
    } catch (err) {
      console.error('AI consent failed:', err)
    } finally {
      consentBusy.value = false
    }
  }

  function cancelConsent() {
    consentVisible.value = false
    pendingMessage = ''
  }

  // ===== 知识库问答 =====
  async function refreshKnowledgeBases() {
    try {
      const list = await listKnowledgeBases()
      knowledgeBases.value = (list || []).map((kb) => ({ id: kb.id, name: kb.name }))
    } catch (err) {
      // 知识库插件未运行属正常情况：静默降级为纯 AI 助手
      knowledgeBases.value = []
    }
  }

  /** 切换知识库：会话上下文不跨库混用，切换即清空 */
  function selectKnowledgeBase(id: string) {
    if (selectedKBID.value === id) return
    selectedKBID.value = id
    messages.value = []
  }

  async function sendToKnowledgeBase(message: string, seq: number) {
    messages.value.push({ role: 'user', content: message })
    analyzing.value = true
    try {
      const parsed = await chatKB(selectedKBID.value, message, 5, 0.3)
      if (seq !== requestSeq) return // 已被新提问取代，丢弃迟到结果
      if (parsed && parsed.reply) {
        messages.value.push({
          role: 'assistant',
          content: parsed.reply,
          references: parsed.references || [],
        })
      } else {
        messages.value.push({ role: 'assistant', content: t('ai.kbReplyError') })
      }
    } catch (err) {
      if (seq !== requestSeq) return
      const hint = handleError(err, t('ai.kbRequestFailed'))
      messages.value.push({ role: 'assistant', content: formatErrorWithFeedback(hint) })
    } finally {
      if (seq === requestSeq) analyzing.value = false
    }
  }

  async function sendToAssistant(message: string) {
    messages.value.push({ role: 'user', content: message })
    // 先插入占位 assistant 消息，流式分片到达后实时更新
    messages.value.push({ role: 'assistant', content: '', references: [] })

    try {
      const streamId = await startStream([{ role: 'user', content: message }])
      if (!streamId) {
        dropEmptyAssistant()
        analyzing.value = false
        return
      }
    } catch (err) {
      console.error('AI Chat error:', err)
      dropEmptyAssistant()
      messages.value.push({
        role: 'system',
        content: t('app.aiCommFailed', {
          error: err instanceof Error ? err.message : String(err ?? t('common.unknown')),
        }),
      })
      analyzing.value = false
    }
  }

  /** 移除启动失败留下的空 assistant 占位 */
  function dropEmptyAssistant() {
    const last = messages.value[messages.value.length - 1]
    if (last && last.role === 'assistant' && last.content === '') {
      messages.value.pop()
    }
  }

  /**
   * 发送一条消息（统一入口）。
   * 已选知识库 → 知识库问答；否则 → 本地文件 AI 助手（Function Calling）。
   * 新输入永远优先：先掐断上一个流式回答，再启动本次请求。
   */
  async function send(text: string) {
    const message = (text || '').trim()
    if (!message) {
      messages.value.push({ role: 'system', content: t('app.sendEmptyMessage') })
      return
    }
    // 本地搜索很快、AI 很慢：用户敲下新搜索词时立即终止旧流，保证界面不乱
    cancelStream()
    const seq = ++requestSeq
    if (!(await ensureConsent(message))) return
    // 等待授权期间用户可能又发了新消息，作废本次请求
    if (seq !== requestSeq) return
    if (selectedKBID.value) {
      await sendToKnowledgeBase(message, seq)
    } else {
      await sendToAssistant(message)
    }
  }

  /**
   * 放弃当前回答但保留已有消息（用户输入了新的搜索词时调用）。
   * 流式回答立即掐断；知识库请求按请求序号作废，迟到的结果不再写入会话。
   */
  function cancelAnswer() {
    requestSeq++
    cancelStream()
    analyzing.value = false
  }

  function clearMessages() {
    // 关闭面板 = 放弃当前回答：掐断在途流并作废知识库请求
    requestSeq++
    cancelStream()
    messages.value = []
  }

  return {
    messages,
    analyzing,
    errorSignal,
    statusText,
    activeTool,
    knowledgeBases,
    selectedKBID,
    consentVisible,
    consentChecked,
    consentBusy,
    policyURL,
    send,
    cancelAnswer,
    clearMessages,
    refreshKnowledgeBases,
    selectKnowledgeBase,
    confirmConsent,
    cancelConsent,
  }
}
