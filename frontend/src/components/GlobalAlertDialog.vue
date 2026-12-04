<script lang="ts" setup>
/**
 * 全局错误告警弹窗（自持逻辑组件）。
 * errors/dialogVisible 为 useGlobalErrorHandler 模块级单例状态，
 * 多处调用共享同一份数据；错误收集入口（bindGlobalErrorHandler）仍在 App.vue 挂载。
 */
import { computed, watch } from 'vue'
import { useGlobalErrorHandler } from '../composables/useGlobalErrorHandler'

const { errors: globalErrors, dialogVisible: globalErrorDialogVisible, setDialogVisible } = useGlobalErrorHandler()

/** 最近一条全局错误（用于弹窗展示） */
const latestGlobalError = computed(() =>
  globalErrors.value.length > 0 ? globalErrors.value[globalErrors.value.length - 1] : null
)

function closeGlobalErrorDialog() {
  setDialogVisible(false)
}

// 出现新全局错误时自动弹出告警
watch(globalErrors, (list) => {
  if (list.length > 0) {
    setDialogVisible(true)
  }
})
</script>

<template>
  <!-- 全局错误告警弹窗（4-9） -->
  <div v-if="globalErrorDialogVisible && latestGlobalError" class="modal-overlay" @click.self="closeGlobalErrorDialog">
    <div class="modal-card global-error-dialog">
      <h3>⚠️ {{ latestGlobalError.hint.title }}</h3>
      <p class="global-error-message">{{ latestGlobalError.hint.message }}</p>
      <p v-if="latestGlobalError.context" class="global-error-context">{{ $t('app.errorSource', { source: latestGlobalError.context }) }}</p>
      <ul v-if="latestGlobalError.hint.solutions.length > 0" class="global-error-solutions">
        <li v-for="s in latestGlobalError.hint.solutions" :key="s">{{ s }}</li>
      </ul>
      <div class="modal-actions">
        <button class="btn btn-primary" @click="closeGlobalErrorDialog">{{ $t('app.gotIt') }}</button>
      </div>
    </div>
  </div>
</template>
