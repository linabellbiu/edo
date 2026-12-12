import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { compileTemplate, parse } from '@vue/compiler-sfc'
import { renderToString } from '@vue/server-renderer'
import { Button, Form, FormItem, InputPassword } from 'ant-design-vue'
import axios from 'axios'
import { MoreHorizontal } from 'lucide-vue-next'
import ts from 'typescript'
import * as vue from 'vue'
import { componentHarness, loadFrontend } from './acceptanceHarness.mjs'

const path = '../src/views/OrganizationView.vue'
const { workspaceZh, workspaceEn } = loadFrontend('../src/locales/workspace.ts')
const t = (key, params = {}) => (workspaceZh[key.replace('workspace.', '')] || key).replace(/\{(\w+)\}/g, (_, name) => params[name])
const member = { id: 'target', username: 'member-a', nickname: '成员甲', department_id: 'dept', is_superuser: false, is_active: true, can_reset_password: true }
const permissions = ['user.read', 'user.password.reset']
const writes = h => h.requests.filter(r => r.method !== 'get')

// 编译真实的行菜单与弹窗，捕获菜单、输入和确认事件，保留 Ant 表单与密码输入的实际渲染。
const { descriptor } = parse(readFileSync(new URL(path, import.meta.url), 'utf8'))
const branches = []
function collect(node) {
  if ((node.tag === 'a-dropdown' && node.loc.source.includes('openUserPassword(')) ||
      (node.tag === 'a-modal' && node.loc.source.includes('saveUserPassword'))) branches.push(node.loc.source)
  for (const child of node.children || []) collect(child)
}
collect(descriptor.template.ast)
assert.equal(branches.length, 2)
const template = compileTemplate({ source: branches.join('\n'), filename: 'OrganizationView.vue', id: 'organization-password', compilerOptions: { expressionPlugins: ['typescript'] } })
assert.deepEqual(template.errors, [])
const compiled = {}
new Function('require', 'exports', ts.transpileModule(template.code, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } }).outputText)(name => { assert.equal(name, 'vue'); return vue }, compiled)

function harness(ctx, { codes = permissions, superuser = false, put, modules } = {}) {
  const auth = vue.reactive({
    user: { id: 'operator', department_id: 'dept', project_id: 'project', is_superuser: superuser, permissions: [...codes] },
    authorizationState: 'ready', permissions: new Set(codes),
    canAny: keys => auth.user.is_superuser || keys.some(key => auth.user.permissions.includes(key)),
  })
  const unmounts = []
  const h = componentHarness(path, { api: { put }, modules: {
    vue: { ...vue, onMounted() {}, onBeforeUnmount(fn) { unmounts.push(fn) } },
    '@/stores/auth': { useAuthStore: () => auth },
    'vue-i18n': { useI18n: () => ({ t }) },
    ...modules,
  } })
  ctx.after(h.stop)
  h.state.members.value = [{ ...member }]
  async function render(record = h.state.members.value[0]) {
    const controls = { inputs: [] }
    const app = vue.createSSRApp({ setup: () => ({ ...h.state, record }), render: compiled.render })
    app.component('MoreHorizontal', MoreHorizontal)
    app.component('a-button', Button)
    app.component('a-dropdown', (_, { slots }) => [slots.default(), slots.overlay()])
    app.component('a-menu', (_, { slots }) => slots.default())
    app.component('a-menu-item', (attrs, { slots }) => {
      const items = slots.default()
      if (items.some(item => item.children === '修改密码')) controls.click = attrs.onClick
      return items
    })
    app.component('a-menu-divider', () => null)
    app.component('a-modal', (attrs, { slots }) => {
      controls.modal = attrs
      return vue.h('section', [attrs.title, slots.default()])
    })
    app.component('a-form', Form)
    app.component('a-form-item', FormItem)
    app.component('a-input-password', { inheritAttrs: false, setup(_, { attrs }) {
      controls.inputs.push(attrs['onUpdate:value'])
      return () => vue.h(InputPassword, attrs)
    } })
    return { html: await renderToString(app), ...controls }
  }
  return { ...h, auth, render, unmount: () => unmounts.forEach(fn => fn()) }
}

function fill(h, next, confirm = next) {
  Object.assign(h.state.userPasswordForm, { next, confirm })
}
function cleared(h) {
  assert.equal(h.state.passwordTarget.value, null)
  assert.deepEqual(h.state.userPasswordForm, { next: '', confirm: '' })
}

test('组织成员更多菜单只在独立授权且服务端允许该目标时提供修改密码', async ctx => {
  assert.equal(workspaceZh.changePassword, '修改密码')
  assert.match(workspaceEn.changePassword, /password/i)
  for (const codes of [['user.read', 'user.update'], ['user.password.reset']]) {
    const h = harness(ctx, { codes })
    assert.doesNotMatch((await h.render()).html, /修改密码/)
    h.state.openUserPassword(member)
    cleared(h)
  }
  const admin = harness(ctx, { superuser: true, codes: [] })
  assert.match((await admin.render()).html, /修改密码/)
  for (const patch of [{ id: 'operator' }, { is_superuser: true }, { can_reset_password: false }, { can_reset_password: undefined }]) {
    const user = { ...member, ...patch }
    admin.state.members.value = [user]
    assert.doesNotMatch((await admin.render()).html, /修改密码/)
    admin.state.openUserPassword(user)
    cleared(admin)
  }
  assert.deepEqual(writes(admin), [])
})

test('从真实菜单进入改密弹窗，确认目标，取消清空，重复提交只向原账号发送一次新密码', async ctx => {
  const pending = Promise.withResolvers()
  const h = harness(ctx, { put: () => pending.promise })
  const menu = await h.render()
  menu.click()
  const first = await h.render()
  assert.match(first.html, /member-a/)
  assert.match(first.html, /会话.*失效/)
  assert.equal(first.modal['ok-button-props'].disabled, true)
  const fields = first.html.match(/<input\b[^>]*>/g)
  assert.equal(fields.length, 2)
  for (const field of fields) {
    assert.match(field, /type="password"/)
    assert.match(field, /autocomplete="new-password"/)
  }
  first.inputs.forEach(input => input('临时草稿'))
  first.modal.onCancel()
  cleared(h)
  assert.deepEqual(writes(h), [])
  menu.click()
  const reopened = await h.render()
  assert.doesNotMatch(reopened.html, /临时草稿/)
  reopened.inputs.forEach(input => input('短'))
  const form = await h.render()
  assert.equal(form.modal['ok-button-props'].disabled, false)
  const submit = form.modal.onOk()
  form.modal.onOk()
  form.modal.onCancel()
  assert.equal(h.state.passwordTarget.value.id, member.id)
  assert.deepEqual(writes(h), [{ method: 'put', path: '/users/target/password', body: { new_password: '短' }, options: undefined }])
  pending.resolve({ status: 204 })
  await submit
  cleared(h)
  assert.equal(h.notifications.at(-1).kind, 'success')
  assert.deepEqual(h.locations, [])
})

test('新密码必填、两次一致，按 Unicode 字符计数，保留原始输入', async ctx => {
  const h = harness(ctx)
  h.state.openUserPassword(member)
  for (const [next, confirm] of [['', ''], ['甲', ''], ['甲', '乙'], ['💡'.repeat(129)]]) {
    fill(h, next, confirm)
    const view = await h.render()
    assert.equal(view.modal['ok-button-props'].disabled, true)
    if (confirm && confirm !== next) assert.match(view.html, /两次输入的密码不一致/)
    if (Array.from(next).length > 128) assert.match(view.html, /128/)
    await h.state.saveUserPassword()
    assert.deepEqual(writes(h), [])
    assert.equal(h.state.passwordTarget.value.id, member.id)
  }
  const boundary = ' ' + '💡'.repeat(126) + ' '
  fill(h, boundary)
  await h.state.saveUserPassword()
  assert.equal(writes(h)[0].body.new_password, boundary)
  cleared(h)
})

test('改密失败后保留目标并清空密码，已受理的请求不重复发送', async ctx => {
  for (const acknowledged of [false, true]) {
    const error = new Error('请求失败')
    if (acknowledged) error.code = 'EDO_MUTATION_ACKNOWLEDGED'
    const h = harness(ctx, { put: async () => { throw error } })
    h.state.openUserPassword(member)
    fill(h, '不会回显')
    await h.state.saveUserPassword()
    assert.deepEqual(h.state.userPasswordForm, { next: '', confirm: '' })
    if (acknowledged) cleared(h)
    else assert.equal(h.state.passwordTarget.value.id, member.id)
    assert.equal(writes(h).length, 1)
    assert.doesNotMatch(JSON.stringify(h.notifications), /不会回显/)
  }
})

test('改密中撤权、切换账号或项目、目标变化及卸载都使旧草稿失效', async ctx => {
  for (const invalidate of [
    h => { h.auth.user.permissions = ['user.read'] },
    h => { h.auth.user.project_id = 'another-project' },
    h => { h.auth.user.id = 'another-operator' },
    h => { h.auth.authorizationState = 'unavailable' },
    h => { h.state.members.value = [{ ...member, department_id: 'other-dept' }] },
    h => { h.state.members.value = [{ ...member, can_reset_password: false }] },
    h => { h.state.members.value = [{ ...member, id: 'other' }] },
    h => h.unmount(),
  ]) {
    const h = harness(ctx)
    h.state.openUserPassword(member)
    fill(h, '草稿')
    invalidate(h)
    await vue.nextTick()
    cleared(h)
    await h.state.saveUserPassword()
    cleared(h)
    assert.deepEqual(writes(h), [])
  }
})

test('旧菜单不能跨用户开启弹窗，切换项目后的原请求只结束一次且不提示成功', async ctx => {
  const pending = Promise.withResolvers()
  const h = harness(ctx, { put: () => pending.promise })
  const stale = await h.render()
  h.state.members.value = [{ ...member, id: 'different-user' }]
  stale.click()
  cleared(h)
  const current = await h.render()
  current.click()
  fill(h, '待提交')
  const saved = h.state.saveUserPassword()
  h.auth.user.project_id = 'other-project'
  cleared(h)
  pending.resolve({ status: 204 })
  await saved
  assert.deepEqual(writes(h).map(write => write.path), ['/users/different-user/password'])
  assert.equal(h.notifications.some(item => item.kind === 'success'), false)
})

// 使用真实的响应拦截器，只有网络适配器和权限事件的订阅方在内存中实现。
for (const status of [403, 204]) test(`改密 PUT ${status} 遇到同步权限核验时保留同身份反馈，不向其他身份显示迟到结果`, async ctx => {
  for (const change of [null, h => { h.auth.user.id = 'other-operator' }, h => { h.auth.user.project_id = 'other-project' }, h => h.unmount()]) {
    const window = new EventTarget()
    const modules = { axios: { __esModule: true, default: axios } }
    const client = loadFrontend('../src/api/client.ts', modules, { window, localStorage: { getItem: () => 'project' } })
    const resources = loadFrontend('../src/api/resources.ts', { ...modules, '@/api/client': client })
    const h = harness(ctx, { modules: { '@/api/client': client, '@/api/resources': resources } })
    const calls = []
    function checking() {
      client.setAuthorizationFreshness(false)
      h.auth.authorizationState = 'checking'
      change?.(h)
    }
    window.addEventListener('edo:permissions-stale', checking)
    client.default.defaults.adapter = async config => {
      calls.push([config.method, config.url])
      if (status === 403) {
        throw new axios.AxiosError('拒绝', 'ERR_BAD_REQUEST', config, undefined, { status, config, data: { message: '不应回显的旧响应' } })
      }
      checking()
      return { status, config, headers: {}, data: null }
    }
    h.state.openUserPassword(member)
    fill(h, '不应回显的密码')
    await h.state.saveUserPassword()
    assert.equal(h.auth.authorizationState, 'checking')
    cleared(h)
    assert.deepEqual(calls, [['put', '/users/target/password']])
    if (change) assert.deepEqual(h.notifications, [])
    else {
      assert.deepEqual(h.notifications.map(item => item.kind), [status === 403 ? 'error' : 'info'])
      if (status === 403) assert.equal(h.notifications[0].value, workspaceZh.passwordChangeDenied)
      else assert.match(h.notifications[0].value, /已受理/)
      assert.doesNotMatch(h.notifications[0].value, /不应回显/)
    }
  }
})
