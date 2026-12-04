import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { TriggerHook } from '../../wailsjs/go/app/PluginService'
import { ListLLMSettings } from '../../wailsjs/go/app/ConfigService'
import { getShortErrorMessage } from './useErrorHandler'
import { i18n } from '../i18n'
import { configLocked } from './vector/vectorStatusStore'

// ====== 智能对话（模块级单例状态：组件卸载重建不丢失） ======
const chatMessages = ref<{ role: string; content: string }[]>([])
const chatInput = ref('')
const chatLoading = ref(false)
const llmConfigured = ref(false)

// ====== 大模型选择（凭证统一在设置页「大模型」维护，此处仅保存引用 llm_id） ======
/** 全局大模型选项（与设置页同源，ListLLMSettings） */
interface LLMOption {
  id: string
  name: string
  model: string
  is_default: boolean
}
const llmOptions = ref<LLMOption[]>([])
/** 选中的大模型 ID（空 = 跟随设置页默认模型） */
const llmId = ref('')
/** 当前生效配置的展示名与模型（后端按选择逻辑回退后返回） */
const llmActiveName = ref('')
const llmActiveModel = ref('')

const advancedShow = ref(false)
const advContextWindow = ref(0)
const advMaxOutputTokens = ref(0)
const advToolCallRounds = ref(0)

const llmSaveStatus = ref('')

/** LLM 后台自检状态（插件启动后自动自检，预置大模型场景） */
const llmHealth = ref<{ status: string; error_code: number; message: string; latency_ms: number; checked_at: string } | null>(null)

function withTimeout<T>(promise: Promise<T>, timeout: number): Promise<T> {
  return Promise.race([
    promise,
    new Promise<T>((_, reject) => setTimeout(() => reject(new Error('timeout')), timeout))
  ])
}

export function useVectorChat() {
  const { t } = useI18n()

  /** 加载全局大模型选项与当前生效配置（凭证在设置页维护，此处只选择引用） */
  async function loadLLMConfig() {
    try {
      // 全局模型列表：与设置页「大模型」同源
      try {
        const items = (await ListLLMSettings()) as Array<Record<string, any>>
        llmOptions.value = (items || []).map((it) => ({
          id: String(it.id || ''),
          name: String(it.name || ''),
          model: String(it.model || ''),
          is_default: it.is_default === true,
        }))
      } catch (e) {
        console.error('ListLLMSettings error:', e)
        llmOptions.value = []
      }
      // 当前引用与生效状态（configured 已含默认回退判断）
      const llmConfigResult = await TriggerHook('vector', 'vector.llm_config', '{}')
      const parsed = JSON.parse(llmConfigResult)
      if (!parsed || parsed.code !== 0) return
      llmId.value = parsed.llm_id || ''
      advContextWindow.value = parsed.context_window || 0
      advMaxOutputTokens.value = parsed.max_output_tokens || 0
      advToolCallRounds.value = parsed.tool_call_rounds || 0
      if (advContextWindow.value || advMaxOutputTokens.value || advToolCallRounds.value) {
        advancedShow.value = true
      }
      llmConfigured.value = parsed.configured === true
      // 容灾自动切换后，展示当前实际生效的模型（未切换时即配置的模型）
      llmActiveName.value = parsed.active_name || parsed.name || ''
      llmActiveModel.value = parsed.active_model || parsed.model || ''
    } catch (err) {
      console.error('loadLLMConfig error:', err)
    }
  }

  async function sendChat() {
    const msg = chatInput.value.trim()
    if (!msg) return
    chatInput.value = ''
    chatMessages.value.push({ role: 'user', content: msg })
    chatLoading.value = true
    try {
      const result = await withTimeout(TriggerHook('vector', 'vector.chat', JSON.stringify({ message: msg })), 90000)
      const parsed = JSON.parse(result)
      if (parsed.reply) {
        chatMessages.value.push({ role: 'assistant', content: parsed.reply })
      } else if (parsed.error || parsed.message) {
        chatMessages.value.push({ role: 'system', content: t('vector.chatError', { error: parsed.error || parsed.message }) })
      }
    } catch (err) {
      chatMessages.value.push({ role: 'system', content: getShortErrorMessage(err, t('vector.opChat')) })
    } finally {
      chatLoading.value = false
    }
  }

  async function clearChat() {
    chatMessages.value = []
    try {
      await TriggerHook('vector', 'vector.clear_history', '{}')
    } catch {}
  }

  async function saveLLMConfig() {
    // 运行中锁配置（后端 10115 同步拦截）：保存按钮已禁用，此处为防御性兜底
    if (configLocked.value) {
      llmSaveStatus.value = '⚠ ' + t('vector.configLockedDenied')
      setTimeout(() => (llmSaveStatus.value = ''), 4000)
      return
    }
    llmSaveStatus.value = t('vector.saving')
    try {
      const config: Record<string, string | number | boolean> = { action: 'save', llm_id: llmId.value }
      if (advContextWindow.value > 0) config.context_window = advContextWindow.value
      if (advMaxOutputTokens.value > 0) config.max_output_tokens = advMaxOutputTokens.value
      if (advToolCallRounds.value > 0) config.tool_call_rounds = advToolCallRounds.value

      const saveResult = await TriggerHook('vector', 'vector.llm_config', JSON.stringify(config))
      // 插件未运行/内部出错时 TriggerHook 不 reject，而是返回 code!=0 的错误 JSON
      // （wrapHookError / errorResponse / componentUnavailableResponse 均带 code 字段），
      // 必须先校验，否则会假显示「已保存」
      let parsed: any = null
      try {
        parsed = JSON.parse(saveResult)
      } catch (_) {}
      if (!parsed || typeof parsed.code !== 'number' || parsed.code !== 0) {
        const reason = (parsed && (parsed.message || parsed.detail || parsed.error)) || t('vector.unknownError')
        llmSaveStatus.value = '❌ ' + t('vector.saveFailed', { reason })
        return
      }
      llmConfigured.value = parsed.configured === true
      llmActiveName.value = parsed.name || ''
      llmActiveModel.value = parsed.model || ''
      llmSaveStatus.value = t('vector.llmConfigSaved')
      setTimeout(() => llmSaveStatus.value = '', 3000)
      // 连通性验证由后端在保存后自动触发后台自检（vector.llm_health 展示结果），
      // 旧的 vector.llm_test 手动测试 hook 已移除，前端不再主动测试
    } catch (err) {
      llmSaveStatus.value = '❌ ' + getShortErrorMessage(err, t('vector.opSave'))
    }
  }

  async function loadLLMHealth() {
    try {
      const result = await TriggerHook('vector', 'vector.llm_health', '{}')
      const parsed = JSON.parse(result)
      if (!parsed || parsed.code !== 0 || !parsed.status) return
      // 失败原因按错误码映射为可读文案；后端 message 已是简明原因，不含服务商原始响应
      const code = typeof parsed.error_code === 'number' ? parsed.error_code : 0
      const codeKey = `errors.codes.${code}`
      const shortReason = code > 0 && i18n.global.te(codeKey) ? t(codeKey) : ''
      llmHealth.value = {
        status: parsed.status,
        error_code: code,
        message: shortReason || parsed.message || '',
        latency_ms: parsed.latency_ms || 0,
        checked_at: parsed.checked_at || ''
      }
    } catch (_) { /* 插件未启动时静默忽略 */ }
  }

  return {
    chatMessages, chatInput, chatLoading, llmConfigured,
    llmOptions, llmId, llmActiveName, llmActiveModel,
    advancedShow, advContextWindow, advMaxOutputTokens, advToolCallRounds,
    llmSaveStatus, llmHealth,
    loadLLMConfig, sendChat, clearChat, saveLLMConfig, loadLLMHealth
  }
}
