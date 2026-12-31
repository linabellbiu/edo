import assert from 'node:assert/strict'
import { test } from 'node:test'
import { readFileSync } from 'node:fs'
import * as vue from 'vue'
import axios from 'axios'
import { componentHarness, loadFrontend } from './acceptanceHarness.mjs'


const settle = async () => { await new Promise(resolve => setImmediate(resolve)); await vue.nextTick() }
const path = '/hosts/bandwidth/pools'
const seed = (count = 3, override = {}) => ({
  id: 'pool/a', name: '生产公网', total_mbps: 20, version: 'v1', mode: 'none', state: 'disabled', message: '', exclude_cidrs: [],
  members: Array.from({ length: count }, (_, i) => ({
    host_id: 'h-' + i, name: '主机 ' + i, address: '192.0.2.' + (i + 1), transport: i ? 'ssh' : 'local',
    interface: '', priority: false, max_mbps: 0, applied_kbps: 0, state: 'disabled', message: '',
  })),
  ...override,
})
function setup(t, { pools = [seed()], put, network, id, list } = {}) {
  const props = vue.reactive({ disabled: false, poolId: id })
  const writes = [], reads = [], probes = []
  let handler
  const client = {
    async get(url, options) {
      if (url === path) {
        reads.push(options.signal)
        return { data: { pools: structuredClone(list ? await list() : pools) } }
      }
      probes.push({ url, ...options })
      const info = { interface: 'eth0', address: '', transport: 'local', bypass_cidrs: ['10.0.0.0/8'] }
      return { data: { network: network ? await network(options.params, info) : info } }
    },
    async post(url, body) {
      writes.push({ url, body })
      const pool = url === path ? seed(0, body) : seed(0, { ...pools[0], members: pools[0].members.filter(m => !body.host_ids.includes(m.host_id)) })
      return { data: { pool } }
    },
    async put(url, body, options) {
      writes.push({ url, body, signal: options.signal })
      return { data: { pool: put ? await put(body) : { ...pools[0], ...body, version: 'v2', state: 'pending', members: pools[0].members.map((m, i) => ({ ...m, ...body.members[i] })) } } }
    },
    async delete(url, options) { writes.push({ url, params: options.params }) },
  }
  const api = loadFrontend('../src/api/hostBandwidth.ts', { '@/api/client': { __esModule: true, default: client } })
  const h = componentHarness('../src/components/HostBandwidthDrawer.vue', { props, modules: {
    axios, '@/api/hostBandwidth': api, '@/utils/resourceList': loadFrontend('../src/utils/resourceList.ts', { vue }),
    '@/utils/deliveryEvents': {
      subscribeDeliveryEvents(sub) { handler = sub; sub.initial(); return () => { handler = undefined } },
    },
  } })
  t.after(h.stop)
  return { ...h, writes, reads, probes, props, pools, scope: () => handler?.scope(), update: () => handler?.event() }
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

test('空目录只创建空带宽，不提交规则。创建后进入主机列表关联，删除空带宽需要版本和确认', async t => {
  const { state: s, events, writes } = setup(t, { pools: [] })
  await settle()
  assert.ok(s.creating.value)
  assert.equal(s.newTotal.value, 20)
  assert.equal(s.canCreate.value, false)
  s.newName.value = '  北区  '
  for (const invalid of [0, null, 1.5, 100001]) {
    s.newTotal.value = invalid
    await s.submit('create')
  }
  assert.equal(writes.length, 0)
  s.newTotal.value = 1
  await s.submit('create')
  assert.deepEqual(writes, [{ url: path, body: { name: '北区', total_mbps: 1 } }])
  assert.equal(s.draft.value.mode, 'none')
  s.assign()
  assert.deepEqual(events, [{ name: 'changed', args: [] }, { name: 'assign', args: ['pool/a'] }])
  await s.submit('delete')
  assert.equal(writes.length, 1)
  await s.submit('delete')
  assert.deepEqual(writes[1], { url: path + '/pool%2Fa', params: { version: 'v1' } })
  assert.ok(s.creating.value)
})

test('100 台可跨页选择、搜索和批量调整，手动配额互相独立，0 不限速', async t => {
  const { state: s, writes, probes } = setup(t, { pools: [seed(100)] })
  await settle()
  assert.equal(s.page.value.length, 10)
  assert.equal(s.allowed('delete'), false)
  s.changeMode('manual')
  assert.equal(s.validation.value, 'hostBandwidth.missingManual')
  s.togglePage()
  s.changePage({ current: 2 })
  s.togglePage()
  assert.equal(s.selected.value.length, 20)
  s.query.value = '192.0.2.100'
  await settle()
  assert.deepEqual(s.page.value.map(m => m.name), ['主机 99'])
  s.selectFiltered()
  s.bulk.value = 21
  s.setBulkCap()
  assert.equal(s.canSave.value, false)
  s.bulk.value = 20
  s.setBulkCap()
  assert.equal(s.selectedLimited.value.length, 21)
  assert.equal(s.canSave.value, true)
  await s.submit('enable')
  assert.equal(writes.length, 0)
  assert.equal(s.confirmation.value, 'enable')
  await s.submit('enable')
  assert.equal(probes.length, 0)
  assert.equal(writes[0].body.mode, 'manual')
  assert.equal(writes[0].body.members.filter(m => m.max_mbps === 20).length, 21)
  assert.deepEqual(writes[0].body.members[55], { host_id: 'h-55', max_mbps: 0, interface: '', priority: false })
})

test('动态可同时选择多台优先主机，优先节点不设置上限，非优先每台至少 100 Kbps', async t => {
  const { state: s, writes } = setup(t, { pools: [seed(13)] })
  await settle()
  s.changeMode('dynamic')
  const draft = s.draft.value
  assert.equal(s.validation.value, 'hostBandwidth.missingDynamic')
  s.selectFiltered()
  s.setPriority(s.selected.value, true)
  assert.equal(s.validation.value, 'hostBandwidth.missingDynamic')
  s.setPriority(draft.members.slice(2), false)
  draft.total_mbps = 1
  assert.equal(s.validation.value, 'hostBandwidth.insufficient')
  draft.total_mbps = 2
  s.bulk.value = 1
  s.setBulkCap()
  assert.deepEqual(draft.members.map(m => m.max_mbps), [0, 0, ...Array(11).fill(1)])
  s.networks.value = '0.0.0.0/0'
  assert.equal(s.validation.value, 'hostBandwidth.invalidCIDR')
  s.networks.value = '2001:db8::/32, 192.0.2.0/24'
  await s.submit('enable')
  await s.submit('enable')
  assert.deepEqual(writes[0].body.exclude_cidrs, ['2001:db8::/32', '192.0.2.0/24'])
  assert.deepEqual(writes[0].body.members[1], { host_id: 'h-1', max_mbps: 0, priority: true, interface: '' })
  assert.equal(s.topologyLocked.value, true)
  s.changeMode('manual')
  s.setPriority(s.draft.value.members, false)
  assert.equal(s.draft.value.mode, 'dynamic')
  assert.ok(s.draft.value.members[1].priority)
})

test('仅停用且没有未保存修改时可解除关联，提交选中主机 ID 和版本', async t => {
  const { state: s, writes } = setup(t)
  await settle()
  s.selectRows([s.page.value[2]], true)
  s.draft.value.name = '新名称'
  await s.submit('remove')
  assert.equal(s.confirmation.value, undefined)
  s.resetDraft()
  await s.submit('remove')
  s.togglePage()
  await s.submit('remove')
  assert.deepEqual(writes[0], { url: path + '/pool%2Fa/members', body: { version: 'v1', host_ids: ['h-2'], action: 'remove' } })
  assert.equal(s.draft.value.members.length, 2)
  assert.equal(s.checked.value.size, 0)
})

test('仅按需识别网卡，切换时取消旧请求，空 IPv4 有效。识别结果不写入自动网卡字段', async t => {
  let resolve
  const { state: s, probes } = setup(t, { network: (_, info) => probes.length === 1 ? new Promise(r => { resolve = r }) : info })
  await settle()
  assert.equal(probes.length, 0)
  s.toggleNetwork('h-1')
  s.toggleNetwork('h-0')
  await settle()
  assert.ok(probes[0].signal.aborted)
  resolve({ interface: 'ens3', transport: 'ssh' })
  await settle()
  assert.equal(s.network.value.interface, 'eth0')
  assert.equal(s.draft.value.members[0].interface, '')
  assert.equal(s.modified.value, false)
  assert.equal(s.network.value.address, '')
  s.draft.value.members[0].interface = 'lo'
  assert.equal(s.network.value, undefined)
  s.draft.value.members[0].interface = ''
  await settle()
  assert.equal(probes.at(-1).params, undefined)
  assert.deepEqual(s.bypass.value, ['10.0.0.0/8'])
  s.toggleNetwork('h-0')
  assert.equal(s.detected.get('h-0'), 'eth0')
})

test('网卡识别失败允许重试；预览主机禁止启用实际限速', async t => {
  let failed = true
  const { state: s } = setup(t, { network: (_, info) => {
    if (failed) throw Error('识别失败')
    return { ...info, read_only: true }
  } })
  await settle()
  s.changeMode('manual')
  s.draft.value.members[0].max_mbps = 1
  s.toggleNetwork('h-0')
  await settle()
  assert.equal(s.networkError.value, '识别失败')
  assert.equal(s.canSave.value, true)
  failed = false
  s.retry.value++
  await settle()
  assert.equal(s.validation.value, 'hostBandwidth.readOnly')
  assert.equal(s.canSave.value, false)
})

test('撤销不提交未保存的修改，旧版策略只可停用或重试撤销', async t => {
  for (const legacy of [false, true]) {
    const row = seed(2, { mode: 'manual', state: 'active', legacy })
    row.members[0].max_mbps = 1
    const { state: s, writes } = setup(t, { pools: [row], put: () => ({ ...row, state: 'removing' }) })
    await settle()
    s.draft.value.members[0].max_mbps = 4
    assert.equal(s.allowed('save'), !legacy)
    assert.equal(s.canAssign.value, false)
    await s.submit('disable')
    await s.submit('disable')
    assert.equal(writes[0].body.mode, 'none')
    assert.equal(writes[0].body.members[0].max_mbps, 1)
    assert.equal(s.allowed('disable'), true)
    assert.equal(s.allowed('save'), false)
    assert.equal(s.canAssign.value, false)
  }
})

test('刷新保留未提交的草稿。版本冲突阻止覆盖，重新读取后可切换带宽及订阅', async t => {
  const { state: s, update, scope, pools } = setup(t, { pools: [seed(), seed(1, { id: 'p2' })] })
  await settle()
  assert.deepEqual(scope(), { host_bandwidth: ['pool/a'] })
  s.changeMode('dynamic')
  s.selectPool('p2')
  update()
  await settle()
  assert.equal(s.draft.value.mode, 'dynamic')
  pools[0].version = 'v2'
  update()
  await settle()
  assert.ok(s.mustReload.value)
  await s.load(true, true)
  s.selectPool('p2')
  assert.deepEqual(scope(), { host_bandwidth: ['p2'] })
  assert.equal(s.draft.value.members.length, 1)
})

test('网络错误不能宣告保存成功，授权中断取消确认和订阅，关闭后不接受迟到响应', async t => {
  const { state: s, props, scope, notifications } = setup(t, { put: () => { throw new axios.AxiosError('timeout') } })
  await settle()
  s.draft.value.name = '新名称'
  await s.submit('save')
  assert.equal(s.saveError.value, 'hostBandwidth.unknown')
  assert.ok(s.mustReload.value)
  assert.deepEqual(notifications, [])
  await s.load(true, true)
  s.changeMode('manual')
  s.draft.value.members[0].max_mbps = 1
  await s.submit('enable')
  props.disabled = true
  assert.equal(scope(), undefined)
  assert.equal(s.confirmation.value, undefined)
  assert.equal(s.allowed('enable'), false)
  let resolve
  const pending = setup(t, { list: () => new Promise(r => { resolve = r }) })
  pending.stop()
  assert.ok(pending.reads[0].aborted)
  resolve([seed()])
  await settle()
  assert.equal(pending.state.draft.value, undefined)
})

test('停用后缩小总带宽时，保留的单机上限同步调整，保存不会启用规则', async t => {
  const row = seed()
  row.members[1].max_mbps = 9
  const { state: s, writes } = setup(t, { pools: [row] })
  await settle()
  s.draft.value.total_mbps = 5
  assert.equal(s.reducedDefaults.value, true)
  await s.submit('save')
  assert.equal(writes[0].body.mode, 'none')
  assert.equal(writes[0].body.members[1].max_mbps, 5)
})

test('切换定位带宽取消旧请求，旧结果不会替换新带宽', async t => {
  const first = seed()
  const other = seed(0, { id: 'p2' })
  let resolve, initial = true
  const { state: s, props, reads } = setup(t, {
    id: other.id, list: () => initial ? new Promise(r => { resolve = r }) : [other, first],
  })
  initial = false
  props.poolId = first.id
  await settle()
  assert.ok(reads[0].aborted)
  assert.equal(s.draft.value.id, first.id)
  resolve([other])
  await settle()
  assert.equal(s.draft.value.id, first.id)
})

test('服务端拒绝限速时保留草稿和错误，版本过期时要求刷新', async t => {
  const { state: s, notifications } = setup(t, { put: () => {
    const error = new axios.AxiosError('配置版本已变化')
    error.response = { status: 409, data: { code: 'host_bandwidth_version' } }
    throw error
  } })
  await settle()
  s.changeMode('manual')
  s.draft.value.members[1].max_mbps = 5
  await s.submit('enable')
  await s.submit('enable')
  assert.equal(s.saveError.value, '配置版本已变化')
  assert.equal(s.mustReload.value, true)
  assert.equal(s.draft.value.members[1].max_mbps, 5)
  assert.equal(s.allowed('enable'), false)
  assert.deepEqual(notifications, [])
})
