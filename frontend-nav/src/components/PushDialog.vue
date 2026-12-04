<script setup>
import { computed, ref, watch } from 'vue'
import Modal from './Modal.vue'
import { navApi } from '../api'

const props = defineProps({
  show: Boolean,
  categoryId: { type: Number, default: 0 },
  categoryName: { type: String, default: '' }
})
const emit = defineEmits(['close'])

const target = ref('index') // index=主程序索引 / kb=知识库
const scope = ref('all') // all=全部站点 / category=当前分类
const busy = ref(false)
const result = ref('')
const error = ref('')

// 知识库状态
const kbLoading = ref(false)
const kbAvailable = ref(false)
const kbReason = ref('')
const kbMessage = ref('')
const kbs = ref([])
const kbID = ref('')

const hasCategory = computed(() => props.categoryId > 0)
const categoryLabel = computed(() => props.categoryName || '当前分类')
const canSubmit = computed(() => {
  if (busy.value) return false
  if (scope.value === 'category' && !hasCategory.value) return false
  if (target.value === 'kb') return kbAvailable.value && !!kbID.value
  return true
})

function reset() {
  target.value = 'index'
  scope.value = 'all'
  busy.value = false
  result.value = ''
  error.value = ''
  kbLoading.value = false
  kbAvailable.value = false
  kbReason.value = ''
  kbMessage.value = ''
  kbs.value = []
  kbID.value = ''
}

async function loadKBs() {
  kbLoading.value = true
  error.value = ''
  try {
    const check = await navApi.kbPushCheck()
    kbAvailable.value = !!check?.available
    kbReason.value = check?.reason || ''
    kbMessage.value = check?.message || ''
    kbs.value = check?.kbs || []
    if (kbs.value.length > 0) kbID.value = kbs.value[0].id
  } catch (e) {
    kbAvailable.value = false
    kbReason.value = 'unavailable'
    kbMessage.value = e.message || String(e)
  } finally {
    kbLoading.value = false
  }
}

watch(() => props.show, (v) => {
  if (!v) return
  reset()
  if (!hasCategory.value) scope.value = 'all'
})

watch(target, (v) => {
  error.value = ''
  result.value = ''
  if (v === 'kb' && !kbAvailable.value && !kbLoading.value) loadKBs()
})

async function openCreatePage() {
  try {
    await navApi.kbOpenCreatePage()
    emit('close')
  } catch (e) {
    error.value = e.message || String(e)
  }
}

async function submit() {
  if (!canSubmit.value) return
  busy.value = true
  error.value = ''
  result.value = ''
  const catID = scope.value === 'category' ? props.categoryId : 0
  try {
    if (target.value === 'index') {
      const r = await navApi.pushIndex(scope.value, catID)
      result.value = `已推送 ${r?.accepted ?? 0} 个网址到主程序索引，插件关闭后仍可搜索。`
    } else {
      const r = await navApi.pushKB(kbID.value, scope.value, catID)
      let text = `已写入 ${r?.documents ?? 0} 篇文档（${r?.sites ?? 0} 个网址）。`
      if (r?.failed) text += ` ${r.failed} 个分类写入失败：${r.message || '请稍后重试'}`
      result.value = text
    }
  } catch (e) {
    error.value = e.message || String(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Modal :show="show" title="推送到主程序" :width="480" @close="emit('close')">
    <div class="push-dialog">
      <p class="section-label">推送目标</p>
      <div class="options">
        <label class="option" :class="{ active: target === 'index' }">
          <input v-model="target" type="radio" value="index">
          <div>
            <strong>搜索索引</strong>
            <p>写入主程序本地索引，网址导航关闭后主程序仍能搜到这些站点。</p>
          </div>
        </label>
        <label class="option" :class="{ active: target === 'kb' }">
          <input v-model="target" type="radio" value="kb">
          <div>
            <strong>知识库</strong>
            <p>按分类合并写入智能工坊知识库，可供语义检索与问答使用。</p>
          </div>
        </label>
      </div>

      <p class="section-label">推送范围</p>
      <div class="options">
        <label class="option" :class="{ active: scope === 'all' }">
          <input v-model="scope" type="radio" value="all">
          <div>
            <strong>全部站点</strong>
            <p>索引：全量替换主程序旧快照；知识库：覆盖所有分类文档。</p>
          </div>
        </label>
        <label class="option" :class="{ active: scope === 'category', disabled: !hasCategory }">
          <input v-model="scope" type="radio" value="category" :disabled="!hasCategory">
          <div>
            <strong>当前分类（{{ categoryLabel }}）</strong>
            <p v-if="hasCategory">只更新该分类，其余分类保持不变。</p>
            <p v-else>请先在左侧选择一个分类。</p>
          </div>
        </label>
      </div>

      <template v-if="target === 'kb'">
        <p class="section-label">目标知识库</p>
        <p v-if="kbLoading" class="hint">正在读取知识库列表…</p>
        <template v-else-if="!kbAvailable">
          <p class="hint warn">{{ kbMessage || '知识库服务不可用' }}</p>
        </template>
        <template v-else-if="kbReason === 'no_kb'">
          <p class="hint warn">尚未创建知识库，请先在主程序中创建。</p>
          <button class="btn" @click="openCreatePage">前往创建知识库</button>
        </template>
        <select v-else v-model="kbID" class="select">
          <option v-for="kb in kbs" :key="kb.id" :value="kb.id">
            {{ kb.name }}（{{ kb.doc_count }} 篇）
          </option>
        </select>
      </template>

      <p v-if="result" class="result">{{ result }}</p>
      <p v-if="error" class="hint warn">{{ error }}</p>

      <div class="footer">
        <button class="btn" @click="emit('close')">关闭</button>
        <button class="btn primary" :disabled="!canSubmit" @click="submit">
          {{ busy ? '推送中…' : '开始推送' }}
        </button>
      </div>
    </div>
  </Modal>
</template>

<style scoped>
.push-dialog { display: flex; flex-direction: column; gap: 10px; }
.section-label { font-size: 12px; color: var(--text-dim); margin: 4px 0 0; }
.options { display: flex; flex-direction: column; gap: 8px; }
.option {
  display: flex; align-items: flex-start; gap: 10px;
  padding: 10px 12px; border: 1px solid var(--border); border-radius: 8px;
  cursor: pointer; transition: border-color .15s, background .15s;
}
.option:hover { border-color: var(--accent); }
.option.active { border-color: var(--accent); background: rgba(91, 140, 255, .08); }
.option.disabled { opacity: .55; cursor: not-allowed; }
.option input { margin-top: 3px; }
.option strong { font-size: 13px; }
.option p { margin: 4px 0 0; font-size: 12px; color: var(--text-dim); line-height: 1.5; }
.hint { font-size: 12px; color: var(--text-dim); margin: 0; }
.hint.warn { color: #e0a34a; }
.result { font-size: 12px; color: var(--accent); margin: 0; }
.footer { display: flex; justify-content: flex-end; gap: 8px; margin-top: 4px; }
</style>
