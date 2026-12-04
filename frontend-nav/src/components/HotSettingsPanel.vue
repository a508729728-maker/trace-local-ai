<script setup>
import { onMounted, reactive, ref } from 'vue'
import { navApi } from '../api'

const emit = defineEmits(['saved'])

const ordered = ref([]) // 已启用（排序）
const pool = ref([])    // 未启用
const loading = ref(false)
const saving = ref(false)

// 新增聚合源表单
const form = reactive({ name: '', id: '', base: '', icon: '🔥' })

async function load() {
  loading.value = true
  ordered.value = []
  pool.value = []
  Object.assign(form, { name: '', id: '', base: '', icon: '🔥' })
  try {
    const [builtins, cfg] = await Promise.all([navApi.hotSources(), navApi.hotGetConfig()])

    // id → 定义（内置 + 已有聚合源）
    const defs = new Map()
    for (const b of builtins) defs.set(b.id, { ...b, custom: false })
    for (const c of cfg.custom_sources || []) {
      if (!defs.has(c.id)) defs.set(c.id, { id: c.id, name: c.name, icon: c.icon, base: c.base, custom: true })
    }

    const enabledSet = new Set(cfg.enabled || [])
    for (const id of cfg.enabled || []) {
      const d = defs.get(id)
      if (d) ordered.value.push({ ...d, n: (cfg.limit || {})[id] || 10 })
    }
    for (const [id, d] of defs) {
      if (!enabledSet.has(id)) pool.value.push({ ...d })
    }
  } catch (e) {
    alert(e.message || String(e))
  } finally {
    loading.value = false
  }
}

onMounted(load)

function addFromPool(p) {
  pool.value = pool.value.filter((x) => x.id !== p.id)
  ordered.value.push({ ...p, n: 10 })
}

function removeOrdered(o, idx) {
  ordered.value.splice(idx, 1)
  pool.value.push({ id: o.id, name: o.name, icon: o.icon, custom: o.custom, base: o.base })
}

function move(idx, delta) {
  const to = idx + delta
  if (to < 0 || to >= ordered.value.length) return
  const arr = ordered.value
  ;[arr[idx], arr[to]] = [arr[to], arr[idx]]
}

function addCustom() {
  const id = form.id.trim().toLowerCase()
  if (!form.name.trim() || !id || !form.base.trim()) {
    alert('请填写名称、调用名和实例地址')
    return
  }
  if (ordered.value.some((x) => x.id === id) || pool.value.some((x) => x.id === id)) {
    alert('该调用名已存在')
    return
  }
  ordered.value.push({
    id, name: form.name.trim(), icon: form.icon || '🔥',
    base: form.base.trim(), custom: true, n: 10
  })
  Object.assign(form, { name: '', id: '', base: '' })
}

async function save() {
  if (ordered.value.length === 0) {
    alert('请至少启用一个榜单')
    return
  }
  const oldCfg = await navApi.hotGetConfig()
  const limit = {}
  const enabled = []
  for (const o of ordered.value) {
    enabled.push(o.id)
    limit[o.id] = o.n
  }
  // 聚合源：启用 + 未启用的都持久化（保留定义便于再次启用）
  const all = new Map()
  for (const c of oldCfg.custom_sources || []) all.set(c.id, c)
  for (const o of ordered.value) {
    if (o.custom) all.set(o.id, { id: o.id, name: o.name, icon: o.icon, base: o.base })
  }
  for (const p of pool.value) {
    if (p.custom && !all.has(p.id)) all.set(p.id, { id: p.id, name: p.name, icon: p.icon, base: p.base })
  }

  saving.value = true
  try {
    await navApi.hotSaveConfig({
      enabled,
      limit,
      panel_visible: oldCfg.panel_visible,
      custom_sources: [...all.values()]
    })
    emit('saved')
  } catch (e) {
    alert(e.message || String(e))
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <div class="wrap">
    <div v-if="loading" class="loading">加载中…</div>
    <template v-else>
      <!-- 已启用（可排序/条数/移除） -->
      <p class="section-label">已启用榜单（按此顺序显示）</p>
      <div class="ordered">
        <div v-for="(o, i) in ordered" :key="o.id" class="o-row">
          <span class="o-move">
            <button class="mini" :disabled="i===0" @click="move(i,-1)">↑</button>
            <button class="mini" :disabled="i===ordered.length-1" @click="move(i,1)">↓</button>
          </span>
          <span class="o-name">{{ o.icon }} {{ o.name }}</span>
          <span class="o-id">{{ o.id }}</span>
          <label class="o-n">条数
            <input v-model.number="o.n" type="number" min="1" max="50" class="num">
          </label>
          <button class="mini danger" @click="removeOrdered(o, i)">移除</button>
        </div>
        <p v-if="ordered.length===0" class="muted">尚未启用任何榜单，从下方添加</p>
      </div>

      <!-- 未启用 -->
      <p class="section-label">可添加（内置源）</p>
      <div class="pool">
        <button v-for="p in pool.filter(x=>!x.custom)" :key="p.id" class="pool-btn" @click="addFromPool(p)">
          ＋ {{ p.icon }} {{ p.name }}
        </button>
        <p v-if="pool.filter(x=>!x.custom).length===0" class="muted">内置源已全部启用</p>
      </div>

      <!-- 未启用的自定义源 -->
      <template v-if="pool.some(x=>x.custom)">
        <p class="section-label">已保存的自定义源</p>
        <div class="pool">
          <button v-for="p in pool.filter(x=>x.custom)" :key="p.id" class="pool-btn" @click="addFromPool(p)">
            ＋ {{ p.icon }} {{ p.name }}
          </button>
        </div>
      </template>

      <!-- 添加聚合源 -->
      <p class="section-label">添加聚合源（DailyHotApi 兼容实例，可获取微博/掘金/抖音等）</p>
      <div class="custom-form">
        <input v-model="form.name" class="input" placeholder="显示名称，如：微博热搜">
        <input v-model="form.id" class="input" placeholder="调用名，如 weibo">
        <input v-model="form.base" class="input" placeholder="实例地址，如 https://example.com">
        <input v-model="form.icon" class="input icon-input" placeholder="图标" maxlength="2">
        <button class="btn primary" @click="addCustom">添加</button>
      </div>
      <p class="tip">自建方法：GitHub 搜索 DailyHotApi，Docker/Vercel 部署后填入实例地址；调用名参照其接口文档</p>

      <div class="foot">
        <button class="btn" @click="load">重置</button>
        <span class="spacer"></span>
        <button class="btn primary" :disabled="saving" @click="save">
          {{ saving ? '保存中…' : '保存并刷新' }}
        </button>
      </div>
    </template>
  </div>
</template>

<style scoped>
.wrap { display: flex; flex-direction: column; gap: 8px; }
.loading, .muted { color: var(--text-dim); font-size: 12px; padding: 6px 0; }
.section-label { font-size: 12px; color: var(--text-dim); margin-top: 6px; }

.ordered { display: flex; flex-direction: column; gap: 4px; }
.o-row {
  display: flex; align-items: center; gap: 8px;
  padding: 5px 8px; background: var(--bg);
  border: 1px solid var(--border); border-radius: 6px;
}
.o-move { display: flex; gap: 1px; }
.mini {
  background: none; border: 1px solid var(--border); color: var(--text-dim);
  cursor: pointer; padding: 1px 6px; font-size: 11px; border-radius: 4px;
}
.mini:hover { color: var(--accent); border-color: var(--accent); }
.mini.danger:hover { color: var(--danger); border-color: var(--danger); }
.mini:disabled { opacity: .3; cursor: default; }
.o-name { font-size: 12px; flex: 1; }
.o-id { font-size: 10px; color: var(--text-dim); }
.o-n { display: flex; align-items: center; gap: 4px; font-size: 11px; color: var(--text-dim); }
.num { width: 48px; padding: 3px 5px; background: var(--bg-soft); border: 1px solid var(--border); border-radius: 4px; color: var(--text); }

.pool { display: flex; flex-wrap: wrap; gap: 6px; }
.pool-btn {
  background: var(--bg); border: 1px solid var(--border); border-radius: 6px;
  padding: 4px 10px; color: var(--text); cursor: pointer; font-size: 12px;
}
.pool-btn:hover { border-color: var(--accent); color: var(--accent); }

.custom-form { display: flex; gap: 6px; }
.icon-input { max-width: 56px; flex: none; }
.tip { font-size: 11px; color: var(--text-dim); }
.foot { display: flex; align-items: center; gap: 8px; margin-top: 10px; }
.spacer { flex: 1; }
</style>
