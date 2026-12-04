<script setup lang="ts">
/**
 * 表单字段统一布局：
 * - inline：左侧控件 + 右侧主标题，说明文字在下方（适用于开关、单选）
 * - stack ：标题在上、控件在下，说明文字在下方（适用于输入框、下拉框）
 */
withDefaults(defineProps<{
  label?: string
  description?: string
  layout?: 'inline' | 'stack'
}>(), { layout: 'inline' })
</script>

<template>
  <div class="ui-field" :class="`ui-field--${layout}`">
    <label v-if="label && layout === 'stack'" class="ui-field__label">{{ label }}</label>
    <div class="ui-field__control">
      <slot />
      <span v-if="label && layout === 'inline'" class="ui-field__label">{{ label }}</span>
    </div>
    <p v-if="description || $slots.description" class="ui-field__desc">
      <slot name="description">{{ description }}</slot>
    </p>
  </div>
</template>

<style scoped>
.ui-field {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}

.ui-field__control {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
}

.ui-field--stack .ui-field__control {
  flex-direction: column;
  align-items: stretch;
  gap: var(--space-1);
}

.ui-field__label {
  font-size: var(--font-size-md);
  font-weight: 500;
  color: var(--text-primary);
}

.ui-field__desc {
  margin: 0;
  font-size: var(--font-size-xs);
  line-height: var(--line-height-base);
  color: var(--text-secondary);
}
</style>
