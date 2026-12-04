<template>
  <!-- 判重命中：覆盖 / 追加 / 新建 三选一 -->
  <Teleport to="body">
    <div v-if="visible" class="wiki-sink-mask" @click.self="emit('close')">
      <div class="wiki-sink-dialog" role="dialog" aria-modal="true">
        <div class="wiki-sink-head">
          <span class="wiki-sink-icon" aria-hidden="true">✨</span>
          <span class="wiki-sink-title">{{ $t('app.wikiSinkConflictTitle') }}</span>
        </div>
        <p class="wiki-sink-desc">
          {{
            $t('app.wikiSinkConflictDesc', {
              title: conflict?.title || '',
              score: Math.round((conflict?.score || 0) * 100)
            })
          }}
        </p>

        <div class="wiki-sink-options">
          <button class="wiki-sink-option" :disabled="busy" @click="emit('choose', 'overwrite')">
            <span class="wiki-sink-option-title">{{ $t('app.wikiSinkModeOverwrite') }}</span>
            <span class="wiki-sink-option-desc">{{ $t('app.wikiSinkModeOverwriteDesc') }}</span>
          </button>
          <button class="wiki-sink-option" :disabled="busy" @click="emit('choose', 'append')">
            <span class="wiki-sink-option-title">{{ $t('app.wikiSinkModeAppend') }}</span>
            <span class="wiki-sink-option-desc">{{ $t('app.wikiSinkModeAppendDesc') }}</span>
          </button>
          <button class="wiki-sink-option" :disabled="busy" @click="emit('choose', 'new')">
            <span class="wiki-sink-option-title">{{ $t('app.wikiSinkModeNew') }}</span>
            <span class="wiki-sink-option-desc">{{ $t('app.wikiSinkModeNewDesc') }}</span>
          </button>
        </div>

        <div class="wiki-sink-foot">
          <span v-if="busy" class="wiki-sink-busy">{{ $t('app.wikiSinkRunning') }}</span>
          <button class="wiki-sink-cancel" :disabled="busy" @click="emit('close')">
            {{ $t('app.wikiSinkCancel') }}
          </button>
        </div>
      </div>
    </div>

    <!-- 结果轻提示：成功时可点击直接跳转到那一篇笔记 -->
    <div
      v-if="toast"
      class="wiki-sink-toast"
      :class="{ 'is-clickable': !!toast.target }"
      @click="onToastClick"
    >
      <span class="wiki-sink-toast-text">{{ toast.text }}</span>
      <span v-if="toast.target" class="wiki-sink-toast-link">{{ $t('app.wikiSinkOpen') }} →</span>
      <span v-else class="wiki-sink-toast-close" @click.stop="emit('dismiss-toast')">×</span>
    </div>
  </Teleport>
</template>

<script lang="ts" setup>
/**
 * 「沉淀为 Wiki」结果层：判重冲突时的三选一弹窗 + 落库结果的轻提示。
 * 纯展示组件，状态由 useWikiSink 持有，落库与跳转由 App.vue 接线。
 */
import type { WikiSinkExisting, WikiSinkMode, WikiSinkToast } from '../composables/useWikiSink'

const props = defineProps<{
  visible: boolean
  busy: boolean
  conflict: WikiSinkExisting | null
  toast: WikiSinkToast | null
}>()

const emit = defineEmits<{
  (e: 'choose', mode: WikiSinkMode): void
  (e: 'close'): void
  (e: 'open-doc', target: { kbId: string; docId: string }): void
  (e: 'dismiss-toast'): void
}>()

function onToastClick() {
  if (props.toast?.target) {
    emit('open-doc', props.toast.target)
    emit('dismiss-toast')
  }
}
</script>

<style scoped>
.wiki-sink-mask {
  position: fixed;
  inset: 0;
  z-index: 6000;
  display: flex;
  align-items: center;
  justify-content: center;
  background: rgba(9, 14, 24, 0.45);
  backdrop-filter: blur(2px);
}

.wiki-sink-dialog {
  width: min(440px, 92vw);
  padding: 20px 20px 16px;
  border-radius: 16px;
  background: #fff;
  box-shadow: 0 18px 48px rgba(9, 14, 24, 0.28);
}

.wiki-sink-head {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 8px;
}

.wiki-sink-icon {
  font-size: 16px;
}

.wiki-sink-title {
  font-size: 15px;
  font-weight: 600;
  color: #1b2430;
}

.wiki-sink-desc {
  margin: 0 0 14px;
  font-size: 12.5px;
  line-height: 1.7;
  color: #5c6b7a;
  word-break: break-word;
}

.wiki-sink-options {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.wiki-sink-option {
  display: flex;
  flex-direction: column;
  gap: 3px;
  padding: 10px 12px;
  text-align: left;
  border: 1px solid rgba(27, 36, 48, 0.12);
  border-radius: 10px;
  background: #f7f9fc;
  cursor: pointer;
  transition: border-color 0.15s ease, background 0.15s ease;
}

.wiki-sink-option:hover:not(:disabled) {
  border-color: var(--brand-primary, #2f6bff);
  background: rgba(47, 107, 255, 0.06);
}

.wiki-sink-option:disabled {
  opacity: 0.55;
  cursor: default;
}

.wiki-sink-option-title {
  font-size: 13px;
  font-weight: 600;
  color: #1b2430;
}

.wiki-sink-option-desc {
  font-size: 12px;
  color: #7a8794;
}

.wiki-sink-foot {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 10px;
  margin-top: 14px;
}

.wiki-sink-busy {
  margin-right: auto;
  font-size: 12px;
  color: #7a8794;
}

.wiki-sink-cancel {
  padding: 6px 14px;
  font-size: 12.5px;
  color: #5c6b7a;
  border: 1px solid rgba(27, 36, 48, 0.14);
  border-radius: 8px;
  background: transparent;
  cursor: pointer;
}

.wiki-sink-cancel:hover:not(:disabled) {
  background: rgba(27, 36, 48, 0.04);
}

.wiki-sink-toast {
  position: fixed;
  left: 50%;
  bottom: 32px;
  z-index: 6001;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 10px 16px;
  font-size: 13px;
  color: #f2f6fb;
  background: rgba(23, 32, 44, 0.94);
  border-radius: 10px;
  box-shadow: 0 10px 28px rgba(9, 14, 24, 0.3);
  transform: translateX(-50%);
  animation: wiki-sink-toast-in 0.18s ease-out;
}

.wiki-sink-toast.is-clickable {
  cursor: pointer;
}

.wiki-sink-toast-text {
  max-width: 380px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.wiki-sink-toast-link {
  color: #7fb0ff;
  font-weight: 600;
  white-space: nowrap;
}

.wiki-sink-toast-close {
  padding: 0 2px;
  color: rgba(242, 246, 251, 0.6);
  cursor: pointer;
}

@keyframes wiki-sink-toast-in {
  from {
    opacity: 0;
    transform: translate(-50%, 8px);
  }
  to {
    opacity: 1;
    transform: translate(-50%, 0);
  }
}
</style>
