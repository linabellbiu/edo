import assert from 'node:assert/strict'
import { test } from 'node:test'
import * as vue from 'vue'
import { loadFrontend } from './acceptanceHarness.mjs'

const roleHelpers = loadFrontend('../src/utils/kubernetesRoles.ts')
const defaultPermissions = ['kubernetes.node.read', 'cluster.read']
function deferred() { let resolve, reject; const promise = new Promise((ok, fail) => { resolve = ok; reject = fail }); return { promise, resolve, reject } }
async function settle() { await Promise.resolve(); await Promise.resolve(); await vue.nextTick() }
function topologyFor(cluster, { state = 'matched', roles = ['control-plane'], hosts = undefined } = {}) {
  return {
    cluster_id: cluster,
    hosts: hosts === undefined ? [{ id: 'host-a', name: 'NAS', address: '10.0.0.1', is_active: true, state, roles, node_uids: ['node-a-uid'] }] : hosts,
    nodes: [{ node: { kind: 'Node', metadata: { uid: 'node-a-uid', name: 'node-a' } }, roles }],
    metrics_state: 'unavailable', collected_at: new Date().toISOString(),
  }
}
function badgeHarness({ cluster = 'cluster-a', host = 'host-a', permissions = defaultPermissions, superuser = false, api } = {}) {
  const props = vue.reactive({ cluster, host }), reads = [], cleanups = [], scope = vue.effectScope()
  const auth = vue.reactive({
    user: { id: 'user-a', project_id: 'project-a', is_superuser: superuser, permissions: [...permissions] },
    canAny(required) { return this.user.is_superuser || required.some(code => this.user.permissions.includes(code)) },
  })
  const component = loadFrontend('../src/components/KubeHostRoleBadge.vue', {
    vue: { ...vue, onMounted() {}, onActivated() {}, onDeactivated() {}, onBeforeUnmount: callback => cleanups.push(callback) },
    'vue-i18n': { useI18n: () => ({ t: key => key }) },
    '@/stores/auth': { useAuthStore: () => auth },
    '@/api/kubernetesTopology': api ?? {
      subscribeHostTopology(cluster, scope, project, initial) { void initial(); return () => {} },
      getHostNodeTopology(cluster, permissionScope) { const pending = deferred(); reads.push({ cluster, scope: permissionScope, ...pending }); return pending.promise },
    },
    '@/api/resources': { apiErrorMessage: error => error.message },
    '@/utils/kubernetesRoles': roleHelpers,
  }, { localStorage: { getItem: () => 'project-a' } }).default
  const state = scope.run(() => component.setup(props, { expose() {} }))
  return { state, props, auth, reads, stop() { cleanups.forEach(callback => callback()); scope.stop() } }
}

test('主机角色仅来自已确认匹配的真实节点，双角色及节点名称保持准确', async () => {
  const fixture = badgeHarness()
  fixture.reads[0].resolve(topologyFor('cluster-a', { roles: ['control-plane', 'worker'] }))
  await settle()
  assert.deepEqual([...fixture.state.roles.value], ['control-plane', 'worker'])
  assert.match(fixture.state.description.value, /nodeRoles.controlPlane \/ nodeRoles.worker/)
  assert.match(fixture.state.description.value, /node-a/)
  fixture.stop()
})

test('未匹配、探测失败和没有主机读取权限的响应不会被当成Worker', async () => {
  for (const options of [{ state: 'unmatched', roles: ['worker'] }, { state: 'unavailable', roles: ['worker'] }, { hosts: null }, { hosts: [] }]) {
    const fixture = badgeHarness()
    fixture.reads[0].resolve(topologyFor('cluster-a', options)); await settle()
    assert.deepEqual([...fixture.state.roles.value], [])
    assert.equal(fixture.state.description.value, options.state === 'unmatched' ? 'k8sTopology.hostUnmatched' : 'k8sTopology.rolesUnavailable')
    fixture.stop()
  }
})

test('没有节点查看权限或缺少主机/集群选择时不会发送拓扑请求', () => {
  for (const options of [{ permissions: ['cluster.read'] }, { cluster: '' }, { host: '' }]) {
    const fixture = badgeHarness(options)
    assert.equal(fixture.reads.length, 0)
    assert.equal(fixture.state.loading.value, false)
    assert.equal(fixture.state.data.value, undefined)
    fixture.stop()
  }
})

test('切换集群、主机或卸载后，迟到响应不能覆盖新上下文', async () => {
  const fixture = badgeHarness()
  fixture.props.cluster = 'cluster-b'; await vue.nextTick()
  assert.equal(fixture.reads.length, 2)
  fixture.reads[1].resolve(topologyFor('cluster-b', { roles: ['worker'] })); await settle()
  fixture.reads[0].resolve(topologyFor('cluster-a')); await settle()
  assert.equal(fixture.state.data.value.cluster_id, 'cluster-b')
  assert.deepEqual([...fixture.state.roles.value], ['worker'])
  fixture.props.host = 'host-b'; await vue.nextTick()
  assert.equal(fixture.state.data.value, undefined)
  const late = fixture.reads[2]
  fixture.stop(); late.resolve(topologyFor('cluster-b')); await settle()
  assert.equal(fixture.state.data.value, undefined)
})

test('权限被撤销或集群选择清空会立即结束加载，旧响应不可恢复主机角色', async () => {
  for (const change of ['permission', 'cluster']) {
    const fixture = badgeHarness()
    assert.equal(fixture.state.loading.value, true)
    if (change === 'permission') fixture.auth.user.permissions = ['cluster.read']
    else fixture.props.cluster = ''
    await vue.nextTick()
    assert.equal(fixture.state.loading.value, false)
    assert.equal(fixture.state.error.value, '')
    fixture.reads[0].resolve(topologyFor('cluster-a')); await settle()
    assert.equal(fixture.state.data.value, undefined)
    assert.deepEqual([...fixture.state.roles.value], [])
    fixture.stop()
  }
})

test('API失败清除旧角色并提供失败原因，重试成功后恢复真实角色', async () => {
  const fixture = badgeHarness()
  fixture.reads[0].resolve(topologyFor('cluster-a')); await settle()
  const failed = fixture.state.load()
  fixture.reads[1].reject(new Error('节点信息读取失败')); await failed
  assert.equal(fixture.state.data.value, undefined)
  assert.equal(fixture.state.description.value, '节点信息读取失败')
  const retry = fixture.state.load()
  fixture.reads[2].resolve(topologyFor('cluster-a', { roles: ['worker'] })); await retry
  assert.deepEqual([...fixture.state.roles.value], ['worker'])
  assert.equal(fixture.state.error.value, '')
  fixture.stop()
})

test('权限集和管理员状态改变会使用不同缓存scope，即使节点与主机查看权限未变', async () => {
  const fixture = badgeHarness()
  const initial = fixture.reads[0].scope
  fixture.auth.user.permissions.push('kubernetes.workload.read'); await vue.nextTick()
  assert.equal(fixture.reads.length, 2)
  const withPods = fixture.reads[1].scope
  assert.notEqual(withPods, initial)
  fixture.auth.user.is_superuser = true; await vue.nextTick()
  assert.equal(fixture.reads.length, 3)
  assert.notEqual(fixture.reads[2].scope, withPods)
  fixture.auth.user.project_id = 'project-b'; await vue.nextTick()
  assert.equal(fixture.reads.length, 4)
  assert.notEqual(fixture.reads[3].scope, fixture.reads[2].scope)
  fixture.auth.user.id = 'user-b'; await vue.nextTick()
  assert.equal(fixture.reads.length, 5)
  assert.notEqual(fixture.reads[4].scope, fixture.reads[3].scope)
  fixture.auth.user.department_id = 'other-department'; await vue.nextTick()
  assert.equal(fixture.reads.length, 6)
  assert.notEqual(fixture.reads[5].scope, fixture.reads[4].scope)
  fixture.stop()
})

function cacheHarness() {
  const reads = [], clock = { now: 1_000_000 }
  const subscriptions = [], document = Object.assign(new EventTarget(), { hidden: false })
  const storage = { project: 'project-a', getItem: () => storage.project }
  let ready = false
  const api = loadFrontend('../src/api/kubernetesTopology.ts', {
    '@/utils/deliveryEvents': { subscribeDeliveryEvents(subscriber) {
      subscriptions.push(subscriber)
      if (ready) subscriber.initial()
      return () => { subscriber.closed = true }
    } },
    '@/api/client': { __esModule: true, default: { get: (path, options) => { const pending = deferred(); reads.push({ path, options, ...pending }); return pending.promise } } },
  }, { Date: { now: () => clock.now }, document, localStorage: storage })
  function emit(event) {
    for (const item of subscriptions) {
      if (item.closed) continue
      if (!ready && event.type === 'resync') item.initial()
      else item.event(event)
    }
    if (event.type === 'resync') ready = true
  }
  const changed = (...ids) => emit({ type: 'changed', resources: ['cluster_topology'], changes: ids.map(id => ({ resource: 'cluster_topology', id })) })
  const visible = value => {
    document.hidden = !value
    document.dispatchEvent(new Event('visibilitychange'))
    if (value) emit({ type: 'resync' })
  }
  const clusters = () => reads.map(read => read.path.split('/')[3])
  async function finish() {
    for (const [index, cluster] of clusters().entries()) reads[index].resolve({ data: topologyFor(cluster) })
    await new Promise(resolve => setImmediate(resolve))
  }
  return { api, reads, clock, subscriptions, emit, changed, visible, clusters, finish, storage }
}

test('同集群同scope的并发主机徽标共用一个请求，成功结果只在TTL内复用', async () => {
  const { api, reads, clock } = cacheHarness()
  const first = api.getHostNodeTopology('cluster-a', 'user-a:project-a:node-host-read')
  const concurrent = api.getHostNodeTopology('cluster-a', 'user-a:project-a:node-host-read')
  assert.equal(first, concurrent)
  assert.equal(reads.length, 1)
  const result = topologyFor('cluster-a')
  reads[0].resolve({ data: result })
  assert.equal(await first, result)
  clock.now += 19_999
  assert.equal(await api.getHostNodeTopology('cluster-a', 'user-a:project-a:node-host-read'), result)
  assert.equal(reads.length, 1)
  clock.now += 1
  const refreshed = api.getHostNodeTopology('cluster-a', 'user-a:project-a:node-host-read')
  assert.equal(reads.length, 2)
  reads[1].resolve({ data: result }); await refreshed
})

test('用户、项目、权限scope以及cluster各自隔离，不复用其他上下文的结果', async () => {
  const { api, reads } = cacheHarness()
  const contexts = [['cluster-a', 'user-a:project-a:node-host-read'], ['cluster-a', 'user-b:project-a:node-host-read'], ['cluster-a', 'user-a:project-b:node-host-read'], ['cluster-a', 'user-a:project-a:node-read'], ['cluster-b', 'user-a:project-a:node-host-read']]
  const promises = contexts.map(([cluster, scope]) => api.getHostNodeTopology(cluster, scope))
  assert.equal(reads.length, contexts.length)
  for (let index = 0; index < reads.length; index += 1) reads[index].resolve({ data: topologyFor(contexts[index][0]) })
  await Promise.all(promises)
})

test('请求失败不会留下失败缓存，后续重试会重新请求；独立拓扑读取传递取消信号', async () => {
  const { api, reads } = cacheHarness()
  const first = api.getHostNodeTopology('cluster-a', 'reader')
  reads[0].reject(new Error('temporary failure'))
  await assert.rejects(first, /temporary failure/)
  const retry = api.getHostNodeTopology('cluster-a', 'reader')
  assert.equal(reads.length, 2)
  reads[1].resolve({ data: topologyFor('cluster-a') }); await retry
  const abort = new AbortController()
  const direct = api.getClusterNodeTopology('team/cluster', abort.signal)
  assert.equal(reads[2].path, '/kubernetes/clusters/team%2Fcluster/topology')
  assert.equal(reads[2].options.signal, abort.signal)
  assert.equal(reads[2].options.timeout, 35_000)
  reads[2].resolve({ data: topologyFor('team/cluster') }); await direct
})

test('主机徽标随共享状态连接握手加载，同集群只订阅和读取一次，最后一行卸载后退订', async () => {
  const { api, reads, subscriptions, emit, changed, finish } = cacheHarness()
  const first = badgeHarness({ api }), second = badgeHarness({ api })
  assert.equal(reads.length, 0)
  assert.equal(subscriptions.length, 1)
  assert.deepEqual(subscriptions[0].scope(), { cluster_topology: ['cluster-a'] })
  emit({ type: 'resync' })
  assert.equal(reads.length, 1)
  const late = badgeHarness({ api })
  await finish()
  assert.equal(reads.length, 1)
  for (const badge of [first, second, late]) assert.deepEqual([...badge.state.roles.value], ['control-plane'])
  first.stop()
  assert.ok(!subscriptions[0].closed)
  changed('cluster-a')
  assert.equal(reads.length, 2)
  reads[1].resolve({ data: topologyFor('cluster-a', { roles: ['worker'] }) })
  await finish()
  for (const badge of [second, late]) assert.deepEqual([...badge.state.roles.value], ['worker'])
  second.stop()
  assert.ok(!subscriptions[0].closed)
  late.stop()
  assert.ok(subscriptions[0].closed)
})

test('四个集群同时接收节点变化，精确刷新受影响集群，手动刷新和断线恢复校准所有在看的集群', async () => {
  const { api, subscriptions, emit, changed, clusters, finish } = cacheHarness()
  emit({ type: 'resync' })
  const ids = ['a', 'b', 'c', 'd']
  const badges = ids.map(cluster => badgeHarness({ api, cluster }))
  assert.deepEqual(subscriptions.flatMap(item => item.scope().cluster_topology), ids)
  await finish()
  assert.deepEqual(clusters(), ids)
  emit({ type: 'changed', resources: ['clusters'], changes: [{ resource: 'clusters', id: 'c' }] })
  changed('other')
  assert.deepEqual(clusters(), ids)
  changed('c', 'd', 'c')
  assert.deepEqual(clusters(), [...ids, 'c', 'd'])
  await finish()
  badges[0].stop()
  changed('a')
  api.refreshHostTopologies()
  assert.deepEqual(clusters().slice(6), ['b', 'c', 'd'])
  await finish()
  emit({ type: 'resync' })
  assert.deepEqual(clusters().slice(9), ['b', 'c', 'd'])
  await finish()
  badges.slice(1).forEach(badge => badge.stop())
  assert.ok(subscriptions.every(item => item.closed))
  assert.equal(subscriptions.length, 4)
})

test('在途与后台变更合并一次，切换项目、撤销权限和卸载后不读取旧集群', async () => {
  const { api, emit, changed, visible, clusters, finish, subscriptions, storage } = cacheHarness()
  const badge = badgeHarness({ api, cluster: 'c' })
  visible(false)
  emit({ type: 'resync' })
  changed('c')
  assert.deepEqual(clusters(), [])
  visible(true)
  changed('c'); changed('c')
  assert.deepEqual(clusters(), ['c'])
  await finish()
  assert.deepEqual(clusters(), ['c', 'c'])
  visible(false)
  changed('c'); changed('c')
  await finish()
  assert.deepEqual(clusters(), ['c', 'c'])
  visible(true)
  assert.deepEqual(clusters(), ['c', 'c', 'c'])
  await finish()
  storage.project = 'project-b'
  emit({ type: 'resync' })
  api.refreshHostTopologies()
  assert.equal(clusters().length, 3)
  badge.auth.user.permissions = ['cluster.read']
  await vue.nextTick()
  assert.ok(subscriptions[0].closed)
  assert.equal(badge.state.data.value, undefined)
  storage.project = 'project-a'
  visible(true)
  changed('c')
  assert.equal(clusters().length, 3)
  badge.stop()
})
