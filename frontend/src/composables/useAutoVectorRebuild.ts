/**
 * useAutoVectorRebuild - 语义索引"下次启动自动继续构建"偏好（全局共享单例）
 *
 * 配置项存 localStorage（key: index.autoVectorRebuild），默认关闭。
 * 三处共享：PreIndexDialog（弹窗内"记住我的选择"按钮写入）、
 * 设置页（App.vue 内联配置页开关读写）、App.vue（启动时读取决定是否自动开始构建）。
 */

import { ref } from 'vue'

const STORAGE_KEY = 'index.autoVectorRebuild'

/** 模块级单例 */
const autoVectorRebuild = ref(localStorage.getItem(STORAGE_KEY) === '1')

export function useAutoVectorRebuild() {
  /** 设置偏好（持久化到 localStorage） */
  function setAutoVectorRebuild(value: boolean) {
    autoVectorRebuild.value = value
    localStorage.setItem(STORAGE_KEY, value ? '1' : '0')
  }

  return { autoVectorRebuild, setAutoVectorRebuild }
}
