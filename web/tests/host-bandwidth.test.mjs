import assert from 'node:assert/strict'
import { test } from 'node:test'
import * as vue from 'vue'
import axios from 'axios'
import { componentHarness, loadFrontend } from './acceptanceHarness.mjs'
import { createHostsPreviewAdapter, createHostsPreviewData } from './fixtures/hosts-preview-data.mjs'

const settle = async () => { await new Promise(resolve => setImmediate(resolve)); await vue.nextTick() }
const candidates = [{ id: 'a', name: '主站' }, { id: 'b', name: '备份' }, { id: 'c', name: '构建' }]
const basic = {
  version: '', enabled: false, total_mbps: 20, reserve_mbps: 10, margin_mbps: 1,
  interface: '', exclude_cidrs: [], members: [],
}
function setup(t, { enabled = false, id = 'a', put, get } = {}) {
  const row = {
    ...structuredClone(basic), primary_id: 'a', enabled, candidates, version: enabled ? 'v1' : '',
    state: enabled ? 'active' : 'disabled', message: '', primary_kbps: enabled ? 5600 : null, sampled_at: null,
    members: enabled ? [{ host_id: 'b', interface: 'eth0', max_mbps: 5, applied_kbps: 5000, state: 'active', message: '' }] : [],
  }
  const calls = [], props = vue.reactive({ host: candidates.find(h => h.id === id), disabled: false })
  let listener
  const client = {
    async get(path, config) {
      calls.push({ path, signal: config.signal })
      return { data: { bandwidth: get ? await get(path) : structuredClone(row) } }
    },
    async put(path, body, config) {
      calls.push({ path, body, signal: config.signal })
      return { data: { bandwidth: put ? await put(body) : { ...row, ...body, version: 'new', state: body.enabled ? 'pending' : 'removing' } } }
    },
  }
  const api = loadFrontend('../src/api/hostBandwidth.ts', { '@/api/client': { __esModule: true, default: client } })
  const h = componentHarness('../src/components/HostBandwidthDrawer.vue', { props, modules: {
    axios, '@/api/hostBandwidth': api, '@/utils/deliveryEvents': {
      observeChanges(resources, read, id) {
        assert.deepEqual(resources, ['host_bandwidth'])
        assert.equal(id, props.host.id)
        listener = read
        void read()
        return () => { listener = undefined }
      },
    },
  } })
  t.after(h.stop)
  return { ...h, row, calls, props, update: () => listener?.() }
}

test('主机限速仅对具备管理权限且已启用的远程 SSH 主机开放', async t => {
  const data = createHostsPreviewData('bandwidth')
  const codes = ['cluster.read', 'cluster.update', 'cluster.execute']
  for (const grants of [codes, ...codes.map(code => codes.filter(c => c !== code))]) {
    const view = componentHarness('../src/views/HostView.vue', { codes: grants, globals: { localStorage: { getItem: () => '' } }, modules: {
      '@/utils/resourceList': loadFrontend('../src/utils/resourceList.ts', { vue }),
      vue: { ...vue, onMounted() {}, onBeforeUnmount() {}, onActivated() {}, onDeactivated() {} },
    } })
    t.after(view.stop)
    const [local, edge, inactive] = data.hosts
    assert.equal(view.state.supportsBandwidth(local), false)
    assert.equal(view.state.supportsBandwidth(inactive), false)
    assert.equal(view.state.supportsBandwidth({ ...edge, capabilities: [] }), false)
    assert.equal(view.state.supportsBandwidth({ ...edge, ssh_host_key_fingerprint: '' }), false)
    assert.equal(view.state.supportsBandwidth(edge), grants === codes)
    if (grants === codes) {
      view.state.hosts.value = Array.from({ length: 24 }, (_, i) => ({ ...edge, id: 'host-' + i }))
      view.state.changeHostPage({ current: 3 })
      assert.equal(view.state.pagedHosts.value[0].id, 'host-20')
      view.state.openBandwidth('host-20')
      view.state.openBandwidth('host-1')
      assert.equal(view.state.bandwidthHost.value.id, 'host-1')
      assert.equal(view.state.pagedHosts.value[0].id, 'host-20')
    }
  }
  const adapter = createHostsPreviewAdapter(data)
  const { data: { bandwidth } } = await adapter({ url: '/hosts/preview-member-0/bandwidth' })
  assert.equal(bandwidth.primary_id, 'preview-edge')
  await assert.rejects(adapter({ url: '/hosts/preview-edge/bandwidth', method: 'put' }), /不提交/)
})

test('部门内只有受保护主机时，不允许添加自身或通过其他主机标识启用策略', async t => {
  const { state, calls } = setup(t, {
    get: () => ({ ...basic, primary_id: 'a', state: 'disabled', candidates: [candidates[0]] }),
  })
  await settle()
  assert.deepEqual(state.options.value, [])
  state.addMember('a')
  state.addMember('b')
  assert.equal(state.draft.value.members.length, 0)
  assert.equal(state.canSubmit.value, false)
  await state.submit(true)
  assert.equal(state.confirmation.value, undefined)
  assert.equal(calls.length, 1)
})

test('初始关闭，成员不能选自己或重复。确认启用只提交限速参数，保留双栈放行范围', async t => {
  const { state, calls } = setup(t)
  await settle()
  assert.equal(state.canSubmit.value, false)
  assert.equal(state.available.value, 9)
  for (const id of ['a', 'b', 'b', 'other']) state.addMember(id)
  assert.deepEqual(state.options.value.map(o => o.value), ['c'])
  state.networks.value = '192.0.2.0/24，2001:db8::/32'
  await state.submit(true)
  assert.equal(calls.length, 1)
  assert.equal(state.confirmation.value, 'enable')
  state.addMember('c')
  await state.submit(true)
  assert.equal(calls[1].path, '/hosts/a/bandwidth')
  assert.deepEqual(calls[1].body, { ...basic, enabled: true, exclude_cidrs: ['192.0.2.0/24', '2001:db8::/32'], members: [{ host_id: 'b', interface: '', max_mbps: 2 }] })
  assert.equal(state.topologyLocked.value, true)
  assert.equal(state.snapshot.value.state, 'pending')
})

test('拦截非法预留、主机上限、放行范围和设备名', async t => {
  const { state, calls } = setup(t)
  await settle()
  state.addMember('b')
  const row = state.draft.value
  for (const invalid of [0, 1.2, 19, 20, null]) {
    row.reserve_mbps = invalid
    assert.equal(state.canSubmit.value, false)
  }
  row.reserve_mbps = 10
  for (const invalid of [0, 21, 1.25, null]) {
    row.members[0].max_mbps = invalid
    assert.equal(state.canSubmit.value, false)
  }
  row.members[0].max_mbps = 6
  for (const invalid of ['0.0.0.0/0', '::/0', '2001:db8::/129', '999.1.1.1/24', 'x', Array(17).fill('192.0.2.0/24').join('\n')]) {
    state.networks.value = invalid
    assert.equal(state.canSubmit.value, false)
  }
  state.networks.value = ''
  for (const invalid of ['lo', '-a', 'eth0;cmd', 'x'.repeat(16)]) {
    row.interface = invalid
    await state.submit(true)
    assert.equal(state.confirmation.value, undefined)
  }
  assert.equal(calls.length, 1)
})

test('采样更新保留草稿，检测到策略版本冲突后阻止覆盖，显式重读才能恢复', async t => {
  const { state, row, calls, update } = setup(t, { enabled: true })
  await settle()
  state.draft.value.reserve_mbps = 13
  row.members[0].applied_kbps = 100
  await update()
  assert.equal(state.draft.value.reserve_mbps, 13)
  assert.equal(state.rates.value.get('b').applied_kbps, 100)
  row.version = 'v2'
  await update()
  await state.submit(true)
  assert.equal(state.mustReload.value, true)
  assert.equal(calls.filter(c => c.body).length, 0)
  await state.load(true, true)
  assert.equal(state.draft.value.reserve_mbps, 10)
  state.draft.value.reserve_mbps = 12
  await state.submit(true)
  assert.equal(calls.at(-1).body.version, 'v2')
  assert.deepEqual(calls.at(-1).body.members[0], { host_id: 'b', interface: 'eth0', max_mbps: 5 })
})

test('停用先确认，并且不写入未提交草稿。撤销完成前不能启用或换主机', async t => {
  const { state, calls } = setup(t, { enabled: true })
  await settle()
  state.draft.value.reserve_mbps = 17
  await state.submit(false)
  assert.equal(state.confirmation.value, 'disable')
  assert.equal(calls.length, 1)
  await state.submit(false)
  assert.equal(calls[1].body.enabled, false)
  assert.equal(calls[1].body.reserve_mbps, 10)
  state.addMember('c')
  await state.submit(true)
  assert.equal(state.draft.value.members.length, 1)
  assert.equal(calls.length, 2)
})

test('从成员进入只显示转到受保护主机的入口，禁止写入', async t => {
  const { state, calls } = setup(t, { enabled: true, id: 'b' })
  await settle()
  assert.equal(state.isMember.value, true)
  await state.submit(false)
  await state.submit(false)
  assert.equal(calls.length, 1)
})

test('只在所有成员均已生效时显示已下发合计，不能把带宽预算当作生效速率', async t => {
  const { state, row, update } = setup(t, { enabled: true })
  await settle()
  row.members[0].applied_kbps = 3290
  row.members.push({ ...row.members[0], host_id: 'c', applied_kbps: 2209 })
  await update()
  assert.equal(state.appliedTotal.value, 5499)
  assert.equal(state.rate(state.appliedTotal.value), '5.499 Mbps')
  row.members[1].state = 'degraded'
  await update()
  assert.equal(state.appliedTotal.value, null)
  row.members[1].state = 'active'
  row.state = 'removing'
  await update()
  assert.equal(state.appliedTotal.value, null)
})

test('切换主机时忽略迟到的读取，权限核验期间取消确认与读取', async t => {
  let resolve
  const { state, props, calls } = setup(t, { get: path => path === '/hosts/a/bandwidth'
    ? new Promise(done => { resolve = done })
    : { ...basic, primary_id: 'c', candidates } })
  props.host = candidates[2]
  await settle()
  resolve({ ...basic, primary_id: 'a', candidates })
  await settle()
  assert.equal(calls[0].signal.aborted, true)
  assert.equal(state.snapshot.value.primary_id, 'c')
  state.addMember('b')
  await state.submit(true)
  props.disabled = true
  await state.submit(true)
  assert.equal(state.confirmation.value, undefined)
  assert.equal(calls.length, 2)
})

test('写入无法确认时不自动重放，采样通知也不能解除保护', async t => {
  const { state, calls, update } = setup(t, { enabled: true, put: () => { throw new axios.AxiosError('timeout', 'ECONNABORTED') } })
  await settle()
  state.draft.value.reserve_mbps = 14
  await state.submit(true)
  await update()
  await state.submit(true)
  assert.equal(state.mustReload.value, true)
  assert.equal(calls.filter(c => c.body).length, 1)
})
