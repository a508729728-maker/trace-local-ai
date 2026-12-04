<script lang="ts" setup>
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { useI18n } from 'vue-i18n'
import * as indexService from '../../wailsjs/go/app/IndexService'
import * as configService from '../../wailsjs/go/app/ConfigService'

/** 视觉变体：nova = Nova 全屏起始页的玻璃半透明适配（其余主题用默认不透明样式） */
defineProps<{
  variant?: 'default' | 'nova'
}>()

const { t } = useI18n()

const status = ref<'running' | 'loading' | 'error' | 'database'>('loading')
const statusText = ref(t('common.loading'))
const errorMessage = ref('')
const version = ref('')
const totalFiles = ref(0)
const indexedFiles = ref(0)
const showDonate = ref(false)
// 向量状态
type VectorStatus = 'idle' | 'initializing' | 'building' | 'merging' | 'completed' | 'failed'
const vectorStatus = ref<VectorStatus>('idle')
// vectorCount = 全部向量条目（文本 + 图片 + 音视频切片），供「向量完成」展示
const vectorCount = ref(0)
// 文本文件级计数：进度百分比/剩余文件数以此为口径（媒体索引独立重建，混入会让进度跳变）
const vectorTextCount = ref(0)
const vectorImageCount = ref(0)
const vectorMediaCount = ref(0)
const vectorTotal = ref(0)
const vectorPhase = ref('')
const vectorStatusError = ref('')
// 构建详情扩展字段（批次/剩余时间，供状态栏批次与 ETA 文案）
const vectorBatchNo = ref(0)
const vectorTotalBatches = ref(0)
const vectorEtaSeconds = ref(-1)

/** 进度口径的已处理数（旧后端无分项字段时回退全量计数） */
const vectorProgressDone = computed(() => vectorTextCount.value || vectorCount.value)

/** 向量索引进度百分比（0-100，仅 total>0 时有意义） */
const vectorPercent = computed(() => {
  const t = vectorTotal.value
  if (!t) return 0
  return Math.min(100, Math.round((vectorProgressDone.value / t) * 100))
})

/** 分项统计提示（仅有媒体向量时展示，避免纯文本场景多一行噪音） */
const vectorBreakdownTitle = computed(() => {
  if (vectorImageCount.value <= 0 && vectorMediaCount.value <= 0) return ''
  return t('statusBar.vectorBreakdown', {
    text: vectorProgressDone.value,
    image: vectorImageCount.value,
    media: vectorMediaCount.value
  })
})

/** 批次文案（后端返回批次信息时显示：第 N 批（共 M 批）） */
const vectorBatchText = computed(() =>
  vectorBatchNo.value > 0 && vectorTotalBatches.value > 0
    ? t('statusBar.batchText', { current: vectorBatchNo.value, total: vectorTotalBatches.value })
    : ''
)

/** 预估剩余时间（-1 = 速度未稳定不显示；0 = 即将完成；90 分钟内按分钟、超过按小时） */
const vectorEtaText = computed(() => {
  const s = vectorEtaSeconds.value
  if (s < 0) return ''
  if (s === 0) return t('statusBar.almostDone')
  if (s < 90 * 60) return t('statusBar.etaMinutes', { minutes: Math.max(1, Math.round(s / 60)) })
  return t('statusBar.etaHours', { hours: (s / 3600).toFixed(1) })
})

/** 构建中/合并中的进度文案（total<=0 退回阶段名；count>total 只显示已处理数） */
const vectorProgressText = (prefix: string) => {
  if (vectorTotal.value <= 0) return vectorPhase.value || t('statusBar.vectorIndexing')
  // 防御：count 异常超过 total 时（旧版残留数据/多进程），只显示已处理数，避免 42240/10000 式荒谬进度
  if (vectorProgressDone.value > vectorTotal.value) {
    return t('statusBar.vectorIndexingProcessed', { prefix, count: vectorProgressDone.value })
  }
  const base = t('statusBar.vectorIndexingProgress', {
    prefix,
    count: vectorProgressDone.value,
    total: vectorTotal.value,
    percent: vectorPercent.value
  })
  const eta = vectorEtaText.value
  return eta ? `${base} · ${eta}` : base
}

/** 向量状态完整文案（含批次/已处理数/百分比/剩余时间，替代只显示阶段名的旧文案） */
const vectorStatusText = computed(() => {
  switch (vectorStatus.value) {
    case 'completed':
      // 数据就绪 ≠ 服务就绪：显式拆分「已提取文件数 / 已向量分块数」两个数字，
      // 避免把"服务健康"当"数据就绪"（schema 迁移清空向量时曾误显"向量就绪"）
      if (vectorCount.value <= 0 && totalFiles.value > 0) {
        return t('statusBar.vectorEmpty')
      }
      return t('statusBar.vectorCompletedSplit', { files: totalFiles.value, chunks: vectorCount.value })
    case 'initializing':
      return vectorPhase.value || t('statusBar.vectorPreparing')
    case 'building':
    case 'merging': {
      const batch = vectorBatchText.value
      return vectorProgressText(batch ? `${batch} · ` : '')
    }
    case 'failed':
      return t('statusBar.vectorFailed')
    default:
      return vectorPhase.value || ''
  }
})

/** 向量状态样式类：完成但向量为空（文件库非空）按异常样式提示，避免绿色"就绪"误导 */
const vectorClass = computed(() => {
  if (vectorStatus.value === 'completed' && vectorCount.value <= 0 && totalFiles.value > 0) {
    return 'failed'
  }
  return vectorStatus.value
})

/** 完成态收敛：状态栏只显示「系统就绪」，向量 chip 仅在异常（向量为空/失败）时保留 */
const showVectorChip = computed(() => {
  if (vectorStatus.value === 'idle') return false
  if (vectorStatus.value === 'completed') return vectorClass.value === 'failed'
  return true
})

/** 就绪态悬停详情：元数据/向量/未入文本向量三个口径；未入文本向量 = 文件总数 − 已向量文本文件数（图片·音视频经 OCR/ASR 转文字后以媒体向量参与检索，仅无可提取文本的文件才完全不参与向量） */
const readyTooltip = computed(() => {
  if (status.value !== 'running' || vectorStatus.value !== 'completed') return ''
  // 向量索引为空（异常态）：chip 已给出重建指引，避免「跳过=全部文件」的误导数字
  if (vectorCount.value <= 0 && totalFiles.value > 0) return ''
  let detail = ''
  if (vectorImageCount.value > 0 || vectorMediaCount.value > 0) {
    detail = t('statusBar.readyTooltipDetail', {
      text: vectorProgressDone.value,
      image: vectorImageCount.value,
      media: vectorMediaCount.value
    })
  }
  return t('statusBar.readyTooltip', {
    files: totalFiles.value,
    chunks: vectorCount.value,
    skipped: Math.max(0, totalFiles.value - vectorTextCount.value),
    detail
  })
})

let statusPollInterval: number | null = null

const fetchVersion = async () => {
  try {
    const ver = await configService.GetVersion()
    if (ver) {
      version.value = ver
    }
  } catch {
    version.value = ''
  }
}

const checkStatus = async () => {
  try {
    const indexStatus = await indexService.GetIndexStatus()
    console.log('[StatusBar] GetIndexStatus:', JSON.stringify(indexStatus))

    totalFiles.value = indexStatus.total_files || 0

    // 解析向量状态
    if (indexStatus.vector_status) {
      vectorStatus.value = indexStatus.vector_status as VectorStatus
      vectorCount.value = indexStatus.vector_count || 0
      vectorTextCount.value = indexStatus.vector_text_count || 0
      vectorImageCount.value = indexStatus.vector_image_count || 0
      vectorMediaCount.value = indexStatus.vector_media_count || 0
      vectorTotal.value = indexStatus.vector_total || 0
      vectorPhase.value = indexStatus.vector_phase || ''
      vectorStatusError.value = indexStatus.vector_status_error || ''
      vectorBatchNo.value = indexStatus.vector_batch_no || 0
      vectorTotalBatches.value = indexStatus.vector_total_batches || 0
      vectorEtaSeconds.value = typeof indexStatus.vector_eta_seconds === 'number' ? indexStatus.vector_eta_seconds : -1
    } else {
      // 旧版接口无向量状态字段，通过 count 判断
      vectorStatus.value = (indexStatus.vector_count || 0) > 0 ? 'completed' : 'idle'
      vectorCount.value = indexStatus.vector_count || 0
      vectorTextCount.value = indexStatus.vector_count || 0
      vectorImageCount.value = 0
      vectorMediaCount.value = 0
      vectorTotal.value = 0
      vectorPhase.value = ''
      vectorStatusError.value = ''
    }

    if (indexStatus.rebuild_status === 'failed') {
      status.value = 'error'
      statusText.value = t('statusBar.serviceError')
      errorMessage.value = indexStatus.error_message || t('statusBar.indexServiceError')
    } else if (indexStatus.rebuild_status === 'rebuilding') {
      status.value = 'loading'
      if (!indexStatus.is_built) {
        statusText.value = t('statusBar.backgroundIndexing', { count: indexStatus.indexed_files || 0 })
      } else {
        statusText.value = t('statusBar.rebuildingIndex')
      }
      indexedFiles.value = indexStatus.indexed_files || 0
    } else if (indexStatus.rebuild_status === 'loading') {
      status.value = 'loading'
      statusText.value = t('statusBar.buildingSearchIndex', { count: indexStatus.total_files })
    } else if (indexStatus.rebuild_status === 'initializing') {
      status.value = 'loading'
      statusText.value = t('statusBar.initializingIndexService')
    } else if (indexStatus.is_built && indexStatus.rebuild_status === 'idle') {
      status.value = 'running'
      statusText.value = t('statusBar.systemReady', { count: indexStatus.total_files })
    } else if (!indexStatus.is_built && indexStatus.rebuild_status === 'idle') {
      status.value = 'database'
      statusText.value = t('statusBar.notIndexed')
    } else {
      status.value = 'loading'
      statusText.value = t('statusBar.initializing')
    }
  } catch (e) {
    console.error('检查状态失败:', e)
    status.value = 'error'
    statusText.value = t('statusBar.connectionFailed')
    errorMessage.value = t('statusBar.backendUnreachable')
  }
}

onMounted(async () => {
  fetchVersion()
  await checkStatus()
  statusPollInterval = window.setInterval(checkStatus, 3000)
})

onUnmounted(() => {
  if (statusPollInterval) {
    clearInterval(statusPollInterval)
  }
})
</script>

<template>
  <footer class="app-footer" :class="{ nova: variant === 'nova' }">
    <div class="status-left" :title="readyTooltip">
      <span class="status-indicator" :class="status">
        <span v-if="status === 'running'" class="status-dot"></span>
        <span v-else-if="status === 'loading'" class="status-dot loading"></span>
        <span v-else-if="status === 'database'" class="status-dot database"></span>
        <span v-else class="status-dot error"></span>
      </span>
      <span class="status-text" :class="status">{{ statusText }}</span>
      <!-- 向量状态：完成态收敛进悬停提示，仅处理中/失败/向量为空时在此实时展示 -->
      <span class="divider" v-if="showVectorChip">|</span>
      <span
        v-if="showVectorChip"
        class="vector-status"
        :class="vectorClass"
        :title="vectorStatus === 'failed' ? (vectorStatusError || $t('statusBar.vectorIndexFailed')) : (vectorBreakdownTitle || vectorPhase)"
      >{{ vectorStatusText }}</span>
    </div>
    <div class="status-right">
      <span class="donate-btn" @click="showDonate = true" :title="$t('statusBar.donateSupport')">
        <svg xmlns="http://www.w3.org/2000/svg" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M20.84 4.61a5.5 5.5 0 0 0-7.78 0L12 5.67l-1.06-1.06a5.5 5.5 0 0 0-7.78 7.78l1.06 1.06L12 21.23l7.78-7.78 1.06-1.06a5.5 5.5 0 0 0 0-7.78z"/></svg>
      </span>
      <span class="divider">|</span>
      <span class="copyright">{{ $t('statusBar.copyright') }}</span>
      <span class="divider">|</span>
      <span class="version">{{ version }}</span>
    </div>
  </footer>

  <Teleport to="body">
    <div v-if="showDonate" class="donate-overlay" @click.self="showDonate = false">
      <div class="donate-modal">
        <div class="donate-header">
          <span>{{ $t('statusBar.supportDeveloper') }}</span>
          <span class="donate-close" @click="showDonate = false">&times;</span>
        </div>
        <div class="donate-body">
          <img src="../imges/Image.png" :alt="$t('statusBar.wechatQrAlt')" class="donate-qr" />
          <p class="donate-tip">{{ $t('statusBar.donateTip') }}</p>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.app-footer {
  position: fixed;
  bottom: 0;
  left: 0;
  right: 0;
  z-index: 100;
  display: flex;
  justify-content: space-between;
  align-items: center;
  padding: 8px 16px;
  background: var(--bg-primary);
  border-top: 1px solid var(--border-primary);
  font-size: 12px;
  box-shadow: 0 -2px 8px rgba(0, 0, 0, 0.04);
}

/* Nova 全屏起始页变体：玻璃半透明，避免在极光背景上压出深色横条。
   高度固定为 --app-footer-h（与 Nova 底部对话栏的避让距离同源），保证两者不重叠。 */
.app-footer.nova {
  box-sizing: border-box;
  height: var(--app-footer-h, 34px);
  padding: 0 16px;
  background: rgba(10, 20, 22, 0.42);
  border-top: 1px solid rgba(53, 224, 192, 0.18);
  backdrop-filter: blur(10px);
  -webkit-backdrop-filter: blur(10px);
  box-shadow: 0 -4px 16px rgba(0, 0, 0, 0.3);
}

.app-footer.nova .copyright,
.app-footer.nova .donate-btn {
  color: #8fb3ad;
}

.app-footer.nova .divider {
  color: rgba(53, 224, 192, 0.28);
}

.status-left {
  display: flex;
  align-items: center;
  gap: 8px;
}

.status-indicator {
  display: flex;
  align-items: center;
  justify-content: center;
}

.status-dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: #36cfc4;
  box-shadow: 0 0 6px rgba(54, 207, 196, 0.5);
}

.status-dot.loading {
  background: #ff7d00;
  box-shadow: 0 0 6px rgba(255, 125, 0, 0.5);
  animation: pulse 1.5s ease-in-out infinite;
}

.status-dot.database {
  background: #ed8936;
  box-shadow: 0 0 6px rgba(237, 137, 54, 0.5);
}

.status-dot.error {
  background: #e53e3e;
  box-shadow: 0 0 6px rgba(229, 62, 62, 0.5);
}

@keyframes pulse {
  0%, 100% { opacity: 1; }
  50% { opacity: 0.5; }
}

.status-text {
  font-weight: 500;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  color: var(--text-secondary);
}

.status-text.running {
  color: #36cfc4;
}

.status-text.loading {
  color: #ff7d00;
}

.status-text.database {
  color: #ed8936;
}

.status-text.error {
  color: #e53e3e;
}

/* 向量状态 */
.vector-status {
  font-size: 11px;
  font-weight: 500;
  padding: 1px 8px;
  border-radius: 4px;
  white-space: nowrap;
}

.vector-status.completed {
  color: #36cfc4;
  background: rgba(54, 207, 196, 0.1);
}

.vector-status.building {
  color: #ff7d00;
  background: rgba(255, 125, 0, 0.1);
  animation: pulse 1.5s ease-in-out infinite;
}

.vector-status.initializing {
  color: #f59e0b;
  background: rgba(245, 158, 11, 0.1);
  animation: pulse 1.5s ease-in-out infinite;
}

.vector-status.merging {
  color: #8b5cf6;
  background: rgba(139, 92, 246, 0.1);
  animation: pulse 1.5s ease-in-out infinite;
}

.vector-status.failed {
  color: #e53e3e;
  background: rgba(229, 62, 62, 0.1);
  cursor: help;
}

.status-right {
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--text-muted);
}

.copyright {
  color: var(--text-muted);
}

.divider {
  color: var(--border-primary);
}

.version {
  color: var(--primary-color);
  font-weight: 500;
}

.donate-btn {
  display: flex;
  align-items: center;
  cursor: pointer;
  color: var(--text-muted);
  transition: color 0.2s, transform 0.2s;
}

.donate-btn:hover {
  color: #e53e3e;
  transform: scale(1.2);
}
</style>

<style>
.donate-overlay {
  position: fixed;
  top: 0;
  left: 0;
  right: 0;
  bottom: 0;
  background: rgba(0, 0, 0, 0.5);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 9999;
}

.donate-modal {
  background: var(--bg-primary);
  border-radius: 12px;
  box-shadow: 0 8px 32px rgba(0, 0, 0, 0.2);
  overflow: hidden;
  width: 320px;
}

.donate-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  padding: 14px 20px;
  border-bottom: 1px solid var(--border-primary);
  font-weight: 600;
  font-size: 15px;
  color: var(--text-primary);
}

.donate-close {
  cursor: pointer;
  font-size: 20px;
  color: var(--text-muted);
  transition: color 0.2s;
  line-height: 1;
}

.donate-close:hover {
  color: var(--text-primary);
}

.donate-body {
  padding: 24px;
  display: flex;
  flex-direction: column;
  align-items: center;
}

.donate-qr {
  width: 220px;
  height: 220px;
  object-fit: contain;
  border-radius: 8px;
  border: 1px solid var(--border-primary);
}

.donate-tip {
  margin-top: 16px;
  font-size: 13px;
  color: var(--text-muted);
  text-align: center;
}
</style>
