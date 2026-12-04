<script lang="ts" setup>
// 资源模式三档开关（节能 / 均衡 / 性能）：纯展示组件，读写统一由 useResourceMode 负责。
// 资源模式属于主程序全局调度，设置页是唯一写入入口。
import { useI18n } from 'vue-i18n'
import { POWER_MODE_OPTIONS, type PowerMode } from '../../composables/useResourceMode'
import UiRadioCard from '../ui/UiRadioCard.vue'

interface Props {
  /** 当前选中的资源模式 */
  modelValue: PowerMode
  /** 紧凑形态（进度条旁复用） */
  compact?: boolean
  /** 禁用（无权限 / 保存中） */
  disabled?: boolean
  /** 保存中（防重复提交） */
  saving?: boolean
}

const props = withDefaults(defineProps<Props>(), {
  compact: false,
  disabled: false,
  saving: false,
})

const emit = defineEmits<{
  (e: 'update:modelValue', mode: PowerMode): void
}>()

const { t } = useI18n()

function selectMode(mode: PowerMode) {
  if (props.disabled || props.saving || mode === props.modelValue) return
  emit('update:modelValue', mode)
}

// 键盘可达（WAI-ARIA radiogroup 模式）：左右/上下方向键循环切换，Home/End 跳首尾，
// 仅选中项进入 Tab 序列，避免三个单选各自占一个 Tab 停靠点。
const ARROW_STEP: Record<string, number> = {
  ArrowRight: 1,
  ArrowDown: 1,
  ArrowLeft: -1,
  ArrowUp: -1,
}

function onKeydown(e: KeyboardEvent) {
  if (props.disabled || props.saving) return
  const values = POWER_MODE_OPTIONS.map((opt) => opt.value)
  if (e.key === 'Home' || e.key === 'End') {
    e.preventDefault()
    selectMode(e.key === 'Home' ? values[0] : values[values.length - 1])
    return
  }
  const step = ARROW_STEP[e.key]
  if (!step) return
  e.preventDefault()
  const cur = values.indexOf(props.modelValue)
  selectMode(values[(cur + step + values.length) % values.length])
}
</script>

<template>
  <!-- 紧凑形态：进度条旁的一行分段按钮 -->
  <div v-if="compact" class="power-mode-compact" :class="{ disabled, saving }">
    <span class="power-mode-caption">{{ $t('resource.modeLabel') }}</span>
    <div class="power-mode-segments" role="radiogroup" :aria-label="$t('resource.modeLabel')" @keydown="onKeydown">
      <button
        v-for="opt in POWER_MODE_OPTIONS"
        :key="opt.value"
        type="button"
        role="radio"
        class="segment-btn"
        :class="{ active: modelValue === opt.value }"
        :aria-checked="modelValue === opt.value"
        :tabindex="modelValue === opt.value ? 0 : -1"
        :disabled="disabled || saving"
        @click="selectMode(opt.value)"
      >
        {{ t(opt.labelKey) }}
      </button>
    </div>
    <span v-if="saving" class="power-mode-saving">{{ $t('resource.saving') }}</span>
  </div>

  <!-- 标准形态：三张说明卡片 -->
  <div v-else class="power-mode-cards" role="radiogroup" :aria-label="$t('resource.modeLabel')">
    <UiRadioCard
      v-for="opt in POWER_MODE_OPTIONS"
      :key="opt.value"
      name="power-mode"
      :value="opt.value"
      :label="t(opt.labelKey)"
      :disabled="disabled || saving"
      :model-value="modelValue"
      @update:model-value="selectMode($event as PowerMode)"
    >
      <template #description>
        {{ t(opt.descKey) }}
        <span v-if="saving && modelValue === opt.value" class="power-mode-saving">{{ $t('resource.saving') }}</span>
      </template>
    </UiRadioCard>
  </div>
</template>

<style scoped>
.power-mode-cards {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.power-mode-saving {
  margin-left: var(--space-1);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.power-mode-compact {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex-wrap: wrap;
}

.power-mode-compact.disabled {
  opacity: 0.55;
}

.power-mode-caption {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.power-mode-segments {
  display: inline-flex;
  overflow: hidden;
  border: 1px solid var(--border-default);
  border-radius: var(--radius-md);
}

.segment-btn {
  padding: 0 var(--space-2);
  height: var(--control-h-sm);
  background: var(--bg-surface);
  border: none;
  font-family: inherit;
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  cursor: pointer;
  transition:
    background var(--duration-fast) var(--ease-standard),
    color var(--duration-fast) var(--ease-standard);
}

.segment-btn + .segment-btn {
  border-left: 1px solid var(--border-default);
}

.segment-btn:hover:not(:disabled) {
  color: var(--brand-primary);
}

.segment-btn.active {
  background: var(--brand-primary);
  color: var(--brand-on);
}

.segment-btn:disabled {
  cursor: not-allowed;
}
</style>
