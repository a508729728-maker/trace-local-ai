import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { TriggerHook } from '../../wailsjs/go/app/PluginService'
import { SelectFile } from '../../wailsjs/go/app/WatcherService'

// ===== 向量存储维护与知识库备份（设置-索引） =====
// 职责单一：只封装 vector.storage_maintenance / vector.backup_* 的调用与轮询状态，
// 组件只负责展示。与全局资源调度（useResourceMode）完全解耦。

export interface BackupItem {
  name: string
  path: string
  size_bytes: number
  created_at: string
}

/** 字节数 → 易读单位（后端 bytes_removed 为 int64） */
export function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let value = bytes
  let i = 0
  while (value >= 1024 && i < units.length - 1) {
    value /= 1024
    i++
  }
  return `${value.toFixed(i === 0 ? 0 : 1)} ${units[i]}`
}

export function useVectorMaintenance() {
  const { t } = useI18n()

  const maintenanceRunning = ref(false)
  const maintenanceStatus = ref('')
  const maintenanceFailed = ref(false)

  const backupBusy = ref(false)
  const backupOp = ref('') // create / restore
  const backupStatusText = ref('')
  const backupFailed = ref(false)
  const backupPendingRestart = ref(false)
  const backupList = ref<BackupItem[]>([])
  let backupTimer: ReturnType<typeof setInterval> | null = null

  function describeLastReport(rep: any): string {
    if (!rep || !rep.reason) return ''
    return t('vector.storageMaintenanceLast', {
      size: formatBytes(rep.bytes_removed || 0),
      versions: rep.old_versions || 0,
    })
  }

  /** 清理历史版本 + 合并碎片（后端受理即返回，具体进度由后端日志与结果摘要体现） */
  async function runStorageMaintenance() {
    if (maintenanceRunning.value) return
    maintenanceRunning.value = true
    maintenanceStatus.value = ''
    maintenanceFailed.value = false
    try {
      const parsed = JSON.parse(
        await TriggerHook('vector', 'vector.storage_maintenance', JSON.stringify({ action: 'all' })),
      )
      if (typeof parsed.code === 'number' && parsed.code !== 0) {
        maintenanceFailed.value = true
        maintenanceStatus.value = t('vector.storageMaintenanceFailed', {
          error: parsed.message || parsed.error || parsed.code,
        })
        return
      }
      switch (parsed.status) {
        case 'already-running':
          maintenanceStatus.value = t('vector.storageMaintenanceAlreadyRunning')
          break
        case 'cooldown':
          maintenanceStatus.value = t('vector.storageMaintenanceCooldown')
          break
        case 'index-maintenance-running':
          maintenanceStatus.value = t('vector.storageMaintenanceIndexBusy')
          break
        default:
          maintenanceStatus.value = t('vector.storageMaintenanceStarted')
      }
      const last = describeLastReport(parsed.last)
      if (last) maintenanceStatus.value += ` ${last}`
    } catch (err) {
      maintenanceFailed.value = true
      maintenanceStatus.value = t('vector.storageMaintenanceFailed', { error: String(err) })
    } finally {
      maintenanceRunning.value = false
    }
  }

  function stopBackupPolling() {
    if (backupTimer) clearInterval(backupTimer)
    backupTimer = null
  }

  /** 应用一次 backup_status 轮询结果；返回 true 表示任务已终态（停止轮询） */
  function applyBackupStatus(parsed: any): boolean {
    if (Array.isArray(parsed.backups)) backupList.value = parsed.backups
    backupPendingRestart.value = !!parsed.pending_restart
    switch (parsed.phase) {
      case 'running':
        backupStatusText.value = parsed.message || t('vector.backupRunning')
        return false
      case 'done':
        backupStatusText.value = parsed.message || ''
        backupBusy.value = false
        return true
      case 'failed':
        backupFailed.value = true
        backupStatusText.value = t('vector.backupFailedPrefix', { error: parsed.error || parsed.message || '' })
        backupBusy.value = false
        return true
      case 'pending_restart':
        backupStatusText.value = parsed.message || t('vector.backupPendingRestart')
        backupBusy.value = false
        return true
      default:
        backupBusy.value = false
        return true
    }
  }

  async function pollBackupStatus() {
    try {
      const parsed = JSON.parse(await TriggerHook('vector', 'vector.backup_status', '{}'))
      if (typeof parsed.code === 'number' && parsed.code !== 0) return
      if (applyBackupStatus(parsed)) stopBackupPolling()
    } catch {
      // 轮询失败静默：插件可能正在重启
    }
  }

  function startBackupPolling() {
    stopBackupPolling()
    backupTimer = setInterval(() => { void pollBackupStatus() }, 2000)
  }

  async function createBackup() {
    if (backupBusy.value) return
    backupBusy.value = true
    backupOp.value = 'create'
    backupStatusText.value = ''
    backupFailed.value = false
    try {
      const parsed = JSON.parse(await TriggerHook('vector', 'vector.backup_create', '{}'))
      if (typeof parsed.code === 'number' && parsed.code !== 0) {
        backupFailed.value = true
        backupStatusText.value = parsed.detail || parsed.message || String(parsed.code)
        backupBusy.value = false
        return
      }
      backupStatusText.value = parsed.message || t('vector.backupRunning')
      startBackupPolling()
    } catch (err) {
      backupFailed.value = true
      backupStatusText.value = t('vector.backupFailedPrefix', { error: String(err) })
      backupBusy.value = false
    }
  }

  async function restoreBackup() {
    if (backupBusy.value) return
    let picked = ''
    try {
      picked = await SelectFile(t('vector.backupRestoreSelectTitle'), '*.zip')
    } catch {
      return // 用户取消或对话框不可用
    }
    if (!picked) return
    if (!window.confirm(t('vector.backupRestoreConfirm'))) return

    backupBusy.value = true
    backupOp.value = 'restore'
    backupStatusText.value = ''
    backupFailed.value = false
    try {
      const parsed = JSON.parse(
        await TriggerHook('vector', 'vector.backup_restore', JSON.stringify({ zip_path: picked })),
      )
      if (typeof parsed.code === 'number' && parsed.code !== 0) {
        backupFailed.value = true
        backupStatusText.value = parsed.detail || parsed.message || String(parsed.code)
        backupBusy.value = false
        return
      }
      backupStatusText.value = parsed.message || t('vector.backupRunning')
      startBackupPolling()
    } catch (err) {
      backupFailed.value = true
      backupStatusText.value = t('vector.backupFailedPrefix', { error: String(err) })
      backupBusy.value = false
    }
  }

  return {
    maintenanceRunning,
    maintenanceStatus,
    maintenanceFailed,
    runStorageMaintenance,
    backupBusy,
    backupOp,
    backupStatusText,
    backupFailed,
    backupPendingRestart,
    backupList,
    createBackup,
    restoreBackup,
    pollBackupStatus,
    stopBackupPolling,
  }
}
