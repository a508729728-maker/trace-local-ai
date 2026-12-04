<script setup>
import { computed, ref, watch, onMounted, onBeforeUnmount } from 'vue'
import Modal from './Modal.vue'
import LLMSettingsDialog from './LLMSettingsDialog.vue'
import { navApi } from '../api'

const props = defineProps({ show: Boolean })
const emit = defineEmits(['close', 'imported'])

const mode = ref('domain') // folder=原生文件夹 / domain=域名智能归类 / ai=AI 智能分类
const importing = ref(false)
const validate = ref(false) // 导入前网络校验，剔除无效网址
const result = ref(null)
const progress = ref(null) // {done,total}
const phase = ref('') // check=网址校验 / ai=AI 分类
const llm = ref(null) // NavLLMStatus 结果
const showLLMSettings = ref(false)

async function loadLLMStatus() {
  try {
    llm.value = await navApi.llmStatus()
    // 默认策略：AI 可用时默认 AI，否则域名规则
    if (llm.value?.available) mode.value = 'ai'
  } catch { /* 状态读取失败不阻塞导入 */ }
}

function sourceText(s) {
  if (s === 'ref') return '指定的大模型'
  if (s === 'default') return '设置页默认模型'
  return ''
}

function onAIProgress(p) {
  if (props.show && p && typeof p.done === 'number') {
    phase.value = 'ai'
    progress.value = p
  }
}

// 导入前校验进度（后端复用校验进度事件）
function onCheckProgress(p) {
  if (props.show && validate.value && p && typeof p.done === 'number') {
    phase.value = 'check'
    progress.value = p
  }
}

onMounted(() => {
  window.runtime?.EventsOn?.('nav:ai-progress', onAIProgress)
  window.runtime?.EventsOn?.('nav:check-progress', onCheckProgress)
})
onBeforeUnmount(() => {
  window.runtime?.EventsOff?.('nav:ai-progress')
  window.runtime?.EventsOff?.('nav:check-progress')
})

watch(() => props.show, (v) => {
  if (v) {
    result.value = null
    progress.value = null
    phase.value = ''
    loadLLMStatus()
  }
})

async function pickAndImport() {
  importing.value = true
  result.value = null
  progress.value = null
  phase.value = ''
  try {
    // path 传空 → 后端弹系统文件选择框；用户取消返回 null
    result.value = await navApi.importBookmarks('', mode.value, validate.value)
    if (result.value) {
      emit('imported', result.value)
    }
  } catch (e) {
    alert(e.message || String(e))
  } finally {
    importing.value = false
  }
}

// 导入按钮文案：随阶段（网址校验 / AI 分类）与进度变化
const importBtnText = computed(() => {
  if (!importing.value) return '选择文件并导入'
  if (!progress.value) return '处理中…'
  const label = phase.value === 'check' ? '校验中' : 'AI 分类中'
  return `${label} ${progress.value.done}/${progress.value.total}…`
})
</script>

<template>
  <Modal title="导入浏览器书签" :width="460" :show="show" @close="emit('close')">
    <div class="form">
      <p class="tip">
        先在浏览器中导出书签为 HTML 文件（如 Chrome：书签管理器 → ⋮ → 导出书签），
        再点击下方按钮选择文件导入。
      </p>
      <div class="field">
        <label>分类方式</label>
        <label class="radio">
          <input v-model="mode" type="radio" value="ai">
          <span>
            <b>AI 智能分类</b>：由大模型理解网址标题与用途自动归类
            <template v-if="llm">
              <em v-if="llm.available" class="src ok">当前使用：{{ sourceText(llm.source) }}（{{ llm.model }}）</em>
              <em v-else class="src warn">尚未配置大模型，将回退为域名规则</em>
            </template>
          </span>
        </label>
        <label class="radio">
          <input v-model="mode" type="radio" value="domain">
          <span><b>域名智能归类</b>：按内置域名规则表自动分类（代码托管、搜索引擎等），未识别的归入"未分类"</span>
        </label>
        <label class="radio">
          <input v-model="mode" type="radio" value="folder">
          <span><b>书签原生文件夹</b>：按导出时的文件夹结构归类</span>
        </label>
      </div>
      <label class="switch">
        <input v-model="validate" type="checkbox" :disabled="importing">
        <span>
          <b>导入前校验网址</b>：逐个访问网址，剔除无法访问的无效链接
          <em class="src dim">（需联网，数量多时较慢；反爬拦截的站点不会被误删）</em>
        </span>
      </label>
      <div class="foot">
        <button class="btn link" @click="showLLMSettings = true">大模型设置</button>
        <span class="spacer"></span>
        <button class="btn" @click="emit('close')">{{ result ? '完成' : '取消' }}</button>
        <button class="btn primary" :disabled="importing" @click="pickAndImport">
          {{ importBtnText }}
        </button>
      </div>
      <p v-if="result" class="result ok">
        导入完成：新增 {{ result.imported }} 个网址（重复网址自动合并）
        <template v-if="result.skipped_invalid">，剔除无效网址 {{ result.skipped_invalid }} 个</template>
        <template v-if="result.classify === 'ai'">
          ，AI 分类来源：{{ sourceText(result.ai_source) }}
          <em v-if="result.ai_fallback">（部分条目按域名规则兜底）</em>
        </template>
        <template v-else-if="mode === 'ai'">，大模型不可用，已按域名规则分类</template>
      </p>
    </div>
    <LLMSettingsDialog :show="showLLMSettings" @close="showLLMSettings = false" @saved="loadLLMStatus" />
  </Modal>
</template>

<style scoped>
.form { display: flex; flex-direction: column; gap: 12px; }
.tip { color: var(--text-dim); font-size: 12px; line-height: 1.6; }
.radio {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 8px 10px;
  border: 1px solid var(--border);
  border-radius: var(--radius);
  cursor: pointer;
}
.radio:has(input:checked) { border-color: var(--accent); background: rgba(91, 140, 255, .08); }
.radio span { line-height: 1.5; }
.src { display: block; font-size: 11px; font-style: normal; margin-top: 2px; }
.src.ok { color: #46c07a; }
.src.warn { color: #e0a34a; }
.src.dim { color: var(--text-dim); }
.switch {
  display: flex; align-items: flex-start; gap: 8px;
  font-size: 13px; cursor: pointer;
  padding: 8px 10px; border: 1px solid var(--border); border-radius: var(--radius);
}
.switch:has(input:checked) { border-color: var(--accent); background: rgba(91, 140, 255, .08); }
.switch input { margin-top: 2px; flex: none; }
.foot { display: flex; align-items: center; gap: 8px; }
.spacer { flex: 1; }
.btn.link {
  background: none;
  border: none;
  color: var(--accent);
  cursor: pointer;
  padding: 6px 4px;
  font-size: 12px;
}
.btn.link:hover { text-decoration: underline; }
.result { font-size: 12px; }
.result.ok { color: #46c07a; }
.result em { font-style: normal; color: var(--text-dim); }
</style>
