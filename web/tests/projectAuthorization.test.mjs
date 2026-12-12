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

const { projectAuthorizationZh } = loadFrontend('../src/locales/projectAuthorization.ts')
const { workspaceZh } = loadFrontend('../src/locales/workspace.ts')
const { projectInfrastructureAuthorizationZh } = loadFrontend('../src/locales/projectInfrastructureAuthorization.ts')
const translate = (key, params = {}) => {
  const text = key.startsWith('projectInfrastructureAuthorization.') ? projectInfrastructureAuthorizationZh[key.slice('projectInfrastructureAuthorization.'.length)] : key.startsWith('projectAuthorization.') ? projectAuthorizationZh[key.slice(21)] : workspaceZh[key.replace('workspace.', '')]
  return (text || key).replace(/\{(\w+)\}/g, (part, name) => params[name] ?? part)
}
const snapshot = (mode = 'inherited', revision = 'revision-a') => ({
  mode, revision,
  members: [{ user_id: 'member-a', role_ids: ['reader'], allow: [], deny: ['application.delete'] }],
  roles: [{ id: 'reader', name: 'reader', display_name: '只读角色', permissions: ['application.read'] }, { id: 'editor', name: 'editor', display_name: '编辑角色', permissions: ['application.update'] }],
  catalog: ['read', 'update', 'delete'].map(action => ({ code: `application.${action}`, resource: 'application', resource_name: '应用', action, action_name: action, description: `应用 ${action}` })),
})
const projectDetail = (id = 'project/a') => ({
  project: { id, name: '交付项目', description: '', is_active: true },
  members: [{ user_id: 'member-a', username: 'member_a', nickname: '成员甲' }], users: [], roles: [], catalog: [], permissions: ['project.member.update'],
})
const deferred = () => { let resolve, reject; const promise = new Promise((yes, no) => { resolve = yes; reject = no }); return { promise, resolve, reject } }
const settle = async () => { for (let i = 0; i < 8; i++) await Promise.resolve(); await vue.nextTick() }
const failure = status => new axios.AxiosError('请求失败', undefined, undefined, undefined, { status, data: { message: `安全业务提示 ${status}` } })
const descriptor = parse(readFileSync(new URL('../src/views/ProjectsView.vue', import.meta.url), 'utf8')).descriptor
const script = compileScript(descriptor, { id: 'project-authorization' })
const template = compileTemplate({ source: descriptor.template.content, filename: 'ProjectsView.vue', id: 'project-authorization', compilerOptions: { bindingMetadata: script.bindings } })

async function harness(t, { mode = 'inherited', get, getDetail, getProjects, put, permission = true, permissions, platform = [], superuser = false } = {}) {
  const requests = [], confirmations = [], messages = [], events = [], unmounts = [], buttons = [], selects = [], forms = [], infrastructure = []
  const auth = vue.reactive({ user: { id: 'operator', project_id: 'project/a', is_superuser: superuser, permissions: ['project.member.update', ...platform] }, authorizationState: 'ready', canAny: codes => auth.user.is_superuser || codes.some(code => auth.user.permissions.includes(code)) })
  const value = snapshot(mode)
  const client = {
    async get(path, options) {
      requests.push({ method: 'get', path, options })
      if (path === '/projects?scope=manage') return { data: { projects: getProjects?.() ?? [projectDetail().project] } }
      if (path === '/departments') return { data: { departments: [] } }
      if (!path.endsWith('/authorization')) return getDetail ? getDetail(path, options) : { data: { ...projectDetail(decodeURIComponent(path.split('/').at(-1))), ...(permissions ? { permissions } : {}) } }
      return get ? get(path, options) : { data: structuredClone(value) }
    },
    async put(path, body, options) { requests.push({ method: 'put', path, body: structuredClone(body), options }); return put ? put(path, body, options) : { data: {} } },
  }
  const api = loadFrontend('../src/api/projectAuthorization.ts', { '@/api/client': { __esModule: true, default: client } })
  const blank = { render: () => null }, wrapper = { setup(_props, { slots }) { return () => vue.h('section', [slots.actions?.(), slots.default?.()]) } }
  const drawer = { props: ['open'], setup(props, { slots }) { return () => props.open ? vue.h('aside', [slots.default?.(), vue.h('footer', slots.footer?.())]) : null } }
  const modules = {
    vue: { ...vue, onMounted() {}, onBeforeUnmount(fn) { unmounts.push(fn) } }, axios: { __esModule: true, default: axios },
    'vue-i18n': { useI18n: () => ({ t: translate }) },
    'ant-design-vue': { Modal: { confirm(options) { const entry = { ...options, updates: [], destroyed: false }; confirmations.push(entry); return { destroy() { entry.destroyed = true }, update(options) { entry.updates.push(options) } } } }, message: Object.fromEntries(['error', 'success', 'info'].map(kind => [kind, value => messages.push({ kind, value })])) },
    'lucide-vue-next': Object.fromEntries(['Plus', 'RefreshCw', 'FolderInput'].map(key => [key, () => vue.h('span')])),
    '@/api/client': { __esModule: true, default: client }, '@/api/projectAuthorization': api,
    '@/api/resources': loadFrontend('../src/api/resources.ts', { axios: { __esModule: true, default: axios } }),
    '@/stores/auth': { useAuthStore: () => auth },
    '@/components/PageToolbar.vue': { __esModule: true, default: wrapper },
    '@/components/ResourceTable.vue': { __esModule: true, default: { props: ['rows'], setup(props, { slots }) {
      return () => vue.h('section', props.rows.map(row => vue.h('div', [slots['cell-name']?.({ row }), slots.actions?.({ row })])))
    } } },
    '@/components/ResourceDetailDrawer.vue': { __esModule: true, default: wrapper },
    '@/components/PermissionPreview.vue': { __esModule: true, default: blank },
    '@/components/ApplicationProjectAssignmentModal.vue': { __esModule: true, default: blank },
    '@/components/ProjectResourcesDrawer.vue': { __esModule: true, default: blank },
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
  if (!permission) state.selected.value.permissions = []
  if (permissions) state.selected.value.permissions = permissions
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

test('唯一项目权限入口受成员管理权限保护，预览不写入且角色使用自身名称', async t => {
  const h = await harness(t)
  await h.render(); assert.equal(h.buttons.filter(item => item.label === '项目权限').length, 1)
  await h.click('项目权限')
  assert.deepEqual(h.requests.map(item => [item.method, item.path]), [['get', '/projects/project%2Fa/authorization']])
  assert.equal(h.state.authorizationSnapshot.value.mode, 'inherited')
  await h.render()
  const roleSelect = h.selects.find(item => item.ariaLabel === '成员甲（member_a） · 项目角色')
  assert.deepEqual(roleSelect.options.map(item => item.label), ['只读角色', '编辑角色'])
  assert.deepEqual(h.state.authorizationPermissionOptions.value.map(item => item.value), ['application.read', 'application.update', 'application.delete'])
  h.state.authorizationDraft.value[0].role_ids.push('editor')
  assert.deepEqual(h.state.authorizationSnapshot.value.members[0].role_ids, ['reader'])
  const denied = await harness(t, { permission: false })
  await denied.render(); assert.equal(denied.buttons.some(item => item.label === '项目权限'), false)
  denied.state.showAuthorization(); denied.state.saveAuthorization(); assert.equal(denied.requests.length, 0)
})

test('继承预览只在居中启用确认后写入，取消确认不写入', async t => {
  const h = await harness(t)
  await h.click('项目权限'); await h.click('启用项目独立授权')
  const confirmation = h.confirmations[0]
  assert.equal(confirmation.centered, true); assert.equal(confirmation.title, '启用项目独立授权')
  const text = await renderToString(vue.createSSRApp({ render: () => confirmation.content }))
  for (const label of ['交付项目', '不再跟随用户全局业务角色和个人允许', '平台与基础设施管理权限不变', '全局个人拒绝继续生效']) assert.ok(text.includes(label), label)
  confirmation.onCancel(); assert.equal(h.state.authorizationConfirming.value, false)
  assert.equal(h.requests.filter(item => item.method === 'put').length, 0)
})

test('保存固定准确项目、revision 和完整成员草稿，阻止重复提交并保持提交时快照', async t => {
  const pending = deferred(), h = await harness(t, { put: () => pending.promise })
  await h.click('项目权限')
  h.state.authorizationDraft.value[0] = { user_id: 'member-a', role_ids: ['reader', 'editor'], allow: ['application.update'], deny: ['application.delete'] }
  await h.click('启用项目独立授权')
  const confirmation = h.confirmations[0], saved = confirmation.onOk()
  assert.equal(h.state.authorizationSaving.value, true)
  h.state.saveAuthorization(); await confirmation.onOk()
  h.state.authorizationDraft.value[0].role_ids = []
  const writes = h.requests.filter(item => item.method === 'put')
  assert.equal(writes.length, 1)
  assert.equal(writes[0].path, '/projects/project%2Fa/authorization')
  assert.deepEqual(writes[0].body, { revision: 'revision-a', members: [{ user_id: 'member-a', role_ids: ['reader', 'editor'], allow: ['application.update'], deny: ['application.delete'] }] })
  assert.ok(confirmation.updates.some(value => value.cancelButtonProps.disabled))
  pending.resolve({ data: {} }); await saved
  assert.equal(h.state.authorizationOpen.value, false)
  assert.deepEqual(h.events, [{ type: 'edo:permissions-stale', project: 'project/a' }])
  assert.ok(h.messages.some(item => item.value === '项目权限已保存'))
})

test('独立模式允许保存相同权限，并使用正常保存确认', async t => {
  const h = await harness(t, { mode: 'independent' })
  await h.click('项目权限'); assert.equal(h.state.authorizationDirty.value, false)
  await h.click('保存'); assert.equal(h.confirmations[0].title, '保存项目权限？')
  await h.confirmations[0].onOk(); assert.equal(h.requests.filter(item => item.method === 'put').length, 1)
})

test('409 保留草稿并阻止重复保存，显式重读先确认再替换成员名单和版本', async t => {
  let reads = 0
  const h = await harness(t, { put: async () => { throw failure(409) }, get: async () => {
    const value = snapshot('inherited', ++reads === 1 ? 'revision-a' : 'revision-b')
    if (reads > 1) value.members = [{ user_id: 'new-member', role_ids: [], allow: [], deny: [] }]
    return { data: value }
  } })
  await h.click('项目权限'); h.state.authorizationDraft.value[0].allow = ['application.update']
  await h.click('启用项目独立授权'); await h.confirmations[0].onOk()
  assert.equal(h.state.authorizationError.value, '安全业务提示 409')
  assert.equal(h.state.authorizationConflict.value, true)
  assert.deepEqual(h.state.authorizationDraft.value[0].allow, ['application.update'])
  assert.equal(h.state.authorizationSnapshot.value.revision, 'revision-a')
  h.state.saveAuthorization(); assert.equal(h.confirmations.length, 1)
  await h.click('重新读取'); h.confirmations[1].onCancel(); assert.equal(reads, 1)
  await h.click('重新读取'); await h.confirmations[2].onOk()
  assert.equal(h.state.authorizationSnapshot.value.revision, 'revision-b')
  assert.deepEqual(h.state.authorizationDraft.value.map(item => item.user_id), ['new-member'])
  assert.equal(h.state.authorizationConflict.value, false)
})

test('400 和 403 显示后端提示，不清空草稿也不重放保存', async t => {
  for (const status of [400, 403]) {
    const h = await harness(t, { put: async () => { throw failure(status) } })
    await h.click('项目权限'); h.state.authorizationDraft.value[0].role_ids = ['editor']
    await h.click('启用项目独立授权'); await h.confirmations[0].onOk()
    assert.equal(h.state.authorizationError.value, `安全业务提示 ${status}`)
    assert.equal(h.state.authorizationOpen.value, true)
    assert.deepEqual(h.state.authorizationDraft.value[0].role_ids, ['editor'])
    assert.equal(h.requests.filter(item => item.method === 'put').length, 1)
    assert.equal(h.state.authorizationSaving.value, false)
  }
})

test('关闭读取中抽屉会中止请求，迟到结果不能恢复旧授权', async t => {
  const pending = deferred(), h = await harness(t, { get: () => pending.promise })
  await h.click('项目权限'); const signal = h.requests[0].options.signal
  h.state.closeAuthorization(); assert.equal(signal.aborted, true)
  pending.resolve({ data: snapshot() }); await settle()
  assert.equal(h.state.authorizationSnapshot.value, undefined); assert.equal(h.state.authorizationOpen.value, false)
  assert.equal(h.state.authorizationError.value, '')
})

test('身份、项目、成员管理权限变化与卸载均取消旧读取和确认', async t => {
  const changes = [h => { h.auth.user.id = 'other' }, h => { h.auth.user.project_id = 'project-b' }, h => { h.auth.user.permissions = [] }, h => { h.state.selected.value.permissions = [] }, h => { h.state.selected.value = projectDetail('project-b') }, h => h.unmount()]
  for (const change of changes) {
    const pending = deferred(), h = await harness(t, { get: () => pending.promise })
    await h.click('项目权限'); const signal = h.requests[0].options.signal
    change(h); pending.resolve({ data: snapshot() }); await settle()
    assert.equal(signal.aborted, true)
    assert.equal(h.state.authorizationOpen.value, false); assert.equal(h.state.authorizationDraft.value.length, 0)
  }
  const h = await harness(t)
  await h.click('项目权限'); await h.click('启用项目独立授权')
  h.auth.authorizationState = 'checking'
  assert.equal(h.confirmations[0].destroyed, true)
  await h.confirmations[0].onOk(); assert.equal(h.requests.filter(item => item.method === 'put').length, 0)
})

test('成员名单更新会作废旧确认并重读，保存使用新名单和新 revision', async t => {
  let count = 0
  const h = await harness(t, { get: async () => {
    const value = snapshot('independent', `revision-${++count}`)
    if (count > 1) value.members.push({ user_id: 'member-b', role_ids: [], allow: [], deny: [] })
    return { data: value }
  } })
  await h.click('项目权限'); await h.click('保存')
  const oldConfirmation = h.confirmations[0]
  h.state.selected.value.members.push({ user_id: 'member-b', username: 'member_b', nickname: '成员乙' })
  await settle()
  assert.equal(oldConfirmation.destroyed, true)
  await oldConfirmation.onOk(); assert.equal(h.requests.filter(item => item.method === 'put').length, 0)
  await h.click('保存'); await h.confirmations[1].onOk()
  const write = h.requests.find(item => item.method === 'put')
  assert.equal(write.body.revision, 'revision-2')
  assert.deepEqual(write.body.members.map(item => item.user_id), ['member-a', 'member-b'])
})

test('重读失败保留内容但阻止旧名单保存，可独立重试', async t => {
  let reads = 0
  const h = await harness(t, { get: async () => { if (++reads === 2) throw failure(403); return { data: snapshot('independent', `revision-${reads}`) } } })
  await h.click('项目权限'); await h.click('重新读取')
  assert.equal(h.state.authorizationError.value, '安全业务提示 403')
  assert.equal(h.state.authorizationSnapshot.value.revision, 'revision-1')
  assert.equal(h.state.authorizationConflict.value, true)
  h.state.saveAuthorization(); assert.equal(h.confirmations.length, 0)
  await h.click('重新读取'); assert.equal(h.state.authorizationSnapshot.value.revision, 'revision-3')
})

test('保存期间身份失效会中止请求，迟到成功不提示保存成功或覆盖新范围', async t => {
  const pending = deferred(), h = await harness(t, { put: () => pending.promise })
  await h.click('项目权限'); await h.click('启用项目独立授权')
  const saved = h.confirmations[0].onOk(), write = h.requests.find(item => item.method === 'put')
  h.auth.user.project_id = 'other-project'
  assert.equal(write.options.signal.aborted, true)
  pending.resolve({ data: {} }); await saved
  assert.equal(h.state.authorizationOpen.value, false)
  assert.equal(h.messages.length, 0); assert.equal(h.events.length, 0)
})

test('预览读取取消不会伪报业务错误，首次失败可直接重新读取', async t => {
  let reads = 0
  const h = await harness(t, { get: async () => {
    if (++reads === 1) throw new axios.CanceledError()
    if (reads === 2) throw failure(403)
    return { data: snapshot() }
  } })
  await h.click('项目权限')
  assert.equal(h.state.authorizationError.value, '')
  assert.equal(h.state.authorizationLoading.value, false)
  await h.click('重新读取')
  assert.equal(h.state.authorizationError.value, '安全业务提示 403')
  assert.equal(h.state.authorizationSnapshot.value, undefined)
  await h.click('重新读取')
  assert.equal(h.state.authorizationSnapshot.value.mode, 'inherited')
  assert.equal(h.requests.filter(item => item.method === 'put').length, 0)
})

test('真实 403 触发临时权限核验时仍展示原业务提示，切换身份后不提示旧错误', async t => {
  for (const switchIdentity of [false, true]) {
    const pending = deferred(), h = await harness(t, { put: () => pending.promise })
    await h.click('项目权限'); await h.click('启用项目独立授权')
    const saving = h.confirmations[0].onOk()
    h.auth.authorizationState = 'checking'
    if (switchIdentity) h.auth.user.id = 'new-operator'
    pending.reject(failure(403)); await saving
    assert.equal(h.state.authorizationOpen.value, !switchIdentity)
    assert.equal(h.state.authorizationError.value, switchIdentity ? '' : '安全业务提示 403')
    assert.deepEqual(h.messages, [])
  }
})

test('checking 和 unavailable 仅暂停同身份工作区，恢复等价资料不清空详情、草稿或重读授权', async t => {
  for (const state of ['checking', 'unavailable']) {
    const h = await harness(t)
    await h.click('项目权限')
    h.state.authorizationDraft.value[0].allow = ['application.update']
    h.state.formOpen.value = true; h.state.form.name = '未保存名称'
    h.state.rows.value = [projectDetail().project]
    const detail = h.state.selected.value, draft = h.state.authorizationDraft.value, snapshot = h.state.authorizationSnapshot.value
    await h.click('启用项目独立授权')
    await h.render(); const selectCount = h.selects.length
    const confirmation = h.confirmations[0]
    h.auth.authorizationState = state
    assert.equal(confirmation.destroyed, true)
    assert.equal(h.state.open.value, true); assert.equal(h.state.selected.value, detail)
    assert.equal(h.state.authorizationOpen.value, true)
    assert.equal(h.state.authorizationDraft.value, draft); assert.equal(h.state.authorizationSnapshot.value, snapshot)
    assert.equal(h.state.formOpen.value, true); assert.equal(h.state.form.name, '未保存名称')
    assert.equal(h.state.rows.value.length, 1)
    await h.render()
    assert.equal(h.buttons.find(item => item.label === '重新读取').node.props.disabled, true)
    assert.ok(h.forms.length > 0 && h.forms.every(form => form.disabled))
    assert.equal(h.selects.length, selectCount)
    assert.equal(h.selects.find(item => item.ariaLabel === workspaceZh.user).disabled, true)
    h.state.reloadAuthorization(); h.state.saveAuthorization(); await confirmation.onOk()
    assert.equal(h.requests.length, 1)
    h.auth.user = { ...h.auth.user, permissions: [...h.auth.user.permissions] }
    h.auth.authorizationState = 'ready'; await settle()
    assert.equal(h.state.authorizationDraft.value, draft); assert.equal(h.state.authorizationSnapshot.value, snapshot)
    assert.equal(h.state.selected.value, detail)
    assert.deepEqual(draft[0].allow, ['application.update'])
    assert.equal(h.requests.filter(item => item.path.endsWith('/authorization')).length, 1)
    assert.equal(h.requests.filter(item => item.method === 'put').length, 0)
    assert.equal(h.state.authorizationConflict.value, false)
    await h.render(); assert.notEqual(h.buttons.find(item => item.label === '启用项目独立授权').node.props.disabled, true)
  }
})

test('临时核验中止首次授权读取，恢复后只重读无快照的授权并丢弃迟到响应', async t => {
  const old = deferred(); let reads = 0
  const h = await harness(t, { get: () => ++reads === 1 ? old.promise : Promise.resolve({ data: snapshot('independent', 'current-revision') }) })
  await h.click('项目权限'); const signal = h.requests[0].options.signal
  h.auth.authorizationState = 'checking'
  assert.equal(signal.aborted, true); assert.equal(h.state.authorizationOpen.value, true)
  h.auth.authorizationState = 'ready'; await settle()
  assert.equal(reads, 2); assert.equal(h.state.authorizationSnapshot.value.revision, 'current-revision')
  old.resolve({ data: snapshot('inherited', 'old-revision') }); await settle()
  assert.equal(h.state.authorizationSnapshot.value.revision, 'current-revision')
  assert.equal(h.messages.length, 0)
})

test('临时核验中止已有快照的重读时保留草稿并要求显式重读，不自动覆盖', async t => {
  const old = deferred(); let reads = 0
  const h = await harness(t, { get: () => ++reads === 1 ? Promise.resolve({ data: snapshot() }) : old.promise })
  await h.click('项目权限'); await h.click('重新读取')
  const signal = h.requests.at(-1).options.signal, draft = h.state.authorizationDraft.value
  h.auth.authorizationState = 'checking'; assert.equal(signal.aborted, true)
  h.auth.authorizationState = 'ready'; await settle()
  old.resolve({ data: snapshot('independent', 'late') }); await settle()
  assert.equal(reads, 2); assert.equal(h.state.authorizationDraft.value, draft)
  assert.equal(h.state.authorizationSnapshot.value.revision, 'revision-a')
  assert.equal(h.state.authorizationConflict.value, true)
  h.state.saveAuthorization(); assert.equal(h.requests.filter(item => item.method === 'put').length, 0)
})

test('保存结果未知时 checking 到 ready 不重放写，旧 revision 必须显式重读后才可再次保存', async t => {
  for (const canceled of [false, true]) {
    const pending = deferred(); let reads = 0
    const h = await harness(t, { get: async () => ({ data: snapshot('independent', ++reads === 1 ? 'revision-a' : 'confirmed-revision') }), put: () => pending.promise })
    await h.click('项目权限'); h.state.authorizationDraft.value[0].role_ids = ['editor']
    await h.click('保存'); const confirmation = h.confirmations[0], saving = confirmation.onOk()
    const write = h.requests.find(item => item.method === 'put')
    h.auth.authorizationState = 'checking'
    assert.equal(write.options.signal.aborted, true); assert.equal(confirmation.destroyed, true)
    assert.equal(h.state.authorizationConflict.value, true)
    assert.equal(h.state.authorizationError.value, '保存结果尚未确认，请重新读取当前授权，勿重复提交。')
    assert.deepEqual(h.state.authorizationDraft.value[0].role_ids, ['editor'])
    h.auth.authorizationState = 'ready'; await settle()
    if (canceled) pending.reject(new axios.CanceledError()); else pending.resolve({ data: {} })
    await saving
    assert.equal(h.state.authorizationOpen.value, true); assert.equal(h.state.authorizationSnapshot.value.revision, 'revision-a')
    assert.equal(h.events.length, 0); assert.equal(h.messages.length, 0)
    h.state.saveAuthorization(); await confirmation.onOk()
    assert.equal(h.confirmations.length, 1); assert.equal(h.requests.filter(item => item.method === 'put').length, 1)
    assert.equal(reads, 1)
    await h.click('重新读取'); await h.confirmations[1].onOk()
    assert.equal(h.state.authorizationSnapshot.value.revision, 'confirmed-revision')
    assert.equal(h.state.authorizationConflict.value, false)
    await h.click('保存'); await h.confirmations[2].onOk()
    assert.deepEqual(h.requests.filter(item => item.method === 'put').map(item => item.body.revision), ['revision-a', 'confirmed-revision'])
  }
})

test('核验期间发生真实身份或权限变化仍清空旧授权，不恢复旧草稿或确认', async t => {
  for (const change of [h => { h.auth.user.id = 'other' }, h => { h.auth.user.project_id = 'other' }, h => { h.auth.user.permissions = [] }, h => { h.state.selected.value.permissions = [] }, h => { h.state.selected.value = projectDetail('other') }]) {
    const h = await harness(t)
    await h.click('项目权限'); h.state.authorizationDraft.value[0].allow = ['application.update']
    await h.click('启用项目独立授权'); const confirmation = h.confirmations[0]
    h.auth.authorizationState = 'checking'; change(h)
    h.auth.authorizationState = 'ready'; await settle()
    await confirmation.onOk()
    assert.equal(h.state.authorizationOpen.value, false); assert.equal(h.state.authorizationSnapshot.value, undefined)
    assert.deepEqual(h.state.authorizationDraft.value, [])
    assert.equal(h.requests.filter(item => item.method === 'put').length, 0)
  }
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
  for (const change of [h => { h.auth.user.id = 'other' }, h => { h.auth.user.project_id = 'other' }, h => { h.auth.user.permissions = [] }, h => { h.state.selected.value.permissions = ['project.member.update'] }, h => { h.state.selected.value = projectDetail('other') }, h => h.state.closeDetail()]) {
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
  h.state.selected.value = { ...projectDetail('project-b'), permissions: ['project.resource.read'] }
  await h.click(projectInfrastructureAuthorizationZh.title); await h.render()
  assert.equal(h.infrastructure[0].props.projectId, 'project-b')
  const count = h.requests.length; old.saved(); await settle(); assert.equal(h.requests.length, count)
})

test('临时核验取消未完成的详情读取，迟到结果不会替换已保留的项目或草稿', async t => {
  const pending = deferred(), h = await harness(t, { getDetail: () => pending.promise })
  await h.click('项目权限'); h.state.authorizationDraft.value[0].allow = ['application.update']
  const detail = h.state.selected.value, draft = h.state.authorizationDraft.value
  const reading = h.state.detail('project-b'), request = h.requests.at(-1)
  h.auth.authorizationState = 'checking'
  assert.equal(request.options.signal.aborted, true)
  h.auth.authorizationState = 'ready'; await settle()
  pending.resolve({ data: projectDetail('project-b') }); await reading
  assert.equal(h.state.selected.value, detail); assert.equal(h.state.authorizationDraft.value, draft)
  assert.equal(h.state.authorizationOpen.value, true); assert.equal(h.messages.length, 0)
})

test('关闭重开或切换详情后的迟到拒绝不能写入新授权工作区', async t => {
  for (const switchProject of [false, true]) {
    const pending = deferred(); let reads = 0
    const h = await harness(t, { get: () => ++reads === 1 ? pending.promise : Promise.resolve({ data: snapshot('independent', 'new-workspace') }) })
    await h.click('项目权限')
    if (switchProject) h.state.selected.value = projectDetail('project-b')
    else h.state.closeAuthorization()
    await h.click('项目权限')
    h.auth.authorizationState = 'checking'
    pending.reject(failure(403)); await settle()
    assert.equal(h.state.authorizationError.value, '')
    assert.equal(h.state.authorizationSnapshot.value.revision, 'new-workspace')
    assert.equal(h.messages.length, 0)
    h.auth.authorizationState = 'ready'; await settle()
    assert.equal(h.state.authorizationSnapshot.value.revision, 'new-workspace')
  }
})

test('权限诊断只查已保存的操作权限，切换选择或撤权后丢弃旧结果', async t => {
  const pending = deferred()
  let calls = 0
  const h = await harness(t, { getDetail: () => ++calls === 1 ? pending.promise : { data: { reason: 'global_deny', role_ids: ['reader'], allowed: false, mode: 'independent' } } })
  await h.click('项目权限')
  await h.click('权限诊断')
  h.state.diagnosticUser.value = 'member-a'
  h.state.diagnosticPermission.value = 'application.read'
  h.state.authorizationDraft.value[0].role_ids.push('editor')
  await h.click('检查已保存权限')
  const req = h.requests.at(-1)
  assert.equal(req.path, '/projects/project%2Fa/authorization/diagnosis')
  assert.deepEqual(req.options.params, { user_id: 'member-a', permission: 'application.read' })
  h.state.diagnosticPermission.value = 'application.update'
  assert.equal(req.options.signal.aborted, true)
  pending.resolve({ data: { reason: 'role', allowed: true } })
  await settle()
  assert.equal(h.state.diagnosticResult.value, undefined)
  await h.click('检查已保存权限')
  assert.match(await h.render(), /全局个人拒绝优先/)
  assert.equal(h.requests.some(item => item.method !== 'get'), false)
  h.auth.authorizationState = 'checking'
  await settle()
  assert.equal(h.state.diagnosticResult.value, undefined)
})

const defaultProjects = (current = 'old') => [
  { id: 'old', name: '测试', department_name: '原部门', is_default: current === 'old', is_active: true, can_enter: true, can_inspect: true, can_view_resources: true },
  { id: 'next/project', name: '默认', department_name: '研发部', is_default: current === 'next/project', is_active: true, can_enter: false, can_inspect: false },
  { id: 'disabled', name: '归档', is_default: false, is_active: false, can_enter: false, can_inspect: false },
]
const defaultSetup = async (t, options = {}) => {
  const h = await harness(t, { platform: ['project.default.set'], getProjects: () => defaultProjects(), ...options })
  h.state.closeDetail()
  await h.state.load()
  return h
}
const defaultWrites = h => h.requests.filter(item => item.method === 'put')

test('设为全局默认需要独立平台权限，管理目录不赋予进入、详情或资源权限', async t => {
  const denied = await defaultSetup(t, { platform: ['project.update', 'project.read'] })
  denied.state.selected.value = { ...projectDetail(), permissions: ['project.default.set'] }
  assert.doesNotMatch(await denied.render(), /设为全局默认/)
  denied.state.confirmDefault(denied.state.rows.value[1])
  assert.equal(denied.confirmations.length, 0)
  for (const options of [{ platform: ['project.default.set', 'project.resource.read'] }, { superuser: true, platform: [] }]) {
    const h = await defaultSetup(t, options)
    await h.render()
    for (const label of ['设为全局默认', '进入项目', '详情', 'projectResources.entry']) {
      assert.equal(h.buttons.filter(button => button.label === label).length, 1, label)
    }
    const [old, next, disabled] = h.state.rows.value
    h.state.confirmDefault(old); h.state.confirmDefault(disabled)
    assert.equal(h.confirmations.length, 0)
    await h.state.detail(next.id); h.state.showResources(next)
    assert.equal(h.requests.some(item => item.path.includes('next')), false)
    assert.equal(h.state.resourcesOpen.value, false)
    h.state.rows.value = [next]
    assert.doesNotMatch(await h.render(), /设为全局默认/)
  }
})

test('全局默认确认带项目名称、部门和影响，取消不写入，确认时仅发送一次原默认项目 ID', async t => {
  const pending = deferred()
  let current = 'old'
  const h = await defaultSetup(t, { getProjects: () => defaultProjects(current), put: () => pending.promise })
  h.state.query.value = '默认'
  await h.click('设为全局默认')
  const canceled = h.confirmations[0]
  assert.match(canceled.title, /默认（研发部）/)
  assert.match(canceled.content, /未加入普通项目.*测试.*普通项目.*资源.*成员记录/)
  canceled.onCancel(); await canceled.onOk()
  assert.equal(defaultWrites(h).length, 0)
  await h.click('设为全局默认')
  const confirmation = h.confirmations[1]
  const write = confirmation.onOk()
  await confirmation.onOk()
  assert.equal(defaultWrites(h).length, 1)
  assert.equal(defaultWrites(h)[0].path, '/projects/next%2Fproject/default')
  assert.deepEqual(defaultWrites(h)[0].body, { expected_default_id: 'old' })
  assert.equal(confirmation.updates.at(-1).cancelButtonProps.disabled, true)
  assert.equal(h.state.globalDefault.value.id, 'old')
  current = 'next/project'
  pending.resolve({ data: { project: defaultProjects(current)[1] } }); await write
  assert.equal(h.state.globalDefault.value.id, current)
  assert.deepEqual(h.events.map(event => event.type), ['edo:projects-changed'])
  assert.equal(h.messages.at(-1).kind, 'success')
  assert.doesNotMatch(await h.render(), /设为全局默认/)
})

test('全局默认确认在身份、权限、目标或旧默认变化后不能再提交', async t => {
  for (const change of [
    h => { h.auth.user.id = 'other' },
    h => { h.auth.user.project_id = 'other' },
    h => { h.auth.user.permissions = [] },
    h => { h.auth.authorizationState = 'checking'; h.auth.authorizationState = 'ready' },
    h => { h.state.rows.value[1].is_active = false },
    h => { h.state.rows.value[0].id = 'other' },
    h => h.unmount(),
  ]) {
    const h = await defaultSetup(t)
    await h.click('设为全局默认')
    change(h); await settle()
    await h.confirmations[0].onOk()
    assert.equal(defaultWrites(h).length, 0)
  }
})

test('并发切换默认项目发生冲突后重新读取，迟到响应不回写其他身份', async t => {
  for (const error of [failure(409), failure(503), new axios.AxiosError('已受理', 'EDO_MUTATION_ACKNOWLEDGED')]) {
    let current = 'old'
    const conflict = await defaultSetup(t, { getProjects: () => defaultProjects(current), put: async () => { throw error } })
    await conflict.click('设为全局默认')
    current = 'next/project'
    await conflict.confirmations[0].onOk()
    assert.equal(conflict.state.globalDefault.value.id, current)
    assert.equal(conflict.messages.at(-1).kind, error.code === 'EDO_MUTATION_ACKNOWLEDGED' ? 'info' : 'error')
    assert.deepEqual(conflict.events.map(event => event.type), ['edo:projects-changed'])
    assert.equal(defaultWrites(conflict).length, 1)
  }
  const pending = deferred()
  const late = await defaultSetup(t, { put: () => pending.promise })
  await late.click('设为全局默认')
  const write = late.confirmations[0].onOk()
  late.auth.user.id = 'other'; pending.resolve({ data: {} }); await write
  assert.equal(late.confirmations[0].destroyed, true)
  assert.deepEqual(late.events, []); assert.deepEqual(late.messages, [])
})
