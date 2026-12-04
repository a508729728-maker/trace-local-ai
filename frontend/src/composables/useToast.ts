import { ref } from 'vue'

export type ToastType = 'success' | 'error' | 'warning'

/**
 * 轻量 Toast 状态：多页面共用的"弹 + 自动消失"逻辑。
 * warning 类型默认展示 6s（降级提示较长，避免用户漏看），其余 3s。
 */
export function useToast(duration = 3000, warningDuration = 6000) {
  const toastMsg = ref('')
  const toastType = ref<ToastType>('success')
  let toastTimer: ReturnType<typeof setTimeout> | null = null

  function showToast(msg: string, type: ToastType = 'success') {
    toastMsg.value = msg
    toastType.value = type
    if (toastTimer) clearTimeout(toastTimer)
    toastTimer = setTimeout(() => { toastMsg.value = '' }, type === 'warning' ? warningDuration : duration)
  }

  return { toastMsg, toastType, showToast }
}
