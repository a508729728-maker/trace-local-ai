/**
 * vector 域模式切换与配置保存（含文本/图片模式选项与描述 computed）。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { TriggerHook } from '../../../wailsjs/go/app/PluginService'
import { getShortErrorMessage } from '../useErrorHandler'
import {
  currentTextMode, currentImageMode, textModeSwitching, imageModeSwitching,
  showPrivacyWarning, pendingMode, cgoEnabled, vectorStatus, configLocked,
  apiKey, apiKeySaved, hasApiKeyConfigured, customApiUrl, customApiKey, customConfigSaved,
  hasCustomKeyConfigured, imageOnlineApiUrl, imageOnlineApiKey, imageOnlineModel,
  imageOnlineConfigSaved, hasImageOnlineKeyConfigured, isCommNotReadyError,
  type TextVectorMode, type ImageVectorMode, type ModeSwitchSpec, type SaveConfigSpec
} from './vectorStatusStore'
import { setStatus, notifications } from './useVectorNotifications'
import { useVectorModelStatus } from './useVectorModelStatus'
import { useVectorPluginControl } from './useVectorPluginControl'
import { useVectorStoreGuard } from './useVectorStoreGuard'

export function useVectorModeSwitch() {
  const { t } = useI18n()
  const { updateModelStatus } = useVectorModelStatus()
  const { autoRecoverVectorPlugin } = useVectorPluginControl()
  const { resolveHookError } = useVectorStoreGuard()

  /** 向量化进行中：后端 handleSetMode 会拒绝切换模型（10114），前端提前禁用入口给出即时反馈 */
  const vectorBusy = computed(() => ['initializing', 'building', 'merging'].includes(vectorStatus.value))

  /** 运行中锁配置的统一禁用理由：锁定优先级高于向量化占用（生命周期约束 vs 临时忙碌） */
  const modeDisabledReason = computed(() => {
    if (configLocked.value) return t('vector.configLockedBadge')
    if (vectorBusy.value) return t('vector.vectorizingBusyBadge')
    return ''
  })

  /** 文本向量模式选项 */
  const textModeOptions = computed(() => {
    const cgoWarn = !cgoEnabled.value ? t('vector.cgoWarn') : ''
    const disabled = vectorBusy.value || configLocked.value
    const reason = modeDisabledReason.value
    return [
      { value: 'local', label: t('vector.textModeLocalLabel'), desc: t('vector.textModeLocalDesc', { cgoWarn }), disabled, disabledReason: reason },
      { value: 'light', label: t('vector.textModeLightLabel'), desc: t('vector.textModeLightDesc'), disabled, disabledReason: reason },
      { value: 'online', label: t('vector.textModeOnlineLabel'), desc: t('vector.textModeOnlineDesc'), disabled, disabledReason: reason },
      { value: 'custom', label: t('vector.textModeCustomLabel'), desc: t('vector.textModeCustomDesc'), disabled, disabledReason: reason }
    ]
  })

  /** 图片向量模式选项 */
  const imageModeOptions = computed(() => {
    const cgoWarn = !cgoEnabled.value ? t('vector.cgoWarn') : ''
    const disabled = vectorBusy.value || configLocked.value
    const reason = modeDisabledReason.value
    return [
      { value: 'none', label: t('vector.imageModeNoneLabel'), desc: t('vector.imageModeNoneDesc'), disabled, disabledReason: reason },
      { value: 'clip', label: t('vector.imageModeClipLabel'), desc: t('vector.imageModeClipDesc', { cgoWarn }), disabled, disabledReason: reason },
      { value: 'image_online', label: t('vector.imageModeOnlineLabel'), desc: t('vector.imageModeOnlineDesc'), disabled, disabledReason: reason }
    ]
  })

  /** 文本向量模式描述 */
  const textModeDescription = computed(() => {
    switch (currentTextMode.value) {
      case 'local':
        return t('vector.textModeLocalDescription')
      case 'light':
        return t('vector.textModeLightDescription')
      case 'online':
        return t('vector.textModeOnlineDescription')
      case 'custom':
        return t('vector.textModeCustomDescription')
    }
  })

  /** 图片向量模式描述 */
  const imageModeDescription = computed(() => {
    switch (currentImageMode.value) {
      case 'none':
        return t('vector.imageModeNoneDescription')
      case 'clip':
        return t('vector.imageModeClipDescription')
      case 'image_online':
        return t('vector.imageModeOnlineDescription')
    }
  })

  /** 处理文本模式切换 */
  function handleTextModeChange(mode: TextVectorMode) {
    if (mode === currentTextMode.value) return
    if (textModeSwitching.value) return  // 防止文本模式并发切换
    // 运行中锁配置（后端 10115 同步拦截）：停止插件 → 修改 → 重启生效
    if (configLocked.value) {
      setStatus('text_vector', t('vector.configLockedDenied'), 'warning')
      return
    }
    // 向量化进行中禁止切换模型（后端 10114 同步拦截）：等待向量化完成后再试
    if (vectorBusy.value) {
      setStatus('text_vector', t('vector.modeSwitchBlockedBusy'), 'warning')
      return
    }
    if (mode === 'online' || mode === 'custom') {
      pendingMode.value = { type: 'text', value: mode }
      showPrivacyWarning.value = true
      return
    }
    switchTextMode(mode)
  }

  /** 处理图片模式切换 */
  function handleImageModeChange(mode: ImageVectorMode) {
    if (mode === currentImageMode.value) return
    if (imageModeSwitching.value) return  // 防止图片模式并发切换
    // 运行中锁配置（后端 10115 同步拦截）：停止插件 → 修改 → 重启生效
    if (configLocked.value) {
      setStatus('image_vector', t('vector.configLockedDenied'), 'warning')
      return
    }
    // 向量化进行中禁止切换模型（后端 10114 同步拦截）：等待向量化完成后再试
    if (vectorBusy.value) {
      setStatus('image_vector', t('vector.modeSwitchBlockedBusy'), 'warning')
      return
    }
    if (mode === 'image_online') {
      pendingMode.value = { type: 'image', value: mode }
      showPrivacyWarning.value = true
      return
    }
    switchImageMode(mode)
  }

  function confirmOnlineMode() {
    showPrivacyWarning.value = false
    if (pendingMode.value.type === 'text') {
      switchTextMode(pendingMode.value.value as TextVectorMode)
    } else {
      switchImageMode(pendingMode.value.value as ImageVectorMode)
    }
  }

  function cancelOnlineMode() {
    showPrivacyWarning.value = false
    pendingMode.value = { type: 'text', value: currentTextMode.value }
  }

  // —— 模式切换同构实现 ——

  async function applyVectorMode<M extends string>(spec: ModeSwitchSpec<M>, mode: M) {
    spec.switching.value = true
    try {
      const params: Record<string, string> = { [spec.paramKey]: mode }
      Object.assign(params, spec.buildParams(mode))
      const callSetMode = async () => JSON.parse(await TriggerHook('vector', 'vector.set_mode', JSON.stringify(params)))
      let parsed = await callSetMode()
      // 通信未就绪：用户已启用插件则自动自愈一次并重试，仍失败再提示手动处理
      if (parsed.error && isCommNotReadyError(parsed.error)) {
        if (await autoRecoverVectorPlugin()) {
          parsed = await callSetMode()
        }
      }
      if (parsed.status === 'ok') {
        spec.current.value = (parsed[spec.responseKey] as M) || mode
        if (parsed.warning) {
          setStatus(spec.statusKey, `⚠️ ${parsed.warning}`, 'warning')
        } else {
          setStatus(spec.statusKey, t(spec.successKey, { label: spec.successLabel(spec.current.value) }), 'success')
        }
      } else if (parsed.error) {
        // 后端回滚了模式，使用后端返回的实际模式
        if (parsed[spec.responseKey]) {
          spec.current.value = parsed[spec.responseKey] as M
        }
        // 自动恢复未能解决：钩子仍未找到/插件未运行，提示用户手动重新加载。
        // 全局横幅（未启动/恢复中）已给出唯一指引时不再堆叠同义提示
        if (isCommNotReadyError(parsed.error)) {
          if (!notifications.value.some(n => n.module === 'global')) {
            setStatus(spec.statusKey,
              t('vector.pluginCommNotReady'), 'warning',
              { permanent: true, autoDismissOnReady: true })
          }
        } else {
          setStatus(spec.statusKey, t('vector.switchFailed', { reason: resolveHookError(parsed) || parsed.error || t('vector.unknownReason') }), 'error')
        }
      } else {
        setStatus(spec.statusKey, t('vector.pluginNotStarted'), 'warning', { autoDismissOnReady: true })
      }
      // 立即同步后端状态，避免轮询延迟导致的状态不一致
      await updateModelStatus()
    } catch (err) {
      setStatus(spec.statusKey, getShortErrorMessage(err, t('vector.opSwitch')), 'error')
      // 异常时也立即同步状态
      await updateModelStatus()
    } finally {
      spec.switching.value = false
    }
  }

  /** 切换文本向量模式 */
  async function switchTextMode(mode: TextVectorMode) {
    await applyVectorMode({
      switching: textModeSwitching,
      statusKey: 'text_vector',
      paramKey: 'mode',
      responseKey: 'mode',
      current: currentTextMode,
      successKey: 'vector.textModeSwitched',
      successLabel: m => textModeOptions.value.find(o => o.value === m)?.label || m,
      buildParams: m => {
        const extra: Record<string, string> = {}
        if (m === 'online') {
          if (apiKey.value.trim() && !apiKey.value.includes('****')) {
            extra.api_key = apiKey.value.trim()
          }
        } else if (m === 'custom') {
          if (customApiUrl.value.trim()) {
            extra.custom_api_url = customApiUrl.value.trim()
          }
          if (customApiKey.value.trim() && !customApiKey.value.includes('****')) {
            extra.custom_api_key = customApiKey.value.trim()
          }
        }
        return extra
      },
    }, mode)
  }

  /** 切换图片向量模式 */
  async function switchImageMode(mode: ImageVectorMode) {
    await applyVectorMode({
      switching: imageModeSwitching,
      statusKey: 'image_vector',
      paramKey: 'image_mode',
      responseKey: 'image_mode',
      current: currentImageMode,
      successKey: 'vector.imageModeSwitched',
      successLabel: m => imageModeOptions.value.find(o => o.value === m)?.label || m,
      buildParams: m => {
        const extra: Record<string, string> = {}
        if (m === 'image_online') {
          if (imageOnlineApiUrl.value.trim()) {
            extra.image_online_api_url = imageOnlineApiUrl.value.trim()
          }
          if (imageOnlineApiKey.value.trim() && !imageOnlineApiKey.value.includes('****')) {
            extra.image_online_api_key = imageOnlineApiKey.value.trim()
          }
          if (imageOnlineModel.value.trim()) {
            extra.image_online_model = imageOnlineModel.value.trim()
          }
        }
        return extra
      },
    }, mode)
  }

  // —— 配置保存同构实现 ——

  async function saveVectorConfig<M extends string>(spec: SaveConfigSpec<M>) {
    spec.switching.value = true
    try {
      const params = spec.buildParams()
      const result = await TriggerHook('vector', 'vector.set_mode', JSON.stringify(params))
      const parsed = JSON.parse(result)
      if (parsed.status === 'ok') {
        setStatus(spec.statusKey, t(spec.successKey), 'success')
        spec.onSaved()
        // 同步后端返回的实际模式
        if (parsed[spec.responseKey]) {
          spec.current.value = parsed[spec.responseKey] as M
        }
      } else if (parsed.error) {
        // 后端可能回滚了模式，使用返回的实际模式
        if (parsed[spec.responseKey]) {
          spec.current.value = parsed[spec.responseKey] as M
        }
        setStatus(spec.statusKey, t('vector.saveFailed', { reason: resolveHookError(parsed) || parsed.error || t('vector.unknownReason') }), 'error')
      } else {
        setStatus(spec.statusKey, getShortErrorMessage(null, t('vector.opSave')), 'error')
      }
      await updateModelStatus()
    } catch (err) {
      setStatus(spec.statusKey, getShortErrorMessage(err, t('vector.opSave')), 'error')
      await updateModelStatus()
    } finally {
      spec.switching.value = false
    }
  }

  async function saveOnlineKey() {
    // 运行中锁配置（后端 10115 同步拦截）：保存按钮已禁用，此处为防御性兜底
    if (configLocked.value) {
      setStatus('text_vector', t('vector.configLockedDenied'), 'warning')
      return
    }
    if (!apiKey.value.trim()) {
      setStatus('text_vector', t('vector.pleaseEnterApiKey'), 'error')
      return
    }
    await saveVectorConfig({
      switching: textModeSwitching,
      statusKey: 'text_vector',
      responseKey: 'mode',
      current: currentTextMode,
      successKey: 'vector.apiKeySaved',
      onSaved: () => {
        apiKeySaved.value = true
        hasApiKeyConfigured.value = true
      },
      buildParams: () => {
        const params: Record<string, string> = { mode: 'online' }
        if (apiKey.value.trim() && !apiKey.value.includes('****')) {
          params.api_key = apiKey.value.trim()
        }
        // 同时发送当前图片模式，保持后端状态一致
        if (currentImageMode.value !== 'none') {
          params.image_mode = currentImageMode.value
        }
        return params
      },
    })
  }

  async function saveCustomConfig() {
    // 运行中锁配置（后端 10115 同步拦截）：保存按钮已禁用，此处为防御性兜底
    if (configLocked.value) {
      setStatus('text_vector', t('vector.configLockedDenied'), 'warning')
      return
    }
    if (!customApiUrl.value.trim()) {
      setStatus('text_vector', t('vector.pleaseEnterApiUrl'), 'error')
      return
    }
    if (!customApiKey.value.trim()) {
      setStatus('text_vector', t('vector.pleaseEnterApiKey'), 'error')
      return
    }
    await saveVectorConfig({
      switching: textModeSwitching,
      statusKey: 'text_vector',
      responseKey: 'mode',
      current: currentTextMode,
      successKey: 'vector.customConfigSaved',
      onSaved: () => {
        customConfigSaved.value = true
        hasCustomKeyConfigured.value = true
      },
      buildParams: () => {
        const params: Record<string, string> = {
          mode: 'custom',
          custom_api_url: customApiUrl.value.trim(),
        }
        if (customApiKey.value.trim() && !customApiKey.value.includes('****')) {
          params.custom_api_key = customApiKey.value.trim()
        }
        // 同时发送当前图片模式，保持后端状态一致
        if (currentImageMode.value !== 'none') {
          params.image_mode = currentImageMode.value
        }
        return params
      },
    })
  }

  async function saveImageOnlineConfig() {
    // 运行中锁配置（后端 10115 同步拦截）：保存按钮已禁用，此处为防御性兜底
    if (configLocked.value) {
      setStatus('image_vector', t('vector.configLockedDenied'), 'warning')
      return
    }
    if (!imageOnlineApiUrl.value.trim()) {
      setStatus('image_vector', t('vector.pleaseEnterApiUrl'), 'error')
      return
    }
    if (!imageOnlineApiKey.value.trim()) {
      setStatus('image_vector', t('vector.pleaseEnterApiKey'), 'error')
      return
    }
    await saveVectorConfig({
      switching: imageModeSwitching,
      statusKey: 'image_vector',
      responseKey: 'image_mode',
      current: currentImageMode,
      successKey: 'vector.imageOnlineConfigSaved',
      onSaved: () => {
        imageOnlineConfigSaved.value = true
        hasImageOnlineKeyConfigured.value = true
      },
      buildParams: () => {
        const params: Record<string, string> = {
          image_mode: 'image_online',
          image_online_api_url: imageOnlineApiUrl.value.trim(),
        }
        if (imageOnlineApiKey.value.trim() && !imageOnlineApiKey.value.includes('****')) {
          params.image_online_api_key = imageOnlineApiKey.value.trim()
        }
        if (imageOnlineModel.value.trim()) {
          params.image_online_model = imageOnlineModel.value.trim()
        }
        return params
      },
    })
  }

  return {
    vectorBusy,
    textModeOptions, imageModeOptions, textModeDescription, imageModeDescription,
    handleTextModeChange, handleImageModeChange,
    confirmOnlineMode, cancelOnlineMode,
    switchTextMode, switchImageMode,
    saveOnlineKey, saveCustomConfig, saveImageOnlineConfig
  }
}
