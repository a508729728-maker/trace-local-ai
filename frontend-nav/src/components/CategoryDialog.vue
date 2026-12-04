<script setup>
import { reactive, ref, watch } from 'vue'
import Modal from './Modal.vue'
import { navApi } from '../api'

const props = defineProps({
  show: Boolean,
  editing: { type: Object, default: null } // null=新增
})
const emit = defineEmits(['close', 'saved'])

const form = reactive({ name: '', icon: '' })
const saving = ref(false)

watch(() => props.show, (v) => {
  if (!v) return
  if (props.editing) {
    form.name = props.editing.name
    form.icon = props.editing.icon
  } else {
    form.name = ''
    form.icon = ''
  }
})

const presets = ['📁', '⭐', '🛠️', '🎬', '🛒', '💬', '📚', '☁️', '🔍', '🎮', '📧', '🧭']

async function save() {
  if (!form.name.trim()) { alert('分类名不能为空'); return }
  saving.value = true
  try {
    if (props.editing) {
      await navApi.renameCategory(props.editing.id, form.name)
      if (form.icon !== props.editing.icon) {
        // 重命名接口不含图标；经新增接口按同名校正图标（EnsureCategory 命中已有行）
        const id = await navApi.addCategory(form.name, form.icon)
        if (id !== props.editing.id) throw new Error('存在同名分类，图标未更新')
      }
    } else {
      await navApi.addCategory(form.name, form.icon)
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
  <Modal :title="editing ? '编辑分类' : '新增分类'" :width="380" :show="show" @close="emit('close')">
    <div class="form">
      <div class="field">
        <label>分类名称 *</label>
        <input v-model="form.name" class="input" placeholder="如：开发工具" @keyup.enter="save">
      </div>
      <div class="field">
        <label>图标（可选）</label>
        <input v-model="form.icon" class="input" placeholder="emoji 或留空" maxlength="4">
        <div class="presets">
          <button v-for="p in presets" :key="p" class="preset" type="button" @click="form.icon = p">{{ p }}</button>
        </div>
      </div>
      <div class="foot">
        <button class="btn" @click="emit('close')">取消</button>
        <button class="btn primary" :disabled="saving" @click="save">{{ saving ? '保存中…' : '保存' }}</button>
      </div>
    </div>
  </Modal>
</template>

<style scoped>
.form { display: flex; flex-direction: column; gap: 12px; }
.presets { display: flex; flex-wrap: wrap; gap: 4px; }
.preset {
  background: var(--bg);
  border: 1px solid var(--border);
  border-radius: 6px;
  padding: 2px 6px;
  cursor: pointer;
  font-size: 14px;
}
.preset:hover { border-color: var(--accent); }
.foot { display: flex; justify-content: flex-end; gap: 8px; margin-top: 4px; }
</style>
