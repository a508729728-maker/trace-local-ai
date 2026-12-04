<template>
  <!-- 小铃铛 · 通知中心（全部 / 待办 / 系统 / 插件 四 Tab；简报默认关闭） -->
  <div ref="rootRef" class="notify-wrapper">
    <button class="notify-bell" :title="$t('notify.bellTitle')" @click.stop="toggle">
      <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8">
        <path d="M18 8a6 6 0 0 0-12 0c0 7-3 9-3 9h18s-3-2-3-9" stroke-linecap="round" stroke-linejoin="round"/>
        <path d="M13.7 21a2 2 0 0 1-3.4 0" stroke-linecap="round" stroke-linejoin="round"/>
      </svg>
      <span v-if="unreadCount > 0" class="notify-badge">{{ badgeText }}</span>
    </button>

    <div v-if="open" class="notify-panel" @click.stop>
      <div class="notify-panel-head">
        <span class="notify-panel-title">{{ $t('notify.title') }}</span>
        <button v-if="unreadCount > 0" class="notify-text-btn" @click="markAllRead">
          {{ $t('notify.markAllRead') }}
        </button>
        <button class="notify-close" :title="$t('notify.close')" @click="open = false">×</button>
      </div>

      <!-- 分类 Tab：official 归入系统，plugin:<id> 归入插件 -->
      <div class="notify-tabs">
        <button
          v-for="tab in tabs"
          :key="tab.key"
          :class="['notify-tab', { active: currentTab === tab.key }]"
          @click="currentTab = tab.key"
        >
          {{ $t(tab.label) }}
          <span v-if="tabCounts[tab.key] > 0" class="notify-tab-count">{{ tabCounts[tab.key] }}</span>
        </button>
      </div>

      <div class="notify-list">
        <!-- 每日简报（开关开启时作为「全部」首条展示） -->
        <div v-if="currentTab === 'all' && briefingEnabled" class="notify-item notify-briefing">
          <div class="notify-item-head">
            <span class="notify-kind">📋</span>
            <span class="notify-item-title">{{ $t('notify.briefingTitle') }}</span>
            <span class="notify-item-time">{{ briefing?.date || '' }}</span>
          </div>
          <div class="notify-briefing-stats">
            <span>{{ $t('briefing.created') }} <b>{{ briefing?.today_created || 0 }}</b></span>
            <span>{{ $t('briefing.modified') }} <b>{{ briefing?.today_modified || 0 }}</b></span>
            <span>{{ $t('briefing.deleted') }} <b>{{ briefing?.today_deleted || 0 }}</b></span>
          </div>
          <div v-if="briefing && !briefing.monitoring" class="notify-item-sub warn">{{ $t('briefing.monitoringOff') }}</div>
        </div>

        <div
          v-for="item in visibleItems"
          :key="item.id"
          :class="['notify-item', 'level-' + categoryLevel(item), { unread: !item.read, 'has-link': !!item.link }]"
          @click="onItemClick(item)"
        >
          <div class="notify-item-head">
            <span class="notify-kind">{{ categoryIcon(item) }}</span>
            <span class="notify-item-title">{{ item.title }}</span>
            <span v-if="item.occurrences && item.occurrences > 1" class="notify-count">×{{ item.occurrences }}</span>
            <span class="notify-item-time">{{ formatTime(item.created_at) }}</span>
            <button class="notify-item-dismiss" :title="$t('notify.dismiss')" @click.stop="dismiss(item)">×</button>
          </div>
          <div v-if="item.content" class="notify-item-sub">{{ item.content }}</div>
          <div v-if="item.lifecycle === 'progress'" class="notify-progress">
            <div class="notify-progress-bar" :style="{ width: (item.progress || 0) + '%' }"></div>
          </div>
          <div v-if="item.action?.label" class="notify-item-action">{{ item.action.label }}</div>
        </div>

        <div v-if="visibleItems.length === 0 && !(currentTab === 'all' && briefingEnabled)" class="notify-empty">
          {{ $t(tabEmptyKey) }}
        </div>
      </div>

      <div class="notify-panel-foot">
        <button class="notify-foot-btn" @click="openSettings">{{ $t('notify.settings') }}</button>
        <span v-if="!briefingEnabled" class="notify-foot-hint">{{ $t('notify.briefingOffHint') }}</span>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import * as notificationService from '../../wailsjs/go/app/NotificationService'
import * as briefingService from '../../wailsjs/go/app/BriefingService'
import * as runtime from '../../wailsjs/runtime/runtime'
import { model } from '../../wailsjs/go/models'
import { useNotificationCenter, type NotifyTab } from '../composables/useNotificationCenter'

const emit = defineEmits<{
  (e: 'open-settings'): void
  (e: 'navigate', link: string): void
}>()

const { t } = useI18n()
const { notifications, unreadCount, tabCounts, filter, load, markRead, markAllRead, dismiss } = useNotificationCenter()

/** 消息队列轮询间隔（本地调用开销极低；事件推送时也会立即刷新） */
const POLL_INTERVAL = 60_000

const tabs: Array<{ key: NotifyTab; label: string }> = [
  { key: 'all', label: 'notify.tabAll' },
  { key: 'todo', label: 'notify.tabTodo' },
  { key: 'system', label: 'notify.tabSystem' },
  { key: 'plugin', label: 'notify.tabPlugin' },
]

const rootRef = ref<HTMLElement | null>(null)
const open = ref(false)
const currentTab = ref<NotifyTab>('all')
const briefing = ref<model.Briefing | null>(null)
const briefingEnabled = ref(false)

const badgeText = computed(() => (unreadCount.value > 99 ? '99+' : String(unreadCount.value)))
const visibleItems = computed(() => filter(currentTab.value))
const tabEmptyKey = computed(() => (currentTab.value === 'all' ? 'notify.empty' : 'notify.emptyTab'))

let pollTimer: ReturnType<typeof setInterval> | null = null
let offNotifyEvent: (() => void) | null = null

const loadBriefing = async () => {
  try {
    briefingEnabled.value = await notificationService.GetBriefingEnabled()
    if (!briefingEnabled.value) {
      briefing.value = null
      return
    }
    briefing.value = await briefingService.GetBriefing()
  } catch (err) {
    console.error('加载每日简报失败:', err)
  }
}

const refresh = async () => {
  await Promise.all([load(), loadBriefing()])
}

const toggle = async () => {
  open.value = !open.value
  if (open.value) await refresh()
}

const onItemClick = async (item: model.Notification) => {
  await markRead(item)
  const link = item.link || item.action?.target || ''
  if (!link) return
  if (/^https?:\/\//i.test(link)) {
    try {
      runtime.BrowserOpenURL(link)
    } catch (err) {
      console.error('打开消息链接失败:', err)
    }
    return
  }
  // 内部路由（如 settings.index）：交给 App 统一跳转，禁止外部 URL
  emit('navigate', link)
  open.value = false
}

const openSettings = () => {
  open.value = false
  emit('open-settings')
}

const categoryIcon = (item: model.Notification) => {
  if (item.category === 'progress') return '⏳'
  if (item.category === 'alert') return '⛔'
  if (item.category === 'warning') return '⚠️'
  if (item.level === 'error') return '⛔'
  if (item.level === 'warning') return '⚠️'
  return '📢'
}

const categoryLevel = (item: model.Notification) => {
  if (item.category === 'alert') return 'error'
  if (item.category === 'warning') return 'warning'
  return item.level || 'info'
}

const formatTime = (ts: number) => {
  if (!ts) return ''
  const diff = Date.now() - ts
  if (diff < 60_000) return t('notify.timeJustNow')
  if (diff < 3_600_000) return t('notify.timeMinutes', { n: Math.floor(diff / 60_000) })
  if (diff < 86_400_000) return t('notify.timeHours', { n: Math.floor(diff / 3_600_000) })
  return t('notify.timeDays', { n: Math.floor(diff / 86_400_000) })
}

/** 点击面板外部关闭（不打断面板内交互） */
const onDocumentClick = (e: MouseEvent) => {
  if (!open.value) return
  const el = rootRef.value
  if (el && !el.contains(e.target as Node)) open.value = false
}

onMounted(async () => {
  await refresh()
  pollTimer = setInterval(refresh, POLL_INTERVAL)
  offNotifyEvent = runtime.EventsOn('notification:updated', () => { refresh() })
  document.addEventListener('click', onDocumentClick)
})

onUnmounted(() => {
  if (pollTimer) clearInterval(pollTimer)
  if (offNotifyEvent) offNotifyEvent()
  document.removeEventListener('click', onDocumentClick)
})
</script>

<style scoped>
.notify-wrapper {
  position: relative;
  display: flex;
  align-items: center;
}

/* ===== 铃铛按钮 ===== */
.notify-bell {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 36px;
  height: 36px;
  padding: 0;
  background: transparent;
  border: none;
  border-radius: var(--border-radius);
  color: var(--text-secondary);
  cursor: pointer;
  transition: all var(--transition-speed);
}

.notify-bell:hover {
  background: var(--primary-light);
  color: var(--primary-color);
}

.notify-badge {
  position: absolute;
  top: 2px;
  right: 0;
  min-width: 16px;
  height: 16px;
  padding: 0 4px;
  border-radius: 8px;
  background: #e5484d;
  color: #fff;
  font-size: 10px;
  font-weight: 600;
  line-height: 16px;
  text-align: center;
  box-sizing: border-box;
}

/* ===== 通知面板 ===== */
.notify-panel {
  position: absolute;
  top: calc(100% + 10px);
  right: 0;
  z-index: 200;
  display: flex;
  flex-direction: column;
  width: 380px;
  max-height: 500px;
  background: var(--bg-secondary);
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  box-shadow: 0 12px 32px rgba(0, 0, 0, 0.18);
  overflow: hidden;
}

.notify-panel-head {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 12px 14px 8px;
}

.notify-panel-title {
  flex: 1;
  font-size: 14px;
  font-weight: 600;
  color: var(--text-primary);
}

.notify-text-btn {
  padding: 2px 6px;
  background: transparent;
  border: none;
  color: var(--primary-color);
  font-size: 12px;
  cursor: pointer;
}

.notify-text-btn:hover {
  text-decoration: underline;
}

.notify-close {
  background: none;
  border: none;
  color: var(--text-muted);
  font-size: 18px;
  line-height: 1;
  cursor: pointer;
  padding: 0 2px;
}

.notify-close:hover {
  color: var(--primary-color);
}

/* ===== 分类 Tab ===== */
.notify-tabs {
  display: flex;
  gap: 4px;
  padding: 0 10px 8px;
  border-bottom: 1px solid var(--border-primary);
}

.notify-tab {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 4px 10px;
  background: transparent;
  border: none;
  border-radius: 999px;
  color: var(--text-secondary);
  font-size: 12px;
  cursor: pointer;
  transition: all var(--transition-speed);
}

.notify-tab:hover {
  background: var(--bg-primary);
}

.notify-tab.active {
  background: var(--primary-light);
  color: var(--primary-color);
  font-weight: 600;
}

.notify-tab-count {
  min-width: 14px;
  padding: 0 4px;
  border-radius: 7px;
  background: #e5484d;
  color: #fff;
  font-size: 10px;
  line-height: 14px;
  text-align: center;
}

.notify-list {
  flex: 1;
  overflow-y: auto;
  padding: 6px;
}

.notify-item {
  padding: 10px;
  border-radius: var(--border-radius);
  cursor: default;
  transition: background var(--transition-speed);
}

.notify-item:hover {
  background: var(--bg-primary);
}

.notify-item.has-link {
  cursor: pointer;
}

.notify-item.unread .notify-item-title {
  font-weight: 600;
}

.notify-item.unread {
  box-shadow: inset 2px 0 0 var(--primary-color);
}

.notify-item-head {
  display: flex;
  align-items: center;
  gap: 6px;
}

.notify-kind {
  flex: 0 0 auto;
  font-size: 13px;
}

.notify-item-title {
  flex: 1;
  min-width: 0;
  font-size: 13px;
  color: var(--text-primary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.notify-count {
  flex: 0 0 auto;
  padding: 0 4px;
  border-radius: 6px;
  background: var(--bg-primary);
  color: var(--text-secondary);
  font-size: 10px;
  line-height: 14px;
}

.notify-item-time {
  flex: 0 0 auto;
  font-size: 11px;
  color: var(--text-muted);
}

.notify-item-dismiss {
  flex: 0 0 auto;
  width: 18px;
  height: 18px;
  padding: 0;
  background: transparent;
  border: none;
  border-radius: 4px;
  color: var(--text-muted);
  font-size: 14px;
  line-height: 18px;
  cursor: pointer;
  opacity: 0;
  transition: opacity var(--transition-speed);
}

.notify-item:hover .notify-item-dismiss {
  opacity: 1;
}

.notify-item-dismiss:hover {
  background: var(--border-primary);
  color: var(--text-primary);
}

.notify-item-sub {
  margin-top: 4px;
  font-size: 12px;
  color: var(--text-secondary);
  line-height: 1.5;
  word-break: break-word;
  white-space: pre-wrap;
}

.notify-item-sub.warn {
  color: var(--warning-color, #d98e04);
}

.notify-item-action {
  margin-top: 6px;
  font-size: 12px;
  color: var(--primary-color);
  font-weight: 600;
}

/* 进度条（progress 生命周期，原地更新） */
.notify-progress {
  margin-top: 6px;
  height: 4px;
  border-radius: 2px;
  background: var(--border-primary);
  overflow: hidden;
}

.notify-progress-bar {
  height: 100%;
  background: var(--primary-color);
  transition: width 0.3s ease;
}

.notify-item.level-warning .notify-item-title {
  color: var(--warning-color, #d98e04);
}

.notify-item.level-error .notify-item-title {
  color: #e5484d;
}

.notify-briefing {
  background: var(--bg-primary);
}

.notify-briefing-stats {
  display: flex;
  gap: 14px;
  margin-top: 6px;
  font-size: 12px;
  color: var(--text-secondary);
}

.notify-briefing-stats b {
  color: var(--primary-color);
  font-weight: 600;
}

.notify-empty {
  padding: 28px 12px;
  text-align: center;
  font-size: 12px;
  color: var(--text-muted);
}

.notify-panel-foot {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 14px;
  border-top: 1px solid var(--border-primary);
}

.notify-foot-btn {
  padding: 0;
  background: transparent;
  border: none;
  color: var(--primary-color);
  font-size: 12px;
  cursor: pointer;
}

.notify-foot-btn:hover {
  text-decoration: underline;
}

.notify-foot-hint {
  flex: 1;
  text-align: right;
  font-size: 11px;
  color: var(--text-muted);
}
</style>
