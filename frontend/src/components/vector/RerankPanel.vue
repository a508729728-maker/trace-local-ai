<script lang="ts" setup>
// 重排模型页签（从 vector.vue 拆出；状态与逻辑在 useVectorRerank 模块级单例）
import { computed } from 'vue'
import { useVectorRerank } from '../../composables/useVectorRerank'
import { configLocked } from '../../composables/vector/vectorStatusStore'
import UiButton from '../ui/UiButton.vue'
import UiCard from '../ui/UiCard.vue'
import UiField from '../ui/UiField.vue'
import UiInput from '../ui/UiInput.vue'
import UiSelect from '../ui/UiSelect.vue'
import UiSwitch from '../ui/UiSwitch.vue'

const {
  rerankItem, rerankFormEnabled, rerankFormModel, rerankFormTopN,
  rerankSaving, rerankTesting, rerankMsg, rerankMsgOk, rerankAdvancedShow,
  rerankModelOptions, rerankTestQuery, rerankTestDocs, rerankTestResult, rerankTestRunning,
  saveRerankConfig, testRerankSetting, testRerank
} = useVectorRerank()

const modelOptions = computed(() => rerankModelOptions.value.map(model => ({ label: model, value: model })))
</script>

<template>
  <div class="rerank-panel">
    <UiCard :title="$t('vector.rerankTitle')">
      <template #description>
        <i18n-t keypath="vector.rerankDesc" scope="global">
          <template #model><strong>BAAI/bge-reranker-v2-m3</strong></template>
        </i18n-t>
      </template>

      <div class="rerank-flow">
        <div class="flow-step">
          <span class="flow-icon">🔍</span>
          <span class="flow-label">{{ $t('vector.flowLocalSearch') }}</span>
        </div>
        <span class="flow-arrow">→</span>
        <div class="flow-step is-active">
          <span class="flow-icon">🔄</span>
          <span class="flow-label">{{ $t('vector.flowRerank') }}</span>
        </div>
        <span class="flow-arrow">→</span>
        <div class="flow-step">
          <span class="flow-icon">🤖</span>
          <span class="flow-label">{{ $t('vector.flowLlmAnswer') }}</span>
        </div>
      </div>

      <div v-if="rerankItem?.enabled" class="banner is-success">
        <span class="banner-icon">✅</span>
        <span>{{ $t('vector.rerankEnabledBanner', { model: rerankItem?.model || '-', top: rerankItem?.top_n || 5 }) }}</span>
      </div>

      <UiField :label="$t('app.rerankEnabled')" :description="$t('app.rerankHint')">
        <UiSwitch v-model="rerankFormEnabled" :disabled="configLocked" />
      </UiField>

      <!-- 极简交互：仅选模型，服务商/Key/地址统一在设置页维护（对齐大模型选项卡） -->
      <UiField layout="stack" :label="$t('vector.rerankSelect')">
        <UiSelect v-model="rerankFormModel" :options="modelOptions" :disabled="configLocked" />
      </UiField>
      <p v-if="rerankModelOptions.length === 0" class="field-hint">{{ $t('vector.rerankGoSettings') }}</p>
      <p v-else-if="rerankItem?.configured && rerankItem?.provider_name" class="field-hint">{{ $t('vector.rerankActiveHint', { name: rerankItem.provider_name, model: rerankItem.model }) }}</p>
      <p v-else class="field-hint">{{ $t('vector.rerankSelectHint') }}</p>

      <div class="advanced">
        <button type="button" class="advanced-toggle" @click="rerankAdvancedShow = !rerankAdvancedShow">
          <span>{{ $t('vector.advancedConfigOptional') }}</span>
          <span class="toggle-arrow" :class="{ expanded: rerankAdvancedShow }">▼</span>
        </button>
        <div v-if="rerankAdvancedShow" class="advanced-fields">
          <UiField layout="stack" :label="$t('app.rerankTopN')">
            <UiInput v-model="rerankFormTopN" type="number" :placeholder="$t('app.rerankTopNPh')" />
          </UiField>
        </div>
      </div>

      <div class="actions">
        <UiButton :loading="rerankSaving" :disabled="configLocked" @click="saveRerankConfig">
          {{ rerankSaving ? $t('common.processing') : $t('app.llmSave') }}
        </UiButton>
        <UiButton variant="secondary" :loading="rerankTesting" @click="testRerankSetting">
          {{ rerankTesting ? $t('common.processing') : $t('app.llmTest') }}
        </UiButton>
        <span
          v-if="rerankMsg"
          class="save-status"
          :class="rerankMsgOk ? 'is-success' : 'is-error'"
        >{{ rerankMsg }}</span>
      </div>

      <div class="notice">
        <span class="notice-icon">💡</span>
        <span>{{ $t('vector.rerankPrivacyNotice') }}</span>
      </div>
    </UiCard>

    <UiCard :title="$t('vector.featureTestTitle')" :description="$t('vector.featureTestDesc')">
      <UiField layout="stack" :label="$t('vector.queryText')">
        <UiInput v-model="rerankTestQuery" :placeholder="$t('vector.queryPlaceholder')" />
      </UiField>
      <UiField layout="stack" :label="$t('vector.candidateDocs')">
        <textarea
          v-model="rerankTestDocs"
          class="textarea"
          :placeholder="$t('vector.candidateDocsPlaceholder')"
          rows="5"
        ></textarea>
      </UiField>
      <div class="actions">
        <UiButton :loading="rerankTestRunning" @click="testRerank">
          {{ rerankTestRunning ? $t('vector.reranking') : $t('vector.testRerank') }}
        </UiButton>
      </div>
      <div
        v-if="rerankTestResult"
        class="test-result"
        :class="rerankTestResult.startsWith('❌') ? 'is-error' : 'is-success'"
      >
        <pre class="test-result-pre">{{ rerankTestResult }}</pre>
      </div>
    </UiCard>

    <UiCard :title="$t('vector.usageTitle')">
      <div class="feature-list">
        <div class="feature-item">
          <span class="feature-icon">🔍</span>
          <span>{{ $t('vector.rerankFeature1') }}</span>
        </div>
        <div class="feature-item">
          <span class="feature-icon">🎯</span>
          <span>{{ $t('vector.rerankFeature2') }}</span>
        </div>
        <div class="feature-item">
          <span class="feature-icon">💰</span>
          <span>{{ $t('vector.rerankFeature3') }}</span>
        </div>
        <div class="feature-item">
          <span class="feature-icon">⚡</span>
          <span>{{ $t('vector.rerankFeature4') }}</span>
        </div>
      </div>
    </UiCard>
  </div>
</template>

<style scoped>
.rerank-panel {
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

.save-status.is-success {
  color: var(--status-success);
}

.save-status.is-error {
  color: var(--status-danger);
}

/* ===== 高级参数折叠区 ===== */
.advanced {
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
  padding: var(--space-3);
}

/* ===== 流程示意 ===== */
.rerank-flow {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--space-3);
  padding: var(--space-3);
  background: var(--bg-muted);
  border-radius: var(--radius-md);
  flex-wrap: wrap;
}

.flow-step {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-1);
  min-width: 90px;
  padding: var(--space-2) var(--space-3);
  background: var(--bg-surface);
  border: 2px solid var(--border-default);
  border-radius: var(--radius-md);
}

.flow-step.is-active {
  background: var(--brand-light);
  border-color: var(--brand-primary);
}

.flow-icon {
  font-size: var(--font-size-lg);
}

.flow-label {
  font-size: var(--font-size-xs);
  font-weight: 600;
  color: var(--text-primary);
}

.flow-arrow {
  font-size: var(--font-size-lg);
  font-weight: 700;
  color: var(--text-secondary);
}

/* ===== 提示条 ===== */
.banner {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  background: var(--bg-muted);
  border: 1px solid var(--border-default);
  border-radius: var(--radius-md);
  font-size: var(--font-size-md);
}

.banner.is-success {
  color: var(--status-success);
  border-color: var(--status-success);
}

.banner-icon {
  flex-shrink: 0;
  font-size: var(--font-size-lg);
}

.notice {
  display: flex;
  align-items: flex-start;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  background: var(--bg-muted);
  border: 1px solid var(--border-default);
  border-radius: var(--radius-md);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-base);
  color: var(--status-warning);
}

.notice-icon {
  flex-shrink: 0;
  font-size: var(--font-size-md);
}

.feature-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}

.feature-item {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}

.feature-icon {
  font-size: var(--font-size-md);
}

.textarea {
  width: 100%;
  min-height: 80px;
  padding: var(--space-2) var(--space-3);
  background: var(--bg-input);
  border: 1px solid var(--border-default);
  border-radius: var(--radius-md);
  font-family: inherit;
  font-size: var(--font-size-md);
  line-height: var(--line-height-base);
  color: var(--text-primary);
  resize: vertical;
  transition:
    border-color var(--duration-fast) var(--ease-standard),
    box-shadow var(--duration-fast) var(--ease-standard);
}

.textarea:hover {
  border-color: var(--brand-primary);
}

.textarea:focus {
  outline: none;
  border-color: var(--brand-primary);
  box-shadow: var(--focus-ring);
}

.test-result {
  padding: var(--space-2) var(--space-3);
  background: var(--bg-muted);
  border: 1px solid var(--border-default);
  border-radius: var(--radius-md);
  font-size: var(--font-size-sm);
}

.test-result.is-success {
  color: var(--status-success);
  border-color: var(--status-success);
}

.test-result.is-error {
  color: var(--status-danger);
  border-color: var(--status-danger);
}

.test-result-pre {
  margin: 0;
  font-family: 'Cascadia Code', 'Fira Code', monospace;
  font-size: var(--font-size-sm);
  line-height: var(--line-height-base);
  white-space: pre-wrap;
  word-break: break-word;
}
</style>
