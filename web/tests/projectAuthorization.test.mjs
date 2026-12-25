import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { compileScript, compileTemplate, parse } from '@vue/compiler-sfc'
import { renderToString } from '@vue/server-renderer'
import { Button } from 'ant-design-vue'
import axios from 'axios'
import ts from 'typescript'
import * as vue from 'vue'
import { loadFrontend } from './acceptanceHarness.mjs'

const { workspaceZh } = loadFrontend('../src/locales/workspace.ts')
const { projectResourcesZh } = loadFrontend('../src/locales/projectResources.ts')
const { projectInfrastructureAuthorizationZh } = loadFrontend('../src/locales/projectInfrastructureAuthorization.ts')
const translate = (key, params = {}) => {
  if (key.startsWith('projectResources.')) return projectResourcesZh[key.split('.')[1]] || key
  const text = key.startsWith('projectInfrastructureAuthorization.') ? projectInfrastructureAuthorizationZh[key.slice('projectInfrastructureAuthorization.'.length)] : workspaceZh[key.replace('workspace.', '')]
  return (text || key).replace(/\{(\w+)\}/g, (part, name) => params[name] ?? part)
}
const projectDetail = (id = 'project/a') => ({
  project: { id, name: '交付项目', description: '', is_active: true },
  members: [{ user_id: 'member-a', username: 'member_a', nickname: '成员甲' }], users: [], departments: [],
})
const deferred = () => { let resolve, reject; const promise = new Promise((yes, no) => { resolve = yes; reject = no }); return { promise, resolve, reject } }
const settle = async () => { for (let i = 0; i < 8; i++) await Promise.resolve(); await vue.nextTick() }
const descriptor = parse(readFileSync(new URL('../src/views/ProjectsView.vue', import.meta.url), 'utf8')).descriptor
const script = compileScript(descriptor, { id: 'project-authorization' })
const template = compileTemplate({ source: descriptor.template.content, filename: 'ProjectsView.vue', id: 'project-authorization', compilerOptions: { bindingMetadata: script.bindings } })

async function harness(t, { getDetail, getProjects, permissions = ['project.member.update'], platform = [], superuser = false } = {}) {
  const requests = [], confirmations = [], messages = [], events = [], unmounts = [], buttons = [], selects = [], forms = [], infrastructure = []
  const auth = vue.reactive({ user: { id: 'operator', project_id: 'project/a', is_superuser: superuser, permissions: [...permissions, ...platform] }, authorizationState: 'ready', canAny: codes => auth.user.is_superuser || codes.some(code => auth.user.permissions.includes(code)) })
  const client = {
    async get(path, options) {
      requests.push({ method: 'get', path, options })
      if (path === '/projects?scope=manage') return { data: { projects: getProjects?.() ?? [projectDetail().project] } }
      if (path === '/departments') return { data: { departments: [] } }
      return getDetail ? getDetail(path, options) : { data: projectDetail(decodeURIComponent(path.split('/').at(-1))) }
    },
  }
  const blank = { render: () => null }, wrapper = { setup(_props, { slots }) { return () => vue.h('section', [slots.actions?.(), slots.default?.()]) } }
  const drawer = { props: ['open'], setup(props, { slots }) { return () => props.open ? vue.h('aside', [slots.default?.(), vue.h('footer', slots.footer?.())]) : null } }
  const modules = {
    vue: { ...vue, onMounted() {}, onBeforeUnmount(fn) { unmounts.push(fn) } }, axios: { __esModule: true, default: axios },
    'vue-i18n': { useI18n: () => ({ t: translate }) },
    'ant-design-vue': { Modal: { confirm(options) { const entry = { ...options, updates: [], destroyed: false }; confirmations.push(entry); return { destroy() { entry.destroyed = true }, update(options) { entry.updates.push(options) } } } }, message: Object.fromEntries(['error', 'success', 'info'].map(kind => [kind, value => messages.push({ kind, value })])) },
    'lucide-vue-next': Object.fromEntries(['Plus', 'RefreshCw', 'FolderInput', 'Building2', 'X'].map(key => [key, () => vue.h('span')])),
    '@/api/client': { __esModule: true, default: client },
    '@/api/resources': loadFrontend('../src/api/resources.ts', { axios: { __esModule: true, default: axios } }),
    '@/stores/auth': { useAuthStore: () => auth },
    '@/components/PageToolbar.vue': { __esModule: true, default: wrapper },
    '@/components/ResourceTable.vue': { __esModule: true, default: { props: ['rows'], setup(props, { slots }) {
      return () => vue.h('section', props.rows.map(row => vue.h('div', [slots['cell-name']?.({ row }), slots.actions?.({ row })])))
    } } },
    '@/components/ResourceDetailDrawer.vue': { __esModule: true, default: wrapper },
    '@/components/ApplicationProjectAssignmentModal.vue': { __esModule: true, default: blank },
    '@/components/projects/ProjectResourcesPanel.vue': { __esModule: true, default: { props: ['project'], setup(props) { return () => vue.h('section', { 'data-resource-project': props.project.id }) } } },
    '@/components/projects/ProjectInfrastructureAuthorizationDrawer.vue': { __esModule: true, default: { props: ['open', 'projectId'], emits: ['update:open', 'saved'], setup(props, { emit }) { infrastructure.push({ props, saved: () => emit('saved'), close: () => emit('update:open', false) }); return () => vue.h('aside', { 'data-project': props.projectId }) } } },
  }
  const component = loadFrontend('../src/views/ProjectsView.vue', modules, {
    window: { dispatchEvent: event => events.push({ type: event.type, project: event.detail?.project }) }, localStorage: { getItem: () => auth.user.project_id },
  }).default
  component.render = loadFrontendFromSource(template.code, { vue }).render
  const scope = vue.effectScope()
  const state = scope.run(() => component.setup({}, { expose() {} }))
  t.after(() => { unmounts.forEach(fn => fn()); scope.stop() })
  state.selected.value = projectDetail(); state.open.value = true
  const nativeButton = node => {
    if (node?.type === 'button') return node
    const children = Array.isArray(node) ? node : Array.isArray(node?.children) ? node.children : node?.children?.default?.() || []
    return children.map(nativeButton).find(Boolean)
  }
  const observedButton = { ...Button, setup(props, context) { const render = Button.setup(props, context); return () => { const node = render(); buttons.push({ node: nativeButton(node), label: context.slots.default?.().map(item => item.children || '').join('') }); return node } } }
  async function render() {
    buttons.length = 0; selects.length = 0; forms.length = 0; infrastructure.length = 0
    const app = vue.createSSRApp({ ...component, setup: () => state })
    app.component('a-button', observedButton); app.component('a-drawer', drawer)
    app.component('a-segmented', {
      props: ['value', 'options', 'disabled'], emits: ['update:value'],
      setup(props, { emit }) {
        return () => vue.h('div', props.options.map(option => vue.h(observedButton, {
          disabled: props.disabled, 'aria-pressed': option.value === props.value, onClick: () => emit('update:value', option.value),
        }, () => option.label)))
      },
    })
    for (const name of ['form-item', 'collapse', 'collapse-panel', 'tag']) app.component(`a-${name}`, wrapper)
    app.component('a-form', { props: ['disabled'], setup(props, { slots }) { forms.push(props); return () => vue.h('form', slots.default?.()) } })
    for (const name of ['input-search', 'input', 'textarea', 'switch', 'empty', 'alert']) app.component(`a-${name}`, blank)
    app.component('a-select', { props: ['value', 'options', 'ariaLabel', 'disabled'], setup(props) { selects.push(props); return () => null } })
    return renderToString(app)
  }
  async function click(label) {
    await render()
    const button = buttons.find(item => item.label === label)
    assert.ok(button, `缺少按钮 ${label}`); assert.notEqual(button.node.props.disabled, true, `按钮 ${label} 被禁用`)
    button.node.props.onClick(new Event('click')); await settle()
  }
  return { state, auth, requests, confirmations, messages, events, buttons, selects, forms, infrastructure, click, render, unmount: () => unmounts.forEach(fn => fn()) }
}

// 单独编译模板，事件测试仍通过页面实际渲染的 Ant Button。
function loadFrontendFromSource(source, modules) {
  const output = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } }).outputText
  const module = { exports: {} }
  new Function('require', 'module', 'exports', output)(name => modules[name] || {}, module, module.exports)
  return module.exports
}

test('项目只管理部门与成员，旧授权字段不能恢复角色或授予操作权限', async t => {
  const h = await harness(t, { permissions: [] })
  h.state.selected.value.permissions = ['*']
  h.state.selected.value.roles = [{ id: 'old-role' }]
  assert.doesNotMatch(await h.render(), /添加成员|分配部门|项目权限|我的有效权限|权限诊断|项目角色|projectAuthorization/)
  assert.equal(h.state.can('project.member.update'), false)
  assert.equal(h.state.can('project.update'), false)
  assert.deepEqual(h.requests, [])
})

test('管理员从项目详情查看成员时不查询角色和动作权限', async t => {
  const h = await harness(t, { superuser: true })
  await h.state.detail('project/a')
  const html = await h.render()
  assert.match(html, /已分配部门/)
  assert.match(html, /项目成员/)
  assert.doesNotMatch(html, /项目权限|我的有效权限|权限诊断|项目角色|projectAuthorization/)
  assert.deepEqual(h.requests.map(item => item.path), ['/projects/project%2Fa'])
  h.auth.user.is_superuser = false
  assert.equal(h.state.open.value, false)
  assert.equal(h.state.selected.value, null)
})

test('基础设施授权仅在 ready 且有资源读取权限时提供唯一入口，固定详情项目且保存只刷新读取', async t => {
  const label = projectInfrastructureAuthorizationZh.title, denied = await harness(t)
  await denied.render(); assert.equal(denied.buttons.some(item => item.label === label), false)
  denied.state.showInfrastructureAuthorization(); assert.equal(denied.state.infrastructureOpen.value, false)
  const h = await harness(t, { permissions: ['project.member.update', 'project.resource.read'] })
  await h.render(); assert.equal(h.buttons.filter(item => item.label === label).length, 1)
  await h.click(label); await h.render()
  const drawer = h.infrastructure[0]
  assert.equal(drawer.props.projectId, 'project/a')
  h.auth.authorizationState = 'checking'; await h.render()
  assert.equal(h.buttons.some(item => item.label === label), false)
  assert.equal(h.state.infrastructureOpen.value, true)
  h.auth.user = { ...h.auth.user, permissions: [...h.auth.user.permissions] }
  h.auth.authorizationState = 'ready'; await settle()
  drawer.saved(); await settle()
  assert.ok(h.requests.some(item => item.path === '/projects/project%2Fa'))
  assert.equal(h.requests.filter(item => item.method === 'put').length, 0)
  await h.render(); h.infrastructure[0].close(); await h.render()
  assert.equal(h.infrastructure.length, 0)
})

test('基础设施抽屉在身份、项目、真实权限或关闭变化时卸载，旧抽屉 saved 不能刷新新范围', async t => {
  for (const change of [h => { h.auth.user.id = 'other' }, h => { h.auth.user.project_id = 'other' }, h => { h.auth.user.permissions = [] }, h => { h.auth.user.permissions = ['project.member.update'] }, h => { h.state.selected.value = projectDetail('other') }, h => h.state.closeDetail()]) {
    const h = await harness(t, { permissions: ['project.member.update', 'project.resource.read'] })
    await h.click(projectInfrastructureAuthorizationZh.title); await h.render()
    const drawer = h.infrastructure[0]
    change(h); await settle(); await h.render()
    assert.equal(h.infrastructure.length, 0)
    const count = h.requests.length; drawer.saved(); await settle()
    assert.equal(h.requests.length, count)
    assert.equal(h.state.infrastructureOpen.value, false)
  }
  const h = await harness(t, { permissions: ['project.resource.read'] })
  await h.click(projectInfrastructureAuthorizationZh.title); await h.render(); const old = h.infrastructure[0]
  h.state.selected.value = projectDetail('project-b')
  await h.click(projectInfrastructureAuthorizationZh.title); await h.render()
  assert.equal(h.infrastructure[0].props.projectId, 'project-b')
  const count = h.requests.length; old.saved(); await settle(); assert.equal(h.requests.length, count)
})

test('临时核验取消未完成的详情读取，迟到结果不会替换已保留的项目或草稿', async t => {
  const pending = deferred(), h = await harness(t, { getDetail: () => pending.promise })
  h.state.member.user_id = 'draft-member'
  const detail = h.state.selected.value, draft = h.state.member.user_id
  const reading = h.state.detail('project-b'), request = h.requests.at(-1)
  h.auth.authorizationState = 'checking'
  assert.equal(request.options.signal.aborted, true)
  h.auth.authorizationState = 'ready'; await settle()
  pending.resolve({ data: projectDetail('project-b') }); await reading
  assert.equal(h.state.selected.value, detail); assert.equal(h.state.member.user_id, draft)
  assert.equal(h.state.open.value, true); assert.equal(h.messages.length, 0)
})

test('全局默认项目只显示标识，超管和保留旧权限的用户都不能更换', async t => {
  const getProjects = () => [
    { id: 'global', name: '默认', is_default: true, is_active: true, can_enter: true, can_inspect: true, can_view_resources: true },
    { id: 'ordinary', name: '研发', is_default: false, is_active: true, can_enter: true, can_inspect: true, can_view_resources: true },
  ]
  for (const options of [{ superuser: true }, { platform: ['project.default.set', 'project.resource.read'] }]) {
    const h = await harness(t, { getProjects, ...options })
    h.auth.user.project_id='global'
    h.state.closeDetail()
    await h.state.load()
    const html = await h.render()
    assert.equal(html.match(/默认项目/g)?.length, 1)
    assert.doesNotMatch(html, /设为全局默认|workspace\.setDefault/)
    for (const label of ['进入项目', '详情']) {
      assert.equal(h.buttons.filter(button => button.label === label).length, 2, label)
    }
    assert.equal(h.buttons.some(button => ['资源','关联资源','projectResources.entry'].includes(button.label)), false)
    await h.state.detail('ordinary')
    assert.doesNotMatch(await h.render(), /关联资源|data-resource-project/)
    await h.state.detail('global')
    assert.match(await h.render(), /关联资源/)
    assert.doesNotMatch(await h.render(), /data-resource-project/)
    await h.click('关联资源')
    assert.match(await h.render(), /data-resource-project="global"/)
    await h.click('部门与成员')
    assert.doesNotMatch(await h.render(), /data-resource-project/)
    assert.doesNotMatch(await h.render(), /我的有效权限|项目角色/)
    assert.equal(h.confirmations.length, 0)
    assert.ok(h.requests.every(item => item.method === 'get'))
  }
})

test('管理目录和旧权限不赋予项目进入、详情或资源权限', async t => {
  const h = await harness(t, {
    platform: ['project.default.set', 'project.resource.read'],
    getProjects: () => [{ id: 'restricted', name: '受限', is_active: true, can_enter: false, can_inspect: false, can_view_resources: false }],
  })
  h.state.closeDetail()
  await h.state.load()
  assert.doesNotMatch(await h.render(), /进入项目|详情|关联资源|设为全局默认/)
  const [project] = h.state.rows.value
  await h.state.detail(project.id)
  h.state.useProject(project)
  assert.equal(h.requests.some(item => item.path.includes('restricted')), false)
  assert.equal(h.state.resourcesProject.value, undefined)
})

test('当前项目按管理目录授予资源查看资格，关闭、切换和撤权都退出关联资源', async t => {
  const h = await harness(t, {
    platform: ['project.resource.read'],
    getProjects: () => [{ id: 'project/a', name: '交付项目', is_active: true, can_enter: true, can_inspect: true, can_view_resources: true }],
  })
  await h.state.load()
  await h.click('详情')
  await h.click('关联资源')
  assert.match(await h.render(), /data-resource-project="project\/a"/)
  h.state.closeDetail()
  await h.click('详情')
  assert.equal(h.state.detailTab.value, 'members')
  await h.click('关联资源')
  h.state.rows.value[0].can_view_resources = false
  assert.doesNotMatch(await h.render(), /关联资源|data-resource-project/)
  h.state.rows.value[0].can_view_resources = true
  assert.equal(h.state.detailTab.value, 'members')
  await h.click('关联资源')
  h.auth.user.project_id = 'other'
  assert.equal(h.state.open.value, false)
  assert.doesNotMatch(await h.render(), /关联资源|data-resource-project/)
})
