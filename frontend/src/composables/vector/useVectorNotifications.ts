/**
 * vector 域通知中心：模块级单例通知队列 + 状态标签。
 */
import { ref, computed } from 'vue'
import { activeTab, type NotifModule, type NotifType, type Notification } from './vectorStatusStore'

export const notifications = ref<Notification[]>([])
let notifIdCounter = 0

const statusLabel = ref('')  // 保留兼容旧代码，后续可逐步迁移

/** 当前标签页显示的通知 */
const activeNotifications = computed(() =>
  notifications.value.filter(n => n.module === activeTab.value || n.module === 'global')
)

/** 添加通知，返回通知 ID */
export function addNotification(module: NotifModule, message: string, type: NotifType = 'info', opts?: { autoDismissOnReady?: boolean; permanent?: boolean }) {
  const id = ++notifIdCounter
  notifications.value.push({ id, module, message, type, ...opts })
  // 非持久、非启动后自动销毁的通知，10 秒后自动消失
  if (!opts?.permanent && !opts?.autoDismissOnReady) {
    setTimeout(() => dismissNotification(id), 10000)
  }
  return id
}

/** 关闭指定通知 */
export function dismissNotification(id: number) {
  const idx = notifications.value.findIndex(n => n.id === id)
  if (idx >= 0) notifications.value.splice(idx, 1)
}

/** 清除指定模块的所有通知 */
export function clearModuleNotifications(module: NotifModule) {
  notifications.value = notifications.value.filter(n => n.module !== module)
}

/** 插件启动成功后，销毁所有 autoDismissOnReady 的通知 */
export function dismissReadyNotifications() {
  notifications.value = notifications.value.filter(n => !n.autoDismissOnReady)
}

/** 兼容旧代码：快速设置状态标签（自动推断模块） */
export function setStatus(module: NotifModule, message: string, type: NotifType = 'info', opts?: { autoDismissOnReady?: boolean; permanent?: boolean }) {
  // 清除同模块旧通知，避免堆叠
  clearModuleNotifications(module)
  addNotification(module, message, type, opts)
}

export function useVectorNotifications() {
  return {
    notifications, activeNotifications, statusLabel,
    addNotification, dismissNotification, clearModuleNotifications, dismissReadyNotifications, setStatus
  }
}
