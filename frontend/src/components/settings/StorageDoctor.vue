<script setup lang="ts">
// 存储体检（P4 精简版）：只读展示遗留库覆盖情况与搜索投影对账，
// 并提供低风险的快照 / 回滚 / 投影重建操作。所有数据来自 DataMaintenanceService。
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  AuditStorage,
  ListStorageSnapshots,
  PendingStorageRestore,
  CreateStorageSnapshot,
  ScheduleStorageRestore,
  CancelStorageRestore,
  RebuildStorageSearchIndex
} from '../../../wailsjs/go/app/DataMaintenanceService'
import { getShortErrorMessage } from '../../composables/useErrorHandler'
import { formatSize } from '../search/format'

const { t } = useI18n()

interface IndexHealth {
  plugin_id: string
  expected: number
  indexed: number
  missing: number
  extra: number
}

interface LegacySource {
  plugin_id: string
  label: string
  path: string
  state: string
  legacy_rows: number
  main_rows: number
  missing: number
  note: string
}

interface SnapshotInfo {
  name: string
  path: string
  size: number
  created_at: string
}

interface PendingRestore {
  snapshot: string
  scheduled_at: string
}

const loading = ref(false)
const busy = ref(false)
const error = ref('')
const notice = ref('')
const generatedAt = ref('')
const dbBytes = ref(0)
const indexHealth = ref<IndexHealth[]>([])
const sources = ref<LegacySource[]>([])
const warnings = ref<string[]>([])
const snapshots = ref<SnapshotInfo[]>([])
const pending = ref<PendingRestore | null>(null)

const STATE_KEY: Record<string, string> = {
  ok: 'app.storageDoctorStateOk',
  missing: 'app.storageDoctorStateMissing',
  migrated: 'app.storageDoctorStateMigrated',
  locked: 'app.storageDoctorStateLocked',
  corrupt: 'app.storageDoctorStateCorrupt'
}

function stateLabel(state: string): string {
  return t(STATE_KEY[state] || 'app.storageDoctorStateMissing')
}

async function load() {
  loading.value = true
  error.value = ''
  try {
    const [report, snaps, queued] = await Promise.all([
      AuditStorage(),
      ListStorageSnapshots(),
      PendingStorageRestore()
    ])
    generatedAt.value = report?.generated_at || ''
    dbBytes.value = report?.db_bytes || 0
    indexHealth.value = report?.index_health || []
    sources.value = report?.sources || []
    warnings.value = report?.warnings || []
    snapshots.value = snaps || []
    pending.value = queued || null
  } catch (e) {
    error.value = getShortErrorMessage(e, t('app.storageDoctorLoadFailed'))
  } finally {
    loading.value = false
  }
}

async function rebuild() {
  busy.value = true
  notice.value = ''
  try {
    const count = await RebuildStorageSearchIndex()
    notice.value = t('app.storageDoctorRebuilt', { count })
    await load()
  } catch (e) {
    error.value = getShortErrorMessage(e, t('app.storageDoctorRebuildFailed'))
  } finally {
    busy.value = false
  }
}

async function createSnapshot() {
  busy.value = true
  notice.value = ''
  try {
    const snap = await CreateStorageSnapshot()
    notice.value = t('app.storageDoctorSnapshotCreated', { name: snap?.name || '' })
    await load()
  } catch (e) {
    error.value = getShortErrorMessage(e, t('app.storageDoctorSnapshotFailed'))
  } finally {
    busy.value = false
  }
}

async function scheduleRestore(name: string) {
  if (!window.confirm(t('app.storageDoctorRestoreConfirm', { name }))) return
  busy.value = true
  notice.value = ''
  try {
    await ScheduleStorageRestore(name)
    notice.value = t('app.storageDoctorRestoreScheduled')
    await load()
  } catch (e) {
    error.value = getShortErrorMessage(e, t('app.storageDoctorRestoreFailed'))
  } finally {
    busy.value = false
  }
}

async function cancelRestore() {
  busy.value = true
  try {
    await CancelStorageRestore()
    await load()
  } catch (e) {
    error.value = getShortErrorMessage(e, t('app.storageDoctorRestoreFailed'))
  } finally {
    busy.value = false
  }
}

onMounted(load)
</script>

<template>
  <div class="sd-panel">
    <p class="sd-desc">{{ $t('app.storageDoctorDesc') }}</p>

    <div class="sd-toolbar">
      <span class="sd-meta">{{ $t('app.storageDoctorDbSize', { size: formatSize(dbBytes) }) }}</span>
      <span v-if="generatedAt" class="sd-meta">{{ $t('app.storageDoctorGeneratedAt', { time: generatedAt }) }}</span>
      <button class="btn btn-secondary btn-sm" :disabled="loading || busy" @click="load">
        {{ loading ? $t('common.loading') : $t('app.storageDoctorRefresh') }}
      </button>
    </div>

    <p v-if="error" class="sd-banner sd-banner-error">{{ error }}</p>
    <p v-else-if="notice" class="sd-banner sd-banner-ok">{{ notice }}</p>
    <p v-else-if="!loading && warnings.length === 0" class="sd-banner sd-banner-ok">
      {{ $t('app.storageDoctorHealthy') }}
    </p>

    <!-- 搜索投影对账 -->
    <section class="sd-card">
      <header class="sd-card-head">
        <h3>{{ $t('app.storageDoctorIndexTitle') }}</h3>
        <button
          class="btn btn-secondary btn-sm"
          :disabled="busy || indexHealth.length === 0"
          @click="rebuild"
        >
          {{ $t('app.storageDoctorRebuild') }}
        </button>
      </header>
      <p v-if="indexHealth.length === 0" class="sd-empty">{{ $t('app.storageDoctorIndexEmpty') }}</p>
      <table v-else class="sd-table">
        <thead>
          <tr>
            <th>{{ $t('app.storageDoctorPlugin') }}</th>
            <th class="num">{{ $t('app.storageDoctorExpected') }}</th>
            <th class="num">{{ $t('app.storageDoctorIndexed') }}</th>
            <th class="num">{{ $t('app.storageDoctorMissing') }}</th>
            <th class="num">{{ $t('app.storageDoctorExtra') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="row in indexHealth" :key="row.plugin_id">
            <td>{{ row.plugin_id }}</td>
            <td class="num">{{ row.expected }}</td>
            <td class="num">{{ row.indexed }}</td>
            <td class="num" :class="{ warn: row.missing > 0 }">{{ row.missing }}</td>
            <td class="num" :class="{ warn: row.extra > 0 }">{{ row.extra }}</td>
          </tr>
        </tbody>
      </table>
    </section>

    <!-- 遗留数据覆盖 -->
    <section class="sd-card">
      <header class="sd-card-head">
        <h3>{{ $t('app.storageDoctorLegacyTitle') }}</h3>
      </header>
      <p v-if="sources.length === 0" class="sd-empty">{{ $t('app.storageDoctorLegacyEmpty') }}</p>
      <table v-else class="sd-table">
        <thead>
          <tr>
            <th>{{ $t('app.storageDoctorSource') }}</th>
            <th>{{ $t('app.storageDoctorState') }}</th>
            <th class="num">{{ $t('app.storageDoctorLegacyRows') }}</th>
            <th class="num">{{ $t('app.storageDoctorMainRows') }}</th>
            <th class="num">{{ $t('app.storageDoctorGap') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="row in sources" :key="row.plugin_id + row.path">
            <td>
              <div class="sd-source-name">{{ row.label }}（{{ row.plugin_id }}）</div>
              <div class="sd-source-path" :title="row.path">{{ row.path }}</div>
            </td>
            <td><span class="sd-state">{{ stateLabel(row.state) }}</span></td>
            <td class="num">{{ row.legacy_rows }}</td>
            <td class="num">{{ row.main_rows }}</td>
            <td class="num" :class="{ warn: row.missing > 0 }">{{ row.missing }}</td>
          </tr>
        </tbody>
      </table>
    </section>

    <!-- 快照与回滚 -->
    <section class="sd-card">
      <header class="sd-card-head">
        <h3>{{ $t('app.storageDoctorSnapshots') }}</h3>
        <button class="btn btn-secondary btn-sm" :disabled="busy" @click="createSnapshot">
          {{ $t('app.storageDoctorCreateSnapshot') }}
        </button>
      </header>
      <p v-if="pending" class="sd-pending">
        {{ $t('app.storageDoctorPending', { name: pending.snapshot }) }}
        <button class="sd-link" :disabled="busy" @click="cancelRestore">
          {{ $t('app.storageDoctorCancelRestore') }}
        </button>
      </p>
      <p v-else class="sd-hint">{{ $t('app.storageDoctorRestoreHint') }}</p>
      <p v-if="snapshots.length === 0" class="sd-empty">{{ $t('app.storageDoctorNoSnapshot') }}</p>
      <ul v-else class="sd-snapshots">
        <li v-for="snap in snapshots" :key="snap.name" class="sd-snapshot">
          <span class="sd-snapshot-name">{{ snap.name }}</span>
          <span class="sd-meta">{{ formatSize(snap.size) }}</span>
          <button class="sd-link" :disabled="busy" @click="scheduleRestore(snap.name)">
            {{ $t('app.storageDoctorScheduleRestore') }}
          </button>
        </li>
      </ul>
    </section>
  </div>
</template>

<style scoped>
.sd-panel {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.sd-desc {
  margin: 0;
  color: var(--text-secondary);
  font-size: var(--font-size-md);
  line-height: var(--line-height-relaxed);
}

.sd-toolbar {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex-wrap: wrap;
}

.sd-meta {
  color: var(--text-muted);
  font-size: var(--font-size-xs);
}

.sd-banner {
  margin: 0;
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-md);
  font-size: var(--font-size-md);
}

.sd-banner-ok {
  background: var(--brand-light);
  color: var(--brand-primary);
}

.sd-banner-error {
  background: var(--danger-light, rgba(220, 38, 38, 0.08));
  color: var(--danger, #dc2626);
}

.sd-card {
  padding: var(--space-3);
  border: 1px solid var(--border-subtle, var(--border-color));
  border-radius: var(--radius-md);
  background: var(--bg-surface);
}

.sd-card-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
  margin-bottom: var(--space-2);
}

.sd-card-head h3 {
  margin: 0;
  font-size: var(--font-size-md);
  color: var(--text-primary);
}

.sd-empty {
  margin: 0;
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}

.sd-table {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--font-size-sm);
}

.sd-table th,
.sd-table td {
  padding: var(--space-2);
  border-bottom: 1px solid var(--border-subtle, var(--border-color));
  text-align: left;
  color: var(--text-secondary);
}

.sd-table th {
  font-weight: 600;
  color: var(--text-muted);
  font-size: var(--font-size-xs);
}

.sd-table .num {
  text-align: right;
  font-variant-numeric: tabular-nums;
}

.sd-table .warn {
  color: var(--danger, #dc2626);
  font-weight: 600;
}

.sd-source-name {
  color: var(--text-primary);
}

.sd-source-path {
  max-width: 420px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-muted);
  font-size: var(--font-size-xs);
}

.sd-state {
  color: var(--text-secondary);
}

.sd-pending {
  margin: 0 0 var(--space-2);
  color: var(--brand-primary);
  font-size: var(--font-size-sm);
}

.sd-hint {
  margin: 0 0 var(--space-2);
  color: var(--text-muted);
  font-size: var(--font-size-xs);
}

.sd-snapshots {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  margin: 0;
  padding: 0;
  list-style: none;
}

.sd-snapshot {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}

.sd-snapshot-name {
  color: var(--text-primary);
  font-size: var(--font-size-sm);
  font-family: var(--font-mono, monospace);
}

.sd-link {
  margin-left: auto;
  padding: 0;
  border: none;
  background: transparent;
  color: var(--brand-primary);
  font-size: var(--font-size-sm);
  cursor: pointer;
}

.sd-link:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
</style>
