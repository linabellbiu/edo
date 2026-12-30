import assert from 'node:assert/strict'
import { test } from 'node:test'
import * as vue from 'vue'
import { componentHarness, loadFrontend } from './acceptanceHarness.mjs'

const flush = () => new Promise(resolve => setImmediate(resolve))

test('主机与集群按变更范围读取，页面隐藏、忙碌期间合并变更，离开后停止订阅', async t => {
  const document = new EventTarget(), blocked = vue.ref(false), reads = []
  let listener
  const {subscribeHostEvents} = loadFrontend('../src/composables/useHostEvents.ts', {
    vue, '@/utils/deliveryEvents': {subscribeDeliveryEvents(value) {
      listener = value
      value.initial()
      return () => { listener = undefined }
    }},
  }, {document})
  const stop = subscribeHostEvents({
    scope: () => ({ hosts: ['a'], host_resources: ['a'], clusters: ['b'] }),
    initial: async () => { reads.push('initial') },
    blocked: () => blocked.value,
    hosts: async full => { reads.push(full ? 'full' : 'status') },
    clusters: async () => { reads.push('clusters') },
  })
  t.after(stop)
  const change = (...resources) => listener.event({type: 'changed', resources})
  await flush()
  change('docker_containers')
  change('hosts'); await flush()
  change('clusters'); await flush()
  assert.deepEqual(reads.splice(0), ['initial', 'status', 'clusters'])
  document.hidden = true
  change('hosts')
  change('host_resources')
  change('clusters'); await flush()
  assert.deepEqual(reads, [])
  document.hidden = false
  blocked.value = true
  document.dispatchEvent(new Event('visibilitychange'))
  listener.event({ type: 'resync' })
  await flush()
  assert.deepEqual(reads, [])
  blocked.value = false; await flush()
  assert.deepEqual(reads.splice(0), ['full', 'clusters'])
  listener.event({type: 'resync'}); await flush()
  assert.deepEqual(reads.splice(0), ['full', 'clusters'])
  stop()
  assert.equal(listener, undefined)
})

test('一百台主机与集群只订阅当页和打开的详情，翻页和筛选后校准新范围', async t => {
  const rows = Array.from({ length: 100 }, (_, i) => ({
    id: `h-${i}`, name: `主机 ${i}`, capabilities: [], is_active: true,
  }))
  const clusters = rows.map((host, i) => ({ id: `c-${i}`, name: `集群 ${i}`, hosts: [host], is_active: true }))
  const modules = {
    '@/utils/resourceList': loadFrontend('../src/utils/resourceList.ts', { vue }),
    '@/utils/infrastructureRelations': loadFrontend('../src/utils/infrastructureRelations.ts'),
    vue: { ...vue, onMounted() {}, onBeforeUnmount() {}, onActivated() {}, onDeactivated() {} },
  }
  const view = componentHarness('../src/views/HostView.vue', { codes: ['cluster.read'], modules })
  const inventory = componentHarness('../src/components/ClusterInventory.vue', { codes: ['cluster.read'], modules, props: { hosts: rows, clusters } })
  t.after(view.stop)
  t.after(inventory.stop)
  const reads = []
  let subscriber
  const { subscribeHostEvents } = loadFrontend('../src/composables/useHostEvents.ts', {
    vue, '@/utils/deliveryEvents': { subscribeDeliveryEvents(value) {
      subscriber = value
      value.initial()
      return () => { subscriber = undefined }
    } },
  }, { document: { hidden: false } })
  const stop = subscribeHostEvents({
    scope: () => view.state.hostEventScope.value,
    initial: async () => {
      reads.push('initial')
      view.state.hosts.value = rows
      view.state.clusters.value = clusters
    },
    blocked: () => false,
    hosts: async full => { reads.push(full ? 'full' : 'status') },
    clusters: async () => { reads.push('clusters') },
  })
  t.after(stop)
  const ids = (items, offset) => items.slice(offset, offset + 10).map(item => item.id)
  await flush()
  assert.deepEqual(reads.splice(0), ['initial'])
  assert.deepEqual(subscriber.scope(), { hosts: ids(rows, 0), host_resources: ids(rows, 0), clusters: ids(clusters, 0) })
  view.state.changeHostPage({ current: 2 })
  await flush()
  assert.deepEqual(subscriber.scope(), { hosts: ids(rows, 10), host_resources: ids(rows, 10), clusters: ids(clusters, 10) })
  assert.deepEqual(reads.splice(0), ['full', 'clusters'])
  subscriber.event({ type: 'changed', resources: ['hosts', 'clusters'], changes: [{ resource: 'hosts', id: 'h-0' }, { resource: 'clusters', id: 'c-0' }] })
  assert.deepEqual(reads, [])
  view.state.selectedID.value = 'h-99'
  view.state.detailOpen.value = true
  await flush()
  assert.deepEqual(subscriber.scope().hosts, [...ids(rows, 10), 'h-99'])
  assert.deepEqual(subscriber.scope().clusters, [...ids(clusters, 10), 'c-99'])
  view.state.detailOpen.value = false
  view.route.query.view = 'clusters'
  view.state.clusterInventory.value = { connectionClusters: inventory.state.connectionClusters }
  await flush()
  assert.deepEqual(subscriber.scope(), { hosts: ids(rows, 0), clusters: ids(clusters, 0) })
  inventory.state.changePage({ current: 2 })
  await flush()
  assert.deepEqual(subscriber.scope(), { hosts: ids(rows, 10), clusters: ids(clusters, 10) })
  inventory.state.query.value = '集群 99'
  await flush()
  assert.deepEqual(subscriber.scope(), { hosts: ['h-99'], clusters: ['c-99'] })
  inventory.state.query.value = '不存在'
  await flush()
  assert.deepEqual(subscriber.scope(), { hosts: [], clusters: [] })
  reads.splice(0)
  subscriber.event({ type: 'changed', resources: ['clusters'] })
  await flush()
  assert.deepEqual(reads, ['clusters'])
  stop()
  assert.equal(subscriber, undefined)
})
