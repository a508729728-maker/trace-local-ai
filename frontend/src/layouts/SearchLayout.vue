<template>
  <div class="search-layout" :class="[`layout-${mode}`, { 'is-collapsed': aiCollapsed }]" :style="stickyStyle">
    <!-- 搜索区：split 下通栏（横跨两列），stack/minimal 下仍位于文档流顶部；滚动时吸顶 -->
    <div class="layout-search">
      <slot name="search" />
    </div>
    <!-- 仅 stack：AI 面板纵向堆叠在搜索框与结果之间（split 由右侧 aside 渲染，避免双渲染） -->
    <slot v-if="mode === 'stack' && hasAI" name="ai" />
    <div class="layout-main">
      <slot name="content" />
    </div>
    <!-- split：AI 面板移入右侧独立栏（grid 双列），且不吸顶——面板高度由内容决定，随输出向下铺开 -->
    <aside v-if="mode === 'split' && hasAI" class="layout-ai">
      <slot name="ai" />
    </aside>
  </div>
</template>

<script setup lang="ts">
/**
 * SearchLayout - 搜索页布局层（纯骨架，无业务逻辑）。
 *
 * OCP：以 mode 枚举扩展布局形态，新增布局不改组装层——
 *   stack（默认）：search → ai → content 纵向堆叠（= 重构前结构）；
 *   split：第一行 search 通栏，第二行 content 主列 + ai 右栏（grid: 6fr 4fr）；
 *   minimal：仅 search + content，不渲染 AI 面板。
 *
 * 插槽契约：#search（搜索框区）/ #ai（AI 对话面板）/ #content（状态、历史与结果区）。
 */
import { computed, onMounted, onUnmounted, ref, useSlots } from 'vue'

const props = defineProps<{
  mode?: 'stack' | 'split' | 'minimal'
  /** AI 面板收起态（isIntentChat=false）：split 下右栏列宽过渡到 0，结果列独占全宽 */
  aiCollapsed?: boolean
}>()

const slots = useSlots()
/** 未提供 #ai 内容时不渲染 aside / 占位（避免空栅格列占位） */
const hasAI = computed(() => !!slots.ai)
const mode = computed(() => props.mode ?? 'stack')

/**
 * 吸顶让位：主界面头部 .app-header 同样是 sticky(top:0)，搜索框若不避让就会滑到头部下方被遮住。
 * 头部高度随窗口宽度（≤768px 会改内边距与字号）和本机字体渲染有差异，故运行时测量而非硬编码。
 */
const headerHeight = ref(0)
const stickyStyle = computed(() => ({ '--search-sticky-top': `${headerHeight.value}px` }))

function measureHeaderHeight() {
  const header = document.querySelector('.app-header')
  headerHeight.value = header instanceof HTMLElement ? header.offsetHeight : 0
}

onMounted(() => {
  measureHeaderHeight()
  window.addEventListener('resize', measureHeaderHeight)
})
onUnmounted(() => window.removeEventListener('resize', measureHeaderHeight))
</script>

<style scoped>
.search-layout {
  width: 100%;
}

/* 搜索框吸顶：结果再长也能随时发起下一次搜索。
   top 由运行时测得的头部高度注入（.app-header 同为 sticky，必须避让）；
   实底不可省，否则滚动的结果会从条内透出；padding-bottom 承接与结果区的间距，
   同时保证实底一直铺到搜索条最后一个像素。 */
.layout-search {
  position: sticky;
  top: var(--search-sticky-top, 0px);
  z-index: 80; /* 低于 .app-header(100)，高于结果内容 */
  background: var(--bg-primary);
  padding-bottom: 18px;
}

.layout-main {
  min-width: 0;
}

/* split：搜索框单独占一行通栏，主结果与 AI 面板在同一起跑线上从下方开始 */
.search-layout.layout-split {
  display: grid;
  /* 6:4 左右分栏：左=混合搜索结果，右=AI 面板；minmax(0,*) 防止长内容撑破栅格 */
  grid-template-columns: minmax(0, 6fr) minmax(0, 4fr);
  grid-template-areas:
    "search search"
    "main   ai";
  align-items: start;
  gap: 16px;
  /* 意图流转：AI 面板收起/展开时列宽与列缝平滑过渡 */
  transition: grid-template-columns 0.35s cubic-bezier(0.4, 0, 0.2, 1),
    column-gap 0.35s cubic-bezier(0.4, 0, 0.2, 1);
}

/* 收起态：右栏轨道归零（完全隐藏），结果列独占全宽；column-gap 归零避免 0fr 后残留缝隙 */
.search-layout.layout-split.is-collapsed {
  grid-template-columns: minmax(0, 1fr) minmax(0, 0fr);
  column-gap: 0;
}

.search-layout.layout-split .layout-search {
  grid-area: search;
}

.search-layout.layout-split .layout-main {
  grid-area: main;
}

.search-layout.layout-split .layout-ai {
  grid-area: ai;
}

.layout-ai {
  min-width: 0;
  /* 收缩到 0fr 的前提：内容不得反向撑开轨道 */
  overflow: hidden;
  /* 内容先淡出、轨道再收缩：visibility 延迟到过渡结束，防止文字先挤成竖条闪烁 */
  transition: opacity 0.25s ease, visibility 0s;
}

.search-layout.layout-split.is-collapsed .layout-ai {
  opacity: 0;
  visibility: hidden;
  transition: opacity 0.25s ease, visibility 0s 0.35s;
}

/* 系统级「减弱动效」偏好：跳过过渡直接显隐 */
@media (prefers-reduced-motion: reduce) {
  .search-layout.layout-split,
  .layout-ai,
  .search-layout.layout-split.is-collapsed .layout-ai {
    transition: none;
  }
}
</style>
