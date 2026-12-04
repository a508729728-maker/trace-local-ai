<template>
  <div class="media-card-grid">
    <div v-if="degraded" class="mcg-notice">
      {{ degradedLabel }}
      <span v-if="info" class="mcg-notice-detail">（{{ info }}）</span>
    </div>

    <div v-if="loading && !items.length" class="mcg-loading">
      <span class="mcg-spinner"></span>{{ loadingLabel }}
    </div>

    <div v-else-if="!items.length" class="mcg-empty">{{ emptyLabel }}</div>

    <div v-else class="mcg-grid">
      <article
        v-for="card in items"
        :key="card.id"
        class="mcg-card"
        :title="card.path"
        @click="emit('open', card)"
        @contextmenu.prevent="emit('context-menu', $event, card)"
      >
        <div class="mcg-thumb">
          <img
            v-if="previewSrc(card) && !failed.has(card.id)"
            :src="previewSrc(card)"
            :alt="card.name"
            loading="lazy"
            class="mcg-image"
            @error="markFailed(card.id)"
          />
          <div v-else class="mcg-fallback">{{ typeLabel(card.media_type) }}</div>
          <span v-if="card.match === 'semantic' || card.match === 'hybrid'" class="mcg-badge">{{ $t('search.semanticBadge') }}</span>
          <span v-if="card.vectorized" class="mcg-badge mcg-badge-ai">AI</span>
        </div>
        <div class="mcg-meta">
          <div class="mcg-name">{{ card.name }}</div>
          <div class="mcg-sub">{{ subtitle(card) }}</div>
        </div>
      </article>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * MediaCardGrid - 主程序媒体检索结果卡片网格（哑组件）。
 *
 * 预览地址复用主程序 AssetServer 的 /localmedia/<base64url(路径)> 通道
 * （与 holomedia.vue 同一拼法）：插件/主程序页面 origin 均为 http://wails.localhost/，
 * Chromium 禁止其加载 file:// 资源；该通道流式提供本地文件并支持 Range。
 *
 * 卡片只依赖 path/name/media_type/rank 即可渲染；thumb_path、尺寸、拍摄时间、
 * 大小均为可选增强，缺失时自动降级（原图预览 / 类型占位 / 空副标题）。
 */
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { localMediaUrl } from '../../utils/mediaUrl'
import type { MediaCard } from '../../services/searchGateway'

const { t } = useI18n()

const props = withDefaults(
  defineProps<{
    items: MediaCard[]
    /** 依赖不可用/超时（卡片仍可用，仅顶部提示） */
    degraded?: boolean
    /** 降级原因（来自后端 info） */
    info?: string
    loading?: boolean
    emptyText?: string
    degradedText?: string
  }>(),
  {
    degraded: false,
    info: '',
    loading: false,
    emptyText: '',
    degradedText: ''
  }
)

const emit = defineEmits<{
  (e: 'open', card: MediaCard): void
  /** 右键菜单：与文件结果共用同一套菜单与标签入口 */
  (e: 'context-menu', event: MouseEvent, card: MediaCard): void
}>()

const emptyLabel = computed(() => props.emptyText || t('search.mediaEmpty'))
const degradedLabel = computed(() => props.degradedText || t('search.mediaDegraded'))
const loadingLabel = computed(() => t('search.mediaLoading'))

const failed = ref<Set<string>>(new Set())

function markFailed(id: string) {
  const next = new Set(failed.value)
  next.add(id)
  failed.value = next
}

/**
 * 本地媒体流式 URL（base64url 编码绝对路径，支持 Range 与缓存版本号）。
 * 复用 utils/mediaUrl 的 localMediaUrl，与知识库预览 / AI 回复内嵌媒体同一拼法。
 */
function previewSrc(card: MediaCard): string {
  const path = card.thumb_path || card.path
  if (!path) return ''
  const url = localMediaUrl(path)
  return card.modified_time ? `${url}?v=${card.modified_time}` : url
}

function typeLabel(mediaType: string): string {
  if (mediaType === 'image') return t('search.mediaTypeImage')
  if (mediaType === 'video') return t('search.mediaTypeVideo')
  if (mediaType === 'audio') return t('search.mediaTypeAudio')
  return t('search.mediaTypeOther')
}

function formatSize(size: number): string {
  if (!size) return ''
  if (size < 1024) return `${size} B`
  if (size < 1024 * 1024) return `${(size / 1024).toFixed(1)} KB`
  if (size < 1024 * 1024 * 1024) return `${(size / (1024 * 1024)).toFixed(1)} MB`
  return `${(size / (1024 * 1024 * 1024)).toFixed(2)} GB`
}

function formatDate(ms: number): string {
  if (!ms) return ''
  const d = new Date(ms)
  if (Number.isNaN(d.getTime())) return ''
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

function subtitle(card: MediaCard): string {
  const parts: string[] = []
  const width = card.width ?? 0
  const height = card.height ?? 0
  if (width > 0 && height > 0) parts.push(`${width}×${height}`)
  else parts.push(typeLabel(card.media_type))
  const size = formatSize(card.size)
  if (size) parts.push(size)
  const date = formatDate(card.taken_at ? card.taken_at * 1000 : card.modified_time)
  if (date) parts.push(date)
  return parts.join(' · ')
}
</script>

<style scoped>
.media-card-grid {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.mcg-notice {
  padding: 8px 12px;
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  background: var(--bg-secondary);
  color: var(--text-secondary);
  font-size: 13px;
}

.mcg-notice-detail {
  color: var(--text-muted);
}

.mcg-empty {
  padding: 32px 0;
  text-align: center;
  color: var(--text-muted);
  font-size: 14px;
}

.mcg-loading {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 10px;
  padding: 28px 0;
  color: var(--text-muted);
  font-size: 13px;
}

.mcg-spinner {
  width: 16px;
  height: 16px;
  border: 2px solid var(--border-primary);
  border-top-color: var(--primary-color);
  border-radius: 50%;
  animation: mcg-spin 0.9s linear infinite;
}

@keyframes mcg-spin {
  to { transform: rotate(360deg); }
}

.mcg-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(180px, 1fr));
  gap: 12px;
}

.mcg-card {
  background: var(--bg-card);
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  overflow: hidden;
  cursor: pointer;
  transition: border-color 0.2s ease, box-shadow 0.2s ease, transform 0.2s ease;
}

.mcg-card:hover {
  border-color: var(--primary-color);
  box-shadow: 0 2px 8px rgba(22, 119, 255, 0.15);
  transform: translateY(-2px);
}

.mcg-thumb {
  position: relative;
  height: 130px;
  background: var(--bg-secondary);
}

.mcg-image {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
}

.mcg-fallback {
  width: 100%;
  height: 100%;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--text-muted);
  font-size: 13px;
  letter-spacing: 1px;
}

.mcg-badge {
  position: absolute;
  top: 6px;
  right: 6px;
  padding: 1px 6px;
  border-radius: 8px;
  background: rgba(0, 0, 0, 0.55);
  color: #fff;
  font-size: 11px;
  line-height: 16px;
}

.mcg-badge-ai {
  right: auto;
  left: 6px;
  background: var(--primary-color);
}

.mcg-meta {
  padding: 10px 12px;
}

.mcg-name {
  font-size: 14px;
  font-weight: 600;
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.mcg-sub {
  margin-top: 4px;
  font-size: 12px;
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
