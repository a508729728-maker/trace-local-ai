<script setup lang="ts">
// 大模型/OCR/重排/嵌入多配置管理页（从 App.vue 拆出）
// 状态与函数集中在 useModelSettings 模块级单例，App.vue 与本页共享同一份数据
// 样式沿用 App.vue 中的全局样式块（<style> 非 scoped），本页无需携带样式
import { useModelSettings } from '../composables/useModelSettings'

const {
  // LLM 状态
  llmProviders, llmItems, llmFormId, llmFormName, llmFormProvider, llmFormApiKey, llmFormBaseUrl, llmFormModel, llmManualModel,
  llmFormCtxInput, llmFormCtxOutput, llmFormToolRounds, llmFormVision, llmFormThinking, llmFormTemperature, llmFormTopP, llmFormTopK,
  llmSaving, llmTesting, llmMsg, llmMsgOk, showLLMAddModal, llmWizardOpen, llmAddType, ocrWizardOpen, rerankWizardOpen, llmKeyVisible, llmAdvOpen,
  autoFailoverLLM, onAutoFailoverChange,
  llmProviderKeyUrls, ctxInputPresets, ctxOutputPresets,
  // LLM computed / 工具
  llmProviderList, llmModels, llmModelOptions, llmProviderColor, llmProviderGlyph, openLLMKeyUrl, settingKeyUrl, openSettingKeyUrl, ctxChipActive,
  // LLM 操作
  startAddLLM, startProviderWizard, startCustomWizard, backToProviderGrid, resetLLMForm, startEditLLM, cancelLLMEdit, onLLMProviderChange, onLLMModelSelect,
  llmModelPlaceholder, llmNamePlaceholder, llmBaseUrlPlaceholder, saveLLMSettings, setDefaultLLM, deleteLLMItem, testLLMSettings,
  switchAddType, startSettingWizard,
  // OCR 状态
  ocrProviders, ocrItem, ocrFormProvider, ocrFormApiKey, ocrFormBaseUrl, ocrFormModel, ocrSaving, ocrTesting, ocrMsg, ocrMsgOk,
  currentOCRProvider, ocrModels, ocrModelOptions,
  onOCRProviderChange, startOcrWizard, cancelOcrWizard, backOcrToGrid, saveOCRSetting, testOCRSetting,
  // Rerank 状态
  rerankProviders, rerankItem, rerankFormEnabled, rerankFormProvider, rerankFormApiKey, rerankFormBaseUrl, rerankFormModel, rerankFormTopN,
  rerankSaving, rerankTesting, rerankMsg, rerankMsgOk, currentRerankProvider, rerankModels, rerankModelOptions,
  onRerankProviderChange, startRerankWizard, cancelRerankWizard, backRerankToGrid, saveRerankSetting, testRerankSetting,
  // Embedding 状态
  embeddingProviders, textEmbeddingItem, vlEmbeddingItem, embedWizardOpen, embedWizardKind, embedFormProvider, embedFormApiKey,
  embedFormBaseUrl, embedFormModel, embedSaving, embedTesting, embedMsg, embedMsgOk,
  currentEmbedItem, currentEmbedProvider, embedModels, embedModelOptions,
  onEmbedProviderChange, startEmbedWizard, cancelEmbedWizard, backEmbedToGrid, saveEmbeddingSetting, testEmbeddingSetting
} = useModelSettings()
</script>

<template>
  <div class="settings-section">
            <div class="llm-page-head">
              <h2>{{ $t('app.llmTitle') }}</h2>
              <button class="btn btn-sm btn-primary" @click="startAddLLM">{{ $t('app.llmAdd') }}</button>
            </div>
            <p class="action-hint">{{ $t('app.llmHint') }}</p>

            <!-- 分组 1：对话 / 推理模型（AI 助手主链路，自动容灾只对本组模型生效） -->
            <h3 class="settings-block-title llm-group-head">{{ $t('app.llmGroupChat') }}</h3>
            <p class="action-hint llm-group-sub">{{ $t('app.llmGroupChatHint') }}</p>

            <!-- 多模型自动容灾：请求失败或延迟过高时自动切换到其它可用模型（网络优先） -->
            <label class="llm-auto-best">
              <input
                type="checkbox"
                :checked="autoFailoverLLM"
                @change="onAutoFailoverChange(($event.target as HTMLInputElement).checked)"
              />
              <span class="llm-auto-best-text">
                <span class="llm-auto-best-title">{{ $t('app.llmAutoFailoverTitle') }}</span>
                <span class="llm-auto-best-hint">{{ $t('app.llmAutoFailoverHint') }}</span>
              </span>
            </label>

            <!-- 模型配置列表（卡片式） -->
            <div v-if="llmItems.length === 0" class="llm-empty">
              <svg class="llm-empty-icon" viewBox="0 0 24 24" width="28" height="28" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M21 16V8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16z"/><polyline points="3.27 6.96 12 12.01 20.73 6.96"/><line x1="12" y1="22.08" x2="12" y2="12"/></svg>
              <p class="llm-empty-title">{{ $t('app.llmEmpty') }}</p>
            </div>
            <div v-for="item in llmItems" :key="item.id" class="llm-item" :class="{ 'llm-item--default': item.is_default }">
              <div class="llm-item-main">
                <div class="llm-item-icon" :style="{ background: llmProviderColor(item.provider) }">{{ item.provider_name.charAt(0).toUpperCase() }}</div>
                <div class="llm-item-info">
                  <div class="llm-item-name">
                    {{ item.name }}
                    <span v-if="item.is_default" class="llm-default-tag">{{ $t('app.llmDefaultTag') }}</span>
                  </div>
                  <div class="llm-item-chips">
                    <span class="llm-chip">{{ item.provider_name }}</span>
                    <span v-if="item.model" class="llm-chip llm-chip--mono">{{ item.model }}</span>
                    <span v-if="item.has_api_key" class="llm-chip llm-chip--key">{{ $t('app.llmKeyCurrent') }} {{ item.api_key_masked }}</span>
                  </div>
                </div>
                <div class="llm-item-actions">
                  <button class="llm-icon-btn" :title="$t('app.llmTest')" :disabled="llmTesting" @click="testLLMSettings(item)">
                    <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polygon points="13 2 3 14 12 14 11 22 21 10 12 10 13 2"/></svg>
                  </button>
                  <button v-if="!item.is_default" class="llm-icon-btn" :title="$t('app.llmSetDefault')" @click="setDefaultLLM(item)">
                    <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polygon points="12 2 15.09 8.26 22 9.27 17 14.14 18.18 21.02 12 17.77 5.82 21.02 7 14.14 2 9.27 8.91 8.26 12 2"/></svg>
                  </button>
                  <button class="llm-icon-btn" :title="$t('common.edit')" @click="startEditLLM(item)">
                    <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M11 4H4a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-7"/><path d="M18.5 2.5a2.121 2.121 0 0 1 3 3L12 15l-4 1 1-4 9.5-9.5z"/></svg>
                  </button>
                  <button class="llm-icon-btn llm-icon-btn--danger" :title="$t('common.delete')" @click="deleteLLMItem(item)">
                    <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polyline points="3 6 5 6 21 6"/><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6m3 0V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"/></svg>
                  </button>
                </div>
              </div>
            </div>

            <p v-if="llmMsg && !llmWizardOpen" class="oc-model-msg" :class="{ ok: llmMsgOk, err: !llmMsgOk }">{{ llmMsg }}</p>

            <!-- 分组 2：视觉 / 多模态模型（图片文字识别，截图取字与剪贴板共用） -->
            <h3 class="settings-block-title llm-group-head">{{ $t('app.llmGroupVision') }}</h3>
            <p class="action-hint llm-group-sub">{{ $t('app.llmGroupVisionHint') }}</p>

            <!-- OCR 模型配置（云端图片文字识别，截图取字/剪贴板共用，单条覆盖式配置） -->
            <div class="llm-item">
              <div class="llm-item-main">
                <div class="llm-item-icon" style="background: #F97316">O</div>
                <div class="llm-item-info">
                  <div class="llm-item-name">
                    {{ $t('app.ocrTitle') }}
                    <span class="llm-default-tag" :class="{ 'llm-tag--plain': !ocrItem?.configured }">{{ ocrItem?.configured ? $t('app.ocrStatusConfigured') : $t('app.ocrStatusEmpty') }}</span>
                  </div>
                  <div class="llm-item-chips">
                    <span v-if="ocrItem?.configured" class="llm-chip">{{ ocrItem.provider_name }}</span>
                    <span v-if="ocrItem?.model" class="llm-chip llm-chip--mono">{{ ocrItem.model }}</span>
                    <span v-if="ocrItem?.has_api_key" class="llm-chip llm-chip--key">{{ $t('app.llmKeyCurrent') }} {{ ocrItem.api_key_masked }}</span>
                  </div>
                </div>
                <div class="llm-item-actions">
                  <button class="llm-icon-btn" :title="$t('app.llmTest')" :disabled="ocrTesting" @click="testOCRSetting">
                    <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polygon points="13 2 3 14 12 14 11 22 21 10 12 10 13 2"/></svg>
                  </button>
                  <button class="llm-icon-btn" :title="$t('common.edit')" @click="startOcrWizard()">
                    <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M11 4H4a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-7"/><path d="M18.5 2.5a2.121 2.121 0 0 1 3 3L12 15l-4 1 1-4 9.5-9.5z"/></svg>
                  </button>
                </div>
              </div>
            </div>

            <!-- 分组 3：基础向量模型（重排 + 文本/多模态嵌入，供知识库检索与向量化） -->
            <h3 class="settings-block-title llm-group-head">{{ $t('app.llmGroupVector') }}</h3>
            <p class="action-hint llm-group-sub">{{ $t('app.llmGroupVectorHint') }}</p>

            <!-- 重排模型配置（知识库检索二次排序，单条覆盖式配置） -->
            <div class="llm-item">
              <div class="llm-item-main">
                <div class="llm-item-icon" style="background: #0EA5E9">R</div>
                <div class="llm-item-info">
                  <div class="llm-item-name">
                    {{ $t('app.rerankTitle') }}
                    <span class="llm-default-tag" :class="{ 'llm-tag--plain': !rerankItem?.enabled }">{{ rerankItem?.enabled ? $t('app.rerankStatusConfigured') : $t('app.rerankStatusEmpty') }}</span>
                  </div>
                  <div class="llm-item-chips">
                    <span v-if="rerankItem?.enabled" class="llm-chip">{{ rerankItem.provider_name }}</span>
                    <span v-if="rerankItem?.enabled && rerankItem.model" class="llm-chip llm-chip--mono">{{ rerankItem.model }}</span>
                    <span v-if="rerankItem?.enabled && rerankItem.top_n" class="llm-chip">Top {{ rerankItem.top_n }}</span>
                  </div>
                </div>
                <div class="llm-item-actions">
                  <button class="llm-icon-btn" :title="$t('app.llmTest')" :disabled="rerankTesting" @click="testRerankSetting">
                    <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polygon points="13 2 3 14 12 14 11 22 21 10 12 10 13 2"/></svg>
                  </button>
                  <button class="llm-icon-btn" :title="$t('common.edit')" @click="startRerankWizard()">
                    <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M11 4H4a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-7"/><path d="M18.5 2.5a2.121 2.121 0 0 1 3 3L12 15l-4 1 1-4 9.5-9.5z"/></svg>
                  </button>
                </div>
              </div>

            </div>

            <!-- 文本嵌入模型配置（知识库向量化，单条覆盖式配置） -->
            <div class="llm-item">
              <div class="llm-item-main">
                <div class="llm-item-icon" style="background: #10B981">E</div>
                <div class="llm-item-info">
                  <div class="llm-item-name">
                    {{ $t('app.embedTextTitle') }}
                    <span class="llm-default-tag" :class="{ 'llm-tag--plain': !textEmbeddingItem?.configured }">{{ textEmbeddingItem?.configured ? $t('app.embedStatusConfigured') : $t('app.embedStatusEmpty') }}</span>
                  </div>
                  <div class="llm-item-chips">
                    <span v-if="textEmbeddingItem?.configured" class="llm-chip">{{ textEmbeddingItem.provider_name }}</span>
                    <span v-if="textEmbeddingItem?.configured && textEmbeddingItem.model" class="llm-chip llm-chip--mono">{{ textEmbeddingItem.model }}</span>
                    <span v-if="textEmbeddingItem?.configured && textEmbeddingItem.has_api_key" class="llm-chip llm-chip--key">{{ $t('app.llmKeyCurrent') }} {{ textEmbeddingItem.api_key_masked }}</span>
                  </div>
                </div>
                <div class="llm-item-actions">
                  <button class="llm-icon-btn" :title="$t('app.llmTest')" :disabled="embedTesting" @click="testEmbeddingSetting('text')">
                    <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polygon points="13 2 3 14 12 14 11 22 21 10 12 10 13 2"/></svg>
                  </button>
                  <button class="llm-icon-btn" :title="$t('common.edit')" @click="startEmbedWizard('text')">
                    <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M11 4H4a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-7"/><path d="M18.5 2.5a2.121 2.121 0 0 1 3 3L12 15l-4 1 1-4 9.5-9.5z"/></svg>
                  </button>
                </div>
              </div>
            </div>

            <!-- 多模态嵌入模型配置（图文混合向量化，单条覆盖式配置） -->
            <div class="llm-item">
              <div class="llm-item-main">
                <div class="llm-item-icon" style="background: #8B5CF6">V</div>
                <div class="llm-item-info">
                  <div class="llm-item-name">
                    {{ $t('app.embedVLTitle') }}
                    <span class="llm-default-tag" :class="{ 'llm-tag--plain': !vlEmbeddingItem?.configured }">{{ vlEmbeddingItem?.configured ? $t('app.embedStatusConfigured') : $t('app.embedStatusEmpty') }}</span>
                  </div>
                  <div class="llm-item-chips">
                    <span v-if="vlEmbeddingItem?.configured" class="llm-chip">{{ vlEmbeddingItem.provider_name }}</span>
                    <span v-if="vlEmbeddingItem?.configured && vlEmbeddingItem.model" class="llm-chip llm-chip--mono">{{ vlEmbeddingItem.model }}</span>
                    <span v-if="vlEmbeddingItem?.configured && vlEmbeddingItem.has_api_key" class="llm-chip llm-chip--key">{{ $t('app.llmKeyCurrent') }} {{ vlEmbeddingItem.api_key_masked }}</span>
                  </div>
                </div>
                <div class="llm-item-actions">
                  <button class="llm-icon-btn" :title="$t('app.llmTest')" :disabled="embedTesting" @click="testEmbeddingSetting('vl')">
                    <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polygon points="13 2 3 14 12 14 11 22 21 10 12 10 13 2"/></svg>
                  </button>
                  <button class="llm-icon-btn" :title="$t('common.edit')" @click="startEmbedWizard('vl')">
                    <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M11 4H4a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-7"/><path d="M18.5 2.5a2.121 2.121 0 0 1 3 3L12 15l-4 1 1-4 9.5-9.5z"/></svg>
                  </button>
                </div>
              </div>
            </div>

            <p class="action-hint llm-privacy">{{ $t('app.llmPrivacy') }}</p>

            <!-- 弹窗1：添加模型（类型选项卡 + 服务商选择） -->
            <div v-if="showLLMAddModal" class="modal-overlay" @click.self="showLLMAddModal = false">
              <div class="modal-card llm-add-modal">
                <div class="llm-modal-head">
                  <h3>{{ $t('app.llmAddModel') }}</h3>
                  <button class="llm-modal-close" @click="showLLMAddModal = false" :aria-label="$t('common.close')">×</button>
                </div>
                <div class="llm-type-tabs">
                  <button class="llm-type-tab" :class="{ active: llmAddType === 'chat' }" @click="switchAddType('chat')">{{ $t('app.llmTypeChat') }}</button>
                  <button class="llm-type-tab" :class="{ active: llmAddType === 'ocr' }" @click="switchAddType('ocr')">{{ $t('app.llmTypeOcr') }}</button>
                  <button class="llm-type-tab" :class="{ active: llmAddType === 'rerank' }" @click="switchAddType('rerank')">{{ $t('app.llmTypeRerank') }}</button>
                  <button class="llm-type-tab" :class="{ active: llmAddType === 'embed_text' }" @click="switchAddType('embed_text')">{{ $t('app.llmTypeEmbedText') }}</button>
                  <button class="llm-type-tab" :class="{ active: llmAddType === 'embed_vl' }" @click="switchAddType('embed_vl')">{{ $t('app.llmTypeEmbedVL') }}</button>
                </div>
                <p v-if="llmAddType !== 'chat'" class="action-hint llm-type-hint">{{ $t('app.llmTypeHint') }}</p>

                <!-- 对话模型：多条列表（custom 独立入口）；OCR/重排/嵌入：单条覆盖式，服务商全列 -->
                <template v-if="llmAddType === 'chat'">
                  <button class="llm-provider-row llm-provider-row--custom" @click="startCustomWizard">
                    <span class="llm-provider-icon" :style="{ background: llmProviderColor('custom') }">+</span>
                    <span class="llm-provider-name">{{ $t('app.llmCustomModel') }}</span>
                    <span class="llm-provider-arrow">›</span>
                  </button>
                  <div class="llm-provider-grid">
                    <button v-for="p in llmProviderList" :key="p.id" class="llm-provider-row" @click="startProviderWizard(p.id)">
                      <span class="llm-provider-icon" :style="{ background: llmProviderColor(p.id) }">{{ llmProviderGlyph(p) }}</span>
                      <span class="llm-provider-name">{{ p.name }}</span>
                      <span class="llm-provider-arrow">›</span>
                    </button>
                  </div>
                </template>
                <div v-else class="llm-provider-grid">
                  <button v-for="p in (llmAddType === 'ocr' ? ocrProviders : llmAddType === 'rerank' ? rerankProviders : embeddingProviders)" :key="p.id" class="llm-provider-row" @click="startSettingWizard(p.id)">
                    <span class="llm-provider-icon" :style="{ background: llmProviderColor(p.id) }">{{ llmProviderGlyph(p) }}</span>
                    <span class="llm-provider-name">{{ p.name }}</span>
                    <span class="llm-provider-arrow">›</span>
                  </button>
                </div>
              </div>
            </div>

            <!-- 弹窗2：通过服务商添加 / 自定义模型 / 编辑 -->
            <div v-if="llmWizardOpen" class="modal-overlay" @click.self="cancelLLMEdit">
              <div class="modal-card llm-form-modal">
                <div class="llm-modal-head">
                  <button v-if="!llmFormId" class="llm-modal-back" @click="backToProviderGrid" :aria-label="$t('common.back')">‹</button>
                  <h3>{{ llmFormId ? $t('app.llmEditModel') : (llmFormProvider === 'custom' ? $t('app.llmCustomModel') : $t('app.llmViaProvider')) }}</h3>
                  <button class="llm-modal-close" @click="cancelLLMEdit" :aria-label="$t('common.close')">×</button>
                </div>

                <div class="form-group">
                  <label><span class="llm-req">*</span>{{ $t('app.llmProvider') }}</label>
                  <select v-model="llmFormProvider" class="form-control" @change="onLLMProviderChange">
                    <option v-for="p in llmProviders" :key="p.id" :value="p.id">{{ p.name }}</option>
                  </select>
                </div>

                <div class="form-group">
                  <label><span class="llm-req">*</span>{{ $t('app.llmModel') }}</label>
                  <template v-if="llmModels.length > 0 && !llmManualModel">
                    <select class="form-control" :value="llmModelOptions.includes(llmFormModel) ? llmFormModel : ''" @change="onLLMModelSelect">
                      <option value="" disabled>{{ $t('app.llmModelSelectPh') }}</option>
                      <option v-for="m in llmModelOptions" :key="m" :value="m">{{ m }}</option>
                      <option value="__manual__">{{ $t('app.llmModelManual') }}</option>
                    </select>
                    <p class="llm-field-hint">{{ $t('app.llmModelHintList', { count: llmModels.length }) }}</p>
                  </template>
                  <template v-else>
                    <input
                      v-model="llmFormModel"
                      class="form-control"
                      :placeholder="llmModelPlaceholder()"
                    />
                    <p class="llm-field-hint">{{ $t('app.llmModelHintAny') }}</p>
                    <button v-if="llmModels.length > 0" type="button" class="llm-model-back-link" @click="llmManualModel = false">{{ $t('app.llmModelPresetList') }}</button>
                  </template>
                </div>

                <div class="form-group">
                  <div class="llm-key-label">
                    <label><span class="llm-req">*</span>API {{ $t('app.llmKeyLabel') }}</label>
                    <a v-if="llmProviderKeyUrls[llmFormProvider]" class="llm-get-key" href="#" @click.prevent="openLLMKeyUrl">{{ $t('app.llmGetKey') }}</a>
                  </div>
                  <div class="llm-key-input">
                    <input v-model="llmFormApiKey" :type="llmKeyVisible ? 'text' : 'password'" autocomplete="new-password" class="form-control" :placeholder="llmFormId ? $t('app.llmKeyKeepPh') : $t('app.llmKeyHint')" />
                    <button class="llm-key-eye" type="button" @click="llmKeyVisible = !llmKeyVisible" :aria-label="$t('app.llmToggleKey')">
                      <svg v-if="llmKeyVisible" viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M1 12s4-8 11-8 11 8 11 8-4 8-11 8-11-8-11-8z"/><circle cx="12" cy="12" r="3"/></svg>
                      <svg v-else viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M17.94 17.94A10.07 10.07 0 0 1 12 20c-7 0-11-8-11-8a18.45 18.45 0 0 1 5.06-5.94M9.9 4.24A9.12 9.12 0 0 1 12 4c7 0 11 8 11 8a18.5 18.5 0 0 1-2.16 3.19m-6.72-1.07a3 3 0 1 1-4.24-4.24"/><line x1="1" y1="1" x2="23" y2="23"/></svg>
                    </button>
                  </div>
                  <p v-if="!llmFormId" class="llm-field-hint">{{ $t('app.llmKeyHintSub') }}</p>
                </div>

                <div class="llm-advanced">
                  <button class="llm-adv-toggle" type="button" @click="llmAdvOpen = !llmAdvOpen">
                    {{ $t('app.llmAdvanced') }} <span class="llm-adv-arrow">{{ llmAdvOpen ? '▾' : '›' }}</span>
                  </button>
                  <template v-if="llmAdvOpen">
                    <!-- 上下文窗口（Token） -->
                    <div class="llm-adv-block">
                      <div class="llm-adv-title">{{ $t('app.llmCtxWindow') }}</div>
                      <div class="llm-ctx-row">
                        <div class="llm-input-group">
                          <span class="llm-input-addon">{{ $t('app.llmCtxInput') }}</span>
                          <input v-model="llmFormCtxInput" type="number" min="1" class="llm-input-inner" :placeholder="$t('app.llmCtxPh')" />
                        </div>
                        <div class="llm-quick-chips">
                          <button
                            v-for="p in ctxInputPresets"
                            :key="p.label"
                            type="button"
                            class="llm-chip"
                            :class="{ active: ctxChipActive(llmFormCtxInput, p.value) }"
                            @click="llmFormCtxInput = String(p.value)"
                          >{{ p.label }}</button>
                        </div>
                      </div>
                      <div class="llm-ctx-row">
                        <div class="llm-input-group">
                          <span class="llm-input-addon">{{ $t('app.llmCtxOutput') }}</span>
                          <input v-model="llmFormCtxOutput" type="number" min="1" class="llm-input-inner" :placeholder="$t('app.llmCtxPh')" />
                        </div>
                        <div class="llm-quick-chips">
                          <button
                            v-for="p in ctxOutputPresets"
                            :key="p.label"
                            type="button"
                            class="llm-chip"
                            :class="{ active: ctxChipActive(llmFormCtxOutput, p.value) }"
                            @click="llmFormCtxOutput = String(p.value)"
                          >{{ p.label }}</button>
                        </div>
                      </div>
                    </div>

                    <!-- 工具调用轮数 -->
                    <div class="llm-adv-block">
                      <div class="llm-adv-title">{{ $t('app.llmToolRounds') }}</div>
                      <input v-model="llmFormToolRounds" type="number" min="0" class="form-control" />
                    </div>

                    <!-- 支持图片输入 -->
                    <div class="llm-adv-block">
                      <div class="llm-adv-title">
                        {{ $t('app.llmVision') }}
                        <span class="llm-info-icon" :title="$t('app.llmVisionTip')" tabindex="0">
                          <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><circle cx="12" cy="12" r="10"/><line x1="12" y1="16" x2="12" y2="12"/><line x1="12" y1="8" x2="12.01" y2="8"/></svg>
                        </span>
                      </div>
                      <div class="llm-radio-row">
                        <label class="llm-radio">
                          <input type="radio" v-model="llmFormVision" value="yes" />
                          <span class="llm-radio-dot"></span>
                          <span class="llm-radio-text">{{ $t('app.llmVisionYes') }}</span>
                        </label>
                        <label class="llm-radio">
                          <input type="radio" v-model="llmFormVision" value="no" />
                          <span class="llm-radio-dot"></span>
                          <span class="llm-radio-text">{{ $t('app.llmVisionNo') }}</span>
                        </label>
                      </div>
                    </div>

                    <!-- 思考模式 -->
                    <div class="llm-adv-block">
                      <div class="llm-adv-title">
                        {{ $t('app.llmThinking') }}
                        <span class="llm-info-icon" :title="$t('app.llmThinkingTip')" tabindex="0">
                          <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><circle cx="12" cy="12" r="10"/><line x1="12" y1="16" x2="12" y2="12"/><line x1="12" y1="8" x2="12.01" y2="8"/></svg>
                        </span>
                      </div>
                      <div class="llm-radio-row">
                        <label class="llm-radio">
                          <input type="radio" v-model="llmFormThinking" value="auto" />
                          <span class="llm-radio-dot"></span>
                          <span class="llm-radio-text">{{ $t('app.llmThinkAuto') }}</span>
                        </label>
                        <label class="llm-radio">
                          <input type="radio" v-model="llmFormThinking" value="on" />
                          <span class="llm-radio-dot"></span>
                          <span class="llm-radio-text">{{ $t('app.llmThinkOn') }}</span>
                        </label>
                        <label class="llm-radio">
                          <input type="radio" v-model="llmFormThinking" value="off" />
                          <span class="llm-radio-dot"></span>
                          <span class="llm-radio-text">{{ $t('app.llmThinkOff') }}</span>
                        </label>
                      </div>
                    </div>

                    <!-- 采样参数 -->
                    <div class="llm-adv-block">
                      <div class="llm-adv-title">
                        {{ $t('app.llmSampling') }}
                        <span class="llm-info-icon" :title="$t('app.llmSamplingTip')" tabindex="0">
                          <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><circle cx="12" cy="12" r="10"/><line x1="12" y1="16" x2="12" y2="12"/><line x1="12" y1="8" x2="12.01" y2="8"/></svg>
                        </span>
                      </div>
                      <div class="llm-sampling-row">
                        <div class="llm-input-group">
                          <span class="llm-input-addon">Temperature</span>
                          <input v-model="llmFormTemperature" type="number" step="0.1" min="0" max="2" class="llm-input-inner" :placeholder="$t('app.llmTempPh')" />
                        </div>
                      </div>
                      <div class="llm-sampling-row">
                        <div class="llm-input-group">
                          <span class="llm-input-addon">Top P</span>
                          <input v-model="llmFormTopP" type="number" step="0.1" min="0" max="1" class="llm-input-inner" :placeholder="$t('app.llmTopPPh')" />
                        </div>
                      </div>
                      <div class="llm-sampling-row">
                        <div class="llm-input-group">
                          <span class="llm-input-addon">Top K</span>
                          <input v-model="llmFormTopK" type="number" step="1" min="1" max="100" class="llm-input-inner" :placeholder="$t('app.llmTopKPh')" />
                        </div>
                      </div>
                    </div>

                    <!-- 沉底保留：配置名称 / API 地址 -->
                    <div class="form-group llm-adv-legacy">
                      <label>{{ $t('app.llmName') }}</label>
                      <input v-model="llmFormName" class="form-control" :placeholder="llmNamePlaceholder()" />
                      <p class="llm-field-hint">{{ $t('app.llmNameHint') }}</p>
                    </div>
                    <div class="form-group llm-adv-legacy">
                      <label>{{ $t('app.llmBaseUrl') }}</label>
                      <input v-model="llmFormBaseUrl" class="form-control" :placeholder="llmBaseUrlPlaceholder()" />
                      <p class="llm-field-hint">{{ llmFormProvider === 'custom' ? $t('app.llmBaseUrlCustomHint') : $t('app.llmBaseUrlHint') }}</p>
                    </div>
                    <button class="btn btn-sm llm-adv-test" type="button" :disabled="llmTesting" @click="testLLMSettings()">
                      {{ llmTesting ? $t('common.processing') : $t('app.llmTest') }}
                    </button>
                  </template>
                </div>

                <p v-if="llmMsg && llmWizardOpen" class="oc-model-msg" :class="{ ok: llmMsgOk, err: !llmMsgOk }">{{ llmMsg }}</p>

                <div class="llm-wizard-foot">
                  <span class="llm-test-hint">
                    <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><circle cx="12" cy="12" r="10"/><line x1="12" y1="16" x2="12" y2="12"/><line x1="12" y1="8" x2="12.01" y2="8"/></svg>
                    {{ $t('app.llmTestHint') }}
                  </span>
                  <div class="llm-wizard-btns">
                    <button class="btn" type="button" @click="resetLLMForm">{{ $t('app.llmReset') }}</button>
                    <button class="btn btn-primary" type="button" :disabled="llmSaving" @click="saveLLMSettings">
                      {{ llmSaving ? $t('common.processing') : (llmFormId ? $t('app.llmSave') : $t('app.llmAddModelBtn')) }}
                    </button>
                  </div>
                </div>
              </div>
            </div>

            <!-- 弹窗：OCR 模型配置（新增/编辑统一入口） -->
            <div v-if="ocrWizardOpen" class="modal-overlay" @click.self="cancelOcrWizard">
              <div class="modal-card llm-form-modal">
                <div class="llm-modal-head">
                  <button class="llm-modal-back" @click="backOcrToGrid" :aria-label="$t('common.back')">‹</button>
                  <h3>{{ $t('app.ocrTitle') }}</h3>
                  <button class="llm-modal-close" @click="cancelOcrWizard" :aria-label="$t('common.close')">×</button>
                </div>
                <div class="form-group">
                  <label><span class="llm-req">*</span>{{ $t('app.llmProvider') }}</label>
                  <select v-model="ocrFormProvider" class="form-control" @change="onOCRProviderChange">
                    <option v-for="p in ocrProviders" :key="p.id" :value="p.id">{{ p.name }}</option>
                  </select>
                </div>
                <div class="form-group">
                  <label><span class="llm-req">*</span>{{ $t('app.ocrTitle') }}</label>
                  <select v-if="ocrModels.length > 0" v-model="ocrFormModel" class="form-control">
                    <option v-for="m in ocrModelOptions" :key="m" :value="m">{{ m }}</option>
                  </select>
                  <input v-else v-model="ocrFormModel" class="form-control" :placeholder="$t('app.llmModelHintAny')">
                </div>
                <div class="form-group">
                  <label>{{ $t('app.llmKeyLabel') }}<a v-if="settingKeyUrl(ocrFormProvider)" class="llm-get-key" href="#" @click.prevent="openSettingKeyUrl(ocrFormProvider)">{{ $t('app.llmGetKey') }}</a></label>
                  <input v-model="ocrFormApiKey" type="password" class="form-control" :placeholder="ocrItem?.configured && ocrItem.provider === ocrFormProvider ? $t('app.llmKeyKeepPh') : $t('app.llmKeyPh')" autocomplete="new-password">
                  <p class="action-hint">{{ $t('app.llmKeyHintSub') }}</p>
                </div>
                <div class="form-group">
                  <label>{{ $t('app.llmBaseUrl') }}</label>
                  <input v-model="ocrFormBaseUrl" class="form-control" :placeholder="ocrFormProvider === 'custom' ? $t('app.llmBaseUrlCustomPh') : $t('app.llmBaseUrlDefaultPh', { url: currentOCRProvider?.base_url || '' })">
                  <p v-if="ocrFormProvider !== 'custom'" class="action-hint">{{ $t('app.llmBaseUrlHint') }}</p>
                </div>

                <p v-if="ocrMsg" class="oc-model-msg" :class="{ ok: ocrMsgOk, err: !ocrMsgOk }">{{ ocrMsg }}</p>

                <div class="llm-wizard-foot">
                  <span class="llm-test-hint">
                    <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><circle cx="12" cy="12" r="10"/><line x1="12" y1="16" x2="12" y2="12"/><line x1="12" y1="8" x2="12.01" y2="8"/></svg>
                    {{ $t('app.llmTestHint') }}
                  </span>
                  <div class="llm-wizard-btns">
                    <button class="btn" type="button" :disabled="ocrTesting" @click="testOCRSetting">{{ ocrTesting ? $t('common.processing') : $t('app.llmTest') }}</button>
                    <button class="btn btn-primary" type="button" :disabled="ocrSaving" @click="saveOCRSetting">{{ ocrSaving ? $t('common.processing') : $t('app.llmSave') }}</button>
                  </div>
                </div>
              </div>
            </div>

            <!-- 弹窗：重排模型配置（新增/编辑统一入口） -->
            <div v-if="rerankWizardOpen" class="modal-overlay" @click.self="cancelRerankWizard">
              <div class="modal-card llm-form-modal">
                <div class="llm-modal-head">
                  <button class="llm-modal-back" @click="backRerankToGrid" :aria-label="$t('common.back')">‹</button>
                  <h3>{{ $t('app.rerankTitle') }}</h3>
                  <button class="llm-modal-close" @click="cancelRerankWizard" :aria-label="$t('common.close')">×</button>
                </div>
                <div class="form-group rerank-enable-row">
                  <label class="rerank-enable-label">
                    <input type="checkbox" v-model="rerankFormEnabled" />
                    {{ $t('app.rerankEnabled') }}
                  </label>
                  <p class="action-hint">{{ $t('app.rerankHint') }}</p>
                </div>
                <div class="form-group">
                  <label><span v-if="rerankFormEnabled" class="llm-req">*</span>{{ $t('app.rerankTitle') }}</label>
                  <select v-if="rerankModels.length > 0" v-model="rerankFormModel" class="form-control">
                    <option v-for="m in rerankModelOptions" :key="m" :value="m">{{ m }}</option>
                  </select>
                  <input v-else v-model="rerankFormModel" class="form-control" :placeholder="$t('app.rerankModelPh')">
                </div>
                <div class="form-group">
                  <label>{{ $t('app.llmKeyLabel') }}<a v-if="settingKeyUrl(rerankFormProvider)" class="llm-get-key" href="#" @click.prevent="openSettingKeyUrl(rerankFormProvider)">{{ $t('app.llmGetKey') }}</a></label>
                  <input v-model="rerankFormApiKey" type="password" class="form-control" :placeholder="rerankItem?.configured && rerankItem.provider === rerankFormProvider ? $t('app.llmKeyKeepPh') : $t('app.llmKeyPh')" autocomplete="new-password">
                  <p class="action-hint">{{ $t('app.llmKeyHintSub') }}</p>
                </div>
                <div class="form-group">
                  <label>{{ $t('app.llmBaseUrl') }}</label>
                  <input v-model="rerankFormBaseUrl" class="form-control" :placeholder="rerankFormProvider === 'custom' ? $t('app.llmBaseUrlCustomPh') : $t('app.llmBaseUrlDefaultPh', { url: currentRerankProvider?.base_url || '' })">
                  <p v-if="rerankFormProvider !== 'custom'" class="action-hint">{{ $t('app.llmBaseUrlHint') }}</p>
                </div>
                <div class="form-group">
                  <label>{{ $t('app.rerankTopN') }}</label>
                  <input v-model="rerankFormTopN" type="number" min="1" max="20" class="form-control" :placeholder="$t('app.rerankTopNPh')">
                </div>

                <p v-if="rerankMsg" class="oc-model-msg" :class="{ ok: rerankMsgOk, err: !rerankMsgOk }">{{ rerankMsg }}</p>

                <div class="llm-wizard-foot">
                  <span class="llm-test-hint">
                    <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><circle cx="12" cy="12" r="10"/><line x1="12" y1="16" x2="12" y2="12"/><line x1="12" y1="8" x2="12.01" y2="8"/></svg>
                    {{ $t('app.llmTestHint') }}
                  </span>
                  <div class="llm-wizard-btns">
                    <button class="btn" type="button" :disabled="rerankTesting" @click="testRerankSetting">{{ rerankTesting ? $t('common.processing') : $t('app.llmTest') }}</button>
                    <button class="btn btn-primary" type="button" :disabled="rerankSaving" @click="saveRerankSetting">{{ rerankSaving ? $t('common.processing') : $t('app.llmSave') }}</button>
                  </div>
                </div>
              </div>
            </div>

            <!-- 弹窗：嵌入模型配置（文本/多模态共用，新增/编辑统一入口） -->
            <div v-if="embedWizardOpen" class="modal-overlay" @click.self="cancelEmbedWizard">
              <div class="modal-card llm-form-modal">
                <div class="llm-modal-head">
                  <button class="llm-modal-back" @click="backEmbedToGrid" :aria-label="$t('common.back')">‹</button>
                  <h3>{{ embedWizardKind === 'vl' ? $t('app.embedVLTitle') : $t('app.embedTextTitle') }}</h3>
                  <button class="llm-modal-close" @click="cancelEmbedWizard" :aria-label="$t('common.close')">×</button>
                </div>
                <div class="form-group">
                  <label><span class="llm-req">*</span>{{ $t('app.llmProvider') }}</label>
                  <select v-model="embedFormProvider" class="form-control" @change="onEmbedProviderChange">
                    <option v-for="p in embeddingProviders" :key="p.id" :value="p.id">{{ p.name }}</option>
                  </select>
                </div>
                <div class="form-group">
                  <label><span class="llm-req">*</span>{{ embedWizardKind === 'vl' ? $t('app.embedVLTitle') : $t('app.embedTextTitle') }}</label>
                  <select v-if="embedModels.length > 0" v-model="embedFormModel" class="form-control">
                    <option v-for="m in embedModelOptions" :key="m" :value="m">{{ m }}</option>
                  </select>
                  <input v-else v-model="embedFormModel" class="form-control" :placeholder="$t('app.llmModelHintAny')">
                </div>
                <div class="form-group">
                  <label>{{ $t('app.llmKeyLabel') }}<a v-if="settingKeyUrl(embedFormProvider)" class="llm-get-key" href="#" @click.prevent="openSettingKeyUrl(embedFormProvider)">{{ $t('app.llmGetKey') }}</a></label>
                  <input v-model="embedFormApiKey" type="password" class="form-control" :placeholder="currentEmbedItem?.configured && currentEmbedItem.provider === embedFormProvider ? $t('app.llmKeyKeepPh') : $t('app.llmKeyPh')" autocomplete="new-password">
                  <p class="action-hint">{{ $t('app.llmKeyHintSub') }}</p>
                </div>
                <div class="form-group">
                  <label>{{ $t('app.llmBaseUrl') }}</label>
                  <input v-model="embedFormBaseUrl" class="form-control" :placeholder="embedFormProvider === 'custom' ? $t('app.llmBaseUrlCustomPh') : $t('app.llmBaseUrlDefaultPh', { url: currentEmbedProvider?.base_url || '' })">
                  <p v-if="embedFormProvider !== 'custom'" class="action-hint">{{ $t('app.llmBaseUrlHint') }}</p>
                </div>

                <p v-if="embedMsg" class="oc-model-msg" :class="{ ok: embedMsgOk, err: !embedMsgOk }">{{ embedMsg }}</p>

                <div class="llm-wizard-foot">
                  <span class="llm-test-hint">
                    <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><circle cx="12" cy="12" r="10"/><line x1="12" y1="16" x2="12" y2="12"/><line x1="12" y1="8" x2="12.01" y2="8"/></svg>
                    {{ $t('app.llmTestHint') }}
                  </span>
                  <div class="llm-wizard-btns">
                    <button class="btn" type="button" :disabled="embedTesting" @click="testEmbeddingSetting()">{{ embedTesting ? $t('common.processing') : $t('app.llmTest') }}</button>
                    <button class="btn btn-primary" type="button" :disabled="embedSaving" @click="saveEmbeddingSetting">{{ embedSaving ? $t('common.processing') : $t('app.llmSave') }}</button>
                  </div>
                </div>
              </div>
            </div>
  </div>
</template>
<style>
/* 大模型配置列表（设置页多模型管理） */
.llm-list-head {
  display: flex;
  justify-content: flex-end;
  margin-bottom: 8px;
}

.llm-page-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 4px;
}

.llm-page-head h2 {
  margin: 0;
}

/* 大模型页分组小标题：对话/推理、视觉/OCR、基础向量三区块 */
.llm-group-head {
  margin: 26px 0 2px;
  padding-top: 16px;
  border-top: 1px solid var(--border-primary);
  font-size: 15px;
  font-weight: 600;
  color: var(--text-primary);
}

.llm-group-head:first-of-type {
  margin-top: 12px;
  padding-top: 0;
  border-top: none;
}

.llm-group-sub {
  margin-bottom: 10px;
}

/* 智能选择最优模型开关 */
.llm-auto-best {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  margin: 10px 0 4px;
  padding: 10px 12px;
  border: 1px solid var(--border-color);
  border-radius: 10px;
  background: var(--bg-secondary);
  cursor: pointer;
}

.llm-auto-best input[type='checkbox'] {
  margin-top: 2px;
  width: 15px;
  height: 15px;
  accent-color: var(--primary-color);
  cursor: pointer;
  flex-shrink: 0;
}

.llm-auto-best-text {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.llm-auto-best-title {
  font-size: 13px;
  font-weight: 600;
  color: var(--text-primary);
}

.llm-auto-best-hint {
  font-size: 12px;
  line-height: 1.5;
  color: var(--text-muted);
}

.llm-empty {
  padding: 48px 16px;
  border: 1px dashed var(--border-color);
  border-radius: 10px;
  text-align: center;
  margin-top: 12px;
}

.llm-empty-icon {
  color: var(--text-muted);
  opacity: 0.6;
  margin-bottom: 10px;
}

.llm-privacy {
  margin-top: 16px;
}

.llm-empty-title {
  margin: 0;
  font-size: 13px;
  color: var(--text-muted);
}

.llm-item {
  border: 1px solid var(--border-color);
  border-radius: 10px;
  background: var(--bg-secondary);
  transition: border-color 0.15s, box-shadow 0.15s;
}

.llm-item + .llm-item {
  margin-top: 10px;
}

.llm-item:hover {
  border-color: var(--primary-color);
}

.llm-item--default {
  border-left: 3px solid var(--primary-color);
}

.llm-item-main {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 12px 14px;
}

.llm-item-icon {
  width: 36px;
  height: 36px;
  border-radius: 9px;
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 15px;
  font-weight: 700;
  color: #fff;
  flex-shrink: 0;
}

.llm-item-info {
  flex: 1;
  min-width: 0;
}

.llm-item-name {
  font-size: 13px;
  font-weight: 600;
  color: var(--text-primary);
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.llm-default-tag {
  font-size: 11px;
  font-weight: 500;
  padding: 1px 8px;
  border-radius: 999px;
  color: var(--primary-color);
  border: 1px solid var(--primary-color);
  background: var(--primary-light);
  flex-shrink: 0;
}

.llm-tag--plain {
  color: var(--text-secondary);
  border-color: var(--border-accent);
  background: transparent;
}

.rerank-enable-row {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.rerank-enable-label {
  display: flex;
  align-items: center;
  gap: 8px;
  font-weight: 500;
  cursor: pointer;
}

.rerank-enable-label input[type='checkbox'] {
  width: 15px;
  height: 15px;
  cursor: pointer;
}

.llm-item-chips {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-top: 5px;
  flex-wrap: wrap;
}

.llm-chip {
  font-size: 11px;
  line-height: 1;
  padding: 4px 8px;
  border-radius: 999px;
  background: var(--bg-primary);
  border: 1px solid var(--border-color);
  color: var(--text-secondary);
  max-width: 260px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.llm-chip--mono {
  font-family: Consolas, 'Courier New', monospace;
}

.llm-chip--key {
  font-family: Consolas, 'Courier New', monospace;
  color: var(--text-muted);
}

.llm-item-actions {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}

.llm-icon-btn {
  width: 30px;
  height: 30px;
  border: none;
  border-radius: 7px;
  background: transparent;
  color: var(--text-muted);
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  transition: color 0.15s, background 0.15s;
}

.llm-icon-btn:hover:not(:disabled) {
  color: var(--primary-color);
  background: var(--primary-light);
}

.llm-icon-btn:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}

.llm-icon-btn--danger:hover:not(:disabled) {
  color: #e74c3c;
  background: rgba(231, 76, 60, 0.1);
}

/* ===== 大模型添加向导弹窗 ===== */
/* 必须用「.modal-card.llm-add-modal」双类名：全局 .modal-card 的 max-width:420px
   与单类名同优先级，打包后 CSS 顺序变化会让 420px 覆盖掉这里的 800px，
   表现为弹窗被挤成窄长条、服务商列表变单列、选项卡文字换行。 */
.modal-card.llm-add-modal {
  /* 加宽到 800px：服务商网格按 3~4 列自适应排布，常见窗口尺寸下不再需要滚动条 */
  width: 800px;
  max-width: calc(100vw - 48px);
  max-height: min(820px, calc(100vh - 48px));
  display: flex;
  flex-direction: column;
}

.modal-card.llm-form-modal {
  width: 460px;
  max-width: calc(100vw - 48px);
  max-height: min(720px, calc(100vh - 96px));
  display: flex;
  flex-direction: column;
  overflow-y: auto;
}

.llm-modal-head {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 14px;
  flex-shrink: 0;
}

.llm-modal-head h3 {
  margin: 0;
  font-size: 15px;
  font-weight: 600;
  color: var(--text-primary);
  flex: 1;
}

.llm-modal-back {
  width: 26px;
  height: 26px;
  border: none;
  border-radius: 6px;
  background: transparent;
  color: var(--text-secondary);
  font-size: 18px;
  line-height: 1;
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  padding-bottom: 2px;
}

.llm-modal-back:hover {
  background: var(--bg-secondary);
  color: var(--text-primary);
}

.llm-modal-close {
  width: 26px;
  height: 26px;
  border: none;
  border-radius: 6px;
  background: transparent;
  color: var(--text-muted);
  font-size: 18px;
  line-height: 1;
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
}

.llm-modal-close:hover {
  background: var(--bg-secondary);
  color: var(--text-primary);
}

/* 类型选项卡：5 个 tab（对话/OCR/重排/文本嵌入/多模态嵌入）空间不足时自动换行 */
.llm-type-tabs {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 14px;
}
.llm-type-tab {
  flex: 1;
  padding: 8px 12px;
  border-radius: 8px;
  border: 1px solid var(--border-color);
  background: var(--bg-secondary);
  color: var(--text-muted);
  font-size: 13px;
  cursor: pointer;
  transition: all 0.15s ease;
}
.llm-type-tab:hover {
  color: var(--text-primary);
  border-color: var(--primary-color);
}
.llm-type-tab.active {
  background: var(--primary-color);
  border-color: var(--primary-color);
  color: #fff;
}
.llm-type-hint {
  margin: -6px 0 12px;
}

.llm-provider-grid {
  display: grid;
  /* 自适应列数：800px 宽度下可排 3 列，避免服务商列表撑高触发滚动条 */
  grid-template-columns: repeat(auto-fill, minmax(210px, 1fr));
  gap: 10px;
  overflow-y: auto;
  min-height: 0; /* flex 子项默认 min-height:auto，会撑破弹窗高度并挤出外层滚动条 */
  padding-right: 2px;
  padding-bottom: 4px;
}

.llm-provider-row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 10px 12px;
  border: 1px solid var(--border-color);
  border-radius: 8px;
  background: var(--bg-secondary);
  cursor: pointer;
  text-align: left;
  transition: border-color 0.15s, background 0.15s;
}

.llm-provider-row:hover {
  border-color: var(--primary-color);
  background: var(--bg-primary);
}

.llm-provider-row--custom {
  width: 100%;
  margin-bottom: 10px;
  flex: none;
}

.llm-provider-icon {
  width: 28px;
  height: 28px;
  border-radius: 7px;
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 13px;
  font-weight: 700;
  color: #fff;
  flex-shrink: 0;
}

.llm-provider-name {
  flex: 1;
  font-size: 13px;
  font-weight: 500;
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.llm-provider-arrow {
  color: var(--text-muted);
  font-size: 15px;
  flex-shrink: 0;
}

.llm-req {
  color: #e74c3c;
  margin-right: 3px;
}

.llm-key-label {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.llm-key-label label {
  margin-bottom: 0;
}

.llm-get-key {
  font-size: 12px;
  color: var(--primary-color);
  text-decoration: none;
  cursor: pointer;
}

.llm-get-key:hover {
  text-decoration: underline;
}

.llm-key-input {
  position: relative;
  display: flex;
  align-items: center;
}

.llm-key-input .form-control {
  width: 100%;
  padding-right: 38px;
}

.llm-key-eye {
  position: absolute;
  right: 6px;
  width: 28px;
  height: 28px;
  border: none;
  border-radius: 6px;
  background: transparent;
  color: var(--text-muted);
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
}

.llm-key-eye:hover {
  color: var(--text-primary);
  background: var(--bg-secondary);
}

.llm-field-hint {
  margin: 5px 0 0;
  font-size: 12px;
  line-height: 1.5;
  color: var(--text-muted);
}

.llm-model-back-link {
  margin-top: 4px;
  padding: 0;
  border: none;
  background: none;
  color: var(--accent-color, #4f7cff);
  font-size: 12px;
  cursor: pointer;
}

.llm-model-back-link:hover {
  text-decoration: underline;
}

.llm-advanced {
  margin: 4px 0 10px;
  border: 1px solid var(--border-color);
  border-radius: 8px;
  padding: 8px 12px;
  background: var(--bg-secondary);
}

.llm-adv-toggle {
  width: 100%;
  border: none;
  background: transparent;
  font-size: 13px;
  font-weight: 500;
  color: var(--text-primary);
  cursor: pointer;
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 2px 0;
}

.llm-adv-arrow {
  color: var(--text-muted);
  font-size: 14px;
}

.llm-advanced .form-group {
  margin-top: 10px;
}

/* ===== 高级配置新表单（上下文窗口 / 工具轮数 / 图片输入 / 思考模式 / 采样参数） ===== */
.llm-adv-block {
  margin-top: 16px;
}

.llm-adv-title {
  display: flex;
  align-items: center;
  gap: 5px;
  font-size: 13.5px;
  font-weight: 500;
  color: var(--text-primary);
  margin-bottom: 8px;
}

.llm-info-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--text-muted);
  cursor: help;
  border-radius: 50%;
  flex-shrink: 0;
}

.llm-info-icon:hover {
  color: var(--text-secondary);
}

/* 上下文窗口行：输入组 + 右侧快捷档位 */
.llm-ctx-row {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-top: 8px;
}

/* 输入组（框内前缀，与 form-control 风格一致） */
.llm-input-group {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 8px;
  height: 38px;
  padding: 0 12px;
  background: var(--bg-input);
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  transition: border-color var(--transition-speed), box-shadow var(--transition-speed);
}

.llm-input-group:focus-within {
  border-color: var(--primary-color);
  box-shadow: 0 0 0 3px var(--primary-light);
}

.llm-input-addon {
  flex-shrink: 0;
  font-size: 14px;
  color: var(--text-secondary);
  white-space:nowrap;
}

.llm-input-inner {
  flex: 1;
  min-width: 0;
  border: none;
  outline: none;
  background: transparent;
  font-size: 14px;
  color: var(--text-primary);
  padding: 0;
}

.llm-input-inner::placeholder {
  color: var(--text-muted);
}

/* 隐藏数字输入框的步进按钮（设计稿为纯文本输入） */
.llm-input-inner::-webkit-outer-spin-button,
.llm-input-inner::-webkit-inner-spin-button {
  -webkit-appearance: none;
  margin: 0;
}

.llm-input-inner {
  -moz-appearance: textfield;
  appearance: textfield;
}

/* 快捷档位（点击填入对应 Token 数） */
.llm-quick-chips {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: 2px;
}

.llm-chip {
  border: none;
  background: transparent;
  color: var(--text-secondary);
  font-size: 13px;
  line-height: 1.4;
  padding: 3px 6px;
  border-radius: 4px;
  cursor: pointer;
}

.llm-chip:hover {
  color: var(--primary-color);
  background: var(--bg-primary);
}

.llm-chip.active {
  color: var(--primary-color);
  font-weight: 600;
}

/* 自定义单选 */
.llm-radio-row {
  display: flex;
  align-items: center;
  gap: 18px;
  flex-wrap: wrap;
}

.llm-radio {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  cursor: pointer;
  font-size: 13.5px;
  color: var(--text-primary);
}

.llm-radio input {
  position: absolute;
  opacity: 0;
  width: 0;
  height: 0;
}

.llm-radio-dot {
  width: 16px;
  height: 16px;
  border-radius: 50%;
  border: 1.5px solid var(--border-primary);
  background: var(--bg-input);
  position: relative;
  flex-shrink: 0;
  transition: border-color 0.15s;
}

.llm-radio input:checked + .llm-radio-dot {
  border-color: var(--primary-color);
}

.llm-radio input:checked + .llm-radio-dot::after {
  content: '';
  position: absolute;
  inset: 3px;
  border-radius: 50%;
  background: var(--primary-color);
}

.llm-radio input:focus-visible + .llm-radio-dot {
  box-shadow: 0 0 0 3px var(--primary-light);
}

/* 采样参数行 */
.llm-sampling-row {
  margin-top: 8px;
}

/* 沉底保留字段与测试按钮 */
.llm-adv-test {
  margin-top: 10px;
}

.llm-wizard-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-top: 6px;
  flex-shrink: 0;
}

.llm-test-hint {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: 12px;
  color: var(--text-muted);
  line-height: 1.5;
}

.llm-test-hint svg {
  flex-shrink: 0;
}

.llm-wizard-btns {
  display: flex;
  gap: 8px;
  flex-shrink: 0;
}

.oc-model-msg {
  margin: 0;
  font-size: 12px;
  line-height: 1.6;
  white-space: pre-wrap;
  word-break: break-word;
}

.oc-model-msg.ok {
  color: #10a37f;
}

.oc-model-msg.err {
  color: #e74c3c;
}
</style>
