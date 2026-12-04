<script lang="ts" setup>
/**
 * 隐私政策全局授权弹窗（纯 UI 组件，首次启动模态：选择前不进入主界面操作）。
 * 授权状态与 PrivacyService 调用（loadPrivacyStatus / agree / decline）留在 App.vue，
 * 本组件只负责展示与回传 checked/agree/decline/open-policy 事件。
 * 注意：decline 只表示「进入受限模式」，不会退出程序。
 */
defineProps<{
  visible: boolean
  checked: boolean
  busy: boolean
}>()

const emit = defineEmits<{
  (e: 'update:checked', value: boolean): void
  (e: 'agree'): void
  (e: 'decline'): void
  (e: 'open-policy'): void
}>()
</script>

<template>
  <!-- 隐私政策全局授权弹窗（首次启动模态：选择前不进入主界面；拒绝 = 进入受限模式，不退出程序） -->
  <div v-if="visible" class="modal-overlay">
    <div class="modal-card privacy-dialog">
      <h3>{{ $t('app.privacyDialogTitle') }}</h3>
      <p class="privacy-dialog-intro">{{ $t('app.privacyDialogIntro') }}</p>
      <div class="privacy-preview">
        <ul>
          <li>
            <i18n-t keypath="app.privacyItemLocalIndex" scope="global">
              <template #strong><strong>{{ $t('app.privacyItemLocalIndexStrong') }}</strong></template>
            </i18n-t>
          </li>
          <li>
            <i18n-t keypath="app.privacyItemAI" scope="global">
              <template #strong><strong>{{ $t('app.privacyItemAIStrong') }}</strong></template>
            </i18n-t>
          </li>
          <li>
            <i18n-t keypath="app.privacyItemOCR" scope="global">
              <template #strong><strong>{{ $t('app.privacyItemOCRStrong') }}</strong></template>
            </i18n-t>
          </li>
          <li>{{ $t('app.privacyItemStore') }}</li>
          <li>
            <i18n-t keypath="app.privacyItemLog" scope="global">
              <template #strong><strong>{{ $t('app.privacyItemLogStrong') }}</strong></template>
            </i18n-t>
          </li>
        </ul>
      </div>
      <p class="privacy-dialog-decline">{{ $t('app.privacyDeclineHint') }}</p>
      <p class="privacy-dialog-link">
        {{ $t('app.privacyPolicyViewLabel') }}
        <a class="privacy-dialog-anchor" @click="emit('open-policy')">{{ $t('app.privacyPolicyLink') }}</a>
      </p>
      <label class="privacy-consent-check">
        <input
          type="checkbox"
          :checked="checked"
          @change="emit('update:checked', ($event.target as HTMLInputElement).checked)"
        />
        <span>{{ $t('app.privacyCheckbox') }}</span>
      </label>
      <div class="modal-actions">
        <button class="btn btn-danger" :disabled="busy" @click="emit('decline')">{{ $t('app.privacyDecline') }}</button>
        <button class="btn btn-primary" :disabled="!checked || busy" @click="emit('agree')">{{ $t('app.privacyAgree') }}</button>
      </div>
    </div>
  </div>
</template>
<style>
/* ===== 隐私政策授权弹窗样式（全局首次启动 + 分项授权通用） ===== */
.privacy-dialog {
  max-width: 520px;
}
.privacy-dialog-intro {
  font-size: 13px;
  line-height: 1.7;
  color: var(--text-secondary);
  margin-bottom: 12px;
}
.privacy-preview {
  max-height: 220px;
  overflow-y: auto;
  background: var(--bg-secondary);
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  padding: 12px 16px;
  margin-bottom: 12px;
}
.privacy-preview ul {
  margin: 0;
  padding-left: 18px;
}
.privacy-preview li {
  font-size: 13px;
  color: var(--text-secondary);
  line-height: 1.8;
}
.privacy-dialog-link {
  font-size: 13px;
  color: var(--text-secondary);
  margin-bottom: 12px;
}
.privacy-dialog-anchor {
  color: var(--primary-color);
  text-decoration: underline;
  cursor: pointer;
}
.privacy-dialog-anchor:hover {
  color: var(--primary-hover);
}
.privacy-consent-check {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  font-size: 13px;
  color: var(--text-secondary);
  line-height: 1.6;
  cursor: pointer;
  padding: 10px 12px;
  background: var(--primary-light);
  border: 1px solid var(--border-accent);
  border-radius: var(--border-radius);
  margin-top: 4px;
}
.privacy-consent-check input[type="checkbox"] {
  margin-top: 3px;
  accent-color: var(--primary-color);
  flex-shrink: 0;
}
</style>
