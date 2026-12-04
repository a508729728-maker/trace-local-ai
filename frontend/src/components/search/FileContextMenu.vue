<template>
  <ContextMenuShell :visible="menu.visible" :x="menu.x" :y="menu.y" :items="items" @select="onSelect" />
</template>

<script setup lang="ts">
/**
 * FileContextMenu - 文件右键菜单（哑组件），外观与定位由 ContextMenuShell 统一提供。
 * 全部动作（打开/预览/打开文件夹/复制路径/复制文件名）事件上抛。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import ContextMenuShell, { type ContextMenuItem } from './ContextMenuShell.vue'
import type { FileResult } from '../../services/searchGateway'

interface ContextMenuState {
  visible: boolean
  x: number
  y: number
  file: FileResult
}

const props = defineProps<{
  menu: ContextMenuState
  /** 当前文件是否可预览：由主进程预览注册表按扩展名判定，与预览插件进程是否运行无关 */
  previewAvailable: boolean
}>()

const emit = defineEmits<{
  (e: 'open', path: string): void
  (e: 'preview', file: FileResult): void
  (e: 'open-folder', path: string): void
  (e: 'copy-path', path: string): void
  (e: 'copy-file-name', path: string): void
  (e: 'edit-tags', file: FileResult): void
}>()

const { t } = useI18n()

const items = computed<ContextMenuItem[]>(() => {
  const list: ContextMenuItem[] = [{ key: 'open', label: t('search.openFile') }]
  if (props.previewAvailable) {
    list.push({ key: 'preview', label: t('search.previewFile') })
  }
  list.push(
    { key: 'edit-tags', label: t('search.editTags') },
    { key: 'open-folder', label: t('search.openFolder'), dividerBefore: true },
    { key: 'copy-path', label: t('search.copyPath'), dividerBefore: true },
    { key: 'copy-file-name', label: t('search.copyFileName') }
  )
  return list
})

const onSelect = (key: string) => {
  const path = props.menu.file.path
  switch (key) {
    case 'open':
      emit('open', path)
      break
    case 'preview':
      emit('preview', props.menu.file)
      break
    case 'open-folder':
      emit('open-folder', path)
      break
    case 'copy-path':
      emit('copy-path', path)
      break
    case 'copy-file-name':
      emit('copy-file-name', path)
      break
    case 'edit-tags':
      emit('edit-tags', props.menu.file)
      break
  }
}
</script>
