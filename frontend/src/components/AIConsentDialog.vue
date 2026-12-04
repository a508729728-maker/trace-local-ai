<template>
  <div v-if="visible" class="modal-overlay" @click.self="$emit('cancel')">
    <div class="modal-card ai-consent-card-nova">
      <h3>{{ $t('app.aiConsentTitle') }}</h3>
      <p class="ai-consent-desc-nova">
        <i18n-t keypath="app.aiConsentDesc" scope="global">
          <template #strong><strong>{{ $t('app.aiConsentDescStrong') }}</strong></template>
        </i18n-t>
      </p>
      <p class="privacy-dialog-link">
        {{ $t('app.privacyPolicyViewLabel') }}
        <a class="privacy-dialog-anchor" @click="openPolicy">{{ $t('app.privacyPolicyLink') }}</a>
      </p>
      <label class="privacy-consent-check">
        <input
          type="checkbox"
          :checked="checked"
          @change="$emit('update:checked', ($event.target as HTMLInputElement).checked)"
        />
        <span>{{ $t('app.aiConsentCheckbox') }}</span>
      </label>
      <div class="modal-actions">
        <button class="btn btn-secondary" @click="$emit('cancel')">{{ $t('app.aiConsentCancel') }}</button>
        <button class="btn btn-primary" :disabled="!checked || busy" @click="$emit('confirm')">
          {{ $t('app.aiConsentConfirm') }}
        </button>
      </div>
    </div>
  </div>
</template>

<script lang="ts" setup>
/**
 * AI 分项授权弹窗（纯展示组件）。
 * 授权状态与 PrivacyService 调用由 useAIConversation 统一持有，
 * 所有主题/入口共享同一个弹窗，避免多份授权实现漂移。
 */
const props = defineProps<{
  visible: boolean
  checked: boolean
  busy: boolean
  policyURL: string
}>()

defineEmits<{
  (e: 'update:checked', value: boolean): void
  (e: 'confirm'): void
  (e: 'cancel'): void
}>()

/** 用系统默认浏览器打开完整隐私政策（与插件商城同源浏览器打开能力） */
function openPolicy() {
  const url = props.policyURL
  void import('../../wailsjs/go/app/PluginStoreService')
    .then(({ OpenStoreInBrowser }) => OpenStoreInBrowser(url))
    .catch(() => window.open(url, '_blank'))
}
</script>
<style>
/* Nova AI 分项授权弹窗 */
.ai-consent-card-nova {
  max-width: 460px;
}
.ai-consent-desc-nova {
  font-size: 13px;
  line-height: 1.6;
  color: var(--text-secondary);
  margin-bottom: 12px;
}
</style>
