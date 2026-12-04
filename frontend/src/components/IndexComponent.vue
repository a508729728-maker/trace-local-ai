<template>
  <div class="index-center content-width">
    <div class="card">
      <h2>{{ $t('indexPage.title') }}</h2>

      <!-- 语义索引（智能工坊）状态卡 -->
      <div class="status-card" :class="vectorCardClass">
        <div class="status-card-header">
          <span class="status-title">{{ $t('indexPage.vectorTitle') }}</span>
          <span class="status-badge" :class="vectorBadgeClass">{{ vectorBadgeText }}</span>
        </div>

        <template v-if="vectorActive">
          <div v-if="batchToast" class="batch-toast">⚠️ {{ batchToast }}</div>
          <div class="status-progress-row">
            <span class="status-count">{{ vectorProgressLabel }}</span>
            <span class="status-percent">{{ vectorPercent }}%</span>
          </div>
          <div class="progress-bar">
            <div class="progress-fill" :style="{ width: vectorPercent + '%' }"></div>
          </div>
          <p v-if="vectorStatusPanelText" class="status-panel">{{ vectorStatusPanelText }}</p>
          <p v-if="activeProgressText" class="status-detail">{{ activeProgressText }}</p>
          <p v-if="vectorPhase" class="status-detail">{{ $t('indexPage.currentPhase', { phase: vectorPhase }) }}</p>
          <p v-if="isVectorBuilding && vectorBasicReady" class="status-hint status-hint-ready">
            {{ $t('indexPage.basicReadyHint') }}
          </p>
          <p v-if="isVectorBuilding" class="status-hint">{{ $t('indexPage.buildingHint') }}</p>
          <p v-else-if="vectorStatus === 'failed'" class="status-error">
            {{ vectorStatusError || $t('indexPage.vectorFailedFallback') }}
          </p>
        </template>
        <p v-else class="status-idle-text">{{ $t('indexPage.vectorIdle') }}</p>

        <div v-if="vectorStatus === 'failed'" class="index-actions">
          <button class="btn btn-secondary" @click="$emit('navigate', 'plugin')">{{ $t('indexPage.goToPlugin') }}</button>
        </div>
      </div>

      <!-- 关键词索引（FTS5）状态卡 -->
      <div class="status-card" :class="ftsCardClass">
        <div class="status-card-header">
          <span class="status-title">{{ $t('indexPage.ftsTitle') }}</span>
          <span class="status-badge" :class="ftsBadgeClass">{{ ftsBadgeText }}</span>
        </div>

        <div class="status-progress-row">
          <span class="status-count">{{ $t('indexPage.ftsIndexedTotal', { count: totalFiles }) }}</span>
          <span class="status-percent">{{ ftsPercent }}%</span>
        </div>
        <div class="progress-bar">
          <div class="progress-fill" :style="{ width: ftsPercent + '%' }"></div>
        </div>

        <div class="index-actions">
          <button class="btn btn-primary" :disabled="isFtsBuilding" @click="updateIndex">
            {{ isFtsBuilding ? $t('indexPage.indexingAction') : $t('indexPage.updateIndexAction') }}
          </button>
          <button class="btn btn-secondary" :disabled="isFtsBuilding" @click="openRebuildDialog">
            {{ $t('indexPage.rebuildIndexAction') }}
          </button>
        </div>
        <p class="status-hint">{{ $t('indexPage.ftsHint') }}</p>
      </div>
    </div>

    <!-- 重建索引前置确认弹窗（PreIndexDialog）：文件总数/预估耗时/分批与断点续传说明 -->
    <div v-if="showRebuild" class="modal-overlay" @click.self="closeRebuildDialog">
      <div class="modal-card preindex-dialog">
        <h3>⚠️ {{ $t('indexPage.rebuildDialogTitle') }}</h3>
        <template v-if="preIndexInfo">
          <p>
            <i18n-t v-if="preIndexInfo.estimated_seconds > 0" keypath="indexPage.preIndexEstimate" scope="global">
              <template #count><strong>{{ preIndexInfo.total_files.toLocaleString() }}</strong></template>
              <template #time><strong>{{ formatEstimatedTime(preIndexInfo.estimated_seconds) }}</strong></template>
            </i18n-t>
            <i18n-t v-else keypath="indexPage.preIndexEstimatePending" scope="global">
              <template #count><strong>{{ preIndexInfo.total_files.toLocaleString() }}</strong></template>
              <template #status><strong>{{ $t('indexPage.calculating') }}</strong></template>
            </i18n-t>
          </p>
          <p class="dialog-note">{{ $t('indexPage.estimatedTimeNote') }}</p>
        </template>
        <p v-else class="dialog-note">{{ $t('indexPage.statsPending') }}</p>

        <div class="dialog-divider"></div>

        <p>💡 <i18n-t keypath="indexPage.batchMechanism" scope="global"><template #label><strong>{{ $t('indexPage.batchMechanismLabel') }}</strong></template></i18n-t></p>
        <p>✅ <i18n-t keypath="indexPage.resumeSupport" scope="global"><template #label><strong>{{ $t('indexPage.resumeSupportLabel') }}</strong></template></i18n-t></p>
        <p class="dialog-note">{{ $t('indexPage.dialogNote') }}</p>

        <label class="dialog-remind-checkbox">
          <input v-model="noRemindAgain" type="checkbox" />
          <span>{{ $t('indexPage.noRemindAgain') }}</span>
        </label>

        <div class="modal-actions">
          <button class="btn btn-secondary" @click="closeRebuildDialog">{{ $t('common.cancel') }}</button>
          <button class="btn btn-secondary" @click="rememberAndClose">{{ $t('indexPage.rememberChoice') }}</button>
          <button class="btn btn-danger" @click="rebuildIndex">{{ $t('indexPage.startNow') }}</button>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import * as IndexService from '../../wailsjs/go/app/IndexService'
import { app, model } from '../../wailsjs/go/models'
import { useAutoVectorRebuild } from '../composables/useAutoVectorRebuild'
import { indexProgress } from '../composables/vector/vectorStatusStore'
import { useVectorIndexControl } from '../composables/vector/useVectorIndexControl'

const { t } = useI18n()

// 单文件索引进度事件订阅（P0 §3.6）；GetIndexStatus 轮询仍保留为掉线兜底
const { bindIndexProgressListener, unbindIndexProgressListener } = useVectorIndexControl()

const status = ref<model.IndexStatus | null>(null)
const indexing = ref(false)
const showRebuild = ref(false)

// ==================== 语义索引（智能工坊）状态 ====================
const vectorStatus = computed(() => status.value?.vector_status || 'idle')
// vectorCount = 全部向量条目（文本 + 图片 + 音视频切片）；进度/ETA 必须用文本分项
const vectorCount = computed(() => status.value?.vector_count || 0)
const vectorTextCount = computed(() => status.value?.vector_text_count || vectorCount.value)
const vectorTotal = computed(() => status.value?.vector_total || 0)
const vectorPhase = computed(() => status.value?.vector_phase || '')
const vectorStatusError = computed(() => status.value?.vector_status_error || '')
// 基础语义检索就绪（P0 极速通道完成）：全量重建期间可提前提示「已经可以提问」
const vectorBasicReady = computed(() => status.value?.vector_basic_ready === true)
const isVectorBuilding = computed(() => ['initializing', 'building', 'merging'].includes(vectorStatus.value))
const vectorActive = computed(() => isVectorBuilding.value || vectorStatus.value === 'failed' || vectorStatus.value === 'ready')
const vectorPercent = computed(() => {
  const t = vectorTotal.value
  if (!t) return 0
  return Math.min(100, Math.round((vectorTextCount.value / t) * 100))
})
const vectorBadgeText = computed(() => {
  if (isVectorBuilding.value) return t('indexPage.badgeBuilding')
  if (vectorStatus.value === 'failed') return t('indexPage.badgeFailed')
  if (vectorStatus.value === 'ready') return t('indexPage.badgeReady')
  return t('indexPage.badgeIdle')
})
const vectorBadgeClass = computed(() => {
  if (isVectorBuilding.value) return 'badge-running'
  if (vectorStatus.value === 'failed') return 'badge-error'
  return 'badge-idle'
})
const vectorCardClass = computed(() => {
  if (isVectorBuilding.value) return 'card-running'
  if (vectorStatus.value === 'failed') return 'card-error'
  return ''
})

// ==================== 构建进度详情（v1.1 扩展字段） ====================
const nowMs = ref(Date.now())
const vectorBatchNo = computed(() => status.value?.vector_batch_no || 0)
const vectorTotalBatches = computed(() => status.value?.vector_total_batches || 0)
const vectorSpeedPerMin = computed(() => status.value?.vector_speed_per_min || 0)
const vectorEtaSeconds = computed(() =>
  typeof status.value?.vector_eta_seconds === 'number' ? (status.value as model.IndexStatus).vector_eta_seconds : -1
)
const vectorStartedAtMs = computed(() => status.value?.vector_started_at_ms || 0)

/** 进度行主文案：building 时带批次信息（第 N 批（共 M 批），已索引 X / Y 个文件） */
const vectorProgressLabel = computed(() => {
  const shown = vectorTotal.value > vectorTextCount.value ? vectorTotal.value : vectorTextCount.value
  if (isVectorBuilding.value && vectorBatchNo.value > 0 && vectorTotalBatches.value > 0) {
    return t('indexPage.vectorProgressBatch', {
      batch: vectorBatchNo.value,
      total: vectorTotalBatches.value,
      count: vectorTextCount.value,
      shown
    })
  }
  return t('indexPage.vectorProgressProcessed', { count: vectorTextCount.value, shown })
})

/** 已用时格式化（毫秒 → 小时/分/秒） */
function formatDuration(ms: number): string {
  const totalSec = Math.max(0, Math.floor(ms / 1000))
  const h = Math.floor(totalSec / 3600)
  const m = Math.floor((totalSec % 3600) / 60)
  const s = totalSec % 60
  if (h > 0) return t('indexPage.durationHourMinute', { hours: h, minutes: m })
  if (m > 0) return t('indexPage.durationMinuteSecond', { minutes: m, seconds: s })
  return t('indexPage.durationSecond', { seconds: s })
}

/** 状态面板：当前处理速度 | 已用时 | 预估剩余（速度未稳定时显示"统计中/计算中"） */
const vectorStatusPanelText = computed(() => {
  if (!isVectorBuilding.value) return ''
  const parts: string[] = []
  if (vectorSpeedPerMin.value > 0) {
    parts.push(t('indexPage.speedApprox', { speed: Math.round(vectorSpeedPerMin.value) }))
  } else {
    parts.push(t('indexPage.speedCounting'))
  }
  if (vectorStartedAtMs.value > 0) {
    parts.push(t('indexPage.elapsedTime', { duration: formatDuration(nowMs.value - vectorStartedAtMs.value) }))
  }
  if (vectorEtaSeconds.value > 0) {
    parts.push(vectorEtaSeconds.value < 90 * 60
      ? t('indexPage.etaMinutes', { minutes: Math.max(1, Math.round(vectorEtaSeconds.value / 60)) })
      : t('indexPage.etaHours', { hours: (vectorEtaSeconds.value / 3600).toFixed(1) }))
  } else if (vectorEtaSeconds.value === 0) {
    parts.push(t('indexPage.etaAlmostDone'))
  } else {
    parts.push(t('indexPage.etaCalculating'))
  }
  return parts.join(' | ')
})

// ==================== 单文件实时进度（P0 §3.6 index:progress） ====================
/** 阶段文案键（与后端 event.IndexStage* 常量一一对应） */
const STAGE_TEXT_KEYS: Record<string, string> = {
  queued: 'indexPage.stageQueued',
  probing: 'indexPage.stageProbing',
  extracting: 'indexPage.stageExtracting',
  indexing: 'indexPage.stageIndexing',
  done: 'indexPage.stageDone',
  partial: 'indexPage.stagePartial',
  failed: 'indexPage.stageFailed'
}
/** 事件超过该时长视为过期（构建切换「合并」等阶段无逐文件事件，不展示旧文件） */
const PROGRESS_STALE_MS = 60 * 1000

/** 进度行：「阶段文案 + 第 k/n 片 + 百分比」（带文件名，过长由 CSS 省略） */
const activeProgressText = computed(() => {
  const p = indexProgress.value
  if (!p || !isVectorBuilding.value) return ''
  if (nowMs.value - (p.at || 0) > PROGRESS_STALE_MS) return ''
  const name = (p.path || p.file_id || '').split(/[\\/]/).pop() || ''
  const parts: string[] = [t(STAGE_TEXT_KEYS[p.stage] || 'indexPage.stageIndexing')]
  if (p.page_total > 0) {
    parts.push(t('indexPage.stagePageProgress', { current: p.page_current, total: p.page_total }))
  }
  if (p.percent > 0) parts.push(`${p.percent}%`)
  return name ? t('indexPage.currentFileProgress', { name, progress: parts.join(' · ') }) : parts.join(' · ')
})

// ==================== 批次切换 Toast（≥5s 非阻塞提醒） ====================
const batchToast = ref('')
const lastBatchNo = ref(0)
const prevVectorCount = ref(0)

/** 轮询后检测批次推进：batch_no 增长且此前已在构建中 → 弹出批次切换提醒 */
function detectBatchSwitch() {
  const st = status.value
  if (!st) return
  const building = ['initializing', 'building', 'merging'].includes(st.vector_status || '')
  if (!building) {
    // 构建结束：重置追踪，下次构建重新从第 1 批开始计数
    lastBatchNo.value = 0
    prevVectorCount.value = 0
    return
  }
  const bn = st.vector_batch_no || 0
  if (bn > lastBatchNo.value && lastBatchNo.value > 0) {
    const remaining = st.vector_remaining_files || Math.max(0, (st.vector_total || 0) - (st.vector_text_count || st.vector_count || 0))
    batchToast.value = t('indexPage.batchToast', {
      doneBatch: lastBatchNo.value,
      doneCount: prevVectorCount.value,
      nextBatch: bn,
      remaining
    })
    if (batchToastTimer) clearTimeout(batchToastTimer)
    batchToastTimer = setTimeout(() => { batchToast.value = '' }, 6000)
  }
  lastBatchNo.value = bn
  prevVectorCount.value = st.vector_text_count || st.vector_count || 0
}

// ==================== 关键词索引（FTS5）状态 ====================
const rebuildStatus = computed(() => status.value?.rebuild_status || 'idle')
const isFtsBuilding = computed(() => ['initializing', 'rebuilding', 'loading'].includes(rebuildStatus.value))
const ftsPercent = computed(() => {
  const p = status.value?.progress
  if (p === undefined) return 100
  return Math.min(100, Math.max(0, p))
})
const totalFiles = computed(() => status.value?.total_files || 0)
const ftsBadgeText = computed(() => (isFtsBuilding.value ? t('indexPage.ftsBadgeIndexing') : t('indexPage.badgeReady')))
const ftsBadgeClass = computed(() => (isFtsBuilding.value ? 'badge-running' : 'badge-idle'))
const ftsCardClass = computed(() => (isFtsBuilding.value ? 'card-running' : ''))

// ==================== 实时轮询 ====================
let timer: ReturnType<typeof setInterval> | null = null

async function refresh() {
  try {
    status.value = await IndexService.GetIndexStatus()
    nowMs.value = Date.now()
    detectBatchSwitch()
  } catch (err) {
    // 轮询失败静默，下次继续
  }
}

onMounted(() => {
  refresh()
  bindIndexProgressListener()
  timer = setInterval(refresh, 1500)
})

onUnmounted(() => {
  if (timer) clearInterval(timer)
  if (batchToastTimer) clearTimeout(batchToastTimer)
  unbindIndexProgressListener()
})

// ==================== 操作 ====================
async function updateIndex() {
  if (indexing.value) return
  indexing.value = true
  try {
    const req = new model.IndexRequest({ scope: 'all', path: '', strategy: 'parallel', timeout: 600 })
    const resp = await IndexService.ExecuteIndex(req)
    if (resp && resp.code !== 0) {
      console.error('[Index] 更新索引失败:', resp.msg)
    }
    await refresh()
  } catch (err) {
    console.error('[Index] 更新索引异常:', (err as Error).message)
  } finally {
    indexing.value = false
  }
}

// ==================== PreIndexDialog（重建前置告知弹窗） ====================
const { setAutoVectorRebuild } = useAutoVectorRebuild()
const PREINDEX_DISMISS_KEY = 'index.preIndexDialogDismissed'
const preIndexInfo = ref<app.VectorPreIndexInfo | null>(null)
const noRemindAgain = ref(false)

function openRebuildDialog() {
  // 用户勾选过"不再提醒"：跳过弹窗直接开始
  if (localStorage.getItem(PREINDEX_DISMISS_KEY) === '1') {
    void rebuildIndex()
    return
  }
  noRemindAgain.value = false
  preIndexInfo.value = null
  showRebuild.value = true
  // 文件数走 Pebble 脏缓存计数（通常 < 3 秒），弹窗内异步加载不阻塞展示
  IndexService.GetVectorPreIndexInfo()
    .then((info) => { preIndexInfo.value = info })
    .catch(() => { preIndexInfo.value = null })
}

function closeRebuildDialog() {
  showRebuild.value = false
}

/** "记住我的选择，下次启动自动开始"：仅记录偏好，本次不开始构建（App 启动时读取自动触发） */
function rememberAndClose() {
  setAutoVectorRebuild(true)
  showRebuild.value = false
}

/** 秒数 → 人性化耗时（90 分钟内以分钟计，超过以小时计） */
function formatEstimatedTime(seconds: number): string {
  if (seconds < 90 * 60) return t('indexPage.durationMinutes', { minutes: Math.max(1, Math.round(seconds / 60)) })
  return t('indexPage.durationHours', { hours: (seconds / 3600).toFixed(1) })
}

async function rebuildIndex() {
  // 勾选"不再提醒"时持久化，下次点击"重建索引"直接开始
  if (noRemindAgain.value) {
    localStorage.setItem(PREINDEX_DISMISS_KEY, '1')
  }
  showRebuild.value = false
  indexing.value = true
  try {
    const resp = await IndexService.ForceRebuild()
    if (resp && resp.code !== 0) {
      console.error('[Index] 重建索引失败:', resp.msg)
    }
    await refresh()
  } catch (err) {
    console.error('[Index] 重建索引异常:', (err as Error).message)
  } finally {
    indexing.value = false
  }
}
</script>

<style scoped>
.index-center {
  /* 宽度与居中由全局 .content-width 框架约束；水平 padding 归零保证内容精确等宽 */
  padding: 24px 0;
}

.card {
  background: var(--bg-card);
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius-lg);
  box-shadow: var(--shadow-card);
  padding: 28px;
}

.card h2 {
  color: var(--text-primary);
  font-size: 20px;
  font-weight: 600;
  margin: 0 0 20px;
}

.status-card {
  border: 1px solid var(--border-primary);
  border-radius: 12px;
  padding: 20px;
  margin-bottom: 16px;
  background: var(--bg-card);
  position: relative;
}

.status-card.card-running {
  border-color: var(--border-accent);
}

.status-card.card-error {
  border-color: rgba(255, 77, 79, 0.4);
}

.status-card-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 12px;
}

.status-title {
  font-size: 15px;
  font-weight: 600;
  color: var(--text-primary);
}

.status-badge {
  padding: 2px 12px;
  border-radius: 999px;
  font-size: 12px;
  font-weight: 500;
}

.badge-running {
  background: var(--primary-light);
  color: var(--primary-color);
}

.badge-error {
  background: rgba(255, 77, 79, 0.12);
  color: #ff4d4f;
}

.badge-idle {
  background: var(--bg-secondary);
  color: var(--text-muted);
}

.status-progress-row {
  display: flex;
  justify-content: space-between;
  align-items: center;
  font-size: 13px;
  color: var(--text-secondary);
  margin-bottom: 8px;
}

.status-count {
  color: var(--text-secondary);
}

.status-percent {
  color: var(--text-primary);
  font-weight: 600;
}

.progress-bar {
  height: 10px;
  background: var(--bg-secondary);
  border: 1px solid var(--border-primary);
  border-radius: 10px;
  overflow: hidden;
}

.progress-fill {
  height: 100%;
  background: var(--gradient-btn-primary);
  border-radius: 10px;
  transition: width 0.3s ease;
}

.status-detail,
.status-hint {
  font-size: 12px;
  color: var(--text-muted);
  margin: 8px 0 0;
}

/* 基础检索已可用：与「仍在建索引」的提示区分开，用成功色强调可以先提问 */
.status-hint-ready {
  color: var(--color-success, #16a34a);
}

/* 构建状态面板：速度 | 已用时 | 剩余时间 */
.status-panel {
  font-size: 12px;
  color: var(--text-secondary);
  margin: 10px 0 0;
  padding: 6px 10px;
  background: var(--bg-secondary);
  border-radius: 6px;
}

/* 批次切换 Toast（非阻塞，6s 自动消失） */
.batch-toast {
  position: absolute;
  top: 10px;
  left: 50%;
  transform: translateX(-50%);
  z-index: 10;
  background: rgba(255, 125, 0, 0.95);
  color: #fff;
  font-size: 12px;
  padding: 8px 14px;
  border-radius: 8px;
  box-shadow: 0 4px 12px rgba(0, 0, 0, 0.15);
  max-width: calc(100% - 24px);
  line-height: 1.5;
}

.status-error {
  font-size: 12px;
  color: #ff4d4f;
  margin: 8px 0 0;
}

.status-idle-text {
  font-size: 13px;
  color: var(--text-muted);
  margin: 0;
}

.index-actions {
  display: flex;
  gap: 12px;
  margin-top: 16px;
}

.index-actions .btn[disabled] {
  opacity: 0.5;
  cursor: not-allowed;
}

/* ==================== PreIndexDialog 弹窗 ==================== */
.preindex-dialog {
  max-width: 560px;
}

.preindex-dialog strong {
  color: var(--text-primary);
}

.dialog-divider {
  height: 1px;
  background: var(--border-primary);
  margin: 14px 0;
}

.dialog-note {
  font-size: 12px;
  color: var(--text-muted);
}

.dialog-remind-checkbox {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 12px;
  font-size: 13px;
  color: var(--text-secondary);
  cursor: pointer;
  user-select: none;
}

.preindex-dialog .modal-actions {
  flex-wrap: wrap;
}
</style>
