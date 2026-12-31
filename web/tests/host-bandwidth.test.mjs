import assert from 'node:assert/strict'
import { test } from 'node:test'
import { readFileSync } from 'node:fs'
import * as vue from 'vue'
import axios from 'axios'
import { componentHarness, loadFrontend } from './acceptanceHarness.mjs'
import { createHostsPreviewAdapter, createHostsPreviewData } from './fixtures/hosts-preview-data.mjs'

const settle = async () => { await new Promise(resolve => setImmediate(resolve)); await vue.nextTick() }
const candidates = [{ id: 'a', name: '主站' }, { id: 'b', name: '备份' }, { id: 'c', name: '构建' }]
const basic = {
  mode: 'shared', version: '', enabled: false, total_mbps: 20, reserve_mbps: 10, margin_mbps: 1,
  interface: '', exclude_cidrs: [], members: [],
}
function setup(t, { enabled = false, hosts = candidates, put, get, events } = {}) {
  const row = {
    ...structuredClone(basic), primary_id: 'a', enabled, candidates, version: enabled ? 'v1' : '',
    state: enabled ? 'active' : 'disabled', message: '', primary_kbps: enabled ? 5600 : null, sampled_at: null,
    members: enabled ? [{ host_id: 'b', interface: 'eth0', max_mbps: 5, applied_kbps: 5000, state: 'active', message: '' }] : [],
  }
  const calls = [], directory = [], subscriptions = [], props = vue.reactive({ disabled: false })
  let listener
  const client = {
    async get(path, config) {
      if (path === '/hosts/bandwidth') {
        directory.push(config.signal)
        return { data: { hosts: structuredClone(typeof hosts === 'function' ? await hosts() : hosts) } }
      }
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
    axios, '@/api/hostBandwidth': api, '@/utils/deliveryEvents': events ?? {
      observeChanges(resources, read, id) {
        assert.deepEqual(resources, ['host_bandwidth'])
        subscriptions.push(id)
        listener = read
        void read()
        return () => { listener = undefined }
      },
    },
  } })
  t.after(h.stop)
  return { ...h, row, calls, directory, subscriptions, props, update: () => listener?.() }
}

test('主机工具栏仅在具备三项权限时展示独立入口，主机行不再有动态限速菜单', async t => {
  const source = readFileSync(new URL('../src/views/HostView.vue', import.meta.url), 'utf8')
  assert.match(source, /<div class="table-actions">[^]*?data-kit-id="host-bandwidth"[^]*?data-kit-id="host-create"/)
  assert.equal(source.match(/data-kit-id="host-bandwidth"/g)?.length, 1)
  assert.doesNotMatch(source, /supportsBandwidth|openBandwidth\(record/)
  const codes = ['cluster.read', 'cluster.update', 'cluster.execute']
  for (const grants of [codes, ...codes.map(code => codes.filter(c => c !== code))]) {
    const view = componentHarness('../src/views/HostView.vue', { codes: grants, globals: { localStorage: { getItem: () => '' } }, modules: {
      '@/utils/resourceList': loadFrontend('../src/utils/resourceList.ts', { vue }),
      vue: { ...vue, onMounted() {}, onBeforeUnmount() {}, onActivated() {}, onDeactivated() {} },
    } })
    t.after(view.stop)
    assert.equal(view.state.canManageBandwidth.value, grants === codes)
  }
})

test('预览目录返回所有可管理的主机，任意主机均可作为受保护主机、限速成员或单机', async () => {
  const adapter = createHostsPreviewAdapter(createHostsPreviewData('bandwidth'))
  const { data: { hosts } } = await adapter({ url: '/hosts/bandwidth' })
  assert.equal(hosts.length, 6)
  assert.equal(hosts.find(h => h.id === 'preview-local').primary_id, 'preview-edge')
  const { data: { bandwidth } } = await adapter({ url: '/hosts/preview-member-0/bandwidth' })
  assert.equal(bandwidth.primary_id, 'preview-edge')
  assert.ok(bandwidth.members.some(h => h.host_id === 'preview-local'))
  assert.equal(bandwidth.candidates.some(h => h.id === 'preview-member-1'), false)
  assert.equal((await adapter({ url: '/hosts/preview-member-1/bandwidth' })).data.bandwidth.mode, 'fixed')
  await assert.rejects(adapter({ url: '/hosts/preview-edge/bandwidth', method: 'put' }), /不提交/)
  const free = createHostsPreviewAdapter(createHostsPreviewData('ready'))
  assert.equal((await free({ url: '/hosts/preview-local/bandwidth' })).data.bandwidth.primary_id, 'preview-local')
})

test('仅一台可用主机时默认单机，限速最低 1 Mbps，支持指定网卡与例外', async t => {
  const { state, calls } = setup(t, {
    hosts: [candidates[0]],
    get: () => ({ ...basic, primary_id: 'a', state: 'disabled', candidates: [candidates[0]] }),
  })
  await settle()
  assert.equal(state.fixed.value, true)
  state.addMember('b')
  assert.equal(state.draft.value.members.length, 0)
  for (const invalid of [0, 1.5, null, 100001]) {
    state.draft.value.total_mbps = invalid
    await state.submit(true)
    assert.equal(state.canSubmit.value, false)
    assert.equal(state.confirmation.value, undefined)
  }
  state.draft.value.total_mbps = 1
  state.draft.value.interface = 'eth0'
  state.networks.value = '2001:db8::/32'
  await state.submit(true)
  assert.equal(state.confirmation.value, 'enable')
  assert.equal(calls.length, 1)
  await state.submit(true)
  assert.deepEqual(calls[1].body, {
    ...basic, enabled: true, mode: 'fixed', total_mbps: 1, reserve_mbps: 0, margin_mbps: 0, interface: 'eth0', exclude_cidrs: ['2001:db8::/32'],
  })
})

test('目录为空或读取失败时禁止写入，刷新后再加载可用主机', async t => {
  let stage = 0
  const { state, calls, directory } = setup(t, { hosts: () => {
    if (stage === 0) throw new Error('读取失败')
    return stage === 1 ? [] : candidates
  } })
  await settle()
  assert.equal(state.readError.value, '读取失败')
  stage = 1
  await state.load(true)
  assert.equal(state.readError.value, '')
  assert.deepEqual(state.hosts.value, [])
  assert.equal(state.canSubmit.value, false)
  assert.equal(calls.length, 0)
  stage = 2
  await state.load(true)
  await settle()
  assert.equal(state.targetID.value, 'a')
  assert.equal(calls.length, 1)
  assert.equal(directory.length, 3)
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

test('多条策略优先展示在用主机，选择成员直接加载所属策略，实时订阅随之切换', async t => {
  const hosts = [candidates[2], { ...candidates[1], primary_id: 'a' }, { ...candidates[0], primary_id: 'a' }]
  const { state, calls, subscriptions } = setup(t, { hosts, get: path => path === '/hosts/a/bandwidth'
    ? { ...basic, version: 'v1', enabled: true, state: 'active', primary_id: 'a', candidates, members: [{ host_id: 'b', max_mbps: 2, interface: '' }] }
    : { ...basic, primary_id: 'c', candidates: [candidates[2]] } })
  await settle()
  assert.equal(state.targetID.value, 'a')
  state.changeMode('fixed')
  assert.equal(state.fixed.value, false)
  state.selectTarget('c')
  await settle()
  assert.equal(state.fixed.value, true)
  state.selectTarget('b')
  await settle()
  assert.deepEqual(subscriptions, ['a', 'c', 'a'])
  assert.deepEqual(calls.map(c => c.path), ['/hosts/a/bandwidth', '/hosts/c/bandwidth', '/hosts/a/bandwidth'])
  assert.equal(state.snapshot.value.primary_id, 'a')
})

test('跨主机与跨模式切换保留草稿，单机提交剔除共享参数', async t => {
  const { state, calls, update } = setup(t, { get: path => ({ ...basic, mode: undefined, primary_id: path.split('/')[2], candidates }) })
  await settle()
  assert.equal(state.draft.value.mode, 'shared')
  state.addMember('b')
  state.draft.value.reserve_mbps = 12
  state.changeMode('fixed')
  assert.deepEqual(state.draft.value.members, [])
  state.draft.value.total_mbps = 7
  state.networks.value = '192.0.2.0/24'
  state.selectTarget('c')
  await settle()
  assert.equal(state.draft.value.total_mbps, 20)
  state.selectTarget('a')
  await settle()
  await update()
  assert.equal(state.draft.value.total_mbps, 7)
  state.changeMode('shared')
  assert.equal(state.draft.value.reserve_mbps, 12)
  assert.equal(state.draft.value.members[0].host_id, 'b')
  state.changeMode('fixed')
  await state.submit(true)
  state.selectTarget('b')
  assert.equal(state.targetID.value, 'a')
  await state.submit(true)
  assert.deepEqual(calls.at(-1).body, {
    ...basic, mode: 'fixed', enabled: true, total_mbps: 7, reserve_mbps: 0, margin_mbps: 0, exclude_cidrs: ['192.0.2.0/24'],
  })
})

test('缺少 SSH 时只提示已选择的主机并阻止启用，编辑后重读目录并保留限速草稿', async t => {
  const hosts = candidates.map(h => ({ ...h, setup_required: h.id === 'b' }))
  const { state, calls, directory, events, props } = setup(t, { hosts })
  await settle()
  assert.deepEqual(state.setupHosts.value, [])
  state.configure('b')
  assert.equal(events.length, 0)
  state.addMember('b')
  state.draft.value.members[0].max_mbps = 8
  assert.deepEqual(state.setupHosts.value.map(h => h.id), ['b'])
  await state.submit(true)
  assert.equal(state.confirmation.value, undefined)
  assert.equal(state.canSubmit.value, false)
  assert.equal(calls.filter(c => c.body).length, 0)
  state.changeMode('fixed')
  assert.deepEqual(state.setupHosts.value, [])
  assert.equal(state.canSubmit.value, true)
  state.changeMode('shared')
  state.configure('a')
  state.configure('b')
  assert.deepEqual(events, [{ name: 'configure', args: ['b'] }])
  props.disabled = true
  state.configure('b')
  assert.equal(events.length, 1)
  props.disabled = false
  await settle()
  hosts[1].setup_required = false
  await state.refresh()
  assert.equal(directory.length, 3)
  assert.equal(state.canSubmit.value, true)
  assert.equal(state.draft.value.members[0].max_mbps, 8)
  await state.submit(true)
  await state.submit(true)
  assert.equal(state.hosts.value[1].primary_id, 'a')
  assert.equal(calls.at(-1).body.members[0].max_mbps, 8)
})

test('最新快照要求补齐 SSH 连接时撤回单机启用确认', async t => {
  const { state, row, calls, update } = setup(t)
  await settle()
  state.changeMode('fixed')
  await state.submit(true)
  assert.equal(state.confirmation.value, 'enable')
  row.candidates = candidates.map(h => ({ ...h, setup_required: h.id === 'a' }))
  await update()
  assert.equal(state.confirmation.value, undefined)
  assert.equal(state.canSubmit.value, false)
  assert.deepEqual(state.setupHosts.value.map(h => h.id), ['a'])
  await state.submit(true)
  assert.equal(calls.filter(c => c.body).length, 0)
})

test('缺少 SSH 时允许停用以及重试撤销，不允许写入限速变更', async t => {
  const hosts = candidates.map(h => ({ ...h, setup_required: h.id === 'b' }))
  const { state, calls } = setup(t, { hosts, enabled: true })
  await settle()
  state.draft.value.reserve_mbps = 12
  assert.equal(state.canSubmit.value, false)
  for (let retry = 0; retry < 2; retry++) {
    await state.submit(false)
    await state.submit(false)
    assert.equal(state.removing.value, true)
    assert.equal(state.canSubmit.value, false)
    assert.equal(state.topologyLocked.value, true)
  }
  assert.deepEqual(calls.filter(c => c.body).map(c => c.body.enabled), [false, false])
})

test('单机已启用时可以更新上限，异常状态允许重试，但不能切换到共享', async t => {
  const active = { ...basic, mode: 'fixed', enabled: true, version: 'v3', state: 'active', primary_id: 'a', candidates, total_mbps: 5, applied_kbps: 5000 }
  const { state, calls, update } = setup(t, { get: () => structuredClone(active) })
  await settle()
  assert.equal(state.canSubmit.value, false)
  state.changeMode('shared')
  assert.equal(state.fixed.value, true)
  active.state = 'degraded'
  await update()
  assert.equal(state.canSubmit.value, true)
  state.draft.value.total_mbps = 4
  await state.submit(true)
  assert.deepEqual(calls.at(-1).body, {
    ...basic, mode: 'fixed', enabled: true, version: 'v3', total_mbps: 4, reserve_mbps: 0, margin_mbps: 0,
  })
})

test('读取响应中策略归属与所选主机不符时，禁止写入', async t => {
  const { state, calls } = setup(t, { get: () => ({ ...basic, primary_id: 'b', candidates }) })
  await settle()
  assert.equal(state.readError.value, 'hostBandwidth.unavailable')
  await state.submit(true)
  assert.equal(calls.length, 1)
})

test('切换主机时忽略迟到的读取，权限核验期间取消确认与读取', async t => {
  let resolve
  const { state, props, calls } = setup(t, { get: path => path === '/hosts/a/bandwidth'
    ? new Promise(done => { resolve = done })
    : { ...basic, primary_id: 'c', candidates } })
  await settle()
  state.selectTarget('c')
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

test('实际事件订阅在断线重连后校准速率且保留草稿，抽屉关闭释放订阅和在途读取', async t => {
  let socket, stopped = false
  const events = loadFrontend('../src/utils/deliveryEvents.ts', {
    vue, './liveSocket': { openLiveSocket(options) { socket = options; return () => { stopped = true } } },
  }, { document: new EventTarget(), localStorage: { getItem: () => 'project' } })
  const { row, state, calls, stop } = setup(t, { events, enabled: true })
  async function connect() {
    socket.onState('connected')
    socket.onOpen(request => {
      assert.deepEqual(request.scope, { host_bandwidth: ['a'] })
      socket.onEvent({ type: 'subscribed', revision: request.revision })
    })
    await settle()
  }
  await settle()
  await connect()
  state.draft.value.total_mbps = 30
  socket.onState('disconnected')
  row.primary_kbps = 12300
  await connect()
  assert.equal(calls.length, 2)
  assert.equal(state.snapshot.value.primary_kbps, 12300)
  assert.equal(state.draft.value.total_mbps, 30)
  row.primary_kbps = 13400
  socket.onEvent({ type: 'resync' })
  assert.equal(calls.length, 3)
  stop()
  await settle()
  assert.equal(stopped, true)
  assert.equal(calls.at(-1).signal.aborted, true)
  assert.equal(state.snapshot.value.primary_kbps, 12300)
})

test('目录读取期间关闭或核验权限取消旧响应，恢复后只读取新目录', async t => {
  const resolve = []
  const { directory, props, calls, stop, state } = setup(t, { hosts: () => new Promise(done => resolve.push(done)) })
  props.disabled = true
  assert.equal(directory[0].aborted, true)
  resolve[0](candidates)
  await settle()
  assert.equal(calls.length, 0)
  props.disabled = false
  stop()
  assert.equal(directory[1].aborted, true)
  resolve[1](candidates)
  await settle()
  assert.equal(calls.length, 0)
  assert.equal(state.hosts.value, undefined)
})
