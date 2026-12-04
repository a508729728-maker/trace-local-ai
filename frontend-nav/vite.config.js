import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

// 构建产物直接输出到插件资产目录（cmd/nav assets 被 //go:embed 嵌入 exe）
export default defineConfig({
  plugins: [vue()],
  base: './',
  build: {
    outDir: '../cmd/nav/assets',
    emptyOutDir: true
  }
})
