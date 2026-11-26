import assert from 'node:assert/strict'
import { test } from 'node:test'
import * as vue from 'vue'
import { loadFrontend } from './acceptanceHarness.mjs'

const settle = async () => { await vue.nextTick(); await new Promise(resolve => setImmediate(resolve)); await vue.nextTick() }
const deferred = () => { let resolve, reject; const promise = new Promise((yes, no) => { resolve = yes; reject = no }); return { promise, resolve, reject } }
const codes = ['workflow.read', 'workflow.update', 'application.read', 'repository.read', 'build_plan.read', 'image_registry.read', 'image_registry.execute', 'deployment_plan.read', 'deployment.read', 'cluster.read', 'delivery_variable.read', 'application_database.read', 'notification.read']
const dataFor = (applicationID = 'app-a') => ({
  application_id: applicationID, owner_project_id: 'owner-project', access_project_id: 'target-project',
  repositories: [{ id: 'owner-repo', name: '原仓库', provider: 'git', default_branch: 'main' }],
  build_plans: [{ id: 'owner-build', name: '原构建', kind: 'dockerfile', is_active: true }],
  image_registries: [{ id: 'owner-registry', name: '原镜像仓库', project_id: 'owner-project', namespace: 'demo', is_active: true }],
  deployment_plans: [{ id: 'owner-plan', name: '原部署', kind: 'compose_stack', is_active: true, compose_yaml: 'services: {}', timeout_seconds: 600 }],
  environments: [{ id: 'owner-env', name: '原主机组', hosts: [], is_active: true }],
  clusters: [{ id: 'owner-cluster', name: '原集群', is_active: true, default_namespace: 'default' }],
  delivery_variables: [{ id: 'owner-config', name: 'config.yaml', kind: 'config_yaml', project_id: 'owner-project', application_id: applicationID, is_active: true, is_secret: false, version: 1 }],
  databases: [{ id: 'owner-db', name: '原数据库', is_active: true }], hosts: [], notification_channels: [],
})

async function harness(t, { owner = 'owner-project', permissions = codes, get } = {}) {
  const requests = [], unmounts = [], window = new EventTarget(), selection = vue.reactive({ app: 'app-a', owner, project: 'target-project' })
  const auth = vue.reactive({ authorizationState: 'ready', user: { id: 'operator', department_id: 'department', project_id: 'target-project', permissions, is_superuser: false }, canAny(values) { return this.authorizationState === 'ready' && values.some(value => this.user.permissions.includes(value)) } })
  const client = { async get(path, options) { requests.push({ path, options }); return get ? get(path, options) : { data: dataFor(selection.app) } } }
  const globals = { localStorage: { getItem: () => selection.project }, window }
  const modules = { vue: { ...vue, onBeforeUnmount: fn => unmounts.push(fn), provide() {}, inject() {} }, '@/api/client': { __esModule: true, default: client }, '@/stores/auth': { useAuthStore: () => auth }, '@/api/resources': { apiErrorMessage: error => error.message } }
  const api = loadFrontend('../src/composables/useApplicationOperationResources.ts', modules, globals)
  const scope = vue.effectScope(), context = scope.run(() => api.createApplicationOperationResources(() => selection.app, () => selection.owner))
  let stopped = false
  function stop() { if (stopped) return; stopped = true; unmounts.forEach(fn => fn()); scope.stop() }
  t.after(stop); await settle()
  return { context, selection, auth, requests, client, modules, globals, api, scope, stop }
}

test('共享应用目录只通过当前访问项目读取，引用仅对准确应用可见且与普通目录按ID去重', async t => {
  const h = await harness(t)
  assert.equal(h.requests.length, 1)
  assert.equal(h.requests[0].path, '/applications/app-a/operation-resources')
  assert.equal(h.requests[0].options.headers['X-EDO-Project-ID'], 'target-project')
  assert.deepEqual(h.context.rows('build_plans', 'app-a').map(item => item.id), ['owner-build'])
  assert.deepEqual(h.context.rows('build_plans', 'other-app'), [])
  assert.deepEqual(h.context.rows('build_plans', ''), [])
  const local = [{ id: 'target-build', name: '本项目构建' }, { id: 'owner-build', name: '已知名称' }]
  const merged = h.api.mergeApplicationResourceOptions(local, h.context.rows('build_plans'))
  assert.equal(merged.length, 2); assert.equal(merged[1].name, '已知名称'); assert.equal(local.length, 2)
})

test('所属项目不额外读取共享目录，无应用查看权限也不能借用该入口', async t => {
  for (const options of [{ owner: 'target-project' }, { permissions: ['workflow.read', 'build_plan.read'] }]) {
    const h = await harness(t, options); assert.deepEqual(h.requests, []); assert.deepEqual(h.context.rows('build_plans'), [])
  }
})

test('应用与访问项目身份必须匹配，错误响应不进入候选，也不会改变用户项目', async t => {
  for (const patch of [{ application_id: 'other-app' }, { owner_project_id: 'other-owner' }, { access_project_id: 'owner-project' }]) {
    const h = await harness(t, { get: async () => ({ data: { ...dataFor(), ...patch } }) })
    assert.equal(h.context.snapshot.value, undefined); assert.match(h.context.error.value, /范围已变化/)
    assert.equal(h.selection.project, 'target-project'); assert.equal(h.auth.user.project_id, 'target-project')
  }
})

test('切换应用、撤权和离开立即清除引用并中止旧读取，迟到响应不回填', async t => {
  for (const change of ['app', 'permission', 'project', 'unmount']) {
    const first = deferred(), second = deferred(); let reads = 0
    const h = await harness(t, { get: () => ++reads === 1 ? first.promise : second.promise })
    const old = h.requests[0]
    if (change === 'app') h.selection.app = 'app-b'
    else if (change === 'permission') h.auth.user.permissions = ['workflow.read']
    else if (change === 'project') h.selection.project = 'new-project'
    else h.stop()
    await settle(); assert.equal(old.options.signal.aborted, true, change)
    first.resolve({ data: dataFor() }); await settle()
    assert.equal(h.context.snapshot.value, undefined, change)
    if (change === 'app') { second.resolve({ data: dataFor('app-b') }); await settle(); assert.equal(h.context.snapshot.value.application_id, 'app-b'); assert.deepEqual(h.context.rows('build_plans', 'app-a'), []) }
  }
})

test('真实读取失败可独立重试，等价身份刷新保留已加载数据且撤销单项权限后不可复用', async t => {
  let attempt = 0
  const h = await harness(t, { get: async () => { if (++attempt === 1) throw new Error('应用引用资源读取失败'); return { data: dataFor() } } })
  assert.equal(h.context.error.value, '应用引用资源读取失败'); assert.equal(h.context.loading.value, false)
  await h.context.reload(); assert.equal(h.context.rows('build_plans').length, 1)
  const count = h.requests.length; h.auth.user = { ...h.auth.user, permissions: [...h.auth.user.permissions] }; await settle(); assert.equal(h.requests.length, count)
  h.auth.user.permissions = codes.filter(code => code !== 'build_plan.read'); await settle()
  assert.deepEqual(h.context.rows('build_plans'), []); assert.equal(h.context.rows('image_registries').length, 1)
})

test('共享部署只展示精确应用引用，镜像选项走应用端点且不借用所属项目身份', async t => {
  const h = await harness(t)
  const requests = [], events = [], props = vue.reactive({ applicationID: 'app-a', applicationName: '应用', config: { deployment_input_version: 1, deployment_registry_id: 'owner-registry', deployment_inputs: [{ kind: 'registry', registry_id: 'owner-registry', image: 'api', tag: 'v1' }] }, disabled: false, deploymentPlan: { kind: 'script' } })
  const client = { async get(path, options) { requests.push({ path, options }); return { data: path === '/delivery-variables' ? { variables: [dataFor().delivery_variables[0], { ...dataFor().delivery_variables[0], id: 'unrelated-config', application_id: 'unrelated-app' }] } : path === '/image-registries' ? { image_registries: [{ id: 'target-registry', name: '当前项目仓库', project_id: 'target-project', is_active: true }, { id: 'unrelated-registry', name: '不可见仓库', project_id: 'owner-project', is_active: true }] } : { options: ['v1'] } } } }
  const component = loadFrontend('../src/components/DeploymentConfigurationFields.vue', { ...h.modules, vue: { ...vue, onMounted() {}, onBeforeUnmount() {} }, '@/api/client': { __esModule: true, default: client }, '@/composables/useApplicationOperationResources': { ...h.api, useApplicationOperationResources: () => h.context } }, h.globals).default
  const state = h.scope.run(() => component.setup(props, { expose() {}, emit: (...value) => events.push(value) })); await settle()
  assert.deepEqual(state.configurations.value.map(item => item.id), ['owner-config'])
  assert.deepEqual(state.registries.value.map(item => item.id), ['owner-registry'])
  assert.equal(requests.length, 0, '共享表单无需读取其他项目整目录')
  await state.registryOptions(0, true)
  const request = requests.at(-1)
  assert.equal(request.path, '/applications/app-a/image-registries/owner-registry/deployment-options')
  assert.equal(request.options.headers['X-EDO-Project-ID'], 'target-project')
  props.applicationID = 'other-app'; await settle()
  assert.deepEqual(state.configurations.value, []); assert.deepEqual(state.registries.value, [])
})

test('共享集群选择关闭普通项目连接检测，保留已保存选择且未知状态不冒充连接失败', () => {
  let enabled
  const props = vue.reactive({ clusters: [{ id: 'owner-cluster', name: '原集群', is_active: true }], value: 'owner-cluster', disabled: false, readConnectionStatus: false })
  const component = loadFrontend('../src/components/KubernetesClusterSelect.vue', { vue, '@/utils/clusterConnection': {
    useClusterConnections(_clusters, active) { enabled = active; return { statuses: vue.ref({}), error: vue.ref(''), pending: vue.ref(false), refresh() { assert.fail('禁止启动普通项目检测') } } },
    clusterConnectionLabel:(_cluster,status)=>status?.reason==='missing'?'不可用':'未检测',
  } }).default
  const state = component.setup(props, { expose(){}, emit(){} })
  assert.equal(enabled(), false); assert.equal(state.options.value[0].disabled, false); assert.match(state.options.value[0].label, /未检测/)
  assert.equal(state.selected.value.id, 'owner-cluster'); assert.equal(state.selectedConnection.value, undefined)
})
