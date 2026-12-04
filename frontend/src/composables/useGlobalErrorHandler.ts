/**
 * 全局错误处理与告警总线（4-9）
 *
 * 统一收集三类错误并驱动全局错误告警：
 * 1. window error / unhandledrejection 未捕获异常（bindGlobalErrorHandler 绑定）
 * 2. 组件渲染错误（main.js 全局 errorHandler 通过 reportError 上报）
 * 3. 后端错误码（parseBackendError 映射为友好提示）
 *
 * 业务级错误仍由各组件自身 toast 处理，此处仅承载"全局告警"，避免弹窗轰炸。
 */
import { ref } from 'vue'
import { handleError, parseBackendError, type ErrorHint, type BackendResponse } from './useErrorHandler'

/** 全局错误项 */
export interface GlobalErrorItem {
  id: number
  /** 归一化后的友好提示 */
  hint: ErrorHint
  /** 原始错误详情 */
  detail: string
  /** 错误发生时间戳 */
  timestamp: number
  /** 错误来源描述，如 '组件渲染错误' / 'window.onerror' */
  context?: string
}

/** 全局错误列表（保留最近 5 条，供弹窗/状态栏展示） */
const errors = ref<GlobalErrorItem[]>([])

/** 全局错误弹窗当前是否可见 */
const dialogVisible = ref(false)

let idCounter = 0

/** 是否为后端统一响应对象（含 code/msg 字段） */
function isBackendResponse(error: unknown): error is BackendResponse {
  return !!error && typeof error === 'object' && 'code' in error
}

/**
 * 上报错误到全局错误总线
 * @param error - 原始错误（Error / string / 后端响应对象）
 * @param context - 来源描述，便于排查
 */
export function reportError(error: unknown, context?: string): void {
  const detail =
    error instanceof Error
      ? error.message
      : typeof error === 'string'
        ? error
        : error && typeof error === 'object'
          ? JSON.stringify(error)
          : ''

  const hint = isBackendResponse(error) ? parseBackendError(error) : handleError(error)

  errors.value.push({ id: ++idCounter, hint, detail, timestamp: Date.now(), context })
  if (errors.value.length > 5) {
    errors.value.splice(0, errors.value.length - 5)
  }

  console.error(`[GlobalError]${context ? ` ${context}` : ''}: ${detail || hint.message}`)
}

/** 关闭指定错误项 */
export function dismissError(id: number): void {
  errors.value = errors.value.filter(e => e.id !== id)
}

/** 清空错误列表 */
export function clearErrors(): void {
  errors.value = []
}

/** 打开/关闭全局错误弹窗 */
export function setDialogVisible(visible: boolean): void {
  dialogVisible.value = visible
}

/**
 * 绑定全局未捕获错误监听（window error / unhandledrejection）
 * 需在应用入口调用一次
 */
export function bindGlobalErrorHandler(): void {
  window.addEventListener('error', (event) => {
    reportError(event.error || event.message, 'window.onerror')
  })

  window.addEventListener('unhandledrejection', (event) => {
    reportError(event.reason, 'unhandledrejection')
  })
}

/** 组合式入口：返回全局错误状态与操作 */
export function useGlobalErrorHandler() {
  return {
    errors,
    dialogVisible,
    reportError,
    dismissError,
    clearErrors,
    setDialogVisible,
  }
}
