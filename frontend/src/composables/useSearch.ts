/**
 * useSearch - 搜索页「大脑」（逻辑层，纯数据与状态，不含任何 UI）。
 *
 * 单一职责：封装搜索状态机的全部非 UI 逻辑 ——
 *   防抖（300ms / immediate 0ms）、看门狗（5s 预算 + 1.5s 余量）、
 *   智能分流（意图判定 → AI 可用性预检 → 直通 AI / 本地兜底）、
 *   f3/f4/f5 结果增补事件合并、分页、历史、索引状态轮询、
 *   文件动作（打开/复制/预览/右键菜单）、以图搜图。
 *
 * 依赖倒置（DIP）：
 *   - 后端访问一律经 services/searchGateway（不直接 import wailsjs）；
 *   - AI 会话经 options.ai 桥接注入（不 import useAIConversation 单例），
 *     会话仍由视图层创建并与 AIChatPanel 共享同一份状态。
 *
 * 输入：query（v-model）、options.ai（会话桥）、初始查询/图片路径（响应式）。
 * 输出：state 切片（results/pluginItems/loading/errorMessage/...）
 *      + actions 切片（handleSearchSubmit/handleSearch/goToPage/...）。
 */

import { ref, computed, watch, onMounted, onUnmounted, inject, type Ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  searchGateway,
  type FileResult,
  type MediaCard,
  type MediaSearchResult,
  type PluginItem,
  type SearchCategory,
  type SearchEventAction,
  type ResultsAugmentPayload,
} from '../services/searchGateway'
import { classifyIntent, shouldRouteToAI, type SearchIntent } from '../services/intentService'
import { searchImageByImage, type ImageSearchHit } from '../services/knowledgeBaseService'
// 迟到语义/知识库增补只追加尾部，不做前端重排（G3：未参与后端 RRF，分数不可比）。
import { usePreview } from './usePreview'

/** 知识库迟到回填的相关性下限（病灶A前端兜底）：与后端 knowledgeAugmentMinScore 对齐 */
const KB_AUGMENT_MIN_SCORE = 0.7
import type { AIMessage } from './useAIConversation'

/** 搜索页对 AI 会话的最小依赖面（ISP：只要用得到的，不拖整个会话） */
export interface SearchAIBridge {
  messages: Ref<AIMessage[]>
  analyzing: Ref<boolean>
  /** AI 失败信号：每次流式错误自增，驱动本地搜索兜底 */
  errorSignal: Ref<number>
  selectedKBID: Ref<string>
  send: (text: string) => Promise<void>
  cancelAnswer: () => void
}

export interface UseSearchOptions {
  ai: SearchAIBridge
  /** 首页/Nova 带入的初始查询（响应式，随 props 变化） */
  initialQuery?: Ref<string | undefined>
  /** 首页以图搜图带入的图片路径（响应式） */
  initialImagePath?: Ref<string | undefined>
  /** 页面跳转回调（返回首页 / 打开 AI 配置页） */
  onNavigate?: (target: 'home' | 'config') => void
  /** 打开知识库文档（知识库搜索结果点击） */
  onOpenKnowledge?: (payload: { kbId: string; docId: string }) => void
}

export function useSearch(options: UseSearchOptions) {
  const { ai } = options
  const { t } = useI18n()

  /**
   * 语义降级文案分级：后端 hybrid_info 形如「关键词搜索（语义降级: <英文原因>）」，
   * 原样透传会把 busy（建索引中，正常状态）与故障（熔断/插件挂掉）混为一谈，
   * 用户看到的就是"语义检索老是暂不可用"。busy 归因为构建中、稍候自愈；
   * 其余归为暂不可用。非降级信息（混合搜索等）原样返回。
   */
  function formatHybridInfo(raw: string): string {
    if (!raw || !raw.includes('语义降级')) return raw
    const reason = raw.match(/语义降级:\s*(.+)$/)?.[1] ?? ''
    if (/busy|building index|building|索引/i.test(reason)) return t('search.semanticDegradedBusy')
    return t('search.semanticDegradedFault')
  }

  /**
   * 状态覆盖：列表里已经出现 from=semantic 的结果时，顶部不能继续显示
   * 「语义检索暂不可用 / 进行中」。hybrid_info 是检索开始时的快照，语义通道
   * 晚于宽限期完成（异步回填）时会与列表自相矛盾——卡片标着语义，顶部说不可用。
   */
  function reconcileHybridInfo(info: string, files: FileResult[]): string {
    if (!info) return info
    return files.some(f => f.from === 'semantic') ? t('search.semanticBackfilled') : info
  }

  const onSearchComplete = inject<
    (payload: { query: string; files: Array<{ path: string; name: string; from?: string }> }) => void
  >('onSearchComplete', () => {})

  const query = ref('')

  /** 当前查询的意图（智能分流结果）；url/path 不触发 AI，ai/question 自动展开 AI */
  const currentIntent = ref<SearchIntent>('unknown')
  /** 用户已主动点过兜底横幅（或已展开 AI），不再重复提示 */
  const aiFallbackDismissed = ref(false)
  /** 后端判定 AI 意图（intent=ai/question）：结果区让位 AI 面板，绝不渲染「未找到文件」空状态 */
  const aiRouted = ref(false)
  /** 用户主动固定面板展开（一键总结 / stack 细条「展开」按钮）；发起新搜索时重置 */
  const aiManualPin = ref(false)
  /**
   * 布局流转唯一驱动源（语义化对齐需求文档的 isIntentChat）：
   * 优先级 aiManualPin（用户主动）> aiAnalyzing（流式进行中，防回答被藏）> aiRouted（本轮意图路由）。
   * 布局层只读此 computed；面板不得私存 collapsed 状态，手动操作一律经 aiManualPin 表达。
   */
  const isIntentChat = computed(() => aiRouted.value || ai.analyzing.value || aiManualPin.value)
  /** 强制本地搜索（大模型不可用时兜底）：携带 trace_id 让后端跳过 AI 意图直通，走关键词+语义 */
  const forceLocalSearch = ref(false)
  /** 大模型不可用、已降级为本地搜索的提示文案（空 = 不展示） */
  const aiFallbackNotice = ref('')
  /**
   * AI 开关（用户可开/关，持久化 localStorage，key: search.aiEnabled）。
   * 关闭后所有意图直接本地混合搜索（后端 forceLocal 跳过 AI 意图直通），
   * 显式「问 AI」入口与兜底横幅同步隐藏/预检。
   */
  const AI_ENABLED_KEY = 'search.aiEnabled'
  const aiEnabled = ref(localStorage.getItem(AI_ENABLED_KEY) !== '0')
  /** 设置 AI 开关并持久化 */
  function setAIEnabled(v: boolean) {
    aiEnabled.value = v
    localStorage.setItem(AI_ENABLED_KEY, v ? '1' : '0')
  }

  // ===== 主程序媒体检索（与文件搜索并行，独立 loading / 降级，不污染主结果） =====
  /** 单次媒体检索展示上限（后端上限 100） */
  const MEDIA_RESULT_LIMIT = 40
  /** 多模态物理隔离：查询超过该字数视为长文本检索意图，不触发媒体通道 */
  const MEDIA_QUERY_MAX_CHARS = 20
  const mediaItems = ref<MediaCard[]>([])
  const mediaTotal = ref(0)
  const mediaDegraded = ref(false)
  const mediaInfo = ref('')
  const mediaLoading = ref(false)
  /** 请求序号：新搜索/改词后旧响应直接丢弃，避免媒体区闪回旧图 */
  let mediaSeq = 0

  /** 本地 0 条结果 + 普通搜索意图 → 结果区顶部展示「让 AI 帮您回答」横幅 */
  const showAIFallbackBanner = computed(() =>
    aiEnabled.value &&
    searched.value &&
    !loading.value &&
    !aiRouted.value &&
    currentIntent.value === 'unknown' &&
    results.value.length === 0 &&
    pluginItems.value.length === 0 &&
    mediaItems.value.length === 0 &&
    !aiFallbackDismissed.value &&
    ai.messages.value.length === 0 &&
    !ai.analyzing.value
  )

  /**
   * 大模型可用性探测（读插件自检状态，毫秒级）。
   * 返回三态：ok=可用 / idle=未配置 / failed=连接失败；
   * 插件未启动、超时、解析异常一律放行 ok，避免预检本身成为锁死 AI 入口的新故障点。
   */
  type AIProbeStatus = 'ok' | 'idle' | 'failed'
  /** 冷启动 transient idle 只重试一次，避免每次长句搜索都多等一轮 */
  let idleProbeRetried = false
  async function probeAIStatus(): Promise<AIProbeStatus> {
    // 已选知识库：走知识库问答链路，不受主大模型配置影响
    if (ai.selectedKBID.value) return 'ok'
    let status = await probeAIStatusOnce()
    // 启动早期 vector 插件配置/自检尚未就绪时会短暂返回 idle，若直接当「未配置」降级，
    // 长句就永远不自动拉起 AI（手动再点一次却能成功）。此处延迟重试一次消掉这个时间窗。
    if (status === 'idle' && !idleProbeRetried) {
      idleProbeRetried = true
      await new Promise(resolve => setTimeout(resolve, 600))
      status = await probeAIStatusOnce()
    }
    return status
  }

  /** 单次大模型可用性探测（800ms 超时按可用放行） */
  async function probeAIStatusOnce(): Promise<AIProbeStatus> {
    const probe = (async (): Promise<AIProbeStatus> => {
      // AI 对话实际由智能工坊插件代理大模型，自检状态才是权威信号
      // （vector.llm_health：idle=未配置 / failed=连接失败 / ok / checking）
      const raw = await searchGateway.triggerVectorLLMHealth()
      const health = JSON.parse(raw) as { code?: number; status?: string }
      if (health?.code === 0 && health.status === 'idle') return 'idle'
      if (health?.code === 0 && health.status === 'failed') return 'failed'
      // ok / checking / 结构异常一律放行：只拦有明确不可用证据的场景
      return 'ok'
    })()
    // 预检超时（插件未启动/桥接卡顿）按「可用」放行：
    // 兜底不能反过来成为阻塞搜索、锁死 AI 入口的新故障点
    return await Promise.race([
      probe.catch(() => 'ok' as AIProbeStatus),
      new Promise<AIProbeStatus>(resolve => setTimeout(() => resolve('ok'), 800)),
    ])
  }

  /** 显式「问 AI」入口统一预检兜底：未配置/连接失败时区分提醒并本地混合搜索；question 缺省取当前搜索词 */
  async function askAIWithPreflight(question?: string) {
    const q = (question ?? query.value).trim()
    if (!q) return
    const status = await probeAIStatus()
    if (status !== 'ok') {
      markAIFallback(status)
      handleSearch(true)
      return
    }
    aiFallbackDismissed.value = true
    void ai.send(q)
  }

  /** 显式「问 AI」按钮：跳过意图判定，强制交给 AI 助手；未配置/不可用时提醒 + 本地兜底 */
  const handleAskAI = askAIWithPreflight

  /** 本地无结果横幅：用户确认后才调起 AI（未配置/不可用时提醒 + 本地兜底） */
  const handleAIFallbackAsk = askAIWithPreflight

  /** 一键总结：置 pin 展开面板，把搜索词 + 前 20 条结果清单交给 AI 总结（统一预检兜底） */
  async function summarizeResults() {
    const lines = results.value.slice(0, 20).map((r, i) => `${i + 1}. ${r.name} — ${r.path}`)
    aiManualPin.value = true
    await askAIWithPreflight(
      `请总结以下 ${lines.length} 个搜索结果（搜索词："${query.value.trim()}"）：\n${lines.join('\n')}`
    )
  }

  /** 标记本次查询为大模型不可用兜底：强制本地搜索 + 顶部提示（idle=未配置 / failed=连接失败，区分文案） */
  function markAIFallback(status: AIProbeStatus = 'failed') {
    forceLocalSearch.value = true
    // AI 不可用兜底时解除手动 pin：面板无会话内容，不得空展开占位
    aiManualPin.value = false
    aiFallbackNotice.value = status === 'idle'
      ? t('search.aiNotConfiguredFallback')
      : t('search.aiUnavailableFallback')
  }

  /** 是否强制走本地搜索：兜底标记 或 用户关闭了 AI 开关 */
  const localOnly = computed(() => forceLocalSearch.value || !aiEnabled.value)

  const results = ref<FileResult[]>([])
  // 插件聚合结果（网址导航等 SearchProvider 插件返回，后端 500ms 超时兜底，为空即纯文件结果）
  const pluginItems = ref<PluginItem[]>([])
  // 结果分类：综合 / 文件 / 网址（仅当存在插件结果时显示分类栏）
  const activeCategory = ref<SearchCategory>('all')
  // favicon 加载失败的条目（回退地球图标）
  const failedIcons = ref<Set<string>>(new Set())
  const history = ref<string[]>([])
  const loading = ref(false)
  const searched = ref(false)
  const total = ref(0)
  // 文件通道命中总数（后端 file_count，缺省回落 total）
  const fileCount = ref(0)
  // 总数是否为估算值（混合检索只持有候选池，无法全库精确计数）
  const totalIsEstimate = ref(false)
  const sortBy = ref('relevance')
  // v2.0：搜索超时钳制为 5s（桌面端搜索体感极限 3~5s），后端 ctx cancel 同步有界化
  const timeout = ref(5)
  const isTimeout = ref(false)
  const errorMessage = ref('')
  const hybridInfo = ref('')
  const searchEnabled = ref(false)
  const indexStatus = ref<Awaited<ReturnType<typeof searchGateway.getIndexStatus>> | null>(null)
  const loadError = ref('')
  const searchTime = ref(0)
  const initializing = ref(true)
  let checkFailCount = 0

  const currentPage = ref(1)
  const pageSize = ref(20)
  const totalPages = computed(() => Math.ceil(total.value / pageSize.value))

  const visiblePages = computed(() => {
    const pages: number[] = []
    const maxVisible = 5
    let start = Math.max(1, currentPage.value - Math.floor(maxVisible / 2))
    let end = Math.min(totalPages.value, start + maxVisible - 1)

    if (end - start < maxVisible - 1) {
      start = Math.max(1, end - maxVisible + 1)
    }

    for (let i = start; i <= end; i++) {
      pages.push(i)
    }
    return pages
  })

  // 网址类插件结果（当前仅网址导航插件提供；后续笔记/剪贴板按 type 扩展分组）
  const urlItems = computed(() => pluginItems.value.filter(i => i.type === 'url'))
  // 笔记类插件结果（桌面笔记插件提供，Payload 为笔记 ID，点击唤起插件窗口定位）
  const noteItems = computed(() => pluginItems.value.filter(i => i.type === 'note'))
  // 知识库类结果（智能工坊 RAG 异步补充，Payload 为「知识库ID|文档ID」，点击打开知识库页面查看）
  const knowledgeItems = computed(() => pluginItems.value.filter(i => i.type === 'knowledge'))
  // 结果总数 = 文件命中 + 媒体命中 + 插件条目。
  // 口径统一（实测头部"1条结果"与 Tab"文件0/媒体7"打架）：头部必须与各 Tab
  // 计数同口径，分页仍只按文件数计算（媒体/插件通道独立分页）。
  const displayResultCount = computed(() => total.value + mediaTotal.value + pluginItems.value.length)
  // 综合/网址 tab 下展示网址区
  const showUrlSection = computed(() =>
    (activeCategory.value === 'all' || activeCategory.value === 'url') && urlItems.value.length > 0
  )
  // 综合/笔记 tab 下展示笔记区
  const showNoteSection = computed(() =>
    (activeCategory.value === 'all' || activeCategory.value === 'note') && noteItems.value.length > 0
  )
  // 综合/知识库 tab 下展示知识库区
  const showKnowledgeSection = computed(() =>
    (activeCategory.value === 'all' || activeCategory.value === 'knowledge') && knowledgeItems.value.length > 0
  )
  // 综合/文件 tab 下展示文件列表与分页（纯网址/纯笔记结果时整体隐藏）
  const showFileSection = computed(() => activeCategory.value === 'all' || activeCategory.value === 'file')

  let searchController: AbortController | null = null
  let debounceTimer: ReturnType<typeof setTimeout> | null = null
  let pollInterval: ReturnType<typeof setInterval> | null = null

  // ===== 一期：普通/语义搜索隐式反馈（文件级轻量重排） =====
  /** 只统计前 10 名（与后端 feedback.implicitFrontRank 口径一致） */
  const IMPLICIT_MAX_RANK = 10
  /** 秒关阈值兜底：配置未就绪时按 3000ms 判定 */
  const QUICK_CLOSE_FALLBACK_MS = 3000
  const quickCloseMs = ref(QUICK_CLOSE_FALLBACK_MS)
  /** 上一轮真正执行过的查询（改写检测，只在真正发起搜索时更新） */
  let lastExecutedQuery = ''
  /** 已打开但尚未结算的条目（窗口聚焦或下一次操作时判定 dwell / quick_close） */
  let pendingOpen: { fileKey: string; rank: number; query: string; openedAt: number } | null = null

  /** 结果条目的展示名次（1 起；未命中或超出前 10 → 0 表示不采集） */
  const rankOfPath = (path: string): number => {
    const idx = results.value.findIndex(f => f.path === path)
    if (idx < 0) return 0
    const rank = (currentPage.value - 1) * pageSize.value + idx + 1
    return rank <= IMPLICIT_MAX_RANK ? rank : 0
  }

  /** 上报一条隐式事件：只在前 10 名且拿到 file_key 时发送，失败静默不打扰用户 */
  const recordImplicit = (action: SearchEventAction, file: FileResult, rank: number) => {
    // 事件归属于「产出当前展示结果的查询」，避免用户正在编辑输入框时把事件记到新 query 上
    const q = lastExecutedQuery
    const fileKey = file?.file_key || ''
    if (!q || !fileKey || rank < 1 || rank > IMPLICIT_MAX_RANK) return
    void searchGateway.recordSearchEvent({ query: q, action, fileKey, rank }).catch(err => {
      console.debug('[search-event] 记录失败:', err)
    })
  }

  /**
   * 结算「打开后是否秒关」：桌面端无法感知外部程序关闭，
   * 以窗口重新获得焦点/下一次操作为结算点——阈值内返回视为秒关（负），否则视为有效停留（正）。
   */
  const resolvePendingOpen = () => {
    if (!pendingOpen) return
    const p = pendingOpen
    pendingOpen = null
    const action: SearchEventAction = Date.now() - p.openedAt < quickCloseMs.value ? 'quick_close' : 'dwell'
    void searchGateway.recordSearchEvent({ query: p.query, action, fileKey: p.fileKey, rank: p.rank }).catch(err => {
      console.debug('[search-event] 记录失败:', err)
    })
  }

  /** 读取文件级隐式反馈配置（关闭开关时后端会丢弃事件，这里只取秒关阈值） */
  const loadResultBiasConfig = async () => {
    try {
      const cfg = await searchGateway.getResultBiasConfig()
      if (cfg?.quick_close_ms && cfg.quick_close_ms > 0) {
        quickCloseMs.value = cfg.quick_close_ms
      }
    } catch (err) {
      console.debug('[search-event] 读取重排配置失败:', err)
    }
  }

  const contextMenu = ref({
    visible: false,
    x: 0,
    y: 0,
    file: {} as FileResult,
    /** 当前文件是否可预览（主进程预览注册表判定，与插件进程是否运行无关） */
    previewAvailable: false
  })

  /** 知识库结果右键菜单（与文件结果同一套交互：右键 → 打开文档 / 预览文档） */
  const knowledgeContextMenu = ref({
    visible: false,
    x: 0,
    y: 0,
    item: {} as PluginItem
  })

  /** 笔记结果右键菜单（与知识库条目同构：右键 → 打开笔记 / 预览笔记） */
  const noteContextMenu = ref({
    visible: false,
    x: 0,
    y: 0,
    item: {} as PluginItem
  })

  /** 全应用统一预览控制器（单例弹层由 App.vue 的 PreviewHost 渲染） */
  const preview = usePreview()

  /** 返回首页（布局层不感知路由，跳转交给组装层） */
  const goBack = () => {
    options.onNavigate?.('home')
  }

  /** 打开 AI 配置页（大模型不可用降级提示条右侧入口） */
  const openAIConfig = () => {
    options.onNavigate?.('config')
  }

  watch(() => options.initialQuery?.value, (newVal) => {
    if (newVal) {
      query.value = newVal
      void handleSearchSubmit()
    }
  })

  // 首页搜索框选择图片后自动触发以图搜图
  watch(() => options.initialImagePath?.value, (newVal) => {
    if (newVal) {
      query.value = ''
      runImageSearch(newVal)
    }
  })

  /**
   * AI 回答失败兜底（第二层）：网络抖动 / 余额不足 / 运行中配置失效时，
   * 流式错误已由错误卡说明原因，此处再用原查询强制跑一次本地关键词+语义搜索，
   * 保证用户至少拿到文件结果，而不是「错误卡 + 空结果」的死胡同。
   */
  watch(ai.errorSignal, () => {
    const q = query.value.trim()
    if (!q || forceLocalSearch.value) return
    if (results.value.length > 0 || pluginItems.value.length > 0 || mediaItems.value.length > 0) return // 本地结果已在，无需重复降级
    markAIFallback()
    handleSearch(true)
    aiFallbackDismissed.value = true // 抑制「让 AI 帮您回答」横幅，避免失败后又被推回 AI
  })

  const checkIndexStatus = async () => {
    try {
      const status = await searchGateway.getIndexStatus()
      indexStatus.value = status

      const wasDisabled = !searchEnabled.value

      // 文件索引就绪，或用户已手动推送网址导航快照（快照独立于文件索引，插件未运行也可搜）
      const filesReady = (status.is_built && status.total_files > 0) ||
        (status.total_files > 0 && status.rebuild_status === 'rebuilding')
      if (filesReady || (status.pushed_sites || 0) > 0) {
        searchEnabled.value = true
        loadError.value = ''
        errorMessage.value = ''
      } else if (status.rebuild_status === 'failed') {
        searchEnabled.value = false
        loadError.value = status.error_message || t('search.indexServiceError')
      } else if (status.is_built && status.total_files === 0) {
        searchEnabled.value = false
        loadError.value = t('search.indexBuildingPleaseWait')
      } else {
        searchEnabled.value = false
        loadError.value = t('search.indexBuildingHint')
      }

      if (wasDisabled && searchEnabled.value) {
        searched.value = false
      }
      checkFailCount = 0
      initializing.value = false
    } catch (err) {
      console.error('检查索引状态失败:', err)
      checkFailCount++
      if (checkFailCount >= 3) {
        searchEnabled.value = false
        loadError.value = t('search.cannotConnectSearchService')
        initializing.value = false
      }
    }
  }

  const handleRebuild = async () => {
    try {
      await searchGateway.forceRebuild()
      loadError.value = ''
      searchEnabled.value = false
    } catch (err) {
      console.error('重建索引失败:', err)
      loadError.value = t('search.rebuildIndexFailedPrefix') + (err as Error).message
    }
  }

  /**
   * 搜索看门狗（v2.0）：仅兜 Wails 桥接层挂死（Promise 永不 settle）的极端场景。
   * 正常超时由后端按 req.Timeout（5s）主动返回，前端不再叠加 45s 长倒计时——
   * 桌面端搜索体感极限 3~5s，超预算即判定链路异常。
   * 到点先刷新索引状态（后台建索引/Reconcile 时 UI 可给出根因提示），再强制失败。
   */
  const SEARCH_WATCHDOG_EXTRA_MS = 1_500
  function withSearchWatchdog<T>(p: Promise<T>): Promise<T> {
    const budgetMs = (timeout.value || 5) * 1000 + SEARCH_WATCHDOG_EXTRA_MS
    let timer: ReturnType<typeof setTimeout> | null = null
    return new Promise<T>((resolve, reject) => {
      timer = setTimeout(() => {
        // 立即刷新索引状态：若正在建索引/重建，提示文案直接给出根因而非笼统超时
        void checkIndexStatus()
        const err = new Error(watchdogTimeoutMessage())
        err.name = 'TimeoutError'
        reject(err)
      }, budgetMs)
      p.then(
        v => { if (timer) clearTimeout(timer); resolve(v) },
        e => { if (timer) clearTimeout(timer); reject(e) }
      )
    })
  }

  /** 看门狗超时文案：后台正在建索引/重建时明确告知根因，而非笼统的超时（v2.0） */
  function watchdogTimeoutMessage(): string {
    const rs = indexStatus.value?.rebuild_status
    if (rs === 'rebuilding') return t('search.indexRebuilding')
    if (rs === 'loading') return t('search.indexLoading')
    return t('search.watchdogTimeout')
  }

  const executeSearch = async () => {
    searchController = new AbortController()
    // 改写查询 = 上一轮已展示结果未满足需求（会话内负信号）：
    // 只在真正发起搜索时判定一次（不随输入联想触发），随后结算上一条「打开」的秒关/停留。
    const currentQuery = query.value.trim()
    if (lastExecutedQuery && currentQuery && lastExecutedQuery !== currentQuery) {
      void searchGateway.recordSearchEvent({
        query: currentQuery,
        action: 'rewrite',
        prevQuery: lastExecutedQuery
      }).catch(err => console.debug('[search-event] 记录失败:', err))
    }
    resolvePendingOpen()
    isTimeout.value = false
    errorMessage.value = ''
    currentPage.value = 1
    aiRouted.value = false
    aiManualPin.value = false

    const req = searchGateway.buildSearchRequest({
      query: query.value,
      sortBy: sortBy.value,
      limit: pageSize.value,
      offset: (currentPage.value - 1) * pageSize.value,
      timeout: timeout.value,
      forceLocal: localOnly.value
    })

    const startTime = Date.now()
    // 媒体检索与文件搜索并行：不 await、不参与主结果 loading/失败判定
    void loadMediaResults(query.value.trim())
    const response = await withSearchWatchdog(searchGateway.search(req))
    searchTime.value = Date.now() - startTime

    if (response && response.code === 0) {
      const data = (response.data || {}) as {
        intent?: string
        files?: FileResult[]
        items?: PluginItem[]
        total?: number
        timeout?: boolean
        hybrid_info?: string
        error_message?: string
      }
      // 后端意图直通标记（v2.0）：intent=ai/question 表示后端已跳过本地 FTS，
      // 结果区让位 AI 面板，绝不渲染「未找到文件」空状态
      const respIntent = data.intent || ''
      aiRouted.value = respIntent === 'ai' || respIntent === 'question'
      if (aiRouted.value) {
        currentIntent.value = respIntent as SearchIntent
        // 大模型不可用的本地兜底模式绝不拉起 AI，否则会再次撞上错误卡
        maybeStartAIPanel(query.value.trim())
      }
      results.value = Array.isArray(data.files) ? data.files : []
      // 展示中的结果归属本轮查询：曝光/点击等事件必须用「产出当前结果的查询」，
      // 而不是输入框里正在编辑、尚未提交的查询（否则会把事件记到错误的 query 上）。
      lastExecutedQuery = currentQuery
      pluginItems.value = Array.isArray(data.items) ? data.items : []
      // 知识库事件可能先于文件搜索返回：响应落地后立即补合并
      flushPendingKnowledge()
      activeCategory.value = 'all'
      failedIcons.value = new Set()
      total.value = data.total || 0
      // 口径统一：后端 file_count 缺失/为 0 但列表实际有文件时，以列表长度兜底，
      // 避免出现「顶部找到 3 条、下方文件(0)」。
      fileCount.value = Math.max(data.file_count ?? data.total ?? 0, results.value.length)
      totalIsEstimate.value = data.total_is_estimate || false
      isTimeout.value = data.timeout || false
      hybridInfo.value = reconcileHybridInfo(formatHybridInfo(data.hybrid_info || ''), results.value)
      if (data.error_message) {
        errorMessage.value = data.error_message
      }
      onSearchComplete({
        query: query.value,
        files: results.value.map((f: FileResult) => ({ path: f.path, name: f.name, from: f.from }))
      })
    } else {
      errorMessage.value = (response && response.msg) || t('search.searchFailedRetry')
    }
  }

  /**
   * 主程序媒体检索（与文件搜索并行）。
   * 依赖不可用不抛错：后端以 degraded + info 表达，卡片照常返回；
   * 序号 + 查询词双校验丢弃过期响应，媒体失败只影响媒体区，不写 errorMessage。
   */
  async function loadMediaResults(q: string) {
    if (!q) return
    // 长文本是「文本搜文本」：Logo/接口这类泛词会让图库整体淹没文件结果，
    // 直接不跑媒体通道，并作废在途请求，避免迟到响应回填。
    if ([...q.trim()].length > MEDIA_QUERY_MAX_CHARS) {
      mediaSeq++
      mediaItems.value = []
      mediaTotal.value = 0
      mediaLoading.value = false
      return
    }
    const seq = ++mediaSeq
    mediaLoading.value = true
    mediaDegraded.value = false
    mediaInfo.value = ''
    try {
      const response = await searchGateway.searchMedia({
        query: q,
        media_type: 'all',
        limit: MEDIA_RESULT_LIMIT,
        top_k: 24
      })
      // 用户在请求期间改词/发起新搜索：旧响应直接丢弃
      if (seq !== mediaSeq || q !== query.value.trim()) return
      if (response && response.code === 0) {
        const data = (response.data || {}) as MediaSearchResult
        mediaItems.value = Array.isArray(data.items) ? data.items : []
        mediaTotal.value = data.total || mediaItems.value.length
        mediaDegraded.value = !!data.degraded
        mediaInfo.value = data.info || ''
      }
    } catch (err) {
      if (seq !== mediaSeq) return
      mediaItems.value = []
      mediaTotal.value = 0
      mediaDegraded.value = true
      mediaInfo.value = (err as Error).message || ''
    } finally {
      if (seq === mediaSeq) mediaLoading.value = false
    }
  }

  /** 媒体卡片点击：记一次「媒体模态」点击反馈，再交给系统默认程序打开原文件 */
  function openMediaCard(card: MediaCard) {
    if (!card?.path) return
    recordResultFeedback({ path: card.path, from: 'media' }, 'click')
    void openFile(card.path)
  }

  /**
   * f3/f4/f5 结果增补事件（search:results-augment）：
   * - source=semantic：语义搜索超过宽限期后在后台完成，回填命中文件；
   * - source=ai_ref：AI 回答引用的参考源文件反向注入；
   * - source=knowledge：智能工坊知识库 RAG 命中异步回填（items）。
   * 仅当事件 query 与当前输入一致时合并（防止冲掉用户刚提交的新查询结果）；
   * 文件按 path、条目按 (type,payload) 去重后**追加到列表尾部**：
   * 迟到结果没有参与后端 RRF 融合、分数不可比，不得头插插队（G3）。
   */
  let pendingKnowledge: { query: string; items: PluginItem[] } | null = null

  /** 知识库条目暂存：同查询沿用已开暂存桶，新查询重开（搜索响应落地后统一合并） */
  function stashPendingKnowledge(q: string, items: PluginItem[]) {
    if (!pendingKnowledge || pendingKnowledge.query !== q) {
      pendingKnowledge = { query: q, items: [] }
    }
    pendingKnowledge.items.push(...items)
  }

  /** 兜底拉起 AI 面板：后端直通（ai/question）但 classifyIntent 链路未生效时补一发（发送侧有序号去重） */
  function maybeStartAIPanel(q: string) {
    if (!aiEnabled.value || forceLocalSearch.value || ai.analyzing.value || ai.messages.value.length > 0 || !q) return
    void ai.send(q)
  }

  /** 搜索失败统一上报：用户主动取消（AbortError）静默，其余写入 errorMessage */
  function reportSearchError(err: unknown, failLog: string, failMsg: string) {
    if ((err as Error).name === 'AbortError') return
    console.error(failLog, err)
    errorMessage.value = (err as Error).message || t(failMsg)
  }

  /** 合并知识库条目（与已有 pluginItems 按 type|payload 去重） */
  const mergeKnowledgeItems = (items: PluginItem[]) => {
    if (items.length === 0) return
    const seen = new Set(pluginItems.value.map(i => `${i.type}|${i.payload}`))
    const additions = items.filter(i => {
      if (!i || !i.payload) return false
      const key = `${i.type}|${i.payload}`
      if (seen.has(key)) return false
      seen.add(key)
      return true
    })
    if (additions.length > 0) {
      // 迟到知识库条目追加到尾部：未参与后端融合，不得头插压过已有排序
      pluginItems.value = [...pluginItems.value, ...additions]
    }
  }

  /** 搜索响应落地后补合并"先到"的知识库事件（RAG 可能快于文件搜索返回） */
  const flushPendingKnowledge = () => {
    if (!pendingKnowledge) return
    const pending = pendingKnowledge
    pendingKnowledge = null
    if (pending.query !== query.value.trim()) return
    mergeKnowledgeItems(pending.items)
  }

  const handleResultsAugment = (payload: ResultsAugmentPayload) => {
    if (!payload || typeof payload.query !== 'string') return
    if (payload.query.trim() !== query.value.trim()) return

    // 知识库条目：加载中先暂存，搜索响应落地后合并（避免先到的事件被丢弃）。
    // 兜底闸（病灶A）：明确携带 score 且低于相关性下限的条目直接丢弃；
    // 后端已在源头过滤，此处防御未过滤来源——score 缺省（undefined）放行，避免误杀旧数据。
    const incomingItems = (Array.isArray(payload.items) ? payload.items : []).filter(
      i => i && i.payload && !(typeof i.score === 'number' && i.score < KB_AUGMENT_MIN_SCORE)
    )
    if (incomingItems.length > 0) {
      if (loading.value) {
        stashPendingKnowledge(payload.query.trim(), incomingItems)
      } else {
        mergeKnowledgeItems(incomingItems)
      }
    }

    // 文件类增补：正在加载新结果时丢弃（新查询的响应即将整体替换列表）
    if (loading.value) return
    const incoming = Array.isArray(payload.files) ? payload.files : []
    if (incoming.length === 0) return
    const existing = new Set(results.value.map(f => f.path))
    const additions = incoming.filter(f => f && f.path && !existing.has(f.path))
    if (additions.length === 0) return
    additions.forEach(f => existing.add(f.path))
    // G3：迟到语义结果不参与本次 RRF 融合，分数与已融合榜单不可比，
    // 因此只追加到列表尾部，不再头插、也不再用文件名档位重排（避免"乱插队"）。
    results.value = [...results.value, ...additions.map(f => ({ ...f, from: 'semantic' as const }))]
    // 异步回填的文件不在原响应的 total/file_count 里：必须同步累加，
    // 否则「关键词 0 条 + 语义迟到补入」时列表有卡片、顶部仍显示「找到 0 条结果」，
    // 下方「文件(n)」也会一直是 0。
    total.value += additions.length
    fileCount.value += additions.length
    hybridInfo.value = reconcileHybridInfo(hybridInfo.value, results.value)
  }

  /**
   * 搜索框提交（回车 / 搜索按钮）：智能分流 + 兜底。
   * - AI 开关关闭：所有意图（含 ai/question 长词）直接本地混合搜索；
   * - 先判意图，命中 ai / question 再预检大模型可用性（其余意图零额外开销）；
   * - 大模型可用：本地搜索出结果的同时拉起 AI 面板；
   * - 未配置/连接失败：区分提醒（去配置/检查连接），不拉起 AI，强制本地关键词+语义搜索兜底；
   * - unknown 且本地 0 条 → 由结果区顶部横幅提供「让 AI 帮您回答」入口。
   */
  const handleSearchSubmit = async () => {
    const q = query.value.trim()
    if (!q) return
    // 用户提交了新搜索词：立即掐断上一个 AI 回答，避免旧流继续吐字串台
    ai.cancelAnswer()
    aiFallbackDismissed.value = false
    aiFallbackNotice.value = ''
    forceLocalSearch.value = false
    const intent = await classifyIntent(q)
    // AI 开关关闭时长词也直接本地搜索，不再探测/拉起 AI
    const routeAI = shouldRouteToAI(intent) && aiEnabled.value
    let probe: AIProbeStatus = 'ok'
    if (routeAI) probe = await probeAIStatus()
    if (routeAI && probe !== 'ok') {
      // 大模型未配置（idle）/连接失败（failed）：区分提醒，跳过 AI，直接本地混合搜索兜底
      markAIFallback(probe)
      handleSearch(true)
    } else {
      handleSearch(true)
      if (query.value.trim() !== q) return // 用户在判定期间又改了输入，交给新一轮处理
      if (routeAI) void ai.send(q)
    }
    currentIntent.value = intent
  }

  /**
   * 执行搜索。
   * @param immediate 回车提交时立即搜索；输入联想/排序等场景仍保留 300ms 防抖
   */
  const handleSearch = async (immediate = false) => {
    if (!query.value.trim()) return

    if (!searchEnabled.value) {
      searched.value = true
      errorMessage.value = t('search.searchServiceNotReady')
      return
    }

    if (debounceTimer) {
      clearTimeout(debounceTimer)
    }

    if (searchController) {
      searchController.abort()
    }

    // 新关键词立即清空上一轮插件结果，避免防抖等待的 300ms 内旧网址残留在分类栏
    pluginItems.value = []
    // 媒体区同步清空并使在途请求失效（旧图不得闪回新查询下）
    mediaSeq++
    mediaItems.value = []
    mediaTotal.value = 0
    mediaDegraded.value = false
    mediaInfo.value = ''
    mediaLoading.value = false
    // 新搜索开始清空上一轮的混合检索提示，避免骨架屏显示过期文案
    hybridInfo.value = ''
    activeCategory.value = 'all'
    currentIntent.value = 'unknown'
    aiFallbackDismissed.value = false

    debounceTimer = setTimeout(async () => {
      loading.value = true
      searched.value = true
      try {
        await executeSearch()
      } catch (err) {
        reportSearchError(err, '搜索失败:', 'search.searchFailedRetry')
      } finally {
        loading.value = false
      }
    }, immediate ? 0 : 300)
  }

  const goToPage = async (page: number) => {
    if (page < 1 || page > totalPages.value) return

    currentPage.value = page
    loading.value = true

    try {
      const req = searchGateway.buildSearchRequest({
        query: query.value,
        sortBy: sortBy.value,
        limit: pageSize.value,
        offset: (page - 1) * pageSize.value,
        timeout: timeout.value,
        // 翻页必须继承本次查询的兜底模式，否则后端会重新按 AI 意图直通返回空结果
        forceLocal: localOnly.value
      })

      const startTime = Date.now()
      const response = await withSearchWatchdog(searchGateway.search(req))
      searchTime.value = Date.now() - startTime

      if (response && response.code === 0) {
        const data = (response.data || {}) as {
          files?: FileResult[]
          items?: PluginItem[]
          timeout?: boolean
        }
        results.value = Array.isArray(data.files) ? data.files : []
        // 翻页仍是同一 query：同步插件结果，但保留已异步回填的知识库条目（后端分页结果不含它们）
        const keepKnowledge = pluginItems.value.filter(i => i.type === 'knowledge')
        pluginItems.value = [...(Array.isArray(data.items) ? data.items : []), ...keepKnowledge]
        isTimeout.value = data.timeout || false
        window.scrollTo({ top: 0, behavior: 'smooth' })
      }
    } catch (err) {
      console.error('分页搜索失败:', err)
      // 看门狗超时必须给用户反馈，不能静默吞掉
      if ((err as Error).name === 'TimeoutError') {
        errorMessage.value = (err as Error).message || t('search.searchFailedRetry')
      }
    } finally {
      loading.value = false
    }
  }

  const loadHistory = async () => {
    try {
      const data = await searchGateway.getHistory(10)
      history.value = data
    } catch (err) {
      console.error('加载历史失败:', err)
    }
  }

  const useHistory = (item: string) => {
    query.value = item
    // 切换搜索词同样掐断在途 AI 回答
    ai.cancelAnswer()
    handleSearch()
  }

  const removeHistory = async (item: string) => {
    try {
      await searchGateway.removeHistory(item)
      history.value = history.value.filter(h => h !== item)
    } catch (err) {
      console.error('移除历史失败:', err)
    }
  }

  const clearHistory = async () => {
    try {
      await searchGateway.clearHistory()
      history.value = []
    } catch (err) {
      console.error('清除历史失败:', err)
    }
  }

  const openFile = async (path: string) => {
    // 打开 = 中强正信号：先结算上一条待判定的打开，再记录本条并挂起「秒关/停留」判定
    const file = results.value.find(f => f.path === path)
    const rank = rankOfPath(path)
    if (file && rank > 0 && file.file_key) {
      resolvePendingOpen()
      recordImplicit('open', file, rank)
      pendingOpen = {
        fileKey: file.file_key,
        rank,
        query: lastExecutedQuery,
        openedAt: Date.now()
      }
    }
    try {
      await searchGateway.openFile(path)
    } catch (err) {
      console.error('打开文件失败:', err)
    }
  }

  /** 文件列表双击打开适配器：列表上抛 file + 名次，打开动作统一收敛到 openFile */
  const openFileResult = (file: FileResult) => {
    void openFile(file.path)
  }

  /** 文件列表单击（弱采纳信号）与曝光回调 */
  const recordFileClick = (file: FileResult, rank: number) => recordImplicit('click', file, rank)
  const recordFileExposure = (file: FileResult, rank: number) => recordImplicit('exposure', file, rank)

  /**
   * 通道级结果反馈（阶段四）：媒体卡片点击记 click，👍/👎 记 like/dislike，并带上结果模态。
   * 文件列表的普通搜索已改走隐式事件（click/open/exposure…），赞踩只保留在 AI 对话气泡。
   * 只上报模态与动作；query 仅用于后端按类型聚合（编号/短词/长句），不落盘原文。
   */
  const recordResultFeedback = (item: { path: string; from?: string }, action: 'click' | 'like' | 'dislike') => {
    const q = query.value.trim()
    if (!q || !item) return
    const modality = item.from === 'media'
      ? 'media'
      : item.from === 'semantic'
        ? 'semantic'
        : item.from === 'hybrid'
          ? 'hybrid'
          : 'keyword'
    void searchGateway.recordResultFeedback({ query: q, modality, action }).catch(err => {
      console.debug('[feedback] 记录失败:', err)
    })
  }

  /** favicon 加载失败：标记后模板回退到地球图标 */
  const markIconFailed = (payload: string) => {
    if (failedIcons.value.has(payload)) return
    const next = new Set(failedIcons.value)
    next.add(payload)
    failedIcons.value = next
  }

  /**
   * 激活插件聚合结果：统一交给后端 ActivateSearchItem 按 action 分发
   * （动作映射收敛在后端，见 searchGateway.activateSearchItem）。
   */
  const openPluginItem = async (item: PluginItem) => {
    if (!item || !item.payload) return
    noteContextMenu.value.visible = false
    try {
      await searchGateway.activateSearchItem(item)
    } catch (err) {
      console.error('激活插件结果失败:', err)
      errorMessage.value = `${t('search.activateItemFailed')}: ${(err as Error).message || err}`
    }
  }

  /**
   * 激活知识库结果：Payload 为「知识库ID|文档ID」。
   * 知识库页面属于主程序自身 UI（不在插件窗口内），交由上层 App 切换页面并打开文档，
   * 不走 ActivateSearchItem 的插件唤起链路。
   */
  const openKnowledgeItem = (item: PluginItem) => {
    const [kbId, docId] = (item.payload || '').split('|')
    if (!kbId || !docId) return
    knowledgeContextMenu.value.visible = false
    options.onOpenKnowledge?.({ kbId, docId })
  }

  /**
   * 预览知识库条目：原件优先 / 正文兜底全部由后端 GetKnowledgePreview 决定，
   * 前端只传「知识库ID + 文档ID」，与知识库页查看文档共用同一套 Markdown 渲染。
   */
  const previewKnowledgeItem = (item: PluginItem) => {
    const [kbId, docId] = (item.payload || '').split('|')
    if (!kbId || !docId) return
    knowledgeContextMenu.value.visible = false
    void preview.openKnowledge(kbId, docId, item.title)
  }

  /** 预览笔记条目：由 notes 插件按需返回 Markdown 正文（插件未运行则提示） */
  const previewNoteItem = (item: PluginItem) => {
    const noteId = (item.payload || '').trim()
    if (!noteId) return
    noteContextMenu.value.visible = false
    void preview.openNote(noteId, item.title)
  }

  const previewFile = async (file: FileResult) => {
    try {
      const canPreview = await searchGateway.canPreview(file.path)
      if (canPreview) {
        recordImplicit('preview', file, rankOfPath(file.path))
        contextMenu.value.visible = false
        void preview.openFile(file.path, file.name)
      } else {
        await openFile(file.path)
      }
    } catch (err) {
      console.error('预览判断失败:', err)
      await openFile(file.path)
    }
  }

  const showContextMenu = async (event: MouseEvent, file: FileResult) => {
    knowledgeContextMenu.value.visible = false
    noteContextMenu.value.visible = false
    contextMenu.value = {
      visible: true,
      x: event.clientX,
      y: event.clientY,
      file,
      // 先按不可预览渲染，判定结果回来后再打开该项，避免菜单抖动
      previewAvailable: false
    }
    const available = await searchGateway.canPreview(file.path).catch(() => false)
    // 异步期间菜单可能已关闭或切换到别的文件，避免把结果写到错误目标上
    if (contextMenu.value.visible && contextMenu.value.file.path === file.path) {
      contextMenu.value.previewAvailable = available
    }
  }

  /** 打开知识库条目的右键菜单（与文件结果一致；预览始终可用，原件不可用时回退正文） */
  const showKnowledgeContextMenu = (event: MouseEvent, item: PluginItem) => {
    contextMenu.value.visible = false
    noteContextMenu.value.visible = false
    knowledgeContextMenu.value = {
      visible: true,
      x: event.clientX,
      y: event.clientY,
      item
    }
  }

  /** 打开笔记条目的右键菜单（与知识库条目同构，三个菜单互斥） */
  const showNoteContextMenu = (event: MouseEvent, item: PluginItem) => {
    contextMenu.value.visible = false
    knowledgeContextMenu.value.visible = false
    noteContextMenu.value = {
      visible: true,
      x: event.clientX,
      y: event.clientY,
      item
    }
  }

  const openFolder = async (path: string, rank?: number) => {
    const file = results.value.find(f => f.path === path)
    const r = rank ?? rankOfPath(path)
    if (file) recordImplicit('open_dir', file, r)
    try {
      await searchGateway.openFolder(path)
      contextMenu.value.visible = false
    } catch (err) {
      console.error('打开文件夹失败:', err)
    }
  }

  const copyPath = async (path: string) => {
    const file = results.value.find(f => f.path === path)
    if (file) recordImplicit('copy', file, rankOfPath(path))
    try {
      const text = await searchGateway.copyPath(path)
      await searchGateway.clipboardSetText(text)
      contextMenu.value.visible = false
    } catch (err) {
      console.error('复制路径失败:', err)
    }
  }

  const copyFileName = async (path: string) => {
    const file = results.value.find(f => f.path === path)
    if (file) recordImplicit('copy', file, rankOfPath(path))
    try {
      const fileName = await searchGateway.copyFileName(path)
      await searchGateway.clipboardSetText(fileName)
      contextMenu.value.visible = false
    } catch (err) {
      console.error('复制文件名失败:', err)
    }
  }

  /** ==================== 以图搜图（上传图片搜索） ==================== */
  const imageSearching = ref(false)
  const imageSearchHits = ref<ImageSearchHit[]>([])
  const imageQueryPath = ref('')

  /** 选择本地图片作为查询条件，触发以图搜图 */
  async function pickQueryImage() {
    try {
      const picked = await searchGateway.selectFile(t('search.selectImageDialogTitle'), '*.png;*.jpg;*.jpeg;*.gif;*.bmp;*.webp')
      if (!picked) return
      await runImageSearch(picked)
    } catch (err) {
      errorMessage.value = (err as Error).message || t('search.selectImageFailed')
      console.error('选择图片失败:', err)
    }
  }

  /** 以图搜图核心逻辑：根据图片路径发起相似图检索 */
  async function runImageSearch(picked: string) {
    imageQueryPath.value = picked
    searched.value = true
    imageSearching.value = true
    imageSearchHits.value = []
    try {
      imageSearchHits.value = await searchImageByImage(picked, 20, 0.25)
    } catch (err) {
      errorMessage.value = (err as Error).message || t('search.imageSearchFailed')
      console.error('以图搜图失败:', err)
    } finally {
      imageSearching.value = false
    }
  }

  /** 清除以图搜图结果 */
  function clearImageSearch() {
    imageSearchHits.value = []
    imageQueryPath.value = ''
    searched.value = false
    errorMessage.value = ''
  }

  /** 首页带入查询的初始化搜索：AI 意图预检 → 直通 AI / 本地兜底分流（从 onMounted 提取以拉平嵌套） */
  async function runInitialQuerySearch(initialQuery: string) {
    // checkIndexStatus 可能重置 searched，此处确保空结果时仍展示提示
    searched.value = true
    const q = query.value.trim()
    const intent = await classifyIntent(query.value)
    const routeAI = shouldRouteToAI(intent) && aiEnabled.value
    let probe: AIProbeStatus = 'ok'
    if (routeAI) probe = await probeAIStatus()
    // 未配置（idle）/连接失败（failed）：区分提醒，强制本地关键词+语义搜索，避免空结果 + 错误卡
    if (routeAI && probe !== 'ok') {
      markAIFallback(probe)
      await executeSearch()
      currentIntent.value = intent
      return
    }
    const searchPromise = executeSearch()
    if (q === initialQuery.trim()) {
      currentIntent.value = intent
      if (routeAI) void ai.send(q)
    }
    await searchPromise
    currentIntent.value = intent
  }

  onMounted(async () => {
    // f3/f4 结果增补事件：语义后台回填 / AI 参考文件反向注入
    searchGateway.onResultsAugment(handleResultsAugment)
    // 一期隐式反馈：读取秒关阈值；窗口重新聚焦时结算「打开后是否秒关」
    void loadResultBiasConfig()
    window.addEventListener('focus', resolvePendingOpen)
    if (options.initialImagePath?.value) {
      query.value = ''
      searched.value = true
    } else if (options.initialQuery?.value) {
      query.value = options.initialQuery.value
      searched.value = true
      loading.value = true
    }
    await checkIndexStatus()
    if (!pollInterval) {
      pollInterval = setInterval(checkIndexStatus, 2000)
    }
    if (!options.initialQuery?.value && !options.initialImagePath?.value) {
      loadHistory()
    }
    document.addEventListener('click', () => {
      contextMenu.value.visible = false
      knowledgeContextMenu.value.visible = false
      noteContextMenu.value.visible = false
    })

    if (options.initialImagePath?.value) {
      // 首页搜索框选择了图片：直接触发以图搜图
      try {
        await runImageSearch(options.initialImagePath.value)
      } catch (err) {
        reportSearchError(err, '以图搜图失败:', 'search.imageSearchFailed')
      } finally {
        loading.value = false
        initializing.value = false
      }
    } else if (options.initialQuery?.value) {
      try {
        await runInitialQuerySearch(options.initialQuery.value)
      } catch (err) {
        reportSearchError(err, '搜索失败:', 'search.searchFailedRetry')
      } finally {
        loading.value = false
        initializing.value = false
      }
    } else {
      initializing.value = false
    }
  })

  onUnmounted(() => {
    // f3/f4：注销结果增补事件监听，防止组件销毁后回调访问失效状态
    searchGateway.offResultsAugment()
    window.removeEventListener('focus', resolvePendingOpen)
    // 页面离开不是「用户对文件满意/不满」的信号，直接丢弃未结算的打开
    pendingOpen = null
    if (pollInterval) {
      clearInterval(pollInterval)
      pollInterval = null
    }
    if (debounceTimer) {
      clearTimeout(debounceTimer)
      debounceTimer = null
    }
    if (searchController) {
      searchController.abort()
      searchController = null
    }
  })

  return {
    // ===== state 切片（渲染所需响应式状态） =====
    query,
    results,
    pluginItems,
    activeCategory,
    failedIcons,
    history,
    loading,
    searched,
    total,
    sortBy,
    timeout,
    isTimeout,
    errorMessage,
    hybridInfo,
    searchEnabled,
    indexStatus,
    loadError,
    searchTime,
    initializing,
    currentPage,
    pageSize,
    totalPages,
    visiblePages,
    urlItems,
    noteItems,
    knowledgeItems,
    displayResultCount,
    totalIsEstimate,
    fileCount,
    showUrlSection,
    showNoteSection,
    showKnowledgeSection,
    showFileSection,
    currentIntent,
    aiRouted,
    isIntentChat,
    aiManualPin,
    aiEnabled,
    setAIEnabled,
    forceLocalSearch,
    aiFallbackNotice,
    aiFallbackDismissed,
    showAIFallbackBanner,
    imageSearching,
    imageSearchHits,
    imageQueryPath,
    mediaItems,
    mediaTotal,
    mediaDegraded,
    mediaInfo,
    mediaLoading,
    contextMenu,
    knowledgeContextMenu,
    noteContextMenu,
    // ===== actions 切片（可触发行为） =====
    goBack,
    openAIConfig,
    handleAskAI,
    handleAIFallbackAsk,
    summarizeResults,
    handleSearchSubmit,
    handleSearch,
    goToPage,
    useHistory,
    removeHistory,
    clearHistory,
    handleRebuild,
    openFile,
    openFileResult,
    recordFileClick,
    recordFileExposure,
    openPluginItem,
    openKnowledgeItem,
    previewKnowledgeItem,
    previewNoteItem,
    previewFile,
    showContextMenu,
    showKnowledgeContextMenu,
    showNoteContextMenu,
    openFolder,
    copyPath,
    copyFileName,
    markIconFailed,
    pickQueryImage,
    clearImageSearch,
    openMediaCard,
    recordResultFeedback,
  }
}

export type UseSearchReturn = ReturnType<typeof useSearch>
