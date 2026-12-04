<script setup>
defineProps({
  boards: { type: Array, default: () => [] },
  refreshing: Boolean
})
const emit = defineEmits(['open', 'refresh', 'settings', 'collapse'])

function relTime(iso) {
  if (!iso) return ''
  const d = new Date(iso)
  const diff = (Date.now() - d.getTime()) / 1000
  if (diff < 60) return '刚刚'
  if (diff < 3600) return Math.floor(diff / 60) + '分钟前'
  if (diff < 86400) return Math.floor(diff / 3600) + '小时前'
  return d.toLocaleDateString()
}
</script>

<template>
  <div class="hot-panel">
    <div class="hot-head">
      <span class="hot-title">🔥 热点</span>
      <span class="hot-tools">
        <button title="刷新" class="icon-btn" :disabled="refreshing" @click="emit('refresh')">
          <span :class="{ spin: refreshing }">⟳</span>
        </button>
        <button title="榜单设置" class="icon-btn" @click="emit('settings')">⚙</button>
        <button title="收起侧栏" class="icon-btn" @click="emit('collapse')">›</button>
      </span>
    </div>

    <div class="hot-scroll">
      <div v-if="boards.length === 0" class="hot-empty">
        <p>加载中，或点击 ⟳ 手动刷新</p>
      </div>

      <div v-for="b in boards" :key="b.id" class="board">
        <div class="board-head">
          <span class="board-name">{{ b.icon }} {{ b.name }}</span>
          <span class="board-time">{{ relTime(b.updated_at) }}</span>
        </div>

        <p v-if="!b.ok && b.items.length === 0" class="board-err">
          暂不可用（{{ b.error }}）
        </p>

        <ul class="items">
          <li
            v-for="it in b.items" :key="it.rank"
            class="item" @click="emit('open', it.url)"
          >
            <span class="rank" :class="{ top: it.rank <= 3 }">{{ it.rank }}</span>
            <span class="t">{{ it.title }}</span>
            <span v-if="it.hot" class="h">{{ it.hot }}</span>
          </li>
        </ul>
        <p v-if="!b.ok && b.items.length > 0" class="board-err small">
          刷新失败，显示上次内容
        </p>
      </div>
    </div>
  </div>
</template>

<style scoped>
.hot-panel {
  width: 264px;
  height: 100%;
  background: var(--bg-soft);
  border-left: 1px solid var(--border);
  display: flex;
  flex-direction: column;
  flex: none;
}
.hot-head {
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 8px 12px;
  border-bottom: 1px solid var(--border);
}
.hot-title { font-weight: 600; }
.hot-tools { display: flex; gap: 2px; }
.icon-btn {
  background: none; border: none; color: var(--text-dim);
  cursor: pointer; padding: 2px 6px; font-size: 14px;
}
.icon-btn:hover { color: var(--accent); }
.icon-btn:disabled { opacity: .4; cursor: default; }
.spin { display: inline-block; animation: spin 1s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }

.hot-scroll { flex: 1; overflow-y: auto; padding: 10px; }
.hot-empty { color: var(--text-dim); text-align: center; padding: 40px 0; font-size: 12px; }

.board { margin-bottom: 18px; }
.board-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  margin-bottom: 6px;
}
.board-name { font-size: 13px; font-weight: 600; }
.board-time { font-size: 11px; color: var(--text-dim); }

.items { list-style: none; display: flex; flex-direction: column; gap: 3px; }
.item {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 4px 6px;
  border-radius: 6px;
  cursor: pointer;
}
.item:hover { background: var(--bg-hover); }
.rank {
  flex: none;
  width: 16px;
  text-align: center;
  font-size: 11px;
  color: var(--text-dim);
}
.rank.top { color: var(--danger); font-weight: 700; }
.t {
  flex: 1;
  font-size: 12px;
  line-height: 1.4;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.h { flex: none; font-size: 10px; color: var(--text-dim); }

.board-err { font-size: 11px; color: var(--danger); padding: 6px; }
.board-err.small { color: var(--text-dim); }
</style>
