import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { compileTemplate, parse } from '@vue/compiler-sfc'
import { renderToString } from '@vue/server-renderer'
import * as vue from 'vue'
import { componentHarness, loadFrontend } from './acceptanceHarness.mjs'
import { createHostsPreviewAdapter, createHostsPreviewData } from './fixtures/hosts-preview-data.mjs'

const file = '../src/components/HostBandwidthPicker.vue'
const template = parse(readFileSync(new URL(file, import.meta.url), 'utf8')).descriptor.template.content
const compiled = compileTemplate({ source: template, filename: file, id: 'host-picker', compilerOptions: { mode: 'function' } })
assert.deepEqual(compiled.errors, [])
const render = new Function('Vue', compiled.code)(vue)
const settle = async () => { await new Promise(resolve => setImmediate(resolve)); await vue.nextTick() }

function picker(t, scenario, get) {
  const data = createHostsPreviewData(scenario)
  const calls = [], adapter = createHostsPreviewAdapter(data, calls)
  const client = { get: get ?? ((url, config) => adapter({ url, method: 'get', ...config })) }
  const api = loadFrontend('../src/api/hostBandwidth.ts', { '@/api/client': { __esModule: true, default: client } })
  const props = vue.reactive({
    busy: false, disabled: false, error: '',
    pool: { id: 'target', name: '生产公网', members: [], total_mbps: 20, mode: 'none' },
    groups: data.permissions.includes('deployment.read')
      ? data.environments.map(g => ({ id: g.id, name: g.name, hostIds: g.hosts.map(h => h.id) })) : undefined,
  })
  const h = componentHarness(file, { props, codes: data.permissions, modules: {
    '@/api/hostBandwidth': api, '@/utils/resourceList': loadFrontend('../src/utils/resourceList.ts', { vue }),
  } })
  t.after(h.stop)
  return { ...h, calls, props, data }
}

async function controls({ state, props }) {
  const fields = []
  const context = vue.proxyRefs({ ...state, ...props })
  const app = vue.createSSRApp({ render: () => render(context, []) })
  for (const tag of new Set(Array.from(template.matchAll(/<(a-[\w-]+|[A-Z]\w+)\b/g), m => m[1]))) {
    app.component(tag, { inheritAttrs: false, setup(_, { attrs, slots }) {
      return () => {
        fields.push({ tag, ...attrs })
        return vue.h('div', Object.values(slots).map(slot => slot()))
      }
    } })
  }
  const html = await renderToString(app)
  return { fields, html, confirm: fields.find(field => field['data-kit-id'] === 'host-bandwidth-assign') }
}

test('100 台主机按页勾选，按组和名称全选可跨页叠加，按地址搜索并确认只提交 ID', async t => {
  const h = picker(t, 'bandwidth-100')
  const s = h.state
  await settle()
  const first = await controls(h)
  assert.match(first.html, /hostBandwidth.goAssign.*生产公网/)
  assert.match(first.html, /data-kit-id="host-bandwidth-hosts"/)
  assert.equal(first.confirm.disabled, true)
  const checkboxes = first.fields.filter(c => c.tag === 'a-checkbox')
  assert.equal(checkboxes.length, 11)
  checkboxes[1].onChange()
  first.fields.find(c => c.tag === 'EdoPagination').onChange(2, 10)
  const next = s.page.value[0].id
  s.select([s.page.value[0]], true)
  assert.deepEqual([...s.selected.value], ['preview-local', next])
  s.group.value = 'preview-production'
  s.query.value = ' 业务主机 '
  await vue.nextTick()
  assert.equal(s.pagination.value.current, 1)
  assert.equal(s.matches.value.length, 49)
  s.select(s.matches.value, true)
  assert.equal(s.selected.value.size, 51)
  s.clear()
  s.group.value = ''
  s.query.value = '192.0.2.140'
  s.select(s.matches.value, true)
  assert.deepEqual([...s.selected.value], ['preview-batch-100'])
  s.query.value = ''
  s.select(s.matches.value, true)
  const { confirm } = await controls(h)
  assert.equal(confirm.disabled, false)
  confirm.onClick()
  assert.deepEqual(h.events.map(e => e.name), ['add'])
  assert.equal(h.events[0].args[0].length, 100)
  assert.deepEqual(new Set(h.events[0].args[0]), new Set(h.data.bandwidthHosts.map(row => row.id)))
  assert.deepEqual(h.calls.map(c => [c.method, c.path]), [['get', '/hosts/bandwidth']])
})

test('仅有带宽权限时使用专属目录，已关联主机显示占用且不参与本页或筛选全选', async t => {
  const h = picker(t, 'bandwidth-only')
  const s = h.state
  await settle()
  assert.deepEqual(h.data.permissions, ['host_bandwidth.manage'])
  assert.equal(h.data.hosts.length, 0)
  const page = await controls(h)
  assert.equal(page.fields.some(c => c.tag === 'a-select'), false)
  assert.match(page.html, /hostBandwidth.occupied/)
  assert.equal(page.fields.filter(c => c.tag === 'a-checkbox' && c.disabled).length, 1)
  page.fields.find(c => c.tag === 'a-checkbox').onChange()
  assert.equal(s.selected.value.size, 9)
  s.select(s.filtered.value, true)
  assert.equal(s.selected.value.size, 99)
  assert.ok(!s.selected.value.has('preview-batch-4'))
  assert.deepEqual(h.calls.map(c => c.path), ['/hosts/bandwidth'])
})

test('主机查看范围较小仍可添加目录中的主机，手动限速提示、提交错误与刷新不清空有效勾选', async t => {
  const h = picker(t, 'bandwidth-partial')
  const s = h.state
  h.props.pool.mode = 'manual'
  await settle()
  assert.equal(h.data.hosts.length, 3)
  s.query.value = '业务主机-100'
  s.select(s.matches.value, true)
  h.props.busy = true
  s.clear()
  s.add()
  s.cancel()
  await s.refresh()
  assert.equal(h.calls.length, 1)
  assert.deepEqual(h.events, [])
  h.props.busy = false
  h.props.error = '保存失败'
  const page = await controls(h)
  assert.match(page.html, /保存失败/)
  assert.match(page.html, /hostBandwidth.assignmentNote.manual/)
  await s.refresh()
  assert.deepEqual([...s.selected.value], ['preview-batch-100'])
  h.props.disabled = true
  s.add()
  assert.deepEqual(h.events, [])
  assert.deepEqual(h.calls.map(c => c.path), ['/hosts/bandwidth', '/hosts/bandwidth'])
})

test('带宽最多 500 台，动态限速按普通主机数量核对可分配下限', async t => {
  const h = picker(t, 'bandwidth-100')
  const s = h.state
  await settle()
  const pool = h.props.pool
  pool.members = Array.from({ length: 499 }, (_, i) => ({ host_id: 'linked-' + i, priority: i === 0 }))
  s.select(s.matches.value, true)
  assert.equal(s.selectionError.value, 'hostBandwidth.poolLimitExceeded')
  assert.equal(s.selected.value.size, 0)
  s.select([s.page.value[0]], true)
  assert.equal(s.canAdd.value, true)
  pool.mode = 'dynamic'
  pool.total_mbps = 1
  pool.members.length = 11
  assert.equal(s.limit.value, 'hostBandwidth.insufficient')
  assert.match((await controls(h)).html, /hostBandwidth.assignmentNote.dynamic/)
  s.add()
  assert.deepEqual(h.events, [])
  pool.members.pop()
  assert.equal(s.canAdd.value, true)
})

test('新增普通主机须在已有最低带宽之外留出默认 0.1 Mbps', async t => {
  const h = picker(t, 'bandwidth-100')
  const s = h.state
  await settle()
  Object.assign(h.props.pool, { mode: 'dynamic', members: [
    { host_id: 'a', priority: true }, { host_id: 'b', priority: false, min_kbps: 19900 },
  ] })
  s.select([s.page.value[0]], true)
  assert.ok(s.canAdd.value)
  s.select([s.page.value[1]], true)
  assert.equal(s.selectionError.value, 'hostBandwidth.insufficient')
  assert.equal(s.selected.value.size, 1)
})

test('目录读取失败后可重试，刷新时剔除已被其他带宽关联的主机', async t => {
  const rows = [{ id: 'first', name: '本地' }, { id: 'next', name: '网关' }]
  let attempt = 0
  const h = picker(t, 'bandwidth-only', async () => {
    if (++attempt === 1) throw new Error('无法读取主机')
    return { data: { hosts: structuredClone(rows) } }
  })
  const s = h.state
  await settle()
  assert.equal(s.readError.value, '无法读取主机')
  await s.refresh()
  s.select(s.matches.value, true)
  rows[0].primary_id = 'other'
  await s.refresh()
  assert.deepEqual([...s.selected.value], ['next'])
  assert.equal(s.selectionError.value, 'hostBandwidth.selectionChanged')
  s.cancel()
  assert.deepEqual(h.events, [{ name: 'cancel', args: [] }])
})

test('关闭弹窗或权限失效卸载，取消在途目录请求并丢弃迟到响应', async t => {
  let signal, resolve
  const h = picker(t, 'bandwidth-only', (_, options) => {
    signal = options.signal
    return new Promise(done => { resolve = done })
  })
  assert.equal(signal.aborted, false)
  h.stop()
  assert.equal(signal.aborted, true)
  resolve({ data: { hosts: [{ id: 'late', name: '迟到主机' }] } })
  await settle()
  assert.deepEqual(h.state.hosts.value, [])
})
