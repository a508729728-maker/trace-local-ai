<script setup>
defineProps({
  show: Boolean,
  title: { type: String, default: '' },
  width: { type: Number, default: 420 }
})
const emit = defineEmits(['close'])
</script>

<template>
  <div v-if="show" class="modal-mask" @mousedown.self="emit('close')">
    <div class="modal" :style="{ width: width + 'px' }">
      <div class="modal-head">
        <span class="modal-title">{{ title }}</span>
        <button class="modal-x" title="关闭" @click="emit('close')">✕</button>
      </div>
      <div class="modal-body">
        <slot />
      </div>
    </div>
  </div>
</template>

<style scoped>
.modal-mask {
  position: fixed;
  inset: 0;
  background: rgba(0, 0, 0, .45);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 100;
}
.modal {
  background: var(--bg-soft);
  border: 1px solid var(--border);
  border-radius: 10px;
  box-shadow: 0 8px 32px rgba(0, 0, 0, .4);
  max-height: 80vh;
  display: flex;
  flex-direction: column;
}
.modal-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 10px 14px;
  border-bottom: 1px solid var(--border);
}
.modal-title { font-weight: 600; }
.modal-x {
  background: none;
  border: none;
  color: var(--text-dim);
  cursor: pointer;
  font-size: 13px;
  padding: 2px 6px;
}
.modal-x:hover { color: var(--text); }
.modal-body { padding: 14px; overflow-y: auto; }
</style>
