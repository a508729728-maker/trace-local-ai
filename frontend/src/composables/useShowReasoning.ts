/**
 * useShowReasoning - AI 思考过程显示开关（全局共享单例）
 *
 * 配置项存 localStorage（key: ai.showReasoning），默认开启。
 * 模块级 ref 保证设置页开关与 ThinkingBlock 组件实时联动，
 * 无需依赖跨组件 storage 事件。
 */

import { ref } from 'vue'

const STORAGE_KEY = 'ai.showReasoning'

/** 模块级单例：默认显示思考过程 */
const showReasoning = ref(localStorage.getItem(STORAGE_KEY) !== '0')

export function useShowReasoning() {
  /** 设置开关状态（持久化到 localStorage） */
  function setShowReasoning(value: boolean) {
    showReasoning.value = value
    localStorage.setItem(STORAGE_KEY, value ? '1' : '0')
  }

  return { showReasoning, setShowReasoning }
}
