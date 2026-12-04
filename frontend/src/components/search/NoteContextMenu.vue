<template>
  <ContextMenuShell :visible="menu.visible" :x="menu.x" :y="menu.y" :items="items" @select="onSelect" />
</template>

<script setup lang="ts">
/**
 * NoteContextMenu - 笔记结果右键菜单（哑组件），与文件/知识库结果共用 ContextMenuShell。
 * 打开笔记（唤起笔记插件窗口定位）/ 预览笔记（主程序统一预览弹层）事件上抛给 useSearch。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import ContextMenuShell, { type ContextMenuItem } from './ContextMenuShell.vue'
import type { PluginItem } from '../../services/searchGateway'

interface NoteMenuState {
  visible: boolean
  x: number
  y: number
  item: PluginItem
}

const props = defineProps<{
  menu: NoteMenuState
}>()

const emit = defineEmits<{
  (e: 'open', item: PluginItem): void
  (e: 'preview', item: PluginItem): void
}>()

const { t } = useI18n()

const items = computed<ContextMenuItem[]>(() => [
  { key: 'open', label: t('search.openNote') },
  { key: 'preview', label: t('search.previewNote') }
])

const onSelect = (key: string) => {
  if (key === 'open') emit('open', props.menu.item)
  else if (key === 'preview') emit('preview', props.menu.item)
}
</script>
