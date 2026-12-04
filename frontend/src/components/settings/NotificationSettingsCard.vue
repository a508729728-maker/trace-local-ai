<script setup lang="ts">
// 设置-通用：通知中心（仅保留「每日简报」开关，其余策略使用默认值，不暴露给用户）
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import * as notificationService from '../../../wailsjs/go/app/NotificationService'
import UiCard from '../ui/UiCard.vue'

const { t } = useI18n()

const briefingEnabled = ref(false)
const loading = ref(true)
const saving = ref(false)
const errorText = ref('')

async function load() {
  loading.value = true
  try {
    briefingEnabled.value = await notificationService.GetBriefingEnabled()
  } catch (err) {
    console.error('加载每日简报设置失败', err)
    errorText.value = t('notify.saveFailed')
  } finally {
    loading.value = false
  }
}

async function toggleBriefing() {
  if (saving.value) return
  const next = !briefingEnabled.value
  saving.value = true
  errorText.value = ''
  try {
    await notificationService.SetBriefingEnabled(next)
    briefingEnabled.value = next
  } catch (err) {
    console.error('保存每日简报开关失败', err)
    errorText.value = t('notify.saveFailed')
  } finally {
    saving.value = false
  }
}

onMounted(load)
</script>

<template>
  <UiCard :title="$t('notify.settingsTitle')">
    <p v-if="errorText" class="notice" role="alert">{{ errorText }}</p>

    <label class="notify-toggle-row">
      <input type="checkbox" :checked="briefingEnabled" :disabled="loading || saving" @change="toggleBriefing" />
      <span>{{ $t('notify.briefingToggle') }}</span>
    </label>
    <p class="field-hint">{{ $t('notify.briefingToggleHint') }}</p>
  </UiCard>
</template>

<style scoped>
.notify-toggle-row {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  cursor: pointer;
}

.notify-toggle-row input[type='checkbox'] {
  cursor: pointer;
}

.field-hint {
  margin: 0;
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-relaxed);
}

.notice {
  margin: 0;
  color: var(--text-danger, #b91c1c);
  font-size: var(--font-size-sm);
}
</style>
