<template>
  <Teleport to="body">
    <div v-if="open" class="tag-mask" @click.self="close">
      <div class="tag-dialog" role="dialog" aria-modal="true">
        <header class="tag-head">
          <div>
            <div class="tag-title">{{ t('search.tagsTitle') }}</div>
            <div class="tag-file" :title="path">{{ name || path }}</div>
          </div>
          <button class="tag-close" :aria-label="t('search.tagsCancel')" @click="close">×</button>
        </header>

        <div class="tag-body">
          <div v-if="loading" class="tag-hint">{{ t('search.tagsLoading') }}</div>
          <template v-else>
            <div class="tag-chips">
              <span
                v-for="tag in tags"
                :key="tag.label"
                class="tag-chip"
                :class="{ 'tag-chip-manual': tag.source === 'manual' }"
              >
                <span class="tag-text">{{ tag.label }}</span>
                <span class="tag-source">{{ tag.source === 'manual' ? t('search.tagSourceManual') : t('search.tagSourceAI') }}</span>
                <button class="tag-remove" :title="t('search.tagsRemove')" @click="remove(tag.label)">×</button>
              </span>
              <span v-if="!tags.length" class="tag-hint">{{ t('search.tagsEmpty') }}</span>
            </div>

            <div class="tag-input-row">
              <input
                v-model="input"
                class="tag-input"
                :placeholder="t('search.tagsPlaceholder')"
                maxlength="24"
                @keydown.enter.prevent="add"
              />
              <button class="tag-add" :disabled="!input.trim()" @click="add">{{ t('search.tagsAdd') }}</button>
            </div>

            <div v-if="error" class="tag-error">{{ error }}</div>
          </template>
        </div>

        <footer class="tag-foot">
          <button class="tag-btn" @click="close">{{ t('search.tagsCancel') }}</button>
          <button class="tag-btn tag-btn-primary" :disabled="saving || loading" @click="save">
            {{ saving ? t('search.tagsSaving') : t('search.tagsSave') }}
          </button>
        </footer>
      </div>
    </div>
  </Teleport>
</template>

<script setup lang="ts">
/**
 * TagEditDialog - 文件标签编辑弹窗（右键「编辑标签」入口）。
 *
 * 标签默认不在列表/卡片展示，仅在此弹窗中查看与增删；保存走 vector.tags_set，
 * 提交的列表即最终可见标签（manual 档优先，AI 重跑不覆盖）。
 */
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

interface TagItem {
  label: string
  source: 'ai' | 'manual' | string
}

const props = defineProps<{
  open: boolean
  path: string
  name: string
}>()

const emit = defineEmits<{
  (e: 'close'): void
}>()

const { t } = useI18n()

const tags = ref<TagItem[]>([])
const input = ref('')
const loading = ref(false)
const saving = ref(false)
const error = ref('')

/** TriggerHook 动态导入：插件未安装时不阻塞主包 */
async function callHook(hook: string, payload: Record<string, unknown>): Promise<any> {
  const { TriggerHook } = await import('../../../wailsjs/go/app/PluginService')
  const raw = await TriggerHook('vector', hook, JSON.stringify(payload))
  return raw ? JSON.parse(raw) : {}
}

async function load() {
  if (!props.path) return
  loading.value = true
  error.value = ''
  tags.value = []
  input.value = ''
  try {
    const res = await callHook('vector.tags_get', { file_id: props.path })
    const list: TagItem[] = (res?.tags?.[props.path] || []).map((item: any) => ({
      label: String(item.label || ''),
      source: String(item.source || 'ai'),
    }))
    tags.value = list.filter(item => item.label)
  } catch (err) {
    console.error('加载标签失败:', err)
    error.value = t('search.tagsLoadFailed')
  } finally {
    loading.value = false
  }
}

function add() {
  const label = input.value.trim().replace(/\s+/g, ' ')
  if (!label) return
  if (!tags.value.some(item => item.label === label)) {
    tags.value.push({ label, source: 'manual' })
  }
  input.value = ''
}

function remove(label: string) {
  tags.value = tags.value.filter(item => item.label !== label)
}

async function save() {
  if (!props.path || saving.value) return
  saving.value = true
  error.value = ''
  try {
    const res = await callHook('vector.tags_set', {
      file_id: props.path,
      tags: tags.value.map(item => item.label),
    })
    const list: TagItem[] = (res?.tags || []).map((item: any) => ({
      label: String(item.label || ''),
      source: String(item.source || 'manual'),
    }))
    tags.value = list.filter(item => item.label)
    emit('close')
  } catch (err) {
    console.error('保存标签失败:', err)
    error.value = t('search.tagsSaveFailed')
  } finally {
    saving.value = false
  }
}

function close() {
  if (!saving.value) emit('close')
}

watch(
  () => props.open,
  val => {
    if (val) void load()
  }
)
</script>

<style scoped>
.tag-mask {
  position: fixed;
  inset: 0;
  z-index: 3000;
  display: flex;
  align-items: center;
  justify-content: center;
  background: rgba(0, 0, 0, 0.45);
}

.tag-dialog {
  width: 420px;
  max-width: calc(100vw - 48px);
  background: var(--bg-card);
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  box-shadow: 0 12px 32px rgba(0, 0, 0, 0.25);
  display: flex;
  flex-direction: column;
}

.tag-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  padding: 16px 18px 10px;
}

.tag-title {
  font-size: 15px;
  font-weight: 600;
  color: var(--text-primary);
}

.tag-file {
  margin-top: 4px;
  font-size: 12px;
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 330px;
}

.tag-close {
  border: none;
  background: transparent;
  color: var(--text-muted);
  font-size: 20px;
  line-height: 1;
  cursor: pointer;
  padding: 0 2px;
}

.tag-close:hover {
  color: var(--text-primary);
}

.tag-body {
  padding: 0 18px 8px;
}

.tag-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  min-height: 32px;
  margin-bottom: 12px;
}

.tag-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 3px 8px;
  border-radius: 12px;
  background: var(--bg-secondary);
  border: 1px solid var(--border-primary);
  font-size: 12px;
  color: var(--text-primary);
}

.tag-chip-manual {
  border-color: var(--primary-color);
}

.tag-source {
  font-size: 10px;
  color: var(--text-muted);
}

.tag-remove {
  border: none;
  background: transparent;
  color: var(--text-muted);
  cursor: pointer;
  font-size: 14px;
  line-height: 1;
  padding: 0;
}

.tag-remove:hover {
  color: var(--danger-color, #e74c3c);
}

.tag-input-row {
  display: flex;
  gap: 8px;
}

.tag-input {
  flex: 1;
  height: 32px;
  padding: 0 10px;
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  background: var(--bg-secondary);
  color: var(--text-primary);
  font-size: 13px;
  outline: none;
}

.tag-input:focus {
  border-color: var(--primary-color);
}

.tag-add {
  height: 32px;
  padding: 0 14px;
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  background: var(--bg-secondary);
  color: var(--text-primary);
  font-size: 13px;
  cursor: pointer;
}

.tag-add:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.tag-hint {
  font-size: 12px;
  color: var(--text-muted);
}

.tag-error {
  margin-top: 10px;
  font-size: 12px;
  color: var(--danger-color, #e74c3c);
}

.tag-foot {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  padding: 12px 18px 16px;
}

.tag-btn {
  height: 32px;
  padding: 0 16px;
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  background: var(--bg-secondary);
  color: var(--text-primary);
  font-size: 13px;
  cursor: pointer;
}

.tag-btn-primary {
  border-color: var(--primary-color);
  background: var(--primary-color);
  color: #fff;
}

.tag-btn-primary:disabled {
  opacity: 0.6;
  cursor: not-allowed;
}
</style>
