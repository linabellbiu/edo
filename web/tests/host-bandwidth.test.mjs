import assert from 'node:assert/strict'
import { test } from 'node:test'
import { readFileSync } from 'node:fs'
import * as vue from 'vue'
import { compileTemplate, parse } from '@vue/compiler-sfc'
import { renderToString } from '@vue/server-renderer'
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
      if (url === path) return { data: { pool: seed(0, body) } }
      const before = pools.find(pool => url === path + '/' + encodeURIComponent(pool.id) + '/members')
      const members = body.action === 'add'
        ? [...before.members, ...body.host_ids.map(host_id => ({ ...seed(1).members[0], host_id }))]
        : before.members.filter(m => !body.host_ids.includes(m.host_id))
      return { data: { pool: { ...before, members, version: 'v2' } } }
    },
    async put(url, body, options) {
      writes.push({ url, body, signal: options.signal })
      const before = pools.find(pool => url === path + '/' + encodeURIComponent(pool.id))
      const pool = put ? await put(body) : {
        ...before, ...body, version: 'v2', state: body.mode === 'none' ? 'disabled' : 'pending',
        members: before.members.map((m, i) => ({ ...m, ...body.members[i] })),
      }
      return { data: { pool } }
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

// 用实际抽屉模板和已加载的表单状态渲染，记录控件的属性和事件，不依赖浏览器或远程接口。
const drawerTemplate = parse(readFileSync(new URL('../src/components/HostBandwidthDrawer.vue', import.meta.url), 'utf8')).descriptor.template.content
const compiled = compileTemplate({ source: drawerTemplate, filename: 'HostBandwidthDrawer.vue', id: 'bandwidth-summary', compilerOptions: { mode: 'function' } })
assert.deepEqual(compiled.errors, [])
const render = new Function('Vue', compiled.code)(vue)
async function renderDrawer({ state, props }) {
  const controls = []
  const context = vue.proxyRefs({ ...state, ...props })
  const app = vue.createSSRApp({ render: () => render(context, []) })
  for (const tag of new Set(Array.from(drawerTemplate.matchAll(/<(a-[\w-]+|[A-Z]\w+)\b/g), match => match[1]))) {
    app.component(tag, { inheritAttrs: false, setup(_, { attrs, slots }) {
      return () => {
        controls.push({ tag, ...attrs })
        if (tag === 'HostBandwidthTopology') return vue.h('figure', [
          slots.toolbar?.(), ...attrs.page.map(member => vue.h('article', [
            slots.select?.({ member }), slots.actions?.({ member }), slots.controls?.({ member }),
          ])), slots.pagination?.(),
        ])
        return vue.h('div', [slots.title?.(), slots.extra?.(), slots.default?.(), slots.footer?.()])
      }
    } })
  }
  const html = await renderToString(app)
  const inputs = controls.filter(c => c.tag === 'a-input' || c.tag === 'a-input-number')
  return { controls, inputs, text: html.replace(/<[^>]+>/g, ' ').replace(/\s+/g, ' ') }
}

test('主机工具栏仅在具备带宽管理权限时展示独立入口，主机行不再有动态限速菜单', async t => {
  const source = readFileSync(new URL('../src/views/HostView.vue', import.meta.url), 'utf8')
  assert.match(source, /<div class="table-actions">[^]*?data-kit-id="host-bandwidth"[^]*?data-kit-id="host-create"/)
  assert.equal(source.match(/data-kit-id="host-bandwidth"/g)?.length, 1)
  assert.doesNotMatch(source, /supportsBandwidth|openBandwidth\(record/)
  const codes = ['host_bandwidth.manage']
  for (const grants of [codes, [], ['cluster.read', 'cluster.update', 'cluster.execute']]) {
    const view = componentHarness('../src/views/HostView.vue', { codes: grants, globals: { localStorage: { getItem: () => '' } }, modules: {
      '@/utils/resourceList': loadFrontend('../src/utils/resourceList.ts', { vue }),
      vue: { ...vue, onMounted() {}, onBeforeUnmount() {}, onActivated() {}, onDeactivated() {} },
    } })
    t.after(view.stop)
    assert.equal(view.state.canManageBandwidth.value, grants === codes)
  }
})

test('空目录只创建空带宽，不提交规则。创建后在当前抽屉添加主机，删除空带宽需要版本和确认', async t => {
  const h = setup(t, { pools: [] })
  const { state: s, events, writes } = h
  await settle()
  assert.ok(s.creating.value)
  const page = await renderDrawer(h)
  assert.deepEqual(page.inputs.map(field => field.value), ['', 20])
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
  assert.equal(s.adding.value, true)
  assert.equal(s.snapshot.value.id, 'pool/a')
  assert.deepEqual(events, [{ name: 'changed', args: [] }])
  s.adding.value = false
  s.startEdit()
  await s.submit('delete')
  assert.equal(writes.length, 1)
  await s.submit('delete')
  assert.deepEqual(writes[1], { url: path + '/pool%2Fa', params: { version: 'v1' } })
  assert.ok(s.creating.value)
  s.cancelCreate()
  assert.deepEqual(events.at(-1), { name: 'close', args: [] })
})

test('单条空带宽先显示名称、总带宽和状态，编辑后取消恢复摘要，不产生写入', async t => {
  const h = setup(t, { pools: [seed(0)] })
  const { state: s } = h
  await settle()
  const summary = await renderDrawer(h)
  assert.equal(s.editing.value, false)
  assert.equal(summary.controls.some(c => c.tag === 'a-select'), false)
  assert.equal(summary.inputs.length, 0)
  assert.match(summary.text, /生产公网/)
  assert.match(summary.text, /20\s*Mbps/)
  assert.match(summary.text, /hostBandwidth\.state\.disabled/)
  assert.match(summary.text, /hostBandwidth\.goAssign/)
  const addButtons = summary.controls.filter(c => c['data-kit-id'] === 'host-bandwidth-add')
  assert.equal(addButtons.length, 1)
  assert.equal(addButtons[0].disabled, false)
  addButtons[0].onClick()
  assert.equal(s.adding.value, true)
  ;(await renderDrawer(h)).controls.find(c => c.tag === 'HostBandwidthPicker').onCancel()
  assert.doesNotMatch(summary.text, /hostBandwidth\.(delete|saveName)/)
  const edit = summary.controls.find(c => c['aria-label'] === 'hostBandwidth.editPool')
  assert.equal(edit.disabled, false)
  edit.onClick()
  assert.equal(s.editing.value, true)
  const editing = await renderDrawer(h)
  assert.deepEqual(editing.inputs.map(c => c.value), ['生产公网', 20])
  assert.match(editing.text, /hostBandwidth\.delete/)
  editing.inputs[0]['onUpdate:value']('临时修改')
  editing.inputs[1]['onUpdate:value'](40)
  assert.equal(s.modified.value, true)
  s.assign()
  assert.equal(s.adding.value, true)
  ;(await renderDrawer(h)).controls.find(c => c.tag === 'HostBandwidthPicker').onCancel()
  assert.deepEqual(h.events, [])
  s.cancelEdit()
  assert.equal(s.editing.value, false)
  assert.equal(s.modified.value, false)
  assert.equal(s.draft.value.name, '生产公网')
  assert.equal(s.draft.value.total_mbps, 20)
  assert.equal((await renderDrawer(h)).inputs.length, 0)
  assert.deepEqual(h.writes, [])
})

test('多条带宽可搜索切换，编辑只保存选中记录，成功后恢复摘要并可关联主机', async t => {
  const second = seed(0, { id: 'b', name: '测试带宽', total_mbps: 100 })
  const h = setup(t, { pools: [seed(0), second] })
  const { state: s } = h
  await settle()
  const summary = await renderDrawer(h)
  const selector = summary.controls.find(c => c.tag === 'a-select')
  assert.ok(selector)
  assert.notEqual(selector['show-search'], undefined)
  assert.equal(summary.inputs.length, 0)
  selector.onSelect(second.id)
  s.startEdit()
  const { inputs } = await renderDrawer(h)
  assert.deepEqual(inputs.map(c => c.value), ['测试带宽', 100])
  inputs[0]['onUpdate:value']('  备用出口  ')
  inputs[1]['onUpdate:value'](30)
  s.selectPool('pool/a')
  h.update()
  await settle()
  assert.equal(s.editing.value, true)
  assert.equal(s.selectedID.value, 'b')
  const save = (await renderDrawer(h)).controls.find(c => c['data-kit-id'] === 'host-bandwidth-save')
  assert.equal(save.disabled, false)
  await save.onClick()
  assert.equal(h.writes.length, 1)
  assert.equal(h.writes[0].url, path + '/b')
  assert.deepEqual(h.writes[0].body, {
    version: second.version, name: '备用出口', total_mbps: 30, mode: 'none', exclude_cidrs: [], members: [],
  })
  assert.equal(s.editing.value, false)
  assert.equal(s.snapshot.value.name, '备用出口')
  assert.equal(s.pools.value[0].name, '生产公网')
  const after = await renderDrawer(h)
  assert.equal(after.inputs.length, 0)
  assert.match(after.text, /30\s*Mbps/)
  s.assign()
  assert.equal(s.adding.value, true)
  assert.equal(s.snapshot.value.id, 'b')
  assert.deepEqual(h.events, [{ name: 'changed', args: [] }])
})

test('有带宽时新建可取消，取消不会创建记录或修改原始配额', async t => {
  const h = setup(t, { pools: [seed(0, { id: 'another' }), seed(0)] })
  const { state: s } = h
  await settle()
  s.selectPool('pool/a')
  s.startCreate()
  assert.ok(s.creating.value)
  s.newName.value = '未提交的带宽'
  s.newTotal.value = 45
  s.cancelCreate()
  assert.equal(s.creating.value, false)
  assert.equal(s.editing.value, false)
  assert.equal(s.selectedID.value, 'pool/a')
  assert.equal(s.draft.value.name, '生产公网')
  assert.equal(s.draft.value.total_mbps, 20)
  assert.deepEqual(h.writes, [])
})

test('未修改时刷新不收起编辑，取消基本信息仍保留配额草稿', async t => {
  const { state: s, update, writes } = setup(t)
  await settle()
  s.startEdit()
  update()
  await settle()
  assert.equal(s.editing.value, true)
  s.cancelEdit()
  s.changeMode('manual')
  s.draft.value.members[0].max_mbps = 3
  s.startEdit()
  s.draft.value.name = '未保存名称'
  s.draft.value.total_mbps = 60
  s.cancelEdit()
  assert.equal(s.draft.value.name, '生产公网')
  assert.equal(s.draft.value.total_mbps, 20)
  assert.equal(s.draft.value.mode, 'manual')
  assert.equal(s.draft.value.members[0].max_mbps, 3)
  assert.equal(s.canSave.value, true)
  assert.deepEqual(writes, [])
})

test('编辑基本信息时切回不限速，未保存的名称和总带宽仍在表单内可见', async t => {
  const h = setup(t)
  const { state: s } = h
  await settle()
  s.changeMode('manual')
  s.startEdit()
  s.draft.value.name = '出口 A'
  s.draft.value.total_mbps = 36
  s.changeMode('none')
  const { inputs } = await renderDrawer(h)
  assert.equal(s.editing.value, true)
  assert.equal(inputs.find(c => c['aria-label'] === 'hostBandwidth.name')?.value, '出口 A')
  assert.equal(inputs.find(c => c['aria-label'] === 'hostBandwidth.total')?.value, 36)
  assert.deepEqual(h.writes, [])
})

test('运行中的带宽可编辑总带宽，原限速方式和单机上限保留，旧版和撤销中的策略不可编辑', async t => {
  const row = seed(2, { mode: 'manual', state: 'active', exclude_cidrs: ['192.0.2.0/24'] })
  row.members[0].max_mbps = 6
  const { state: s, writes } = setup(t, { pools: [row] })
  await settle()
  s.startEdit()
  assert.equal(s.editing.value, true)
  s.draft.value.total_mbps = 25
  await s.submit('save')
  assert.equal(writes[0].body.total_mbps, 25)
  assert.equal(writes[0].body.mode, 'manual')
  assert.equal(writes[0].body.members[0].max_mbps, 6)
  assert.deepEqual(writes[0].body.exclude_cidrs, row.exclude_cidrs)
  assert.equal(s.editing.value, false)
  for (const change of [{ legacy: true }, { state: 'removing' }]) {
    const other = setup(t, { pools: [{ ...row, ...change }] })
    await settle()
    other.state.startEdit()
    assert.equal(other.state.editing.value, false)
    assert.deepEqual(other.writes, [])
  }
})

test('100 台可跨页选择、搜索和批量调整，手动配额互相独立，0 不限速', async t => {
  const { state: s, writes, probes } = setup(t, { pools: [seed(100)] })
  await settle()
  assert.equal(s.page.value.length, 10)
  assert.equal(s.allowed('delete'), false)
  s.changeMode('manual')
  assert.equal(s.validation.value, 'hostBandwidth.missingManual')
  s.toggleBatch()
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
  const { state: s, writes } = setup(t, { pools: [seed(13, { total_mbps: 1 })] })
  await settle()
  s.changeMode('dynamic')
  const draft = s.draft.value
  assert.equal(s.validation.value, 'hostBandwidth.missingDynamic')
  s.toggleBatch()
  s.selectFiltered()
  s.setPriority(s.selected.value, true)
  assert.equal(s.validation.value, 'hostBandwidth.missingDynamic')
  s.setPriority(draft.members.slice(2), false)
  assert.equal(s.validation.value, 'hostBandwidth.insufficient')
  s.setPriority([draft.members[2]], true)
  s.bulk.value = 1
  s.setBulkCap()
  assert.deepEqual(draft.members.map(m => m.max_mbps), [0, 0, 0, ...Array(10).fill(1)])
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

test('最低带宽按普通主机保存，新增保留草稿，优先主机不提交最低值', async t => {
  const h = setup(t)
  const { state: s, writes } = h
  await settle()
  s.changeMode('dynamic')
  const [a, b, c] = s.draft.value.members
  s.setPriority([a], true)
  const fields = (await renderDrawer(h)).inputs.filter(input => input['aria-label']?.includes('hostBandwidth.minimum'))
  assert.deepEqual(fields.map(field => field.value), [0.1, 0.1])
  fields[0]['onUpdate:value'](1.125)
  assert.equal(b.min_kbps, 1125)
  s.setMinimum(c, 0.5)
  s.assign()
  await s.addMembers(['h-3'])
  h.pools[0] = structuredClone(vue.toRaw(s.snapshot.value))
  await s.submit('enable')
  await s.submit('enable')
  assert.deepEqual(writes[1].body.members.map(m => m.min_kbps), [undefined, 1125, 500, 100])
  assert.equal(s.modified.value, false)
  assert.equal(s.draft.value.members[1].min_kbps, 1125)
  s.setMinimum(s.draft.value.members[1], 1)
  await s.submit('save')
  assert.deepEqual(writes[2].body.members.map(m => m.min_kbps), [undefined, 1000, 500, 100])
})

test('批量最低带宽仅应用于普通主机，超过单机上限或总带宽不能保存', async t => {
  const h = setup(t, { pools: [seed(3, { total_mbps: 2 })] })
  const { state: s, writes } = h
  await settle()
  s.changeMode('dynamic')
  const [a, b, c] = s.draft.value.members
  s.setPriority([a], true)
  s.toggleBatch()
  s.selectFiltered()
  s.bulkField.value = 'minimum'
  s.bulkMinimum.value = 1
  s.setBulkCap()
  assert.deepEqual([a.min_kbps, b.min_kbps, c.min_kbps], [undefined, 1000, 1000])
  assert.ok(s.canSave.value)
  s.setMinimum(b, 1.001)
  assert.equal(s.validation.value, 'hostBandwidth.insufficient')
  b.max_mbps = 1
  assert.match(s.validation.value, /hostBandwidth.invalidMinimum/)
  await s.submit('enable')
  assert.equal(s.confirmation.value, undefined)
  s.changeMode('manual')
  assert.ok(s.canSave.value)
  await s.submit('enable')
  await s.submit('enable')
  assert.ok(writes[0].body.members.every(m => !('min_kbps' in m)))
})

test('刚选手动限速未填上限也能添加，保留网卡和网段，确认启用才写入配额', async t => {
  const h = setup(t, { pools: [seed(1)] })
  const { state: s, writes } = h
  await settle()
  s.changeMode('manual')
  s.draft.value.members[0].interface = 'ens3'
  s.networks.value = '10.2.0.0/16'
  assert.equal(s.canSave.value, false)
  const add = (await renderDrawer(h)).controls.find(c => c['data-kit-id'] === 'host-bandwidth-add')
  assert.equal(add.disabled, false)
  add.onClick()
  const picker = (await renderDrawer(h)).controls.find(c => c.tag === 'HostBandwidthPicker')
  assert.equal(picker.enabling, true)
  await picker.onAdd(['h-new'])
  assert.equal(s.draft.value.mode, 'manual')
  assert.equal(s.snapshot.value.mode, 'none')
  assert.equal(s.snapshot.value.members[0].interface, '')
  assert.equal(s.networks.value, '10.2.0.0/16')
  s.draft.value.members[1].max_mbps = 4
  await s.submit('enable')
  assert.deepEqual(writes.map(w => w.body), [{ version: 'v1', action: 'add', host_ids: ['h-new'] }])
  await s.submit('enable')
  assert.equal(writes[1].body.version, 'v2')
  assert.equal(writes[1].body.mode, 'manual')
  assert.deepEqual(writes[1].body.exclude_cidrs, ['10.2.0.0/16'])
  assert.equal(writes[1].body.members[0].interface, 'ens3')
  assert.equal(writes[1].body.members[1].max_mbps, 4)
})

test('动态限速只有一台优先主机时可补齐普通主机，刷新保留草稿，重置保留新关联', async t => {
  const h = setup(t, { pools: [seed(1)] })
  const { state: s, writes } = h
  await settle()
  s.changeMode('dynamic')
  s.setPriority([s.draft.value.members[0]], true)
  assert.equal(s.validation.value, 'hostBandwidth.missingDynamic')
  s.assign()
  await s.addMembers(['h-new'])
  h.pools[0] = structuredClone(vue.toRaw(s.snapshot.value))
  h.update()
  await settle()
  assert.equal(s.draft.value.mode, 'dynamic')
  assert.deepEqual(s.draft.value.members.map(m => m.priority), [true, false])
  assert.equal(s.canSave.value, true)
  s.resetDraft()
  assert.equal(s.draft.value.mode, 'none')
  assert.deepEqual(s.draft.value.members.map(m => m.host_id), ['h-0', 'h-new'])
  assert.equal(writes.length, 1)
})

test('已限速时编辑中添加主机，保留未保存的带宽与上限，不改已下发状态', async t => {
  const row = seed(1, { mode: 'manual', state: 'active' })
  Object.assign(row.members[0], { max_mbps: 5, applied_kbps: 5000, state: 'active' })
  const { state: s, writes } = setup(t, { pools: [row] })
  await settle()
  s.startEdit()
  s.draft.value.name = '新出口'
  s.draft.value.total_mbps = 25
  s.draft.value.members[0].max_mbps = 7
  s.assign()
  await s.addMembers(['h-new'])
  assert.equal(s.editing.value, true)
  assert.equal(s.draft.value.name, '新出口')
  assert.equal(s.draft.value.total_mbps, 25)
  assert.deepEqual(s.draft.value.members.map(m => m.max_mbps), [7, 0])
  assert.equal(s.snapshot.value.members[0].max_mbps, 5)
  assert.equal(s.live.value.get('h-0').applied_kbps, 5000)
  assert.deepEqual(writes.map(w => w.body), [{ version: 'v1', action: 'add', host_ids: ['h-new'] }])
})

test('20 Mbps 共享出口手动限速 20、3、5，再加一台设 3，保存时保留全部独立上限', async t => {
  const row = seed(3, { mode: 'manual', state: 'active' })
  for (const [i, cap] of [20, 3, 5].entries()) {
    Object.assign(row.members[i], { max_mbps: cap, applied_kbps: cap * 1000, state: 'active' })
  }
  const { state: s, writes, pools } = setup(t, { pools: [row] })
  await settle()
  s.assign()
  await s.addMembers(['h-3'])
  pools[0] = structuredClone(vue.toRaw(s.snapshot.value))
  s.draft.value.members[3].max_mbps = 3
  assert.ok(s.canSave.value)
  await s.submit('save')
  assert.equal(writes[1].body.total_mbps, 20)
  assert.equal(writes[1].body.mode, 'manual')
  assert.deepEqual(writes[1].body.members.map(m => [m.host_id, m.max_mbps]), [['h-0', 20], ['h-1', 3], ['h-2', 5], ['h-3', 3]])
})

test('已限速时从拓扑添加主机、保存上限并单独移除，不提交停用请求', async t => {
  const row = seed(1, { mode: 'manual', state: 'active' })
  Object.assign(row.members[0], { max_mbps: 5, applied_kbps: 5000, state: 'active' })
  const h = setup(t, { pools: [row] })
  const { state: s, writes } = h
  await settle()
  assert.ok(s.canAssign.value)
  const view = await renderDrawer(h)
  assert.ok(view.controls.some(c => c['data-kit-id'] === 'host-bandwidth-add' && !c.disabled))
  assert.equal(view.controls.filter(c => c.tag === 'a-checkbox').length, 0)
  assert.equal(view.controls.filter(c => c.tag === 'EdoPagination').length, 0)
  assert.match(view.text, /hostBandwidth.remove/)
  s.togglePage()
  assert.equal(s.checked.value.size, 0)
  s.assign()
  await s.addMembers(['h-new'])
  assert.equal(s.adding.value, false)
  assert.deepEqual(writes[0].body, { version: 'v1', action: 'add', host_ids: ['h-new'] })
  assert.deepEqual(s.draft.value.members.map(m => m.max_mbps), [5, 0])
  h.pools[0] = structuredClone(vue.toRaw(s.snapshot.value))
  s.draft.value.members[1].max_mbps = 3
  s.removeHost('h-new')
  assert.equal(s.confirmation.value, undefined)
  assert.equal(s.allowed('remove'), false)
  assert.equal(s.canAssign.value, true)
  await s.submit('save')
  assert.equal(writes[1].body.mode, 'manual')
  assert.deepEqual(writes[1].body.members.map(m => m.max_mbps), [5, 3])
  s.removeHost('h-new')
  assert.equal(s.confirmation.value, 'remove')
  assert.equal(s.removalEffect.value, 'keepLimits')
  await s.submit('remove')
  assert.deepEqual(writes[2].body, { version: 'v2', host_ids: ['h-new'], action: 'remove' })
  assert.equal(writes.length, 3)
})

test('追加到第二页后直接展示新主机', async t => {
  const { state: s } = setup(t, { pools: [seed(10)] })
  await settle()
  s.query.value = '主机 2'
  s.assign()
  await s.addMembers(['new'])
  await settle()
  assert.equal(s.pagination.value.current, 2)
  assert.deepEqual(s.page.value.map(m => m.host_id), ['new'])
})

test('动态移除只提交目标主机并提示保留原比例，后续显示服务端确认的未分配状态', async t => {
  const row = seed(3, { mode: 'dynamic', state: 'active' })
  row.members[0].priority = true
  const h = setup(t, { pools: [row] })
  const s = h.state
  await settle()
  s.removeHost('h-2')
  assert.match((await renderDrawer(h)).text, /hostBandwidth.keepShares/)
  await s.submit('remove')
  assert.deepEqual(h.writes.map(w => w.body), [{ version: 'v1', action: 'remove', host_ids: ['h-2'] }])
  h.pools[0] = { ...vue.toRaw(s.snapshot.value), has_unassigned_share: true }
  h.update()
  await settle()
  assert.match((await renderDrawer(h)).text, /hostBandwidth.retainedShares/)
  assert.equal(s.modified.value, false)
})

test('动态模式防止误移除唯一优先主机，移除最后一台普通主机提示自动恢复不限速', async t => {
  const row = seed(2, { mode: 'dynamic', state: 'active' })
  row.members[0].priority = true
  const { state: s, writes } = setup(t, { pools: [row] })
  await settle()
  s.removeHost('h-0')
  assert.equal(s.removalEffect.value, 'lastPriority')
  await s.submit('remove')
  assert.deepEqual(writes, [])
  s.confirmation.value = undefined
  s.removeHost('h-1')
  assert.equal(s.removalEffect.value, 'lastLimit')
})

test('弹窗打开后目标带宽版本改变时不把旧选择提交到新配置', async t => {
  const { state: s, writes, pools, update } = setup(t)
  await settle()
  s.assign()
  pools[0].version = 'v2'
  update()
  await settle()
  assert.equal(s.adding.value, false)
  assert.equal(s.mustReload.value, true)
  await s.addMembers(['h-new'])
  assert.deepEqual(writes, [])
})

test('批量移除只提交已确认的主机 ID 和版本，保护未保存修改', async t => {
  const { state: s, writes } = setup(t)
  await settle()
  s.toggleBatch()
  s.selectRows([s.page.value[2]], true)
  s.startEdit()
  s.draft.value.name = '新名称'
  await s.submit('remove')
  assert.equal(s.confirmation.value, undefined)
  s.cancelEdit()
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
    assert.equal(s.canAssign.value, !legacy)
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
  s.startEdit()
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
  s.startEdit()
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
