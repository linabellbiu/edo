import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { compileScript, parse } from '@vue/compiler-sfc'
import ts from 'typescript'
import * as vue from 'vue'
import { componentHarness } from './acceptanceHarness.mjs'

const filename = new URL('../src/components/GitCredentialDrawer.vue', import.meta.url)
const { descriptor } = parse(readFileSync(filename, 'utf8'), { filename: filename.pathname })
const { outputText } = ts.transpileModule(compileScript(descriptor, { id: 'git-credential-test' }).content, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022, esModuleInterop: true },
})

function harness(t, overrides = {}, { superuser = false, permissions = ['credential.create', 'credential.update'], post } = {}) {
  const events = []
  const requests = []
  let failure
  const props = vue.reactive({ open: true, provider: 'gitlab', authType: 'ssh_key', lockContext: true, ...overrides })
  const metadata = { id: 'saved', name: 'credential', provider: props.provider, auth_type: props.authType, secret_hint: 'configured' }
  const auth = vue.reactive({ authorizationReady: true, user: { id: 'operator', project_id: 'access-project', is_superuser: superuser, permissions }, canAny(codes) { return Boolean(this.user?.is_superuser || codes.some(code => this.user?.permissions.includes(code))) } })
  const unmounts = []
  async function request(method, path, payload, options) {
    requests.push({ method, path, payload, options })
    if (failure) throw failure
    if (post) return post(method, path, payload, options)
    return { data: { credential: metadata } }
  }
  const modules = {
    vue: { ...vue, onBeforeUnmount: fn => unmounts.push(fn) },
    'vue-i18n': { useI18n: () => ({ t: key => key }) },
    'ant-design-vue': { message: { success() {}, error() {} } },
    '@/stores/auth': { useAuthStore: () => auth },
    '@/api/client': { __esModule: true, default: { post: (path, data, options) => request('post', path, data, options), put: (path, data, options) => request('put', path, data, options) } },
    '@/api/resources': { apiErrorMessage: () => '请求失败' },
  }
  const module = { exports: {} }
  new Function('require', 'module', 'exports', outputText)(name => modules[name] || {}, module, module.exports)
  const scope = vue.effectScope()
  t.after(() => { unmounts.forEach(fn => fn()); scope.stop() })
  const state = scope.run(() => module.exports.default.setup(props, { expose() {}, emit: (...args) => events.push(args) }))
  state.formRef.value = { async validate() {}, clearValidate() {} }
  return { props, state, events, requests, metadata, auth, fail: error => { failure = error } }
}

test('创建凭据只向凭据接口提交明文，回填事件仅携带元数据并清空输入', async t => {
  const { state, requests, events, metadata } = harness(t)
  assert.equal(state.form.provider, 'gitlab')
  assert.equal(state.form.auth_type, 'ssh_key')
  state.form.name = 'credential'
  state.form.secret = 'test-only-credential'
  await state.submit()
  assert.equal(requests[0].path, '/git-credentials')
  assert.equal(requests[0].payload.scope, 'personal')
  assert.equal('project_id' in requests[0].payload, false)
  assert.equal(requests[0].payload.secret, 'test-only-credential')
  assert.equal(state.form.secret, '')
  assert.deepEqual(events, [['saved', metadata], ['update:open', false]])
  assert.equal(Object.hasOwn(events[0][1], 'secret'), false)
})

test('编辑凭据留空保持原值，取消时清除未保存明文', async t => {
  const { state, requests } = harness(t, { credential: { id: 'existing', name: 'old', provider: 'github', auth_type: 'token', secret_hint: 'configured' } })
  assert.equal(state.form.secret, '')
  await state.submit()
  assert.equal(requests[0].method, 'put')
  assert.equal(requests[0].path, '/git-credentials/existing')
  assert.equal(requests[0].payload.secret, null)
  assert.equal('scope' in requests[0].payload, false)
  state.form.secret = 'test-only-unsaved'
  state.close()
  assert.equal(state.form.secret, '')
})

test('保存失败保留当前输入，不关闭表单也不回填凭据', async t => {
  const { state, events, fail } = harness(t)
  state.form.name = 'draft'
  state.form.secret = 'test-only-unsaved'
  fail(new Error('test failure'))
  await state.submit()
  assert.equal(state.submitting.value, false)
  assert.equal(state.form.secret, 'test-only-unsaved')
  assert.deepEqual(events, [])
})

test('只有有效超管可为应用所属项目创建凭据，请求固定数据项目而不切换当前身份', async t => {
  const blocked = harness(t, { projectID: 'owner-project' })
  blocked.state.form.secret = 'test-only'; await blocked.state.submit()
  assert.equal(blocked.requests.length, 0)
  const h = harness(t, { projectID: 'owner-project' }, { superuser: true, permissions: [] })
  h.state.form.scope = 'project'
  h.state.form.secret = 'test-only'; await h.state.submit()
  assert.equal(h.requests.length, 1)
  assert.equal(h.requests[0].payload.scope, 'project')
  assert.equal('project_id' in h.requests[0].payload, false)
  assert.equal(h.requests[0].options.headers['X-EDO-Project-ID'], 'owner-project')
  assert.equal(h.auth.user.project_id, 'access-project')
  assert.equal(h.events.some(item => item[0] === 'saved'), true)
})

test('超管降权、目标项目变化及关闭时取消凭据保存，迟到结果不回填', async t => {
  for (const change of ['demote', 'project', 'close']) {
    let resolve
    const pending = new Promise(yes => { resolve = yes })
    const h = harness(t, { projectID: 'owner-project' }, { superuser: true, post: () => pending })
    h.state.form.secret = 'test-only'
    const saving = h.state.submit(); await vue.nextTick()
    assert.equal(h.requests.length, 1)
    if (change === 'demote') h.auth.user.is_superuser = false
    else if (change === 'project') h.props.projectID = 'other-project'
    else h.props.open = false
    await vue.nextTick(); assert.equal(h.requests[0].options.signal.aborted, true, change)
    resolve({ data: { credential: h.metadata } }); await saving
    assert.equal(h.state.form.secret, '')
    assert.equal(h.events.some(item => item[0] === 'saved'), false)
  }
})

test('项目令牌使用当前项目，关闭后重开默认选个人，编辑保持既有范围', async t => {
  const h = harness(t)
  h.state.form.scope = 'project'
  h.state.form.secret = 'synthetic-credential'
  await h.state.submit()
  assert.equal(h.requests[0].payload.scope, 'project')
  assert.equal('project_id' in h.requests[0].payload, false)
  h.props.open = false
  await vue.nextTick()
  h.props.open = true
  await vue.nextTick()
  assert.equal(h.state.form.scope, 'personal')
  const credential = { ...h.metadata, scope: 'project', project_id: 'access-project' }
  const edit = harness(t, { credential })
  assert.equal(edit.state.form.scope, 'project')
  await edit.state.submit()
  assert.equal(edit.requests[0].method, 'put')
  assert.equal('scope' in edit.requests[0].payload, false)
  const mismatched = harness(t, { credential: { ...credential, project_id: 'other-project' } })
  await mismatched.state.submit()
  assert.equal(mismatched.requests.length, 0)
})

test('没有项目上下文时不可创建项目令牌', async t => {
  const h = harness(t)
  h.auth.user.project_id = ''
  h.state.form.scope = 'project'
  await h.state.submit()
  assert.equal(h.requests.length, 0)
})

test('凭据列按内容收紧，展开后可复制完整原文，长令牌换行且不省略', () => {
  const { descriptor: view } = parse(readFileSync(new URL('../src/views/CredentialView.vue', import.meta.url), 'utf8'))
  const cell = view.template.content.match(/<template #cell-secret_hint[^>]*>([\s\S]*?)<\/template>/)[1]
  assert.match(cell, /<code v-if="revealed\[row\.id\]" v-copy-full-text[^>]*>{{ revealed\[row\.id\] }}<\/code>/)
  assert.match(cell, /<code v-else>{{ row\.secret_hint }}<\/code>/)
  const css = view.styles[0].content
  assert.match(css, /\.secret-cell\s*\{[^}]*\bwidth:\s*max-content;[^}]*max-width:/)
  assert.doesNotMatch(css, /\.secret-cell code\s*\{[^}]*flex(?:-grow)?:\s*1/)
  assert.match(css, /\.secret-cell code\s*\{[^}]*white-space:\s*pre-wrap/)
  assert.match(css, /\.secret-cell code\s*\{[^}]*overflow-wrap:\s*anywhere/)
  assert.doesNotMatch(css, /text-overflow:\s*ellipsis|white-space:\s*nowrap/)
})

test('令牌列表区分同名两种范围，切换项目后丢弃旧列表、明文和确认框', async t => {
  const personal = { id: 'private-id', name: 'same', scope: 'personal' }
  const shared = { id: 'shared-id', name: 'same', scope: 'project', project_id: 'project-a' }
  const auth = vue.reactive({ user: { id: 'user', project_id: 'project-a' }, canAny: () => true })
  let finishList, finishSecret, confirmation
  const h = componentHarness('../src/views/CredentialView.vue', {
    modules: {
      '@/stores/auth': { useAuthStore: () => auth },
      'ant-design-vue': { Modal: { confirm(opts) { confirmation = opts; return { destroy() {} } } } },
    },
    api: { get(path) {
      if (path.endsWith('/secret')) return new Promise(resolve => { finishSecret = resolve })
      if (auth.user.project_id === 'project-a') return new Promise(resolve => { finishList = resolve })
      return { data: { credentials: [personal] } }
    } },
  })
  t.after(h.stop)
  const { state } = h
  state.items.value = [personal, shared]
  assert.deepEqual(state.filtered.value.map(item => item.id), [personal.id, shared.id])
  state.scope.value = 'project'
  assert.deepEqual(state.filtered.value.map(item => item.id), [shared.id])
  state.scope.value = 'personal'
  assert.deepEqual(state.filtered.value.map(item => item.id), [personal.id])
  state.scope.value = 'all'
  state.edit(shared)
  state.remove(shared)
  state.revealed[personal.id] = 'synthetic-test-secret'
  const pending = [state.refresh(), state.reveal(shared)]
  auth.user.project_id = 'project-b'
  assert.equal(state.formOpen.value, false)
  assert.deepEqual(Object.keys(state.revealed), [])
  await confirmation.onOk()
  assert.equal(h.requests.some(item => item.method === 'delete'), false)
  finishSecret({ data: { secret: 'old-synthetic-secret' } })
  finishList({ data: { credentials: [personal, shared] } })
  await Promise.all(pending)
  assert.deepEqual(Object.keys(state.revealed), [])
  assert.deepEqual(state.filtered.value.map(item => item.id), [personal.id])
})
