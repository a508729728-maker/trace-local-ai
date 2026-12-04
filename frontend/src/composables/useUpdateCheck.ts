﻿import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'

/** 主程序更新检查结果（对应 Go 端 UpdateService.CheckForUpdate） */
export interface UpdateCheckResult {
  has_update: boolean
  current_version: string
  latest_version: string
  download_url: string
  release_notes: string
  error_message?: string
}

/** 自更新进度状态（对应 Go 端 UpdateService.UpdateProgress，经 update:progress 事件推送） */
export interface UpdateProgress {
  phase: 'idle' | 'downloading' | 'extracting' | 'ready' | 'applying' | 'error'
  downloaded: number
  total: number
  percent: number
  message: string
}

// ===== 模块级单例状态：关于页（手动检查反馈）与更新弹窗（弹窗/进度）共享同一份 =====
const checkingUpdate = ref(false)
const showUpdateModal = ref(false)
const checkResultText = ref('')
const checkResultType = ref<'success' | 'update' | 'error' | ''>('')
const updateInfo = ref<UpdateCheckResult | null>(null)
const updateProgress = ref<UpdateProgress>({ phase: 'idle', downloaded: 0, total: 0, percent: 0, message: '' })
/** 下载/解压/安装中禁止关闭弹窗，避免状态迷失 */
const updateBusy = computed(() => ['downloading', 'extracting', 'applying'].includes(updateProgress.value.phase))

/** 字节数格式化（下载进度显示） */
export function fmtSize(n: number): string {
  if (!n || n <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB']
  let i = 0
  let v = n
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i++ }
  return `${v >= 100 || i === 0 ? Math.round(v) : v.toFixed(1)} ${units[i]}`
}

/** 绑定自更新进度事件（update_service.go setState 推送，驱动弹窗三态切换） */
export function bindUpdateProgressListener(): void {
  import('../../wailsjs/runtime/runtime')
    .then(({ EventsOn }) => {
      EventsOn('update:progress', (p: UpdateProgress) => {
        updateProgress.value = { ...updateProgress.value, ...p }
      })
    })
    .catch((err) => console.error('Failed to bind update progress:', err))
}

export function useUpdateCheck() {
  const { t } = useI18n()

  /** 检查主程序更新。manual=true 手动触发（关于页内显示结果反馈）；false 启动自动检查（有新版本才弹窗提醒，失败静默不打扰） */
  async function checkForUpdate(manual: boolean) {
    if (checkingUpdate.value) return
    checkingUpdate.value = true
    try {
      const UpdateService = await import('../../wailsjs/go/app/UpdateService')
      const result = (await UpdateService.CheckForUpdate()) as UpdateCheckResult
      updateInfo.value = result
      if (result.has_update) {
        if (manual) {
          checkResultText.value = t('app.updateFound', { version: result.latest_version })
          checkResultType.value = 'update'
        } else {
          // 启动自动检查：有新版本时弹窗提醒，其余静默
          showUpdateModal.value = true
        }
      } else if (manual) {
        if (result.error_message) {
          checkResultText.value = t('app.updateCheckFailedDetail', { message: result.error_message })
          checkResultType.value = 'error'
        } else {
          checkResultText.value = t('app.updateLatest')
          checkResultType.value = 'success'
        }
      } else {
        checkResultText.value = ''
      }
    } catch (err) {
      console.error('检查更新失败:', err)
      if (manual) {
        checkResultText.value = t('app.updateCheckFailed')
        checkResultType.value = 'error'
      }
    } finally {
      checkingUpdate.value = false
    }
  }

  /** 用系统默认浏览器打开最新版本下载地址（保留为自动更新失败时的兜底） */
  function downloadUpdate() {
    const url = updateInfo.value?.download_url
    if (url) {
      import('../../wailsjs/runtime/runtime').then(({ BrowserOpenURL }) => {
        BrowserOpenURL(url)
      })
    }
    showUpdateModal.value = false
  }

  /** 开始内建自更新：后台下载 zip，进度经 update:progress 事件推送（失败也在事件中） */
  async function startUpdate() {
    const url = updateInfo.value?.download_url
    if (!url) return
    try {
      const UpdateService = await import('../../wailsjs/go/app/UpdateService')
      await UpdateService.DownloadUpdate(url)
    } catch (err) {
      console.error('启动更新下载失败:', err)
      updateProgress.value = { phase: 'error', downloaded: 0, total: 0, percent: 0, message: t('app.updateStartFailed') }
    }
  }

  /** 取消下载（Go 端会推送 idle 状态回到弹窗初始态） */
  async function cancelUpdate() {
    try {
      const UpdateService = await import('../../wailsjs/go/app/UpdateService')
      await UpdateService.CancelDownload()
    } catch (err) {
      console.error('取消下载失败:', err)
    }
  }

  /** 重启并安装：后台脚本等应用退出后白名单覆盖并自动重启 */
  async function applyUpdate() {
    try {
      const UpdateService = await import('../../wailsjs/go/app/UpdateService')
      await UpdateService.ApplyUpdate()
    } catch (err) {
      console.error('启动安装失败:', err)
      updateProgress.value = { phase: 'error', downloaded: 0, total: 0, percent: 0, message: t('app.updateApplyFailed') }
    }
  }

  /** 关闭更新弹窗：下载/解压/安装中禁止关闭；ready 状态保留（稍后重启可再进入） */
  function dismissUpdateModal() {
    if (updateBusy.value) return
    showUpdateModal.value = false
  }

  return {
    checkingUpdate,
    showUpdateModal,
    checkResultText,
    checkResultType,
    updateInfo,
    updateProgress,
    updateBusy,
    checkForUpdate,
    downloadUpdate,
    startUpdate,
    cancelUpdate,
    applyUpdate,
    dismissUpdateModal
  }
}
