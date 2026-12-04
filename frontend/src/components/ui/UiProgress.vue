<script setup lang="ts">
/**
 * 标准进度条：确定进度（value 0~100）/ 不确定进度（indeterminate，用于加载/校验等无总量阶段）。
 * 进度只做展示，不承担点击语义——操作一律交给独立的按钮（避免"进度按钮"误导用户）。
 */
import { computed } from 'vue'

const props = withDefaults(defineProps<{
  /** 进度百分比 0~100；indeterminate 为 true 时忽略 */
  value?: number
  /** 不确定进度：无总量信息时使用（如模型加载/校验） */
  indeterminate?: boolean
  /** 进度条上方说明文字 */
  label?: string
  size?: 'sm' | 'md'
  tone?: 'brand' | 'success' | 'danger'
}>(), {
  value: 0,
  indeterminate: false,
  label: '',
  size: 'md',
  tone: 'brand'
})

const percent = computed(() => {
  const raw = Number.isFinite(props.value) ? props.value : 0
  return Math.max(0, Math.min(100, Math.round(raw)))
})
</script>

<template>
  <div class="ui-progress" :class="`ui-progress--${size}`">
    <p v-if="label" class="ui-progress__label">{{ label }}</p>
    <div
      class="ui-progress__track"
      :class="`ui-progress__track--${tone}`"
      role="progressbar"
      aria-valuemin="0"
      aria-valuemax="100"
      :aria-valuenow="indeterminate ? undefined : percent"
      :aria-label="label || undefined"
    >
      <div
        v-if="!indeterminate"
        class="ui-progress__bar"
        :style="{ width: percent + '%' }"
      />
      <div v-else class="ui-progress__bar is-indeterminate" />
    </div>
  </div>
</template>

<style scoped>
.ui-progress {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}

.ui-progress__label {
  margin: 0;
  font-size: var(--font-size-xs);
  line-height: var(--line-height-base);
  color: var(--text-secondary);
}

.ui-progress__track {
  position: relative;
  height: 8px;
  overflow: hidden;
  border-radius: var(--radius-pill);
  background: var(--bg-muted);
}

.ui-progress--sm .ui-progress__track {
  height: 4px;
}

.ui-progress__bar {
  height: 100%;
  border-radius: inherit;
  background: var(--brand-primary);
  transition: width var(--duration-fast) var(--ease-standard);
}

.ui-progress__track--success .ui-progress__bar {
  background: var(--status-success);
}

.ui-progress__track--danger .ui-progress__bar {
  background: var(--status-danger);
}

.ui-progress__bar.is-indeterminate {
  width: 40%;
  animation: ui-progress-slide 1.1s var(--ease-standard) infinite;
}

@keyframes ui-progress-slide {
  from {
    transform: translateX(-100%);
  }
  to {
    transform: translateX(250%);
  }
}

@media (prefers-reduced-motion: reduce) {
  .ui-progress__bar {
    transition: none;
  }

  .ui-progress__bar.is-indeterminate {
    width: 100%;
    animation: none;
  }
}
</style>
