<script lang="ts" setup>
// 设置-通用：全局资源调度（主程序 + 所有插件共用）
// 由主程序统一持有资源模式与调度档位，不依赖任何插件是否运行；
// 存储维护/备份仍在设置-索引（VectorStorageCard）。
import { onMounted } from 'vue'
import PowerModeSwitch from './PowerModeSwitch.vue'
import { useResourceMode } from '../../composables/useResourceMode'
import UiCard from '../ui/UiCard.vue'

const {
  powerMode, powerModeLoading, powerModeSaving,
  powerModeError, setPowerMode, loadResourceMode,
} = useResourceMode()

onMounted(() => {
  void loadResourceMode()
})
</script>

<template>
  <UiCard :title="$t('resource.title')">
    <PowerModeSwitch
      :model-value="powerMode"
      :saving="powerModeSaving"
      @update:model-value="setPowerMode"
    />
    <p v-if="powerModeLoading" class="field-hint">{{ $t('resource.loading') }}</p>
    <p v-if="powerModeError" class="notice">{{ powerModeError }}</p>

    <div class="divider" aria-hidden="true"></div>
    <p class="field-hint memory-hint">{{ $t('resource.hint') }}</p>
  </UiCard>
</template>

<style scoped>
.field-hint {
  margin: var(--space-2) 0 0;
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-relaxed);
}

.notice {
  margin: var(--space-2) 0 0;
  color: var(--text-danger, #b91c1c);
  font-size: var(--font-size-sm);
}

.divider {
  margin: var(--space-3) 0;
  border-top: 1px dashed var(--border-default);
}

.memory-hint {
  margin: 0;
}
</style>
