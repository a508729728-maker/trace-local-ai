<template>
  <!-- 应用内提示宿主：订阅 Go 端 notification:toast，最多同时 3 条 -->
  <div class="notify-toast-host" aria-live="polite">
    <div
      v-for="toast in toasts"
      :key="toast.id"
      :class="['notify-toast', 'level-' + toast.level, { strong: toast.strong, clickable: !!toast.link }]"
      @click="onClick(toast)"
    >
      <div class="notify-toast-head">
        <span class="notify-toast-icon">{{ toast.strong ? '🔔' : 'ℹ️' }}</span>
        <span class="notify-toast-title">{{ toast.title }}</span>
        <button class="notify-toast-close" @click.stop="remove(toast.id)">×</button>
      </div>
      <div v-if="toast.content" class="notify-toast-body">{{ toast.content }}</div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import * as runtime from '../../wailsjs/runtime/runtime'

/** 与 Go notification.ToastPayload 对齐（wails 事件为 JSON，字段为 snake_case） */
interface ToastPayload {
  id: string
  title: string
  content: string
  priority: number
  category: string
  level: string
  strong: boolean
  link?: string
  action?: { type: string; target?: string; label?: string }
}

interface ToastItem extends ToastPayload {
  createdAt: number
}

const emit = defineEmits<{ (e: 'navigate', link: string): void }>()

const MAX_TOASTS = 3
const STRONG_DURATION = 6000
const NORMAL_DURATION = 3000

const toasts = ref<ToastItem[]>([])
const timers = new Map<string, ReturnType<typeof setTimeout>>()
let offToast: (() => void) | null = null

function remove(id: string) {
  toasts.value = toasts.value.filter(t => t.id !== id)
  const timer = timers.get(id)
  if (timer) {
    clearTimeout(timer)
    timers.delete(id)
  }
}

function push(payload: ToastPayload) {
  if (!payload || !payload.title) return
  remove(payload.id)
  const item: ToastItem = { ...payload, createdAt: Date.now() }
  toasts.value = [...toasts.value, item].slice(-MAX_TOASTS)
  const duration = payload.strong ? STRONG_DURATION : NORMAL_DURATION
  timers.set(item.id, setTimeout(() => remove(item.id), duration))
}

function onClick(toast: ToastItem) {
  const link = toast.link || toast.action?.target || ''
  if (!link) {
    remove(toast.id)
    return
  }
  if (/^https?:\/\//i.test(link)) {
    try {
      runtime.BrowserOpenURL(link)
    } catch (err) {
      console.error('打开通知链接失败:', err)
    }
  } else {
    emit('navigate', link)
  }
  remove(toast.id)
}

onMounted(() => {
  offToast = runtime.EventsOn('notification:toast', (payload: ToastPayload) => push(payload))
})

onUnmounted(() => {
  if (offToast) offToast()
  for (const timer of timers.values()) clearTimeout(timer)
  timers.clear()
})
</script>

<style scoped>
.notify-toast-host {
  position: fixed;
  right: 20px;
  bottom: 20px;
  z-index: 3000;
  display: flex;
  flex-direction: column;
  gap: 10px;
  width: 340px;
  pointer-events: none;
}

.notify-toast {
  pointer-events: auto;
  padding: 12px 14px;
  border: 1px solid var(--border-primary);
  border-left: 3px solid var(--primary-color);
  border-radius: var(--border-radius);
  background: var(--bg-secondary);
  box-shadow: 0 10px 28px rgba(0, 0, 0, 0.2);
  animation: notify-toast-in 0.18s ease-out;
  cursor: default;
}

.notify-toast.clickable {
  cursor: pointer;
}

.notify-toast.strong {
  border-left-color: #e5484d;
}

.notify-toast.level-warning {
  border-left-color: var(--warning-color, #d98e04);
}

.notify-toast.level-error {
  border-left-color: #e5484d;
}

.notify-toast-head {
  display: flex;
  align-items: center;
  gap: 6px;
}

.notify-toast-icon {
  flex: 0 0 auto;
  font-size: 13px;
}

.notify-toast-title {
  flex: 1;
  min-width: 0;
  font-size: 13px;
  font-weight: 600;
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.notify-toast-close {
  flex: 0 0 auto;
  padding: 0;
  background: transparent;
  border: none;
  color: var(--text-muted);
  font-size: 16px;
  line-height: 1;
  cursor: pointer;
}

.notify-toast-close:hover {
  color: var(--text-primary);
}

.notify-toast-body {
  margin-top: 4px;
  font-size: 12px;
  color: var(--text-secondary);
  line-height: 1.5;
  word-break: break-word;
  white-space: pre-wrap;
}

@keyframes notify-toast-in {
  from {
    opacity: 0;
    transform: translateY(8px);
  }
  to {
    opacity: 1;
    transform: translateY(0);
  }
}
</style>
