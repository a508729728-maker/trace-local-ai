/**
 * 测试环境 i18n 装配
 *
 * 组件模板使用全局 $t，测试 mount 时必须先安装 i18n 插件；
 * 同时固定为 zh-CN，保证既有断言（中文文案）与默认展示语言一致。
 */
import { config } from '@vue/test-utils'
import i18n from '../i18n'

i18n.global.locale.value = 'zh-CN'
config.global.plugins = [i18n]
