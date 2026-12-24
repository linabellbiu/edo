import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { compileScript, compileTemplate, parse } from '@vue/compiler-sfc'
import { renderToString } from '@vue/server-renderer'
import { Button, Segmented } from 'ant-design-vue'
import ts from 'typescript'
import * as vue from 'vue'

const transpile = source => ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022, esModuleInterop: true } }).outputText
const loadModule = (source, modules, globals = {}) => {
  const module = { exports: {} }
  new Function('require', 'module', 'exports', ...Object.keys(globals), transpile(source))(name => modules[name] || {}, module, module.exports, ...Object.values(globals))
  return module.exports
}
const { workspaceZh } = loadModule(readFileSync(new URL('../src/locales/workspace.ts', import.meta.url), 'utf8'), {})
const translate = key => workspaceZh[key.replace('workspace.', '')] || key
const detail = (permissions = ['project.member.update', 'application.read']) => ({
  project: { id: 'project-a', name: '交付项目 A', description: '', is_active: true, can_view_resources: true }, permissions,
  members: [{ user_id: 'member-b', direct_access: true, department_access: false, username: 'member_b', nickname: '现有成员' }],
  users: [{ id: 'member-a', username: 'member_a', nickname: '新增成员' }, { id: 'member-b', username: 'member_b', nickname: '现有成员' }],
  roles: [{ id: 'reader', display_name: '只读角色', permissions: ['application.read'] }, { id: 'manager', display_name: '项目管理角色', permissions: ['project.member.update'] }], catalog: [],
})

async function harness(t, { fail = false, permissions, superuser = false, platformPermissions = [], storage = { getItem: () => 'project-a' } } = {}) {
  const requests = [], confirmations = [], buttons = [], errors = []
  const value = detail(permissions), blank = { render: () => null }, icon = () => vue.h('span')
  const table = { setup(props, { slots }) { return () => vue.h('div', (props.rows || []).map(row => vue.h('div', [slots['cell-name']?.({ row }), slots['cell-department_id']?.({ row }), slots['cell-role_name']?.({ row }), slots['cell-grant']?.({row}), slots.actions ? vue.h('div', {class: 'test-table-actions'}, slots.actions({ row })) : null]))) }, props: ['rows'] }
  const wrapper = { setup(_props, { slots }) { return () => vue.h('section', [slots.actions ? vue.h('div', {class: 'test-drawer-actions'}, slots.actions()) : null, slots.default?.()]) } }
  const mutation = async (method, path, body) => { requests.push({ method, path, body }); if (fail) throw new Error('当前无法更新成员'); return { data: {} } }
  const client = { put: (path, body) => mutation('put', path, body), delete: path => mutation('delete', path), get: async () => ({ data: value }) }
  const modules = {
    vue: { ...vue, onMounted() {}, onBeforeUnmount() {} }, 'vue-i18n': { useI18n: () => ({ t: translate }) },
    'ant-design-vue': { Modal: { confirm: options => confirmations.push(options) }, message: { error: error => errors.push(error), success() {} } },
    'lucide-vue-next': { FolderInput: icon, Plus: icon, RefreshCw: icon },
    '@/api/client': { __esModule: true, default: client }, '@/api/resources': { apiErrorMessage: error => error.message, isMutationAcknowledged: error => error?.code === 'EDO_MUTATION_ACKNOWLEDGED' },
    '@/stores/auth': { useAuthStore: () => ({ authorizationState: 'ready', user: { id: 'operator', department_id: 'department-a', project_id: 'project-a', is_superuser: superuser }, canAny: codes => superuser || codes.some(code => platformPermissions.includes(code)) }) },
    '@/components/PageToolbar.vue': { __esModule: true, default: wrapper }, '@/components/ResourceTable.vue': { __esModule: true, default: table },
    '@/components/ResourceDetailDrawer.vue': { __esModule: true, default: wrapper }, '@/components/PermissionPreview.vue': { __esModule: true, default: blank },
    '@/components/projects/ProjectResourcesPanel.vue': { __esModule: true, default: { props: ['project'], setup(props) { return () => vue.h('section', { 'data-linked': props.project.id }) } } },
  }
  const descriptor = parse(readFileSync(new URL('../src/views/ProjectsView.vue', import.meta.url), 'utf8')).descriptor
  const script = compileScript(descriptor, { id: 'member-confirmation' })
  const component = loadModule(script.content, modules, { localStorage: storage, window: { dispatchEvent() {} } }).default
  const template = compileTemplate({ source: descriptor.template.content, filename: 'ProjectsView.vue', id: 'member-confirmation', compilerOptions: { bindingMetadata: script.bindings } })
  component.render = loadModule(template.code, { vue }).render
  const scope = vue.effectScope()
  const state = scope.run(() => component.setup({}, { expose() {} }))
  t.after(() => scope.stop())
  state.rows.value = [value.project]; state.selected.value = value; state.open.value = true
  // 观察 Ant Button 渲染的原生按钮事件，不直接调用成员变更方法。
  const nativeButton = node => {
    if (node?.type === 'button') return node
    const children = Array.isArray(node) ? node : Array.isArray(node?.children) ? node.children : node?.children?.default?.() || []
    return children.map(nativeButton).find(Boolean)
  }
  const observedButton = { ...Button, setup(props, context) {
    const render = Button.setup(props, context)
    return () => { const node = render(); buttons.push({ node: nativeButton(node), label: context.slots.default?.().map(item => item.children || '').join('') }); return node }
  } }
  async function render() {
    buttons.length = 0
    const app = vue.createSSRApp({ ...component, setup: () => state })
    app.component('a-button', observedButton)
    app.component('a-segmented', Segmented)
    app.component('a-tag', {setup(_props, {slots}) {return () => vue.h('span', slots.default?.())}})
    for (const name of ['input-search', 'input', 'alert', 'select', 'drawer', 'form', 'form-item', 'textarea', 'switch']) app.component(`a-${name}`, blank)
    return renderToString(app)
  }
  async function click(label) {
    await render()
    const button = buttons.find(item => item.label === label)
    assert.ok(button, `缺少真实按钮 ${label}`)
    assert.notEqual(button.node.props.disabled, true)
    const event = new Event('click', { cancelable: true })
    button.node.props.onClick(event)
    await vue.nextTick()
  }
  const contentText = async confirmation => renderToString(vue.createSSRApp({ render: () => vue.h('div', [confirmation.content]) }))
  return { state, requests, confirmations, errors, click, render, buttons, contentText }
}

test('真实添加按钮先确认准确项目和用户，取消前没有请求且不附加角色分配', async t => {
  const h = await harness(t)
  h.state.member.user_id = 'member-a'
  await h.click('添加成员')
  assert.equal(h.requests.length, 0); assert.equal(h.confirmations.length, 1)
  assert.equal(h.confirmations[0].title, '确认添加成员？')
  const content = await h.contentText(h.confirmations[0])
  for (const expected of ['交付项目 A', '新增成员', 'member_a']) assert.ok(content.includes(expected), expected)
  assert.equal(h.confirmations[0].okText, '添加成员')
})

test('添加确认后仍使用当时固定的项目和用户，不随当前选择变化', async t => {
  const h = await harness(t)
  h.state.member.user_id = 'member-a'
  await h.click('添加成员')
  const confirmation = h.confirmations[0]
  h.state.selected.value = { ...detail(), project: { id: 'project-z', name: '其他项目' } }
  h.state.member.user_id = 'member-b'
  await confirmation.onOk()
  assert.deepEqual(h.requests, [{ method: 'put', path: '/projects/project-a/members/member-a', body: undefined }])
  assert.equal(h.state.saving.value, false)
})

test('原生移除按钮显示准确用户并采用危险确认，失败不吞错或清空当前详情', async t => {
  const h = await harness(t, { fail: true })
  await h.click('移除成员')
  const confirmation = h.confirmations[0]
  assert.equal(confirmation.title, '确认移除成员？'); assert.equal(confirmation.okType, 'danger')
  const content = await h.contentText(confirmation)
  for (const expected of ['交付项目 A', '现有成员', 'member_b']) assert.ok(content.includes(expected), expected)
  assert.equal(h.requests.length, 0)
  await assert.rejects(confirmation.onOk(), /当前无法更新成员/)
  assert.deepEqual(h.requests, [{ method: 'delete', path: '/projects/project-a/members/member-b', body: undefined }])
  assert.equal(h.state.open.value, true); assert.equal(h.state.selected.value.project.id, 'project-a')
  assert.equal(h.state.saving.value, false); assert.deepEqual(h.errors, ['当前无法更新成员'])
})

test('没有成员管理权限时真实模板不呈现成员变更按钮', async t => {
  const h = await harness(t, { permissions: ['application.read'] })
  await h.render()
  assert.equal(h.buttons.some(item => ['添加成员', '移除成员', '保存'].includes(item.label)), false)
})

test('默认项目显示全局及原名称，普通兜底成员不显示管理工具栏或手动成员操作', async t => {
  const h = await harness(t, {permissions: ['project.update', 'project.member.update', 'project.resource.read']})
  h.state.selected.value.project.is_default = true
  h.state.selected.value.project.department_name = '旧元数据部门'
  const html = await h.render()
  assert.ok(html.includes('全局')); assert.ok(html.includes('交付项目 A')); assert.ok(html.includes('默认项目'))
  assert.ok(!html.includes('旧元数据部门'))
  assert.ok(!html.includes('test-drawer-actions'), '没有管理操作时不产生空工具栏')
  assert.doesNotMatch(html, /projectResources\.title|data-linked/)
  for (const label of ['添加成员', '移除成员', '编辑', 'projectAuthorization.title']) {
    assert.equal(h.buttons.some(item => item.label === label), false, label)
  }
  h.state.member.user_id = 'member-a'
  h.state.addMember(); h.state.removeMember('member-b')
  assert.deepEqual(h.requests, []); assert.deepEqual(h.confirmations, [])
})

test('默认项目资源查看单独授权，不混同全局管理或成员写权限', async t => {
  const h = await harness(t, {platformPermissions: ['project.resource.read']})
  h.state.selected.value.project.is_default = true
  const html = await h.render()
  assert.match(html, /projectResources\.title/)
  assert.doesNotMatch(html, /data-linked|projectInfrastructureAuthorization\.title/)
  h.state.detailTab.value = 'resources'
  assert.match(await h.render(), /data-linked="project-a"/)
  h.state.edit(h.state.selected.value.project)
  assert.equal(h.state.formOpen.value, false)
  assert.deepEqual(h.requests, [])
})

test('项目选择存储不可用时仍可管理成员，不展示资源入口', async t => {
  const h = await harness(t, {superuser: true, storage: { getItem() { throw new Error('存储不可用') } }})
  assert.doesNotMatch(await h.render(), /projectResources\.title|data-linked/)
  assert.ok(h.buttons.some(item => item.label === '移除成员'))
})
test('超管可配置默认项目授权但也不能手动固化自动成员', async t => {
  const h = await harness(t, {superuser: true})
  h.state.selected.value.project.is_default = true
  const html = await h.render()
  assert.ok(html.includes('test-drawer-actions'))
  assert.ok(h.buttons.some(item => item.label === 'projectAuthorization.title'))
  assert.ok(h.buttons.some(item => item.label === '编辑'))
  assert.equal(h.buttons.some(item => ['添加成员', '移除成员'].includes(item.label)), false)
  h.state.member.user_id = 'member-a'; h.state.addMember(); h.state.removeMember('member-b')
  assert.deepEqual(h.requests, []); assert.deepEqual(h.confirmations, [])
})

test('成员候选已失效时不生成缺少准确目标的确认，也不发送请求', async t => {
  const h = await harness(t)
  h.state.member.user_id = 'removed-user'
  await h.click('添加成员')
  h.state.selected.value = { ...detail(), project: { id: 'project-a', name: '' } }
  h.state.member.user_id = 'member-a'
  await h.click('添加成员')
  assert.equal(h.confirmations.length, 0); assert.equal(h.requests.length, 0)
})

test('分配和撤销部门分别确认项目与部门，通过部门接口操作，所属部门不自动获得访问', async t => {
  const h = await harness(t)
  const {state} = h
  state.selected.value.departments = [
    {id:'department-a', name:'本人部门', assigned:false, is_active:true},
    {id:'department-b', name:'总部', assigned:true, is_active:true},
    {id:'department/c', name:'分部', assigned:false, is_active:true},
    {id:'department-d', name:'停用部门', assigned:false, is_active:false},
  ]
  assert.deepEqual(state.departmentChoices.value, [{value:'department/c',label:'分部'}])
  assert.deepEqual(state.assignedDepartments.value.map(row=>row.id), ['department-b'])
  state.departmentID.value = 'department/c'
  await h.click('分配部门')
  assert.equal(h.requests.length,0)
  const add = h.confirmations[0]
  assert.match(await h.contentText(add), /交付项目 A.*分部.*直属成员/)
  await add.onOk()
  assert.deepEqual(h.requests,[{method:'put',path:'/projects/project-a/departments/department%2Fc',body:undefined}])
  await h.click('取消部门授权')
  const remove = h.confirmations[1]
  assert.equal(remove.okType,'danger')
  assert.match(await h.contentText(remove), /交付项目 A.*总部.*个人直授不受影响/)
  await remove.onOk()
  assert.deepEqual(h.requests[1],{method:'delete',path:'/projects/project-a/departments/department-b',body:undefined})
})

test('仅继承的成员支持追加个人直授，重叠来源只取消直授', async t => {
  const h = await harness(t)
  const row = h.state.selected.value.members[0]
  row.department_access = true
  row.direct_access = false
  assert.match(await h.render(), /部门继承/)
  h.state.removeMember(row.user_id)
  assert.equal(h.confirmations.length,0)
  await h.click('单独授权')
  assert.match(await h.contentText(h.confirmations[0]), /现有成员.*调离/)
  await h.confirmations[0].onOk()
  assert.equal(h.requests[0].method,'put')
  assert.equal(h.requests[0].path,'/projects/project-a/members/member-b')
  row.direct_access = true
  assert.match(await h.render(), /部门继承.*个人直授/)
  await h.click('取消直授')
  assert.match(await h.contentText(h.confirmations[1]), /现有成员.*仍可通过部门/)
  await h.confirmations[1].onOk()
  assert.equal(h.requests[1].method,'delete')
  assert.equal(h.requests[1].path,'/projects/project-a/members/member-b')
})

test('项目成员管理入口禁止自授、停用项目新增部门、无权写入和默认项目分配', async t => {
  for(const scenario of ['self','inactive','default','reader']){
    const h = await harness(t,{permissions:scenario==='reader'?['application.read']:['project.member.update']})
    const id=scenario==='self'?'department-a':'department-b'
    h.state.selected.value.project.is_default = scenario==='default'
    h.state.selected.value.project.is_active = scenario!=='inactive'
    h.state.selected.value.departments = [{id,name:'研发部',assigned:false,is_active:true}]
    h.state.selected.value.users.push({id:'operator',username:'operator',nickname:'本人'})
    h.state.changeDepartment(id,true)
    h.state.addMember('operator')
    if(scenario!=='inactive') {
      h.state.selected.value.departments[0].assigned = true
      h.state.changeDepartment(id,false)
    }
    if(scenario==='reader'||scenario==='default')assert.doesNotMatch(await h.render(),/分配部门|取消部门授权/)
    assert.deepEqual(h.confirmations,[],scenario)
    assert.deepEqual(h.requests,[],scenario)
  }
})
