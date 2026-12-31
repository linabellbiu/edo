import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { compileScript, parse } from '@vue/compiler-sfc'
import { renderToString } from '@vue/server-renderer'
import * as icons from 'lucide-vue-next'
import ts from 'typescript'
import * as vue from 'vue'
import * as i18n from 'vue-i18n'
import { hostBandwidthEn, hostBandwidthZh } from '../src/locales/hostBandwidth.ts'

const source = readFileSync(new URL('../src/components/HostBandwidthTopology.vue', import.meta.url), 'utf8')
const { content } = compileScript(parse(source).descriptor, { id: 'host-bandwidth-topology', inlineTemplate: true })
const code = ts.transpileModule(content, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } }).outputText
const modules = { vue, 'vue-i18n': i18n, 'lucide-vue-next': icons }
const component = {}
new Function('require', 'exports', code)(name => modules[name], component)

function fixture() {
  const pool = {
    id: 'a', mode: 'dynamic', version: 'v1', total_mbps: 20, state: 'active',
    members: [
      { name: '主站', priority: true, sampled_kbps: 3500 },
      { name: '接口', priority: true, sampled_kbps: 2200 },
      { name: '备份', max_mbps: 5, state: 'active', applied_kbps: 3290 },
      { name: '构建', max_mbps: 0, state: 'active', applied_kbps: 2209 },
    ],
  }
  return { pool, snapshot: structuredClone(pool) }
}

async function render(props, locale = 'zh') {
  const page = props.pool.members.slice(0, 10).map((m, i) => ({ transport: 'ssh', host_id: String(i), ...m }))
  const app = vue.createSSRApp({ render: () => vue.h(component.default, { ...props, page }, {
    controls: ({ member }) => vue.h('span', member.address),
  }) })
  app.use(i18n.createI18n({ legacy: false, locale, messages: {
    zh: { hostBandwidth: hostBandwidthZh }, en: { hostBandwidth: hostBandwidthEn },
  } }))
  const html = await renderToString(app)
  assert.doesNotMatch(html, /hostBandwidth\.|NaN|undefined|Infinity/)
  return html.replace(/<[^>]+>/g, ' ').replace(/\s+/g, ' ')
}

test('动态拓扑展示优先主机和共享剩余带宽的分组，实际下发合计只统计限速主机', async () => {
  const props = fixture()
  const graph = await render(props)
  assert.match(graph, /公网出口 20 Mbps 关联主机 4 台 优先主机 2 台 共享剩余带宽 2 台 优先主机发送 5.7 Mbps 已下发合计 5.499 Mbps/)
  assert.match(graph, /主站 SSH 接口 SSH/)
  assert.match(graph, /备份 SSH 构建 SSH/)
  assert.match(await render(props, 'en'), /Priority hosts 2 hosts/)
})

test('手动限速不把多台主机的独立上限相加显示为出口速率', async () => {
  const { pool } = fixture()
  pool.mode = 'manual'
  pool.members = [20, 3, 5, 3].map((cap, i) => ({ name: '主机' + i, max_mbps: cap, applied_kbps: cap * 1000, state: 'active' }))
  const graph = await render({ pool, snapshot: structuredClone(pool) })
  assert.match(graph, /公网出口 20 Mbps 关联主机 4 台 限速主机 4 台/)
  assert.doesNotMatch(graph, /已下发合计|31 Mbps/)
})

test('未确认下发、清理和版本冲突不误报合计', async () => {
  for (const changes of [{ state: 'degraded' }, { state: 'removing' }, { version: 'v2' }, { id: 'b' }]) {
    const props = fixture()
    Object.assign(props.snapshot, changes)
    assert.doesNotMatch(await render(props), /已下发合计/)
  }
  const props = fixture()
  props.snapshot.members[3].applied_kbps = 0
  assert.doesNotMatch(await render(props), /已下发合计/)
})

test('不限速时少量主机逐台展示，避免连续重复关联总数', async () => {
  const props = fixture()
  props.pool.mode = 'none'
  props.pool.members = ['主站', '接口', '备份'].map((name, i) => ({ host_id: String(i), name, address: '192.0.2.' + (i + 1) }))
  const graph = await render(props)
  assert.match(graph, /公网出口 20 Mbps 关联主机 3 台 主站 SSH 192\.0\.2\.1 接口 SSH 192\.0\.2\.2 备份 SSH 192\.0\.2\.3/)
  assert.equal(graph.match(/关联主机 3 台/g)?.length, 1)
  assert.doesNotMatch(graph, /已下发合计/)
})

test('手动按是否限速分组，500 台成员摘要有界，未启用不显示下发数值', async () => {
  const props = fixture()
  props.pool.mode = 'manual'
  assert.match(await render(props), /不限速 3 台 限速主机 1 台 主站 SSH 接口 SSH 备份 SSH 构建 SSH/)
  props.pool.mode = 'none'
  props.pool.members = Array.from({ length: 500 }, (_, i) => ({ name: '计算节点' + i }))
  const graph = await render(props)
  assert.match(graph, /关联主机 500 台 计算节点0 SSH .*计算节点9 SSH/)
  assert.doesNotMatch(graph, /已下发合计|计算节点10/)
})
