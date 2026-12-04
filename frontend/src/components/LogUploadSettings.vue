<template>
  <div class="lu-panel">
    <p class="lu-desc">{{ $t('app.logUploadDesc') }}</p>

    <div v-if="loading" class="lu-loading">{{ $t('common.loading') }}</div>

    <template v-else>
      <!-- 日志来源 -->
      <div class="lu-group">
        <div class="lu-group-head">
          <label class="lu-label">{{ $t('app.logUploadSourcesLabel') }}</label>
          <div class="lu-inline-actions">
            <button class="lu-link" @click="selectAll">{{ $t('app.logUploadSelectAll') }}</button>
            <button class="lu-link" @click="clearAll">{{ $t('app.logUploadClear') }}</button>
          </div>
        </div>

        <div v-if="totalFiles === 0" class="lu-empty">{{ $t('app.logUploadNoFiles') }}</div>

        <template v-else>
          <!-- 主程序日志 -->
          <div v-if="sources.main.length" class="lu-source-block">
            <div class="lu-source-title">{{ $t('app.logUploadMainGroup') }}</div>
            <label v-for="f in sources.main" :key="f.id" class="lu-file">
              <input type="checkbox" :checked="isSelected(f.id)" @change="toggle(f.id)" />
              <span class="lu-file-name">{{ f.file_name }}</span>
              <span class="lu-file-meta">{{ f.mod_time }} · {{ formatSize(f.size_bytes) }}</span>
            </label>
          </div>

          <!-- 插件日志 -->
          <div v-for="g in pluginGroups" :key="g.id" class="lu-source-block">
            <div class="lu-source-title">
              {{ g.name }}<span v-if="g.version" class="lu-source-ver"> v{{ g.version }}</span>
            </div>
            <label v-for="f in g.files" :key="f.id" class="lu-file">
              <input type="checkbox" :checked="isSelected(f.id)" @change="toggle(f.id)" />
              <span class="lu-file-name">{{ f.file_name }}</span>
              <span class="lu-file-meta">{{ f.mod_time }} · {{ formatSize(f.size_bytes) }}</span>
            </label>
          </div>
        </template>
      </div>

      <!-- 时间范围 -->
      <div class="lu-group">
        <label class="lu-label">{{ $t('app.logUploadDateRangeLabel') }}</label>
        <div class="lu-row">
          <input v-model="since" type="date" class="lu-input" />
          <span class="lu-sep">~</span>
          <input v-model="until" type="date" class="lu-input" />
        </div>
      </div>

      <!-- 级别过滤 -->
      <div class="lu-group">
        <label class="lu-label">{{ $t('app.logUploadLevelLabel') }}</label>
        <div class="lu-row lu-row-wrap">
          <label v-for="lv in levelOptions" :key="lv" class="lu-chip">
            <input type="checkbox" :checked="levels.includes(lv)" @change="toggleLevel(lv)" />
            <span>{{ lv }}</span>
          </label>
        </div>
        <p class="lu-hint">{{ $t('app.logUploadLevelHint') }}</p>
      </div>

      <!-- 描述信息 -->
      <div class="lu-group">
        <label class="lu-label">{{ $t('app.logUploadDescLabel') }}</label>
        <textarea v-model="userDesc" rows="3" class="lu-input lu-textarea"
          :placeholder="$t('app.logUploadDescPlaceholder')"></textarea>
      </div>
      <div class="lu-group">
        <label class="lu-label">{{ $t('app.logUploadReproLabel') }}</label>
        <textarea v-model="reproSteps" rows="3" class="lu-input lu-textarea"
          :placeholder="$t('app.logUploadReproPlaceholder')"></textarea>
      </div>
      <div class="lu-group">
        <label class="lu-label">{{ $t('app.logUploadContactLabel') }}</label>
        <input v-model="contact" type="text" class="lu-input"
          :placeholder="$t('app.logUploadContactPlaceholder')" />
      </div>

      <!-- 环境采集 + 隐私告知 -->
      <div class="lu-group">
        <label class="lu-check-line">
          <input v-model="collectEnv" type="checkbox" />
          <span>{{ $t('app.logUploadEnvToggle') }}</span>
        </label>
        <label class="lu-check-line">
          <input v-model="consent" type="checkbox" />
          <span>{{ $t('app.logUploadConsentLabel') }}</span>
        </label>
        <p class="lu-hint">{{ $t('app.logUploadConsentHint') }}</p>
      </div>

      <!-- 体积预估 -->
      <div v-if="estimate" class="lu-estimate" :class="{ warn: !!estimate.warn_message, danger: estimate.over_anon_limit }">
        <span class="lu-estimate-size">
          {{ $t('app.logUploadEstimate', { size: formatSize(estimate.estimated_bytes) }) }}
        </span>
        <span v-if="estimate.truncated" class="lu-estimate-tag">{{ $t('app.logUploadTruncatedTag') }}</span>
        <p v-if="estimate.warn_message" class="lu-estimate-warn">{{ estimate.warn_message }}</p>
      </div>

      <!-- 操作 -->
      <div class="lu-actions">
        <button class="lu-btn lu-btn-primary" :disabled="uploadDisabled" @click="upload">
          {{ busy ? $t('app.logUploadUploading') : $t('app.logUploadBtn') }}
        </button>
        <button class="lu-btn" :disabled="busy" @click="openDir">{{ $t('app.logUploadOpenDir') }}</button>
      </div>

      <p v-if="busy" class="lu-processing">{{ $t('app.logUploadProcessing') }}</p>
      <p v-if="msg" class="lu-msg" :class="{ ok: msgOk }">{{ msg }}</p>
    </template>
  </div>
</template>

<script setup lang="ts">
import { ref, reactive, computed, onMounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  ListLogSources,
  EstimateBundleSize,
  UploadLogs,
  OpenLogDirectory,
} from '../../wailsjs/go/app/LogUploadService'
import { app } from '../../wailsjs/go/models'
import { getShortErrorMessage } from '../composables/useErrorHandler'
import { formatSize } from './search/format'

/**
 * 日志上传（设置分区）——用户主动上传日志排障包。
 *
 * 数据流：勾选日志 → EstimateBundleSize（实时体积门禁）→ UploadLogs（本地脱敏/过滤/截断 + 打包 zip + 上传商城）。
 * 隐私：明文不出本机；匿名仅可传主程序日志且 < 2MB，插件日志需登录商城账号。
 */
const { t } = useI18n()

const loading = ref(true)
const busy = ref(false)
const msg = ref('')
const msgOk = ref(false)

const sources = reactive<app.LogSourceList>({ main: [], plugins: [] })
const selectedIds = ref<string[]>([])
const estimate = ref<app.BundleEstimate | null>(null)

const levelOptions = ['DEBUG', 'INFO', 'WARN', 'ERROR'] as const
const levels = ref<string[]>(['INFO', 'WARN', 'ERROR'])

const userDesc = ref('')
const reproSteps = ref('')
const contact = ref('')
const collectEnv = ref(true)
const consent = ref(false)

// 默认时间范围：最近 3 天
const until = ref(todayStr())
const since = ref(daysAgoStr(3))

const totalFiles = computed(() => sources.main.length + sources.plugins.length)

const pluginGroups = computed(() => {
  const map = new Map<string, { id: string; name: string; version: string; files: app.LogSource[] }>()
  for (const f of sources.plugins) {
    const key = f.plugin_id || 'unknown'
    if (!map.has(key)) {
      map.set(key, { id: key, name: f.plugin_name || key, version: f.plugin_version, files: [] })
    }
    map.get(key)!.files.push(f)
  }
  return Array.from(map.values())
})

const uploadDisabled = computed(() => {
  if (!consent.value || busy.value || selectedIds.value.length === 0) return true
  const e = estimate.value
  if (e?.over_anon_limit) return true
  if (e?.anonymous && e?.has_plugin_logs) return true
  return false
})

function todayStr(): string {
  return toDateStr(new Date())
}
function daysAgoStr(n: number): string {
  const d = new Date()
  d.setDate(d.getDate() - n)
  return toDateStr(d)
}
function toDateStr(d: Date): string {
  const m = `${d.getMonth() + 1}`.padStart(2, '0')
  const day = `${d.getDate()}`.padStart(2, '0')
  return `${d.getFullYear()}-${m}-${day}`
}

function isSelected(id: string): boolean {
  return selectedIds.value.includes(id)
}
function toggle(id: string) {
  const i = selectedIds.value.indexOf(id)
  if (i >= 0) selectedIds.value.splice(i, 1)
  else selectedIds.value.push(id)
}
function selectAll() {
  selectedIds.value = [...sources.main, ...sources.plugins].map(f => f.id)
}
function clearAll() {
  selectedIds.value = []
}
function toggleLevel(lv: string) {
  const i = levels.value.indexOf(lv)
  if (i >= 0) levels.value.splice(i, 1)
  else levels.value.push(lv)
}

function buildRequest(): app.LogUploadRequest {
  return {
    ids: [...selectedIds.value],
    since: since.value,
    until: until.value,
    levels: [...levels.value],
    user_desc: userDesc.value,
    repro_steps: reproSteps.value,
    contact: contact.value,
    collect_env: collectEnv.value,
    locale: navigator.language || '',
    screen: `${window.screen.width}x${window.screen.height}`,
    network: (navigator as unknown as { connection?: { effectiveType?: string } }).connection?.effectiveType || '',
  } as app.LogUploadRequest
}

async function loadSources() {
  loading.value = true
  msg.value = ''
  try {
    const list = await ListLogSources()
    sources.main = list?.main || []
    sources.plugins = list?.plugins || []
  } catch (err) {
    msgOk.value = false
    msg.value = getShortErrorMessage(err, t('app.logUploadLoadFailed'))
  } finally {
    loading.value = false
  }
}

async function refreshEstimate() {
  if (selectedIds.value.length === 0) {
    estimate.value = null
    return
  }
  try {
    estimate.value = await EstimateBundleSize(buildRequest())
  } catch {
    estimate.value = null // 预估失败不阻塞用户（服务端仍会兜底校验）
  }
}

async function openDir() {
  try {
    await OpenLogDirectory()
  } catch (err) {
    msgOk.value = false
    msg.value = getShortErrorMessage(err, t('app.logUploadOpenDirFailed'))
  }
}

async function upload() {
  if (uploadDisabled.value) return
  busy.value = true
  msg.value = ''
  try {
    const res = await UploadLogs(buildRequest())
    msgOk.value = true
    msg.value = t('app.logUploadSuccess', {
      uid: res.upload_uid,
      count: res.accepted_files,
    })
    if (res.truncated) msg.value += ` ${t('app.logUploadTruncatedTag')}`
  } catch (err) {
    // 服务端 413/429/401 等已由后端映射为明确中文提示；此处只做展示，绝不抛未捕获异常
    msgOk.value = false
    msg.value = getShortErrorMessage(err, t('app.logUploadFailed'))
  } finally {
    busy.value = false
  }
}

// 勾选 / 过滤条件变化 → 防抖刷新体积预估（含 2MB 门禁判定）
let estimateTimer: ReturnType<typeof setTimeout> | null = null
watch(
  () => [selectedIds.value.join(','), since.value, until.value, levels.value.join(',')],
  () => {
    if (estimateTimer) clearTimeout(estimateTimer)
    estimateTimer = setTimeout(refreshEstimate, 300)
  }
)

onMounted(loadSources)
</script>

<style scoped>
.lu-panel {
  display: flex;
  flex-direction: column;
  gap: 16px;
  max-width: 720px;
}

.lu-desc {
  font-size: 12px;
  color: var(--text-secondary);
  opacity: 0.85;
  margin: 0;
  line-height: 1.6;
}

.lu-loading,
.lu-empty {
  padding: 16px 0;
  color: var(--text-secondary);
  font-size: 13px;
}

.lu-group {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.lu-group-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.lu-label {
  font-size: 13px;
  font-weight: 500;
  color: var(--text-primary);
}

.lu-inline-actions {
  display: flex;
  gap: 12px;
}

.lu-link {
  background: none;
  border: none;
  padding: 0;
  font-size: 12px;
  color: var(--primary-color);
  cursor: pointer;
}

.lu-link:hover {
  text-decoration: underline;
}

.lu-source-block {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 8px 10px;
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  background: var(--bg-secondary);
}

.lu-source-title {
  font-size: 12px;
  font-weight: 600;
  color: var(--text-secondary);
  margin-bottom: 2px;
}

.lu-source-ver {
  font-weight: 400;
  color: var(--text-muted);
}

.lu-file {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  color: var(--text-primary);
  cursor: pointer;
  padding: 2px 0;
}

.lu-file-name {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.lu-file-meta {
  font-size: 11px;
  color: var(--text-muted);
  flex-shrink: 0;
}

.lu-row {
  display: flex;
  align-items: center;
  gap: 8px;
}

.lu-row-wrap {
  flex-wrap: wrap;
}

.lu-sep {
  color: var(--text-muted);
}

.lu-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  color: var(--text-primary);
  cursor: pointer;
  padding: 4px 10px;
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  background: var(--bg-secondary);
}

.lu-input {
  padding: 8px 10px;
  background: var(--bg-input);
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  color: var(--text-primary);
  font-size: 13px;
  box-sizing: border-box;
}

.lu-input:focus {
  outline: none;
  border-color: var(--primary-color);
}

.lu-textarea {
  width: 100%;
  resize: vertical;
  font-family: inherit;
  line-height: 1.5;
}

.lu-hint {
  font-size: 12px;
  color: var(--text-muted);
  margin: 0;
  line-height: 1.5;
}

.lu-check-line {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  color: var(--text-primary);
  cursor: pointer;
}

.lu-estimate {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 10px;
  padding: 10px 12px;
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  background: var(--bg-secondary);
  font-size: 13px;
  color: var(--text-secondary);
}

.lu-estimate.warn {
  border-color: var(--warning-color, #e6a23c);
}

.lu-estimate.danger {
  border-color: var(--danger-color, #e74c3c);
}

.lu-estimate-tag {
  font-size: 11px;
  padding: 1px 6px;
  border-radius: 3px;
  background: var(--warning-color, #e6a23c);
  color: #fff;
}

.lu-estimate-warn {
  flex-basis: 100%;
  margin: 0;
  color: var(--warning-color, #e6a23c);
  line-height: 1.5;
}

.lu-actions {
  display: flex;
  gap: 10px;
  margin-top: 4px;
}

.lu-btn {
  padding: 9px 20px;
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  background: var(--bg-secondary);
  color: var(--text-secondary);
  font-size: 13px;
  cursor: pointer;
}

.lu-btn:hover:not(:disabled) {
  border-color: var(--primary-color);
  color: var(--primary-color);
}

.lu-btn-primary {
  border: none;
  background: var(--gradient-btn-primary);
  color: #fff;
}

.lu-btn-primary:hover:not(:disabled) {
  opacity: 0.88;
  color: #fff;
}

.lu-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.lu-processing {
  margin: 0;
  font-size: 13px;
  color: var(--text-secondary);
}

.lu-msg {
  margin: 0;
  font-size: 13px;
  color: var(--danger-color, #e74c3c);
  line-height: 1.5;
  word-break: break-all;
}

.lu-msg.ok {
  color: var(--success-color, #27ae60);
}
</style>
