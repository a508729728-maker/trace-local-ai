<script lang="ts" setup>
// 设置-索引：向量索引构建参数（手动覆盖兜底）+ 向量索引重建入口。
// 从智能工坊插件页签迁入主程序【设置→索引】：后端 hook 调用不变
//（vector.index_params_get/set、vector.rebuild_index、vector.rebuild_image_index），
// 且参数支持运行中热改（后端已拆生命周期锁），无需先停止插件。
import { computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useVectorIndexControl } from '../../composables/vector/useVectorIndexControl'
import { useVectorStatus } from '../../composables/useVectorStatus'
import {
  buildParamFlush, buildParamBatch, buildParamOptimize,
  buildParamsLoading, buildParamsSaving, buildParamsStatus,
  indexRebuilding, imageIndexRebuilding,
} from '../../composables/vector/vectorStatusStore'
import UiButton from '../ui/UiButton.vue'
import UiCard from '../ui/UiCard.vue'

const { t } = useI18n()
const { loadIndexBuildParams, saveIndexBuildParams, handleRebuildIndex, handleRebuildImageIndex } = useVectorIndexControl()

// 插件是否运行以主程序管理器状态为唯一真源，禁止用钩子返回值推断。
const { pluginActuallyRunning } = useVectorStatus()
const isRunning = computed(() => pluginActuallyRunning.value)

onMounted(() => {
  // 进入设置页补读一次已持久化的构建参数（静默失败保持默认值）
  void loadIndexBuildParams()
})
</script>

<template>
  <div class="vector-index-card">
    <UiCard :title="$t('vector.buildParamsTitle')" :description="$t('vector.buildParamsDesc')">
      <div class="param-grid">
        <div class="param-item">
          <label class="param-label">{{ $t('vector.buildParamFlushLabel') }}</label>
          <input
            v-model.number="buildParamFlush"
            type="number"
            min="1"
            class="form-control"
            :disabled="buildParamsLoading"
          />
          <p class="field-hint">{{ $t('vector.buildParamFlushHint') }}</p>
        </div>
        <div class="param-item">
          <label class="param-label">{{ $t('vector.buildParamBatchLabel') }}</label>
          <input
            v-model.number="buildParamBatch"
            type="number"
            min="1"
            class="form-control"
            :disabled="buildParamsLoading"
          />
        </div>
        <div class="param-item">
          <label class="param-label">{{ $t('vector.buildParamOptimizeLabel') }}</label>
          <input
            v-model.number="buildParamOptimize"
            type="number"
            min="1"
            class="form-control"
            :disabled="buildParamsLoading"
          />
          <p class="field-hint">{{ $t('vector.buildParamOptimizeHint') }}</p>
        </div>
      </div>
      <div class="actions">
        <UiButton
          variant="secondary"
          :loading="buildParamsSaving"
          :disabled="buildParamsLoading"
          @click="saveIndexBuildParams"
        >
          {{ $t('vector.saveParams') }}
        </UiButton>
      </div>
      <p v-if="buildParamsStatus" class="field-hint" :class="{ 'is-error': buildParamsStatus.startsWith('❌') }">
        {{ buildParamsStatus }}
      </p>
    </UiCard>

    <UiCard :title="$t('vector.vectorIndexRebuildTitle')" :description="$t('vector.vectorIndexRebuildDesc')">
      <div class="actions">
        <UiButton
          variant="secondary"
          :loading="indexRebuilding"
          :disabled="!isRunning || indexRebuilding"
          @click="handleRebuildIndex"
        >
          {{ $t('vector.rebuildIndex') }}
        </UiButton>
        <UiButton
          variant="secondary"
          :loading="imageIndexRebuilding"
          :disabled="!isRunning || imageIndexRebuilding"
          @click="handleRebuildImageIndex"
        >
          {{ $t('vector.rebuildImageIndex') }}
        </UiButton>
      </div>
      <p class="field-hint">{{ $t('vector.rebuildIndexHint') }}</p>
    </UiCard>
  </div>
</template>

<style scoped>
.vector-index-card {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.param-grid {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.param-label {
  display: block;
  margin-bottom: var(--space-1);
  font-size: var(--font-size-sm);
  color: var(--text-primary);
}

.field-hint {
  margin: var(--space-1) 0 0;
  font-size: var(--font-size-xs);
  line-height: var(--line-height-base);
  color: var(--text-secondary);
}

.field-hint.is-error {
  color: var(--status-danger);
}

.actions {
  display: flex;
  gap: var(--space-2);
  margin-top: var(--space-3);
}
</style>
