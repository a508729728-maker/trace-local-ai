/**
 * vector 域模块级单例状态底座。
 *
 * 所有 ref 在模块顶层创建一次（跨组件/跨页签共享同一份状态），
 * 域 composable 只引用本模块导出的引用，禁止在入口函数内新建 ref。
 * 同时提供无 i18n 依赖的纯工具函数与本地缓存读写。
 */
import { computed, ref, type Ref } from 'vue'

/** 文本向量模式类型 */
export type TextVectorMode = 'local' | 'light' | 'online' | 'custom'
/** 图片向量模式类型 */
export type ImageVectorMode = 'none' | 'clip' | 'image_online'

/** 插件状态载荷（用于本地缓存） */
export interface PluginStatusPayload {
  has_api_key?: boolean
  masked_api_key?: string
  has_custom_api_key?: boolean
  masked_custom_api_key?: string
  has_image_online_api_key?: boolean
  masked_image_online_key?: string
  mode?: string
  image_mode?: string
}

/** 通知消息类型 */
export type NotifModule = 'text_vector' | 'image_vector' | 'multimodal' | 'chat' | 'rerank' | 'global'
export type NotifType = 'success' | 'error' | 'warning' | 'info'

export interface Notification {
  id: number
  module: NotifModule
  message: string
  type: NotifType
  autoDismissOnReady?: boolean  // 插件启动成功后自动销毁
  permanent?: boolean           // 不自动消失，需手动关闭
}

/** 模式切换同构骨架：switchTextMode / switchImageMode 共用（参数化差异字段） */
export interface ModeSwitchSpec<M extends string> {
  switching: Ref<boolean>
  statusKey: 'text_vector' | 'image_vector'
  paramKey: 'mode' | 'image_mode'
  responseKey: 'mode' | 'image_mode'
  current: Ref<M>
  successKey: string
  successLabel: (mode: M) => string
  buildParams: (mode: M) => Record<string, string>
}

/** 配置保存同构骨架：saveOnlineKey / saveCustomConfig / saveImageOnlineConfig 共用 */
export interface SaveConfigSpec<M extends string> {
  switching: Ref<boolean>
  statusKey: 'text_vector' | 'image_vector'
  responseKey: 'mode' | 'image_mode'
  current: Ref<M>
  successKey: string
  onSaved: () => void
  buildParams: () => Record<string, string>
}

// ====== 模块级单例状态 ======

export const activeTab = ref<'text_vector' | 'image_vector' | 'multimodal' | 'chat' | 'rerank'>('text_vector')

/** 当前文本向量模式 */
export const currentTextMode = ref<TextVectorMode>('light')
/** 当前图片向量模式 */
export const currentImageMode = ref<ImageVectorMode>('none')
/** 文本模式切换中（仅阻止文本模式的并发切换） */
export const textModeSwitching = ref(false)
/** 图片模式切换中（仅阻止图片模式的并发切换） */
export const imageModeSwitching = ref(false)
export const pluginEnabled = ref(false)
// 管理器生命周期状态（unloaded/loaded/running/error）：插件钩子上报的 enabled
// 只代表「配置已启用」，loaded 未启动时也可能为 true，不能据此显示「运行中」
export const pluginManagerState = ref<string>('unloaded')
/** 运行中锁配置（智能工坊生命周期约束）：插件 StateRunning 期间所有写配置操作锁定，
 * 停止插件 → 修改配置 → 重新启动后新配置生效；模型下载/导入等只读+资产操作不受限 */
export const configLocked = computed(() => pluginManagerState.value === 'running')
export const restartingPlugin = ref(false)
export const showPrivacyWarning = ref(false)
/** 隐私确认弹窗待确认的模式类型 */
export const pendingMode = ref<{ type: 'text' | 'image'; value: TextVectorMode | ImageVectorMode }>({ type: 'text', value: 'light' })
export const autoRecovering = ref(false)

// —— 存储故障守卫（v0.2.19）：Qdrant 中途停止/报错 → 后端挂起业务，前端弹出确认框由用户决策 ——
/** 存储不可用挂起中（后端 store_unavailable） */
export const storeUnavailable = ref(false)
/** 挂起原因（展示给用户） */
export const storeUnavailableReason = ref('')
/** 当前向量存储类型（qdrant/lance/local） */
export const storeType = ref('')
/** 存储决策处理中（防重复点击） */
export const storeResolving = ref(false)
/** 用户点过「暂不处理」后本轮挂起不再弹框；故障解除后重新武装 */
export const storeDialogDismissed = ref(false)
/** 后端下发的错误码（30109 ErrVectorStoreUnavailable），用于取结构化提示 */
export const storeUnavailableCode = ref(0)

export const apiKey = ref('')
export const apiKeySaved = ref(false)
export const hasApiKeyConfigured = ref(false)
export const maskedApiKeyDisplay = ref('')  // 脱敏 Key 展示标签（不填入输入框）
export const customApiUrl = ref('')
export const customApiKey = ref('')
export const customConfigSaved = ref(false)
export const hasCustomKeyConfigured = ref(false)
export const maskedCustomKeyDisplay = ref('')
export const imageOnlineApiUrl = ref('')
export const imageOnlineApiKey = ref('')
export const imageOnlineModel = ref('')
export const imageOnlineConfigSaved = ref(false)
export const hasImageOnlineKeyConfigured = ref(false)
export const maskedImageOnlineKeyDisplay = ref('')
export const modelDownloaded = ref(false)
export const modelDownloading = ref(false)
/** 当前下载类型：'bge' | 'clip' | '' */
export const downloadType = ref('')
export const modelSizeMB = ref(0)
export const algorithm = ref('')
export const downloadPercent = ref(0)
export const downloadTotal = ref(0)
export const downloadReceived = ref(0)
export const dlError = ref('')

/** 图片模型（CLIP）独立下载进度 */
export const imageDownloadPercent = ref(0)
export const imageDownloadTotal = ref(0)
export const imageDownloadReceived = ref(0)
export const imageDlError = ref('')
export const clipModelDownloading = ref(false)

export const downloadSpeed = ref('')

export const cgoEnabled = ref(true)

export const indexCount = ref(0)
export const indexRebuilding = ref(false)

/**
 * 向量存储模式（vector_store 配置键：local/lance/qdrant）。
 * 未显式配置时为 ''（插件按运行时就绪状态推导 lance|local），
 * 索引规模提示仅在非 qdrant 存储下展示。
 */
export const vectorStoreMode = ref('')

/** 索引构建节奏参数（vector_config.json 可配置，调整无需重编译插件） */
export const buildParamFlush = ref(100)         // 每 N 文件落盘一次
export const buildParamBatch = ref(1000)        // LanceDB 单批写入条数
export const buildParamOptimize = ref(3000)     // ANN 增量优化触发阈值
export const buildParamsLoading = ref(false)
export const buildParamsSaving = ref(false)
export const buildParamsStatus = ref('')

/**
 * 冷热分离开关（默认关闭）：
 * - hotColdEnabled：LanceDB 双表（热表常驻 + 冷表懒打开），需 ≥3 万文件且系统空闲才迁移
 * - heatEnabled：主程序侧文件热度（曝光/打开累计），产出热清单供双表迁移使用
 */
export const hotColdEnabled = ref(false)
export const hotColdSupported = ref(true) // 非 LanceDB 存储（qdrant）无冷热双表概念，前端置灰
export const hotColdLoading = ref(false)
export const hotColdSaving = ref(false)
export const hotColdStatus = ref('')
export const heatEnabled = ref(false)
export const heatSaving = ref(false)
export const heatStatus = ref('')

/** v3.0 闲忙感知调度档位（🟢 空闲加速 / 🟡 轻度使用 / 🔴 让出资源） */
export const schedulerState = ref('idle')
export const schedulerReason = ref('')

/** 向量化/索引构建状态（get_status 的 vector_status：idle/initializing/building/merging/completed/failed） */
export const vectorStatus = ref('idle')

/**
 * 单文件索引进度事件（P0 §3.6：主程序转发 TopicIndexProgress = 'index:progress'）。
 * 仅用于「阶段文案 + 第 k/n 片 + 百分比」实时展示；
 * 事件丢失/掉线时由 GetIndexStatus 轮询兜底，故允许为空。
 */
export interface IndexProgressPayload {
  file_id: string
  path: string
  stage: 'queued' | 'probing' | 'extracting' | 'indexing' | 'done' | 'partial' | 'failed'
  page_current: number
  page_total: number
  percent: number
  message: string
  source: string
  at: number
}

/** 最近一条单文件索引进度（null = 尚无事件） */
export const indexProgress = ref<IndexProgressPayload | null>(null)

export const imageIndexCount = ref(0)
export const imageIndexRebuilding = ref(false)
export const clipModelDownloaded = ref(false)
export const clipModelSizeMB = ref(0)

// —— EG2 多模态（P0：仅配置读写 + 状态占位；模型下载/推理在 P1 实现）——
/** multimodal_mode：off | eg2（与 mode/image_mode 完全隔离，见方案 §2.2） */
export const multimodalMode = ref('off')
export const eg2Enabled = ref(false)
export const eg2Precision = ref('int8')
export const eg2Modalities = ref<string[]>(['text'])
export const eg2Dim = ref(512)
export const eg2Ready = ref(false)
export const eg2Saving = ref(false)
export const eg2Status = ref('')
export const eg2Downloaded = ref(false)
export const eg2Downloading = ref(false)
export const eg2DownloadPercent = ref(0)
export const eg2DlFileIndex = ref(0)
export const eg2DlFileTotal = ref(0)
export const eg2DlError = ref('')
/**
 * EG2 下载完成后的加载/校验阶段（ONNX session + vision 塔校验）。
 * 此时模型文件已齐但还不能用，UI 必须显示「准备中」而不是「已就绪」。
 */
export const eg2Loading = ref(false)
/**
 * 整体进度（文件数权重，0~100）：多文件矩阵下单文件百分比会反复归零，
 * 进度条必须用这条单调递增的值，否则用户会以为"卡住/重来"。
 */
export const eg2DlOverallPercent = ref(0)
/** 本轮已完成文件数（含已存在跳过） */
export const eg2DlDoneFiles = ref(0)
/** 已完成文件累计字节 */
export const eg2DlBytesDone = ref(0)
/** 已完成字节 + 当前文件声明体积（未知时等于已完成字节） */
export const eg2DlBytesTotal = ref(0)
/** 本轮需实际下载的文件数（不含已存在，用于"只补缺失文件"提示） */
export const eg2DlPendingFiles = ref(0)
/**
 * 插件端聚合状态（v0.3.48 get_status.eg2_state）：插件统一判定后的 UI 状态机唯一真源，
 * 取值 not_downloaded/downloading/loading/downloaded/ready/error。
 * 空串表示旧版插件未下发该字段，前端退回本地兜底推导（含 off 短路契约）。
 */
export const eg2BackendState = ref('')
/** EG2 本地导入进行中（大权重复制可能耗时，独立于下载态） */
export const eg2Importing = ref(false)
/**
 * EG2 配置脏标记：用户已改动但尚未保存成功。
 * 置位期间状态轮询不回填 multimodal_mode / 精度 / 模态 / 维度，
 * 否则每 2~3 秒用后端旧值覆盖本地选择，表现为「勾选后自动取消回退」。
 */
export const eg2Dirty = ref(false)

export const scanStatus = ref('')    // idle, scanning, found_bge, found_clip, found_both, not_found
export const scanMessage = ref('')   // 扫描提示文字
export const scanRunning = ref(false)

export const healthPort = ref(0)
export const httpStatusAvailable = ref(false)

// ====== 本地缓存：切换 Tab 时不丢失 API Key 状态 ======
const CACHE_KEY = 'vector_plugin_config_cache'

// ====== 纯工具函数（无 i18n 依赖，模块作用域）======

export function fetchWithTimeout(url: string, timeout: number): Promise<Response> {
  return new Promise((resolve, reject) => {
    const controller = new AbortController()
    const timeoutId = setTimeout(() => {
      controller.abort()
      reject(new Error('fetch timeout'))
    }, timeout)
    fetch(url, { signal: controller.signal })
      .then((response) => {
        clearTimeout(timeoutId)
        resolve(response)
      })
      .catch((error) => {
        clearTimeout(timeoutId)
        reject(error)
      })
  })
}

export function withTimeout<T>(promise: Promise<T>, timeout: number): Promise<T> {
  return Promise.race([
    promise,
    new Promise<T>((_, reject) => setTimeout(() => reject(new Error('timeout')), timeout))
  ])
}

/** 判断错误是否属于「插件通信未就绪」（钩子未注册 / 进程未启动） */
export function isCommNotReadyError(msg?: string): boolean {
  return !!msg && (msg.includes('hook not found') || msg.includes('not been started') || msg.includes('plugin not running'))
}

// ====== 本地缓存读写 ======

export function saveToCache(data: PluginStatusPayload) {
  try {
    const cache = {
      has_api_key: data.has_api_key === true,
      masked_api_key: data.masked_api_key || '',
      has_custom_api_key: data.has_custom_api_key === true,
      masked_custom_api_key: data.masked_custom_api_key || '',
      has_image_online_api_key: data.has_image_online_api_key === true,
      masked_image_online_key: data.masked_image_online_key || '',
      mode: data.mode || '',
      image_mode: data.image_mode || '',
      timestamp: Date.now(),
    }
    localStorage.setItem(CACHE_KEY, JSON.stringify(cache))
  } catch (e) {
    // localStorage 不可用时静默忽略
  }
}

export function restoreFromCache() {
  try {
    const cached = localStorage.getItem(CACHE_KEY)
    if (!cached) return
    const data = JSON.parse(cached)
    // 缓存有效期 24 小时
    if (Date.now() - data.timestamp > 24 * 60 * 60 * 1000) {
      localStorage.removeItem(CACHE_KEY)
      return
    }
    // 仅填充后端尚未返回的字段（避免覆盖后端有效数据）
    if (data.has_api_key && !hasApiKeyConfigured.value) {
      hasApiKeyConfigured.value = true
      maskedApiKeyDisplay.value = data.masked_api_key
      apiKeySaved.value = true
      apiKey.value = data.masked_api_key
    }
    if (data.has_custom_api_key && !hasCustomKeyConfigured.value) {
      hasCustomKeyConfigured.value = true
      maskedCustomKeyDisplay.value = data.masked_custom_api_key
      customConfigSaved.value = true
      customApiKey.value = data.masked_custom_api_key
    }
    if (data.has_image_online_api_key && !hasImageOnlineKeyConfigured.value) {
      hasImageOnlineKeyConfigured.value = true
      maskedImageOnlineKeyDisplay.value = data.masked_image_online_key
      imageOnlineConfigSaved.value = true
      imageOnlineApiKey.value = data.masked_image_online_key
    }
  } catch (e) {
    // 缓存损坏时静默忽略
  }
}
