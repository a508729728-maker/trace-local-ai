<script setup lang="ts">
withDefaults(defineProps<{
  disabled?: boolean
  size?: 'md' | 'sm'
}>(), { disabled: false, size: 'md' })

const model = defineModel<boolean>({ default: false })
</script>

<template>
  <button
    type="button"
    class="ui-switch"
    :class="[`ui-switch--${size}`, { 'is-on': model }]"
    role="switch"
    :aria-checked="model"
    :disabled="disabled"
    @click="model = !model"
  >
    <span class="ui-switch__thumb" aria-hidden="true" />
  </button>
</template>

<style scoped>
.ui-switch {
  --_w: 36px;
  --_h: 20px;
  --_thumb: 16px;

  position: relative;
  flex-shrink: 0;
  width: var(--_w);
  height: var(--_h);
  padding: 0;
  border: none;
  border-radius: var(--radius-pill);
  background: var(--bg-muted);
  box-shadow: inset 0 0 0 1px var(--border-default);
  cursor: pointer;
  transition: background var(--duration-fast) var(--ease-standard);
}

.ui-switch--sm {
  --_w: 30px;
  --_h: 16px;
  --_thumb: 12px;
}

.ui-switch.is-on {
  background: var(--brand-primary);
  box-shadow: none;
}

.ui-switch:focus-visible {
  outline: none;
  box-shadow: var(--focus-ring);
}

.ui-switch:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.ui-switch__thumb {
  position: absolute;
  top: 2px;
  left: 2px;
  width: var(--_thumb);
  height: var(--_thumb);
  border-radius: 50%;
  background: var(--brand-on);
  box-shadow: 0 1px 2px var(--border-subtle);
  transition: transform var(--duration-fast) var(--ease-standard);
}

.ui-switch.is-on .ui-switch__thumb {
  transform: translateX(calc(var(--_w) - var(--_thumb) - 4px));
}
</style>
