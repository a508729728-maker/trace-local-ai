<script setup>
import { computed, onMounted, ref } from 'vue'
import { navApi } from '../api'

const emit = defineEmits(['saved'])

const llmOptions = ref([]) // 主程序设置页「大模型」已配置的选项列表
const llmId = ref('') // 空 = 跟随设置页默认模型
const status = ref(null) // 当前生效状态 {available, source, model, llm_id}
const testing = ref(false)
const testResult = ref(null) // {ok, model, latency_ms, error}
const saving = ref(false)

const sourceText = computed(() => {
  if (!status.value?.available) return ''
  return status.value.source === 'ref' ? '指定的大模型' : '设置页默认模型'
})

async function load() {
  testResult.value = null
  try {
    const [opts, st] = await Promise.all([navApi.llmOptions(), navApi.llmStatus()])
    llmOptions.value = opts || []
    status.value = st
    llmId.value = st?.llm_id || ''
  } catch {
    status.value = null
  }
}

onMounted(load)

// 测试当前生效配置（修改选择后需先保存再测试）
async function testConn() {
  testing.value = true
  testResult.value = null
  try {
    testResult.value = await navApi.llmTest()
  } catch (e) {
    testResult.value = { ok: false, error: e.message || String(e) }
  } finally {
    testing.value = false
  }
}

async function save() {
  saving.value = true
  try {
    await navApi.llmSave(llmId.value)
    status.value = await navApi.llmStatus()
    emit('saved')
  } catch (e) {
    alert(e.message || String(e))
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <div class="form">
    <p class="tip">
      AI 智能分类复用主程序「设置 → 大模型」中已配置的模型，API Key 统一在设置页维护，此处无需填写。
    </p>
    <p v-if="status" class="current">
      当前生效：
      <b v-if="status.available">{{ sourceText }}（{{ status.model }}）</b>
      <b v-else class="warn">未配置，AI 分类将回退为域名规则</b>
    </p>
    <div class="field">
      <label>选择大模型</label>
      <select v-model="llmId">
        <option value="">跟随设置页默认模型</option>
        <option v-for="opt in llmOptions" :key="opt.id" :value="opt.id">
          {{ opt.name }}（{{ opt.model }}）
        </option>
      </select>
      <p v-if="llmOptions.length === 0" class="hint warn">
        尚未在主程序「设置 → 大模型」中添加配置，请先前往设置页添加。
      </p>
    </div>
    <p v-if="testResult" :class="['test', testResult.ok ? 'ok' : 'err']">
      {{ testResult.ok ? `连通正常（${testResult.model}，${testResult.latency_ms}ms）` : `连通失败：${testResult.error}` }}
    </p>
    <div class="foot">
      <button class="btn" :disabled="testing || !status?.available" @click="testConn">
        {{ testing ? '测试中…' : '测试连通' }}
      </button>
      <span class="spacer"></span>
      <button class="btn primary" :disabled="saving" @click="save">{{ saving ? '保存中…' : '保存' }}</button>
    </div>
  </div>
</template>

<style scoped>
.form { display: flex; flex-direction: column; gap: 12px; }
.tip { color: var(--text-dim); font-size: 12px; line-height: 1.6; }
.current { font-size: 12px; }
.current b { color: #46c07a; }
.current .warn { color: #e0a34a; }
.field { display: flex; flex-direction: column; gap: 4px; }
.field label { font-size: 12px; color: var(--text-dim); }
.field select {
  background: var(--bg);
  border: 1px solid var(--border);
  border-radius: 6px;
  padding: 7px 10px;
  color: var(--text);
  font-size: 13px;
  outline: none;
}
.field select:focus { border-color: var(--accent); }
.hint { font-size: 12px; margin: 0; }
.hint.warn { color: #e0a34a; }
.test { font-size: 12px; margin: 0; }
.test.ok { color: #46c07a; }
.test.err { color: #e05a5a; }
.foot { display: flex; align-items: center; gap: 8px; }
.spacer { flex: 1; }
</style>
