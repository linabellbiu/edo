import { test } from 'node:test'
import assert from 'node:assert/strict'
import { reactive } from 'vue'
import { componentHarness } from './acceptanceHarness.mjs'

const flush = () => new Promise(resolve => setImmediate(resolve))
function proxy(t, api, permissions = ['kubernetes.network.create']) {
  const auth = reactive({ user: { id: 'owner', project_id: 'project' }, authorizationReady: true, canAny: codes => codes.some(code => permissions.includes(code)) })
  const props = reactive({ cluster: 'cluster-a', active: true, object: { kind: 'Service', metadata: { namespace: 'dev', name: 'site', uid: 'uid', resourceVersion: '15' }, spec: { ports: [{ port: 53, protocol: 'UDP' }, { port: 8080 }] } } })
  const h = componentHarness('../src/components/KubeIngressProxy.vue', { props, api, modules: { '@/stores/auth': { useAuthStore: () => auth } } })
  t.after(h.stop)
  Object.assign(h.state.form, { host: 'Site.example.test', class: 'team', issuer_kind: 'Issuer', issuer: 'alpha' })
  return { ...h, props, auth }
}

test('代理按 Service 真正的 TCP 端口检查，确认与服务版本及入口类绑定', async t => {
  const h = proxy(t, { post: async path => ({ data: path.endsWith('/validate') ? { confirmation: 'review', name: 'url' } : { uid: 'created' } }) })
  const state = h.state
  state.submit(true)
  assert.equal(h.requests.length, 0)
  state.submit(false)
  await flush()
  assert.deepEqual(h.requests[0].body, { host: 'site.example.test', class: 'team', issuer_kind: 'Issuer', issuer: 'alpha', preview: false, port: 8080, confirmation: '', cluster: 'cluster-a', namespace: 'dev', service: 'site', uid: 'uid', resource_version: '15' })
  assert.equal(state.checked.value.confirmation, 'review')
  state.form.class = 'another-class'
  assert.equal(state.checked.value, undefined)
  state.submit(false)
  await flush()
  h.props.object.metadata.resourceVersion = '16'
  assert.equal(state.checked.value, undefined)
  state.submit(false)
  await flush()
  state.submit(true)
  state.submit(true)
  await flush()
  assert.equal(h.requests.filter(item => item.path === '/deployments/ingress-proxies').length, 1)
  assert.equal(h.requests.at(-1).body.confirmation, 'review')
  assert.equal(state.checked.value.uid, 'created')
})

test('切换集群时丢弃旧检查，只有网络创建权限不可冒充 PR 预览来源', async t => {
  let resolve
  const h = proxy(t, { post: () => new Promise(done => { resolve = done }) })
  h.state.form.preview = true
  h.state.submit(false)
  assert.equal(h.requests.length, 0)
  h.state.form.preview = false
  h.state.submit(false)
  h.props.cluster = 'cluster-b'
  resolve({ data: { confirmation: 'old' } })
  await flush()
  assert.equal(h.state.checked.value, undefined)
  assert.equal(h.state.busy.value, '')
})
