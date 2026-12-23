import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import axios from 'axios'
import * as vue from 'vue'
import { loadFrontend } from './acceptanceHarness.mjs'

const settle = async () => { await vue.nextTick(); await new Promise(resolve => setImmediate(resolve)); await vue.nextTick() }
const deferred = () => { let resolve, reject; const promise = new Promise((yes, no) => { resolve = yes; reject = no }); return { promise, resolve, reject } }
const snapshot = () => ({
  application: { id: 'app-a', name: '订单应用', owner_project: { id: 'project-a', name: '所属项目', department_name: '工程部门' } },
  assigned_project_ids: ['project-b', 'retained', 'missing'], revision: 'revision-1',
  projects: [{ id: 'project-a', name: '所属项目', assignable: true }, { id: 'project-b', name: '运营项目', department_name: '运营部门', assignable: true }, { id: 'project-c', name: '测试项目', assignable: true }, { id: 'retained', name: '历史项目', assignable: false }, { id: 'blocked', name: '不可分配项目', assignable: false }],
})
async function harness(t, { applicationID = 'app-a', permissions = ['application.read', 'application.assign'], superuser = false, get, put } = {}) {
  const requests = [], events = [], notifications = [], unmounts = [], storage = { project: 'project-a' }, window = new EventTarget()
  const auth = vue.reactive({ authorizationState: 'ready', user: { id: 'operator', department_id: 'department-a', project_id: 'project-a', is_superuser: superuser, permissions }, canAny(codes) { return this.user?.is_superuser || codes.some(code => this.user?.permissions.includes(code)) } })
  const client = {
    async get(path, options) { requests.push({ method: 'get', path, options }); return get ? get(path, options) : { data: snapshot() } },
    async put(path, body, options) { requests.push({ method: 'put', path, body: structuredClone(body), options }); return put ? put(path, body, options) : { data: { ...snapshot(), assigned_project_ids: body.project_ids, revision: 'revision-2' } } },
  }
  const props = vue.reactive({ open: true, applicationID })
  const component = loadFrontend('../src/components/ApplicationProjectAssignmentModal.vue', {
    vue: { ...vue, onBeforeUnmount: fn => unmounts.push(fn) }, axios,
    'vue-i18n': { useI18n: () => ({ t: (key, args) => args ? `${key}:${JSON.stringify(args)}` : key }) },
    'ant-design-vue': { message: { success: value => notifications.push(value) } },
    '@/api/client': { __esModule: true, default: client },
    '@/api/resources': loadFrontend('../src/api/resources.ts', { axios, '@/api/client': { __esModule: true, default: client } }),
    '@/stores/auth': { useAuthStore: () => auth },
  }, { localStorage: { getItem: () => storage.project }, window }).default
  const scope = vue.effectScope(), state = scope.run(() => component.setup(props, { expose() {}, emit(name, value) { events.push({ name, value }); if (name === 'update:open') props.open = value } }))
  let stopped = false
  const stop = () => { if (stopped) return; stopped = true; unmounts.forEach(fn => fn()); scope.stop() }
  t.after(stop); await settle()
  return { state, props, auth, storage, window, requests, events, notifications, stop }
}
const writes = h => h.requests.filter(item => item.method === 'put')

test('分配目录固定应用与所属项目，回显全部原分配，不允许新增不可分配项目', async t => {
  const h = await harness(t)
  assert.equal(h.requests[0].path, '/applications/app-a/project-assignments')
  assert.equal(h.requests[0].options.headers['X-EDO-Project-ID'], 'project-a')
  assert.equal(h.state.owner.value.name, '所属项目')
  assert.equal(h.state.departmentLabel(h.state.owner.value), '工程部门')
  assert.deepEqual(h.state.selectedProjectIDs.value, ['missing', 'project-b', 'retained'])
  assert.equal(h.state.projectRows.value.some(item => item.id === 'project-a'), false)
  assert.equal(h.state.projectRows.value.find(item => item.id === 'missing').unavailable, true)
  h.state.toggleProject('project-a', true); h.state.toggleProject('blocked', true)
  assert.equal(h.state.canSave.value, false)
  h.state.toggleProject('retained', false); assert.equal(h.state.canSave.value, true)
  h.state.toggleProject('retained', true); assert.equal(h.state.canSave.value, false, '未保存的取消可以撤销')
  h.state.query.value = '测试'; assert.deepEqual(h.state.visibleProjects.value.map(item => item.id), ['project-c'])
  assert.deepEqual(h.state.selectedProjectIDs.value, ['missing', 'project-b', 'retained'])
})

test('保存多个分配使用 revision 和准确应用，保留目录缺失项，防重且不调用迁移接口', async t => {
  const pending = deferred(), h = await harness(t, { put: () => pending.promise })
  h.state.toggleProject('project-c', true)
  const first = h.state.save(), second = h.state.save(); h.state.close()
  assert.equal(h.props.open, true); assert.equal(writes(h).length, 1)
  assert.deepEqual(writes(h)[0].body, { project_ids: ['missing', 'project-b', 'project-c', 'retained'], revision: 'revision-1' })
  assert.equal(writes(h)[0].options.headers['X-EDO-Project-ID'], 'project-a')
  assert.ok(h.requests.every(request => request.path.startsWith('/applications/app-a/')))
  pending.resolve({ data: { ...snapshot(), assigned_project_ids: writes(h)[0].body.project_ids, revision: 'revision-2' } }); await Promise.all([first, second])
  assert.equal(h.props.open, false)
  const completed = h.events.find(item => item.name === 'completed').value
  assert.equal(completed.application_id, 'app-a'); assert.equal(completed.access_project_id, 'project-a')
  assert.equal(completed.assignments.application.owner_project.id, 'project-a')
  assert.deepEqual(h.notifications, ['applicationAssignment.saved'])
})

test('已有不可新增或目录缺失项目可显式取消，所属项目始终不在额外分配 payload', async t => {
  const h = await harness(t)
  for (const id of ['missing', 'retained', 'project-b']) h.state.toggleProject(id, false)
  await h.state.save()
  assert.deepEqual(writes(h)[0].body.project_ids, [])
})

test('独立分配权限和来源身份同时满足才读取，不接受旧移动权限', async t => {
  for (const permissions of [['application.read'], ['application.read', 'project.resource.move']]) {
    const h = await harness(t, { permissions })
    await h.state.loadAssignments(); await h.state.save(); assert.deepEqual(h.requests, [])
  }
  const h = await harness(t, { get: async () => ({ data: { ...snapshot(), application: { ...snapshot().application, owner_project: { id: 'other-project', name: '其他所属项目' } } } }) })
  assert.equal(h.state.snapshot.value, undefined); assert.equal(h.state.error.value, 'applicationAssignment.contextChanged')
  h.state.toggleProject('project-c', true); await h.state.save(); assert.equal(writes(h).length, 0)
})

test('Projects 入口只选择当前所属项目的应用，共享可读应用不成为再转授入口', async t => {
  const h = await harness(t, { applicationID: '', get: async path => path === '/applications' ? { data: { applications: [
    { id: 'app-a', name: '当前应用', project_id: 'project-a', access_project_id: 'project-a' },
    { id: 'shared', name: '共享应用', project_id: 'owner-project', access_project_id: 'project-a' },
    { id: 'stale', name: '其他范围', project_id: 'project-a', access_project_id: 'other-project' },
  ] } } : { data: snapshot() } })
  assert.deepEqual(h.state.applicationOptions.value, [{ value: 'app-a', label: '当前应用' }])
  h.state.selectApplication('shared'); assert.equal(h.requests.length, 1)
  h.state.selectApplication('app-a'); await settle()
  assert.equal(h.state.snapshot.value.application.id, 'app-a')
})

test('系统超管在分配项目中管理原应用分配，保持访问项目、所属项目与版本各自准确', async t => {
  const ownerSnapshot = () => ({ ...snapshot(), application: { ...snapshot().application, owner_project: { id: 'owner-project', name: '原所属项目' } } })
  const h = await harness(t, { superuser: true, permissions: [], get: async () => ({ data: ownerSnapshot() }), put: async (_path, body) => ({ data: { ...ownerSnapshot(), assigned_project_ids: body.project_ids, revision: 'revision-2' } }) })
  assert.equal(h.state.owner.value.name, '原所属项目')
  h.state.toggleProject('project-c', true)
  assert.equal(h.state.canSave.value, true)
  await h.state.save()
  assert.equal(writes(h).length, 1)
  assert.equal(writes(h)[0].options.headers['X-EDO-Project-ID'], 'project-a')
  const result = h.events.find(item => item.name === 'completed').value
  assert.equal(result.access_project_id, 'project-a')
  assert.equal(result.assignments.application.owner_project.id, 'owner-project')
  assert.equal(h.auth.user.project_id, 'project-a')
})

test('超管目录包含分配应用，但不接受其他访问范围行，降权立即关闭并丢弃迟到保存', async t => {
  const pending = deferred()
  const h = await harness(t, { applicationID: '', superuser: true, permissions: [], get: async path => path === '/applications' ? { data: { applications: [
    { id: 'app-a', name: '当前应用', project_id: 'project-a', access_project_id: 'project-a' },
    { id: 'shared', name: '共享应用', project_id: 'owner-project', access_project_id: 'project-a' },
    { id: 'stale', name: '旧范围应用', project_id: 'owner-project', access_project_id: 'other-project' },
  ] } } : { data: { ...snapshot(), application: { ...snapshot().application, id: 'shared', owner_project: { id: 'owner-project', name: '原所属项目' } } } }, put: () => pending.promise })
  assert.deepEqual(h.state.applicationOptions.value.map(item => item.value), ['app-a', 'shared'])
  h.state.selectApplication('shared'); await settle(); h.state.toggleProject('project-c', true)
  const saving = h.state.save(), request = writes(h)[0]
  assert.ok(request)
  h.auth.user.is_superuser = false; await settle()
  assert.equal(request.options.signal.aborted, true); assert.equal(h.props.open, false)
  pending.resolve({ data: snapshot() }); await saving
  assert.deepEqual(h.notifications, []); assert.equal(h.events.some(item => item.name === 'completed'), false)
})

test('超管保存回执的所属项目发生变化时保留草稿要求重读', async t => {
  const h = await harness(t, { superuser: true, permissions: [], put: async () => ({ data: { ...snapshot(), application: { ...snapshot().application, owner_project: { id: 'changed-owner', name: '变化的所属项目' } } } }) })
  h.state.toggleProject('project-c', true); await h.state.save()
  assert.equal(h.state.reloadRequired.value, true); assert.equal(h.props.open, true)
  assert.equal(h.events.some(item => item.name === 'completed'), false)
})

test('并发变更保留草稿并要求重新读取，网络失败允许人工重试，绝不自动重放保存', async t => {
  for (const status of [409, 503]) {
    const h = await harness(t, { put: async () => { throw new axios.AxiosError('失败', undefined, undefined, undefined, { status, data: { message: '分配暂时无法保存' } }) } })
    h.state.toggleProject('project-c', true); await h.state.save()
    assert.equal(h.state.error.value, '分配暂时无法保存'); assert.equal(writes(h).length, 1)
    assert.ok(h.state.selectedProjectIDs.value.includes('project-c'))
    assert.equal(h.state.reloadRequired.value, status === 409)
    if (status === 409) { await h.state.save(); assert.equal(writes(h).length, 1); await h.state.loadAssignments(); assert.equal(h.state.reloadRequired.value, false) }
  }
})

test('撤权、切换项目、组件卸载与切换应用取消旧请求，迟到结果不污染新范围', async t => {
  for (const phase of ['read', 'save']) for (const change of ['permission', 'project', 'unmount', 'application']) {
    const pending = deferred(), h = await harness(t, { get: phase === 'read' ? () => pending.promise : undefined, put: () => pending.promise })
    let operation
    if (phase === 'save') { h.state.toggleProject('project-c', true); operation = h.state.save() }
    const request = h.requests.at(-1)
    if (change === 'permission') h.auth.user.permissions = []
    else if (change === 'project') { h.storage.project = 'project-b'; h.window.dispatchEvent(new Event('edo:projects-changed')) }
    else if (change === 'application') h.props.applicationID = 'app-b'
    else h.stop()
    await settle(); assert.equal(request.options.signal.aborted, true, `${phase}/${change}`)
    pending.resolve({ data: snapshot() }); await operation; await settle()
    assert.equal(h.state.snapshot.value, undefined); assert.deepEqual(h.notifications, []); assert.equal(h.events.some(item => item.name === 'completed'), false)
  }
})

test('等价身份刷新保留分配草稿，项目名称与部门仅用于展示', async t => {
  const h = await harness(t); h.state.toggleProject('project-c', true); const before = h.requests.length
  h.auth.user = { ...h.auth.user, permissions: [...h.auth.user.permissions] }; await settle()
  assert.equal(h.props.open, true); assert.equal(h.state.canSave.value, true); assert.equal(h.requests.length, before)
  assert.equal(h.state.projectLabel({ id: 'id', name: '项目', department_name: '部门' }), '项目 部门')
  assert.equal(h.state.departmentLabel({ id: 'default', name: '项目', is_default: true }), 'workspace.global')
})

test('界面使用分配语义与多选项目，不保留迁移资源选择、依赖检测或删行行为', () => {
  const modal = readFileSync(new URL('../src/components/ApplicationProjectAssignmentModal.vue', import.meta.url), 'utf8')
  const devops = readFileSync(new URL('../src/views/DevOpsView.vue', import.meta.url), 'utf8')
  const projects = readFileSync(new URL('../src/views/ProjectsView.vue', import.meta.url), 'utf8')
  assert.match(modal, /type="checkbox"/); assert.match(modal, /<template #footer>/)
  assert.doesNotMatch(modal, /project-resource-transfers|include_dependencies|history_count|previewAction/)
  for (const source of [devops, projects]) { assert.match(source, /ApplicationProjectAssignmentModal/); assert.doesNotMatch(source, /ProjectResourceTransferModal|projectTransfer\.title|applicationMoved/) }
  assert.ok(devops.includes(':more="canReadVersions||canUpdate||canDeleteApplication(card.application)||canAssignApplication(card.application)"'))
  assert.match(devops, /v-if="canAssignApplication\(card.application\)" :disabled="Boolean\(resourceMutationID\)" @click="openApplicationAssignment\(card.application\)"/)
  assert.match(devops, /v-if="canReadVersions" @click="toggleApplicationDetails\(card,'versions'\)"/)
  assert.match(projects, /application\.assign/)
  const locale = loadFrontend('../src/locales/applicationProjectAssignment.ts')
  assert.equal(locale.applicationAssignmentZh.title, '分配项目'); assert.doesNotMatch(JSON.stringify(locale), /移动|迁移|Move to project/)
})
