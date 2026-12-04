<template>
  <div class="mind-node">
    <div class="mind-node-label" :class="`mind-level-${Math.min(depth, 4)}`">
      {{ node.title || $t('mindNode.empty') }}
    </div>
    <div v-if="node.children && node.children.length" class="mind-node-children">
      <MindNode
        v-for="(child, index) in node.children"
        :key="index"
        :node="child"
        :depth="depth + 1"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
defineOptions({ name: 'MindNode' })

export interface MindNodeData {
  title: string
  children?: MindNodeData[]
}

defineProps<{
  node: MindNodeData
  depth: number
}>()
</script>

<style scoped>
.mind-node {
  min-width: max-content;
}

.mind-node-label {
  display: inline-block;
  padding: 4px 12px;
  border-radius: 6px;
  background: var(--bg-secondary);
  border: 1px solid var(--border-primary);
  color: var(--text-primary);
  font-size: 13px;
  line-height: 1.5;
  max-width: 360px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.mind-level-0 {
  font-size: 15px;
  font-weight: 700;
  background: rgba(22, 119, 255, 0.1);
  border-color: var(--primary-color);
  color: var(--primary-color);
}

.mind-level-1 {
  font-weight: 600;
}

.mind-node-children {
  padding-left: 22px;
  margin-left: 14px;
  margin-top: 4px;
  border-left: 2px solid var(--border-primary);
  display: flex;
  flex-direction: column;
  gap: 4px;
}
</style>
