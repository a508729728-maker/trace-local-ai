<script setup>
import { reactive, ref, watch } from 'vue'
import Modal from './Modal.vue'
import { navApi } from '../api'

const props = defineProps({
  show: Boolean,
  categories: { type: Array, default: () => [] },
  defaultCategory: { type: Number, default: 0 },
  editing: { type: Object, default: null } // null=新增
})
const emit = defineEmits(['close', 'saved'])

const form = reactive({ categoryID: 0, url: '', title: '', desc: '' })
const saving = ref(false)
const creatingCat = ref(false)
const newCatName = ref('')

watch(() => props.show, (v) => {
  if (!v) return
  creatingCat.value = false
  newCatName.value = ''
  if (props.editing) {
    Object.assign(form, {
      categoryID: props.editing.category_id,
      url: props.editing.url,
      title: props.editing.title,
      desc: props.editing.desc
    })
  } else {
    Object.assign(form, { categoryID: props.defaultCategory, url: '', title: '', desc: '' })
  }
})

async function save() {
  if (!form.url.trim()) { alert('网址不能为空'); return }

  // 新建分类：先建分类取 id，再保存网址（一次提交完成）
  let categoryID = form.categoryID
  if (creatingCat.value) {
    if (!newCatName.value.trim()) { alert('请输入新分类名称'); return }
    try {
      categoryID = await navApi.addCategory(newCatName.value, '')
    } catch (e) {
      alert('创建分类失败：' + (e.message || String(e)))
      return
    }
  }

  saving.value = true
  try {
    if (props.editing) {
      await navApi.updateSite(props.editing.id, categoryID, form.title, form.desc)
    } else {
      await navApi.addSite(categoryID, form.url, form.title, form.desc)
    }
    emit('saved')
    emit('close')
  } catch (e) {
    alert(e.message || String(e))
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <Modal :title="editing ? '编辑网址' : '新增网址'" :show="show" @close="emit('close')">
    <div class="form">
      <div class="field">
        <label>所属分类</label>
        <select v-if="!creatingCat" v-model.number="form.categoryID" class="select">
          <option v-for="c in categories" :key="c.id" :value="c.id">{{ c.icon || '📁' }} {{ c.name }}</option>
        </select>
        <div v-else class="new-cat-row">
          <input
            ref="catInput" v-model="newCatName" class="input"
            placeholder="输入新分类名称" @keyup.enter="save"
          >
          <button class="btn" type="button" @click="creatingCat = false">取消</button>
        </div>
        <button v-if="!creatingCat" class="link-btn" type="button" @click="creatingCat = true">
          ＋ 新建分类
        </button>
      </div>
      <div class="field">
        <label>网址 *</label>
        <input v-model="form.url" class="input" placeholder="example.com（可省略 https://）" :disabled="!!editing" @keyup.enter="save">
      </div>
      <div class="field">
        <label>名称（留空自动抓取页面标题）</label>
        <input v-model="form.title" class="input" placeholder="站点名称" @keyup.enter="save">
      </div>
      <div class="field">
        <label>描述</label>
        <textarea v-model="form.desc" class="textarea" placeholder="一句话描述（可选）"></textarea>
      </div>
      <p v-if="editing" class="hint">编辑模式不修改网址；如需更换网址请删除后重新添加</p>
      <div class="foot">
        <button class="btn" @click="emit('close')">取消</button>
        <button class="btn primary" :disabled="saving" @click="save">{{ saving ? '保存中…' : '保存' }}</button>
      </div>
    </div>
  </Modal>
</template>

<style scoped>
.form { display: flex; flex-direction: column; gap: 12px; }
.new-cat-row { display: flex; gap: 8px; }
.link-btn {
  align-self: flex-start;
  background: none; border: none; padding: 2px 0;
  color: var(--accent); cursor: pointer; font-size: 12px;
}
.link-btn:hover { text-decoration: underline; }
.foot { display: flex; justify-content: flex-end; gap: 8px; margin-top: 4px; }
.hint { font-size: 12px; color: var(--text-dim); }
</style>
