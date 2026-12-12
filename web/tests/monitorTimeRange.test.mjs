import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { compileScript, parse } from '@vue/compiler-sfc'
import { renderToString } from '@vue/server-renderer'
import * as icons from 'lucide-vue-next'
import ts from 'typescript'
import * as vue from 'vue'
import { createI18n } from 'vue-i18n'
import { monitorTimeRangeEn, monitorTimeRangeZh } from '../src/locales/monitorTimeRange.ts'
import * as ranges from '../src/utils/monitorTimeRange.ts'
import { loadFrontend } from './acceptanceHarness.mjs'

const path = '../src/components/MonitorTimeRange.vue'
const i18n = locale => createI18n({ legacy: false, locale, messages: {
  'zh-CN': { monitorTimeRange: monitorTimeRangeZh },
  'en-US': { monitorTimeRange: monitorTimeRangeEn },
} })

function harness(t, modelValue = 15, locale = 'zh-CN') {
  const props = vue.reactive({ modelValue }), events = [], scope = vue.effectScope()
  t.after(() => scope.stop())
  const component = loadFrontend(path, {
    vue: { ...vue, useId: () => 'range' }, 'vue-i18n': { useI18n: () => i18n(locale).global },
    '@/utils/monitorTimeRange': ranges,
  }).default
  const state = scope.run(() => component.setup(props, { expose() {}, emit: (...args) => events.push(args) }))
  let focused = 0
  state.trigger.value = { $el: { focus() { focused++ } } }
  const key = (key, isComposing = false) => {
    const event = { key, isComposing, stopPropagation() { this.stopped = true }, preventDefault() { this.prevented = true } }
    state.navigate(event)
    return event
  }
  state.changeOpen(true)
  return { state, props, events, key, focused: () => focused }
}

test('十个快速范围按分钟传值，中英文标签与当前选项一致', t => {
  const { state } = harness(t)
  assert.deepEqual(state.options.value.map(row => row.minutes), [5, 15, 30, 60, 180, 360, 720, 1440, 4320, 10080])
  assert.deepEqual(state.options.value.map(row => row.label), [
    '最近 5 分钟', '最近 15 分钟', '最近 30 分钟', '最近 1 小时', '最近 3 小时',
    '最近 6 小时', '最近 12 小时', '最近 24 小时', '最近 3 天', '最近 7 天',
  ])
  const en = harness(t, 60, 'en-US').state
  assert.equal(en.selected.value.label, 'Last 1 hour')
  assert.deepEqual(en.options.value.map(row => row.label), [
    'Last 5 minutes', 'Last 15 minutes', 'Last 30 minutes', 'Last 1 hour', 'Last 3 hours',
    'Last 6 hours', 'Last 12 hours', 'Last 24 hours', 'Last 3 days', 'Last 7 days',
  ])
})

test('上下键循环，回车或空格选择，取消后返回按钮且不重复触发', t => {
  const { state, key, events, focused } = harness(t)
  assert.equal(state.current.value.minutes, 15)
  key('Home'); key('ArrowUp')
  assert.equal(state.current.value.minutes, 10080)
  key('ArrowDown')
  assert.equal(state.current.value.minutes, 5)
  key('End')
  assert.equal(state.current.value.minutes, 10080)
  key('ArrowUp')
  assert.equal(state.current.value.minutes, 4320)
  assert.equal(key('Enter', true).prevented, undefined)
  assert.deepEqual(events, [])
  assert.equal(key('Enter').stopped, true)
  assert.deepEqual(events, [['update:modelValue', 4320]])
  assert.equal(focused(), 1)
  state.changeOpen(true)
  assert.equal(state.current.value.minutes, 15)
  assert.equal(key(' ').prevented, true)
  assert.equal(state.open.value, false)
  state.changeOpen(true)
  assert.equal(key('Escape').stopped, true)
  assert.equal(state.open.value, false)
  state.triggerKeydown({ key: 'Escape', stopPropagation: () => assert.fail('下拉收起后应允许 Esc 关闭外层抽屉') })
  state.triggerKeydown({ key: 'ArrowDown', preventDefault() {}, stopPropagation() {} })
  assert.equal(state.open.value, true)
  assert.equal(key('Tab').prevented, undefined)
  assert.equal(focused(), 4)
  assert.equal(events.length, 1)
})

test('展开时聚焦列表并展示已选项，切换时仅滚动列表，不移动外层抽屉', async t => {
  let focus, observerDisconnected = false
  const original = Object.getOwnPropertyDescriptor(globalThis, 'IntersectionObserver')
  globalThis.IntersectionObserver = class {
    constructor(callback) { this.callback = callback }
    observe() { this.callback([{ isIntersecting: true }]) }
    disconnect() { observerDisconnected = true }
  }
  t.after(() => {
    if (original) Object.defineProperty(globalThis, 'IntersectionObserver', original)
    else delete globalThis.IntersectionObserver
  })
  const { state, key } = harness(t, 360)
  const children = ranges.usageRanges.map((_, index) => ({ offsetTop: index * 34, offsetHeight: 34 }))
  state.list.value = { children, scrollTop: 0, clientHeight: 102, focus(options) { focus = options } }
  await vue.nextTick()
  assert.deepEqual(focus, { preventScroll: true })
  assert.equal(observerDisconnected, true)
  assert.equal(state.list.value.scrollTop, 102)
  key('End'); await vue.nextTick()
  assert.equal(state.list.value.scrollTop, 238)
  key('Home'); await vue.nextTick()
  assert.equal(state.list.value.scrollTop, 0)
})

test('快速范围从按钮左边缘向右展开，不显示搜索，只有选中七天才说明数据保留期限', async () => {
  const { descriptor } = parse(readFileSync(new URL(path, import.meta.url), 'utf8'))
  const script = compileScript(descriptor, { id: 'range', inlineTemplate: true }).content
  const code = ts.transpileModule(script, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } }).outputText
  const modules = { vue, 'vue-i18n': await import('vue-i18n'), 'lucide-vue-next': icons, '@/utils/monitorTimeRange': ranges }
  const exports = {}
  new Function('require', 'exports', code)(name => modules[name], exports)
  async function render(modelValue, locale) {
    const app = vue.createSSRApp(exports.default, { modelValue })
    app.use(i18n(locale))
    app.component('a-button', { setup: (_, { slots }) => () => vue.h('button', slots.default()) })
    app.component('a-popover', { inheritAttrs: false, setup: (_, { attrs, slots }) => () => {
      assert.equal(attrs.placement, 'bottomLeft')
      return [slots.default(), slots.content()]
    } })
    return renderToString(app)
  }
  const short = await render(15, 'zh-CN')
  assert.match(short, /aria-label="时间范围 最近 15 分钟"/)
  assert.doesNotMatch(short, /<input|role="combobox"|搜索快速范围/)
  assert.match(short, /aria-haspopup="listbox"/)
  assert.match(short, /role="listbox" tabindex="-1"[^>]+aria-activedescendant="[^"]+-15"/)
  assert.equal(short.match(/role="option"/g).length, 10)
  assert.match(short, /role="option" aria-selected="true"[^>]*>最近 15 分钟/)
  assert.equal(short.match(/aria-selected="true"/g).length, 1)
  assert.doesNotMatch(short, /最多保留/)
  assert.match(await render(10080, 'zh-CN'), /最多保留最近 3 天的数据/)
  const english = await render(10080, 'en-US')
  assert.doesNotMatch(english, /<input|Search quick ranges/)
  assert.match(english, /Only the last 3 days of data are retained/)
})

test('系统、节点、应用偏好独立，切换用户或项目恢复原选择且存储不可用时仍可操作', t => {
  const data = new Map(), scope = vue.effectScope()
  const original = Object.getOwnPropertyDescriptor(globalThis, 'localStorage')
  Object.defineProperty(globalThis, 'localStorage', { configurable: true, value: {
    getItem: key => data.get(key), setItem: (key, value) => data.set(key, value),
  } })
  t.after(() => {
    scope.stop()
    if (original) Object.defineProperty(globalThis, 'localStorage', original)
    else delete globalThis.localStorage
  })
  const auth = vue.reactive({ user: { id: 'alice', project_id: 'one' } })
  const system = scope.run(() => ranges.useMonitorMinutes(auth, 'system'))
  const node = scope.run(() => ranges.useMonitorMinutes(auth, 'node'))
  assert.equal(system.value, 15)
  system.value = 10080
  node.value = 60
  assert.equal(ranges.usagePreference('alice', 'one').read(), 15)
  auth.user = { id: 'alice', project_id: 'two' }
  assert.equal(system.value, 15)
  system.value = 5
  auth.user = { id: 'bob', project_id: 'one' }
  assert.equal(node.value, 15)
  auth.user = { id: 'alice', project_id: 'one' }
  assert.equal(system.value, 10080)
  assert.equal(node.value, 60)
  Object.defineProperty(globalThis, 'localStorage', { configurable: true, get() { throw Error('unavailable') } })
  auth.user = { id: 'alice', project_id: 'two' }
  assert.equal(system.value, 15)
  system.value = 720
  assert.equal(system.value, 720)
})
