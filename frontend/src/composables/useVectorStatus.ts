/**
 * vector.vue text/image 域共享状态底座（四页签拆分 · SOLID 项 6）
 *
 * 纯门面（Facade）：只做 i18n 绑定与域模块聚合，对外暴露与拆分前完全一致的
 * 147 个成员（状态 refs + computed + 操作函数），调用方无需任何改动。
 *
 * 职责边界（按域拆分至 ./vector/）：
 * - vectorStatusStore.ts：模块级单例 ref、纯工具函数、本地缓存
 * - useVectorNotifications.ts：通知中心
 * - useVectorPluginControl.ts：插件生命周期、HTTP 健康端口、状态轮询与定时器
 * - useVectorModelStatus.ts：模型状态轮询、模型下载、多模态 EG2
 * - useVectorModeSwitch.ts：模式切换与配置保存
 * - useVectorStoreGuard.ts：存储故障守卫
 * - useVectorIndexControl.ts：索引构建参数、冷热分离、热度开关、索引重建
 *
 * 留在 vector.vue：导入域、图片搜索域、autoScanModels、导入预览状态块、
 * llmHealthTimer/tabDebounceTimer 及 4 个 watch / 生命周期钩子。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  activeTab, currentTextMode, currentImageMode, textModeSwitching, imageModeSwitching,
  pluginEnabled, pluginManagerState, restartingPlugin, showPrivacyWarning, pendingMode,
  storeUnavailable, storeUnavailableReason, storeType, storeResolving, storeDialogDismissed,
  storeUnavailableCode, autoRecovering,
  apiKey, apiKeySaved, hasApiKeyConfigured, maskedApiKeyDisplay,
  customApiUrl, customApiKey, customConfigSaved, hasCustomKeyConfigured, maskedCustomKeyDisplay,
  imageOnlineApiUrl, imageOnlineApiKey, imageOnlineModel, imageOnlineConfigSaved,
  hasImageOnlineKeyConfigured, maskedImageOnlineKeyDisplay,
  modelDownloaded, modelDownloading, downloadType, modelSizeMB, algorithm,
  downloadPercent, downloadTotal, downloadReceived, dlError, downloadSpeed,
  imageDownloadPercent, imageDownloadTotal, imageDownloadReceived, imageDlError, clipModelDownloading,
  cgoEnabled, indexCount, indexRebuilding, vectorStoreMode,
  buildParamFlush, buildParamBatch, buildParamOptimize, buildParamsLoading, buildParamsSaving, buildParamsStatus,
  hotColdEnabled, hotColdSupported, hotColdLoading, hotColdSaving, hotColdStatus,
  heatEnabled, heatSaving, heatStatus,
  schedulerState, schedulerReason, vectorStatus,
  imageIndexCount, imageIndexRebuilding, clipModelDownloaded, clipModelSizeMB,
  multimodalMode, eg2Enabled, eg2Precision, eg2Modalities, eg2Dim, eg2Ready, eg2Saving, eg2Status,
  eg2Downloaded, eg2Downloading, eg2DownloadPercent, eg2DlFileIndex, eg2DlFileTotal, eg2DlError, eg2Importing,
  eg2Loading, eg2DlOverallPercent, eg2DlDoneFiles, eg2DlBytesDone, eg2DlBytesTotal, eg2DlPendingFiles,
  scanStatus, scanMessage, scanRunning,
  healthPort, httpStatusAvailable,
  configLocked,
  restoreFromCache
} from './vector/vectorStatusStore'
import { useVectorNotifications } from './vector/useVectorNotifications'
import { useVectorPluginControl } from './vector/useVectorPluginControl'
import { useVectorModelStatus } from './vector/useVectorModelStatus'
import { useVectorModeSwitch } from './vector/useVectorModeSwitch'
import { useVectorStoreGuard } from './vector/useVectorStoreGuard'
import { useVectorIndexControl } from './vector/useVectorIndexControl'

export type { TextVectorMode, ImageVectorMode, PluginStatusPayload } from './vector/vectorStatusStore'
export type { Eg2LifecycleState } from './vector/useVectorModelStatus'

/**
 * text/image 域共享状态底座：模块级单例，vector.vue 一次解构全部成员。
 */
export function useVectorStatus() {
  const { t } = useI18n()

  const {
    notifications, activeNotifications, statusLabel,
    addNotification, dismissNotification, clearModuleNotifications, dismissReadyNotifications, setStatus
  } = useVectorNotifications()

  const {
    modeSwitching, pluginActuallyRunning, eg2EstimatedSizeMB,
    eg2State, eg2Busy, eg2SaveDisabled,
    updateModelStatus, downloadModel, downloadClipModel,
    saveMultimodalConfig, markEg2Dirty, toggleMultimodalMode, downloadEG2Model, importEG2Model, onApiKeyFocus
  } = useVectorModelStatus()

  const {
    vectorBusy, textModeOptions, imageModeOptions, textModeDescription, imageModeDescription,
    handleTextModeChange, handleImageModeChange, confirmOnlineMode, cancelOnlineMode,
    switchTextMode, switchImageMode,
    saveOnlineKey, saveCustomConfig, saveImageOnlineConfig
  } = useVectorModeSwitch()

  const {
    statusIndicatorClass, statusIndicatorText, fetchHealthPort,
    restartPlugin, autoRecoverVectorPlugin,
    updateIndexStatus, updateImageIndexStatus, startPolling, stopAllTimers
  } = useVectorPluginControl()

  const {
    loadVectorStoreMode, loadIndexBuildParams, saveIndexBuildParams,
    loadHotColdParams, saveHotColdEnabled, loadHeatEnabled, saveHeatEnabled,
    handleRebuildIndex, handleRebuildImageIndex
  } = useVectorIndexControl()

  const {
    retryQdrantStore, confirmFallbackLance, dismissStoreGuard
  } = useVectorStoreGuard()

  const modelName = computed(() => t('vector.localModelNameLabel'))

  return {
    // 状态 refs（text/image 域）
    activeTab, currentTextMode, currentImageMode, textModeSwitching, imageModeSwitching, modeSwitching,
    pluginEnabled, pluginManagerState, pluginActuallyRunning, restartingPlugin, showPrivacyWarning, pendingMode,
    storeUnavailable, storeUnavailableReason, storeType, storeResolving, storeDialogDismissed, storeUnavailableCode,
    autoRecovering,
    apiKey, apiKeySaved, hasApiKeyConfigured, maskedApiKeyDisplay,
    customApiUrl, customApiKey, customConfigSaved, hasCustomKeyConfigured, maskedCustomKeyDisplay,
    imageOnlineApiUrl, imageOnlineApiKey, imageOnlineModel, imageOnlineConfigSaved, hasImageOnlineKeyConfigured, maskedImageOnlineKeyDisplay,
    modelDownloaded, modelDownloading, downloadType, modelSizeMB, modelName, algorithm,
    downloadPercent, downloadTotal, downloadReceived, dlError, downloadSpeed,
    imageDownloadPercent, imageDownloadTotal, imageDownloadReceived, imageDlError, clipModelDownloading,
    cgoEnabled,
    indexCount, indexRebuilding, vectorStoreMode,
    buildParamFlush, buildParamBatch, buildParamOptimize, buildParamsLoading, buildParamsSaving, buildParamsStatus,
    hotColdEnabled, hotColdSupported, hotColdLoading, hotColdSaving, hotColdStatus,
    heatEnabled, heatSaving, heatStatus,
    schedulerState, schedulerReason, vectorStatus, vectorBusy,
    imageIndexCount, imageIndexRebuilding, clipModelDownloaded, clipModelSizeMB,
    multimodalMode, eg2Enabled, eg2Precision, eg2Modalities, eg2Dim, eg2Ready, eg2Saving, eg2Status,
    eg2Downloaded, eg2Downloading, eg2DownloadPercent, eg2DlFileIndex, eg2DlFileTotal, eg2DlError, eg2Importing,
    eg2Loading, eg2DlOverallPercent, eg2DlDoneFiles, eg2DlBytesDone, eg2DlBytesTotal, eg2DlPendingFiles,
    scanStatus, scanMessage, scanRunning,
    notifications, activeNotifications, statusLabel,
    healthPort, httpStatusAvailable,
    configLocked,
    // computed 选项/描述/指示
    textModeOptions, imageModeOptions, textModeDescription, imageModeDescription, eg2EstimatedSizeMB,
    eg2State, eg2Busy, eg2SaveDisabled,
    statusIndicatorClass, statusIndicatorText,
    // 通知
    addNotification, dismissNotification, clearModuleNotifications, dismissReadyNotifications, setStatus,
    // 轮询与状态
    fetchHealthPort, updateModelStatus,
    // 模式切换与生命周期
    handleTextModeChange, handleImageModeChange, restartPlugin,
    autoRecoverVectorPlugin, confirmOnlineMode, cancelOnlineMode,
    retryQdrantStore, confirmFallbackLance, dismissStoreGuard,
    switchTextMode, switchImageMode,
    // 配置保存
    saveOnlineKey, saveCustomConfig, saveImageOnlineConfig, saveMultimodalConfig, markEg2Dirty, toggleMultimodalMode,
    downloadEG2Model, importEG2Model,
    downloadModel,
    // 索引
    updateIndexStatus, loadVectorStoreMode, loadIndexBuildParams, saveIndexBuildParams,
    loadHotColdParams, saveHotColdEnabled, loadHeatEnabled, saveHeatEnabled,
    updateImageIndexStatus, handleRebuildIndex, downloadClipModel, handleRebuildImageIndex,
    // 缓存
    restoreFromCache, onApiKeyFocus,
    // 轮询生命周期
    startPolling, stopAllTimers
  }
}
