<template>
  <div v-if="visible" class="preview-overlay" @click.self="close">
    <div class="preview-modal">
      <div class="preview-header">
        <div class="preview-title">
          <span class="preview-filename">{{ displayTitle }}</span>
          <span v-if="data" class="preview-meta">
            {{ formatCategory(data.category) }} · {{ formatSize(data.size) }}
          </span>
        </div>
        <div class="preview-actions">
          <button v-if="zoomable" class="preview-action-btn" @click="toggleZoom" :title="zoomed ? $t('preview.zoomOut') : $t('preview.zoomIn')">
            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
              <circle cx="11" cy="11" r="8"/>
              <path v-if="!zoomed" d="M21 21l-4.35-4.35M11 8v6M8 11h6"/>
              <path v-else d="M21 21l-4.35-4.35M8 11h6"/>
            </svg>
          </button>
          <button v-if="filePath" class="preview-action-btn" @click="openFile" :title="$t('preview.openFile')">
            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
              <path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6M15 3h6v6M10 14L21 3"/>
            </svg>
          </button>
          <button v-if="filePath" class="preview-action-btn" @click="openFolder" :title="$t('preview.openFolder')">
            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
              <path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z"/>
            </svg>
          </button>
          <button class="preview-close-btn" @click="close" :title="$t('common.close')">
            <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
              <path d="M18 6L6 18M6 6l12 12" stroke-linecap="round"/>
            </svg>
          </button>
        </div>
      </div>

      <div class="preview-body">
        <div v-if="loading" class="preview-loading">
          <div class="loading-spinner"></div>
          <span>{{ $t('preview.loadingPreview') }}</span>
        </div>

        <div v-else-if="error || !data" class="preview-error">
          <svg width="48" height="48" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.5" opacity="0.4">
            <circle cx="12" cy="12" r="10"/>
            <path d="M12 8v4M12 16h.01"/>
          </svg>
          <div class="preview-error-title">{{ $t('preview.cannotPreview') }}</div>
          <div class="preview-error-msg">{{ error || $t('preview.unsupportedType') }}</div>
        </div>

        <div v-else class="preview-content">
          <div v-if="data.category === 'image'" class="preview-image-container" :class="{ zoomed }" @click="toggleZoom">
            <img
              :src="`data:${data.mime_type};base64,${data.content}`"
              :alt="data.name"
              class="preview-image"
              @error="onImageError"
            />
          </div>

          <div v-else-if="data.category === 'pdf'" class="preview-pdf-container">
            <iframe
              :src="`data:${data.mime_type};base64,${data.content}`"
              class="preview-pdf"
              frameborder="0"
            ></iframe>
          </div>

          <div v-else-if="data.category === 'text'" class="preview-text-container">
            <div class="preview-text-header">
              <span class="text-line-count">{{ $t('preview.textLineCount', { count: data.text_lines }) }}</span>
              <button class="copy-text-btn" @click="copyText">{{ $t('preview.copyContent') }}</button>
            </div>
            <pre class="preview-text-content"><code>{{ data.content }}</code></pre>
          </div>

          <div v-else-if="data.category === 'markdown'" class="preview-markdown-container">
            <div class="preview-text-header">
              <span class="text-line-count">{{ $t('preview.categoryMarkdown') }}</span>
              <button class="copy-text-btn" @click="copyText">{{ $t('preview.copyContent') }}</button>
            </div>
            <div class="preview-markdown" v-html="renderedMarkdown"></div>
          </div>

          <div v-else-if="data.category === 'office'" class="preview-office-container">
            <div class="preview-text-header">
              <span class="office-type-badge">{{ getOfficeTypeLabel(data.mime_type) }}</span>
              <span class="text-line-count">{{ $t('preview.extractedText') }}</span>
              <button class="copy-text-btn" @click="copyText">{{ $t('preview.copyContent') }}</button>
            </div>
            <pre class="preview-text-content office-text"><code>{{ data.content }}</code></pre>
          </div>

          <div v-else-if="data.category === 'mindmap'" class="preview-mindmap-container">
            <MindNode v-if="mindRoot" :node="mindRoot" :depth="0" />
            <div v-else class="preview-error-msg">{{ $t('preview.mindmapParseFailed') }}</div>
          </div>

          <div v-else-if="data.category === 'adobe'" class="preview-adobe-container">
            <div class="preview-text-header">
              <span class="office-type-badge">{{ isAdobePdf ? $t('preview.adobePdfLabel') : $t('preview.psdThumbnail') }}</span>
            </div>
            <div v-if="isAdobePdf" class="preview-pdf-container">
              <iframe
                :src="`data:${data.mime_type};base64,${data.content}`"
                class="preview-pdf"
                frameborder="0"
              ></iframe>
            </div>
            <div v-else class="preview-image-container" :class="{ zoomed }" @click="toggleZoom">
              <img
                :src="`data:${data.mime_type};base64,${data.content}`"
                :alt="data.name"
                class="preview-image"
                @error="onImageError"
              />
            </div>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * PreviewHost - 全应用唯一预览弹层（单例，挂载在 App.vue）。
 *
 * 只消费 usePreview() 的单例状态，不持有任何 props：
 * 搜索文件结果、知识库文档、笔记、AI 引用等所有入口都调用同一个控制器，
 * 因此预览的长相、快捷键、错误提示、操作按钮完全一致。
 */
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import MindNode from './MindNode.vue'
import * as searchService from '../../wailsjs/go/app/SearchService'
import { searchGateway } from '../services/searchGateway'
import { formatSize } from './search/format'
import { renderMarkdownHtml } from '../utils/markdownRender'
import { usePreview } from '../composables/usePreview'

interface MindNodeData {
  title: string
  children?: MindNodeData[]
}

const { t } = useI18n()
const { visible, loading, data, error, title, filePath, close } = usePreview()

const zoomed = ref(false)
const mindRoot = ref<MindNodeData | null>(null)

const displayTitle = computed(() => title.value || data.value?.name || '')
const zoomable = computed(
  () => data.value?.category === 'image' || (data.value?.category === 'adobe' && !isAdobePdf.value)
)
const isAdobePdf = computed(
  () => data.value?.category === 'adobe' && data.value?.mime_type === 'application/pdf'
)
const renderedMarkdown = computed(() =>
  data.value?.category === 'markdown'
    ? renderMarkdownHtml(data.value.content, data.value.media_base_dir || '')
    : ''
)

/** 切换目标时重置交互态；脑图需要额外解析 JSON */
watch(data, (next) => {
  zoomed.value = false
  mindRoot.value = null
  if (next?.category === 'mindmap') {
    try {
      mindRoot.value = JSON.parse(next.content) as MindNodeData
    } catch {
      mindRoot.value = null
    }
  }
})

const toggleZoom = () => {
  zoomed.value = !zoomed.value
}

const onImageError = () => {
  console.error(t('preview.imageLoadFailed'))
}

const openFile = async () => {
  if (!filePath.value) return
  try {
    await searchService.OpenFile(filePath.value)
  } catch (err) {
    console.error('打开文件失败:', err)
  }
}

const openFolder = async () => {
  if (!filePath.value) return
  try {
    await searchService.OpenFolder(filePath.value)
  } catch (err) {
    console.error('打开文件夹失败:', err)
  }
}

const copyText = async () => {
  if (!data.value?.content) return
  try {
    await searchGateway.clipboardSetText(data.value.content)
  } catch (err) {
    console.error('复制失败:', err)
  }
}

const handleKeydown = (e: KeyboardEvent) => {
  if (e.key === 'Escape' && visible.value) {
    close()
  }
}

onMounted(() => {
  document.addEventListener('keydown', handleKeydown)
})

onUnmounted(() => {
  document.removeEventListener('keydown', handleKeydown)
})

const formatCategory = (category: string): string => {
  const map: Record<string, string> = {
    image: t('preview.categoryImage'),
    text: t('preview.categoryText'),
    markdown: t('preview.categoryMarkdown'),
    pdf: t('preview.categoryPdf'),
    office: t('preview.categoryOffice'),
    mindmap: t('preview.categoryMindmap'),
    adobe: t('preview.categoryAdobe')
  }
  return map[category] || category
}

const getOfficeTypeLabel = (mimeType: string): string => {
  if (mimeType.includes('wordprocessingml')) return t('preview.officeWord')
  if (mimeType.includes('spreadsheetml')) return t('preview.officeExcel')
  if (mimeType.includes('presentationml')) return t('preview.officePowerPoint')
  return t('preview.officeDoc')
}
</script>

<style scoped>
.preview-overlay {
  position: fixed;
  top: 0;
  left: 0;
  right: 0;
  bottom: 0;
  background: rgba(0, 0, 0, 0.6);
  z-index: 2000;
  display: flex;
  align-items: center;
  justify-content: center;
  animation: fadeIn 0.2s ease;
}

@keyframes fadeIn {
  from { opacity: 0; }
  to { opacity: 1; }
}

.preview-modal {
  width: 90vw;
  height: 85vh;
  max-width: 1200px;
  background: var(--bg-card);
  border-radius: 12px;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  box-shadow: 0 20px 60px rgba(0, 0, 0, 0.3);
  animation: slideUp 0.25s ease;
}

@keyframes slideUp {
  from { transform: translateY(20px); opacity: 0; }
  to { transform: translateY(0); opacity: 1; }
}

.preview-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 14px 20px;
  border-bottom: 1px solid var(--border-primary);
  background: var(--bg-secondary);
  flex-shrink: 0;
}

.preview-title {
  display: flex;
  align-items: center;
  gap: 12px;
  min-width: 0;
  flex: 1;
}

.preview-filename {
  font-size: 15px;
  font-weight: 600;
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.preview-meta {
  font-size: 12px;
  color: var(--text-muted);
  white-space: nowrap;
  flex-shrink: 0;
}

.preview-actions {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}

.preview-action-btn {
  width: 32px;
  height: 32px;
  display: flex;
  align-items: center;
  justify-content: center;
  background: transparent;
  border: none;
  border-radius: 6px;
  color: var(--text-secondary);
  cursor: pointer;
  transition: all 0.2s ease;
}

.preview-action-btn:hover {
  background: var(--primary-light);
  color: var(--primary-color);
}

.preview-close-btn {
  width: 32px;
  height: 32px;
  display: flex;
  align-items: center;
  justify-content: center;
  background: transparent;
  border: none;
  border-radius: 6px;
  color: var(--text-secondary);
  cursor: pointer;
  transition: all 0.2s ease;
  margin-left: 4px;
}

.preview-close-btn:hover {
  background: rgba(255, 77, 79, 0.1);
  color: #ff4d4f;
}

.preview-body {
  flex: 1;
  overflow: hidden;
  display: flex;
  align-items: center;
  justify-content: center;
}

.preview-loading {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 16px;
  color: var(--text-muted);
  font-size: 14px;
}

.loading-spinner {
  width: 36px;
  height: 36px;
  border: 3px solid var(--border-primary);
  border-top-color: var(--primary-color);
  border-radius: 50%;
  animation: spin 0.8s linear infinite;
}

@keyframes spin {
  to { transform: rotate(360deg); }
}

.preview-error {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 12px;
  color: var(--text-muted);
  padding: 40px;
}

.preview-error-title {
  font-size: 18px;
  font-weight: 600;
  color: var(--text-secondary);
}

.preview-error-msg {
  font-size: 14px;
  color: var(--text-muted);
  text-align: center;
  max-width: 400px;
  line-height: 1.6;
}

.preview-content {
  width: 100%;
  height: 100%;
  display: flex;
  flex-direction: column;
}

.preview-image-container {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 20px;
  overflow: auto;
  cursor: zoom-in;
  background: var(--bg-secondary);
}

.preview-image-container.zoomed {
  cursor: zoom-out;
  padding: 0;
}

.preview-image {
  max-width: 100%;
  max-height: 100%;
  object-fit: contain;
  border-radius: 4px;
  transition: transform 0.3s ease;
}

.preview-image-container.zoomed .preview-image {
  max-width: none;
  max-height: none;
  width: auto;
  height: auto;
}

.preview-pdf-container {
  flex: 1;
  display: flex;
  overflow: hidden;
}

.preview-pdf {
  width: 100%;
  height: 100%;
  border: none;
}

.preview-text-container,
.preview-office-container,
.preview-markdown-container {
  flex: 1;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}

.preview-text-header {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 10px 20px;
  border-bottom: 1px solid var(--border-primary);
  background: var(--bg-secondary);
  flex-shrink: 0;
}

.text-line-count {
  font-size: 12px;
  color: var(--text-muted);
}

.office-type-badge {
  font-size: 11px;
  font-weight: 600;
  padding: 2px 8px;
  border-radius: 10px;
  background: rgba(22, 119, 255, 0.1);
  color: var(--primary-color);
}

.copy-text-btn {
  margin-left: auto;
  padding: 4px 12px;
  background: var(--bg-card);
  border: 1px solid var(--border-primary);
  border-radius: 4px;
  font-size: 12px;
  color: var(--text-secondary);
  cursor: pointer;
  transition: all 0.2s ease;
}

.copy-text-btn:hover {
  border-color: var(--primary-color);
  color: var(--primary-color);
}

.preview-text-content {
  flex: 1;
  overflow: auto;
  padding: 16px 20px;
  margin: 0;
  font-family: 'Consolas', 'Monaco', 'Courier New', monospace;
  font-size: 13px;
  line-height: 1.6;
  color: var(--text-primary);
  background: var(--bg-card);
  white-space: pre-wrap;
  word-break: break-all;
  tab-size: 4;
}

.preview-text-content code {
  font-family: inherit;
}

.office-text {
  background: var(--bg-secondary);
}

.preview-mindmap-container {
  flex: 1;
  overflow: auto;
  padding: 24px;
  background: var(--bg-card);
}

/* ===== Markdown 正文渲染（与知识库查看弹窗同一套渲染，样式在此独立声明） ===== */
.preview-markdown {
  flex: 1;
  overflow: auto;
  padding: 20px 24px;
  line-height: 1.7;
  font-size: 14px;
  color: var(--text-primary);
  background: var(--bg-card);
  word-break: break-word;
}

.preview-markdown h1,
.preview-markdown h2,
.preview-markdown h3,
.preview-markdown h4,
.preview-markdown h5,
.preview-markdown h6 {
  margin: 14px 0 8px;
  line-height: 1.4;
}

.preview-markdown p {
  margin: 8px 0;
}

.preview-markdown ul,
.preview-markdown ol {
  margin: 8px 0;
  padding-left: 22px;
}

.preview-markdown blockquote {
  margin: 8px 0;
  padding: 4px 12px;
  border-left: 3px solid var(--border-primary);
  color: var(--text-secondary);
  background: var(--bg-secondary);
  border-radius: 0 4px 4px 0;
}

.preview-markdown code {
  background: var(--bg-secondary);
  padding: 1px 5px;
  border-radius: 3px;
  font-size: 13px;
}

.preview-markdown pre {
  background: #282c34;
  color: #abb2bf;
  padding: 12px;
  border-radius: 6px;
  overflow-x: auto;
}

.preview-markdown pre code {
  background: none;
  padding: 0;
  color: inherit;
}

.preview-markdown table {
  border-collapse: collapse;
  margin: 8px 0;
}

.preview-markdown th,
.preview-markdown td {
  border: 1px solid var(--border-primary);
  padding: 5px 10px;
}

.preview-markdown a {
  color: var(--primary-color);
}

.preview-markdown img {
  max-width: 100%;
  height: auto;
  border-radius: 6px;
  margin: 6px 0;
}

.preview-markdown video,
.preview-markdown audio {
  max-width: 100%;
  width: 100%;
  margin: 6px 0;
  border-radius: 6px;
}
</style>
