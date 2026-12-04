import { ref, computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { TriggerHook } from '../../wailsjs/go/app/PluginService'
import { GetRerankProviders, GetRerankSetting, SaveRerankSetting, TestRerankSetting } from '../../wailsjs/go/app/ConfigService'
import { getShortErrorMessage } from './useErrorHandler'
import { configLocked } from './vector/vectorStatusStore'

// ===== 重排模型配置（单一事实来源：主程序 app_config.json rerank_model 节点，与设置页共享同一份配置） =====
interface RerankProviderInfo {
  id: string
  name: string
  base_url: string
  models: string[]
}
interface RerankSettingItem {
  provider: string
  provider_name: string
  base_url: string
  model: string
  updated_at: string
  has_api_key: boolean
  api_key_masked: string
  configured: boolean
  enabled: boolean
  top_n: number
}

const rerankProviders = ref<RerankProviderInfo[]>([])
const rerankItem = ref<RerankSettingItem | null>(null)
const rerankFormEnabled = ref(false)
const rerankFormModel = ref('')
const rerankFormTopN = ref('')
const rerankSaving = ref(false)
const rerankTesting = ref(false)
const rerankMsg = ref('')
const rerankMsgOk = ref(false)
const rerankAdvancedShow = ref(false)

/** 可选重排模型：取已配置服务商的预置模型（Key 绑定服务商，跨服务商选模型会无 Key 可用）；已存模型不在列表时补入置顶 */
const rerankModelOptions = computed(() => {
  const it = rerankItem.value
  const info = rerankProviders.value.find(p => p.id === it?.provider)
  const models = [...(info?.models ?? [])]
  const saved = it?.model?.trim()
  if (saved && !models.includes(saved)) models.unshift(saved)
  return models
})

const rerankTestQuery = ref('')
const rerankTestDocs = ref('')
const rerankTestResult = ref('')
const rerankTestRunning = ref(false)

export function useVectorRerank() {
  const { t } = useI18n()

  /** 加载主程序重排配置（设置页与智能工坊共享同一份配置，保存后 RPC 自动下发插件） */
  async function loadRerankStatus() {
    try {
      if (rerankProviders.value.length === 0) {
        rerankProviders.value = (await GetRerankProviders()) as unknown as RerankProviderInfo[]
      }
      rerankItem.value = ((await GetRerankSetting()) ?? null) as unknown as RerankSettingItem | null
      fillRerankFormFromItem()
    } catch (err) {
      console.error('loadRerankStatus error:', err)
    }
  }

  /** 从已存配置回填表单（Top N 留空 = 使用默认值；服务商/Key/地址统一在设置页维护，此处不填） */
  function fillRerankFormFromItem() {
    const it = rerankItem.value
    rerankFormEnabled.value = it?.enabled ?? false
    rerankFormModel.value = it?.model || ''
    rerankFormTopN.value = it?.top_n ? String(it.top_n) : ''
  }

  function positiveIntOrZero(v: string): number {
    const n = parseInt(v, 10)
    return isNaN(n) || n < 0 ? 0 : n
  }

  /** 保存重排配置到主程序（Key 留空 = 保留原值；服务商/地址取已存配置；未配置时引导去设置页） */
  async function saveRerankConfig() {
    // 运行中锁配置：重排配置属插件页配置项，运行中锁定，停止后修改、启动生效
    if (configLocked.value) {
      rerankMsgOk.value = false
      rerankMsg.value = t('vector.configLockedDenied')
      return
    }
    const it = rerankItem.value
    if (!it?.provider || !it?.configured) {
      rerankMsgOk.value = false
      rerankMsg.value = t('vector.rerankGoSettings')
      return
    }
    if (rerankFormEnabled.value && !rerankFormModel.value.trim()) {
      rerankMsgOk.value = false
      rerankMsg.value = t('app.llmErrModelRequired')
      return
    }
    rerankSaving.value = true
    rerankMsg.value = ''
    try {
      rerankItem.value = ((await SaveRerankSetting(
        rerankFormEnabled.value,
        it.provider,
        '',                  // Key 留空 = 保留已存值
        it.base_url || '',
        rerankFormModel.value.trim(),
        positiveIntOrZero(rerankFormTopN.value)
      )) ?? null) as unknown as RerankSettingItem | null
      fillRerankFormFromItem()
      rerankMsgOk.value = true
      rerankMsg.value = t('app.llmSaveOk')
    } catch (err) {
      rerankMsgOk.value = false
      rerankMsg.value = err instanceof Error ? err.message : String(err)
    } finally {
      rerankSaving.value = false
    }
  }

  /** 连通性测试：走主程序 /rerank 协议最小请求（Key 留空 = 自动回退已存 Key，模型用表单当前值） */
  async function testRerankSetting() {
    const it = rerankItem.value
    if (!it?.provider) {
      rerankMsgOk.value = false
      rerankMsg.value = t('vector.rerankGoSettings')
      return
    }
    rerankTesting.value = true
    rerankMsg.value = ''
    try {
      const res = (await TestRerankSetting(
        it.provider,
        '',                  // Key 留空 = 后端自动回退已存 Key
        it.base_url || '',
        rerankFormModel.value.trim()
      ) ?? {}) as { ok?: boolean; latency_ms?: number; reply?: string; error?: string }
      if (res.ok) {
        rerankMsgOk.value = true
        rerankMsg.value = t('app.llmTestOk', { latency: String(res.latency_ms ?? '-'), reply: res.reply || '' })
      } else {
        rerankMsgOk.value = false
        rerankMsg.value = t('app.llmTestFail', { error: res.error || '-' })
      }
    } catch (err) {
      rerankMsgOk.value = false
      rerankMsg.value = err instanceof Error ? err.message : String(err)
    } finally {
      rerankTesting.value = false
    }
  }

  async function testRerank() {
    if (!rerankTestQuery.value.trim() || !rerankTestDocs.value.trim()) {
      rerankTestResult.value = t('vector.rerankNeedQueryAndDocs')
      return
    }
    rerankTestRunning.value = true
    rerankTestResult.value = ''
    try {
      const docs = rerankTestDocs.value.split('\n').filter(d => d.trim())
      const result = await TriggerHook('vector', 'rerank.rerank', JSON.stringify({
        query: rerankTestQuery.value.trim(),
        documents: docs
      }))
      const parsed = JSON.parse(result)
      if (parsed.results) {
        let output = t('vector.rerankResultHeader')
        for (const r of parsed.results) {
          const idx = r.index
          const score = (r.relevance_score * 100).toFixed(1)
          const docPreview = docs[idx] ? docs[idx].substring(0, 60) + (docs[idx].length > 60 ? '...' : '') : ''
          output += `  [${idx}] (${score}%) ${docPreview}\n`
        }
        if (parsed.usage) {
          output += t('vector.tokenUsage', { count: parsed.usage.total_tokens })
        }
        rerankTestResult.value = output
      } else if (parsed.error) {
        rerankTestResult.value = '❌ ' + parsed.error
      }
    } catch (err) {
      rerankTestResult.value = '❌ ' + getShortErrorMessage(err, t('vector.opTest'))
    } finally {
      rerankTestRunning.value = false
    }
  }

  return {
    rerankProviders, rerankItem, rerankFormEnabled, rerankFormModel, rerankFormTopN,
    rerankSaving, rerankTesting, rerankMsg, rerankMsgOk, rerankAdvancedShow,
    rerankModelOptions, rerankTestQuery, rerankTestDocs, rerankTestResult, rerankTestRunning,
    loadRerankStatus, saveRerankConfig, testRerankSetting, testRerank
  }
}
