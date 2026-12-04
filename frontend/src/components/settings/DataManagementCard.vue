<script lang="ts" setup>
// 设置-数据管理：主库 app.db 的快照备份 / 恢复入口。
// 恢复语义：ScheduleStorageRestore 只排队标记，下次启动时才回滚执行；
// 与 AI 无关，错误提示一律走 getShortErrorMessage(..., { aiContext: false })。
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  CreateStorageSnapshot,
  ListStorageSnapshots,
  ScheduleStorageRestore,
  CancelStorageRestore,
  PendingStorageRestore
} from '../../../wailsjs/go/app/DataMaintenanceService'
import { getShortErrorMessage } from '../../composables/useErrorHandler'
import { useToast } from '../../composables/useToast'
import { formatSize } from '../search/format'
import UiButton from '../ui/UiButton.vue'
import UiCard from '../ui/UiCard.vue'

const { t } = useI18n()
const { toastMsg, toastType, showToast } = useToast()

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
const creating = ref(false)
const busyName = ref('')
const snapshots = ref<SnapshotInfo[]>([])
const pending = ref<PendingRestore | null>(null)

function formatTime(iso: string): string {
  if (!iso) return ''
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? iso : d.toLocaleString()
}

async function load() {
  loading.value = true
  try {
    const [snaps, queued] = await Promise.all([ListStorageSnapshots(), PendingStorageRestore()])
    snapshots.value = snaps || []
    pending.value = queued || null
  } catch (e) {
    showToast(getShortErrorMessage(e, t('app.dataMgmtOpLoad'), { aiContext: false }), 'error')
  } finally {
    loading.value = false
  }
}

async function createSnapshot() {
  creating.value = true
  try {
    const snap = await CreateStorageSnapshot()
    showToast(t('app.dataMgmtCreated', { name: snap?.name || '' }), 'success')
    await load()
  } catch (e) {
    showToast(getShortErrorMessage(e, t('app.dataMgmtOpCreate'), { aiContext: false }), 'error')
  } finally {
    creating.value = false
  }
}

async function scheduleRestore(name: string) {
  if (!window.confirm(t('app.dataMgmtRestoreConfirm', { name }))) return
  busyName.value = name
  try {
    await ScheduleStorageRestore(name)
    showToast(t('app.dataMgmtScheduled'), 'warning')
    await load()
  } catch (e) {
    showToast(getShortErrorMessage(e, t('app.dataMgmtOpRestore'), { aiContext: false }), 'error')
  } finally {
    busyName.value = ''
  }
}

async function cancelRestore() {
  busyName.value = pending.value?.snapshot || '-'
  try {
    await CancelStorageRestore()
    showToast(t('app.dataMgmtCancelled'), 'success')
    await load()
  } catch (e) {
    showToast(getShortErrorMessage(e, t('app.dataMgmtOpCancel'), { aiContext: false }), 'error')
  } finally {
    busyName.value = ''
  }
}

onMounted(load)
</script>

<template>
  <div class="data-mgmt">
    <UiCard :title="$t('app.dataMgmtTitle')" :description="$t('app.dataMgmtDesc')">
      <p class="field-hint">{{ $t('app.dataMgmtHint') }}</p>

      <p v-if="pending" class="notice">
        {{ $t('app.dataMgmtPending', { name: pending.snapshot }) }}
        <button
          class="notice-link"
          :disabled="creating || busyName !== ''"
          @click="cancelRestore"
        >
          {{ $t('app.dataMgmtCancelPending') }}
        </button>
      </p>

      <div class="actions">
        <UiButton
          variant="secondary"
          :loading="creating"
          :disabled="creating || busyName !== ''"
          @click="createSnapshot"
        >
          {{ creating ? $t('app.dataMgmtCreating') : $t('app.dataMgmtCreate') }}
        </UiButton>
        <UiButton
          variant="secondary"
          :loading="loading"
          :disabled="loading || creating || busyName !== ''"
          @click="load"
        >
          {{ $t('app.dataMgmtRefresh') }}
        </UiButton>
      </div>

      <div v-if="snapshots.length" class="snapshot-list">
        <div v-for="snap in snapshots" :key="snap.name" class="snapshot-item">
          <div class="snapshot-info">
            <span class="snapshot-name">{{ snap.name }}</span>
            <span class="snapshot-meta">
              {{ formatSize(snap.size) }} · {{ formatTime(snap.created_at) }}
            </span>
          </div>
          <button
            class="restore-link"
            :disabled="creating || busyName !== ''"
            @click="scheduleRestore(snap.name)"
          >
            {{ busyName === snap.name ? $t('common.loading') : $t('app.dataMgmtRestore') }}
          </button>
        </div>
      </div>
      <p v-else-if="!loading" class="field-hint is-muted">{{ $t('app.dataMgmtEmpty') }}</p>
    </UiCard>

    <Transition name="dm-toast">
      <div v-if="toastMsg" class="dm-toast" :class="toastType">{{ toastMsg }}</div>
    </Transition>
  </div>
</template>

<style scoped>
.data-mgmt {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.field-hint {
  margin: 0;
  font-size: var(--font-size-xs);
  line-height: var(--line-height-base);
  color: var(--text-secondary);
}

.field-hint.is-muted {
  color: var(--text-muted);
}

.actions {
  display: flex;
  gap: var(--space-2);
  margin-top: var(--space-3);
}

.notice {
  margin: var(--space-2) 0 0;
  padding: var(--space-2) var(--space-3);
  background: var(--bg-muted);
  border: 1px solid var(--status-warning);
  border-radius: var(--radius-md);
  font-size: var(--font-size-sm);
  color: var(--status-warning);
}

.notice-link {
  margin-left: var(--space-2);
  padding: 0;
  border: none;
  background: transparent;
  color: var(--brand-primary);
  font-size: var(--font-size-sm);
  cursor: pointer;
}

.notice-link:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.snapshot-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  margin-top: var(--space-3);
}

.snapshot-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  background: var(--bg-muted);
  border-radius: var(--radius-md);
}

.snapshot-info {
  display: flex;
  align-items: baseline;
  gap: var(--space-2);
  min-width: 0;
}

.snapshot-name {
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.snapshot-meta {
  flex: 0 0 auto;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.restore-link {
  flex: 0 0 auto;
  padding: 0;
  border: none;
  background: transparent;
  color: var(--brand-primary);
  font-size: var(--font-size-sm);
  cursor: pointer;
}

.restore-link:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.dm-toast {
  position: fixed;
  left: 50%;
  bottom: calc(var(--control-h) + var(--space-4));
  transform: translateX(-50%);
  padding: var(--space-2) var(--space-4);
  background: var(--bg-surface);
  border: 1px solid var(--border-default);
  border-radius: var(--radius-md);
  color: var(--text-primary);
  font-size: var(--font-size-sm);
  box-shadow: var(--shadow-card);
  z-index: 1000;
}

.dm-toast.warning {
  border-color: var(--status-warning);
}

.dm-toast.success {
  border-color: var(--status-success);
}

.dm-toast.error {
  border-color: var(--status-danger);
}

.dm-toast-enter-active,
.dm-toast-leave-active {
  transition:
    opacity var(--duration-base) var(--ease-standard),
    transform var(--duration-base) var(--ease-standard);
}

.dm-toast-enter-from,
.dm-toast-leave-to {
  opacity: 0;
  transform: translateX(-50%) translateY(var(--space-2));
}
</style>
