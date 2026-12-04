<script lang="ts" setup>
import { ref, onMounted, onUnmounted, watch, computed, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'
import SearchComponent from './components/SearchComponent.vue'
import IndexComponent from './components/IndexComponent.vue'
import PluginStorePage from './components/PluginStorePage.vue'
import PluginDetailPage from './components/PluginDetailPage.vue'
import StatusBar from './components/StatusBar.vue'
import UpdateDialog from './components/UpdateDialog.vue'
import CloseConfirmDialog from './components/CloseConfirmDialog.vue'
import GlobalAlertDialog from './components/GlobalAlertDialog.vue'
import PreviewHost from './components/PreviewHost.vue'
import NoticeDetailDialog from './components/NoticeDetailDialog.vue'
import type { SystemStatusNotice } from './components/NoticeDetailDialog.vue'
import PrivacyConsentDialog from './components/PrivacyConsentDialog.vue'
import PrivacyPolicyDialog from './components/PrivacyPolicyDialog.vue'
import ConfigPage from './pages/ConfigPage.vue'
import HelpPage from './pages/HelpPage.vue'
import AIChatPanel from './components/AIChatPanel.vue'
import WikiSinkDialog from './components/WikiSinkDialog.vue'
import AIConsentDialog from './components/AIConsentDialog.vue'
import AIActionConfirm from './components/AIActionConfirm.vue'
import PickupDrawer from './components/PickupDrawer.vue'
import HolomediaPage from './components/plugins/holomedia.vue'
import KnowledgeBasePage from './components/KnowledgeBasePage.vue'
import MediaFilterSettings from './components/MediaFilterSettings.vue'
import LogUploadSettings from './components/LogUploadSettings.vue'
import StorageDoctor from './components/settings/StorageDoctor.vue'
import DataManagementCard from './components/settings/DataManagementCard.vue'
import ResourceGovernorCard from './components/settings/ResourceGovernorCard.vue'
import NotificationSettingsCard from './components/settings/NotificationSettingsCard.vue'
import NotificationToastHost from './components/NotificationToastHost.vue'
import VectorStorageCard from './components/settings/VectorStorageCard.vue'
import VectorIndexCard from './components/settings/VectorIndexCard.vue'
import NotificationBell from './components/NotificationBell.vue'
import SettingsSidebar from './components/settings/SettingsSidebar.vue'
import type { SettingsMenuType } from './components/settings/settingsNav'
import * as ThemeAPI from '../wailsjs/go/app/ThemeService'
import { useAIConversation } from './composables/useAIConversation'
import { useWikiSink } from './composables/useWikiSink'
import { useAutoVectorRebuild } from './composables/useAutoVectorRebuild'
import { FEEDBACK_URL, getShortErrorMessage } from './composables/useErrorHandler'
import { bindGlobalErrorHandler } from './composables/useGlobalErrorHandler'
import { useUpdateCheck } from './composables/useUpdateCheck'
import { useModelSettings } from './composables/useModelSettings'
import type { model, plugin, theme, app } from '../wailsjs/go/models'
import * as WindowService from '../wailsjs/go/app/WindowService'
import { currentLocaleRef, getStoredOverride, setLocale, type AppLocale } from './i18n'
import novaBgAurora from './assets/themes/nova/nova-aurora.jpg'
import novaBgOcean from './assets/themes/nova/nova-ocean.jpg'
// 全局样式三层：布局外壳（layout）→ UI 基件（ui-kit）→ 页面专属（pages），顺序不可颠倒
import './styles/layout.css'
import './styles/ui-kit.css'
import './styles/pages.css'

const { t } = useI18n()

type PageType = 'home' | 'search' | 'index' | 'config' | 'plugin' | 'help' | 'holomedia' | 'knowledge'
type PluginMenuType = 'store' | string

const currentPage = ref<PageType>('home')
/** 知识库页面实例引用：插件（剪贴板/笔记）请求「跳转到知识库创建界面」时调用 openCreateDialog */
const knowledgePageRef = ref<InstanceType<typeof KnowledgeBasePage> | null>(null)
const currentThemeID = ref('baidu')
const availableThemes = ref<Array<{ id: string; name: string }>>([])
const appVersion = ref('')
const searchQuery = ref('')
/** 首页以图搜图选中的图片路径（v0.5.7 引入时遗漏声明，导致 goHome 抛 ReferenceError） */
const homeImagePath = ref('')

// ===== 命令面板（Raycast/Spotlight 模式）：Ctrl/Cmd+K 全局召唤 =====
const paletteOpen = ref(false)
function toggleCommandPalette() {
  if (paletteOpen.value) {
    paletteOpen.value = false
    return
  }
  // 从任意页面召唤：先切到搜索页（SearchComponent 挂载后经 watch(immediate) 打开面板）
  if (currentPage.value !== 'search') currentPage.value = 'search'
  paletteOpen.value = true
}
/** 全局快捷键：Ctrl/Cmd+K 唤起/关闭命令面板（面板内部按键由 useCommandPalette 处理） */
function onGlobalKeydown(e: KeyboardEvent) {
  if ((e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 'k') {
    e.preventDefault()
    e.stopPropagation()
    toggleCommandPalette()
  }
}
// 离开搜索页时重置，避免返回后残留陈旧的 open 状态
watch(currentPage, v => { if (v !== 'search') paletteOpen.value = false })

// ===== 主程序更新检查（设置 → 关于页；状态与函数在 useUpdateCheck 模块级单例内，关于页/更新弹窗共享） =====
const { checkingUpdate, showUpdateModal, checkResultText, checkResultType, updateInfo, checkForUpdate } = useUpdateCheck()

// ===== 首页公告栏 + 文字广告位（原生渲染，来源：商城运营中心 /api/home/overview?platform=desktop） =====
interface HomeNotice {
  id: number
  content: string
  link: string | null
  display_platform: string
}
interface HomeAd {
  id: number
  text: string
  link: string | null
}
const homeNotices = ref<HomeNotice[]>([])
const homeAds = ref<HomeAd[]>([])

// ===== 系统状态提示（公告栏"临时借调"：系统异常时优先展示，正常时切回商城公告） =====
const systemNotices = ref<SystemStatusNotice[]>([])
/** 渲染用系统提示列表（保留计算属性作为展示过滤钩子；当前直接透传） */
const visibleSystemNotices = computed<SystemStatusNotice[]>(() => systemNotices.value)
/** 公告栏左侧图标：有系统提示时按最高优先级切换，无提示时保持公告图标 */
const noticeBarIcon = computed(() => {
  if (visibleSystemNotices.value.length === 0) return '📢'
  const top = visibleSystemNotices.value[0]
  if (top.priority === 1) return '🔴'
  if (top.priority === 2) return '⚠️'
  return 'ℹ️'
})
/** 系统提示详情弹窗：点击公告栏状态项弹出，带关闭按钮，完整展示消息与影响 */
const noticeDetail = ref<SystemStatusNotice | null>(null)
function showNoticeDetail(n: SystemStatusNotice): void {
  noticeDetail.value = n
}
function closeNoticeDetail(): void {
  noticeDetail.value = null
}
function handleNoticeAction(n: SystemStatusNotice): void {
  closeNoticeDetail()
  onSystemNoticeClick(n)
}

// ===== Nova 全屏起始页状态 =====
interface NovaPreset {
  id: string
  nameKey: string
  image: string
}
const NOVA_PRESETS: NovaPreset[] = [
  { id: 'nova-ocean', nameKey: 'app.novaPresetOcean', image: novaBgOcean },
  { id: 'aurora-default', nameKey: 'app.novaPresetAurora', image: novaBgAurora }
]
const currentThemeLayout = ref('')
const novaPresetId = ref('nova-ocean')
const novaCustomBg = ref('')
const novaMenuOpen = ref(false)
const novaBgPanelOpen = ref(false)
const novaBgError = ref('')
/** Nova 混合搜索抽屉（右下角滑出） */
const novaDrawerOpen = ref(false)
/** Nova 混合搜索抽屉输入框内容 */
const novaDrawerQuery = ref('')

/** Nova 主题（start 布局）：AI 对话入口是首页对话栏，主框架 AI 侧边栏在整个主题范围内都不显示 */
const isNovaTheme = computed(() => currentThemeLayout.value === 'start')
const isNovaStart = computed(() => currentPage.value === 'home' && isNovaTheme.value)

const novaBgStyle = computed(() => {
  const preset = NOVA_PRESETS.find(p => p.id === novaPresetId.value) || NOVA_PRESETS[0]
  return {
    backgroundImage: `url("${novaCustomBg.value || preset.image}")`,
    backgroundSize: 'cover',
    backgroundPosition: 'center',
    backgroundRepeat: 'no-repeat'
  }
})

/** 启动/切换回 Nova 主题时恢复背景偏好 */
async function loadNovaBackground() {
  try {
    const ConfigService = await import('../wailsjs/go/app/ConfigService')
    const val = await ConfigService.Get('nova_background')
    if (val === 'custom') {
      const ThemeService = await import('../wailsjs/go/app/ThemeService')
      const data = await ThemeService.GetNovaBackground()
      if (data) {
        novaCustomBg.value = data
        return
      }
    }
    if (typeof val === 'string' && NOVA_PRESETS.some(p => p.id === val)) {
      novaPresetId.value = val
    }
  } catch (err) {
    console.error('Failed to load nova background:', err)
  }
}

async function selectNovaPreset(id: string) {
  novaPresetId.value = id
  novaCustomBg.value = ''
  novaBgPanelOpen.value = false
  try {
    const ConfigService = await import('../wailsjs/go/app/ConfigService')
    await ConfigService.Set('nova_background', id)
  } catch (err) {
    console.error('Failed to save nova preset:', err)
  }
}

async function pickNovaCustomBg() {
  novaBgError.value = ''
  try {
    const WatcherService = await import('../wailsjs/go/app/WatcherService')
    const file = await WatcherService.SelectFile(t('app.selectBackgroundImageTitle'), '*.jpg;*.jpeg;*.png;*.webp;*.bmp')
    if (!file || !file.trim()) return
    const ThemeService = await import('../wailsjs/go/app/ThemeService')
    const data = await ThemeService.SetNovaBackground(file.trim())
    if (data) {
      novaCustomBg.value = data
      novaBgPanelOpen.value = false
      const ConfigService = await import('../wailsjs/go/app/ConfigService')
      await ConfigService.Set('nova_background', 'custom')
    } else {
      novaBgError.value = t('app.novaBgFailed')
    }
  } catch (err) {
    console.error('Failed to set custom background:', err)
    novaBgError.value = getShortErrorMessage(err, t('app.ctxSetBackground'))
  }
}

async function resetNovaBackground() {
  novaBgError.value = ''
  try {
    const ThemeService = await import('../wailsjs/go/app/ThemeService')
    await ThemeService.SetNovaBackground('')
  } catch (err) {
    console.error('Failed to reset custom background:', err)
  }
  novaCustomBg.value = ''
  novaPresetId.value = 'nova-ocean'
  novaBgPanelOpen.value = false
  try {
    const ConfigService = await import('../wailsjs/go/app/ConfigService')
    await ConfigService.Set('nova_background', 'nova-ocean')
  } catch (err) {
    console.error('Failed to save nova reset:', err)
  }
}

// ===== 隐私政策授权（合规：全局首次启动弹窗 + 启动闸门） =====
// 与 Go 端 Kernel.privacyGate 对齐的生命周期：
//  1. 未同意：后端插件 / Watcher / 首扫 / 索引全部挂起，前端进入「受限模式」，
//     仅保留不需要后台扫描的本地单文件检索。
//  2. 同意：调用 AcceptAgreement() → 后端开闸启动扫描；前端恢复全部功能并开始轮询。
//  3. 拒绝：调用 DeclineAgreement() → 后端仅标记状态（不退出主程序），前端关闭弹窗进入受限模式。
interface PrivacyStatusData {
  global_consented: boolean
  ai_consented: boolean
  store_consented: boolean
  policy_version: string
  policy_url: string
  declined: boolean
  restricted: boolean
}
const privacyStatus = ref<PrivacyStatusData>({
  global_consented: false,
  ai_consented: false,
  store_consented: false,
  policy_version: '',
  policy_url: 'https://chajian.hechugui.top/yinsi/260816.html',
  declined: false,
  restricted: true
})
const showGlobalPrivacyDialog = ref(false)
/** 本地内置《隐私政策》全文弹窗（离线可读，替代纯云端链接） */
const showPrivacyPolicyDialog = ref(false)
const globalConsentChecked = ref(false)
const privacyBusy = ref(false)

/** 受限模式：未同意隐私政策（后端不扫描、不索引、不加载插件） */
const restrictedMode = computed(() => !privacyStatus.value.global_consented)

/** 获取隐私授权状态；仅「从未选择过」才自动弹窗（明确拒绝过的不再反复打扰） */
async function loadPrivacyStatus() {
  try {
    const PrivacyService = await import('../wailsjs/go/app/PrivacyService')
    const st = await PrivacyService.GetStatus()
    if (st) {
      privacyStatus.value = {
        global_consented: !!st.global_consented,
        ai_consented: !!st.ai_consented,
        store_consented: !!st.store_consented,
        policy_version: st.policy_version || '',
        policy_url: st.policy_url || privacyStatus.value.policy_url,
        declined: !!st.declined,
        restricted: !!st.restricted
      }
    }
  } catch (err) {
    console.error('Failed to load privacy status:', err)
  }
  if (!privacyStatus.value.global_consented && !privacyStatus.value.declined) {
    showGlobalPrivacyDialog.value = true
  }
}

/**
 * 同意后才会启动的联网 / 插件轮询（幂等）。
 * 受限模式下这些调用会触碰插件管理器与商城接口，因此在同意回调里统一拉起。
 */
function startConsentDependentBoot() {
  if (pluginListTimer) return
  loadInstalledPlugins()
  pluginListTimer = setInterval(loadInstalledPlugins, 5000)
  checkHolomediaPluginStatus()
  holomediaStatusTimer = setInterval(checkHolomediaPluginStatus, 5000)
  checkVectorPluginStatus()
  vectorStatusTimer = setInterval(checkVectorPluginStatus, 5000)
  // 合规：首页公告/广告来自商城运营接口，仅在同意后拉取
  loadHomeOverview()
}

/** 受限模式拦截：点击扫描 / 索引 / 插件等隐私敏感入口时，弹出协议而不是静默失败 */
function requirePrivacyConsent(): boolean {
  if (!restrictedMode.value) return true
  showGlobalPrivacyDialog.value = true
  return false
}

/** 打开《隐私政策》全文：本地内置弹窗优先（离线可读），线上链接仅作查看新版入口 */
function openPrivacyPolicy() {
  showPrivacyPolicyDialog.value = true
}

/** 用系统默认浏览器打开线上隐私政策网页（查看最新版本，需联网） */
function openPrivacyPolicyOnline() {
  const url = privacyStatus.value.policy_url || 'https://chajian.hechugui.top/yinsi/260816.html'
  void import('../wailsjs/go/app/PluginStoreService').then(({ OpenStoreInBrowser }) =>
    OpenStoreInBrowser(url)
  ).catch(() => window.open(url, '_blank'))
}

/** 全局同意：记录授权 + 开闸启动后端扫描/索引 + 拉起前端轮询与首页运营数据 */
async function handleGlobalConsentAgree() {
  if (!globalConsentChecked.value || privacyBusy.value) return
  privacyBusy.value = true
  try {
    const PrivacyService = await import('../wailsjs/go/app/PrivacyService')
    // AcceptAgreement 会持久化同意并唤醒后端 privacyGate，插件/监控/索引随之启动
    await PrivacyService.AcceptAgreement(privacyStatus.value.policy_version || '1.0')
    privacyStatus.value.global_consented = true
    privacyStatus.value.restricted = false
    privacyStatus.value.declined = false
    showGlobalPrivacyDialog.value = false
    globalConsentChecked.value = false
    startConsentDependentBoot()
  } catch (err) {
    console.error('Consent global privacy failed:', err)
  } finally {
    privacyBusy.value = false
  }
}

/**
 * 不同意：进入受限模式（绝对不退出程序）。
 * 后端仅标记拒绝状态、保持闸门关闭；前端关闭弹窗、隐藏隐私敏感功能。
 */
async function handleGlobalConsentDecline() {
  if (privacyBusy.value) return
  privacyBusy.value = true
  try {
    const PrivacyService = await import('../wailsjs/go/app/PrivacyService')
    await PrivacyService.DeclineAgreement()
  } catch (err) {
    console.error('Decline privacy agreement failed:', err)
  } finally {
    privacyBusy.value = false
  }
  privacyStatus.value.declined = true
  privacyStatus.value.restricted = true
  showGlobalPrivacyDialog.value = false
  globalConsentChecked.value = false
  // 回到首页，只保留本地单文件检索能力
  currentPage.value = 'home'
}

/** 设置页隐私协议入口（受限模式常驻可见）：重新查阅并同意 */
function openPrivacySettings() {
  settingsMenu.value = 'privacy'
  currentPage.value = 'config'
}

type IndexScopeType = 'all' | 'drives' | 'folders'
const indexScope = ref<IndexScopeType>('all')
const availableDrives = ref<string[]>([])
const selectedDrives = ref<string[]>([])

const settingsMenu = ref<SettingsMenuType>('index')
const pluginMenu = ref<PluginMenuType>('store')

// ===== 关闭窗口行为（通用设置）：""=每次询问 / "tray"=最小化到托盘 / "exit"=直接退出 =====
// 关闭确认弹窗里勾选「记住」后会写入该值，用户需要能在此改回「每次询问」。
const closeBehavior = ref('')
async function loadCloseBehavior() {
  try {
    closeBehavior.value = (await WindowService.GetCloseBehavior()) || ''
  } catch (e) {
    console.error('加载关闭行为设置失败', e)
  }
}
async function changeCloseBehavior(value: string) {
  try {
    await WindowService.SetCloseBehavior(value)
    closeBehavior.value = value
  } catch (e) {
    console.error('保存关闭行为设置失败', e)
  }
}

// ===== 通知中心（小铃铛）：设置项在 NotificationSettingsCard 内闭环 =====

/** 铃铛面板「通知设置」：跳到设置页「通用设置」的通知区块 */
function openNotificationSettings() {
  currentPage.value = 'config'
  settingsMenu.value = 'general'
}

/** 通知内链统一走应用内跳转（仅接受 settings.*，禁止外部 URL） */
function handleNotificationNavigate(link: string) {
  if (!link.startsWith('settings.')) return
  const menu = link.split('.')[1] as SettingsMenuType | undefined
  currentPage.value = 'config'
  settingsMenu.value = menu || 'general'
}

// ===== 大模型/OCR/重排/嵌入多配置管理：状态与函数在 useModelSettings 模块级单例内 =====
const { llmItems, loadLLMSettings, loadOCRSetting, loadRerankSetting, loadEmbeddingSetting } = useModelSettings()

// 切到「大模型」设置页时加载配置（OCR/重排/嵌入状态卡同页展示）
watch(settingsMenu, (v) => {
  if (v === 'general') {
    loadCloseBehavior()
  }
  if (v === 'llm') {
    loadLLMSettings()
    loadOCRSetting()
    loadRerankSetting()
    loadEmbeddingSetting()
  }
})

// ===== 界面语言：默认跟随系统，可手动覆盖并持久化（详见 src/i18n/index.ts） =====
const languageOverride = ref<AppLocale | 'system'>(getStoredOverride() ?? 'system')
const activeLocale = currentLocaleRef()
function changeLanguage(target: AppLocale | 'system') {
  languageOverride.value = target
  setLocale(target)
}

const holomediaPluginInstalled = ref(false)
const vectorPluginRunning = ref(false)
let holomediaStatusTimer: ReturnType<typeof setInterval> | null = null
let vectorStatusTimer: ReturnType<typeof setInterval> | null = null
let pluginListTimer: ReturnType<typeof setInterval> | null = null
let systemNoticeTimer: ReturnType<typeof setInterval> | null = null

const installedPlugins = ref<Array<{ id: string; name: string; state: number; order: number }>>([])

const pluginManageExpanded = ref(true)

// 插件列表加载失败原因（空态据此区分「确实没装」与「服务未就绪」，禁止静默吞错）
const pluginLoadError = ref('')

async function loadInstalledPlugins() {
  try {
    const { ListPlugins } = await import('../wailsjs/go/app/PluginInstallService')
    const plugins = await ListPlugins()
    pluginLoadError.value = ''
    installedPlugins.value = (plugins || [])
      .filter((p: plugin.PluginEntryDTO) => p.Info?.id) // 过滤无 id 的幽灵条目
      .map((p: plugin.PluginEntryDTO, index: number) => ({
        id: p.Info?.id || '',
        name: p.Info?.name || '',
        aliasOf: p.Info?.alias_of || '',
        state: p.State || 0,
        order: index
      }))
  } catch (err) {
    pluginLoadError.value = err instanceof Error ? err.message : String(err)
    console.error('[PluginList] 加载已安装插件失败:', err)
    installedPlugins.value = []
  }
}

function getStateName(state: number): string {
  const names: Record<number, string> = {
    0: t('app.pluginStateUnloaded'),
    1: t('app.pluginStateLoaded'),
    2: t('app.pluginStateRunning'),
    3: t('app.pluginStateError')
  }
  return names[state] || t('common.unknown')
}

function getStateClass(state: number): string {
  const classes: Record<number, string> = { 0: 'state-unloaded', 1: 'state-loaded', 2: 'state-running', 3: 'state-error' }
  return classes[state] || ''
}

async function checkHolomediaPluginStatus() {
  try {
    const { GetPluginStatus } = await import('../wailsjs/go/app/PluginInstallService')
    const status = await GetPluginStatus('holomedia')
    holomediaPluginInstalled.value = !!(status && status.id)
  } catch {
    holomediaPluginInstalled.value = false
  }
}

async function checkVectorPluginStatus() {
  try {
    const { GetPluginStatus } = await import('../wailsjs/go/app/PluginInstallService')
    const status = await GetPluginStatus('vector')
    vectorPluginRunning.value = !!(status && status.state === 'running')
  } catch {
    vectorPluginRunning.value = false
  }
}

const indexPaths = ref<string[]>([])
const threadCount = ref(4)
const resultsPerPage = ref(20)
const indexing = ref(false)
const indexProgress = ref(0)
const indexStatusLabel = ref(t('app.indexReady'))
const indexStatusType = ref<'ready' | 'running' | 'done' | 'error'>('ready')
const showRebuildConfirm = ref(false)

const watchPaths = ref<string[]>([])
const watcherRunning = ref(false)
const watcherToggling = ref(false)
const watcherStatusLabel = ref(t('app.watcherStoppedDefault'))
const watcherStatusType = ref<'running' | 'stopped' | 'error'>('stopped')

// 排除规则：命中规则的文件变更不入索引、不进监控日志（内置黑名单之外的用户自定义，支持 * 通配符）
const watcherExcludes = ref<string[]>([])
const newExcludeRule = ref('')

// 存量垃圾清理：扫描现有索引，删除命中黑名单/排除规则的记录
const showCleanupConfirm = ref(false)
const cleaningIndex = ref(false)
const cleanupResultText = ref('')

interface WatcherLog {
  time: string
  event: string
  path: string
  message: string
}
const watcherLogs = ref<WatcherLog[]>([])

// ===== 统一 AI 对话（融合进搜索框，所有主题共用；右侧边栏已移除） =====
// 会话状态 / 流式输出 / 合规授权 / 知识库问答路由统一由 useAIConversation 持有，
// 视图层只通过 AIChatPanel 与搜索框渲染，避免 AI 逻辑继续堆进 App.vue。
const {
  messages: aiMessages,
  analyzing: aiAnalyzing,
  statusText: aiStatusText,
  activeTool: aiActiveTool,
  knowledgeBases: aiKnowledgeBases,
  selectedKBID: aiSelectedKBID,
  consentVisible: aiConsentVisible,
  consentChecked: aiConsentChecked,
  consentBusy: aiConsentBusy,
  policyURL: aiPolicyURL,
  send: sendAIMessage,
  clearMessages: clearAIChat,
  refreshKnowledgeBases: refreshAIKnowledgeBases,
  selectKnowledgeBase: selectAIKnowledgeBase,
  confirmConsent: confirmAIConsent,
  cancelConsent: cancelAIConsent,
} = useAIConversation()

// ===== AI 回复沉淀为知识库（「沉淀为 Wiki」）=====
// 两段式：首次调用做 Top1 判重，命中相似笔记弹「覆盖 / 追加 / 新建」；
// 用户选定后带 mode/docId 再调一次完成写入（后端 rag.create_document upsert）。
const {
  busy: wikiSinkBusy,
  dialogVisible: wikiSinkDialogVisible,
  conflict: wikiSinkConflict,
  toast: wikiSinkToast,
  sink: sinkWikiContent,
  choose: chooseWikiSinkMode,
  closeDialog: closeWikiSinkDialog,
  dismissToast: dismissWikiSinkToast,
} = useWikiSink()

/** AI 面板「沉淀为 Wiki」：把这条回复交给后端判重/写入 */
function handleSinkWiki(payload: { content: string; kbId?: string }) {
  void sinkWikiContent(payload)
}

/** 沉淀成功的提示点击跳转：切到知识库页，刷新列表后自动打开那篇文档 */
async function openSunkWikiDoc(target: { kbId: string; docId: string }) {
  if (!target || !target.kbId || !target.docId) return
  currentPage.value = 'knowledge'
  await nextTick()
  const page = knowledgePageRef.value
  if (!page) return
  // 文档刚由后端写入，先刷新知识库 / 文档列表再展开，避免列表滞后定位不到
  await page.refresh()
  await page.openDocument(target.kbId, target.docId)
}

/** 统一 AI 发送入口（首页搜索框 / 搜索页搜索框 / 显式「问 AI」按钮共用） */
function handleAISend(message: string) {
  void sendAIMessage(message)
}

/** 显式「问 AI」按钮：跳过意图判定，强制交给 AI 助手 */
function handleAskAI() {
  const q = searchQuery.value.trim()
  if (!q) return
  searchQuery.value = ''
  handleAISend(q)
}

async function addWatchPath() {
  try {
    const IndexService = await import('../wailsjs/go/app/IndexService')
    const folder = await IndexService.SelectFolder()
    if (folder && folder.trim()) {
      const trimmed = folder.trim()
      if (!watchPaths.value.includes(trimmed)) {
        watchPaths.value.push(trimmed)
      }
    }
  } catch (err) {
    console.error('SelectFolder for watcher failed:', err)
  }
}

function removeWatchPath(idx: number) {
  watchPaths.value.splice(idx, 1)
}

// 排除规则管理：保存到 config 并通知后端立即生效（监控运行中也无需重启）
async function persistWatcherExcludes(rules: string[]) {
  watcherExcludes.value = rules
  try {
    const ConfigService = await import('../wailsjs/go/app/ConfigService')
    await ConfigService.Set('watcher_excludes', rules)
  } catch (err) {
    console.error('Save watcher_excludes failed:', err)
  }
  try {
    const WatcherService = await import('../wailsjs/go/app/WatcherService')
    await WatcherService.SetWatcherExcludes(rules)
  } catch (err) {
    console.error('Apply watcher excludes failed:', err)
  }
}

async function addWatcherExclude() {
  const rule = newExcludeRule.value.trim()
  if (!rule || watcherExcludes.value.includes(rule)) {
    newExcludeRule.value = ''
    return
  }
  newExcludeRule.value = ''
  await persistWatcherExcludes([...watcherExcludes.value, rule])
}

async function removeWatcherExclude(idx: number) {
  const rules = [...watcherExcludes.value]
  rules.splice(idx, 1)
  await persistWatcherExcludes(rules)
}

// 存量垃圾清理：与增量删除同一链路（墓碑 + 向量删除），单条失败不中断
async function handleCleanupInvalid() {
  showCleanupConfirm.value = false
  cleaningIndex.value = true
  cleanupResultText.value = ''
  try {
    const WatcherService = await import('../wailsjs/go/app/WatcherService')
    const res = await WatcherService.CleanupInvalidIndexes()
    cleanupResultText.value = t('app.cleanupInvalidDone', {
      scanned: res.scanned, cleaned: res.cleaned, failed: res.failed
    })
  } catch (err) {
    console.error('Cleanup invalid indexes failed:', err)
    cleanupResultText.value = t('app.cleanupInvalidFailed')
  } finally {
    cleaningIndex.value = false
  }
}

async function toggleWatcher() {
  if (watchPaths.value.length === 0) {
    watcherStatusLabel.value = t('app.watcherNeedPath')
    watcherStatusType.value = 'error'
    return
  }
  watcherToggling.value = true
  try {
    const WatcherService = await import('../wailsjs/go/app/WatcherService')
    if (watcherRunning.value) {
      await WatcherService.Stop()
      watcherRunning.value = false
      watcherStatusLabel.value = t('app.watcherDisabled')
      watcherStatusType.value = 'stopped'
      const ConfigService = await import('../wailsjs/go/app/ConfigService')
      await ConfigService.Set('watcher_enabled', false)
    } else {
      await WatcherService.Start()
      for (const p of watchPaths.value) {
        await WatcherService.AddWatch(p)
      }
      watcherRunning.value = true
      watcherStatusLabel.value = t('app.watcherRunningCount', { count: watchPaths.value.length })
      watcherStatusType.value = 'running'
      const ConfigService = await import('../wailsjs/go/app/ConfigService')
      await ConfigService.Set('watcher_enabled', true)
    }
  } catch (err) {
    console.error('ToggleWatcher failed:', err)
    watcherStatusLabel.value = getShortErrorMessage(err, t('app.ctxWatcher'))
    watcherStatusType.value = 'error'
  } finally {
    watcherToggling.value = false
  }
}

async function addIndexPath() {
  try {
    const IndexService = await import('../wailsjs/go/app/IndexService')
    const folder = await IndexService.SelectFolder()
    if (folder && folder.trim()) {
      const trimmed = folder.trim()
      if (!indexPaths.value.includes(trimmed)) {
        indexPaths.value.push(trimmed)
      }
    }
  } catch (err) {
    console.error('SelectFolder failed:', err)
  }
}

function toggleDrive(drive: string) {
  const idx = selectedDrives.value.indexOf(drive)
  if (idx >= 0) {
    selectedDrives.value.splice(idx, 1)
  } else {
    selectedDrives.value.push(drive)
  }
}

function removeIndexPath(idx: number) {
  indexPaths.value.splice(idx, 1)
}

async function handleUpdateIndex() {
  const targets = indexScope.value === 'all' ? [] : (indexScope.value === 'drives' ? selectedDrives.value : indexPaths.value)
  if (indexScope.value !== 'all' && targets.length === 0) {
    indexStatusLabel.value = indexScope.value === 'drives' ? t('app.indexNeedDrive') : t('app.indexNeedPath')
    indexStatusType.value = 'error'
    return
  }
  indexing.value = true
  indexStatusLabel.value = t('app.indexRunning')
  indexStatusType.value = 'running'
  indexProgress.value = 0
  try {
    const IndexService = await import('../wailsjs/go/app/IndexService')
    const { model } = await import('../wailsjs/go/models')
    const scope = indexScope.value === 'all' ? 'all' : (indexScope.value === 'drives' ? 'drive' : 'path')
    const path = indexScope.value === 'folders' ? indexPaths.value.join(';') : ''
    const req = new model.IndexRequest({
      scope: scope,
      path: path,
      strategy: 'parallel',
      timeout: 600
    })
    const response = await IndexService.ExecuteIndex(req)
    if (response && response.code === 0) {
      indexStatusLabel.value = t('app.indexDone')
      indexStatusType.value = 'done'
      indexProgress.value = 100
    } else {
      indexStatusLabel.value = getShortErrorMessage({ message: response?.msg }, t('app.ctxIndex'))
      indexStatusType.value = 'error'
    }
  } catch (err) {
    const errMsg = (err as Error).message || String(err)
    console.error('UpdateIndex failed:', errMsg, err)
    indexStatusLabel.value = t('app.indexFailed', { error: errMsg })
    indexStatusType.value = 'error'
  } finally {
    indexing.value = false
    setTimeout(() => {
      if (!indexing.value && indexStatusType.value !== 'running') {
        indexStatusLabel.value = t('app.indexReady')
        indexStatusType.value = 'ready'
        indexProgress.value = 0
      }
    }, 4000)
  }
}

async function handleRebuildIndex() {
  showRebuildConfirm.value = false
  indexing.value = true
  indexStatusLabel.value = t('app.rebuildRunning')
  indexStatusType.value = 'running'
  indexProgress.value = 0
  try {
    const IndexService = await import('../wailsjs/go/app/IndexService')
    console.log('[RebuildIndex] Starting ForceRebuild...')
    const response = await IndexService.ForceRebuild()
    console.log('[RebuildIndex] ForceRebuild returned:', JSON.stringify(response))
    if (response && response.code === 0) {
      indexStatusLabel.value = t('app.rebuildDone')
      indexStatusType.value = 'done'
      indexProgress.value = 100
      console.log('[RebuildIndex] Set status to done')
    } else {
      indexStatusLabel.value = getShortErrorMessage({ message: response?.msg }, t('app.ctxRebuildIndex'))
      indexStatusType.value = 'error'
      console.log('[RebuildIndex] Error:', response?.msg)
    }
  } catch (err) {
    const errMsg = (err as Error).message || String(err)
    console.error('RebuildIndex failed:', errMsg, err)
    indexStatusLabel.value = t('app.rebuildFailed', { error: errMsg })
    indexStatusType.value = 'error'
  } finally {
    indexing.value = false
    setTimeout(() => {
      if (!indexing.value && indexStatusType.value !== 'running') {
        indexStatusLabel.value = t('app.indexReady')
        indexStatusType.value = 'ready'
        indexProgress.value = 0
      }
    }, 4000)
  }
}

/** 启动自动继续语义索引构建：用户上次在弹窗点了"记住我的选择，下次启动时自动开始"。
 *  仅当主索引已就绪、语义索引空闲时才触发 ForceRebuild；构建中断的场景由后端
 *  checkpoint 断点续传自动恢复（启动后 vector_status 很快转为 building），不在此重复触发。 */
async function autoStartVectorRebuildIfRemembered() {
  try {
    const { autoVectorRebuild } = useAutoVectorRebuild()
    if (!autoVectorRebuild.value) return
    const IndexService = await import('../wailsjs/go/app/IndexService')
    const st = await IndexService.GetIndexStatus()
    if (!st || !st.is_built) return
    if ((st.vector_status || 'idle') !== 'idle') return
    console.log('[AutoVectorRebuild] 检测到"下次启动自动继续构建"偏好，自动开始构建')
    await IndexService.ForceRebuild()
  } catch (err) {
    console.error('[AutoVectorRebuild] 自动开始构建失败:', err)
  }
}

/** 首页公告/广告点击：内链忽略（桌面端无路由），外链用系统默认浏览器打开 */
function onHomeOverviewLinkClick(link: string | null): void {
  if (!link) return
  try {
    const url = new URL(link, window.location.href)
    if (url.origin === window.location.origin) return
    // 浏览器打开交给 Go 侧绑定，避免 Wails WebView 内新开窗口
    void import('../wailsjs/go/app/PluginStoreService').then(({ OpenStoreInBrowser }) =>
      OpenStoreInBrowser(url.href)
    ).catch(() => window.open(url.href, '_blank'))
  } catch {
    /* 忽略非法链接 */
  }
}

/** 加载首页公告 + 文字广告（原生渲染，数据由 Go 侧直连商城接口获取，规避 WebView 跨域限制） */
async function loadHomeOverview() {
  try {
    const { GetHomeOverview } = await import('../wailsjs/go/app/PluginStoreService')
    const data = await GetHomeOverview()
    if (!data) return
    homeNotices.value = Array.isArray(data.notices) ? data.notices : []
    homeAds.value = Array.isArray(data.ads) ? data.ads : []
  } catch (err) {
    console.error('加载首页公告/广告失败:', err)
  }
}

/** 加载系统状态提示（本地状态聚合，与联网公告无关，无需隐私授权） */
async function loadSystemNotices() {
  try {
    const { GetSystemStatusNotices } = await import('../wailsjs/go/app/StatusNoticeService')
    const list = await GetSystemStatusNotices()
    const next = Array.isArray(list) ? list.filter((n) => n && n.title) : []
    systemNotices.value = next
  } catch (err) {
    console.error('加载系统状态提示失败:', err)
  }
}

/** 系统提示点击：按 action 跳转到对应处理页面（空 action 仅提示，不可操作） */
function onSystemNoticeClick(n: SystemStatusNotice): void {
  if (!n.action) return
  switch (n.action) {
    case 'plugin':
      // 定位到具体插件详情页（插件异常/模型下载中可直接看到状态与操作按钮），避免落入商城页
      if (n.pluginId) {
        pluginManageExpanded.value = true
        pluginMenu.value = n.pluginId
      }
      goPlugin()
      break
    case 'index': goIndex(); break
    case 'config': goSettings(); break
    case 'knowledge': goKnowledge(); break
    default: break
  }
}

onMounted(async () => {
  bindGlobalErrorHandler()
  // 命令面板全局快捷键（Ctrl/Cmd+K）
  window.addEventListener('keydown', onGlobalKeydown)
  // 隐私政策授权状态：未全局同意 → 弹出模态弹窗，且不加载任何联网运营数据。
  // 必须先 await：GetStatus 异步返回前 global_consented 仍是初始 false，
  // 若不等待，下方"仅同意后拉取公告/广告"的判断会永远跳过，导致已同意用户公告/广告不加载。
  await loadPrivacyStatus()
  // 受限模式（未同意）：后端扫描/索引/插件均挂起，前端也不启动插件轮询与商城数据拉取
  if (privacyStatus.value.global_consented) {
    startConsentDependentBoot()
  } else if (['index', 'watcher', 'mediafilter', 'llm'].includes(settingsMenu.value)) {
    // 侧栏会隐藏这些隐私敏感项，默认落在通用设置，避免右侧空白
    settingsMenu.value = 'general'
  }

  // 系统状态提示（本地聚合，公告栏"临时借调"）：10s 轮询，异常时替代商城公告
  loadSystemNotices()
  systemNoticeTimer = setInterval(loadSystemNotices, 10000)

  // ===== 插件（剪贴板/笔记）「推荐到知识库」→ 无知识库时请求跳转创建界面 =====
  try {
    const { EventsOn } = await import('../wailsjs/runtime/runtime')
    EventsOn('kb:open-create', () => {
      void goKnowledgeCreate()
    })
  } catch (err) {
    console.error('Failed to bind kb:open-create:', err)
  }
  try {
    const currentTheme = await ThemeAPI.GetCurrentTheme()
    currentThemeID.value = currentTheme.id || 'baidu'
    currentThemeLayout.value = currentTheme.layout || ''
    const variables = await ThemeAPI.GetCurrentVariables()
    applyThemeVariables(variables)

    // Nova 主题：恢复全屏起始页背景偏好
    if (currentThemeLayout.value === 'start') {
      loadNovaBackground()
    }

    const themes = await ThemeAPI.ListThemes()
    availableThemes.value = (themes || []).map((themeItem: theme.ThemeConfig) => ({
      id: themeItem.id,
      name: themeItem.name
    }))

    try {
      const ConfigService = await import('../wailsjs/go/app/ConfigService')
      const version = await ConfigService.GetVersion()
      if (version) {
        appVersion.value = version
      }
    } catch (err) {
      console.error('Failed to get version:', err)
    }

    // 启动自动检查更新：有新版本时弹窗提醒，无更新/网络失败均静默不打扰
    // 合规：受限模式（未同意隐私政策）不发起任何联网请求
    if (!restrictedMode.value) {
      checkForUpdate(false)
    }
  } catch (err) {
    console.error('Failed to load themes:', err)
  }

  try {
    const IndexService = await import('../wailsjs/go/app/IndexService')
    availableDrives.value = await IndexService.GetDrives()
  } catch (err) {
    console.error('Failed to load drives:', err)
    availableDrives.value = []
  }

  try {
    const { EventsOn } = await import('../wailsjs/runtime/runtime')
    let lastEventTime = 0
    EventsOn('watcher:change', (data: WatcherLog) => {
      if (data) {
        const now = Date.now()
        if (now - lastEventTime < 300) {
          return
        }
        lastEventTime = now
        watcherLogs.value.push({
          time: data.time || '',
          event: data.event || '',
          path: data.path || '',
          message: data.message || ''
        })
        if (watcherLogs.value.length > 100) {
          watcherLogs.value = watcherLogs.value.slice(-100)
        }
      }
    })
  } catch (err) {
    console.error('Failed to listen watcher events:', err)
  }

  try {
    const WatcherService = await import('../wailsjs/go/app/WatcherService')
    const logs = await WatcherService.GetWatcherLogs()
    if (logs && logs.length > 0) {
      watcherLogs.value = logs
    }
  } catch (err) {
    console.error('Failed to load watcher logs:', err)
  }

  try {
    const ConfigService = await import('../wailsjs/go/app/ConfigService')
    const enabled = await ConfigService.Get('watcher_enabled')
    if (enabled === true || enabled === 'true') {
      watcherRunning.value = true
      watcherStatusType.value = 'running'
    }
    const paths = await ConfigService.Get('watcher_paths')
    if (paths && Array.isArray(paths)) {
      watchPaths.value = paths
    }
    const excludes = await ConfigService.Get('watcher_excludes')
    if (excludes && Array.isArray(excludes)) {
      watcherExcludes.value = excludes
    }
    if (watcherRunning.value && watchPaths.value.length > 0) {
      watcherStatusLabel.value = t('app.watcherRunningCount', { count: watchPaths.value.length })
    } else if (watcherRunning.value) {
      watcherStatusLabel.value = t('app.watcherRunning')
    }
  } catch (err) {
    console.error('Failed to sync watcher state:', err)
  }

  // 启动自动继续语义索引构建：延迟 8s 等后端与向量插件就绪（插件注册/checkpoint 恢复先完成）
  setTimeout(() => { void autoStartVectorRebuildIfRemembered() }, 8000)
})

onUnmounted(() => {
  // 命令面板全局快捷键监听摘除
  window.removeEventListener('keydown', onGlobalKeydown)
  if (novaScrollTimer) {
    window.clearTimeout(novaScrollTimer)
    novaScrollTimer = null
  }
  if (holomediaStatusTimer) {
    clearInterval(holomediaStatusTimer)
    holomediaStatusTimer = null
  }
  if (vectorStatusTimer) {
    clearInterval(vectorStatusTimer)
    vectorStatusTimer = null
  }
  if (pluginListTimer) {
    clearInterval(pluginListTimer)
    pluginListTimer = null
  }
  if (systemNoticeTimer) {
    clearInterval(systemNoticeTimer)
    systemNoticeTimer = null
  }
  stopRuntimePolling()
})

function applyThemeVariables(variables: Record<string, string>) {
  const root = document.documentElement
  for (const [key, value] of Object.entries(variables)) {
    root.style.setProperty(key, value)
  }
}

async function switchTheme(themeID: string) {
  try {
    const theme = await ThemeAPI.ApplyTheme(themeID)
    currentThemeID.value = theme.id || themeID
    currentThemeLayout.value = theme.layout || ''
    applyThemeVariables(theme.variables || {})
    // 切到 Nova 主题时恢复背景偏好
    if (currentThemeLayout.value === 'start') {
      loadNovaBackground()
    }
  } catch (err) {
    console.error('Failed to switch theme:', err)
  }
}

function goHome() {
  homeImagePath.value = ''
  currentPage.value = 'home'
}

/** SearchComponent 导航事件回调（搜索结果页 ← 返回按钮等）
 *  此前模板引用但未定义，导致返回按钮点击抛 TypeError 无反应 */
function onSearchNavigate(page: PageType) {
  homeImagePath.value = ''
  currentPage.value = page || 'home'
}

/** 普通搜索命中知识库条目：切到知识库页，等页面挂载后打开对应文档查看弹窗 */
async function openKnowledgeDocFromSearch(payload: { kbId: string; docId: string }) {
  if (!payload || !payload.kbId || !payload.docId) return
  currentPage.value = 'knowledge'
  await nextTick()
  knowledgePageRef.value?.openDocument(payload.kbId, payload.docId)
}

function goSearch() {
  currentPage.value = 'search'
}

function goSettings() {
  currentPage.value = 'config'
}

function goPlugin() {
  // 受限模式：插件需要联网与后台加载，先引导同意隐私协议
  if (!requirePrivacyConsent()) return
  currentPage.value = 'plugin'
}

function goHelp() {
  currentPage.value = 'help'
  // 默认展示视频教程；FAQ 分类由 HelpPage 组件挂载时自行加载
}

function goHolomedia() {
  if (!requirePrivacyConsent()) return
  currentPage.value = 'holomedia'
}

function goKnowledge() {
  if (!requirePrivacyConsent()) return
  currentPage.value = 'knowledge'
}

/** 插件请求「跳转到知识库创建界面」：切到知识库页并打开创建弹窗 */
async function goKnowledgeCreate() {
  currentPage.value = 'knowledge'
  await nextTick()
  knowledgePageRef.value?.openCreateDialog()
}

function goIndex() {
  // 索引页会触发扫描与重建，受限模式下先引导同意
  if (!requirePrivacyConsent()) return
  currentPage.value = 'index'
}

/**
 * 统一搜索框提交（首页 / Nova 起始页共用）：统一进入搜索结果页。
 * 本地搜索与意图判定由 SearchComponent 并发执行：
 * 先渲染文件结果，再按意图（长句/问句）自动展开 AI 面板，避免首页直接跳走看不到本地结果。
 */
async function handleHomeSearch() {
  const q = searchQuery.value.trim()
  if (!q) return
  homeImagePath.value = ''
  currentPage.value = 'search'
}

/** 首页选择图片：跳转搜索结果页并触发以图搜图 */
async function pickHomeImage() {
  try {
    const WatcherService = await import('../wailsjs/go/app/WatcherService')
    const picked = await WatcherService.SelectFile(t('app.selectImageForSearchTitle'), '*.png;*.jpg;*.jpeg;*.gif;*.bmp;*.webp')
    if (!picked || !picked.trim()) return
    homeImagePath.value = picked.trim()
    searchQuery.value = ''
    currentPage.value = 'search'
  } catch (err) {
    console.error('选择图片失败:', err)
  }
}

/** Nova 起始页底部对话栏：与首页搜索框共用同一套意图路由 */
async function handleNovaChat() {
  await handleHomeSearch()
}

/** Nova 混合搜索抽屉：提交关键词进入搜索结果页（混合搜索） */
function submitNovaSearch() {
  const q = novaDrawerQuery.value.trim()
  homeImagePath.value = ''
  novaDrawerOpen.value = false
  if (q) {
    searchQuery.value = q
    currentPage.value = 'search'
  }
}

/** Nova 图片来源角标：用系统浏览器打开外部链接 */
function openExternalLink(url: string): void {
  if (!url) return
  void import('../wailsjs/go/app/PluginStoreService').then(({ OpenStoreInBrowser }) =>
    OpenStoreInBrowser(url)
  ).catch(() => window.open(url, '_blank'))
}

function isActivePage(page: PageType): boolean {
  return currentPage.value === page
}

</script>

<template>
  <div class="app-container">
    <header v-if="!isNovaStart" class="app-header">
      <div class="header-content">
        <div class="header-left">
          <div class="logo" @click="goHome">
            <span class="logo-text">{{ $t('app.appName') }}</span>
          </div>
        </div>
        <nav class="header-nav">
          <button v-if="holomediaPluginInstalled" class="nav-btn nav-btn-holomedia" @click="goHolomedia" :class="{ active: isActivePage('holomedia') }">
            <span class="nav-btn-icon">🌌</span>
            <span>{{ $t('app.navHolomedia') }}</span>
          </button>
          <button v-if="vectorPluginRunning" class="nav-btn nav-btn-knowledge" @click="goKnowledge" :class="{ active: isActivePage('knowledge') }">
            <span class="nav-btn-icon">📚</span>
            <span>{{ $t('app.navKnowledge') }}</span>
          </button>
          <NotificationBell @open-settings="openNotificationSettings" @navigate="handleNotificationNavigate" />
          <button class="nav-btn" @click="goSettings" :class="{ active: isActivePage('config') }">{{ $t('app.navSettings') }}</button>
          <button class="nav-btn" @click="goPlugin" :class="{ active: isActivePage('plugin') }">{{ $t('app.navPlugins') }}</button>
          <button class="nav-btn" @click="goHelp" :class="{ active: isActivePage('help') }">{{ $t('app.navHelp') }}</button>
        </nav>
      </div>
    </header>

    <!-- 受限模式横幅：拒绝或未同意隐私政策时常驻，提供明显的协议入口 -->
    <div v-if="restrictedMode" class="restricted-banner">
      <span class="restricted-banner-text">🔒 {{ $t('app.restrictedModeBanner') }}</span>
      <div class="restricted-banner-actions">
        <button class="restricted-banner-btn" @click="showGlobalPrivacyDialog = true">{{ $t('app.restrictedModeReview') }}</button>
        <button class="restricted-banner-btn ghost" @click="openPrivacySettings">{{ $t('app.settingsPrivacy') }}</button>
      </div>
    </div>

    <main class="app-main" :class="{ 'nova-main': isNovaStart }">
      <div v-if="currentPage === 'home'" class="home-page" :class="{ 'nova-home': isNovaStart }">
        <!-- ===== Nova 全屏起始页（极光背景 + 悬浮图标 + 底部对话式搜索框） ===== -->
        <template v-if="isNovaStart">
          <div class="nova-bg" :style="novaBgStyle"></div>
          <div class="nova-vignette"></div>

          <div class="nova-topbar">
            <div class="nova-topbar-left">
              <div class="nova-icon-btn nova-menu-btn" :title="$t('app.menu')" @click="novaMenuOpen = !novaMenuOpen">
                <span class="nova-menu-dots">⋮⋮⋮⋮</span>
                <div v-if="novaMenuOpen" class="nova-menu-dropdown" @click.stop>
                  <button v-if="holomediaPluginInstalled" class="nova-menu-item" @click="goHolomedia">🌌 {{ $t('app.navHolomedia') }}</button>
                  <button v-if="vectorPluginRunning" class="nova-menu-item" @click="goKnowledge">📚 {{ $t('app.navKnowledge') }}</button>
                  <button class="nova-menu-item" @click="goSettings">⚙️ {{ $t('app.navSettings') }}</button>
                  <button class="nova-menu-item" @click="goPlugin">🧩 {{ $t('app.navPlugins') }}</button>
                  <button class="nova-menu-item" @click="goHelp">❓ {{ $t('app.navHelp') }}</button>
                </div>
              </div>
            </div>

            <div class="nova-topbar-right">
              <NotificationBell @open-settings="openNotificationSettings" @navigate="handleNotificationNavigate" />
              <div class="nova-icon-btn" :title="$t('app.changeBackground')" @click="novaBgPanelOpen = !novaBgPanelOpen">✏️</div>
              <div class="nova-icon-btn" :title="$t('app.navSettings')" @click="goSettings">⚙️</div>
            </div>
          </div>

          <!-- 背景选择面板 -->
          <div v-if="novaBgPanelOpen" class="nova-bg-panel" @click.stop>
            <div class="nova-bg-panel-title">{{ $t('app.changeBackground') }}</div>
            <div class="nova-bg-presets">
              <div
                v-for="p in NOVA_PRESETS"
                :key="p.id"
                class="nova-bg-preset"
                :class="{ active: !novaCustomBg && novaPresetId === p.id }"
                @click="selectNovaPreset(p.id)"
              >
                <div class="nova-bg-preset-thumb" :style="{ backgroundImage: `url('${p.image}')` }"></div>
                <span>{{ $t(p.nameKey) }}</span>
              </div>
            </div>
            <div class="nova-bg-actions">
              <button class="nova-bg-btn" @click="pickNovaCustomBg">{{ $t('app.selectLocalImage') }}</button>
              <button class="nova-bg-btn nova-bg-btn-ghost" @click="resetNovaBackground">{{ $t('app.restoreBuiltin') }}</button>
            </div>
            <div v-if="novaBgError" class="nova-bg-error">{{ novaBgError }}</div>
          </div>

          <!-- 底部对话式搜索栏 -->
          <div class="nova-bottom">
            <div v-if="homeNotices.length > 0 || visibleSystemNotices.length > 0" class="nova-notice-strip" :class="{ 'is-system': visibleSystemNotices.length > 0 }">
              <span class="nova-notice-icon">{{ noticeBarIcon }}</span>
              <div class="nova-notice-track">
                <div class="nova-notice-inner">
                  <!-- 系统状态提示（公告栏"临时借调"，按优先级配色，点击跳转处理；信息级插播滚动 3 轮后归还商城公告） -->
                  <template v-if="visibleSystemNotices.length > 0">
                    <template v-for="n in visibleSystemNotices" :key="'nsa' + n.id">
                      <a
                        class="nova-notice-item sys-notice"
                        :class="'pri-' + n.priority"
                        @click="showNoticeDetail(n)"
                      >{{ n.title }}<span v-if="n.actionLabel" class="sys-action"> ›</span></a>
                      <span class="nova-notice-sep">·</span>
                    </template>
                    <template v-for="n in visibleSystemNotices" :key="'nsb' + n.id">
                      <a
                        class="nova-notice-item sys-notice"
                        :class="'pri-' + n.priority"
                        @click="showNoticeDetail(n)"
                      >{{ n.title }}<span v-if="n.actionLabel" class="sys-action"> ›</span></a>
                      <span class="nova-notice-sep">·</span>
                    </template>
                  </template>
                  <!-- 商城公告（系统正常时展示） -->
                  <template v-else>
                    <template v-for="n in homeNotices" :key="'na' + n.id">
                      <a
                        class="nova-notice-item"
                        :class="{ 'is-link': !!n.link }"
                        @click="onHomeOverviewLinkClick(n.link)"
                        :title="n.content"
                      >{{ n.content }}</a>
                      <span class="nova-notice-sep">·</span>
                    </template>
                    <template v-for="n in homeNotices" :key="'nb' + n.id">
                      <a
                        class="nova-notice-item"
                        :class="{ 'is-link': !!n.link }"
                        @click="onHomeOverviewLinkClick(n.link)"
                        :title="n.content"
                      >{{ n.content }}</a>
                      <span class="nova-notice-sep">·</span>
                    </template>
                  </template>
                </div>
              </div>
            </div>
            <!-- 文字广告位（数据来源：插件商城运营中心，与公告同区展示；单行 marquee 滚动，长文案不再截断） -->
            <div v-if="homeAds.length > 0" class="nova-ad-strip">
              <span class="nova-ad-icon">📢</span>
              <div class="nova-ad-track">
                <div class="nova-ad-inner">
                  <template v-for="ad in homeAds" :key="'nova-ada-' + ad.id">
                    <a
                      class="nova-ad-item"
                      :class="{ 'is-link': !!ad.link }"
                      :title="ad.text"
                      @click="onHomeOverviewLinkClick(ad.link)"
                    >{{ ad.text }}</a>
                    <span class="nova-notice-sep">·</span>
                  </template>
                  <template v-for="ad in homeAds" :key="'nova-adb-' + ad.id">
                    <a
                      class="nova-ad-item"
                      :class="{ 'is-link': !!ad.link }"
                      :title="ad.text"
                      @click="onHomeOverviewLinkClick(ad.link)"
                    >{{ ad.text }}</a>
                    <span class="nova-notice-sep">·</span>
                  </template>
                </div>
              </div>
            </div>
            <!-- AI 对话面板（搜索框融合，与经典首页/搜索页共用同一组件） -->
            <AIChatPanel
              v-if="aiMessages.length > 0 || aiAnalyzing"
              variant="nova"
              :messages="aiMessages"
              :loading="aiAnalyzing"
              :status-text="aiStatusText"
              :active-tool="aiActiveTool"
              :knowledge-bases="aiKnowledgeBases"
              :selected-kb-id="aiSelectedKBID"
              :sink-busy="wikiSinkBusy"
              @close="clearAIChat"
              @refresh-kb="refreshAIKnowledgeBases"
              @update:selected-kb-id="selectAIKnowledgeBase"
              @sink-wiki="handleSinkWiki"
            />
            <div v-else class="nova-chat-empty">{{ $t('app.novaChatEmpty') }}</div>

            <!-- 底部对话栏：发送消息给 AI 对话 -->
            <div class="nova-chatbox">
              <button class="nova-image-btn" :title="$t('app.uploadImageSearch')" @click="pickHomeImage">
                <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
                  <rect x="3" y="3" width="18" height="18" rx="2" ry="2" stroke-linecap="round" stroke-linejoin="round"/>
                  <circle cx="8.5" cy="8.5" r="1.5" stroke-linecap="round" stroke-linejoin="round"/>
                  <path d="M21 15l-5-5L5 21" stroke-linecap="round" stroke-linejoin="round"/>
                </svg>
              </button>
              <button class="nova-search-btn" :title="$t('app.hybridSearchLocal')" @click="novaDrawerOpen = true">
                <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
                  <circle cx="11" cy="11" r="8" stroke-linecap="round" stroke-linejoin="round"/>
                  <path d="M21 21l-4.35-4.35" stroke-linecap="round" stroke-linejoin="round"/>
                </svg>
              </button>
              <input
                v-model="searchQuery"
                class="nova-chatbox-input"
                :placeholder="$t('app.chatInputPlaceholder')"
                @keyup.enter="handleNovaChat"
              />
              <button class="nova-send-btn" :disabled="!searchQuery.trim()" :title="$t('app.send')" @click="handleNovaChat">➤</button>
            </div>
            <div class="nova-hint">{{ $t('app.novaHint') }}</div>
          </div>

          <!-- 背景图片来源角标（Pixabay 署名，仅默认海洋冰川背景时展示） -->
          <i18n-t v-if="!novaCustomBg && novaPresetId === 'nova-ocean'" keypath="app.novaAttribution" tag="div" class="nova-attribution" scope="global">
            <template #author><a @click="openExternalLink('https://pixabay.com/zh/users/elg21-3764790/?utm_source=link-attribution&utm_medium=referral&utm_campaign=image&utm_content=4007309')">Enrique</a></template>
            <template #source><a @click="openExternalLink('https://pixabay.com/zh/?utm_source=link-attribution&utm_medium=referral&utm_campaign=image&utm_content=4007309')">Pixabay</a></template>
          </i18n-t>

          <!-- 混合搜索抽屉（右下角滑出） -->
          <div v-if="novaDrawerOpen" class="nova-drawer-overlay" @click.self="novaDrawerOpen = false">
            <div class="nova-drawer">
              <div class="nova-drawer-header">
                <span class="nova-drawer-title">🔍 {{ $t('app.hybridSearch') }}</span>
                <button class="nova-drawer-close" @click="novaDrawerOpen = false">×</button>
              </div>
              <div class="nova-drawer-search">
                <input
                  v-model="novaDrawerQuery"
                  @keyup.enter="submitNovaSearch"
                  :placeholder="$t('app.hybridSearchPlaceholder')"
                />
                <button class="nova-drawer-go" :disabled="!novaDrawerQuery.trim()" @click="submitNovaSearch">{{ $t('common.search') }}</button>
              </div>
              <div class="nova-drawer-hint">{{ $t('app.hybridSearchHint') }}</div>
            </div>
          </div>
        </template>

        <!-- ===== 经典首页 ===== -->
        <template v-else>
          <div class="home-content">
          <h1 class="home-title">{{ $t('app.appName') }}</h1>
          <p class="home-subtitle">{{ $t('app.homeSubtitle') }}</p>
          <div class="home-search">
            <!-- 输入框内嵌操作图标：图片搜索在前，AI 搜索在后 -->
            <div class="home-search-box">
              <input
                v-model="searchQuery"
                @keyup.enter="handleHomeSearch"
                type="text"
                class="home-search-input"
                :placeholder="$t('app.homeSearchPlaceholder')"
              />
              <button class="home-search-image-btn" :title="$t('app.uploadImageSearch')" @click="pickHomeImage">
                <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
                  <rect x="3" y="3" width="18" height="18" rx="2" ry="2" stroke-linecap="round" stroke-linejoin="round"/>
                  <circle cx="8.5" cy="8.5" r="1.5" stroke-linecap="round" stroke-linejoin="round"/>
                  <path d="M21 15l-5-5L5 21" stroke-linecap="round" stroke-linejoin="round"/>
                </svg>
              </button>
              <button class="home-search-ai-btn" :title="$t('app.askAI')" @click="handleAskAI">
                <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8">
                  <path d="M12 3l1.9 5.1L19 10l-5.1 1.9L12 17l-1.9-5.1L5 10l5.1-1.9L12 3z" stroke-linecap="round" stroke-linejoin="round"/>
                  <path d="M18.5 15.5l.8 2.2 2.2.8-2.2.8-.8 2.2-.8-2.2-2.2-.8 2.2-.8.8-2.2z" stroke-linecap="round" stroke-linejoin="round"/>
                </svg>
              </button>
            </div>
            <button class="home-search-btn" @click="handleHomeSearch">{{ $t('common.search') }}</button>
          </div>

          <!-- AI 回答面板（紧随搜索框，所有主题同一套交互） -->
          <AIChatPanel
            v-if="aiMessages.length > 0 || aiAnalyzing"
            class="home-ai-panel"
            :messages="aiMessages"
            :loading="aiAnalyzing"
            :status-text="aiStatusText"
            :knowledge-bases="aiKnowledgeBases"
            :selected-kb-id="aiSelectedKBID"
            :sink-busy="wikiSinkBusy"
            @close="clearAIChat"
            @refresh-kb="refreshAIKnowledgeBases"
            @update:selected-kb-id="selectAIKnowledgeBase"
            @sink-wiki="handleSinkWiki"
          />

          <!-- 首页公告栏：系统异常时"临时借调"展示系统状态提示，正常时展示商城公告 -->
          <div v-if="homeNotices.length > 0 || visibleSystemNotices.length > 0" class="home-notice-bar" :class="{ 'is-system': visibleSystemNotices.length > 0 }">
            <span class="home-notice-icon">{{ noticeBarIcon }}</span>
            <div class="home-notice-track">
              <div class="home-notice-inner">
                <!-- 系统状态提示（按优先级配色，点击跳转处理，悬停查看完整影响说明；信息级插播滚动 3 轮后归还商城公告） -->
                <template v-if="visibleSystemNotices.length > 0">
                  <template v-for="n in visibleSystemNotices" :key="'sa' + n.id">
                    <a
                      class="home-notice-item sys-notice"
                      :class="'pri-' + n.priority"
                      @click="showNoticeDetail(n)"
                    >{{ n.title }}<span v-if="n.actionLabel" class="sys-action"> ›</span></a>
                    <span class="home-notice-sep">·</span>
                  </template>
                  <template v-for="n in visibleSystemNotices" :key="'sb' + n.id">
                    <a
                      class="home-notice-item sys-notice"
                      :class="'pri-' + n.priority"
                      @click="showNoticeDetail(n)"
                    >{{ n.title }}<span v-if="n.actionLabel" class="sys-action"> ›</span></a>
                    <span class="home-notice-sep">·</span>
                  </template>
                </template>
                <!-- 商城公告（系统正常时展示） -->
                <template v-else>
                  <template v-for="n in homeNotices" :key="'a' + n.id">
                    <a
                      class="home-notice-item"
                      :class="{ 'is-link': !!n.link }"
                      @click="onHomeOverviewLinkClick(n.link)"
                      :title="n.content"
                    >{{ n.content }}</a>
                    <span class="home-notice-sep">·</span>
                  </template>
                  <template v-for="n in homeNotices" :key="'b' + n.id">
                    <a
                      class="home-notice-item"
                      :class="{ 'is-link': !!n.link }"
                      @click="onHomeOverviewLinkClick(n.link)"
                      :title="n.content"
                    >{{ n.content }}</a>
                    <span class="home-notice-sep">·</span>
                  </template>
                </template>
              </div>
            </div>
          </div>

          <!-- 首页文字广告位（仅桌面端，运营中心配置，1 行 N 列按数量自适应） -->
          <div v-if="homeAds.length > 0" class="home-ad-grid">
            <a
              v-for="ad in homeAds"
              :key="ad.id"
              class="home-ad-item"
              :class="{ 'is-link': !!ad.link }"
              :title="ad.text"
              @click="onHomeOverviewLinkClick(ad.link)"
            >{{ ad.text }}</a>
          </div>
        </div>
        </template>
      </div>

      <div v-else-if="currentPage === 'search' || currentPage === 'index'" class="content-page">
        <SearchComponent v-if="currentPage === 'search'" :initial-query="searchQuery" :initial-image-path="homeImagePath" :palette-open="paletteOpen" :sink-busy="wikiSinkBusy" @update:paletteOpen="paletteOpen = $event" @navigate="onSearchNavigate" @open-knowledge="openKnowledgeDocFromSearch" @sink-wiki="handleSinkWiki" />
        <IndexComponent v-if="currentPage === 'index'" @navigate="onSearchNavigate" />
      </div>

      <div v-else-if="currentPage === 'config'" class="two-column-page">
        <SettingsSidebar v-model="settingsMenu" :restricted="restrictedMode" />
        <div class="right-content">
          <div v-if="settingsMenu === 'privacy'" class="settings-section">
            <h2>{{ $t('app.settingsPrivacy') }}</h2>
            <div class="privacy-status-card">
              <div class="privacy-status-row">
                <span>{{ $t('app.privacyStatusLabel') }}</span>
                <span class="privacy-status-value" :class="restrictedMode ? 'is-restricted' : 'is-granted'">
                  {{ restrictedMode ? $t('app.privacyStatusRestricted') : $t('app.privacyStatusGranted') }}
                </span>
              </div>
              <p class="action-hint">
                {{ restrictedMode ? $t('app.privacyStatusRestrictedHint') : $t('app.privacyStatusGrantedHint') }}
              </p>
            </div>
            <div class="form-group">
              <div class="index-actions-inline">
                <button v-if="restrictedMode" class="btn btn-primary" @click="showGlobalPrivacyDialog = true">
                  {{ $t('app.privacyReviewAndAgree') }}
                </button>
                <button class="btn btn-secondary" @click="openPrivacyPolicy">
                  {{ $t('app.privacyPolicyLink') }}
                </button>
              </div>
            </div>
          </div>

          <div v-if="settingsMenu === 'general'" class="settings-section">
            <h2>{{ $t('app.settingsGeneral') }}</h2>

            <div class="form-group">
              <label>{{ $t('app.closeBehaviorLabel') }}</label>
              <select
                class="form-control"
                :value="closeBehavior"
                @change="changeCloseBehavior(($event.target as HTMLSelectElement).value)"
              >
                <option value="">{{ $t('app.closeBehaviorAsk') }}</option>
                <option value="tray">{{ $t('app.closeTray') }}</option>
                <option value="exit">{{ $t('app.closeExit') }}</option>
              </select>
              <p class="action-hint">{{ $t('app.closeBehaviorHint') }}</p>
            </div>

            <!-- 通知设置：总开关 / 来源分类 / 勿扰 / 进度 / 每日上限 / 每日简报 -->
            <NotificationSettingsCard />

            <!-- 全局资源调度：主程序与所有插件共用，资源模式唯一写入入口 -->
            <ResourceGovernorCard />
          </div>

          <div v-if="settingsMenu === 'index'" class="settings-section">
            <h2>{{ $t('app.settingsIndex') }}</h2>

            <div class="form-group">
              <label>{{ $t('app.indexScopeLabel') }}</label>
              <div class="scope-tabs">
                <button class="scope-tab" :class="{ active: indexScope === 'all' }" @click="indexScope = 'all'">{{ $t('app.scopeAll') }}</button>
                <button class="scope-tab" :class="{ active: indexScope === 'drives' }" @click="indexScope = 'drives'">{{ $t('app.scopeDrives') }}</button>
                <button class="scope-tab" :class="{ active: indexScope === 'folders' }" @click="indexScope = 'folders'">{{ $t('app.scopeFolders') }}</button>
              </div>
              <p class="action-hint" v-if="indexScope === 'all'">{{ $t('app.scopeAllHint') }}</p>
            </div>

            <div v-if="indexScope === 'drives'" class="form-group">
              <label>{{ $t('app.selectDrivesLabel') }}</label>
              <div class="drive-checkbox-list">
                <label v-for="drive in availableDrives" :key="drive" class="drive-checkbox-item" :class="{ checked: selectedDrives.includes(drive) }">
                  <input type="checkbox" :value="drive" :checked="selectedDrives.includes(drive)" @change="toggleDrive(drive)" />
                  <span class="drive-letter">{{ drive }}</span>
                </label>
              </div>
              <p v-if="availableDrives.length === 0" class="path-empty">{{ $t('app.loadingDrives') }}</p>
              <p v-else class="action-hint">{{ $t('app.selectedDrivesCount', { selected: selectedDrives.length, total: availableDrives.length }) }}</p>
            </div>

            <div v-if="indexScope === 'folders'" class="form-group">
              <label>{{ $t('app.indexPathsLabel') }}</label>
              <div class="path-list">
                <div v-for="(path, idx) in indexPaths" :key="idx" class="path-item">
                  <span class="path-text">{{ path }}</span>
                  <button class="btn-icon btn-remove" @click="removeIndexPath(idx)">×</button>
                </div>
                <div v-if="indexPaths.length === 0" class="path-empty">{{ $t('app.indexPathsEmpty') }}</div>
              </div>
              <button class="btn btn-secondary btn-sm" @click="addIndexPath" style="margin-top: 10px;">
                + {{ $t('app.addFolder') }}
              </button>
            </div>

            <div class="form-group">
              <label>{{ $t('app.threadCountLabel') }}</label>
              <select v-model.number="threadCount" class="form-control">
                <option :value="4">{{ $t('app.threadsRecommended', { count: 4 }) }}</option>
                <option :value="8">{{ $t('app.threadsCount', { count: 8 }) }}</option>
                <option :value="12">{{ $t('app.threadsCount', { count: 12 }) }}</option>
                <option :value="16">{{ $t('app.threadsCount', { count: 16 }) }}</option>
              </select>
              <p class="action-hint">{{ $t('app.threadCountHint') }}</p>
            </div>

            <div class="form-group">
              <label>{{ $t('app.resultsPerPageLabel') }}</label>
              <select v-model.number="resultsPerPage" class="form-control">
                <option :value="10">{{ $t('app.itemsCount', { count: 10 }) }}</option>
                <option :value="20">{{ $t('app.itemsRecommended', { count: 20 }) }}</option>
                <option :value="30">{{ $t('app.itemsCount', { count: 30 }) }}</option>
                <option :value="50">{{ $t('app.itemsCount', { count: 50 }) }}</option>
              </select>
              <p class="action-hint">{{ $t('app.resultsPerPageHint') }}</p>
            </div>

            <div class="form-group">
              <label>{{ $t('app.indexActionsLabel') }}</label>
              <div class="index-actions-inline">
                <button class="btn btn-primary" :disabled="indexing" @click="handleUpdateIndex">
                  {{ indexing ? $t('app.indexingNow') : $t('app.updateIndex') }}
                </button>
                <button class="btn btn-secondary" :disabled="indexing" @click="showRebuildConfirm = true">
                  {{ $t('app.rebuildIndex') }}
                </button>
              </div>
              <p class="action-hint">{{ $t('app.indexActionsHint') }}</p>
            </div>

            <div class="index-status-bar" :class="indexStatusType">
              <span class="status-dot-sm"></span>
              <span>{{ indexStatusLabel }}</span>
              <span v-if="indexProgress > 0 && indexProgress < 100" class="status-progress">{{ indexProgress }}%</span>
            </div>
            <div v-if="indexing" class="index-progress-bar">
              <div class="progress-fill" :style="{ width: indexProgress + '%' }"></div>
            </div>

            <!-- 语义索引存储维护与知识库备份已迁至【数据管理】 -->

            <!-- 向量索引构建参数与重建入口（从智能工坊插件页签迁入；参数运行中可热改） -->
            <VectorIndexCard />
          </div>

          <div v-if="showRebuildConfirm" class="modal-overlay" @click.self="showRebuildConfirm = false">
            <div class="modal-card">
              <h3>{{ $t('app.confirmRebuildTitle') }}</h3>
              <i18n-t keypath="app.confirmRebuildBody" tag="p" scope="global">
                <template #strong><strong>{{ $t('app.clearAllIndexData') }}</strong></template>
              </i18n-t>
              <p>{{ $t('app.rebuildConfiguredPaths', { count: indexPaths.length }) }}</p>
              <div class="modal-actions">
                <button class="btn btn-secondary" @click="showRebuildConfirm = false">{{ $t('common.cancel') }}</button>
                <button class="btn btn-danger" @click="handleRebuildIndex">{{ $t('app.confirmRebuild') }}</button>
              </div>
            </div>
          </div>
          <div v-else-if="settingsMenu === 'watcher'" class="settings-section">
            <h2>{{ $t('app.settingsWatcher') }}</h2>

            <div class="form-group">
              <label>{{ $t('app.watchDirsLabel') }}</label>
              <div class="path-list">
                <div v-for="(path, idx) in watchPaths" :key="idx" class="path-item">
                  <span class="path-text">{{ path }}</span>
                  <button class="btn-icon btn-remove" @click="removeWatchPath(idx)">×</button>
                </div>
                <div v-if="watchPaths.length === 0" class="path-empty">{{ $t('app.watchDirsEmpty') }}</div>
              </div>
              <button class="btn btn-secondary btn-sm" @click="addWatchPath" style="margin-top: 10px;">
                + {{ $t('app.addWatchDir') }}
              </button>
            </div>

            <div class="form-group">
              <label>{{ $t('app.excludeRulesLabel') }}</label>
              <div class="path-list">
                <div v-for="(rule, idx) in watcherExcludes" :key="idx" class="path-item">
                  <span class="path-text">{{ rule }}</span>
                  <button class="btn-icon btn-remove" @click="removeWatcherExclude(idx)">×</button>
                </div>
                <div v-if="watcherExcludes.length === 0" class="path-empty">{{ $t('app.excludeRulesEmpty') }}</div>
              </div>
              <div style="display: flex; gap: 8px; margin-top: 10px;">
                <input
                  v-model="newExcludeRule"
                  class="form-control"
                  :placeholder="$t('app.excludeRulePlaceholder')"
                  style="flex: 1;"
                  @keyup.enter="addWatcherExclude"
                />
                <button class="btn btn-secondary btn-sm" @click="addWatcherExclude">+ {{ $t('app.excludeRuleAdd') }}</button>
              </div>
              <p class="action-hint">{{ $t('app.excludeRulesHint') }}</p>
            </div>

            <div class="form-group">
              <button class="btn btn-secondary btn-sm" :disabled="cleaningIndex" @click="showCleanupConfirm = true">
                {{ cleaningIndex ? $t('app.cleanupInvalidBtnBusy') : $t('app.cleanupInvalidBtn') }}
              </button>
              <p v-if="cleanupResultText" class="action-hint">{{ cleanupResultText }}</p>
            </div>

            <div v-if="showCleanupConfirm" class="modal-overlay" @click.self="showCleanupConfirm = false">
              <div class="modal-card">
                <h3>{{ $t('app.cleanupInvalidTitle') }}</h3>
                <p>{{ $t('app.cleanupInvalidBody') }}</p>
                <div class="modal-actions">
                  <button class="btn btn-secondary" @click="showCleanupConfirm = false">{{ $t('common.cancel') }}</button>
                  <button class="btn btn-danger" @click="handleCleanupInvalid">{{ $t('app.cleanupInvalidConfirm') }}</button>
                </div>
              </div>
            </div>

            <div class="form-group">
              <label>{{ $t('app.watcherToggleLabel') }}</label>
              <button
                class="btn"
                :class="watcherRunning ? 'btn-secondary' : 'btn-primary'"
                :disabled="watcherToggling"
                @click="toggleWatcher"
              >
                {{ watcherToggling ? $t('common.processing') : (watcherRunning ? $t('app.disableWatcher') : $t('app.enableWatcher')) }}
              </button>
              <p class="action-hint">{{ $t('app.watcherHint') }}</p>
            </div>

            <div class="watcher-status-bar" :class="watcherStatusType">
              <span class="status-dot-sm"></span>
              <span>{{ watcherStatusLabel }}</span>
            </div>

            <div class="form-group" style="margin-top: 8px;">
              <label>{{ $t('app.watcherLogsLabel') }}</label>
              <div class="watcher-log-panel">
                <div v-if="watcherLogs.length === 0" class="watcher-log-empty">{{ $t('app.watcherLogsEmpty') }}</div>
                <div v-else class="watcher-log-list">
                  <div v-for="(log, idx) in watcherLogs.slice(-30)" :key="idx" class="watcher-log-item">
                    <span class="watcher-log-time">{{ log.time }}</span>
                    <span class="watcher-log-event" :class="(log.event || '').toLowerCase()">{{ log.event }}</span>
                    <span class="watcher-log-path" :title="log.path">{{ log.path || log.message }}</span>
                  </div>
                </div>
              </div>
            </div>
          </div>
          <div v-else-if="settingsMenu === 'mediafilter'" class="settings-section">
            <h2>{{ $t('app.settingsMediaFilter') }}</h2>
            <MediaFilterSettings />
          </div>
          <div v-else-if="settingsMenu === 'theme'" class="settings-section">
            <h2>{{ $t('app.settingsTheme') }}</h2>
            <div class="theme-list">
              <div
                v-for="theme in availableThemes"
                :key="theme.id"
                class="theme-card"
                :class="{ active: currentThemeID === theme.id }"
                @click="switchTheme(theme.id)"
              >
                <div class="theme-preview" :style="{ background: getThemePreviewBg(theme.id) }">
                  <div class="theme-preview-accent" :style="{ background: getThemePreviewAccent(theme.id) }"></div>
                </div>
                <div class="theme-info">
                  <span class="theme-name">{{ theme.name }}</span>
                  <span v-if="currentThemeID === theme.id" class="theme-active-badge">{{ $t('app.themeActive') }}</span>
                </div>
              </div>
            </div>
          </div>
          <div v-else-if="settingsMenu === 'language'" class="settings-section">
            <h2>{{ $t('language.title') }}</h2>
            <div class="form-group">
              <label>{{ $t('language.label') }}</label>
              <div class="scope-tabs">
                <button class="scope-tab" :class="{ active: languageOverride === 'system' }" @click="changeLanguage('system')">{{ $t('language.system') }}</button>
                <button class="scope-tab" :class="{ active: languageOverride === 'zh-CN' }" @click="changeLanguage('zh-CN')">{{ $t('language.zhCN') }}</button>
                <button class="scope-tab" :class="{ active: languageOverride === 'en-US' }" @click="changeLanguage('en-US')">{{ $t('language.enUS') }}</button>
              </div>
              <p class="action-hint">{{ $t('language.hint') }}</p>
              <p class="action-hint">{{ $t('language.current') }}：{{ $t('language.' + (activeLocale === 'zh-CN' ? 'zhCN' : 'enUS')) }}</p>
            </div>
          </div>
          <ConfigPage v-else-if="settingsMenu === 'llm'" />
          <div v-else-if="settingsMenu === 'storagedoctor'" class="settings-section">
            <h2>{{ $t('app.settingsStorageDoctor') }}</h2>
            <StorageDoctor />
          </div>
          <div v-else-if="settingsMenu === 'datamgmt'" class="settings-section">
            <h2>{{ $t('app.settingsDataMgmt') }}</h2>
            <!-- 主库快照、向量存储维护、知识库备份统一放在数据管理 -->
            <div class="settings-card-stack">
              <DataManagementCard />
              <VectorStorageCard />
            </div>
          </div>
          <div v-else-if="settingsMenu === 'logupload'" class="settings-section">
            <h2>{{ $t('app.settingsLogUpload') }}</h2>
            <LogUploadSettings />
          </div>
          <div v-else-if="settingsMenu === 'about'" class="settings-section">
            <h2>{{ $t('app.settingsAbout') }}</h2>
            <div class="about-card">
              <h1>{{ $t('app.appName') }}</h1>
              <p class="version">
                {{ $t('app.versionLabel', { version: appVersion }) }}
                <button
                  class="btn btn-secondary btn-sm"
                  :disabled="checkingUpdate"
                  @click="checkForUpdate(true)"
                  style="margin-left: 10px;"
                >
                  {{ checkingUpdate ? $t('common.checking') : $t('app.checkUpdate') }}
                </button>
              </p>
              <p v-if="checkResultText" class="update-check-result" :class="checkResultType">
                {{ checkResultText }}
                <button v-if="updateInfo && updateInfo.has_update" class="btn btn-primary btn-sm" @click="showUpdateModal = true" style="margin-left: 8px;">{{ $t('app.updateNow') }}</button>
              </p>
              <p class="description">{{ $t('app.aboutDescription') }}</p>
              <p class="tagline">{{ $t('app.aboutTagline') }}</p>
              <div class="about-info">
                <h3>{{ $t('app.aboutCreditsTitle') }}</h3>
                <ul>
                  <li>{{ $t('app.aboutTechStack') }}</li>
                  <li>{{ $t('app.aboutAssistTool') }}</li>
                  <li>{{ $t('app.aboutLicense') }}</li>
                </ul>
                <p class="about-note">{{ $t('app.aboutNote') }}</p>
                <h3>{{ $t('app.aboutMoreInfo') }}</h3>
                <ul>
                  <li>{{ $t('app.privacyPolicyLabel') }}<a class="about-link" @click="openPrivacyPolicy">{{ $t('app.privacyPolicyLink') }}</a></li>
                  <li>{{ $t('app.officialSite') }}<a href="https://xunji.hechugui.top/" target="_blank" class="about-link">https://xunji.hechugui.top/</a></li>
                  <li>{{ $t('app.openSourceRepo') }}<a href="https://gitee.com/mbb180/hechugui" target="_blank" class="about-link">https://gitee.com/mbb180/hechugui</a></li>
                  <li>{{ $t('app.projectBlog') }}<a href="https://www.hechugui.top/" target="_blank" class="about-link">https://www.hechugui.top/</a></li>
                  <li>{{ $t('app.bugFeedback') }}<a :href="FEEDBACK_URL" target="_blank" class="about-link">{{ $t('app.feishuDoc') }}</a></li>
                </ul>
                <p class="about-copyright">{{ $t('app.aboutCopyright') }}</p>
              </div>
            </div>
          </div>
        </div>
      </div>

      <div v-else-if="currentPage === 'plugin'" class="two-column-page" :class="{ 'store-mode': pluginMenu === 'store' }">
        <aside class="left-sidebar">
          <nav class="sidebar-nav">
            <button class="sidebar-item" :class="{ active: pluginMenu === 'store' }" @click="pluginMenu = 'store'">{{ $t('app.pluginStore') }}</button>
            <button class="sidebar-item sidebar-parent" :class="{ active: installedPlugins.some(p => p.id === pluginMenu), expanded: pluginManageExpanded }" @click="pluginManageExpanded = !pluginManageExpanded">
              <span class="sidebar-arrow">{{ pluginManageExpanded ? '▾' : '▸' }}</span>
              {{ $t('app.pluginManage') }}
            </button>
            <div v-show="pluginManageExpanded" class="sidebar-children">
              <button
                v-for="p in installedPlugins"
                :key="p.id"
                class="sidebar-item sidebar-child-item"
                :class="{ active: pluginMenu === p.id }"
                @click="pluginMenu = p.id"
              >
                {{ p.aliasOf === 'vector' && p.id === 'vector' ? $t('app.smartWorkshopName') : p.name }}
                <span class="sidebar-child-state" :class="getStateClass(p.state)">{{ getStateName(p.state) }}</span>
              </button>
              <div v-if="installedPlugins.length === 0" class="sidebar-empty">
                {{ pluginLoadError ? $t('app.pluginListLoadFailed', { error: pluginLoadError }) : $t('app.noInstalledPlugins') }}
                <button v-if="pluginLoadError" class="sidebar-empty-retry" @click.stop="loadInstalledPlugins">{{ $t('app.pluginListRetry') }}</button>
              </div>
            </div>
          </nav>
        </aside>
        <div class="right-content">
          <div v-if="pluginMenu === 'store'" class="plugin-section">
            <PluginStorePage @open-policy="openPrivacyPolicy" />
          </div>
          <div v-else class="plugin-section">
            <PluginDetailPage :plugin-id="pluginMenu" />
          </div>
        </div>
      </div>

      <HelpPage v-else-if="currentPage === 'help'" />

      <div v-else-if="currentPage === 'holomedia'" class="holomedia-page">
        <HolomediaPage />
      </div>
      <div v-else-if="currentPage === 'knowledge'" class="knowledge-page">
        <KnowledgeBasePage ref="knowledgePageRef" />
      </div>
    </main>

    <UpdateDialog :app-version="appVersion" />

    <StatusBar :variant="isNovaStart ? 'nova' : 'default'" />
    <!-- AI 分项授权弹窗：全局唯一挂载点，所有主题 / 入口共用 -->
    <AIConsentDialog
      :visible="aiConsentVisible"
      :checked="aiConsentChecked"
      :busy="aiConsentBusy"
      :policy-url="aiPolicyURL"
      @update:checked="aiConsentChecked = $event"
      @confirm="confirmAIConsent"
      @cancel="cancelAIConsent"
    />

    <!-- AI 动作确认弹窗（阶段三·阶梯三）：全局挂载，与主题无关；无待确认动作时不渲染 -->
    <AIActionConfirm />

    <NoticeDetailDialog :notice="noticeDetail" @close="closeNoticeDetail" @action="handleNoticeAction" />

    <CloseConfirmDialog />

    <!-- 沉淀为 Wiki：判重冲突三选一 + 结果轻提示（点击提示可跳转到知识库文档） -->
    <WikiSinkDialog
      :visible="wikiSinkDialogVisible"
      :busy="wikiSinkBusy"
      :conflict="wikiSinkConflict"
      :toast="wikiSinkToast"
      @choose="chooseWikiSinkMode"
      @close="closeWikiSinkDialog"
      @open-doc="openSunkWikiDoc"
      @dismiss-toast="dismissWikiSinkToast"
    />

    <GlobalAlertDialog />

    <!-- 全应用统一预览弹层（搜索文件 / 知识库文档 / 笔记 / AI 引用共用一套，见 usePreview） -->
    <PreviewHost />

    <PrivacyConsentDialog
      :visible="showGlobalPrivacyDialog"
      :checked="globalConsentChecked"
      :busy="privacyBusy"
      @update:checked="globalConsentChecked = $event"
      @agree="handleGlobalConsentAgree"
      @decline="handleGlobalConsentDecline"
      @open-policy="openPrivacyPolicy"
    />

    <PrivacyPolicyDialog
      :visible="showPrivacyPolicyDialog"
      :policy-version="privacyStatus.policy_version"
      :online-url="privacyStatus.policy_url"
      @close="showPrivacyPolicyDialog = false"
      @open-online="openPrivacyPolicyOnline"
    />

    <!-- 拾趣套件抽屉：全局常驻入口，不随主题更换消失 -->
    <PickupDrawer />

    <!-- 应用内通知提示（P2/P3）：订阅 Go 端 notification:toast -->
    <NotificationToastHost @navigate="handleNotificationNavigate" />
  </div>
</template>

<script lang="ts">
function getThemePreviewBg(themeId: string): string {
  const bgMap: Record<string, string> = {
    'baidu': '#ffffff',
    'baidu-dark': '#1a1d23',
    'nova': 'linear-gradient(160deg, #0a1214 0%, #0e1a1c 40%, #12252a 100%)'
  }
  return bgMap[themeId] || '#ffffff'
}

function getThemePreviewAccent(themeId: string): string {
  const accentMap: Record<string, string> = {
    'baidu': '#1677ff',
    'nova': '#35e0c0'
  }
  return accentMap[themeId] || '#1677ff'
}
</script>
