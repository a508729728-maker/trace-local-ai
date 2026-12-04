<script setup>
import Modal from './Modal.vue'
import LLMSettingsPanel from './LLMSettingsPanel.vue'

defineProps({ show: Boolean })
const emit = defineEmits(['close', 'saved'])
</script>

<template>
  <Modal title="大模型设置" :width="460" :show="show" @close="emit('close')">
    <LLMSettingsPanel
      v-if="show"
      @saved="emit('saved')"
    />
    <div class="foot">
      <span class="spacer"></span>
      <button class="btn" @click="emit('close')">关闭</button>
    </div>
  </Modal>
</template>

<style scoped>
.foot { display: flex; align-items: center; gap: 8px; margin-top: 12px; }
.spacer { flex: 1; }
</style>
