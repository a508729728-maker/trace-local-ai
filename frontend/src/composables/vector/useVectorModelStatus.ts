/**
 * vector 域模型状态轮询与模型下载/多模态 EG2 操作。
 *
 * 说明：updateModelStatus 是状态回填的唯一入口（含插件生命周期同步），
 * 因此 syncManagerState 与本域同处一模块，供插件控制域复用，避免循环依赖。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { TriggerHook } from '../../../wailsjs/go/app/PluginService'
import { SelectFolderWithTitle } from '../../../wailsjs/go/app/WatcherService'
import { GetPluginStatus } from '../../../wailsjs/go/app/PluginInstallService'
import { getShortErrorMessage } from '../useErrorHandler'
import {
  pluginEnabled, pluginManagerState, textModeSwitching, imageModeSwitching,
  currentTextMode, currentImageMode, schedulerState, schedulerReason, vectorStatus,
  storeUnavailable, storeUnavailableReason, storeUnavailableCode, storeType, storeDialogDismissed,
  modelDownloaded, modelDownloading, downloadType, modelSizeMB, downloadPercent, downloadTotal,
  downloadReceived, dlError, downloadSpeed, clipModelDownloading,
  imageDownloadPercent, imageDownloadTotal, imageDownloadReceived, imageDlError,
  hasApiKeyConfigured, hasCustomKeyConfigured, maskedApiKeyDisplay, apiKeySaved, apiKey,
  maskedCustomKeyDisplay, customConfigSaved, hasImageOnlineKeyConfigured, maskedImageOnlineKeyDisplay,
  imageOnlineConfigSaved, imageIndexCount, cgoEnabled, clipModelDownloaded, clipModelSizeMB,
  multimodalMode, eg2Enabled, eg2Precision, eg2Modalities, eg2Dim, eg2Ready, eg2Saving, eg2Status,
  eg2Downloaded, eg2Downloading, eg2DownloadPercent, eg2DlFileIndex, eg2DlFileTotal, eg2DlError,
  eg2Loading, eg2DlOverallPercent, eg2DlDoneFiles, eg2DlBytesDone, eg2DlBytesTotal, eg2DlPendingFiles,
  eg2Importing, eg2BackendState, eg2Dirty, scanStatus, scanMessage, customApiKey, imageOnlineApiKey,
  configLocked,
  withTimeout, saveToCache
} from './vectorStatusStore'
import { notifications, setStatus, dismissReadyNotifications } from './useVectorNotifications'
import { useVectorStoreGuard } from './useVectorStoreGuard'
import type { TextVectorMode, ImageVectorMode } from './vectorStatusStore'

/**
 * EG2 模型生命周期状态（UI 唯一真源）：
 * not_downloaded 未下载 / downloading 下载中 / importing 导入中 / loading 准备中 /
 * downloaded 已下载未启用 / ready 已就绪 / error 异常。
 */
export type Eg2LifecycleState =
  | 'not_downloaded'
  | 'downloading'
  | 'importing'
  | 'loading'
  | 'downloaded'
  | 'ready'
  | 'error'

export function useVectorModelStatus() {
  const { t } = useI18n()
  const { resolveHookError } = useVectorStoreGuard()

  /** 兼容旧代码：任一模式切换中 */
  const modeSwitching = computed(() => textModeSwitching.value || imageModeSwitching.value)
  const pluginActuallyRunning = computed(() => pluginManagerState.value === 'running')
  /** EG2 预计下载体积（与后端 eg2_estimated_size_mb 同口径：int8→740MB，fp32→3072MB），精度切换即时反馈 */
  const eg2EstimatedSizeMB = computed(() => (eg2Precision.value === 'fp32' ? 3072 : 740))

  /**
   * EG2 生命周期状态机（UI 唯一真源）。
   * v0.3.48 起优先采用插件端聚合字段 eg2_state（插件统一判定，含「off 态绝不为 error」契约）；
   * 仅当旧版插件未下发该字段（空串）时才走本地兜底推导。
   * - importing：前端本地导入流程（插件端无此态），优先级最高
   * - downloading/loading：进行中
   * - ready：可推理（唯一绿色徽标态）
   * - 兜底推导含 off 短路：multimodal_mode=off 时残留错误不构成异常（与插件端 deriveEG2State 同契约）
   */
  const eg2State = computed<Eg2LifecycleState>(() => {
    if (eg2Importing.value) return 'importing'
    if (eg2BackendState.value) return eg2BackendState.value as Eg2LifecycleState
    if (eg2Downloading.value) return 'downloading'
    if (eg2Loading.value) return 'loading'
    if (eg2Ready.value) return 'ready'
    if (eg2DlError.value && multimodalMode.value !== 'off') return 'error'
    if (eg2Downloaded.value) return 'downloaded'
    return 'not_downloaded'
  })

  /** 下载/导入/加载期间为「进行中」：保存与总开关互斥，避免状态自相矛盾 */
  const eg2Busy = computed(() =>
    eg2State.value === 'downloading' || eg2State.value === 'importing' || eg2State.value === 'loading'
  )

  /**
   * 保存按钮禁用条件：保存中，或模型正在下载/导入/加载。
   * 错误态不锁保存——否则用户无法切换精度后重试（会造成死锁）。
   */
  const eg2SaveDisabled = computed(() => eg2Saving.value || eg2Busy.value)

  /** 同步管理器侧生命周期状态（独立于插件钩子，钩子未注册时也能拿到真实状态） */
  async function syncManagerState() {
    try {
      const st = await GetPluginStatus('vector')
      if (st?.state) pluginManagerState.value = String(st.state)
    } catch {
      pluginManagerState.value = 'unloaded'
    }
  }

  /**
   * 插件停止/未启动时清理运行期残留的忙碌标志：hook 不可达（停止/未启动 → 40003/error）后，
   * 最后一次运行期的 vector_status（initializing/building/merging）与下载/加载标志会残留在
   * store，导致模型选项永久锁死且全部显示「向量化中」（2026-11-07 停止插件后实测）。
   * 运行态的瞬时失败不清——构建仍在进行，下一轮轮询以真实值回填。
   */
  function resetStaleBusyIfPluginStopped() {
    if (pluginManagerState.value === 'running') return
    if (['initializing', 'building', 'merging'].includes(vectorStatus.value)) {
      vectorStatus.value = 'idle'
    }
    if (modelDownloading.value) modelDownloading.value = false
    if (eg2Downloading.value) eg2Downloading.value = false
    if (eg2Loading.value) eg2Loading.value = false
    // EG2 错误消息是插件内存态（下载流程失败时写入），插件停止后不可达也不可清——
    // 轮询被拦截（20104/40003/error）时残留旧错误会让 eg2State 恒为 error（2026-11-11 根因）。
    // 非运行态下统一清除，插件恢复后下一轮 get_status 以真实值回填。
    if (eg2DlError.value) eg2DlError.value = ''
  }

  /**
   * 插件不可达时的中性横幅（get_status 被 20104 熔断/40003/超时拦截）。
   * 全局故障只在此处告知用户「插件未就绪、自动恢复中」，绝不投影到 EG2 组件状态机——
   * 否则「插件未就绪」会被渲染成「EG2 异常：模型不可用」（2026-11-11 状态矛盾根因之一）。
   * autoDismissOnReady：插件恢复 ready 后 dismissReadyNotifications 自动清除，单次提醒不堆叠。
   */
  let pluginUnavailableNotified = false
  function notifyPluginUnavailable() {
    if (pluginUnavailableNotified) return
    pluginUnavailableNotified = true
    setStatus('global', t('vector.pluginRecovering'), 'info', { autoDismissOnReady: true })
  }

  async function updateModelStatus() {
    // 管理器生命周期状态独立同步（钩子未注册/未启动时仍可得到真实的 loaded/unloaded）
    await syncManagerState()
    try {
      const result = await withTimeout(TriggerHook('vector', 'vector.get_status', '{}'), 5000)
      const parsed = JSON.parse(result)
      if (parsed.error) {
        resetStaleBusyIfPluginStopped()
        // 手动停止（stopped 态）不是故障：绝不显示「自动恢复中」横幅，
        // 改为提示用户手动启动（Manual Stop ≠ Crashed，v0.9.57 状态机重构）
        if (pluginManagerState.value === 'stopped') {
          setStatus('global', t('vector.pluginStoppedNoAutoStart'), 'warning', { permanent: true, autoDismissOnReady: true })
        } else if (pluginManagerState.value === 'loaded' || pluginManagerState.value === 'unloaded') {
          // 安装后待启动/尚未加载：既不是故障也谈不上「恢复」，只提示一次「点启动」；
          // 避免新装插件首屏就弹「正在后台自动恢复」，并与下方「请点启动」提示重复
          setStatus('global', t('vector.pluginNotStarted'), 'info', { autoDismissOnReady: true })
        } else {
          // 插件不可达/被熔断（如 20104 ErrSearchPluginDown）：只发中性横幅，
          // 绝不把全局故障投影成 EG2 组件异常（off 态更是与 EG2 无关）
          notifyPluginUnavailable()
        }
        return
      }
      // 插件可达：复位「未就绪」横幅的去重标志，下次故障可再次提醒
      pluginUnavailableNotified = false
      if (parsed.enabled !== undefined) {
        pluginEnabled.value = parsed.enabled
        // 仅在管理器确认 running 且钩子上报 ready 时，才算真正启动成功
        if (parsed.enabled && parsed.ready && pluginActuallyRunning.value) {
          dismissReadyNotifications()
          // 状态一致性：插件已实际运行，清除 global 模块残留的错误提示
          // （否则旧的「重启超时」permanent 错误无人清理，会出现「向量化处理中」与「重启超时」并存的状态不一致）
          notifications.value = notifications.value.filter(n => !(n.module === 'global' && n.type === 'error'))
        }
      }
      // v3.0 闲忙感知调度档位（🟢 空闲加速 / 🟡 轻度使用 / 🔴 让出资源）
      if (parsed.scheduler_state !== undefined) {
        schedulerState.value = parsed.scheduler_state
        schedulerReason.value = parsed.scheduler_reason || ''
      }
      // 向量化/索引构建状态（10114 运行中禁切模型的 UI 依据）
      if (parsed.vector_status !== undefined) {
        vectorStatus.value = parsed.vector_status
      }
      // 存储故障守卫（v0.2.19）：Qdrant 停止/报错 → 后端已挂起业务（智能工坊停止向量化），
      // 前端轮询发现后弹出确认框（重试 Qdrant / 降级默认库 lance / 暂不处理）
      if (parsed.store_unavailable !== undefined) {
        const wasUnavailable = storeUnavailable.value
        storeUnavailable.value = parsed.store_unavailable === true
        storeUnavailableReason.value = parsed.store_unavailable_reason || ''
        // 错误码 30109：后端仅挂起态下发，前端凭码取结构化提示（标题 + 解决方案）
        storeUnavailableCode.value = typeof parsed.store_unavailable_code === 'number'
          ? parsed.store_unavailable_code
          : 0
        if (parsed.store_type) storeType.value = parsed.store_type
        // 新一轮故障（可用→不可用）重新武装弹框；同轮挂起用户已选「暂不处理」则不再打扰
        if (!wasUnavailable && storeUnavailable.value) {
          storeDialogDismissed.value = false
        }
      }
      if (!modeSwitching.value) {
        currentTextMode.value = (parsed.mode as TextVectorMode) || 'light'
        currentImageMode.value = (parsed.image_mode as ImageVectorMode) || 'none'
      }
      // BGE 模型下载状态
      modelDownloaded.value = parsed.downloaded || false
      if (parsed.dl_running !== undefined) {
        modelDownloading.value = parsed.dl_running
        downloadPercent.value = parsed.dl_percent || 0
        downloadTotal.value = parsed.dl_total || 0
        downloadReceived.value = parsed.dl_received || 0
        dlError.value = parsed.dl_error || ''
        if (parsed.dl_running) {
          // 防御性 clamp：后端可能因 ContentLength=-1 返回异常值
          const clampedPercent = Math.max(0, Math.min(100, parsed.dl_percent || 0))
          downloadPercent.value = clampedPercent
          if (parsed.dl_total > 0) {
            const speed = parsed.dl_received / (1024 * 1024)
            downloadSpeed.value = `${speed.toFixed(1)}MB`
          }
          setStatus('text_vector', t('vector.downloadingBgeModel', { percent: clampedPercent.toFixed(1) }), 'info')
        } else if (dlError.value) {
          if (dlError.value.includes('所有镜像源均下载失败')) {
            setStatus('global', t('vector.allMirrorsFailed'), 'error', { permanent: true })
          } else {
            setStatus('text_vector', t('vector.bgeDownloadFailedStatus', { error: dlError.value }), 'error')
          }
        } else if (parsed.downloaded) {
          setStatus('text_vector', t('vector.bgeDownloadComplete'), 'success', { autoDismissOnReady: true })
        }
      }
      // 图片模型（CLIP）独立下载进度
      if (parsed.image_dl_running !== undefined) {
        clipModelDownloading.value = parsed.image_dl_running
        imageDownloadPercent.value = parsed.image_dl_percent || 0
        imageDownloadTotal.value = parsed.image_dl_total || 0
        imageDownloadReceived.value = parsed.image_dl_received || 0
        imageDlError.value = parsed.image_dl_error || ''
        if (parsed.image_dl_running) {
          const clampedPercent = Math.max(0, Math.min(100, parsed.image_dl_percent || 0))
          imageDownloadPercent.value = clampedPercent
          setStatus('image_vector', t('vector.downloadingClipModel', { percent: clampedPercent.toFixed(1) }), 'info')
        } else if (imageDlError.value) {
          setStatus('image_vector', t('vector.clipDownloadFailedStatus', { error: imageDlError.value }), 'error')
        } else if (parsed.clip_downloaded) {
          setStatus('image_vector', t('vector.clipDownloadComplete'), 'success', { autoDismissOnReady: true })
        }
      }
      if (!modelDownloading.value) {
        if (parsed.model_size_mb && parsed.model_size_mb > 0) {
          modelSizeMB.value = parsed.model_size_mb
        } else if (parsed.model_size && parsed.model_size > 0) {
          modelSizeMB.value = parsed.model_size / 1024 / 1024
        }
      }
      // CLIP 模型大小（独立于 BGE 下载状态）
      // 在线 API Key 配置状态
      hasApiKeyConfigured.value = parsed.has_api_key === true
      hasCustomKeyConfigured.value = parsed.has_custom_api_key === true
      if (hasApiKeyConfigured.value && parsed.masked_api_key) {
        // 已配置：将脱敏 Key 填入输入框（仿照大厂设计），同时保留标签展示
        maskedApiKeyDisplay.value = parsed.masked_api_key
        apiKeySaved.value = true
        // 如果用户没有正在输入新 Key，回填脱敏值
        if (!apiKey.value || apiKey.value.includes('****')) {
          apiKey.value = parsed.masked_api_key
        }
      }
      if (hasCustomKeyConfigured.value && parsed.masked_custom_api_key) {
        maskedCustomKeyDisplay.value = parsed.masked_custom_api_key
        customConfigSaved.value = true
      }
      if (parsed.has_image_online_api_key) {
        hasImageOnlineKeyConfigured.value = true
        if (parsed.masked_image_online_key) {
          maskedImageOnlineKeyDisplay.value = parsed.masked_image_online_key
          imageOnlineConfigSaved.value = true
        }
      }
      // 保存到本地缓存，避免切换 Tab 时丢失
      saveToCache(parsed)
      // 图片索引数量
      if (parsed.image_index_count !== undefined) {
        imageIndexCount.value = parsed.image_index_count
      }
      // CGO 状态
      if (parsed.cgo_enabled !== undefined) {
        cgoEnabled.value = parsed.cgo_enabled
      }
      // CLIP 模型状态（从独立字段读取）
      if (parsed.clip_downloaded !== undefined) {
        clipModelDownloaded.value = parsed.clip_downloaded
      }
      if (!clipModelDownloading.value) {
        if (parsed.clip_model_size_mb && parsed.clip_model_size_mb > 0) {
          clipModelSizeMB.value = parsed.clip_model_size_mb
        }
      }
      // EG2 多模态状态（P0：配置回读 + 占位；eg2_dl_* 后端恒为初始值，暂不回填）
      // 用户已编辑未保存（eg2Dirty）时跳过这四个可编辑字段的回填：
      // 轮询每 2~3 秒一次，若照常覆盖，用户勾选后会被后端旧值立即还原（"勾选即回退"）。
      if (!eg2Dirty.value) {
        if (parsed.multimodal_mode !== undefined) {
          multimodalMode.value = parsed.multimodal_mode
        }
        if (parsed.eg2_precision !== undefined) {
          eg2Precision.value = parsed.eg2_precision
        }
        if (Array.isArray(parsed.eg2_modalities)) {
          eg2Modalities.value = parsed.eg2_modalities
        }
        if (parsed.eg2_dim !== undefined) {
          eg2Dim.value = parsed.eg2_dim
        }
      }
      if (parsed.eg2_enabled !== undefined) {
        eg2Enabled.value = parsed.eg2_enabled
      }
      if (parsed.eg2_ready !== undefined) {
        eg2Ready.value = parsed.eg2_ready
      }
      // EG2 下载状态：以后端为准（下载 handler 已同步置 running=true，轮询负责收尾）
      if (parsed.eg2_downloaded !== undefined) {
        eg2Downloaded.value = parsed.eg2_downloaded
      }
      if (parsed.eg2_dl_running !== undefined) {
        eg2Downloading.value = parsed.eg2_dl_running
      }
      if (parsed.eg2_dl_percent !== undefined) eg2DownloadPercent.value = parsed.eg2_dl_percent
      if (parsed.eg2_dl_file_index !== undefined) eg2DlFileIndex.value = parsed.eg2_dl_file_index
      if (parsed.eg2_dl_file_total !== undefined) eg2DlFileTotal.value = parsed.eg2_dl_file_total
      if (parsed.eg2_dl_error !== undefined) eg2DlError.value = parsed.eg2_dl_error
      // 加载态与整体进度：UI 状态机的判据（下载中/准备中/已就绪互斥）
      if (parsed.eg2_loading !== undefined) eg2Loading.value = parsed.eg2_loading === true
      if (parsed.eg2_dl_overall_percent !== undefined) eg2DlOverallPercent.value = parsed.eg2_dl_overall_percent || 0
      if (parsed.eg2_dl_done_files !== undefined) eg2DlDoneFiles.value = parsed.eg2_dl_done_files || 0
      if (parsed.eg2_dl_bytes_done !== undefined) eg2DlBytesDone.value = parsed.eg2_dl_bytes_done || 0
      if (parsed.eg2_dl_bytes_total !== undefined) eg2DlBytesTotal.value = parsed.eg2_dl_bytes_total || 0
      if (parsed.eg2_dl_pending_files !== undefined) eg2DlPendingFiles.value = parsed.eg2_dl_pending_files || 0
      // v0.3.48 插件端聚合状态（UI 状态机唯一真源）；旧版插件无此键时保留兜底推导
      if (parsed.eg2_state !== undefined) {
        eg2BackendState.value = parsed.eg2_state || ''
      }
      // 模型扫描状态
      if (parsed.scan_status) {
        scanStatus.value = parsed.scan_status
      }
      if (parsed.scan_message) {
        scanMessage.value = parsed.scan_message
      }
      // 自动检测本地模型仅发生在组件挂载时（autoScanModels），
      // updateModelStatus 轮询不再自动覆盖用户手动选择的模式，
      // 避免每 2 秒将用户选的 "online/custom" 强制切回 "local"。
    } catch (err) {
      console.error('updateModelStatus error:', err)
      // hook 调用异常（停止/未启动/超时）：插件非运行态时清理残留忙碌标志，防止 UI 永久锁死
      resetStaleBusyIfPluginStopped()
      notifyPluginUnavailable()
    }
  }

  async function downloadModel() {
    modelDownloading.value = true
    downloadType.value = 'bge'
    downloadPercent.value = 0
    dlError.value = ''
    setStatus('text_vector', t('vector.startingBgeDownload'), 'info')
    try {
      const result = await TriggerHook('vector', 'vector.download_model', '{}')
      const parsed = JSON.parse(result)
      if (parsed.status === 'downloading') {
        setStatus('text_vector', t('vector.modelDownloadStarted'), 'success')
      } else if (parsed.error) {
        modelDownloading.value = false
        downloadType.value = ''
        dlError.value = parsed.error
        setStatus('text_vector', t('vector.bgeModelDownloadFailed', { error: parsed.error }), 'error')
      }
    } catch (err) {
      modelDownloading.value = false
      downloadType.value = ''
      dlError.value = getShortErrorMessage(err, t('vector.opDownload'))
      setStatus('text_vector', t('vector.bgeDownloadStartFailed', { error: dlError.value }), 'error')
    }
  }

  /** 标记 EG2 配置已被用户编辑：轮询暂停回填，直到保存成功（防"勾选即回退"） */
  function markEg2Dirty() {
    eg2Dirty.value = true
  }

  /**
   * 切换多模态总开关：勾选即保存，失败回滚。
   * 原来的实现只改本地 ref、要另点"保存"才落盘，用户感知就是"勾上又自己弹回去"。
   */
  async function toggleMultimodalMode(enabled: boolean) {
    if (eg2Saving.value) return
    // 运行中锁配置（后端 10115 同步拦截）：开关已禁用，此处为防御性兜底
    if (configLocked.value) {
      eg2Status.value = '⚠ ' + t('vector.configLockedDenied')
      setTimeout(() => (eg2Status.value = ''), 4000)
      return
    }
    const next = enabled ? 'eg2' : 'off'
    const previous = multimodalMode.value
    if (next === previous) return
    multimodalMode.value = next
    eg2Dirty.value = true
    if (!(await saveMultimodalConfig())) {
      // 保存失败：回滚到后端已知值，并让轮询恢复回填
      multimodalMode.value = previous
      eg2Dirty.value = false
    }
  }

  /** 保存 EG2 多模态配置（vector.set_multimodal_mode：P0 仅落配置，不触发模型加载/下载） */
  async function saveMultimodalConfig(): Promise<boolean> {
    if (eg2Saving.value) return false
    // 运行中锁配置（后端 10115 同步拦截）：保存按钮已禁用，此处为防御性兜底
    if (configLocked.value) {
      eg2Status.value = '⚠ ' + t('vector.configLockedDenied')
      setTimeout(() => (eg2Status.value = ''), 4000)
      return false
    }
    eg2Saving.value = true
    eg2Status.value = ''
    try {
      const parsed = JSON.parse(await withTimeout(TriggerHook('vector', 'vector.set_multimodal_mode', JSON.stringify({
        multimodal_mode: multimodalMode.value,
        eg2_precision: eg2Precision.value,
        // 模态不可由用户选择（v0.3.26 架构边界）：EG2 只服务音视频，文本固定 BGE、图片固定 CLIP；
        // 视觉塔已不加载，这里固定 text 以免历史配置残留 vision 时白下 GB 级权重。
        eg2_modalities: ['text'],
        eg2_dim: eg2Dim.value
      })), 8000))
      const hookErr = resolveHookError(parsed)
      if (!hookErr) {
        // 后端回显生效值（与现有模式切换响应范式一致）
        if (parsed.multimodal_mode !== undefined) multimodalMode.value = parsed.multimodal_mode
        eg2Dirty.value = false
        eg2Status.value = t('vector.multimodalSaved')
        return true
      }
      eg2Status.value = '❌ ' + hookErr
      return false
    } catch (err) {
      eg2Status.value = '❌ ' + getShortErrorMessage(err, t('vector.opSave'))
      return false
    } finally {
      eg2Saving.value = false
      setTimeout(() => (eg2Status.value = ''), 4000)
    }
  }

  /**
   * 下载 EG2 多模态模型（vector.download_eg2_model）。
   * 多文件矩阵 + 大体积：handler 同步返回 downloading，进度由 2s 状态轮询回填。
   */
  async function downloadEG2Model() {
    if (eg2Downloading.value) return
    // 依赖树约束：EG2 属非必须组件，必须由用户显式确认后才允许下载（后端强校验 confirm=true）。
    // 页面已常驻展示体积预估与用途说明，点击「下载模型」即视为显式确认，不再叠加二次弹窗
    eg2Downloading.value = true
    eg2DownloadPercent.value = 0
    eg2DlOverallPercent.value = 0
    eg2DlDoneFiles.value = 0
    eg2DlBytesDone.value = 0
    eg2DlBytesTotal.value = 0
    eg2DlPendingFiles.value = 0
    eg2DlFileIndex.value = 0
    eg2DlFileTotal.value = 0
    eg2DlError.value = ''
    try {
      const parsed = JSON.parse(await withTimeout(TriggerHook('vector', 'vector.download_eg2_model', JSON.stringify({ confirm: true })), 10000))
      const hookErr = resolveHookError(parsed)
      if (hookErr) {
        eg2Downloading.value = false
        eg2DlError.value = hookErr
        return
      }
      // 已存在/无需下载：直接收尾；正常下载由轮询驱动
      if (parsed.status === 'ok') {
        eg2Downloading.value = false
        eg2DownloadPercent.value = 100
        eg2DlOverallPercent.value = 100
      }
      await updateModelStatus()
    } catch (err) {
      eg2Downloading.value = false
      eg2DlError.value = getShortErrorMessage(err, t('vector.multimodalDownloadFail'))
    }
  }

  /**
   * EG2 本地模型导入：选文件夹 → 后端扫描 eg2 文件矩阵并原子复制 → 就绪则真实加载校验。
   * 大权重（数百 MB）复制耗时，超时给 10 分钟；完成后回刷状态（eg2_downloaded/eg2_ready）。
   */
  async function importEG2Model() {
    if (eg2Importing.value || eg2Downloading.value) return
    let folder = ''
    try {
      folder = await SelectFolderWithTitle(t('vector.multimodalImportFolderTitle'))
    } catch {
      return
    }
    if (!folder) return

    eg2Importing.value = true
    eg2DlError.value = ''
    try {
      const parsed = JSON.parse(await withTimeout(
        TriggerHook('vector', 'vector.import_eg2_model', JSON.stringify({ folder_path: folder })),
        600000
      ))
      const hookErr = resolveHookError(parsed)
      if (hookErr) {
        eg2DlError.value = hookErr
      } else {
        setStatus('multimodal', parsed.message || t('vector.multimodalImportSuccess'), 'success')
      }
      await updateModelStatus()
    } catch (err) {
      eg2DlError.value = getShortErrorMessage(err, t('vector.multimodalImportFail'))
    } finally {
      eg2Importing.value = false
    }
  }

  async function downloadClipModel() {
    // 依赖树约束：图片向量属非必须组件，必须由用户显式确认后才允许下载（后端强校验 confirm=true）。
    // 页面已展示体积预估，点击「下载模型」即视为显式确认，不再叠加二次弹窗
    clipModelDownloading.value = true
    downloadType.value = 'clip'
    imageDownloadPercent.value = 0
    imageDlError.value = ''
    setStatus('image_vector', t('vector.startingClipDownload'), 'info')
    try {
      const result = await TriggerHook('vector', 'vector.download_clip_model', JSON.stringify({ confirm: true }))
      const parsed = JSON.parse(result)
      if (parsed.status === 'downloading') {
        setStatus('image_vector', t('vector.clipDownloadStarted'), 'success')
      } else if (parsed.error) {
        clipModelDownloading.value = false
        downloadType.value = ''
        imageDlError.value = parsed.error
        setStatus('image_vector', t('vector.clipDownloadFailed', { error: parsed.error }), 'error')
      }
    } catch (err) {
      clipModelDownloading.value = false
      downloadType.value = ''
      imageDlError.value = getShortErrorMessage(err, t('vector.opDownload'))
      setStatus('image_vector', t('vector.clipDownloadStartFailed', { error: imageDlError.value }), 'error')
    }
  }

  // 输入框聚焦时清空脱敏值，允许用户输入新 Key
  function onApiKeyFocus(field: 'online' | 'custom' | 'image') {
    if (field === 'online' && apiKey.value.includes('****')) {
      apiKey.value = ''
      apiKeySaved.value = false
    }
    if (field === 'custom' && customApiKey.value.includes('****')) {
      customApiKey.value = ''
      customConfigSaved.value = false
    }
    if (field === 'image' && imageOnlineApiKey.value.includes('****')) {
      imageOnlineApiKey.value = ''
      imageOnlineConfigSaved.value = false
    }
  }

  return {
    modeSwitching, pluginActuallyRunning, eg2EstimatedSizeMB,
    eg2State, eg2Busy, eg2SaveDisabled,
    syncManagerState,
    updateModelStatus, downloadModel,
    saveMultimodalConfig, markEg2Dirty, toggleMultimodalMode, downloadEG2Model, importEG2Model,
    downloadClipModel, onApiKeyFocus
  }
}
