<script lang="ts">
/** 系统状态提示（公告栏"临时借调"：系统异常时优先展示，正常时切回商城公告） */
export interface SystemStatusNotice {
  id: string
  priority: number // 1=紧急 2=警告 3=信息
  title: string
  message: string
  impact: string
  action: string // 跳转目标页面，空=仅提示不可操作
  actionLabel: string
  pluginId?: string // action=plugin 时定位到具体插件详情页
  source: string
  updatedAt: number
}
</script>

<script lang="ts" setup>
/**
 * 系统状态提示详情弹窗（纯 UI 组件）。
 * 弹窗数据（noticeDetail）与动作跳转（onSystemNoticeClick 导航域）留在 App.vue，
 * 本组件只负责展示与回传 close/action 事件。
 */
defineProps<{ notice: SystemStatusNotice | null }>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'action', notice: SystemStatusNotice): void
}>()
</script>

<template>
  <!-- 系统状态提示详情弹窗（点击公告栏状态项弹出，带关闭按钮，完整展示消息与影响） -->
  <div v-if="notice" class="modal-overlay" @click.self="emit('close')">
    <div class="modal-card notice-detail-card">
      <div class="notice-detail-header">
        <span class="notice-detail-title" :class="'pri-' + notice.priority">{{ notice.title }}</span>
        <button class="notice-detail-close" :title="$t('common.close')" @click="emit('close')">×</button>
      </div>
      <p v-if="notice.message" class="notice-detail-message">{{ notice.message }}</p>
      <p v-if="notice.impact" class="notice-detail-impact">{{ notice.impact }}</p>
      <div class="modal-actions">
        <button class="btn btn-secondary" @click="emit('close')">{{ $t('app.gotIt') }}</button>
        <button v-if="notice.action" class="btn btn-primary" @click="emit('action', notice)">
          {{ notice.actionLabel || $t('app.handleNow') }}
        </button>
      </div>
    </div>
  </div>
</template>
<style>
/* 系统状态提示详情弹窗 */
.notice-detail-card {
  max-width: 440px;
}

.notice-detail-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 12px;
  margin-bottom: 14px;
}

.notice-detail-title {
  font-size: 15px;
  font-weight: 600;
  color: var(--text-primary);
  line-height: 1.5;
}

.notice-detail-title.pri-1 {
  color: #ff4d4f;
}

.notice-detail-title.pri-2 {
  color: #d97706;
}

.notice-detail-title.pri-3 {
  color: var(--text-secondary);
}

.notice-detail-close {
  flex-shrink: 0;
  width: 28px;
  height: 28px;
  border: none;
  background: var(--bg-secondary);
  color: var(--text-muted);
  font-size: 18px;
  line-height: 1;
  border-radius: var(--border-radius);
  cursor: pointer;
  transition: all var(--transition-speed);
}

.notice-detail-close:hover {
  background: var(--primary-light);
  color: var(--primary-color);
}

.notice-detail-message {
  font-size: 13px;
  color: var(--text-secondary);
  line-height: 1.7;
  margin: 0 0 8px;
}

.notice-detail-impact {
  font-size: 12px;
  color: var(--text-muted);
  line-height: 1.6;
  margin: 0 0 16px;
}
</style>
