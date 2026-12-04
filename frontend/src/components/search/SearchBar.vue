<template>
  <div class="search-bar">
    <button class="back-btn" @click="emit('back')">
      <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
        <path d="M19 12H5M12 19l-7-7 7-7" stroke-linecap="round" stroke-linejoin="round"/>
      </svg>
    </button>
    <!-- 输入框内嵌操作图标：图片搜索在前，AI 搜索在后 -->
    <div class="search-input-wrap">
      <input
        v-model="query"
        @keyup.enter="emit('submit')"
        :placeholder="$t('search.inputPlaceholder')"
        class="search-input"
      />
      <button @click="emit('pick-image')" class="image-search-btn" :title="$t('search.uploadImageTitle')">
        <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
          <rect x="3" y="3" width="18" height="18" rx="2" ry="2" stroke-linecap="round" stroke-linejoin="round"/>
          <circle cx="8.5" cy="8.5" r="1.5" stroke-linecap="round" stroke-linejoin="round"/>
          <path d="M21 15l-5-5L5 21" stroke-linecap="round" stroke-linejoin="round"/>
        </svg>
      </button>
      <button v-if="aiEnabled" @click="emit('ask-ai')" class="search-ai-btn" :title="$t('app.askAI')">
        <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8">
          <path d="M12 3l1.9 5.1L19 10l-5.1 1.9L12 17l-1.9-5.1L5 10l5.1-1.9L12 3z" stroke-linecap="round" stroke-linejoin="round"/>
          <path d="M18.5 15.5l.8 2.2 2.2.8-2.2.8-.8 2.2-.8-2.2-2.2-.8 2.2-.8.8-2.2z" stroke-linecap="round" stroke-linejoin="round"/>
        </svg>
      </button>
    </div>
    <button @click="emit('submit')" class="btn btn-primary">{{ $t('common.search') }}</button>
  </div>

  <!-- 智能分流提示：培养「短词搜文件、长句问 AI」的使用习惯 -->
  <div class="search-hint">{{ $t('search.smartHint') }}</div>
</template>

<script setup lang="ts">
/**
 * SearchBar - 搜索框（哑组件）：返回 / 输入 / 图片搜索 / 问 AI / 提交。
 * 输入经 defineModel 双向绑定（保留 v-model 的 IME 组合期守卫，行为与原版逐字等价），
 * 动作一律以事件上抛，由组装层接到 useSearch 的 actions。
 * aiEnabled 可选：控制内嵌「问 AI」按钮显隐（AI 开关本体在 ResultHeader，搜索框不堆控件）。
 */
const query = defineModel<string>('query', { required: true })

defineProps<{
  aiEnabled?: boolean
}>()

const emit = defineEmits<{
  (e: 'back'): void
  (e: 'submit'): void
  (e: 'ask-ai'): void
  (e: 'pick-image'): void
}>()
</script>

<style scoped>
.search-bar {
  display: flex;
  gap: 12px;
  margin-bottom: 6px;
}

/* 智能分流提示：极小字号，不抢搜索框视线；底部间距交给 SearchLayout 的吸顶实底承担 */
.search-hint {
  margin: 0 0 0 56px; /* 与输入框左边缘对齐（返回按钮 44 + 间距 12） */
  font-size: 11px;
  line-height: 1.4;
  color: var(--text-muted);
  opacity: 0.85;
  user-select: none;
}

.back-btn {
  padding: 12px;
  background: var(--bg-secondary);
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius);
  color: var(--text-secondary);
  cursor: pointer;
  transition: all var(--transition-speed);
  display: flex;
  align-items: center;
  justify-content: center;
}

.back-btn:hover {
  background: var(--primary-light);
  border-color: var(--primary-color);
  color: var(--primary-color);
}

/* 输入框容器：把图片/AI 图标收进输入框内部（图片在前，AI 在后） */
.search-input-wrap {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 2px;
  padding-right: 8px;
  background: var(--bg-input);
  border: 1px solid var(--border-primary);
  border-radius: var(--border-radius-lg);
  transition: all var(--transition-speed);
}

.search-input-wrap:focus-within {
  border-color: var(--primary-color);
  box-shadow: 0 0 0 3px var(--primary-light);
}

.search-input {
  flex: 1;
  min-width: 0;
  padding: 14px 16px;
  background: transparent;
  border: none;
  color: var(--text-primary);
  font-size: 15px;
}

.search-input:focus {
  outline: none;
}

.search-input::placeholder {
  color: var(--text-muted);
}

.image-search-btn,
.search-ai-btn {
  flex-shrink: 0;
  padding: 7px;
  background: transparent;
  border: none;
  border-radius: var(--border-radius);
  color: var(--text-secondary);
  cursor: pointer;
  transition: all var(--transition-speed);
  display: flex;
  align-items: center;
  justify-content: center;
}

.image-search-btn:hover,
.search-ai-btn:hover {
  background: var(--primary-light);
  color: var(--primary-color);
}

/* 「问 AI」按钮：显式把当前输入交给 AI 助手 */
.search-ai-btn {
  color: var(--primary-color);
}
</style>
