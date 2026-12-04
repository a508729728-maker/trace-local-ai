<script lang="ts" setup>
// 设置页左侧导航：分组聚合 + 线性图标。
// 只负责切换 SettingsMenuType，右侧内容区仍由 App.vue 的 v-if 分支渲染。
import { computed } from 'vue'
import { SETTINGS_ICONS, settingsGroups, type SettingsMenuType } from './settingsNav'

const model = defineModel<SettingsMenuType>({ required: true })

/** 受限模式（未同意隐私政策）：隐藏会自动扫描 / 索引 / 加载模型的功能入口 */
const props = defineProps<{ restricted?: boolean }>()

const RESTRICTED_HIDDEN: SettingsMenuType[] = ['index', 'watcher', 'mediafilter', 'llm']

const visibleGroups = computed(() => {
  if (!props.restricted) return settingsGroups
  return settingsGroups
    .map((group) => ({
      ...group,
      items: group.items.filter((item) => !RESTRICTED_HIDDEN.includes(item.key))
    }))
    .filter((group) => group.items.length > 0)
})
</script>

<template>
  <aside class="settings-sidebar">
    <nav class="settings-nav">
      <section v-for="group in visibleGroups" :key="group.key" class="nav-group">
        <p class="nav-group-title">{{ $t(group.labelKey) }}</p>
        <button
          v-for="item in group.items"
          :key="item.key"
          type="button"
          class="nav-item"
          :class="{ active: model === item.key }"
          @click="model = item.key"
        >
          <svg class="nav-icon" viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <path
              :d="SETTINGS_ICONS[item.icon]"
              stroke="currentColor"
              stroke-width="1.6"
              stroke-linecap="round"
              stroke-linejoin="round"
            />
          </svg>
          <span class="nav-label">{{ $t(item.labelKey) }}</span>
        </button>
      </section>
    </nav>
  </aside>
</template>

<style scoped>
.settings-sidebar {
  position: sticky;
  top: var(--space-4);
  align-self: flex-start;
  width: 200px;
  flex-shrink: 0;
  max-height: calc(100vh - 96px);
  display: flex;
  flex-direction: column;
  padding: var(--space-2);
  background: var(--bg-muted);
  border-radius: var(--radius-md);
}

.settings-nav {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}

.nav-group + .nav-group {
  margin-top: var(--space-3);
}

.nav-group-title {
  margin: 0 0 var(--space-1);
  padding: 0 var(--space-2);
  font-size: var(--font-size-xs);
  line-height: var(--line-height-base);
  color: var(--text-muted);
}

.nav-item {
  position: relative;
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  height: var(--control-h);
  padding: 0 var(--space-2);
  border: none;
  border-radius: var(--radius-md);
  background: transparent;
  color: var(--text-secondary);
  font-size: var(--font-size-md);
  text-align: left;
  cursor: pointer;
  transition:
    background var(--duration-fast) var(--ease-standard),
    color var(--duration-fast) var(--ease-standard);
}

.nav-item:hover {
  background: var(--brand-light);
  color: var(--brand-primary);
}

/* 选中态：左侧蓝色竖线 + 浅蓝背景（与原实现一致，仅换 token） */
.nav-item.active {
  background: var(--brand-light);
  color: var(--brand-primary);
}

.nav-item.active::before {
  content: '';
  position: absolute;
  left: 0;
  top: 50%;
  transform: translateY(-50%);
  width: 3px;
  height: 20px;
  background: var(--brand-primary);
  border-radius: 0 2px 2px 0;
}

.nav-icon {
  width: 16px;
  height: 16px;
  flex-shrink: 0;
  opacity: 0.9;
}

.nav-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
