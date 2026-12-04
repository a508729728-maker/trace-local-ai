import { ref, computed } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  ListLLMSettings, SaveLLMSetting, DeleteLLMSetting, SetDefaultLLMSetting, TestLLMSettings, GetLLMProviders,
  GetAutoFailoverLLM, SetAutoFailoverLLM,
  GetOCRProviders, GetOCRSetting, SaveOCRSetting, TestOCRSetting,
  GetRerankProviders, GetRerankSetting, SaveRerankSetting, TestRerankSetting,
  GetEmbeddingProviders, GetTextEmbeddingSetting, GetVLEmbeddingSetting,
  SaveTextEmbeddingSetting, SaveVLEmbeddingSetting, TestTextEmbeddingSetting, TestVLEmbeddingSetting
} from '../../wailsjs/go/app/ConfigService'

// ===== 大模型多配置管理（设置页统一维护；智能工坊/网址导航按引用选择，不各自填 Key） =====
// 状态与函数收敛在本模块级单例内：ConfigPage（大模型设置页）与 App.vue 共享同一份 llmItems。
interface LLMProviderInfo {
  id: string
  name: string
  base_url: string
  models: string[]
}
interface LLMSettingItem {
  id: string
  name: string
  provider: string
  provider_name: string
  base_url: string
  model: string
  updated_at: string
  has_api_key: boolean
  api_key_masked: string
  is_default: boolean
  // 高级配置（编辑态回显）
  context_input: number
  context_output: number
  tool_rounds: number
  vision: string
  thinking: string
  temperature: string
  top_p: string
  top_k: string
}
// 添加类型：chat=对话模型（多条列表）/ rerank=重排 / ocr=OCR / embed_text=文本嵌入 / embed_vl=多模态嵌入（后四者为单条覆盖式配置）
type LLMAddType = 'chat' | 'rerank' | 'ocr' | 'embed_text' | 'embed_vl'

const llmProviders = ref<LLMProviderInfo[]>([])
const llmItems = ref<LLMSettingItem[]>([])
const llmLoaded = ref(false)
// 编辑表单（llmFormId 为空 = 新增一条配置）
const llmEditing = ref(false)
const llmFormId = ref('')
const llmFormName = ref('')
const llmFormProvider = ref('')
const llmFormApiKey = ref('')
const llmFormBaseUrl = ref('')
const llmFormModel = ref('')
// 模型输入形态：预置服务商默认从列表选择，手动输入时切换为文本框
const llmManualModel = ref(false)
// 高级配置表单（上下文窗口与采样参数留空 = 使用最佳默认值）
const llmFormCtxInput = ref<string>('')
const llmFormCtxOutput = ref<string>('')
const llmFormToolRounds = ref<number | string>(500)
const llmFormVision = ref<string>('yes') // yes | no
const llmFormThinking = ref<string>('auto') // auto | on | off
const llmFormTemperature = ref<string>('')
const llmFormTopP = ref<string>('')
const llmFormTopK = ref<string>('')
const llmSaving = ref(false)
const llmTesting = ref(false)
const llmMsg = ref('')
const llmMsgOk = ref(false)
/** 多模型自动容灾开关（请求失败或延迟过高时自动切换到其它可用模型） */
const autoFailoverLLM = ref(false)
// 添加向导：弹窗1（类型选项卡 + 服务商选择网格）+ 弹窗2（表单向导）
const showLLMAddModal = ref(false)
const llmWizardOpen = ref(false)
const llmAddType = ref<LLMAddType>('chat')
const ocrWizardOpen = ref(false)
const rerankWizardOpen = ref(false)
const llmKeyVisible = ref(false)
const llmAdvOpen = ref(false)

/** 服务商品牌色（图例配色，未知服务商用兜底色） */
const llmProviderColors: Record<string, string> = {
  deepseek: '#4D6BFE', zhipu: '#3859FF', siliconflow: '#7C3AED', zai: '#5B6472',
  moonshot: '#3B82F6', qwen: '#FF6A00', minimax: '#F0475C', volcengine: '#0C6CF2',
  openai: '#10A37F', anthropic: '#D97757', gemini: '#4285F4', openrouter: '#8B5CF6',
  groq: '#F55036', xai: '#2B313B', mistral: '#FF7000', custom: '#64748B'
}
/** 服务商 API 密钥获取地址（无映射的不显示获取链接） */
const llmProviderKeyUrls: Record<string, string> = {
  deepseek: 'https://platform.deepseek.com/api_keys', zhipu: 'https://open.bigmodel.cn/usercenter/apikeys',
  siliconflow: 'https://cloud.siliconflow.cn/account/ak', zai: 'https://z.ai/manage-apikey/apikey-list',
  moonshot: 'https://platform.moonshot.cn/console/api-keys', qwen: 'https://dashscope.console.aliyun.com/apiKey',
  minimax: 'https://platform.minimaxi.com/user-center/basic-information/interface-key',
  volcengine: 'https://console.volcengine.com/ark/region:ark+cn-beijing/apiKey',
  openai: 'https://platform.openai.com/api-keys', anthropic: 'https://console.anthropic.com/settings/keys',
  gemini: 'https://aistudio.google.com/app/apikey', openrouter: 'https://openrouter.ai/settings/keys',
  groq: 'https://console.groq.com/keys', xai: 'https://console.x.ai', mistral: 'https://console.mistral.ai/api-keys'
}

// ===== OCR / 重排模型配置（单条节点式覆盖配置；Key 留空 = 保留原值，保存后 RPC 下发给各插件） =====
interface OCRProviderInfo {
  id: string
  name: string
  base_url: string
  models: string[]
}
interface OCRSettingItem {
  provider: string
  provider_name: string
  base_url: string
  model: string
  updated_at: string
  has_api_key: boolean
  api_key_masked: string
  configured: boolean
}
interface RerankSettingItem extends OCRSettingItem {
  enabled: boolean
  top_n: number
}

const ocrProviders = ref<OCRProviderInfo[]>([])
const ocrItem = ref<OCRSettingItem | null>(null)
const ocrFormProvider = ref('siliconflow')
const ocrFormApiKey = ref('')
const ocrFormBaseUrl = ref('')
const ocrFormModel = ref('')
const ocrSaving = ref(false)
const ocrTesting = ref(false)
const ocrMsg = ref('')
const ocrMsgOk = ref(false)

const rerankProviders = ref<OCRProviderInfo[]>([])
const rerankItem = ref<RerankSettingItem | null>(null)
const rerankFormEnabled = ref(false)
const rerankFormProvider = ref('siliconflow')
const rerankFormApiKey = ref('')
const rerankFormBaseUrl = ref('')
const rerankFormModel = ref('')
const rerankFormTopN = ref<string>('')
const rerankSaving = ref(false)
const rerankTesting = ref(false)
const rerankMsg = ref('')
const rerankMsgOk = ref(false)

// ===== 嵌入模型配置（文本/多模态两条单条节点；共用一套表单状态，按 embedWizardKind 分发） =====
interface EmbeddingProviderInfo {
  id: string
  name: string
  base_url: string
  models: string[]
  vl_models: string[]
}
interface EmbeddingSettingItem {
  provider: string
  provider_name: string
  base_url: string
  model: string
  updated_at: string
  has_api_key: boolean
  api_key_masked: string
  configured: boolean
}
type EmbedWizardKind = 'text' | 'vl'

const embeddingProviders = ref<EmbeddingProviderInfo[]>([])
const textEmbeddingItem = ref<EmbeddingSettingItem | null>(null)
const vlEmbeddingItem = ref<EmbeddingSettingItem | null>(null)
const embedWizardOpen = ref(false)
const embedWizardKind = ref<EmbedWizardKind>('text')
const embedFormProvider = ref('siliconflow')
const embedFormApiKey = ref('')
const embedFormBaseUrl = ref('')
const embedFormModel = ref('')
const embedSaving = ref(false)
const embedTesting = ref(false)
const embedMsg = ref('')
const embedMsgOk = ref(false)

/** 上下文窗口快捷档位（点击直接填入对应 Token 数） */
const ctxInputPresets = [
  { label: '128k', value: 131072 },
  { label: '256k', value: 262144 },
  { label: '512k', value: 524288 },
  { label: '1M', value: 1048576 }
]
const ctxOutputPresets = [
  { label: '4k', value: 4096 },
  { label: '16k', value: 16384 },
  { label: '32k', value: 32768 },
  { label: '128k', value: 131072 }
]
/** 模型输入 placeholder：跟随服务商能力给格式说明（特殊格式的服务商单独提示，走 i18n） */
const llmModelFormatHintKeys: Record<string, string> = {
  openrouter: 'llmModelFmtOpenrouter',
  siliconflow: 'llmModelFmtSiliconflow',
  volcengine: 'llmModelFmtVolcengine',
  groq: 'llmModelFmtGroq',
  gemini: 'llmModelFmtGemini'
}

/**
 * 大模型/OCR/重排/嵌入多配置管理的状态与操作集合。
 * 模块级单例：多处调用共享同一份状态（ConfigPage 设置页与 App.vue 共用 llmItems）。
 */
export function useModelSettings() {
  const { t } = useI18n()

  const llmProviderList = computed(() => llmProviders.value.filter(p => p.id !== 'custom'))
  const currentLLMProviderInfo = computed(() => llmProviders.value.find(p => p.id === llmFormProvider.value) ?? null)
  const llmModels = computed<string[]>(() => currentLLMProviderInfo.value?.models ?? [])
  /** 模型下拉项：已存/当前值不在预置列表时补入，避免 select 值悬空 */
  const llmModelOptions = computed<string[]>(() => {
    const list = [...llmModels.value]
    const cur = llmFormModel.value
    if (cur && !list.includes(cur)) list.unshift(cur)
    return list
  })

  const currentOCRProvider = computed(() => ocrProviders.value.find(p => p.id === ocrFormProvider.value) ?? null)
  const ocrModels = computed<string[]>(() => currentOCRProvider.value?.models ?? [])
  const currentRerankProvider = computed(() => rerankProviders.value.find(p => p.id === rerankFormProvider.value) ?? null)
  const rerankModels = computed<string[]>(() => currentRerankProvider.value?.models ?? [])

  /** 预置服务商模型下拉项：已存/当前值不在预置列表时补入置顶，避免 select 值悬空 */
  const ocrModelOptions = computed<string[]>(() => {
    const list = [...ocrModels.value]
    const cur = ocrFormModel.value
    if (cur && !list.includes(cur)) list.unshift(cur)
    return list
  })
  const rerankModelOptions = computed<string[]>(() => {
    const list = [...rerankModels.value]
    const cur = rerankFormModel.value
    if (cur && !list.includes(cur)) list.unshift(cur)
    return list
  })

  const currentEmbedItem = computed(() => embedWizardKind.value === 'vl' ? vlEmbeddingItem.value : textEmbeddingItem.value)
  const currentEmbedProvider = computed(() => embeddingProviders.value.find(p => p.id === embedFormProvider.value) ?? null)
  /** 按向导类型取对应模型清单（文本嵌入 models / 多模态嵌入 vl_models） */
  const embedModels = computed<string[]>(() => {
    const info = currentEmbedProvider.value
    if (!info) return []
    return embedWizardKind.value === 'vl' ? (info.vl_models ?? []) : (info.models ?? [])
  })
  /** 预置服务商模型下拉项：已存/当前值不在预置列表时补入置顶，避免 select 值悬空 */
  const embedModelOptions = computed<string[]>(() => {
    const list = [...embedModels.value]
    const cur = embedFormModel.value
    if (cur && !list.includes(cur)) list.unshift(cur)
    return list
  })

  function llmProviderColor(id: string): string {
    return llmProviderColors[id] ?? '#64748B'
  }
  /** 图标字符：中文取首字、英文取首字母大写 */
  function llmProviderGlyph(p: { name: string }): string {
    const ch = p.name.trim().charAt(0)
    return /[a-z]/i.test(ch) ? ch.toUpperCase() : ch
  }

  /** 系统浏览器打开服务商 API 密钥获取页 */
  function openLLMKeyUrl() {
    const url = llmProviderKeyUrls[llmFormProvider.value]
    if (!url) return
    import('../../wailsjs/runtime/runtime').then(({ BrowserOpenURL }) => {
      BrowserOpenURL(url)
    })
  }

  /** OCR/重排配置卡：服务商密钥获取地址（仅预置服务商有映射） */
  function settingKeyUrl(provider: string): string {
    return llmProviderKeyUrls[provider] ?? ''
  }
  function openSettingKeyUrl(provider: string) {
    const url = settingKeyUrl(provider)
    if (!url) return
    import('../../wailsjs/runtime/runtime').then(({ BrowserOpenURL }) => {
      BrowserOpenURL(url)
    })
  }

  /** 快捷档位高亮：当前输入值与档位值一致时高亮 */
  function ctxChipActive(input: string, value: number): boolean {
    return Number(input) === value
  }
  /** 高级配置恢复默认（新增/重置表单时调用） */
  function resetLLMAdvancedFields() {
    llmFormCtxInput.value = ''
    llmFormCtxOutput.value = ''
    llmFormToolRounds.value = 500
    llmFormVision.value = 'yes'
    llmFormThinking.value = 'auto'
    llmFormTemperature.value = ''
    llmFormTopP.value = ''
    llmFormTopK.value = ''
  }
  /** 编辑态：从已存配置回填高级配置（旧数据缺省时给界面默认值） */
  function fillLLMAdvancedFromItem(item: LLMSettingItem) {
    llmFormCtxInput.value = item.context_input ? String(item.context_input) : ''
    llmFormCtxOutput.value = item.context_output ? String(item.context_output) : ''
    llmFormToolRounds.value = item.tool_rounds ? item.tool_rounds : 500
    llmFormVision.value = item.vision === 'no' ? 'no' : 'yes'
    llmFormThinking.value = ['auto', 'on', 'off'].includes(item.thinking) ? item.thinking : 'auto'
    llmFormTemperature.value = item.temperature ?? ''
    llmFormTopP.value = item.top_p ?? ''
    llmFormTopK.value = item.top_k ?? ''
  }
  /** 字符串解析为正整数；留空/非法返回 0（=使用默认值） */
  function positiveIntOrZero(v: string | number): number {
    const n = parseInt(String(v), 10)
    return Number.isFinite(n) && n > 0 ? n : 0
  }

  /** 拉取服务商列表与全部模型配置 */
  async function loadLLMSettings(force = false) {
    if (llmLoaded.value && !force) return
    try {
      if (llmProviders.value.length === 0) {
        llmProviders.value = (await GetLLMProviders()) as unknown as LLMProviderInfo[]
      }
      llmItems.value = ((await ListLLMSettings()) ?? []) as unknown as LLMSettingItem[]
      autoFailoverLLM.value = (await GetAutoFailoverLLM()) === true
      llmLoaded.value = true
    } catch (e) {
      console.error('加载大模型配置失败', e)
    }
  }

  /** 打开添加向导（弹窗1：类型选项卡 + 服务商选择网格） */
  function startAddLLM() {
    llmMsg.value = ''
    llmAddType.value = 'chat'
    showLLMAddModal.value = true
  }

  /** 弹窗1 → 弹窗2：通过服务商添加（预选服务商并预填默认值） */
  function startProviderWizard(providerId: string) {
    showLLMAddModal.value = false
    llmEditing.value = true
    llmFormId.value = ''
    llmFormName.value = ''
    llmFormProvider.value = providerId
    llmFormApiKey.value = ''
    llmFormBaseUrl.value = ''
    llmFormModel.value = ''
    llmManualModel.value = false
    resetLLMAdvancedFields()
    onLLMProviderChange()
    llmKeyVisible.value = false
    llmAdvOpen.value = false
    llmMsg.value = ''
    llmWizardOpen.value = true
  }

  /** 弹窗1 → 弹窗2：自定义模型（OpenAI 兼容） */
  function startCustomWizard() {
    startProviderWizard('custom')
  }

  /** 弹窗2 返回服务商网格 */
  function backToProviderGrid() {
    llmWizardOpen.value = false
    llmEditing.value = false
    showLLMAddModal.value = true
  }

  /** 重置表单为当前服务商默认值 */
  function resetLLMForm() {
    const id = llmFormId.value
    llmFormName.value = ''
    llmFormApiKey.value = ''
    llmFormBaseUrl.value = ''
    llmFormModel.value = ''
    llmKeyVisible.value = false
    if (id) {
      // 编辑态：重置回已存值
      const item = llmItems.value.find(i => i.id === id)
      if (item) {
        llmFormProvider.value = item.provider
        llmFormBaseUrl.value = item.base_url
        llmFormModel.value = item.model
        llmManualModel.value = !llmModels.value.includes(item.model)
        fillLLMAdvancedFromItem(item)
        return
      }
    }
    resetLLMAdvancedFields()
    llmFormProvider.value = llmFormProvider.value || llmProviders.value[0]?.id || ''
    onLLMProviderChange()
  }

  /** 进入编辑表单（Key 不回显，留空表示保留原值）——弹窗2 形态 */
  function startEditLLM(item: LLMSettingItem) {
    llmEditing.value = true
    llmFormId.value = item.id
    llmFormName.value = item.name
    llmFormProvider.value = item.provider
    llmFormApiKey.value = ''
    llmFormBaseUrl.value = item.base_url
    llmFormModel.value = item.model
    llmManualModel.value = !llmModels.value.includes(item.model)
    fillLLMAdvancedFromItem(item)
    llmKeyVisible.value = false
    llmAdvOpen.value = true
    llmMsg.value = ''
    llmWizardOpen.value = true
  }

  function cancelLLMEdit() {
    llmEditing.value = false
    llmWizardOpen.value = false
    llmMsg.value = ''
  }

  /** 切换服务商：custom 清空待用户填写；预置服务商预填官方 API 地址并默认选中首个模型（可下拉切换或手动输入） */
  function onLLMProviderChange() {
    const info = currentLLMProviderInfo.value
    if (!info) return
    llmManualModel.value = false
    if (info.id === 'custom') {
      llmFormBaseUrl.value = ''
      llmFormModel.value = ''
      return
    }
    // 预填官方 API 地址，免去用户手填；仍允许修改以支持代理/网关
    llmFormBaseUrl.value = info.base_url || ''
    llmFormModel.value = info.models.length > 0 ? info.models[0] : ''
  }

  /** 模型下拉选择：切换到「手动输入」或写入所选模型 */
  function onLLMModelSelect(e: Event) {
    const v = (e.target as HTMLSelectElement).value
    if (v === '__manual__') {
      llmManualModel.value = true
      return
    }
    llmFormModel.value = v
  }

  function llmModelPlaceholder(): string {
    if (llmFormProvider.value === 'custom') return t('app.llmModelPh')
    const key = llmModelFormatHintKeys[llmFormProvider.value]
    return key ? t('app.' + key) : t('app.llmModelAnyHint')
  }
  /** 名称 placeholder：动态展示自动生成规则示例 */
  function llmNamePlaceholder(): string {
    const info = currentLLMProviderInfo.value
    if (!info) return t('app.llmNamePh')
    const example = info.models.length > 0 ? `${info.name} · ${info.models[0]}` : info.name
    return t('app.llmNameAuto', { example })
  }
  /** BaseURL placeholder：预置显示官方默认（留空即用默认），custom 要求必填 */
  function llmBaseUrlPlaceholder(): string {
    const info = currentLLMProviderInfo.value
    if (!info || info.id === 'custom') return t('app.llmBaseUrlCustomPh')
    return t('app.llmBaseUrlDefaultPh', { url: info.base_url })
  }

  /** 保存表单：新增或更新一条模型配置（Key 留空 = 保留原值） */
  async function saveLLMSettings() {
    if (!llmFormProvider.value) {
      llmMsgOk.value = false
      llmMsg.value = t('app.llmErrProviderRequired')
      return
    }
    if (llmFormProvider.value === 'custom') {
      if (!llmFormBaseUrl.value.trim()) {
        llmMsgOk.value = false
        llmMsg.value = t('app.llmErrBaseUrlRequired')
        return
      }
      if (!llmFormModel.value.trim()) {
        llmMsgOk.value = false
        llmMsg.value = t('app.llmErrModelRequired')
        return
      }
    }
    if (!llmFormId.value && !llmFormApiKey.value.trim()) {
      llmMsgOk.value = false
      llmMsg.value = t('app.llmErrKeyRequired')
      return
    }
    llmSaving.value = true
    llmMsg.value = ''
    try {
      await SaveLLMSetting(
        llmFormId.value,
        llmFormName.value.trim(),
        llmFormProvider.value,
        llmFormApiKey.value.trim(),
        llmFormBaseUrl.value.trim(),
        llmFormModel.value.trim(),
        {
          context_input: positiveIntOrZero(llmFormCtxInput.value),
          context_output: positiveIntOrZero(llmFormCtxOutput.value),
          tool_rounds: positiveIntOrZero(llmFormToolRounds.value),
          vision: llmFormVision.value,
          thinking: llmFormThinking.value,
          temperature: llmFormTemperature.value.trim(),
          top_p: llmFormTopP.value.trim(),
          top_k: llmFormTopK.value.trim()
        }
      )
      llmEditing.value = false
      llmWizardOpen.value = false
      llmMsgOk.value = true
      llmMsg.value = t('app.llmSaveOk')
      await loadLLMSettings(true)
    } catch (e) {
      llmMsgOk.value = false
      llmMsg.value = e instanceof Error ? e.message : String(e)
    } finally {
      llmSaving.value = false
    }
  }

  /** 设为默认模型（消费方未指定引用时兜底使用） */
  async function setDefaultLLM(item: LLMSettingItem) {
    try {
      await SetDefaultLLMSetting(item.id)
      await loadLLMSettings(true)
    } catch (e) {
      llmMsgOk.value = false
      llmMsg.value = e instanceof Error ? e.message : String(e)
    }
  }

  /** 删除一条模型配置（需确认） */
  async function deleteLLMItem(item: LLMSettingItem) {
    if (!window.confirm(t('app.llmDeleteConfirm', { name: item.name }))) return
    try {
      await DeleteLLMSetting(item.id)
      await loadLLMSettings(true)
    } catch (e) {
      llmMsgOk.value = false
      llmMsg.value = e instanceof Error ? e.message : String(e)
    }
  }

  /** 「多模型自动容灾」开关：落盘后主程序会通知智能工坊立即刷新候选池与开关 */
  async function onAutoFailoverChange(enabled: boolean) {
    autoFailoverLLM.value = enabled
    try {
      await SetAutoFailoverLLM(enabled)
    } catch (e) {
      autoFailoverLLM.value = !enabled
      llmMsgOk.value = false
      llmMsg.value = e instanceof Error ? e.message : String(e)
    }
  }

  /** 连通性测试：编辑态按表单值测试（Key 留空回退已存/默认配置），非编辑态按该条已存配置测试 */
  async function testLLMSettings(target?: LLMSettingItem) {
    llmTesting.value = true
    llmMsg.value = ''
    try {
      const res = (await TestLLMSettings(
        target ? target.id : llmFormId.value,
        target ? '' : llmFormProvider.value,
        target ? '' : llmFormApiKey.value.trim(),
        target ? '' : llmFormBaseUrl.value.trim(),
        target ? '' : llmFormModel.value.trim()
      ) ?? {}) as {
        ok?: boolean; latency_ms?: number; reply?: string; error?: string; detail?: string
      }
      if (res.ok) {
        llmMsgOk.value = true
        llmMsg.value = t('app.llmTestOk', { latency: String(res.latency_ms ?? '-'), reply: res.reply || '' })
      } else {
        // 错误码规范 §6 前端兜底：界面只展示可读消息，服务商原始错误打印到 console 供排障
        if (res.detail) console.warn('[LLM测试] 服务商原始错误:', res.detail)
        llmMsgOk.value = false
        llmMsg.value = t('app.llmTestFail', { error: res.error || '-' })
      }
    } catch (e) {
      llmMsgOk.value = false
      llmMsg.value = e instanceof Error ? e.message : String(e)
    } finally {
      llmTesting.value = false
    }
  }

  /** 切换服务商：预置预填官方地址与首个模型；custom 清空待填 */
  function onEmbedProviderChange() {
    const info = currentEmbedProvider.value
    if (!info) return
    embedFormBaseUrl.value = info.id === 'custom' ? '' : (info.base_url || '')
    embedFormModel.value = embedModels.value.length > 0 ? embedModels.value[0] : ''
  }

  /** 从已存配置回填嵌入表单（未配置时按向导类型取对应模型列默认值） */
  function fillEmbedFormFromItem() {
    const it = currentEmbedItem.value
    embedFormProvider.value = it?.provider || 'siliconflow'
    const info = embeddingProviders.value.find(p => p.id === embedFormProvider.value)
    embedFormBaseUrl.value = it?.base_url || info?.base_url || ''
    const fallback = embedWizardKind.value === 'vl' ? (info?.vl_models?.[0] || '') : (info?.models?.[0] || '')
    embedFormModel.value = it?.model || fallback
    embedFormApiKey.value = ''
  }

  async function loadEmbeddingSetting() {
    try {
      if (embeddingProviders.value.length === 0) {
        embeddingProviders.value = (await GetEmbeddingProviders()) as unknown as EmbeddingProviderInfo[]
      }
      textEmbeddingItem.value = ((await GetTextEmbeddingSetting()) ?? null) as unknown as EmbeddingSettingItem | null
      vlEmbeddingItem.value = ((await GetVLEmbeddingSetting()) ?? null) as unknown as EmbeddingSettingItem | null
    } catch (e) {
      console.error('加载嵌入模型配置失败', e)
    }
  }

  /** 打开嵌入模型配置弹窗（新增/编辑统一入口；kind 区分文本/多模态；providerId 传入时定位到该服务商） */
  async function startEmbedWizard(kind: EmbedWizardKind, providerId = '') {
    showLLMAddModal.value = false
    embedWizardKind.value = kind
    // 同步弹窗1 选项卡，保证从卡片编辑进入后「返回」落点正确
    llmAddType.value = kind === 'vl' ? 'embed_vl' : 'embed_text'
    await loadEmbeddingSetting()
    fillEmbedFormFromItem()
    if (providerId && providerId !== embedFormProvider.value) {
      embedFormProvider.value = providerId
      onEmbedProviderChange()
    }
    embedMsg.value = ''
    embedWizardOpen.value = true
  }

  function cancelEmbedWizard() {
    embedWizardOpen.value = false
  }

  /** 嵌入弹窗返回服务商网格 */
  function backEmbedToGrid() {
    embedWizardOpen.value = false
    showLLMAddModal.value = true
  }

  /** 保存嵌入配置（Key 留空 = 保留原值；按向导类型分发到对应节点） */
  async function saveEmbeddingSetting() {
    const kind = embedWizardKind.value
    const it = currentEmbedItem.value
    if (!embedFormProvider.value) {
      embedMsg.value = t('app.llmErrProviderRequired')
      embedMsgOk.value = false
      return
    }
    const needKey = !it?.configured || embedFormProvider.value !== it?.provider
    if (needKey && !embedFormApiKey.value.trim()) {
      embedMsg.value = t('app.llmErrKeyRequired')
      embedMsgOk.value = false
      return
    }
    const isCustom = embedFormProvider.value === 'custom'
    if (isCustom && !/^https?:\/\//.test(embedFormBaseUrl.value.trim())) {
      embedMsg.value = t('app.llmErrBaseUrlRequired')
      embedMsgOk.value = false
      return
    }
    if (isCustom && !embedFormModel.value.trim()) {
      embedMsg.value = t('app.llmErrModelRequired')
      embedMsgOk.value = false
      return
    }
    embedSaving.value = true
    embedMsg.value = ''
    try {
      const args = [embedFormProvider.value, embedFormApiKey.value.trim(), embedFormBaseUrl.value.trim(), embedFormModel.value.trim()]
      const saved = (kind === 'vl' ? await SaveVLEmbeddingSetting(...args) : await SaveTextEmbeddingSetting(...args)) as unknown as EmbeddingSettingItem
      if (kind === 'vl') vlEmbeddingItem.value = saved
      else textEmbeddingItem.value = saved
      fillEmbedFormFromItem()
      embedWizardOpen.value = false
      embedMsgOk.value = true
      embedMsg.value = t('app.llmSaveOk')
    } catch (e) {
      embedMsgOk.value = false
      embedMsg.value = e instanceof Error ? e.message : String(e)
    } finally {
      embedSaving.value = false
    }
  }

  /** 测试嵌入连通性（卡片直测时传 kind 切换目标；向导内默认当前类型；表单留空处后端自动回退已存配置） */
  async function testEmbeddingSetting(kind?: EmbedWizardKind) {
    if (kind) embedWizardKind.value = kind
    const k = embedWizardKind.value
    embedTesting.value = true
    embedMsg.value = ''
    try {
      const args = [embedFormProvider.value, embedFormApiKey.value.trim(), embedFormBaseUrl.value.trim(), embedFormModel.value.trim()]
      const res = ((k === 'vl' ? await TestVLEmbeddingSetting(...args) : await TestTextEmbeddingSetting(...args)) ?? {}) as { ok?: boolean; latency_ms?: number; reply?: string; error?: string }
      if (res.ok) {
        embedMsgOk.value = true
        embedMsg.value = t('app.llmTestOk', { latency: String(res.latency_ms ?? '-'), reply: res.reply || '' })
      } else {
        embedMsgOk.value = false
        embedMsg.value = t('app.llmTestFail', { error: res.error || '-' })
      }
    } catch (e) {
      embedMsgOk.value = false
      embedMsg.value = e instanceof Error ? e.message : String(e)
    } finally {
      embedTesting.value = false
    }
  }

  /** 切换服务商：预置预填官方地址与首个模型；custom 清空待填 */
  function onOCRProviderChange() {
    const info = currentOCRProvider.value
    if (!info) return
    ocrFormBaseUrl.value = info.id === 'custom' ? '' : (info.base_url || '')
    ocrFormModel.value = info.models.length > 0 ? info.models[0] : ''
  }

  function onRerankProviderChange() {
    const info = currentRerankProvider.value
    if (!info) return
    rerankFormBaseUrl.value = info.id === 'custom' ? '' : (info.base_url || '')
    rerankFormModel.value = info.models.length > 0 ? info.models[0] : ''
  }

  /** 从已存配置回填 OCR 表单（未配置时按服务商默认值预填） */
  function fillOCRFormFromItem() {
    const it = ocrItem.value
    ocrFormProvider.value = it?.provider || 'siliconflow'
    const info = ocrProviders.value.find(p => p.id === ocrFormProvider.value)
    ocrFormBaseUrl.value = it?.base_url || info?.base_url || ''
    ocrFormModel.value = it?.model || info?.models?.[0] || ''
    ocrFormApiKey.value = ''
  }

  /** 从已存配置回填重排表单（Top N 留空 = 使用默认值） */
  function fillRerankFormFromItem() {
    const it = rerankItem.value
    rerankFormEnabled.value = it?.enabled ?? false
    rerankFormProvider.value = it?.provider || 'siliconflow'
    const info = rerankProviders.value.find(p => p.id === rerankFormProvider.value)
    rerankFormBaseUrl.value = it?.base_url || info?.base_url || ''
    rerankFormModel.value = it?.model || info?.models?.[0] || ''
    rerankFormTopN.value = it?.top_n ? String(it.top_n) : ''
    rerankFormApiKey.value = ''
  }

  /** 切换添加类型：OCR/重排/嵌入为单条覆盖式配置，切类型时预拉配置避免网格空白 */
  async function switchAddType(kind: LLMAddType) {
    if (llmAddType.value === kind) return
    llmAddType.value = kind
    if (kind === 'ocr') await loadOCRSetting()
    else if (kind === 'rerank') await loadRerankSetting()
    else if (kind === 'embed_text' || kind === 'embed_vl') await loadEmbeddingSetting()
  }

  /** 弹窗1 选中服务商后按类型分发 */
  async function startSettingWizard(providerId: string) {
    if (llmAddType.value === 'ocr') await startOcrWizard(providerId)
    else if (llmAddType.value === 'rerank') await startRerankWizard(providerId)
    else if (llmAddType.value === 'embed_text') await startEmbedWizard('text', providerId)
    else if (llmAddType.value === 'embed_vl') await startEmbedWizard('vl', providerId)
    else startProviderWizard(providerId)
  }

  /** 打开 OCR 模型配置弹窗（新增/编辑统一入口；providerId 传入时定位到该服务商） */
  async function startOcrWizard(providerId = '') {
    showLLMAddModal.value = false
    await loadOCRSetting()
    fillOCRFormFromItem()
    if (providerId && providerId !== ocrFormProvider.value) {
      ocrFormProvider.value = providerId
      onOCRProviderChange()
    }
    ocrMsg.value = ''
    ocrWizardOpen.value = true
  }

  /** 打开重排模型配置弹窗（新增/编辑统一入口；providerId 传入时定位到该服务商） */
  async function startRerankWizard(providerId = '') {
    showLLMAddModal.value = false
    await loadRerankSetting()
    fillRerankFormFromItem()
    if (providerId && providerId !== rerankFormProvider.value) {
      rerankFormProvider.value = providerId
      onRerankProviderChange()
    }
    rerankMsg.value = ''
    rerankWizardOpen.value = true
  }

  function cancelOcrWizard() {
    ocrWizardOpen.value = false
  }

  function cancelRerankWizard() {
    rerankWizardOpen.value = false
  }

  /** OCR/重排弹窗返回服务商网格 */
  function backOcrToGrid() {
    ocrWizardOpen.value = false
    showLLMAddModal.value = true
  }

  function backRerankToGrid() {
    rerankWizardOpen.value = false
    showLLMAddModal.value = true
  }

  async function loadOCRSetting() {
    try {
      if (ocrProviders.value.length === 0) {
        ocrProviders.value = (await GetOCRProviders()) as unknown as OCRProviderInfo[]
      }
      ocrItem.value = ((await GetOCRSetting()) ?? null) as unknown as OCRSettingItem | null
    } catch (e) {
      console.error('加载 OCR 模型配置失败', e)
    }
  }

  async function loadRerankSetting() {
    try {
      if (rerankProviders.value.length === 0) {
        rerankProviders.value = (await GetRerankProviders()) as unknown as OCRProviderInfo[]
      }
      rerankItem.value = ((await GetRerankSetting()) ?? null) as unknown as RerankSettingItem | null
    } catch (e) {
      console.error('加载重排模型配置失败', e)
    }
  }

  /** 保存 OCR 配置（Key 留空 = 保留原值） */
  async function saveOCRSetting() {
    if (!ocrFormProvider.value) {
      ocrMsgOk.value = false
      ocrMsg.value = t('app.llmErrProviderRequired')
      return
    }
    // 未配置过 或 换了服务商（旧 Key 属于旧服务商）时必须填写新 Key；留空 = 保留原值
    if ((!ocrItem.value?.configured || ocrItem.value.provider !== ocrFormProvider.value) && !ocrFormApiKey.value.trim()) {
      ocrMsgOk.value = false
      ocrMsg.value = t('app.llmErrKeyRequired')
      return
    }
    if (ocrFormProvider.value === 'custom') {
      if (!ocrFormBaseUrl.value.trim()) {
        ocrMsgOk.value = false
        ocrMsg.value = t('app.llmErrBaseUrlRequired')
        return
      }
      if (!ocrFormModel.value.trim()) {
        ocrMsgOk.value = false
        ocrMsg.value = t('app.llmErrModelRequired')
        return
      }
    }
    ocrSaving.value = true
    ocrMsg.value = ''
    try {
      ocrItem.value = ((await SaveOCRSetting(
        ocrFormProvider.value,
        ocrFormApiKey.value.trim(),
        ocrFormBaseUrl.value.trim(),
        ocrFormModel.value.trim()
      )) ?? null) as unknown as OCRSettingItem | null
      fillOCRFormFromItem()
      ocrWizardOpen.value = false
      ocrMsgOk.value = true
      ocrMsg.value = t('app.llmSaveOk')
    } catch (e) {
      ocrMsgOk.value = false
      ocrMsg.value = e instanceof Error ? e.message : String(e)
    } finally {
      ocrSaving.value = false
    }
  }

  /** 保存重排配置（启用时才强制校验 Key/地址/模型） */
  async function saveRerankSetting() {
    if (!rerankFormProvider.value) {
      rerankMsgOk.value = false
      rerankMsg.value = t('app.llmErrProviderRequired')
      return
    }
    if (rerankFormEnabled.value) {
      // 未配置过 或 换了服务商（旧 Key 属于旧服务商）时必须填写新 Key；留空 = 保留原值
      if ((!rerankItem.value?.configured || rerankItem.value.provider !== rerankFormProvider.value) && !rerankFormApiKey.value.trim()) {
        rerankMsgOk.value = false
        rerankMsg.value = t('app.llmErrKeyRequired')
        return
      }
      if (rerankFormProvider.value === 'custom') {
        if (!rerankFormBaseUrl.value.trim()) {
          rerankMsgOk.value = false
          rerankMsg.value = t('app.llmErrBaseUrlRequired')
          return
        }
        if (!rerankFormModel.value.trim()) {
          rerankMsgOk.value = false
          rerankMsg.value = t('app.llmErrModelRequired')
          return
        }
      }
    }
    rerankSaving.value = true
    rerankMsg.value = ''
    try {
      rerankItem.value = ((await SaveRerankSetting(
        rerankFormEnabled.value,
        rerankFormProvider.value,
        rerankFormApiKey.value.trim(),
        rerankFormBaseUrl.value.trim(),
        rerankFormModel.value.trim(),
        positiveIntOrZero(rerankFormTopN.value)
      )) ?? null) as unknown as RerankSettingItem | null
      fillRerankFormFromItem()
      rerankWizardOpen.value = false
      rerankMsgOk.value = true
      rerankMsg.value = t('app.llmSaveOk')
    } catch (e) {
      rerankMsgOk.value = false
      rerankMsg.value = e instanceof Error ? e.message : String(e)
    } finally {
      rerankSaving.value = false
    }
  }

  /** 连通性测试：OCR 真实传图验证；表单留空处后端自动回退已存配置/服务商默认 */
  async function testOCRSetting() {
    ocrTesting.value = true
    ocrMsg.value = ''
    try {
      const res = (await TestOCRSetting(
        ocrFormProvider.value,
        ocrFormApiKey.value.trim(),
        ocrFormBaseUrl.value.trim(),
        ocrFormModel.value.trim()
      ) ?? {}) as { ok?: boolean; latency_ms?: number; reply?: string; error?: string }
      if (res.ok) {
        ocrMsgOk.value = true
        ocrMsg.value = t('app.ocrTestOk', { latency: String(res.latency_ms ?? '-'), reply: res.reply || '' })
      } else {
        ocrMsgOk.value = false
        ocrMsg.value = t('app.llmTestFail', { error: res.error || '-' })
      }
    } catch (e) {
      ocrMsgOk.value = false
      ocrMsg.value = e instanceof Error ? e.message : String(e)
    } finally {
      ocrTesting.value = false
    }
  }

  /** 连通性测试：重排走 /rerank 协议验证 */
  async function testRerankSetting() {
    rerankTesting.value = true
    rerankMsg.value = ''
    try {
      const res = (await TestRerankSetting(
        rerankFormProvider.value,
        rerankFormApiKey.value.trim(),
        rerankFormBaseUrl.value.trim(),
        rerankFormModel.value.trim()
      ) ?? {}) as { ok?: boolean; latency_ms?: number; reply?: string; error?: string }
      if (res.ok) {
        rerankMsgOk.value = true
        rerankMsg.value = t('app.llmTestOk', { latency: String(res.latency_ms ?? '-'), reply: res.reply || '' })
      } else {
        rerankMsgOk.value = false
        rerankMsg.value = t('app.llmTestFail', { error: res.error || '-' })
      }
    } catch (e) {
      rerankMsgOk.value = false
      rerankMsg.value = e instanceof Error ? e.message : String(e)
    } finally {
      rerankTesting.value = false
    }
  }

  return {
    // 大模型（对话）配置
    llmProviders, llmItems, llmEditing,
    llmFormId, llmFormName, llmFormProvider, llmFormApiKey, llmFormBaseUrl, llmFormModel, llmManualModel,
    llmFormCtxInput, llmFormCtxOutput, llmFormToolRounds, llmFormVision, llmFormThinking,
    llmFormTemperature, llmFormTopP, llmFormTopK,
    llmSaving, llmTesting, llmMsg, llmMsgOk, autoFailoverLLM,
    showLLMAddModal, llmWizardOpen, llmAddType, ocrWizardOpen, rerankWizardOpen, llmKeyVisible, llmAdvOpen,
    llmProviderKeyUrls, ctxInputPresets, ctxOutputPresets,
    llmProviderList, llmModels, llmModelOptions,
    llmProviderColor, llmProviderGlyph, openLLMKeyUrl, settingKeyUrl, openSettingKeyUrl, ctxChipActive,
    loadLLMSettings,
    startAddLLM, startProviderWizard, startCustomWizard, backToProviderGrid, resetLLMForm,
    startEditLLM, cancelLLMEdit, onLLMProviderChange, onLLMModelSelect,
    llmModelPlaceholder, llmNamePlaceholder, llmBaseUrlPlaceholder,
    saveLLMSettings, setDefaultLLM, deleteLLMItem, testLLMSettings,
    onAutoFailoverChange,
    switchAddType, startSettingWizard,
    // OCR 配置
    ocrProviders, ocrItem, ocrFormProvider, ocrFormApiKey, ocrFormBaseUrl, ocrFormModel,
    ocrSaving, ocrTesting, ocrMsg, ocrMsgOk,
    currentOCRProvider, ocrModels, ocrModelOptions,
    onOCRProviderChange, startOcrWizard, cancelOcrWizard, backOcrToGrid,
    loadOCRSetting, saveOCRSetting, testOCRSetting,
    // 重排配置
    rerankProviders, rerankItem, rerankFormEnabled, rerankFormProvider, rerankFormApiKey, rerankFormBaseUrl,
    rerankFormModel, rerankFormTopN, rerankSaving, rerankTesting, rerankMsg, rerankMsgOk,
    currentRerankProvider, rerankModels, rerankModelOptions,
    onRerankProviderChange, startRerankWizard, cancelRerankWizard, backRerankToGrid,
    loadRerankSetting, saveRerankSetting, testRerankSetting,
    // 嵌入配置（文本/多模态）
    embeddingProviders, textEmbeddingItem, vlEmbeddingItem,
    embedWizardOpen, embedWizardKind, embedFormProvider, embedFormApiKey, embedFormBaseUrl, embedFormModel,
    embedSaving, embedTesting, embedMsg, embedMsgOk,
    currentEmbedItem, currentEmbedProvider, embedModels, embedModelOptions,
    onEmbedProviderChange, startEmbedWizard, cancelEmbedWizard, backEmbedToGrid,
    loadEmbeddingSetting, saveEmbeddingSetting, testEmbeddingSetting
  }
}
