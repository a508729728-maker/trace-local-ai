<template>
  <ContextMenuShell :visible="menu.visible" :x="menu.x" :y="menu.y" :items="items" @select="onSelect" />
</template>

<script setup lang="ts">
/**
 * KnowledgeContextMenu - 知识库结果右键菜单（哑组件），与文件结果共用 ContextMenuShell，交互一致。
 * 打开文档 / 预览文档事件上抛给组装层（useSearch 的 openKnowledgeItem / previewKnowledgeItem）。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import ContextMenuShell, { type ContextMenuItem } from './ContextMenuShell.vue'
import type { PluginItem } from '../../services/searchGateway'

interface KnowledgeMenuState {
  visible: boolean
  x: number
  y: number
  item: PluginItem
}

const props = defineProps<{
  menu: KnowledgeMenuState
}>()

const emit = defineEmits<{
  (e: 'open', item: PluginItem): void
  (e: 'preview', item: PluginItem): void
}>()

const { t } = useI18n()

// 预览始终可用：原件不可用时由后端 GetKnowledgePreview 回退到 Markdown 正文
const items = computed<ContextMenuItem[]>(() => [
  { key: 'open', label: t('search.openKnowledge') },
  { key: 'preview', label: t('search.previewKnowledge') }
])

const onSelect = (key: string) => {
  if (key === 'open') emit('open', props.menu.item)
  else if (key === 'preview') emit('preview', props.menu.item)
}
</script>
