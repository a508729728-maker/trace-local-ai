import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

// SEC-009：生产构建注入 CSP。
// 只在 build 阶段注入（dev 不注入）：wails dev / Vite HMR 需要 ws 与内联脚本，
// 强行加策略会直接白屏；生产产物是单文件外链 bundle + 同源 Wails 运行时脚本，可锁死。
// 说明：
// - script-src 'self'：已确认构建产物不含 eval / new Function，Wails runtime.js/ipc.js 同源
// - style-src 需 'unsafe-inline'：index.html 内置首屏样式，Vue 运行时也会注入行内样式
// - connect-src 放开 http/https/ws：AI 供应商 BaseURL、插件本机端口、更新服务均为动态地址
const CSP_DIRECTIVES = [
  "default-src 'self'",
  "script-src 'self'",
  "style-src 'self' 'unsafe-inline'",
  "img-src 'self' data: blob: https: http:",
  "media-src 'self' data: blob: https: http:",
  "font-src 'self' data: blob: https:",
  "connect-src 'self' http: https: ws: wss:",
  "worker-src 'self' blob:",
  "object-src 'none'",
  "base-uri 'self'",
  "form-action 'self'",
]

function contentSecurityPolicy() {
  return {
    name: 'inject-csp',
    apply: 'build',
    transformIndexHtml() {
      return {
        tags: [
          {
            tag: 'meta',
            attrs: {
              'http-equiv': 'Content-Security-Policy',
              content: CSP_DIRECTIVES.join('; '),
            },
            injectTo: 'head-prepend',
          },
        ],
      }
    },
  }
}

export default defineConfig({
  plugins: [vue(), contentSecurityPolicy()],
  server: {
    port: 5173
  },
  build: {
    outDir: 'dist'
  }
})
