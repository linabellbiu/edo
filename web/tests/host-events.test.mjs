import assert from 'node:assert/strict'
import { test } from 'node:test'
import * as vue from 'vue'
import { loadFrontend } from './acceptanceHarness.mjs'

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
  document.dispatchEvent(new Event('visibilitychange')); await flush()
  assert.deepEqual(reads, [])
  blocked.value = false; await flush()
  assert.deepEqual(reads.splice(0), ['full', 'clusters'])
  listener.event({type: 'resync'}); await flush()
  assert.deepEqual(reads.splice(0), ['full', 'clusters'])
  stop()
  assert.equal(listener, undefined)
})
