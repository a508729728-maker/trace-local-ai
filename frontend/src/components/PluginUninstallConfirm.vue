<script lang="ts" setup>
/**
 * PluginUninstallConfirm - 插件卸载确认弹窗（PluginDetailPage 使用）
 *
 * 仅当插件存在可留存数据（vector_storage/runtime_cache_rag/model，由后端 HasRetirableData 判定）时
 * 显示「保留向量数据、知识库与模型」勾选框（默认勾选=默认保留，防呆优先）：
 * 勾选后向量索引（vector_storage）、知识库（runtime_cache_rag）与模型（model）移入 plugins/_retired/ 暂存，
 * 重装后商城页安装完成会检测留存并询问恢复或清除。
 * 无可留存数据的插件（如剪贴板等工具类）不显示勾选框，仅提示彻底删除不可恢复。
 *
 * 变更记录：默认值由「不勾选」改为「勾选」——历史事故中用户未注意该选项，
 * 直接卸载导致向量索引与知识库被整目录删除；彻底删除改为需要用户主动取消勾选。
 * 未检测到可留存数据时该值不生效（勾选框不渲染）。
 */
import { onMounted, ref } from 'vue'
import { HasRetirableData } from '../../wailsjs/go/app/PluginInstallService'

const props = defineProps<{ pluginName: string; pluginId: string }>()
const emit = defineEmits<{
  (e: 'confirm', keepData: boolean): void
  (e: 'cancel'): void
}>()

// 默认保留：删除类敏感操作默认走可恢复路径，彻底删除需用户主动取消勾选
const keepData = ref(true)
const hasRetirable = ref(false)

onMounted(async () => {
  try {
    hasRetirable.value = await HasRetirableData(props.pluginId)
  } catch (err) {
    console.error('[PluginUninstall] HasRetirableData failed:', err)
  }
})

function onConfirm() {
  emit('confirm', keepData.value)
}
</script>

<template>
  <div class="uc-overlay" @click.self="emit('cancel')">
    <div class="uc-dialog">
      <div class="uc-title">{{ $t('pluginUninstall.title') }}</div>
      <div class="uc-body">
        <p class="uc-text">{{ $t('pluginUninstall.confirmText', { name: pluginName }) }}</p>
        <template v-if="hasRetirable">
          <label class="uc-keep">
            <input v-model="keepData" type="checkbox" />
            <span>{{ $t('pluginUninstall.keepData') }}</span>
          </label>
          <p v-if="!keepData" class="uc-warn">{{ $t('pluginUninstall.warnDelete') }}</p>
          <p v-else class="uc-hint">{{ $t('pluginUninstall.keepDataHint') }}</p>
        </template>
        <p v-else class="uc-warn">{{ $t('pluginUninstall.warnDeleteGeneric') }}</p>
      </div>
      <div class="uc-actions">
        <button class="uc-btn uc-cancel" @click="emit('cancel')">{{ $t('common.cancel') }}</button>
        <button class="uc-btn uc-confirm" @click="onConfirm">{{ $t('pluginUninstall.uninstall') }}</button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.uc-overlay {
  position: fixed;
  inset: 0;
  background: rgba(0, 0, 0, 0.5);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 9999;
  backdrop-filter: blur(2px);
}

.uc-dialog {
  background: var(--bg-card);
  border-radius: 12px;
  width: 440px;
  max-width: 92vw;
  box-shadow: 0 12px 40px rgba(0, 0, 0, 0.2);
  overflow: hidden;
}

.uc-title {
  padding: 18px 24px 14px;
  font-size: 15px;
  font-weight: 600;
  color: var(--text-primary);
  border-bottom: 1px solid var(--border-primary);
}

.uc-body {
  padding: 18px 24px;
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.uc-text {
  margin: 0;
  font-size: 14px;
  color: var(--text-primary);
}

.uc-keep {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  font-size: 13px;
  color: var(--text-secondary);
  cursor: pointer;
  line-height: 1.5;
}

.uc-keep input {
  margin-top: 3px;
  cursor: pointer;
  flex-shrink: 0;
}

.uc-warn {
  margin: 0;
  font-size: 12px;
  color: #ff4d4f;
  line-height: 1.5;
}

.uc-hint {
  margin: 0;
  font-size: 12px;
  color: var(--text-muted);
  line-height: 1.5;
}

.uc-actions {
  padding: 14px 24px 18px;
  display: flex;
  justify-content: flex-end;
  gap: 10px;
}

.uc-btn {
  padding: 8px 18px;
  border: none;
  border-radius: 8px;
  font-size: 13px;
  font-weight: 500;
  cursor: pointer;
  transition: all 0.2s ease;
}

.uc-cancel {
  background: var(--bg-secondary);
  color: var(--text-secondary);
}

.uc-cancel:hover {
  background: var(--border-primary);
}

.uc-confirm {
  background: #ff4d4f;
  color: white;
}

.uc-confirm:hover {
  opacity: 0.9;
}
</style>
