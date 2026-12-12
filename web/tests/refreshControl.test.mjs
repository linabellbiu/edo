import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { compileScript, compileTemplate, parse } from '@vue/compiler-sfc'
import ts from 'typescript'
import * as vue from 'vue'
import { loadFrontend } from './acceptanceHarness.mjs'

function loadModule(source, modules) {
  const output = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022, esModuleInterop: true } }).outputText
  const module = { exports: {} }
  new Function('require', 'module', 'exports', output)(name => modules[name] || {}, module, module.exports)
  return module.exports
}

function harness(t, overrides = {}) {
  const props = vue.reactive({ modelValue: 'auto', refreshing: false, disabled: false, refreshDisabled: false, errors: {}, pending: {}, labels: {}, ...overrides }), events = []
  let focused
  const { refreshControlZh } = loadFrontend('../src/locales/refreshControl.ts')
  const translate = (key, values = {}) => (refreshControlZh[key.replace('refreshControl.', '')] || key).replace(/\{(\w+)\}/g, (_match, name) => values[name] ?? '')
  const preferences = loadFrontend('../src/utils/applicationBrowsingPreferences.ts')
  const icons = Object.fromEntries(['AlertCircle', 'ChevronDown', 'RefreshCw'].map(name => [name, { inheritAttrs: false, setup(_props, { attrs }) { return () => vue.h('svg', { ...attrs, 'data-icon': name }) } }]))
  const descriptor = parse(readFileSync(new URL('../src/components/RefreshControl.vue', import.meta.url), 'utf8')).descriptor
  const script = compileScript(descriptor, { id: 'refresh-control-test' })
  const component = loadModule(script.content, { vue, 'vue-i18n': { useI18n: () => ({ t: translate }) }, 'lucide-vue-next': icons, '@/utils/applicationBrowsingPreferences': preferences }).default
  const template = compileTemplate({ source: descriptor.template.content, filename: 'RefreshControl.vue', id: 'refresh-control-test', compilerOptions: { bindingMetadata: script.bindings } })
  assert.deepEqual(template.errors, [])
  component.render = loadModule(template.code, { vue }).render
  const remove = node => { if (node.parent) node.parent.children.splice(node.parent.children.indexOf(node), 1) }
  const isMenuItem = node => ['menuitem', 'menuitemradio'].includes(node.props?.role)
  const descendants = node => (node.children || []).flatMap(child => [child, ...descendants(child)])
  function element(type) {
    return { type, props: {}, children: [], focus() { focused = this }, getAttribute(name) { return this.props[name] === undefined ? null : String(this.props[name]) }, querySelectorAll() { return descendants(this).filter(isMenuItem) }, closest() { let node = this; while (node) { if (isMenuItem(node)) return node; node = node.parent } return null }, click() { this.props.onClick?.({ type: 'click', target: this, preventDefault() {}, stopPropagation() {} }) } }
  }
  const renderer = vue.createRenderer({
    createElement: element, createText: text => ({ type: 'text', text, children: [] }), createComment: text => ({ type: 'comment', text, children: [] }),
    patchProp(node, key, _previous, value) { node.props[key] = value }, setText(node, text) { node.text = text }, setElementText(node, text) { node.text = text; node.children = [] },
    parentNode: node => node.parent, nextSibling(node) { const siblings = node.parent?.children || []; return siblings[siblings.indexOf(node) + 1] || null }, remove,
    insert(node, parent, anchor) { remove(node); node.parent = parent; const index = anchor ? parent.children.indexOf(anchor) : -1; if (index < 0) parent.children.push(node); else parent.children.splice(index, 0, node) },
  })
  const app = renderer.createApp({ setup() { return () => vue.h(component, { ...props, 'onUpdate:modelValue': mode => { events.push({ name: 'mode', mode }); props.modelValue = mode }, onRefresh: () => events.push({ name: 'refresh' }), onRetry: keys => events.push({ name: 'retry', keys }) }) } })
  app.component('a-button', { inheritAttrs: false, props: ['disabled'], setup(buttonProps, { attrs, slots }) { return () => vue.h('button', { ...attrs, disabled: buttonProps.disabled }, slots.default?.()) } })
  app.component('a-dropdown', { props: ['open', 'disabled'], emits: ['openChange'], setup(dropdownProps, { slots, emit }) { return () => vue.h('div', { class: 'test-dropdown' }, [vue.cloneVNode(slots.default()[0], { onClick: () => { if (!dropdownProps.disabled) emit('openChange', !dropdownProps.open) } }), dropdownProps.open ? slots.overlay?.() : null]) } })
  const menuContext = Symbol('menu')
  app.component('a-menu', { props: ['selectedKeys'], emits: ['click'], setup(menuProps, { slots, emit, attrs }) { vue.provide(menuContext, { selected: () => menuProps.selectedKeys, click: key => emit('click', { key }) }); return () => vue.h('ul', { ...attrs, role: 'menu' }, slots.default?.()) } })
  app.component('a-menu-item', { inheritAttrs: false, props: ['disabled'], setup(itemProps, { attrs, slots }) { const menu = vue.inject(menuContext), key = vue.getCurrentInstance().vnode.key; return () => vue.h('li', { ...attrs, role: attrs.role || 'menuitem', 'data-key': key, 'aria-disabled': Boolean(itemProps.disabled), 'aria-selected': menu.selected().includes(key), onClick() { if (!itemProps.disabled) menu.click(key) } }, slots.default?.()) } })
  app.component('a-menu-divider', { setup() { return () => vue.h('hr') } })
  app.component('a-menu-item-group', { props: ['title'], setup(groupProps, { slots }) { return () => vue.h('li', { role: 'group', 'aria-label': groupProps.title }, slots.default?.()) } })
  const root = { children: [] }
  app.mount(root)
  t.after(() => app.unmount())
  const all = (predicate, node = root) => [...(predicate(node) ? [node] : []), ...(node.children || []).flatMap(child => all(predicate, child))]
  const find = predicate => { const node = all(predicate)[0]; assert.ok(node, '未找到要操作的控件'); return node }
  const text = node => `${node.text || ''}${(node.children || []).filter(child => child.type !== 'comment').map(text).join('')}`
  async function click(node) { if (!node.props.disabled && !node.props['aria-disabled']) node.props.onClick?.({ type: 'click', preventDefault() {}, stopPropagation() {} }); await vue.nextTick() }
  async function keydown(node, key) {
    const event = { target: node, key, stopped: false, preventDefault() {}, stopPropagation() { this.stopped = true } }
    for (let current = node; current; current = current.parent) { await current.props?.onKeydown?.(event); if (event.stopped) break }
    await vue.nextTick()
  }
  const main = () => find(node => node.type === 'button' && node.props.class?.includes('refresh-control-main'))
  const toggle = () => find(node => node.type === 'button' && node.props.class?.includes('refresh-control-toggle'))
  const item = key => find(node => node.props?.['data-key'] === key)
  return { props, events, root, all, find, text, click, keydown, focused: () => focused, main, toggle, item }
}

test('正常状态只显示分体图标按钮，下拉真实选择频率并显示选中项', async t => {
  const h = harness(t)
  assert.equal(h.text(h.root), '')
  assert.equal(h.main().props['aria-label'], '刷新')
  assert.equal(h.toggle().props['aria-label'], '刷新频率：Auto')
  assert.equal(h.all(node => node.props?.['data-icon'] === 'AlertCircle').length, 0)
  await h.click(h.main())
  assert.deepEqual(h.events, [{ name: 'refresh' }])
  await h.click(h.toggle())
  assert.equal(h.toggle().props['aria-expanded'], true)
  assert.deepEqual(h.all(node => node.props?.role === 'menuitemradio').map(node => h.text(node)), ['关', 'Auto', '5s', '10s', '30s', '1m', '5m', '15m', '30m', '1h', '2h', '1d'])
  assert.equal(h.item('auto').props['aria-selected'], true)
  assert.equal(h.item('auto').props['aria-checked'], true)
  await h.click(h.item('5s'))
  assert.deepEqual(h.events.at(-1), { name: 'mode', mode: '5s' })
  assert.equal(h.toggle().props['aria-expanded'], false)
  assert.equal(h.toggle().props['aria-label'], '刷新频率：5s')
  await h.click(h.toggle())
  assert.equal(h.item('5s').props['aria-selected'], true)
  await h.click(h.item('5s'))
  assert.equal(h.events.length, 2, '重复选中不触发多余调度')
})

test('全局禁用关闭并禁止菜单和刷新，refreshDisabled 只禁止主刷新按钮', async t => {
  const h = harness(t, { refreshDisabled: true })
  assert.equal(h.main().props.disabled, true)
  await h.click(h.main()); assert.deepEqual(h.events, [])
  await h.click(h.toggle()); await h.click(h.item('off'))
  assert.deepEqual(h.events, [{ name: 'mode', mode: 'off' }])
  await h.click(h.toggle())
  h.props.disabled = true
  await vue.nextTick()
  assert.equal(h.toggle().props.disabled, true)
  assert.equal(h.toggle().props['aria-expanded'], false)
  await h.click(h.main()); await h.click(h.toggle())
  assert.equal(h.events.length, 1)
  h.props.disabled = false; h.props.refreshDisabled = false
  await vue.nextTick(); await h.click(h.main())
  assert.deepEqual(h.events.at(-1), { name: 'refresh' })
})

test('后台 pending 不旋转，只有显式手动刷新状态旋转并禁止重复刷新', async t => {
  const h = harness(t, { pending: { applications: true } })
  assert.ok(!h.main().props.class?.includes('is-busy'))
  assert.equal(h.main().props['aria-busy'], false)
  h.props.refreshing = true; await vue.nextTick()
  assert.ok(h.main().props.class.includes('is-busy'))
  assert.equal(h.main().props['aria-busy'], true)
  await h.click(h.main()); assert.deepEqual(h.events, [])
  await h.click(h.toggle()); await h.click(h.item('30s'))
  assert.deepEqual(h.events, [{ name: 'mode', mode: '30s' }])
})

test('下拉支持方向键和首尾导航、空格选择、Escape 返回触发按钮，选中项提供可访问状态', async t => {
  const h = harness(t)
  await h.keydown(h.toggle(), 'ArrowDown')
  assert.equal(h.toggle().props['aria-expanded'], true)
  assert.equal(h.focused(), h.item('off'))
  await h.keydown(h.item('off'), 'End')
  assert.equal(h.focused(), h.item('1d'))
  await h.keydown(h.item('1d'), 'Home')
  assert.equal(h.focused(), h.item('off'))
  await h.keydown(h.item('off'), 'ArrowUp')
  assert.equal(h.focused(), h.item('1d'))
  await h.keydown(h.item('1d'), ' ')
  assert.deepEqual(h.events, [{ name: 'mode', mode: '1d' }])
  assert.equal(h.toggle().props['aria-expanded'], false)
  assert.equal(h.focused(), h.toggle())
  await h.keydown(h.toggle(), 'ArrowUp')
  assert.equal(h.item('1d').props['aria-checked'], true)
  await h.keydown(h.item('1d'), 'Escape')
  assert.equal(h.toggle().props['aria-expanded'], false)
  assert.equal(h.focused(), h.toggle())
})

test('真实错误在同一菜单保留完整诊断，按错误分组并只重试当前未在读取的资源', async t => {
  const h = harness(t, { errors: { applications: '应用读取失败：权限已变化', runs: '暂时无法读取', deployments: '暂时无法读取' }, pending: { runs: true }, labels: { applications: '应用', runs: '流水线记录', deployments: '部署记录' }, refreshDisabled: true })
  assert.equal(h.all(node => node.props?.['data-icon'] === 'AlertCircle').length, 1)
  assert.ok(h.main().props['aria-label'].includes('3 项资源读取失败'))
  assert.ok(h.main().props.class.includes('has-errors'))
  await h.click(h.toggle())
  assert.ok(h.text(h.item('retry:0')).includes('应用读取失败：权限已变化'))
  assert.ok(h.text(h.item('retry:1')).includes('流水线记录、部署记录'))
  assert.equal(h.all(node => node.props?.['data-key']?.startsWith('retry:')).length, 3)
  await h.click(h.item('retry:1'))
  assert.deepEqual(h.events, [{ name: 'retry', keys: ['deployments'] }])
  h.props.pending.deployments = true; await vue.nextTick()
  assert.equal(h.item('retry:1').props['aria-disabled'], true)
  assert.ok(h.text(h.item('retry:1')).includes('正在重试'))
  await h.click(h.item('retry:1')); assert.equal(h.events.length, 1)
  await h.click(h.item('retry:all'))
  assert.deepEqual(h.events.at(-1), { name: 'retry', keys: ['applications'] })
  h.props.errors = {}; await vue.nextTick()
  assert.equal(h.all(node => node.props?.['data-key']?.startsWith('retry:')).length, 0)
  assert.equal(h.all(node => node.props?.['data-icon'] === 'AlertCircle').length, 0)
})
