<script setup lang="ts">
withDefaults(defineProps<{
  value: string | number
  label: string
  description?: string
  name?: string
  disabled?: boolean
}>(), { disabled: false })

const model = defineModel<string | number>({ default: '' })
</script>

<template>
  <label class="ui-radio-card" :class="{ 'is-checked': model === value, 'is-disabled': disabled }">
    <input
      class="ui-radio-card__native"
      type="radio"
      :name="name"
      :value="value"
      :checked="model === value"
      :disabled="disabled"
      @change="model = value"
    />
    <span class="ui-radio-card__dot" aria-hidden="true" />
    <span class="ui-radio-card__content">
      <span class="ui-radio-card__label">{{ label }}</span>
      <span v-if="description || $slots.description" class="ui-radio-card__desc">
        <slot name="description">{{ description }}</slot>
      </span>
    </span>
  </label>
</template>

<style scoped>
.ui-radio-card {
  position: relative;
  display: flex;
  align-items: flex-start;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  background: var(--bg-surface);
  border: 1px solid var(--border-default);
  border-radius: var(--radius-md);
  cursor: pointer;
  transition:
    border-color var(--duration-fast) var(--ease-standard),
    background var(--duration-fast) var(--ease-standard);
}

.ui-radio-card:hover:not(.is-disabled) {
  border-color: var(--brand-primary);
}

.ui-radio-card.is-checked {
  border-color: var(--brand-primary);
  background: var(--brand-light);
}

.ui-radio-card.is-disabled {
  cursor: not-allowed;
  opacity: 0.55;
}

.ui-radio-card__native {
  position: absolute;
  width: 1px;
  height: 1px;
  margin: -1px;
  opacity: 0;
}

.ui-radio-card__dot {
  flex-shrink: 0;
  width: 16px;
  height: 16px;
  margin-top: 2px;
  border: 1.5px solid var(--border-default);
  border-radius: 50%;
  background: var(--bg-surface);
  transition:
    border-color var(--duration-fast) var(--ease-standard),
    box-shadow var(--duration-fast) var(--ease-standard);
}

.ui-radio-card.is-checked .ui-radio-card__dot {
  border-color: var(--brand-primary);
  box-shadow: inset 0 0 0 4px var(--brand-primary);
}

.ui-radio-card__native:focus-visible + .ui-radio-card__dot {
  box-shadow: var(--focus-ring);
}

.ui-radio-card__content {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}

.ui-radio-card__label {
  font-size: var(--font-size-md);
  font-weight: 500;
  color: var(--text-primary);
}

.ui-radio-card__desc {
  font-size: var(--font-size-xs);
  line-height: var(--line-height-base);
  color: var(--text-secondary);
}
</style>
