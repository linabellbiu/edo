import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { build } from 'vite'
import * as vue from 'vue'
import { loadFrontend } from './acceptanceHarness.mjs'

const folder = new URL('../packages/kit-pet/', import.meta.url)

test('独立组件和插件使用同一个 KitPet，注册范围只限主动安装的应用', () => {
  const component = loadFrontend('../packages/kit-pet/src/KitPet.vue', { vue })
  const lib = loadFrontend('../packages/kit-pet/index.ts', { './src/KitPet.vue': component })
  const host = vue.createApp({}), other = vue.createApp({})
  assert.equal(lib.KitPet, component.default)
  assert.equal(host.component('KitPet'), undefined)
  host.use(lib.default)
  assert.equal(host.component('KitPet'), lib.KitPet)
  assert.equal(other.component('KitPet'), undefined)
})

test('独立安装包包含样式和模型，按需加载三维渲染，Canvas 入口脱离 Vue 和 EDO', async () => {
  const root = fileURLToPath(folder)
  const pkg = JSON.parse(readFileSync(new URL('package.json', folder), 'utf8'))
  const [result] = await build({ root, configLoader: 'native', logLevel: 'silent', build: { write: false } })
  const entries = new Map(result.output.map(part => ['./dist/' + part.fileName, part]))
  const component = entries.get(pkg.exports['.'].import)
  const renderer = entries.get(pkg.exports['./renderer'].import)
  assert.ok(component.exports.includes('default') && component.exports.includes('KitPet'))
  assert.ok(entries.has('./dist/style.css') && component.code.includes('./style.css'))
  assert.ok(component.dynamicImports.includes(renderer.fileName))
  assert.ok(renderer.exports.includes('mountKitFox'))
  assert.ok(!renderer.imports.includes('vue'))
  assert.ok(renderer.code.includes(readFileSync(new URL('src/assets/kit.glb', folder)).toString('base64')))
  for (const chunk of entries.values()) {
    if (chunk.type !== 'chunk') continue
    for (const id of chunk.moduleIds) {
      if (id.startsWith('/')) assert.ok(id.startsWith(root), '引入了库外文件 ' + id)
    }
  }
})
