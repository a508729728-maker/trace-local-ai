/**
 * vector 域索引与存储配置：构建参数、冷热分离、热度开关、索引重建。
 * 索引状态轮询（updateIndexStatus/updateImageIndexStatus）与定时器同处
 * useVectorPluginControl，避免跨模块重复持有轮询状态。
 */
import { useI18n } from 'vue-i18n'
import { TriggerHook } from '../../../wailsjs/go/app/PluginService'
import { GetHeatEnabled, SetHeatEnabled } from '../../../wailsjs/go/app/ConfigService'
import { getShortErrorMessage } from '../useErrorHandler'
import {
  vectorStoreMode, buildParamFlush, buildParamBatch, buildParamOptimize,
  buildParamsLoading, buildParamsSaving, buildParamsStatus,
  hotColdEnabled, hotColdSupported, hotColdLoading, hotColdSaving, hotColdStatus,
  heatEnabled, heatSaving, heatStatus, indexRebuilding, imageIndexRebuilding,
  indexProgress, type IndexProgressPayload,
  withTimeout
} from './vectorStatusStore'
import { setStatus } from './useVectorNotifications'
import { useVectorStoreGuard } from './useVectorStoreGuard'

/** 进度事件退订函数（模块级单例，避免重复订阅） */
let unsubscribeIndexProgress: (() => void) | null = null

export function useVectorIndexControl() {
  const { t } = useI18n()
  const { resolveHookError } = useVectorStoreGuard()

  /**
   * 订阅单文件索引进度（P0 §3.6）：主程序 kernel 订阅 TopicIndexProgress 后
   * 经 Wails 转发为同名事件 'index:progress'。幂等，重复调用不重复绑定。
   * 事件仅用于实时展示，掉线场景由 GetIndexStatus 轮询兜底。
   */
  function bindIndexProgressListener() {
    if (unsubscribeIndexProgress) return
    import('../../../wailsjs/runtime/runtime')
      .then(({ EventsOn }) => {
        unsubscribeIndexProgress = EventsOn('index:progress', (ev: IndexProgressPayload) => {
          if (!ev || !ev.stage) return
          indexProgress.value = ev
        })
      })
      .catch((err) => console.error('Failed to bind index progress:', err))
  }

  /** 解除进度订阅（页面卸载时调用） */
  function unbindIndexProgressListener() {
    if (unsubscribeIndexProgress) {
      unsubscribeIndexProgress()
      unsubscribeIndexProgress = null
    }
  }

  /** 加载向量存储模式（vector.get_config，失败保持 '' 视为内置存储） */
  async function loadVectorStoreMode() {
    try {
      const result = await TriggerHook('vector', 'vector.get_config', '{}')
      const parsed = JSON.parse(result)
      if (typeof parsed.vector_store === 'string') {
        vectorStoreMode.value = parsed.vector_store
      }
    } catch {
      /* 读取失败保持 ''（未知存储不抑制规模提示） */
    }
  }

  /** 加载索引构建节奏参数（vector_config.json 已持久化的值，含默认） */
  async function loadIndexBuildParams() {
    if (buildParamsLoading.value) return
    buildParamsLoading.value = true
    try {
      const result = await withTimeout(TriggerHook('vector', 'vector.index_params_get', '{}'), 5000)
      const parsed = JSON.parse(result)
      const params = parsed.params || {}
      if (params.flush_interval_files > 0) buildParamFlush.value = params.flush_interval_files
      if (params.lance_batch_size > 0) buildParamBatch.value = params.lance_batch_size
      if (params.index_optimize_threshold > 0) buildParamOptimize.value = params.index_optimize_threshold
    } catch {
      // 静默：插件未就绪时保持默认值
    } finally {
      buildParamsLoading.value = false
    }
  }

  /** 保存索引构建节奏参数（持久化到 vector_config.json，运行时热改生效，无需停止插件） */
  async function saveIndexBuildParams() {
    const flush = Math.max(1, Math.floor(Number(buildParamFlush.value) || 0))
    const batch = Math.max(1, Math.floor(Number(buildParamBatch.value) || 0))
    const optimize = Math.max(1, Math.floor(Number(buildParamOptimize.value) || 0))
    buildParamFlush.value = flush
    buildParamBatch.value = batch
    buildParamOptimize.value = optimize

    buildParamsSaving.value = true
    buildParamsStatus.value = ''
    try {
      const result = await withTimeout(TriggerHook('vector', 'vector.index_params_set', JSON.stringify({
        flush_interval_files: flush,
        lance_batch_size: batch,
        index_optimize_threshold: optimize
      })), 8000)
      const parsed = JSON.parse(result)
      const hookErr = resolveHookError(parsed)
      if (!hookErr) {
        buildParamsStatus.value = t('vector.buildParamsSaved')
      } else {
        buildParamsStatus.value = '❌ ' + hookErr
      }
    } catch (err) {
      buildParamsStatus.value = '❌ ' + getShortErrorMessage(err, t('vector.opSaveParams'))
    } finally {
      buildParamsSaving.value = false
      setTimeout(() => (buildParamsStatus.value = ''), 4000)
    }
  }

  /** 加载冷热分离配置（lance=false 时置灰：当前存储不是 LanceDB） */
  async function loadHotColdParams() {
    if (hotColdLoading.value) return
    hotColdLoading.value = true
    try {
      const parsed = JSON.parse(await withTimeout(TriggerHook('vector', 'vector.hot_cold_get', '{}'), 5000))
      const params = parsed.params || {}
      hotColdEnabled.value = !!params.enabled
      hotColdSupported.value = parsed.lance !== false
    } catch {
      // 静默：插件未就绪时保持默认（关闭）
    } finally {
      hotColdLoading.value = false
    }
  }

  /** 保存冷热分离开关（持久化到 vector_config.json，即时下发到运行中的索引，运行中可热改） */
  async function saveHotColdEnabled() {
    if (hotColdSaving.value) return
    hotColdSaving.value = true
    hotColdStatus.value = ''
    try {
      const parsed = JSON.parse(await withTimeout(TriggerHook('vector', 'vector.hot_cold_set', JSON.stringify({
        enabled: hotColdEnabled.value
      })), 8000))
      const hookErr = resolveHookError(parsed)
      if (!hookErr) {
        if (parsed.params) hotColdEnabled.value = !!parsed.params.enabled
        hotColdStatus.value = t('vector.hotColdSaved')
      } else {
        hotColdStatus.value = '❌ ' + hookErr
      }
    } catch (err) {
      hotColdStatus.value = '❌ ' + getShortErrorMessage(err, t('vector.opSaveParams'))
    } finally {
      hotColdSaving.value = false
      setTimeout(() => (hotColdStatus.value = ''), 4000)
    }
  }

  /** 加载文件热度开关（主程序侧配置，默认关闭） */
  async function loadHeatEnabled() {
    try {
      heatEnabled.value = await GetHeatEnabled()
    } catch {
      // 静默：主程序绑定未就绪时保持默认（关闭）
    }
  }

  /** 保存文件热度开关（主程序侧配置：开启后立即加载历史热度并启动落盘，与插件生命周期无关） */
  async function saveHeatEnabled() {
    if (heatSaving.value) return
    heatSaving.value = true
    heatStatus.value = ''
    try {
      await SetHeatEnabled(heatEnabled.value)
      heatStatus.value = t('vector.heatSaved')
    } catch (err) {
      heatStatus.value = '❌ ' + getShortErrorMessage(err, t('vector.opSaveParams'))
    } finally {
      heatSaving.value = false
      setTimeout(() => (heatStatus.value = ''), 4000)
    }
  }

  async function handleRebuildIndex() {
    indexRebuilding.value = true
    try {
      const result = await TriggerHook('vector', 'vector.rebuild_index', '{}')
      const parsed = JSON.parse(result)
      const hookErr = resolveHookError(parsed)
      if (hookErr) {
        setStatus('text_vector', t('vector.rebuildFailed', { error: hookErr }), 'error')
        return
      }
      setStatus('text_vector', parsed.message || t('vector.textIndexRebuildStarted'), 'info')
    } catch (err) {
      setStatus('text_vector', getShortErrorMessage(err, t('vector.opRebuild')), 'error')
    } finally {
      indexRebuilding.value = false
    }
  }

  async function handleRebuildImageIndex() {
    imageIndexRebuilding.value = true
    try {
      const result = await TriggerHook('vector', 'vector.rebuild_image_index', '{}')
      const parsed = JSON.parse(result)
      const hookErr = resolveHookError(parsed)
      if (hookErr) {
        setStatus('image_vector', t('vector.imageIndexRebuildFailed', { error: hookErr }), 'error')
        return
      }
      setStatus('image_vector', parsed.message || t('vector.imageIndexRebuildStarted'), 'info')
    } catch (err) {
      setStatus('image_vector', getShortErrorMessage(err, t('vector.opImageIndexRebuild')), 'error')
    } finally {
      imageIndexRebuilding.value = false
    }
  }

  return {
    loadVectorStoreMode, loadIndexBuildParams, saveIndexBuildParams,
    loadHotColdParams, saveHotColdEnabled, loadHeatEnabled, saveHeatEnabled,
    handleRebuildIndex, handleRebuildImageIndex,
    bindIndexProgressListener, unbindIndexProgressListener
  }
}
