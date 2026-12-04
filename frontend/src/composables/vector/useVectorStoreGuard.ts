/**
 * vector 域存储故障守卫：hook 错误解析与 Qdrant 挂起决策。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { TriggerHook } from '../../../wailsjs/go/app/PluginService'
import { getErrorHint } from '../useErrorHandler'
import {
  storeResolving, storeDialogDismissed, storeType, storeUnavailableCode
} from './vectorStatusStore'
import { setStatus } from './useVectorNotifications'

export function useVectorStoreGuard() {
  const { t } = useI18n()

  /** 结构化提示（标题/描述/解决方案）：由错误码映射，与后端中文原因互补 */
  const storeUnavailableHint = computed(() =>
    storeUnavailableCode.value ? getErrorHint(storeUnavailableCode.value) : null
  )

  /**
   * 统一解析 hook 错误响应，三分支判定：
   * 1. code 为数字 → 非 0 即失败（插件结构化错误，展示中文消息 + 错误码，
   *    消息缺失时兜底取结构化提示标题；错误码与后端 internal/errors/codes.go 一致）。
   * 2. 无 code 但 error 存在 → hook 层包装的传输级/进程级故障
   *    （如 "plugin not running"，hook.go 包装格式无 code 字段），
   *    直接以 error 文案判失败——防止误判成功造成"UI 已保存但配置未写"的假保存。
   * 3. 都没有 → 视为成功（兼容无 code 的正常响应）。
   */
  function resolveHookError(parsed: any): string | null {
    if (parsed && typeof parsed.code === 'number') {
      if (parsed.code === 0) return null
      const msg = parsed.message || parsed.error || parsed.detail || getErrorHint(parsed.code).title
      return t('vector.errorWithCode', { message: msg, code: parsed.code })
    }
    if (parsed && parsed.error) return String(parsed.error)
    return null
  }

  /** 重试 Qdrant：后端立即探测，可用则重建索引恢复业务（不等 30s 探测周期） */
  async function retryQdrantStore() {
    if (storeResolving.value) return
    storeResolving.value = true
    try {
      const result = await TriggerHook('vector', 'vector.resolve_store_fallback', JSON.stringify({ action: 'retry' }))
      const parsed = JSON.parse(result)
      if (parsed.recovered) {
        storeDialogDismissed.value = true
        setStatus('global', parsed.message || t('vector.qdrantRecovered'), 'success')
      } else {
        setStatus('global', parsed.message || t('vector.qdrantStillUnavailable'), 'error')
      }
    } catch (err) {
      console.error('retryQdrantStore error:', err)
      setStatus('global', t('vector.retryRequestFailed'), 'error')
    } finally {
      storeResolving.value = false
    }
  }

  /** 确认降级：显式切换到默认库 LanceDB（本地存储，写持久化配置，不再自动切回 Qdrant） */
  async function confirmFallbackLance() {
    if (storeResolving.value) return
    storeResolving.value = true
    try {
      const result = await TriggerHook('vector', 'vector.resolve_store_fallback', JSON.stringify({ action: 'fallback_lance' }))
      const parsed = JSON.parse(result)
      if (parsed.switched) {
        storeDialogDismissed.value = true
        storeType.value = 'lance'
        setStatus('global', parsed.message || t('vector.switchedToLance'), 'success')
      } else {
        setStatus('global', parsed.message || t('vector.fallbackFailed'), 'error')
      }
    } catch (err) {
      console.error('confirmFallbackLance error:', err)
      setStatus('global', t('vector.fallbackRequestFailed'), 'error')
    } finally {
      storeResolving.value = false
    }
  }

  /** 暂不处理：关闭确认框（业务保持挂起，后台每 30s 探测 Qdrant 恢复后自动解锁） */
  function dismissStoreGuard() {
    storeDialogDismissed.value = true
    setStatus('global', t('vector.storeGuardDismissed'), 'info')
  }

  return {
    storeUnavailableHint,
    resolveHookError, retryQdrantStore, confirmFallbackLance, dismissStoreGuard
  }
}
