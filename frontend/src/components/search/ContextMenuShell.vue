<template>
  <div
    v-if="visible"
    class="context-menu"
    :style="{ left: x + 'px', top: y + 'px' }"
    @click.stop
  >
    <template v-for="item in items" :key="item.key">
      <div v-if="item.dividerBefore" class="context-menu-divider"></div>
      <div class="context-menu-item" @click="emit('select', item.key)">{{ item.label }}</div>
    </template>
  </div>
</template>

<script lang="ts">
/** 菜单项描述符：外观层只认描述符，不感知业务对象 */
export interface ContextMenuItem {
  /** 菜单项标识，点击时经 select 事件上抛 */
  key: string
  /** 已本地化的展示文案 */
  label: string
  /** 是否在该项之前插入分隔线 */
  dividerBefore?: boolean
}
</script>

<script setup lang="ts">
/**
 * ContextMenuShell - 右键菜单外观与定位的唯一实现（哑组件）。
 * 只负责按描述符渲染菜单项，不感知业务对象；文件/知识库等菜单由各自的薄封装传入 items。
 */
defineProps<{
  visible: boolean
  x: number
  y: number
  items: ContextMenuItem[]
}>()

const emit = defineEmits<{
  (e: 'select', key: string): void
}>()
</script>

<style scoped>
.context-menu {
  position: fixed;
  background: var(--bg-card);
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  z-index: 1000;
  min-width: 160px;
  box-shadow: 0 8px 24px rgba(0, 0, 0, 0.15);
  overflow: hidden;
}

.context-menu-item {
  padding: 10px 16px;
  cursor: pointer;
  font-size: 14px;
  transition: all 0.2s ease;
}

.context-menu-item:hover {
  background: var(--primary-light);
  color: var(--primary-color);
}

.context-menu-divider {
  height: 1px;
  background-color: var(--border-primary);
  margin: 4px 0;
}
</style>
