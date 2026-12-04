<script lang="ts" setup>
// 设置-数据管理：向量存储维护 + 知识库备份/恢复
// 只负责存储层操作；资源模式与档位在设置-通用（ResourceGovernorCard）。
import { computed, onMounted, onUnmounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useVectorMaintenance, formatBytes } from '../../composables/useVectorMaintenance'
import { useVectorStatus } from '../../composables/useVectorStatus'
import UiButton from '../ui/UiButton.vue'
import UiCard from '../ui/UiCard.vue'

const { t } = useI18n()

const {
  maintenanceRunning, maintenanceStatus, maintenanceFailed, runStorageMaintenance,
  backupBusy, backupOp, backupStatusText, backupFailed, backupPendingRestart, backupList,
  createBackup, restoreBackup, pollBackupStatus, stopBackupPolling,
} = useVectorMaintenance()

// 插件是否运行以主程序管理器状态为唯一真源，禁止用钩子返回值推断。
const { pluginActuallyRunning } = useVectorStatus()
const isRunning = computed(() => pluginActuallyRunning.value)

onMounted(() => {
  // 进入设置页补一次状态：恢复 pending_restart 跨重启保留，备份列表也随之填充
  void pollBackupStatus()
})

onUnmounted(stopBackupPolling)
</script>

<template>
  <div class="vector-storage">
    <UiCard :title="$t('vector.storageMaintenanceTitle')" :description="$t('vector.storageMaintenanceDesc')">
      <p class="field-hint">{{ $t('vector.storageMaintenanceHint') }}</p>
      <div class="actions">
        <UiButton
          variant="secondary"
          :loading="maintenanceRunning"
          :disabled="!isRunning || maintenanceRunning"
          @click="runStorageMaintenance"
        >
          {{ maintenanceRunning ? $t('vector.storageMaintenanceRunning') : $t('vector.storageMaintenanceButton') }}
        </UiButton>
      </div>
      <p v-if="maintenanceStatus" class="field-hint" :class="{ 'is-error': maintenanceFailed }">
        {{ maintenanceStatus }}
      </p>
    </UiCard>

    <UiCard :title="$t('vector.backupTitle')" :description="$t('vector.backupDesc')">
      <p class="field-hint">{{ $t('vector.backupHint') }}</p>
      <div class="actions">
        <UiButton
          variant="secondary"
          :loading="backupBusy && backupOp === 'create'"
          :disabled="!isRunning || backupBusy"
          @click="createBackup"
        >
          {{ backupBusy && backupOp === 'create' ? $t('vector.backupRunning') : $t('vector.backupCreateButton') }}
        </UiButton>
        <UiButton
          variant="secondary"
          :loading="backupBusy && backupOp === 'restore'"
          :disabled="!isRunning || backupBusy"
          @click="restoreBackup"
        >
          {{ backupBusy && backupOp === 'restore' ? $t('vector.backupRunning') : $t('vector.backupRestoreButton') }}
        </UiButton>
      </div>
      <p v-if="backupStatusText" class="field-hint" :class="{ 'is-error': backupFailed }">
        {{ backupStatusText }}
      </p>
      <div v-if="backupList.length" class="backup-list">
        <div v-for="b in backupList" :key="b.name" class="backup-item">
          <span class="backup-name">{{ b.name }}</span>
          <span class="backup-meta">{{ formatBytes(b.size_bytes) }}</span>
        </div>
      </div>
      <p v-else-if="!backupBusy" class="field-hint is-muted">{{ $t('vector.backupListEmpty') }}</p>
      <p v-if="backupPendingRestart" class="notice">{{ $t('vector.backupPendingRestart') }}</p>
    </UiCard>
  </div>
</template>

<style scoped>
.vector-storage {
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

.field-hint.is-error {
  color: var(--status-danger);
}

.actions {
  display: flex;
  gap: var(--space-2);
  margin-top: var(--space-3);
}

.backup-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  margin-top: var(--space-2);
}

.backup-item {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  background: var(--bg-muted);
  border-radius: var(--radius-md);
}

.backup-name {
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.backup-meta {
  flex: 0 0 auto;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.notice {
  margin: 0;
  padding: var(--space-2) var(--space-3);
  background: var(--bg-muted);
  border: 1px solid var(--status-warning);
  border-radius: var(--radius-md);
  font-size: var(--font-size-sm);
  color: var(--status-warning);
}
</style>
