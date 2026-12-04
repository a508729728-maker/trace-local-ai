<script lang="ts" setup>
// 智能对话页签（从 vector.vue 拆出；状态与逻辑在 useVectorChat 模块级单例）
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useVectorChat } from '../../composables/useVectorChat'
import { configLocked } from '../../composables/vector/vectorStatusStore'
import UiButton from '../ui/UiButton.vue'
import UiCard from '../ui/UiCard.vue'
import UiField from '../ui/UiField.vue'
import UiInput from '../ui/UiInput.vue'
import UiSelect from '../ui/UiSelect.vue'

const {
  chatMessages, chatInput, chatLoading, llmConfigured,
  llmOptions, llmId, llmActiveName, llmActiveModel,
  advancedShow, advContextWindow, advMaxOutputTokens, advToolCallRounds,
  llmSaveStatus, llmHealth,
  sendChat, clearChat, saveLLMConfig
} = useVectorChat()

const { t } = useI18n()

const llmSelectOptions = computed(() => [
  { label: t('vector.llmFollowDefault'), value: '' },
  ...llmOptions.value.map(opt => ({ label: `${opt.name}（${opt.model}）`, value: opt.id }))
])
</script>

<template>
  <div class="chat-panel">
    <UiCard :title="$t('vector.llmConfigTitle')" :description="$t('vector.llmConfigDesc')">
      <UiField layout="stack" :label="$t('vector.llmSelect')">
        <UiSelect v-model="llmId" :options="llmSelectOptions" />
      </UiField>
      <p v-if="llmOptions.length === 0" class="field-hint">{{ $t('vector.llmNoOptions') }}</p>
      <p v-else-if="llmConfigured && llmActiveName" class="field-hint">{{ $t('vector.llmActiveHint', { name: llmActiveName, model: llmActiveModel }) }}</p>
      <p v-else class="field-hint">{{ $t('vector.llmSelectHint') }}</p>

      <div class="llm-advanced">
        <button type="button" class="advanced-toggle" @click="advancedShow = !advancedShow">
          <span>{{ $t('vector.advancedConfigOptional') }}</span>
          <span class="toggle-arrow" :class="{ expanded: advancedShow }">▼</span>
        </button>
        <div v-if="advancedShow" class="advanced-fields">
          <UiField layout="stack" :label="$t('vector.contextWindowTokensLabel')">
            <UiInput v-model="advContextWindow" type="number" :placeholder="$t('vector.autoFillModelDefault')" />
          </UiField>
          <UiField layout="stack" :label="$t('vector.maxOutputTokensLabel')">
            <UiInput v-model="advMaxOutputTokens" type="number" :placeholder="$t('vector.autoFillModelDefault')" />
          </UiField>
          <UiField layout="stack" :label="$t('vector.toolCallRoundsLabel')">
            <UiInput v-model="advToolCallRounds" type="number" :placeholder="$t('vector.toolCallRoundsPlaceholder')" />
          </UiField>
        </div>
      </div>

      <div v-if="llmHealth" class="health-bar" :class="`is-${llmHealth.status}`">
        <template v-if="llmHealth.status === 'ok'">{{ $t('vector.llmSelfCheckPassed', { latency: llmHealth.latency_ms }) }}<span v-if="llmHealth.checked_at" class="health-time">{{ $t('vector.llmSelfCheckCheckedAt', { time: llmHealth.checked_at }) }}</span></template>
        <template v-else-if="llmHealth.status === 'checking'">{{ $t('vector.llmSelfChecking') }}</template>
        <template v-else-if="llmHealth.status === 'failed'"><span :title="llmHealth.message">{{ $t('vector.llmSelfCheckFailed') }}</span></template>
        <template v-else>{{ llmHealth.message }}</template>
      </div>

      <div class="actions">
        <UiButton :disabled="llmSaveStatus === $t('vector.saving') || configLocked" @click="saveLLMConfig">{{ $t('vector.saveConfig') }}</UiButton>
        <span v-if="llmSaveStatus" class="save-status">{{ llmSaveStatus }}</span>
        <span class="field-hint">{{ $t('vector.llmSaveHint') }}</span>
      </div>
    </UiCard>

    <UiCard v-if="llmConfigured" :title="$t('vector.chatTitle')">
      <div class="chat-container">
        <div class="chat-messages">
          <div v-for="(msg, idx) in chatMessages" :key="idx" class="chat-message" :class="msg.role">
            <div class="chat-role">{{ msg.role === 'user' ? $t('vector.roleYou') : msg.role === 'assistant' ? $t('vector.roleAssistant') : $t('vector.roleSystem') }}</div>
            <div class="chat-content">{{ msg.content }}</div>
          </div>
          <div v-if="chatLoading" class="chat-message assistant">
            <div class="chat-role">{{ $t('vector.roleAssistant') }}</div>
            <div class="chat-content typing">{{ $t('vector.thinking') }}</div>
          </div>
        </div>
        <div class="chat-input-row">
          <UiInput
            v-model="chatInput"
            :placeholder="$t('vector.enterMessage')"
            :disabled="chatLoading"
            @keyup.enter="sendChat"
          />
          <UiButton :disabled="chatLoading" @click="sendChat">{{ $t('vector.send') }}</UiButton>
          <UiButton variant="secondary" size="sm" :title="$t('vector.clearChat')" @click="clearChat">{{ $t('vector.clear') }}</UiButton>
          <UiButton variant="secondary" size="sm" :title="$t('vector.modifyConfig')" @click="llmConfigured = false">{{ $t('vector.config') }}</UiButton>
        </div>
      </div>
    </UiCard>
  </div>
</template>

<style scoped>
.chat-panel {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.field-hint {
  margin: 0;
  font-size: var(--font-size-xs);
  line-height: var(--line-height-base);
  color: var(--text-secondary);
}

.actions {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex-wrap: wrap;
}

.save-status {
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}

/* ===== 高级参数折叠区 ===== */
.llm-advanced {
  overflow: hidden;
  border: 1px solid var(--border-default);
  border-radius: var(--radius-md);
}

.advanced-toggle {
  display: flex;
  justify-content: space-between;
  align-items: center;
  width: 100%;
  padding: var(--space-2) var(--space-3);
  background: var(--bg-muted);
  border: none;
  font-family: inherit;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  cursor: pointer;
  user-select: none;
}

.advanced-toggle:hover {
  color: var(--text-primary);
}

.toggle-arrow {
  font-size: var(--font-size-xs);
  transition: transform var(--duration-fast) var(--ease-standard);
}

.toggle-arrow.expanded {
  transform: rotate(180deg);
}

.advanced-fields {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-3);
}

/* ===== LLM 后台自检状态条 ===== */
.health-bar {
  padding: var(--space-2) var(--space-3);
  background: var(--bg-muted);
  border: 1px solid var(--border-default);
  border-radius: var(--radius-md);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}

.health-bar.is-ok {
  color: var(--status-success);
  border-color: var(--status-success);
}

.health-bar.is-failed {
  color: var(--status-danger);
  border-color: var(--status-danger);
}

.health-bar.is-checking {
  color: var(--status-warning);
  border-color: var(--status-warning);
}

.health-time {
  margin-left: var(--space-1);
  font-size: var(--font-size-xs);
  opacity: 0.7;
}

/* ===== 对话区 ===== */
.chat-container {
  display: flex;
  flex-direction: column;
  height: 380px;
  overflow: hidden;
  border: 1px solid var(--border-default);
  border-radius: var(--radius-md);
}

.chat-messages {
  display: flex;
  flex: 1;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-3);
  overflow-y: auto;
}

.chat-message {
  max-width: 85%;
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-lg);
  line-height: var(--line-height-base);
}

.chat-message.user {
  align-self: flex-end;
  background: var(--brand-primary);
  color: var(--brand-on);
}

.chat-message.assistant {
  align-self: flex-start;
  background: var(--bg-muted);
  border: 1px solid var(--border-default);
  color: var(--text-primary);
}

.chat-message.system {
  align-self: center;
  background: var(--bg-muted);
  color: var(--status-warning);
  font-size: var(--font-size-xs);
}

.chat-role {
  margin-bottom: var(--space-1);
  font-size: var(--font-size-xs);
  font-weight: 600;
  opacity: 0.7;
}

.chat-content {
  font-size: var(--font-size-sm);
  word-break: break-word;
}

.chat-content.typing {
  color: var(--text-secondary);
  font-style: italic;
}

.chat-input-row {
  display: flex;
  gap: var(--space-2);
  padding: var(--space-2);
  background: var(--bg-muted);
  border-top: 1px solid var(--border-default);
}

.chat-input-row > :first-child {
  flex: 1;
  min-width: 0;
}
</style>
