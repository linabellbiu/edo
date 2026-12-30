import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import * as vue from 'vue'
import { loadFrontend } from './acceptanceHarness.mjs'

const formSource = readFileSync(new URL('../src/components/AssistantSettings.vue', import.meta.url), 'utf8')
const anchors = [...formSource.matchAll(/data-kit-model="(\w+)"/g)].map(([, key]) => key)
const form = {
  querySelector(selector) {
    const name = anchors.find(key => selector === '[data-kit-model="' + key + '"]')
    if (!name) return
    return {
      name, isConnected: true, scrollIntoView() {},
      get value() { assert.fail('引导不能读取表单值') },
      click() { assert.fail('引导不能自动点击表单') },
    }
  },
}

function dock(t, codes = ['config.read', 'config.update']) {
  const scope = vue.effectScope(), root = vue.shallowRef(), jumps = [], events = []
  const props = vue.reactive({ enabled: true, service: null, open: false, settings: false })
  const timers = new Map()
  const permissions = vue.reactive(new Set(codes))
  const auth = { user: { id: 'one', project_id: 'alpha' }, canAny: required => required.some(code => permissions.has(code)) }
  const route = vue.reactive({ path: '/applications', query: {}, meta: {} })
  const context = loadFrontend('../src/components/companion/kitContext.ts')
  const options = loadFrontend('../src/components/companion/kitPreferences.ts', { vue })
  const component = loadFrontend('../src/components/companion/KitDock.vue', {
    vue: { ...vue, onBeforeUnmount() {}, inject: () => root },
    'vue-i18n': { useI18n: () => ({ t: key => key }) },
    'vue-router': { useRoute: () => route, useRouter: () => ({ push: async target => Object.assign(route, target) }) },
    '@/stores/auth': { useAuthStore: () => auth },
    './kitPreferences': options, './kitContext': context,
    '../../../packages/kit-pet/index': {},
    './useKitDock': { useKitDock: () => ({}) },
  }, {
    window: { setTimeout(fn, delay) { timers.set(fn, delay); return fn }, clearTimeout(fn) { timers.delete(fn) } },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
  }).default
  const state = scope.run(() => component.setup(props, { expose() {}, emit: name => events.push(name) }))
  state.pet.value = { jumpToElement: target => jumps.push(target.name), goHome() {}, dragging: false }
  t.after(() => scope.stop())
  return { state, route, props, permissions, root, jumps, events, timers }
}

test('首次展开等对话内容就绪后才切换停靠点，刷新与切换动效偏好不重复展开', async t => {
  const { state, props, timers } = dock(t)
  let focused = 0
  state.launcher.value = { name: 'launcher' }
  props.open = true
  await vue.nextTick()
  state.dialog.value = { name: 'dialog', focus() {} }
  state.panel.value = { loading: true, focusInput() { focused++ } }
  await vue.nextTick()
  assert.equal(state.home.value, state.launcher.value)
  assert.equal(state.revealed.value, false)
  state.panel.value.loading = false
  await vue.nextTick()
  assert.equal(state.home.value, state.launcher.value)
  state.enterPanel()
  await vue.nextTick()
  assert.equal(state.home.value, state.dialog.value)
  assert.equal(state.animateOpen.value, true)
  assert.equal(timers.size, 0)
  state.panel.value.loading = true
  state.prefs.reduced = true
  await vue.nextTick()
  assert.equal(state.revealed.value, true)
  assert.equal(state.animateOpen.value, false)
  state.prefs.reduced = false
  state.panel.value.loading = false
  await vue.nextTick()
  assert.equal(state.animateOpen.value, false)
  assert.equal(focused, 1)
})

test('收起立即切回按钮并让退场窗口失去交互，重开要等窗口恢复布局', async t => {
  const { state, props, timers } = dock(t)
  const attrs = new Map()
  state.launcher.value = { name: 'launcher' }
  state.dialog.value = { focus() {}, setAttribute: (key, value) => attrs.set(key, value) }
  state.panel.value = { loading: false, focusInput() {} }
  props.open = props.initialized = true
  await vue.nextTick()
  state.enterPanel()
  assert.equal(state.pinned.value, true)
  props.open = false
  await vue.nextTick()
  state.leavePanel(state.dialog.value)
  assert.ok(attrs.has('inert'))
  assert.equal(state.home.value, state.launcher.value)
  assert.equal(state.animateOpen.value, false)
  assert.equal(timers.size, 0)
  props.open = true
  await vue.nextTick()
  assert.equal(state.home.value, state.launcher.value)
  state.enterPanel()
  assert.equal(state.home.value, state.dialog.value)
})

test('从设置收起时保持当前内容，退场期间重新打开对话则立即切回', async t => {
  const { state, props } = dock(t)
  props.open = props.initialized = props.settings = true
  await vue.nextTick()
  state.enterPanel()
  props.open = props.settings = false
  await vue.nextTick()
  assert.equal(state.revealed.value, false)
  assert.equal(state.viewSettings.value, true)
  props.open = true
  await vue.nextTick()
  assert.equal(state.viewSettings.value, false)
})

test('慢加载时可提前收起，重开超时显示等待界面，减少动态时直接定位', async t => {
  const { state, props, timers } = dock(t)
  props.open = true
  await vue.nextTick()
  assert.equal(timers.size, 1)
  props.open = false
  await vue.nextTick()
  assert.equal(timers.size, 0)
  state.prefs.reduced = true
  props.open = true
  await vue.nextTick()
  const [[reveal, delay]] = timers
  assert.equal(delay, 180)
  reveal()
  await vue.nextTick()
  assert.equal(state.revealed.value, true)
  assert.equal(state.animateOpen.value, false)
})

test('Ask Kit 只在确认未配置后提示一次，等待模型表单就绪，按实际字段引导且不接触输入或自动提交', async t => {
  const { state, route, props, root, jumps, events } = dock(t)
  assert.equal(state.advice.value, '')
  props.service = { enabled: false, configured: false }
  await vue.nextTick()
  assert.equal(state.advice.value, 'noModel')
  assert.equal(state.modelAdvice.value, true)
  state.dismiss()
  route.path = '/repositories'
  props.service = { ...props.service }
  await vue.nextTick()
  assert.equal(state.advice.value, '')
  assert.equal(state.setupHint.value, 'noModel')
  state.memory.pending = 'Applications'
  state.memory.step = 2
  await state.setupModel()
  assert.equal(route.path, '/settings')
  assert.deepEqual(route.query, { section: 'assistant' })
  assert.deepEqual(jumps, [])
  root.value = form
  await vue.nextTick()
  assert.equal(state.steps.value.length, 6)
  for (let i = 0; i < 6; i++) state.advance(1)
  assert.deepEqual(jumps, ['Enable', 'URL', 'Model', 'Key', 'Test', 'Save'])
  assert.deepEqual(events, ['minimize'])
  assert.equal(state.modelAdvice.value, false)
  assert.equal(state.memory.pending, 'Applications')
  assert.equal(state.memory.step, 2)
  assert.equal(state.memory.tours, 0)
})

test('模型已配置但未启用时跳过凭据步骤，授权或服务状态变化时停止引导', async t => {
  const { state, props, permissions, root } = dock(t)
  props.service = { enabled: false, configured: true }
  await vue.nextTick()
  assert.equal(state.advice.value, 'modelOff')
  root.value = form
  await state.setupModel()
  await vue.nextTick()
  assert.deepEqual(state.steps.value.map(s => s.target.name), ['Enable', 'Test', 'Save'])
  permissions.delete('config.update')
  await vue.nextTick()
  assert.equal(state.advice.value, 'modelAdmin')
  assert.equal(state.steps.value.length, 0)
  props.service = { enabled: true, configured: true }
  await vue.nextTick()
  assert.equal(state.advice.value, '')
  assert.equal(state.setupHint.value, '')
})

test('无修改权限仅提示联系管理员，不能启动模型引导', async t => {
  const { state, route, props, jumps } = dock(t, ['config.read'])
  props.service = { enabled: true, configured: false }
  await vue.nextTick()
  await state.setupModel()
  assert.equal(state.advice.value, 'modelAdmin')
  assert.equal(state.canSetup.value, false)
  assert.equal(route.path, '/applications')
  assert.deepEqual(jumps, [])
})
