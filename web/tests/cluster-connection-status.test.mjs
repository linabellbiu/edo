import assert from 'node:assert/strict'
import { test } from 'node:test'
import * as vue from 'vue'
import { componentHarness, loadFrontend } from './acceptanceHarness.mjs'

const settle = () => new Promise(resolve => setImmediate(resolve))
const deferred = () => { let resolve, reject; const promise = new Promise((yes, no) => { resolve = yes; reject = no }); return { promise, resolve, reject } }
const cluster = (id, is_active = true) => ({ id, name: id, is_active })
const status = (cluster_id, state, message = '', expires_at = '2030-01-01T00:00:00Z') => ({ cluster_id, status: state, reason: '', message, expires_at, checked_at: state === 'checking' ? undefined : '2026-11-18T00:00:00Z', checking: state === 'checking' })
function connectionAPI(read) {
  const storage = { project: 'project-a' }, auth = vue.reactive({ authorizationReady: true, user: { id: 'operator', project_id: 'project-a', permissions: ['cluster.read'] }, canAny: codes => codes.includes('cluster.read') })
  const calls = [], timers = new Map(), callbacks = new Map()
  let timerID = 0
  const modules = { vue, '@/stores/auth': { useAuthStore: () => auth }, '@/api/resources': { apiErrorMessage: error => error.message }, '@/api/client': { __esModule: true, default: { get: (path, options) => { calls.push({ path, options }); return read(calls.length, options) } } } }
  const subscriptions = new Set()
  modules['@/utils/deliveryEvents'] = { subscribeDeliveryEvents(subscriber) {
    subscriptions.add(subscriber)
    subscriber.initial()
    return () => subscriptions.delete(subscriber)
  } }
  const globals = { localStorage: { getItem: () => storage.project }, window: { addEventListener: (event, callback) => callbacks.set(event, callback), removeEventListener: event => callbacks.delete(event) }, setTimeout: (callback, delay) => { timers.set(++timerID, { callback, delay }); return timerID }, clearTimeout: id => timers.delete(id) }
  globals.document = { hidden: false, addEventListener: globals.window.addEventListener, removeEventListener: globals.window.removeEventListener }
  const api = loadFrontend('../src/utils/clusterConnection.ts', modules, globals)
  return { api, auth, storage, calls, timers, callbacks, subscriptions, document: globals.document, emit: event => subscriptions.forEach(item => item.event(event)) }
}
function harness(t, read) {
  const h = connectionAPI(read)
  const clusters = vue.ref([cluster('fast'), cluster('slow')]), enabled = vue.ref(true), scope = vue.effectScope()
  const state = scope.run(() => h.api.useClusterConnections(() => clusters.value, () => enabled.value))
  t.after(() => scope.stop())
  return { ...h, state, clusters, enabled }
}

test('快速发布省略连接开关时读取现有快照，显式禁用后清空状态并停止读取', async t => {
  const h = connectionAPI(() => Promise.resolve({ data: { statuses: [status('active', 'connected'), status('other', 'restricted')] } }))
  const select = loadFrontend('../src/components/KubernetesClusterSelect.vue', { vue, '@/utils/clusterConnection': h.api }).default
  // 由 Vue 挂载并解析布尔属性，直接调用 setup 会跳过省略属性时的默认值处理。
  let state
  const component = { ...select, setup(props, context) { state = select.setup(props, context); return () => null } }
  const props = vue.reactive({ clusters: [cluster('active'), cluster('other')], value: 'active' })
  const renderer = vue.createRenderer({ createComment: () => ({}), insert() {}, remove() {}, parentNode() {}, nextSibling() {} })
  const app = renderer.createApp(() => vue.h(component, { ...props }))
  app.mount({})
  t.after(() => app.unmount())
  await settle()
  assert.equal(h.calls.length, 1)
  assert.equal(h.calls[0].path, '/kubernetes/clusters/connection-statuses')
  assert.deepEqual(h.calls[0].options.params, { ids: 'active' })
  assert.deepEqual([...h.subscriptions].map(item => item.scope()), [{ clusters: ['active'] }])
  assert.equal(h.calls[0].options.headers['X-EDO-Project-ID'], 'project-a')
  assert.equal(state.selectedConnection.value.status, 'connected')
  assert.deepEqual(state.options.value.map(option => option.label), ['active (已连接)', 'other (未检测)'])
  props.readConnectionStatus = false
  await settle()
  assert.equal(state.selectedConnection.value, undefined)
  assert.equal(h.subscriptions.size, 0)
  assert.equal(h.timers.size, 0)
  assert.equal(h.calls.length, 1)
})

test('慢集群检测不会阻塞快集群回填；使用批量接口并独立保留状态', async t => {
  const h = harness(t, call => Promise.resolve({ data: { statuses: call === 1 ? [status('fast', 'connected', '连接正常'), status('slow', 'checking', '正在检测集群连接')] : [status('fast', 'connected', '连接正常'), status('slow', 'unreachable', 'EDO 无法连接集群，请检查网络')] } }))
  await settle()
  assert.equal(h.calls[0].path, '/kubernetes/clusters/connection-statuses')
  assert.equal(h.calls[0].options.params.ids, 'fast,slow')
  assert.equal(h.calls[0].options.params.refresh, undefined)
  assert.equal(h.state.statuses.value.fast.status, 'connected')
  assert.equal(h.state.statuses.value.slow.status, 'checking')
  assert.equal(h.state.pending.value, false)
  assert.equal(h.state.statuses.value.slow.refreshing, false)
  assert.equal(h.timers.size, 0)
  await h.state.refresh()
  assert.equal(h.calls[1].options.params.refresh, true)
  assert.equal(h.state.statuses.value.fast.status, 'connected')
  assert.equal(h.state.statuses.value.slow.status, 'unreachable')
})

test('刷新和读取失败都保留上次结果及过期时间，只有手动刷新显示动画', async t => {
  const next = deferred()
  const h = harness(t, call => call === 1 ? Promise.resolve({ data: { statuses: [status('fast', 'connected', '连接正常', '2000-01-01T00:00:00Z')] } }) : next.promise)
  await settle()
  const pending = h.state.refresh()
  assert.equal(h.state.statuses.value.fast.status, 'connected')
  assert.equal(h.state.statuses.value.fast.expires_at, '2000-01-01T00:00:00Z')
  assert.equal(h.state.statuses.value.fast.refreshing, true)
  next.reject(new Error('暂时无法读取连接状态'))
  await pending
  assert.equal(h.state.statuses.value.fast.status, 'connected')
  assert.equal(h.state.statuses.value.fast.refreshing, false)
  assert.equal(h.state.error.value, '暂时无法读取连接状态')
  assert.equal(h.state.pending.value, false)
})

test('切换项目或撤销授权取消旧请求，迟到结果不进入新范围', async t => {
  const old = deferred(), fresh = deferred()
  const h = harness(t, call => call === 1 ? old.promise : fresh.promise)
  h.storage.project = 'project-b'
  h.auth.user.project_id = 'project-b'
  assert.equal(h.calls[0].options.signal.aborted, true)
  fresh.resolve({ data: { statuses: [status('fast', 'restricted', '没有集群访问权限')] } })
  await settle()
  old.resolve({ data: { statuses: [status('fast', 'connected', '旧项目成功')] } })
  await settle()
  assert.equal(h.state.statuses.value.fast.status, 'restricted')
  h.auth.authorizationReady = false
  assert.deepEqual(h.state.statuses.value, {})
  const count = h.calls.length
  await h.state.refresh()
  assert.equal(h.calls.length, count)
})

test('集群选择保留失联值且允许保存配置，失联与权限受限均有明确标签', t => {
  const statuses = vue.ref({ offline: status('offline', 'unreachable', 'EDO 无法连接集群，请检查网络'), restricted: status('restricted', 'restricted', '没有集群访问权限') })
  const helpers = loadFrontend('../src/utils/clusterConnection.ts', { vue })
  const props = vue.reactive({ clusters: [cluster('offline'), cluster('restricted'), cluster('disabled', false)], value: 'offline' })
  const h = componentHarness('../src/components/KubernetesClusterSelect.vue', { props, modules: { '@/utils/clusterConnection': { ...helpers, useClusterConnections: () => ({ statuses, error: vue.ref(''), pending: vue.ref(false), refresh() {} }) } } })
  t.after(h.stop)
  assert.equal(h.state.options.value.find(option => option.value === 'offline').label, 'offline (未连接)')
  assert.equal(h.state.options.value.find(option => option.value === 'offline').disabled, false)
  assert.equal(h.state.options.value.find(option => option.value === 'restricted').label, 'restricted (访问受限)')
  assert.equal(h.state.selectedConnection.value.message, 'EDO 无法连接集群，请检查网络')
  assert.deepEqual(h.events, [], '状态不能修改草稿或上报阻止保存的字段异常')
  props.value = 'disabled'
  assert.equal(h.state.options.value.find(option => option.value === 'disabled').disabled, true)
  props.value = 'deleted'
  assert.equal(h.state.options.value.at(-1).value, 'deleted')
  assert.equal(h.state.options.value.at(-1).disabled, true)
  assert.equal(helpers.clusterConnectionLabel(cluster('unknown')), '未检测')
  assert.equal(helpers.clusterConnectionLabel(cluster('disabled', false), status('disabled', 'connected')), '已停用')
})

test('选择框收起只订阅已选项，展开只增加实际可见项，滚动、搜索及关闭立即释放旧范围', t => {
  const helpers = loadFrontend('../src/utils/clusterConnection.ts', { vue })
  const props = vue.reactive({ clusters: Array.from({ length: 600 }, (_, index) => cluster(`cluster-${index}`)), value: 'cluster-599' })
  let requested, observer, commitVisible
  class IntersectionObserver {
    nodes = new Set()
    constructor(callback) { this.callback = callback; observer = this }
    observe(node) { this.nodes.add(node) }
    unobserve(node) { this.nodes.delete(node) }
    disconnect() { this.nodes.clear() }
    show(...ids) {
      this.callback([...this.nodes].map(target => ({ target, isIntersecting: ids.includes(target.id), intersectionRatio: ids.includes(target.id) ? 1 : 0 })), this)
    }
  }
  const h = componentHarness('../src/components/KubernetesClusterSelect.vue', { props, globals: {
    IntersectionObserver,
    setTimeout: callback => { commitVisible = callback; return 1 },
    clearTimeout: () => { commitVisible = undefined },
  }, modules: { '@/utils/clusterConnection': { ...helpers, useClusterConnections: getter => { requested = getter; return { statuses: vue.ref({}), error: vue.ref(''), pending: vue.ref(false), refresh() {} } } } } })
  t.after(h.stop)
  const ids = () => requested().map(row => row.id)
  const nodes = [0, 1, 2, 3, 599].map(id => ({ id }))
  const option = h.state.vClusterOption
  nodes.forEach(node => option.mounted(node, { value: `cluster-${node.id}` }))
  assert.deepEqual(ids(), ['cluster-599'])
  h.state.dropdownChanged(true)
  observer.show(0, 1, 599)
  assert.deepEqual(ids(), ['cluster-599'])
  commitVisible()
  assert.deepEqual(ids(), ['cluster-599', 'cluster-0', 'cluster-1'])
  observer.show(2, 3)
  commitVisible()
  assert.deepEqual(ids(), ['cluster-599', 'cluster-2', 'cluster-3'])
  option.unmounted(nodes[2])
  option.updated(nodes[3], { value: 'cluster-550', oldValue: 'cluster-3' })
  commitVisible()
  assert.deepEqual(ids(), ['cluster-599', 'cluster-550'])
  h.state.dropdownChanged(false)
  assert.equal(observer.nodes.size, 0)
  assert.equal(commitVisible, undefined)
  assert.deepEqual(ids(), ['cluster-599'])
  assert.equal(props.value, 'cluster-599')
  assert.deepEqual(h.events, [])
  props.value = ''
  assert.deepEqual(ids(), [])
})

test('首屏读取和后台更新只显示静态状态，手动刷新动画在结果完成时停止', async t => {
  const initial = deferred(), manual = deferred()
  const last = status('fast', 'connected', '连接正常')
  const h = harness(t, call => call === 1 ? initial.promise : call === 2 ? manual.promise : Promise.resolve({ data: { statuses: [status('fast', 'unreachable', '连接失败')] } }))
  assert.equal(h.state.statuses.value.fast.status, 'unknown')
  assert.equal(h.state.pending.value, false)
  initial.resolve({ data: { statuses: [{ ...last, checking: true }] } })
  await settle()
  assert.equal(h.state.statuses.value.fast.status, 'connected')
  assert.equal(h.state.statuses.value.fast.refreshing, false)
  const refreshing = h.state.refresh()
  assert.equal(h.state.pending.value, true)
  manual.resolve({ data: { statuses: [{ ...last, checking: true }] } })
  await refreshing
  assert.equal(h.state.pending.value, true)
  assert.equal(h.timers.size, 0)
  h.emit({ type: 'changed', resources: ['clusters'] })
  await settle()
  assert.equal(h.calls[2].options.params.refresh, undefined)
  assert.equal(h.state.statuses.value.fast.status, 'unreachable')
  assert.equal(h.state.pending.value, false)
})

test('手动检测先收到完成通知也能结束等待，同状态事件只补读一次', async t => {
  const queued = deferred()
  const h = harness(t, call => call === 2 ? queued.promise : Promise.resolve({ data: { statuses: [status('fast', 'connected')] } }))
  await settle()
  h.emit({ type: 'changed', resources: ['hosts'] })
  h.emit({ type: 'changed', resources: ['clusters'], changes: [{ resource: 'clusters', id: 'other' }] })
  assert.equal(h.calls.length, 1)
  const pending = h.state.refresh()
  for (let i = 0; i < 3; i++) h.emit({ type: 'changed', changes: [{ resource: 'clusters', id: 'fast' }] })
  assert.equal(h.calls.length, 2)
  queued.resolve({ data: { statuses: [{ ...status('fast', 'connected'), checking: true }] } })
  await pending
  await settle()
  assert.equal(h.state.pending.value, false)
  assert.equal(h.calls.length, 3)
  assert.equal(h.calls[2].options.params.refresh, undefined)
  assert.equal(h.timers.size, 0)
})

test('隐藏期间合并连接状态通知，恢复和断线重连仅按需读取', async t => {
  const h = harness(t, () => Promise.resolve({ data: { statuses: [status('fast', 'connected')] } }))
  await settle()
  h.document.hidden = true
  h.callbacks.get('visibilitychange')()
  h.emit({ type: 'changed', resources: ['clusters'] })
  h.emit({ type: 'resync' })
  assert.equal(h.calls.length, 1)
  h.document.hidden = false
  h.callbacks.get('visibilitychange')()
  assert.equal(h.calls.length, 1, '等待恢复订阅后统一校准')
  h.emit({ type: 'resync' })
  await settle()
  h.callbacks.get('visibilitychange')()
  assert.equal(h.calls.length, 2)
  h.emit({ type: 'resync' })
  await settle()
  assert.equal(h.calls.length, 3)
})

test('一百个集群仅订阅和查询当页十个，翻页释放旧范围，隐藏取消在途请求，离开和撤权停止', async t => {
  const h = connectionAPI(() => Promise.resolve({ data: { statuses: [] } }))
  const rows = Array.from({ length: 100 }, (_, index) => cluster(`cluster-${index}`))
  const list = componentHarness('../src/components/ClusterInventory.vue', {
    props: { clusters: rows, hosts: [], loading: false }, codes: ['cluster.read'],
    modules: {
      '@/utils/resourceList': loadFrontend('../src/utils/resourceList.ts', { vue }),
      '@/utils/infrastructureRelations': loadFrontend('../src/utils/infrastructureRelations.ts'),
    },
  })
  t.after(list.stop)
  const scope = vue.effectScope()
  t.after(() => scope.stop())
  scope.run(() => h.api.useClusterConnections(() => list.state.connectionClusters.value))
  const active = () => [...h.subscriptions].map(subscriber => subscriber.scope())
  const ids = offset => rows.slice(offset, offset + 10).map(row => row.id)
  await settle()
  assert.deepEqual(active(), [{ clusters: ids(0) }])
  assert.equal(h.calls.length, 1)
  assert.equal(h.calls[0].options.params.ids, ids(0).join(','))
  list.state.changePage({ current: 2 })
  assert.deepEqual(active(), [{ clusters: ids(10) }])
  assert.equal(h.calls.length, 2)
  assert.equal(h.calls[1].options.params.ids, ids(10).join(','))
  h.document.hidden = true
  h.callbacks.get('visibilitychange')()
  assert.ok(h.calls[1].options.signal.aborted)
  h.document.hidden = false
  h.callbacks.get('visibilitychange')()
  h.emit({ type: 'resync' })
  await settle()
  h.emit({ type: 'changed', resources: ['clusters'], changes: [{ resource: 'clusters', id: rows[0].id }] })
  assert.equal(h.calls.length, 3)
  h.auth.authorizationReady = false
  assert.deepEqual(active(), [])
  h.auth.authorizationReady = true
  assert.deepEqual(active(), [{ clusters: ids(10) }])
  scope.stop()
  assert.deepEqual(active(), [])
})

test('只核对有变化的集群，保留同页其他集群，页外信号不发请求', async t=>{
  const h=harness(t,(call,options)=>Promise.resolve({data:{statuses:options.params.ids.split(',').map(id=>status(id,call===1?'connected':'restricted'))}}))
  await settle()
  const changed=id=>h.emit({type:'changed',resources:['clusters'],changes:[{resource:'clusters',id}]})
  changed('hidden')
  changed('slow')
  await settle()
  assert.deepEqual(h.calls.map(item=>item.options.params.ids),['fast,slow','slow'])
  assert.equal(h.state.statuses.value.fast.status,'connected')
  assert.equal(h.state.statuses.value.slow.status,'restricted')
})
