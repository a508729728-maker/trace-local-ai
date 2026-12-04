<script setup lang="ts">
withDefaults(defineProps<{
  title?: string
  description?: string
  muted?: boolean
  compact?: boolean
}>(), { muted: false, compact: false })
</script>

<template>
  <section class="ui-card" :class="{ 'is-muted': muted, 'is-compact': compact }">
    <header v-if="title || description || $slots.description || $slots.header || $slots.extra" class="ui-card__header">
      <slot name="header">
        <div class="ui-card__heading">
          <h3 v-if="title" class="ui-card__title">{{ title }}</h3>
          <p v-if="description || $slots.description" class="ui-card__desc">
            <slot name="description">{{ description }}</slot>
          </p>
        </div>
      </slot>
      <div v-if="$slots.extra" class="ui-card__extra"><slot name="extra" /></div>
    </header>
    <div class="ui-card__body"><slot /></div>
    <footer v-if="$slots.footer" class="ui-card__footer"><slot name="footer" /></footer>
  </section>
</template>

<style scoped>
.ui-card {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-3);
  background: var(--bg-surface);
  border: 1px solid var(--border-default);
  border-radius: var(--radius-md);
  min-width: 0;
}

.ui-card.is-muted {
  background: var(--bg-muted);
}

.ui-card.is-compact {
  padding: var(--space-2);
  gap: var(--space-2);
}

.ui-card__header {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: var(--space-3);
}

.ui-card__heading {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}

.ui-card__title {
  margin: 0;
  font-size: var(--font-size-lg);
  font-weight: 600;
  color: var(--text-primary);
}

.ui-card__desc {
  margin: 0;
  font-size: var(--font-size-sm);
  line-height: var(--line-height-base);
  color: var(--text-secondary);
}

.ui-card__extra {
  flex-shrink: 0;
}

.ui-card__body {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  min-width: 0;
}

.ui-card__footer {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: var(--space-2);
}
</style>
