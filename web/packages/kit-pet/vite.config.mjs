import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

// 宿主使用源码入口。只有制作安装包时才预编译组件、内嵌资源并生成独立的渲染入口。
export default defineConfig({
  plugins: [vue()],
  build: {
    lib: {
      entry: { index: 'index.ts', renderer: 'src/kitFoxRenderer.ts' },
      formats: ['es'],
      cssFileName: 'style',
    },
    rolldownOptions: {
      external: [/^vue$/, /^popmotion$/, /^three(?:\/|$)/],
      output: {
        banner: chunk => chunk.name === 'index' ? "import './style.css'" : '',
      },
    },
  },
})
