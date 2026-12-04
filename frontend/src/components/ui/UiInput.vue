<script setup lang="ts">
const props = withDefaults(defineProps<{
  type?: 'text' | 'password' | 'number' | 'search' | 'email'
  placeholder?: string
  disabled?: boolean
  readonly?: boolean
  size?: 'md' | 'sm'
}>(), {
  type: 'text',
  disabled: false,
  readonly: false,
  size: 'md'
})

// type=number 时向父组件回传 number（等价于原生 v-model.number 语义）
const model = defineModel<string | number>({
  set(value) {
    if (props.type !== 'number') return value
    if (value === '' || value === null || value === undefined) return ''
    const num = Number(value)
    return Number.isNaN(num) ? '' : num
  }
})
</script>

<template>
  <input
    v-model="model"
    class="ui-input"
    :class="`ui-input--${size}`"
    :type="type"
    :placeholder="placeholder"
    :disabled="disabled"
    :readonly="readonly"
  />
</template>

<style scoped>
.ui-input {
  width: 100%;
  height: var(--control-h);
  padding: 0 var(--space-3);
  background: var(--bg-input);
  border: 1px solid var(--border-default);
  border-radius: var(--radius-md);
  font-family: inherit;
  font-size: var(--font-size-md);
  color: var(--text-primary);
  transition:
    border-color var(--duration-fast) var(--ease-standard),
    box-shadow var(--duration-fast) var(--ease-standard);
}

.ui-input--sm {
  height: var(--control-h-sm);
  padding: 0 var(--space-2);
  font-size: var(--font-size-sm);
}

.ui-input::placeholder {
  color: var(--text-disabled);
}

.ui-input:hover:not(:disabled) {
  border-color: var(--brand-primary);
}

.ui-input:focus {
  outline: none;
  border-color: var(--brand-primary);
  box-shadow: var(--focus-ring);
}

.ui-input:disabled {
  background: var(--bg-muted);
  color: var(--text-disabled);
  cursor: not-allowed;
}

.ui-input:read-only {
  background: var(--bg-muted);
}
</style>
