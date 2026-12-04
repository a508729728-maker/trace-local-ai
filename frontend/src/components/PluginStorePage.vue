<script lang="ts" setup>
/**
 * PluginStorePage - 插件商城（原生详细列表）
 *
 * 以详细列表（非宫格、非 iframe）方式展示云端商城插件目录：
 * 每行展示 图标 / 名称 / 分类 / 作者 / 版本 / 安装量 / 价格 / 运营标识 / 描述，
 * 并在行内直接提供「安装」「更新」操作按钮。
 *
 * 数据来源：GetStoreCatalog()（全部来自云端商城，本地不内置商城插件）
 * 安装/升级：InstallFromStore() / UpgradeFromStore()
 * 登录/注册：StoreLogin() / StoreRegister() / StoreLogout()
 */
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useToast } from '../composables/useToast'
import {
  StoreLogin,
  StoreRegister,
  StoreLogout,
  GetStoreLoginStatus,
  CheckMarketplaceHealth,
  InstallFromStore,
  GetStoreCatalog,
  OpenStoreInBrowser,
  UpgradeFromStore,
  ConsumeInstallWarning,
} from '../../wailsjs/go/app/PluginStoreService'
import { IsLocalImportSupported, ImportPluginFromLocalZip, CheckRetiredData, RestoreRetiredData, DiscardRetiredData } from '../../wailsjs/go/app/PluginInstallService'
import type { plugin } from '../../wailsjs/go/models'
import { EventsOn, EventsOff } from '../../wailsjs/runtime/runtime'
import { getShortErrorMessage } from '../composables/useErrorHandler'

const { t, locale } = useI18n()

/** 打开本地《隐私政策》全文（由 App 统一渲染内置弹窗，离线可读） */
const emit = defineEmits<{
  (e: 'open-policy'): void
}>()

const DEFAULT_URL = 'https://chajian.hechugui.top'

interface StoreHealth {
  reachable: boolean
  service?: string
  serverVersion?: string
  apiVersion?: string
  compatible?: boolean
  clientApiVersion?: string
  message: string
}

const catalog = ref<plugin.StoreItem[]>([])
const loadingCatalog = ref(false)
const catalogError = ref('')

// 登录态 / 注册
const storeLoggedIn = ref(false)
const storeUser = ref('')
const showAuthDialog = ref(false)
const authMode = ref<'login' | 'register'>('login')
const loginUsername = ref('')
const loginPassword = ref('')
const registerUsername = ref('')
const registerPassword = ref('')
const registerNickname = ref('')
const authBusy = ref(false)

// 商城连接状态
const storeHealth = ref<StoreHealth | null>(null)
const healthChecking = ref(false)

// 行内操作状态：正在安装/升级的插件 id
const operatingId = ref('')
/** 安装进度（后端事件 plugin:install-progress：下载/验签/解压/注册/加载） */
const installProgress = ref<{ id: string; stage: string; percent: number } | null>(null)

/** 安装阶段文案（下载阶段带百分比） */
function installStageText(p: { stage: string; percent: number }): string {
  switch (p.stage) {
    case 'download':
      return t('pluginStore.installStageDownload', { percent: Math.max(p.percent, 0) })
    case 'verify':
      return t('pluginStore.installStageVerify')
    case 'extract':
      return t('pluginStore.installStageExtract')
    case 'register':
      return t('pluginStore.installStageRegister')
    case 'load':
      return t('pluginStore.installStageLoad')
    case 'done':
      return t('pluginStore.installStageDone')
    case 'failed':
      return t('pluginStore.installStageFailed')
    default:
      return ''
  }
}

const INSTALL_PROGRESS_EVENT = 'plugin:install-progress'

function handleInstallProgress(p: { plugin_id?: string; stage?: string; percent?: number } | null) {
  if (!p || !p.plugin_id || !p.stage) return
  installProgress.value = { id: String(p.plugin_id), stage: String(p.stage), percent: Number(p.percent ?? 0) }
  // 成功/失败后短暂保留结果，再清空（失败时由 toast 承担主要提示）
  if (p.stage === 'done' || p.stage === 'failed') {
    setTimeout(() => {
      installProgress.value = null
    }, p.stage === 'done' ? 1500 : 4000)
  }
}

// 本地导入（测试版功能）：正式版构建关闭，入口隐藏
const localImportSupported = ref(false)
const importing = ref(false)

// 描述展开
const expandedDesc = ref<Record<string, boolean>>({})

const { toastMsg, toastType, showToast } = useToast(3000, 6000)

// ===== 商城分项授权（合规 opt-in：首次进入插件商城须单独同意账号/订单数据规则） =====
const showStoreConsent = ref(false)
const storeConsentChecked = ref(false)
const storeConsentBusy = ref(false)
const storeBlocked = ref(false) // 未授权时商城处于锁定态（不加载任何联网数据）
let storeConsented = false // 进程内缓存：已授权后不再重复弹窗

/** 校验商城分项授权；未授权 → 弹出单独授权弹窗并拦截商城联网加载 */
async function ensureStoreConsent(): Promise<boolean> {
  if (storeConsented) return true
  try {
    const PrivacyService = await import('../../wailsjs/go/app/PrivacyService')
    const st = await PrivacyService.GetStatus()
    storeConsented = !!st.store_consented
  } catch (err) {
    console.error('Failed to load store consent status:', err)
  }
  if (!storeConsented) {
    storeBlocked.value = true
    showStoreConsent.value = true
    return false
  }
  storeBlocked.value = false
  return true
}

/** 打开本地完整隐私政策（内置弹窗，离线可读） */
function openStorePolicy() {
  emit('open-policy')
}

/** 同意商城分项授权后加载商城数据 */
async function confirmStoreConsent() {
  if (!storeConsentChecked.value || storeConsentBusy.value) return
  storeConsentBusy.value = true
  try {
    const PrivacyService = await import('../../wailsjs/go/app/PrivacyService')
    await PrivacyService.ConsentFeature('store')
    storeConsented = true
    storeBlocked.value = false
    showStoreConsent.value = false
    await loadStoreData()
  } catch (err) {
    console.error('Store consent failed:', err)
    showToast(t('pluginStore.consentFailed'), 'error')
  } finally {
    storeConsentBusy.value = false
  }
}

/** 暂不授权：商城保持锁定态 */
function cancelStoreConsent() {
  showStoreConsent.value = false
  storeBlocked.value = true
}

/** 重新弹出商城授权弹窗（锁定态下点击入口按钮时） */
function retryStoreConsent() {
  showStoreConsent.value = true
}

const healthClass = computed(() => {
  if (healthChecking.value) return 'health-checking'
  if (!storeHealth.value) return 'health-down'
  if (!storeHealth.value.reachable) return 'health-down'
  return storeHealth.value.compatible === false ? 'health-warn' : 'health-ok'
})

const healthText = computed(() => {
  if (healthChecking.value) return t('pluginStore.healthChecking')
  if (!storeHealth.value) return t('pluginStore.healthNotConnected')
  if (!storeHealth.value.reachable) return t('pluginStore.healthUnreachable')
  return storeHealth.value.compatible === false ? t('pluginStore.healthIncompatible') : t('pluginStore.healthConnected')
})

/** 安装/升级完成提示：若本次走了降级（如原地覆盖、无 .bak 回滚点），优先展示 warning */
async function finishInstallToast(pluginID: string, successKey: string) {
  let warning = ''
  try {
    warning = (await ConsumeInstallWarning(pluginID)) || ''
  } catch {
    warning = ''
  }
  showToast(warning || t(successKey), warning ? 'warning' : 'success')
}

onMounted(async () => {
  EventsOn(INSTALL_PROGRESS_EVENT, handleInstallProgress)
  // 本地导入为测试版功能：正式版构建返回 false，隐藏入口
  try {
    localImportSupported.value = !!(await IsLocalImportSupported())
  } catch {
    localImportSupported.value = false
  }
  // 合规拦截：首次进入插件商城须先完成商城分项授权，否则不发起任何商城联网请求
  if (!(await ensureStoreConsent())) {
    return
  }
  await loadStoreData()
})

// ==================== 本地导入（测试版功能，正式版关闭） ====================

/** 选择本地插件 zip 导入安装：复用商城安装的原子解压/注册/加载流程 */
async function handleLocalImport() {
  if (!localImportSupported.value || importing.value) return
  importing.value = true
  try {
    const res = await ImportPluginFromLocalZip()
    if (res?.canceled) return
    // P2-2：导入/升级若降级为原地覆盖，后端回传 warning，优先展示
    const warning: string = res?.warning || ''
    showToast(warning || t('pluginStore.importSuccess'), warning ? 'warning' : 'success')
    await loadCatalog()
    // 本地导入（含升级）完成后：检测该插件是否有卸载时留存的数据，有则询问恢复
    const importedID: string = res?.plugin_id || ''
    if (importedID) {
      const matched = catalog.value.find(it => it.id === importedID)
      await maybeOfferRestore({ id: importedID, name: matched?.name || importedID })
    }
  } catch (err) {
    showToast(getShortErrorMessage(err, t('pluginStore.opLocalImport')), 'error')
  } finally {
    importing.value = false
  }
}

onUnmounted(() => {
  EventsOff(INSTALL_PROGRESS_EVENT)
  if (toastTimer) clearTimeout(toastTimer)
})

/** 加载商城全部联网数据（登录态 / 健康检查 / 目录） */
async function loadStoreData() {
  await Promise.all([loadLoginStatus(), checkHealth(), loadCatalog()])
}

// ==================== 健康检查 ====================

async function checkHealth() {
  healthChecking.value = true
  try {
    storeHealth.value = (await CheckMarketplaceHealth()) as StoreHealth | null
  } catch (err) {
    storeHealth.value = { reachable: false, message: getShortErrorMessage(err, t('pluginStore.opHealthCheck')) }
  } finally {
    healthChecking.value = false
  }
}

function openInBrowser() {
  OpenStoreInBrowser(DEFAULT_URL).catch(() => {
    window.open(DEFAULT_URL, '_blank')
  })
}

// ==================== 登录 / 注册 ====================

async function loadLoginStatus() {
  try {
    const st = await GetStoreLoginStatus()
    storeLoggedIn.value = !!st?.loggedIn
    storeUser.value = st?.username || ''
  } catch {
    storeLoggedIn.value = false
    storeUser.value = ''
  }
}

async function openLoginDialog() {
  // 合规拦截：未同意商城分项授权前不允许发起登录（涉及账号数据传输）
  if (!(await ensureStoreConsent())) {
    return
  }
  authMode.value = 'login'
  showAuthDialog.value = true
}

async function openRegisterDialog() {
  if (!(await ensureStoreConsent())) {
    return
  }
  authMode.value = 'register'
  showAuthDialog.value = true
}

function switchAuthMode() {
  authMode.value = authMode.value === 'login' ? 'register' : 'login'
}

async function handleLogin() {
  const username = loginUsername.value.trim()
  if (!username || !loginPassword.value) {
    showToast(t('pluginStore.errUsernamePasswordRequired'), 'error')
    return
  }
  authBusy.value = true
  try {
    await StoreLogin(username, loginPassword.value)
    showToast(t('pluginStore.loginSuccess'), 'success')
    showAuthDialog.value = false
    loginPassword.value = ''
    await loadLoginStatus()
  } catch (err) {
    showToast(getShortErrorMessage(err, t('pluginStore.opLogin')), 'error')
  } finally {
    authBusy.value = false
  }
}

async function handleRegister() {
  const username = registerUsername.value.trim()
  if (!username || !registerPassword.value) {
    showToast(t('pluginStore.errUsernamePasswordRequired'), 'error')
    return
  }
  if (registerPassword.value.length < 6) {
    showToast(t('pluginStore.errPasswordTooShort'), 'error')
    return
  }
  authBusy.value = true
  try {
    await StoreRegister(username, registerPassword.value, registerNickname.value.trim())
    showToast(t('pluginStore.registerSuccess'), 'success')
    showAuthDialog.value = false
    registerPassword.value = ''
    await loadLoginStatus()
  } catch (err) {
    showToast(getShortErrorMessage(err, t('pluginStore.opRegister')), 'error')
  } finally {
    authBusy.value = false
  }
}

async function handleLogout() {
  try {
    await StoreLogout()
    showToast(t('pluginStore.logoutSuccess'), 'success')
  } catch (err) {
    showToast(getShortErrorMessage(err, t('pluginStore.opLogout')), 'error')
  }
  await loadLoginStatus()
}

// ==================== 目录加载 ====================

async function loadCatalog() {
  loadingCatalog.value = true
  catalogError.value = ''
  try {
    catalog.value = (await GetStoreCatalog()) || []
  } catch (err) {
    catalogError.value = getShortErrorMessage(err, t('pluginStore.opLoadCatalog'))
    catalog.value = []
  } finally {
    loadingCatalog.value = false
  }
}

async function refresh() {
  if (!(await ensureStoreConsent())) {
    return
  }
  await loadStoreData()
}

// ==================== 行内操作：安装 / 更新 ====================

/** 归一化版本号用于比较（去掉前导 v/V 与首尾空白） */
function normalizeVersion(v: string | undefined | null): string {
  if (!v) return ''
  return String(v).trim().replace(/^[vV]/, '')
}

/** 语义化版本比较：按"."分段逐段数值比较（"0.2.9">"0.2.6"，"0.2.10">"0.2.9"），a>b 返回 1，a<b 返回 -1，相等返回 0 */
function compareVersions(a: string, b: string): number {
  if (!a && !b) return 0
  if (!a) return -1
  if (!b) return 1
  const pa = a.split('.').map(n => parseInt(n, 10) || 0)
  const pb = b.split('.').map(n => parseInt(n, 10) || 0)
  const len = Math.max(pa.length, pb.length)
  for (let i = 0; i < len; i++) {
    const na = pa[i] || 0
    const nb = pb[i] || 0
    if (na > nb) return 1
    if (na < nb) return -1
  }
  return 0
}

/** 展示版本文本：已安装显示本地版本，未安装显示云端最新版本（无则显示本地版本） */
function displayVersion(item: plugin.StoreItem): string {
  if (item.installed) {
    const v = normalizeVersion(item.version)
    return v ? t('pluginStore.versionInstalled', { version: v }) : t('pluginStore.versionInstalledShort')
  }
  const v = normalizeVersion(item.latest_version) || normalizeVersion(item.version)
  return v ? 'v' + v : ''
}

/** 是否有可更新版本（已安装且云端最新版本严格高于本地版本；云端更低视为本地领先，不提示更新） */
function hasUpdate(item: plugin.StoreItem): boolean {
  if (!item.installed) return false
  const latest = normalizeVersion(item.latest_version)
  if (!latest) return false
  return compareVersions(latest, normalizeVersion(item.version)) > 0
}

/** 价格文案：免费插件显示「免费」，付费显示 ¥xx.xx（无现价则显示原价） */
function displayPrice(item: plugin.StoreItem): string {
  if (item.price_type === 'paid') {
    const price = item.price ?? item.original_price ?? 0
    return price > 0 ? '¥' + Number(price).toFixed(2) : t('pluginStore.paid')
  }
  return t('pluginStore.free')
}

/** 安装量文案：≥1万 显示 x.x万 */
function displayInstallCount(item: plugin.StoreItem): string {
  const n = item.install_count || 0
  if (n >= 10000) {
    // 中文按「万」展示（与改造前一致），其他语言折算为「K」
    const isZh = locale.value.startsWith('zh')
    return t('pluginStore.installCount', {
      count: isZh ? (n / 10000).toFixed(1) : String(Math.round(n / 1000)),
    })
  }
  return n > 0 ? String(n) : ''
}

/** 图标：优先云端图片，无则用 emoji */
function iconSrc(item: plugin.StoreItem): string {
  return item.icon_url || ''
}

function isEmojiIcon(item: plugin.StoreItem): boolean {
  return !item.icon_url && !!item.icon
}

/** 卡片唯一键：同一插件的全量版/轻量版在商城中是两条记录、两张卡片 */
function cardKey(item: plugin.StoreItem): string {
  return `${item.id}::${item.variant || 'full'}`
}

/** 同一插件在商城中是否有多条变体记录：只有多包插件才展示变体徽标，避免所有卡片都挂「全量版」 */
const variantCounts = computed(() => {
  const counts = new Map<string, number>()
  for (const it of catalog.value) {
    counts.set(it.id, (counts.get(it.id) || 0) + 1)
  }
  return counts
})

function hasMultipleVariants(item: plugin.StoreItem): boolean {
  return (variantCounts.value.get(item.id) || 0) > 1
}

/** 按变体标识取展示名（云端未下发 variant_name 时使用） */
function variantLabelOf(variant?: string): string {
  return (variant || 'full') === 'lite' ? t('pluginStore.variantLite') : t('pluginStore.variantFull')
}

/** 变体展示名（优先用云端下发的 variant_name，缺失时按 variant 兜底） */
function variantLabel(item: plugin.StoreItem): string {
  return item.variant_name || variantLabelOf(item.variant)
}

/** 变体互斥：本地已安装同一插件的「另一个」变体（两个变体共用目录与注册键，不能共存） */
function variantConflict(item: plugin.StoreItem): boolean {
  const installed = item.installed_variant
  if (!installed) return false
  return installed !== (item.variant || 'full')
}

/** 安装包体积文案 */
function displayFileSize(item: plugin.StoreItem): string {
  const bytes = item.file_size || 0
  if (bytes <= 0) return ''
  const mb = bytes / 1024 / 1024
  const size = mb >= 1024 ? `${(mb / 1024).toFixed(2)} GB` : `${Math.round(mb)} MB`
  return t('pluginStore.metaSize', { size })
}

/** 安装前拦截：已安装另一变体时弹窗提示先卸载，不发起安装 */
function requestInstall(item: plugin.StoreItem) {
  if (variantConflict(item)) {
    conflictTarget.value = item
    return
  }
  void doInstall(item)
}

async function doInstall(item: plugin.StoreItem) {
  operatingId.value = cardKey(item)
  try {
    await InstallFromStore(item.id, item.variant || 'full')
    await loadCatalog()
    await finishInstallToast(item.id, 'pluginStore.installSuccess')
    await maybeOfferRestore(item)
  } catch (err) {
    showToast(getShortErrorMessage(err, t('pluginStore.opInstall')), 'error')
  } finally {
    operatingId.value = ''
  }
}

// ===== 变体互斥提示弹窗（已安装另一变体时，禁止直接覆盖安装） =====
const conflictTarget = ref<plugin.StoreItem | null>(null)

function closeConflictDialog() {
  conflictTarget.value = null
}

// ===== 重装恢复：检测卸载时留存的向量数据，询问用户恢复或清除 =====
const restoreTarget = ref<{ id: string; name: string } | null>(null)

async function maybeOfferRestore(item: { id: string; name: string }) {
  try {
    const retired = await CheckRetiredData(item.id)
    if (retired && retired.length > 0) {
      restoreTarget.value = { id: item.id, name: item.name }
    }
  } catch {
    // 检测失败不影响安装流程
  }
}

async function restoreRetired() {
  const target = restoreTarget.value
  if (!target) return
  restoreTarget.value = null
  try {
    await RestoreRetiredData(target.id)
    showToast(t('pluginStore.restoreSuccess'), 'success')
  } catch (err) {
    showToast(getShortErrorMessage(err, t('pluginStore.opRestoreRetained')), 'error')
  }
}

async function discardRetired() {
  const target = restoreTarget.value
  if (!target) return
  restoreTarget.value = null
  try {
    await DiscardRetiredData(target.id)
    showToast(t('pluginStore.discardSuccess'), 'success')
  } catch (err) {
    showToast(getShortErrorMessage(err, t('pluginStore.opDiscardRetained')), 'error')
  }
}

async function doUpgrade(item: plugin.StoreItem) {
  operatingId.value = cardKey(item)
  try {
    await UpgradeFromStore(item.id, item.variant || 'full')
    await loadCatalog()
    await finishInstallToast(item.id, 'pluginStore.upgradeSuccess')
  } catch (err) {
    showToast(getShortErrorMessage(err, t('pluginStore.opUpgrade')), 'error')
  } finally {
    operatingId.value = ''
  }
}

function toggleDesc(key: string) {
  expandedDesc.value[key] = !expandedDesc.value[key]
}

function isDescExpanded(key: string): boolean {
  return !!expandedDesc.value[key]
}
</script>

<template>
  <div class="plugin-store">
    <!-- 顶部工具条（隐藏商城链接，仅保留状态/登录/刷新；内容区与列表共用全局统一宽度） -->
    <div class="store-toolbar">
      <div class="store-toolbar-inner content-width">
        <span class="tb-title">{{ $t('pluginStore.title') }}</span>
        <span class="tb-health" :class="healthClass">{{ healthText }}</span>
        <template v-if="storeLoggedIn">
          <span class="tb-user" :title="storeUser">👤 {{ storeUser }}</span>
          <button class="tb-btn tb-btn-text" @click="handleLogout">{{ $t('pluginStore.logout') }}</button>
        </template>
        <template v-else>
          <button class="tb-btn tb-btn-text" @click="openLoginDialog">{{ $t('pluginStore.login') }}</button>
          <button class="tb-btn tb-btn-text" @click="openRegisterDialog">{{ $t('pluginStore.register') }}</button>
        </template>
        <div class="tb-actions">
          <button v-if="localImportSupported" class="tb-btn" :disabled="importing" @click="handleLocalImport" :title="$t('pluginStore.localImportTooltip')">
            {{ importing ? $t('pluginStore.localImporting') : $t('pluginStore.localImport') }}
          </button>
          <button class="tb-btn" @click="openInBrowser">{{ $t('pluginStore.openInBrowser') }}</button>
          <button class="tb-btn" :disabled="loadingCatalog" @click="refresh">🔄 {{ $t('common.refresh') }}</button>
        </div>
      </div>
    </div>

    <!-- 目录列表 -->
    <div class="store-body">
      <div v-if="loadingCatalog && catalog.length === 0" class="store-empty">
        <span class="loading-spinner"></span>
        <p>{{ $t('pluginStore.loadingCatalog') }}</p>
      </div>

      <div v-else-if="catalogError && catalog.length === 0" class="store-empty">
        <p class="empty-title">{{ $t('pluginStore.catalogLoadFailed') }}</p>
        <p class="empty-desc">{{ catalogError }}</p>
        <button class="tb-btn" @click="loadCatalog">{{ $t('common.retry') }}</button>
      </div>

      <div v-else-if="storeBlocked && catalog.length === 0" class="store-empty">
        <p class="empty-title">{{ $t('pluginStore.consentRequiredTitle') }}</p>
        <p class="empty-desc">{{ $t('pluginStore.consentRequiredDesc') }}</p>
        <button class="tb-btn" @click="retryStoreConsent">{{ $t('pluginStore.consentAgreeEnter') }}</button>
      </div>

      <div v-else-if="catalog.length === 0" class="store-empty">
        <p class="empty-title">{{ $t('pluginStore.noPluginsTitle') }}</p>
        <p class="empty-desc">{{ $t('pluginStore.noPluginsDesc') }}</p>
      </div>

      <ul v-else class="store-list content-width">
        <li v-for="item in catalog" :key="cardKey(item)" class="store-item">
          <div class="item-icon">
            <img v-if="iconSrc(item)" :src="iconSrc(item)" :alt="item.name" class="icon-img" @error="($event.target as HTMLImageElement).style.display = 'none'" />
            <span v-if="isEmojiIcon(item)" class="icon-emoji">{{ item.icon }}</span>
            <span v-else-if="!iconSrc(item)" class="icon-emoji">📦</span>
          </div>

          <div class="item-main">
            <div class="item-head">
              <span class="item-name">{{ item.name }}</span>
              <span
                v-if="hasMultipleVariants(item)"
                class="badge variant-badge"
                :class="item.variant === 'lite' ? 'variant-lite' : 'variant-full'"
                :title="t('pluginStore.variantTagHint')"
              >{{ variantLabel(item) }}</span>
              <span v-if="item.is_top" class="badge badge-top">{{ $t('pluginStore.badgeTop') }}</span>
              <span v-if="item.is_official" class="badge badge-official">{{ $t('pluginStore.badgeOfficial') }}</span>
              <span v-if="item.is_recommend" class="badge badge-recommend">{{ $t('pluginStore.badgeRecommend') }}</span>
              <span v-if="item.is_hot" class="badge badge-hot">{{ $t('pluginStore.badgeHot') }}</span>
              <span v-if="item.price_type === 'paid'" class="badge badge-paid">{{ $t('pluginStore.paid') }}</span>
              <span v-else class="badge badge-free">{{ $t('pluginStore.free') }}</span>
            </div>

            <div class="item-meta">
              <span v-if="item.category">{{ item.category }}</span>
              <span v-if="item.author">{{ $t('pluginStore.metaAuthor', { name: item.author }) }}</span>
              <span v-if="displayPrice(item)">{{ $t('pluginStore.metaPrice', { price: displayPrice(item) }) }}</span>
              <span v-if="displayInstallCount(item)">{{ $t('pluginStore.metaInstall', { count: displayInstallCount(item) }) }}</span>
              <span v-if="displayVersion(item)">
                {{ $t('pluginStore.metaVersion', { version: displayVersion(item) }) }}
              </span>
              <span v-if="displayFileSize(item)">{{ displayFileSize(item) }}</span>
              <span v-if="item.installed && hasUpdate(item)" class="meta-update">
                {{ $t('pluginStore.metaUpdateTo', { version: item.latest_version }) }}
              </span>
              <span v-if="variantConflict(item)" class="meta-conflict">
                {{ $t('pluginStore.variantConflictMeta', {
                  installed: variantLabelOf(item.installed_variant),
                  target: variantLabel(item),
                }) }}
              </span>
            </div>

            <div v-if="item.description" class="item-desc" :class="{ expanded: isDescExpanded(cardKey(item)) }">
              <span class="desc-text">{{ item.description }}</span>
              <button class="desc-toggle" @click="toggleDesc(cardKey(item))">
                {{ isDescExpanded(cardKey(item)) ? $t('pluginStore.collapse') : $t('pluginStore.expand') }}
              </button>
            </div>
          </div>

          <div class="item-actions">
            <template v-if="!item.installed">
              <button
                class="btn-action btn-install"
                :class="{ 'is-blocked': variantConflict(item) }"
                :disabled="!!operatingId"
                :title="variantConflict(item) ? t('pluginStore.variantConflictMeta', {
                  installed: variantLabelOf(item.installed_variant),
                  target: variantLabel(item),
                }) : ''"
                @click="requestInstall(item)"
              >
                <template v-if="variantConflict(item)">🔒 {{ t('pluginStore.variantBlocked') }}</template>
                <template v-else>{{ operatingId === cardKey(item) ? (installProgress ? installStageText(installProgress) : $t('pluginStore.installing')) : $t('pluginStore.install') }}</template>
              </button>
            </template>
            <template v-else-if="hasUpdate(item)">
              <button
                class="btn-action btn-upgrade"
                :disabled="!!operatingId"
                @click="doUpgrade(item)"
              >
                {{ operatingId === cardKey(item) ? (installProgress ? installStageText(installProgress) : $t('pluginStore.updating')) : $t('pluginStore.update') }}
              </button>
            </template>
            <template v-else>
              <span class="installed-tag">{{ $t('pluginStore.installed') }}</span>
            </template>
          </div>
        </li>
      </ul>
    </div>

    <!-- 变体互斥提示弹窗：同一插件已安装另一变体时，禁止直接覆盖安装 -->
    <div v-if="conflictTarget" class="modal-overlay" @click.self="closeConflictDialog">
      <div class="modal-card">
        <h3>{{ $t('pluginStore.variantSwitchBlockedTitle') }}</h3>
        <p class="login-hint">
          {{
            $t('pluginStore.variantSwitchBlockedDesc', {
              name: conflictTarget.name,
              installed: variantLabelOf(conflictTarget.installed_variant),
              target: variantLabelOf(conflictTarget.variant),
            })
          }}
        </p>
        <div class="modal-actions">
          <button class="tb-btn" @click="closeConflictDialog">{{ $t('pluginStore.conflictAcknowledge') }}</button>
        </div>
      </div>
    </div>

    <!-- 登录/注册弹窗 -->
    <div v-if="showAuthDialog" class="modal-overlay" @click.self="showAuthDialog = false">
      <div class="modal-card">
        <h3>{{ authMode === 'login' ? $t('pluginStore.authTitleLogin') : $t('pluginStore.authTitleRegister') }}</h3>
        <p class="login-hint">
          {{ authMode === 'login' ? $t('pluginStore.authHintLogin') : $t('pluginStore.authHintRegister') }}
        </p>

        <template v-if="authMode === 'register'">
          <label class="login-field">
            <span>{{ $t('pluginStore.fieldNicknameOptional') }}</span>
            <input v-model="registerNickname" type="text" :placeholder="$t('pluginStore.phNickname')" @keyup.enter="handleRegister" />
          </label>
        </template>
        <template v-if="authMode === 'login'">
          <label class="login-field">
            <span>{{ $t('pluginStore.fieldUsername') }}</span>
            <input v-model="loginUsername" type="text" :placeholder="$t('pluginStore.phUsername')" @keyup.enter="handleLogin" />
          </label>
          <label class="login-field">
            <span>{{ $t('pluginStore.fieldPassword') }}</span>
            <input v-model="loginPassword" type="password" :placeholder="$t('pluginStore.phPassword')" @keyup.enter="handleLogin" />
          </label>
        </template>
        <template v-else>
          <label class="login-field">
            <span>{{ $t('pluginStore.fieldUsername') }}</span>
            <input v-model="registerUsername" type="text" :placeholder="$t('pluginStore.phUsername')" @keyup.enter="handleRegister" />
          </label>
          <label class="login-field">
            <span>{{ $t('pluginStore.fieldPassword') }}</span>
            <input v-model="registerPassword" type="password" :placeholder="$t('pluginStore.phPassword')" @keyup.enter="handleRegister" />
          </label>
        </template>

        <div class="modal-actions">
          <button class="btn btn-secondary" :disabled="authBusy" @click="showAuthDialog = false">{{ $t('common.cancel') }}</button>
          <button
            class="btn btn-primary"
            :disabled="authBusy"
            @click="authMode === 'login' ? handleLogin() : handleRegister()"
          >
            {{ authBusy ? $t('pluginStore.authProcessing') : (authMode === 'login' ? $t('pluginStore.login') : $t('pluginStore.register')) }}
          </button>
        </div>

        <div class="auth-switch">
          <span>{{ authMode === 'login' ? $t('pluginStore.authNoAccount') : $t('pluginStore.authHaveAccount') }}</span>
          <button class="btn-link" :disabled="authBusy" @click="switchAuthMode">
            {{ authMode === 'login' ? $t('pluginStore.authGoRegister') : $t('pluginStore.authGoLogin') }}
          </button>
        </div>
      </div>
    </div>

    <!-- 商城分项授权弹窗（合规 opt-in：首次进入商城须单独同意账号/订单数据规则） -->
    <div v-if="showStoreConsent" class="modal-overlay">
      <div class="modal-card privacy-dialog">
        <h3>{{ $t('pluginStore.consentDialogTitle') }}</h3>
        <p class="privacy-dialog-intro">
          <i18n-t keypath="pluginStore.consentIntro" scope="global">
            <template #data><strong>{{ $t('pluginStore.consentIntroData') }}</strong></template>
          </i18n-t>
        </p>
        <div class="privacy-preview">
          <ul>
            <li>{{ $t('pluginStore.consentItem1') }}</li>
            <li>{{ $t('pluginStore.consentItem2') }}</li>
            <li>{{ $t('pluginStore.consentItem3') }}</li>
          </ul>
        </div>
        <p class="privacy-dialog-link">
          {{ $t('pluginStore.policyPrefix') }}
          <a class="privacy-dialog-anchor" @click="openStorePolicy">{{ $t('pluginStore.policyViewFull') }}</a>
        </p>
        <label class="privacy-consent-check">
          <input type="checkbox" v-model="storeConsentChecked" />
          <span>{{ $t('pluginStore.consentAgree') }}</span>
        </label>
        <div class="modal-actions">
          <button class="btn btn-secondary" :disabled="storeConsentBusy" @click="cancelStoreConsent">{{ $t('pluginStore.consentNotNow') }}</button>
          <button class="btn btn-primary" :disabled="!storeConsentChecked || storeConsentBusy" @click="confirmStoreConsent">{{ $t('pluginStore.consentAgreeEnter') }}</button>
        </div>
      </div>
    </div>

    <!-- 重装恢复询问：检测到卸载时留存的向量数据 -->
    <div v-if="restoreTarget" class="modal-overlay" @click.self="restoreTarget = null">
      <div class="modal-card">
        <h3>{{ $t('pluginStore.restoreTitle') }}</h3>
        <p class="login-hint">
          {{ $t('pluginStore.restoreDesc', { name: restoreTarget.name }) }}
        </p>
        <div class="modal-actions">
          <button class="btn btn-secondary" @click="discardRetired">{{ $t('pluginStore.restoreDiscard') }}</button>
          <button class="btn btn-primary" @click="restoreRetired">{{ $t('pluginStore.restoreRestore') }}</button>
        </div>
      </div>
    </div>

    <Transition name="toast">
      <div v-if="toastMsg" class="toast" :class="toastType">
        {{ toastMsg }}
      </div>
    </Transition>
  </div>
</template>

<style scoped>
.plugin-store {
  flex: 1;
  min-height: 0;
  min-width: 0;
  display: flex;
  flex-direction: column;
}

/* ===== 工具条 ===== */
.store-toolbar {
  /* 背景条全宽，内容由 .store-toolbar-inner 居中约束 */
  padding: 0 16px;
  background: var(--bg-secondary);
  border-bottom: 1px solid var(--border-primary);
  flex-shrink: 0;
}

.store-toolbar-inner {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 10px 0;
}

.tb-title {
  font-size: 14px;
  font-weight: 600;
  color: var(--text-primary);
  white-space: nowrap;
}

.tb-health {
  font-size: 12px;
  padding: 3px 10px;
  border-radius: 4px;
  font-weight: 500;
  white-space: nowrap;
}

.tb-health.health-ok { color: #48bb78; background: rgba(72, 187, 120, 0.12); }
.tb-health.health-warn { color: #d97706; background: rgba(245, 158, 11, 0.12); }
.tb-health.health-down { color: #ef4444; background: rgba(239, 68, 68, 0.12); }
.tb-health.health-checking { color: var(--text-muted); background: var(--bg-primary); }

.tb-user {
  font-size: 12px;
  color: var(--text-secondary);
  background: var(--bg-primary);
  padding: 3px 10px;
  border-radius: 4px;
  white-space: nowrap;
  max-width: 120px;
  overflow: hidden;
  text-overflow: ellipsis;
}

.tb-actions {
  display: flex;
  gap: 8px;
  flex-shrink: 0;
}

.tb-btn {
  font-size: 12px;
  padding: 4px 12px;
  border: 1px solid var(--border-primary);
  border-radius: 4px;
  background: var(--bg-primary);
  color: var(--text-secondary);
  cursor: pointer;
  white-space: nowrap;
  transition: all var(--transition-speed);
}

.tb-btn:hover:not(:disabled) {
  border-color: var(--primary-color);
  color: var(--primary-color);
}

.tb-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.tb-btn-text {
  border-color: transparent;
  background: transparent;
}

/* ===== 列表主体 ===== */
.store-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 16px;
}

.store-empty {
  height: 100%;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 12px;
  color: var(--text-muted);
  font-size: 13px;
}

.empty-title {
  font-size: 15px;
  font-weight: 600;
  color: var(--text-secondary);
}

.empty-desc {
  font-size: 13px;
  color: var(--text-muted);
  max-width: 420px;
  text-align: center;
  line-height: 1.6;
}

.loading-spinner {
  width: 28px;
  height: 28px;
  border: 3px solid var(--primary-light);
  border-top-color: var(--primary-color);
  border-radius: 50%;
  animation: spin 0.8s linear infinite;
}

@keyframes spin {
  to { transform: rotate(360deg); }
}

.store-list {
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.store-item {
  display: flex;
  align-items: flex-start;
  gap: 14px;
  padding: 16px;
  background: var(--bg-card);
  border: 1px solid var(--border-primary);
  border-radius: 8px;
  transition: all var(--transition-speed);
}

.store-item:hover {
  border-color: var(--primary-color);
  box-shadow: 0 2px 12px rgba(22, 119, 255, 0.08);
}

.item-icon {
  width: 44px;
  height: 44px;
  flex-shrink: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 22px;
  border-radius: 8px;
  background: var(--bg-secondary);
  border: 1px solid var(--border-primary);
  overflow: hidden;
}

.icon-img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.icon-emoji {
  line-height: 1;
}

.item-icon.cloud {
  background: var(--primary-light);
}

.item-main {
  flex: 1;
  min-width: 0;
}

.item-head {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.item-name {
  font-size: 15px;
  font-weight: 600;
  color: var(--text-primary);
}

.badge {
  font-size: 11px;
  padding: 1px 8px;
  border-radius: 10px;
  font-weight: 500;
  white-space: nowrap;
}

/* 运营标识（对齐 web 端配色）：官方蓝 / 推荐绿 / 热门橙红 / 置顶灰 */
.badge-top { background: rgba(100, 116, 139, 0.15); color: #64748b; }
.badge-official { background: rgba(22, 119, 255, 0.1); color: #1677ff; }
.badge-recommend { background: rgba(82, 196, 26, 0.12); color: #52c41a; }
.badge-hot { background: rgba(250, 84, 28, 0.12); color: #fa541c; }
.badge-paid { background: rgba(245, 158, 11, 0.12); color: #d97706; }
.badge-free { background: rgba(72, 187, 120, 0.12); color: #48bb78; }

/* 分发包变体：全量版=深色实心（开箱即用），轻量版=描边（按需下载） */
.variant-badge { font-weight: 600; }
.variant-full { background: rgba(22, 119, 255, 0.14); color: #1677ff; }
.variant-lite { background: transparent; color: var(--text-secondary); border: 1px solid var(--border-color, rgba(148, 163, 184, 0.5)); }

.item-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 14px;
  margin-top: 6px;
  font-size: 12px;
  color: var(--text-muted);
}

.meta-update {
  color: #d97706;
  font-weight: 500;
}

.meta-conflict {
  color: var(--status-danger, #e5484d);
  font-weight: 500;
}

.item-desc {
  margin-top: 8px;
  font-size: 13px;
  color: var(--text-secondary);
  line-height: 1.6;
}

.desc-text {
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
  white-space: pre-line;
}

.item-desc.expanded .desc-text {
  display: block;
}

.desc-toggle {
  display: inline-block;
  margin-left: 6px;
  border: none;
  background: none;
  color: var(--primary-color);
  font-size: 12px;
  cursor: pointer;
  padding: 0;
}

.desc-toggle:hover {
  text-decoration: underline;
}

.item-actions {
  flex-shrink: 0;
  align-self: center;
  min-width: 76px;
  text-align: center;
}

.btn-action {
  padding: 6px 12px;
  min-width: 96px;
  text-align: center;
  border: none;
  border-radius: 6px;
  font-size: 13px;
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
  transition: all var(--transition-speed);
}

.btn-action:disabled {
  opacity: 0.6;
  cursor: not-allowed;
}

/* 安装进度已并入操作按钮：下载阶段在按钮上显示"下载中 N%"，其余阶段显示阶段文案 */
.btn-install {
  background: var(--gradient-btn-primary);
  color: white;
  box-shadow: var(--shadow-button);
}

.btn-install:hover:not(:disabled) {
  transform: translateY(-1px);
}

/* 已安装另一变体：按钮降级为描边（点击弹出「无法同时安装两个版本」提示，不发起安装） */
.btn-install.is-blocked {
  background: transparent;
  color: var(--text-secondary);
  border: 1px solid var(--border-color, rgba(148, 163, 184, 0.5));
  box-shadow: none;
}

.btn-upgrade {
  background: rgba(245, 158, 11, 0.15);
  color: #d97706;
  border: 1px solid rgba(245, 158, 11, 0.4);
}

.btn-upgrade:hover:not(:disabled) {
  background: rgba(245, 158, 11, 0.25);
}

.installed-tag {
  display: inline-block;
  box-sizing: border-box;
  min-width: 96px;
  text-align: center;
  font-size: 13px;
  font-weight: 500;
  color: #48bb78;
  background: rgba(72, 187, 120, 0.12);
  padding: 6px 12px;
  border-radius: 6px;
  white-space: nowrap;
}

/* ===== 登录弹窗 ===== */
.modal-overlay {
  position: fixed;
  top: 0;
  left: 0;
  right: 0;
  bottom: 0;
  background: rgba(0, 0, 0, 0.45);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 1000;
}

.modal-card {
  background: var(--bg-card);
  border-radius: var(--border-radius-lg);
  padding: 28px;
  max-width: 360px;
  width: 90%;
  box-shadow: var(--shadow-card);
}

.modal-card h3 {
  margin-bottom: 8px;
  color: var(--text-primary);
}

.login-hint {
  font-size: 13px;
  color: var(--text-muted);
  margin-bottom: 16px;
  line-height: 1.5;
}

.login-field {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin-bottom: 14px;
}

.login-field span {
  font-size: 13px;
  color: var(--text-secondary);
}

.login-field input {
  padding: 10px 12px;
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  font-size: 14px;
  color: var(--text-primary);
  background: var(--bg-input);
  transition: all var(--transition-speed);
}

.login-field input:focus {
  outline: none;
  border-color: var(--primary-color);
  box-shadow: 0 0 0 3px var(--primary-light);
}

.modal-actions {
  display: flex;
  justify-content: flex-end;
  gap: 12px;
  margin-top: 20px;
}

.auth-switch {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  margin-top: 16px;
  font-size: 13px;
  color: var(--text-muted);
}

.btn-link {
  border: none;
  background: none;
  color: var(--primary-color);
  font-size: 13px;
  cursor: pointer;
  padding: 0;
}

.btn-link:hover:not(:disabled) {
  text-decoration: underline;
}

.btn-link:disabled {
  opacity: 0.6;
  cursor: not-allowed;
}

/* ===== toast ===== */
.toast {
  position: fixed;
  bottom: 24px;
  left: 50%;
  transform: translateX(-50%);
  padding: 10px 24px;
  border-radius: 8px;
  font-size: 13px;
  font-weight: 500;
  z-index: 1000;
  box-shadow: 0 4px 16px rgba(0, 0, 0, 0.15);
}

.toast.success { background: #48bb78; color: white; }
.toast.error { background: #ff4d4f; color: white; }
.toast.warning { background: #e6a23c; color: white; }

.toast-enter-active,
.toast-leave-active {
  transition: all 0.3s ease;
}

.toast-enter-from {
  opacity: 0;
  transform: translateX(-50%) translateY(20px);
}

.toast-leave-to {
  opacity: 0;
  transform: translateX(-50%) translateY(20px);
}
</style>
