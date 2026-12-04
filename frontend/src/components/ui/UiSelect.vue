<script setup lang="ts">
export interface UiSelectOption {
  label: string
  value: string | number
}

withDefaults(defineProps<{
  options: UiSelectOption[]
  placeholder?: string
  disabled?: boolean
  size?: 'md' | 'sm'
}>(), {
  disabled: false,
  size: 'md'
})

const model = defineModel<string | number>()
</script>

<template>
  <span class="ui-select" :class="[`ui-select--${size}`, { 'is-disabled': disabled }]">
    <select v-model="model" class="ui-select__native" :disabled="disabled">
      <option v-if="placeholder" value="">{{ placeholder }}</option>
      <option v-for="opt in options" :key="opt.value" :value="opt.value">{{ opt.label }}</option>
    </select>
  </span>
</template>

<style scoped>
.ui-select {
  position: relative;
  display: inline-flex;
  width: 100%;
  min-width: 0;
}

.ui-select::after {
  content: '';
  position: absolute;
  top: 50%;
  right: var(--space-3);
  width: 7px;
  height: 7px;
  border-right: 1.5px solid var(--text-secondary);
  border-bottom: 1.5px solid var(--text-secondary);
  transform: translateY(-70%) rotate(45deg);
  pointer-events: none;
}

.ui-select__native {
  width: 100%;
  height: var(--control-h);
  padding: 0 var(--space-5) 0 var(--space-3);
  appearance: none;
  -webkit-appearance: none;
  background: var(--bg-input);
  border: 1px solid var(--border-default);
  border-radius: var(--radius-md);
  font-family: inherit;
  font-size: var(--font-size-md);
  color: var(--text-primary);
  cursor: pointer;
  transition:
    border-color var(--duration-fast) var(--ease-standard),
    box-shadow var(--duration-fast) var(--ease-standard);
}

.ui-select--sm .ui-select__native {
  height: var(--control-h-sm);
  padding: 0 var(--space-4) 0 var(--space-2);
  font-size: var(--font-size-sm);
}

.ui-select__native:hover:not(:disabled) {
  border-color: var(--brand-primary);
}

.ui-select__native:focus {
  outline: none;
  border-color: var(--brand-primary);
  box-shadow: var(--focus-ring);
}

.ui-select__native:disabled {
  background: var(--bg-muted);
  color: var(--text-disabled);
  cursor: not-allowed;
}

.ui-select.is-disabled::after {
  opacity: 0.5;
}

.ui-select__native option {
  background: var(--bg-surface);
  color: var(--text-primary);
}
</style>
