<script lang="ts" setup>
/**
 * AIActionConfirm - AI 动作确认弹窗（阶段三·阶梯三）
 *
 * 后端在 FC 循环中遇到写类动作（创建/删除文件等）时，
 * 会把「本轮全部待执行动作」合并为一个计划，经 Wails 事件 `ai-action-plan`
 * 推送到这里：用户整体预览动作序列后二次确认，确认结果经 RespondActionPlan
 * 回传后端；未确认的动作一律不执行（后端 fail-closed）。
 *
 * 该组件自行订阅事件、无 props，挂载在 App 根组件即可全局生效。
 * 一次只处理一个计划：后端串行等待确认，不会并发下发多个计划。
 */
import { ref, computed, onMounted, onBeforeUnmount } from 'vue'
import { EventsOn, EventsOff } from '../../wailsjs/runtime/runtime'
import { RespondActionPlan } from '../../wailsjs/go/app/AIService'

/** 与后端 service.PlannedAction 对齐 */
interface PlannedAction {
  tool_call_id: string
  tool: string
  summary: string
  risk: 'medium' | 'high'
  args: string
}

/** 与后端 service.ActionPlan 对齐 */
interface ActionPlan {
  id: string
  query: string
  timeout_sec: number
  actions: PlannedAction[]
}

const plan = ref<ActionPlan | null>(null)
const submitting = ref(false)
const expanded = ref<Record<string, boolean>>({})

let unsubPlan: (() => void) | null = null

onMounted(() => {
  unsubPlan = EventsOn('ai-action-plan', (data: ActionPlan) => {
    plan.value = data
    expanded.value = {}
    submitting.value = false
  })
})

onBeforeUnmount(() => {
  if (unsubPlan) unsubPlan()
  EventsOff('ai-action-plan')
})

const hasHighRisk = computed(() => plan.value?.actions.some(a => a.risk === 'high') ?? false)

function toggleArgs(id: string) {
  expanded.value[id] = !expanded.value[id]
}

/** 提交用户决策；无论成功与否都关闭弹窗（失败时后端会按超时/拒绝兜底） */
async function respond(approved: boolean) {
  if (!plan.value || submitting.value) return
  const planId = plan.value.id
  submitting.value = true
  try {
    await RespondActionPlan(planId, approved)
  } catch (err) {
    console.error('[AIActionConfirm] RespondActionPlan failed:', err)
  } finally {
    submitting.value = false
    plan.value = null
  }
}
</script>

<template>
  <div v-if="plan" class="ac-overlay">
    <div class="ac-dialog" :class="{ 'ac-dialog-risk': hasHighRisk }">
      <div class="ac-title">
        <span class="ac-title-icon">🔐</span>
        <span>{{ $t('aiAction.title') }}</span>
      </div>

      <div class="ac-body">
        <p class="ac-subtitle">{{ $t('aiAction.subtitle') }}</p>

        <div v-if="plan.query" class="ac-query">
          <span class="ac-query-label">{{ $t('aiAction.queryLabel') }}</span>
          <span class="ac-query-text">{{ plan.query }}</span>
        </div>

        <ul class="ac-list">
          <li v-for="(action, idx) in plan.actions" :key="action.tool_call_id || idx" class="ac-item">
            <div class="ac-item-head">
              <span class="ac-badge" :class="action.risk === 'high' ? 'ac-badge-high' : 'ac-badge-medium'">
                {{ action.risk === 'high' ? $t('aiAction.riskHigh') : $t('aiAction.riskMedium') }}
              </span>
              <span class="ac-item-summary">{{ action.summary }}</span>
            </div>
            <button class="ac-args-toggle" @click="toggleArgs(action.tool_call_id || String(idx))">
              {{ expanded[action.tool_call_id || String(idx)] ? $t('aiAction.hideArgs') : $t('aiAction.showArgs') }}
            </button>
            <pre v-if="expanded[action.tool_call_id || String(idx)]" class="ac-args">{{ action.args }}</pre>
          </li>
        </ul>

        <p class="ac-hint">{{ $t('aiAction.rejectAllHint') }} · {{ $t('aiAction.timeoutHint') }}</p>
      </div>

      <div class="ac-actions">
        <button class="ac-btn ac-reject" :disabled="submitting" @click="respond(false)">
          {{ $t('aiAction.reject') }}
        </button>
        <button class="ac-btn ac-approve" :disabled="submitting" @click="respond(true)">
          {{ $t('aiAction.approve') }}
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.ac-overlay {
  position: fixed;
  inset: 0;
  background: rgba(0, 0, 0, 0.5);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 9999;
  backdrop-filter: blur(2px);
}

.ac-dialog {
  background: var(--bg-card);
  border-radius: 12px;
  width: 520px;
  max-width: 92vw;
  max-height: 80vh;
  display: flex;
  flex-direction: column;
  box-shadow: 0 12px 40px rgba(0, 0, 0, 0.2);
  overflow: hidden;
}

.ac-dialog-risk {
  border-top: 3px solid #ff4d4f;
}

.ac-title {
  padding: 16px 22px 12px;
  font-size: 15px;
  font-weight: 600;
  color: var(--text-primary);
  display: flex;
  align-items: center;
  gap: 8px;
  border-bottom: 1px solid var(--border-primary);
}

.ac-title-icon {
  font-size: 16px;
}

.ac-body {
  padding: 16px 22px;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.ac-subtitle {
  margin: 0;
  font-size: 13px;
  color: var(--text-secondary);
  line-height: 1.5;
}

.ac-query {
  display: flex;
  gap: 8px;
  font-size: 13px;
  color: var(--text-secondary);
  background: var(--bg-secondary);
  border-radius: 8px;
  padding: 8px 10px;
  line-height: 1.5;
}

.ac-query-label {
  flex-shrink: 0;
  color: var(--text-muted);
}

.ac-query-text {
  color: var(--text-primary);
  word-break: break-word;
}

.ac-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.ac-item {
  border: 1px solid var(--border-primary);
  border-radius: 8px;
  padding: 10px 12px;
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.ac-item-head {
  display: flex;
  align-items: flex-start;
  gap: 8px;
}

.ac-badge {
  flex-shrink: 0;
  font-size: 11px;
  font-weight: 600;
  padding: 2px 8px;
  border-radius: 10px;
  line-height: 1.6;
}

.ac-badge-high {
  background: rgba(255, 77, 79, 0.12);
  color: #ff4d4f;
}

.ac-badge-medium {
  background: rgba(250, 173, 20, 0.15);
  color: #d48806;
}

.ac-item-summary {
  font-size: 13px;
  color: var(--text-primary);
  line-height: 1.5;
  word-break: break-word;
}

.ac-args-toggle {
  align-self: flex-start;
  background: none;
  border: none;
  padding: 0;
  font-size: 12px;
  color: var(--text-muted);
  cursor: pointer;
  text-decoration: underline;
}

.ac-args {
  margin: 0;
  padding: 8px 10px;
  background: var(--bg-secondary);
  border-radius: 6px;
  font-size: 11px;
  color: var(--text-secondary);
  white-space: pre-wrap;
  word-break: break-all;
  max-height: 160px;
  overflow-y: auto;
}

.ac-hint {
  margin: 0;
  font-size: 12px;
  color: var(--text-muted);
  line-height: 1.5;
}

.ac-actions {
  padding: 14px 22px 18px;
  display: flex;
  justify-content: flex-end;
  gap: 10px;
  border-top: 1px solid var(--border-primary);
}

.ac-btn {
  padding: 8px 18px;
  border: none;
  border-radius: 8px;
  font-size: 13px;
  font-weight: 500;
  cursor: pointer;
  transition: all 0.2s ease;
}

.ac-btn:disabled {
  opacity: 0.6;
  cursor: not-allowed;
}

.ac-reject {
  background: var(--bg-secondary);
  color: var(--text-secondary);
}

.ac-reject:hover:not(:disabled) {
  background: var(--border-primary);
}

.ac-approve {
  background: #ff4d4f;
  color: white;
}

.ac-approve:hover:not(:disabled) {
  opacity: 0.9;
}
</style>
