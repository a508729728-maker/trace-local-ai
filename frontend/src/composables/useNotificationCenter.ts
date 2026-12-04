import { computed, ref } from 'vue'
import * as notificationService from '../../wailsjs/go/app/NotificationService'
import { model } from '../../wailsjs/go/models'

/** 铃铛 4 个 Tab：全部 / 待办 / 系统（含官方）/ 插件 */
export type NotifyTab = 'all' | 'todo' | 'system' | 'plugin'

/** 把具体 source 归入 Tab：official 归入系统，plugin:<id> 归入插件 */
export function tabOf(source: string): Exclude<NotifyTab, 'all'> {
  const s = (source || '').trim()
  if (s === 'todo') return 'todo'
  if (s.startsWith('plugin:')) return 'plugin'
  return 'system'
}

/**
 * 通知中心状态与操作（铃铛唯一数据源）。
 * 轮询 + notification:updated 事件双保险，失败静默不阻塞主流程。
 */
export function useNotificationCenter() {
  const notifications = ref<model.Notification[]>([])
  const loading = ref(false)

  const unreadCount = computed(() => notifications.value.filter(n => !n.read).length)

  const tabCounts = computed<Record<NotifyTab, number>>(() => {
    const counts: Record<NotifyTab, number> = {
      all: notifications.value.length,
      todo: 0,
      system: 0,
      plugin: 0,
    }
    for (const item of notifications.value) {
      const tab = tabOf(item.source || item.kind || '')
      if (!item.read) counts[tab]++
    }
    return counts
  })

  /** 按 Tab 过滤（全部返回原顺序；其余只保留对应来源） */
  function filter(tab: NotifyTab): model.Notification[] {
    if (tab === 'all') return notifications.value
    return notifications.value.filter(n => tabOf(n.source || n.kind || '') === tab)
  }

  async function load(): Promise<void> {
    loading.value = true
    try {
      const list = await notificationService.GetNotifications()
      notifications.value = Array.isArray(list) ? list : []
    } catch (err) {
      console.error('加载消息中心失败:', err)
    } finally {
      loading.value = false
    }
  }

  async function markRead(item: model.Notification): Promise<void> {
    if (item.read) return
    try {
      await notificationService.MarkNotificationRead(item.id)
      item.read = true
    } catch (err) {
      console.error('标记消息已读失败:', err)
    }
  }

  async function markAllRead(): Promise<void> {
    try {
      await notificationService.MarkAllNotificationsRead()
      notifications.value = notifications.value.map(n => ({ ...n, read: true }))
    } catch (err) {
      console.error('全部已读失败:', err)
      await load()
    }
  }

  async function dismiss(item: model.Notification): Promise<void> {
    try {
      await notificationService.DismissNotification(item.id)
      notifications.value = notifications.value.filter(n => n.id !== item.id)
    } catch (err) {
      console.error('忽略消息失败:', err)
      await load()
    }
  }

  return { notifications, loading, unreadCount, tabCounts, filter, load, markRead, markAllRead, dismiss }
}
