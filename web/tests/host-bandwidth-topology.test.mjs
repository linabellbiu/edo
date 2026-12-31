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
  const policy = {
    version: 'v2', enabled: true, total_mbps: 20, reserve_mbps: 10, margin_mbps: 1,
    members: [{ host_id: 'a', max_mbps: 6 }, { host_id: 'b', max_mbps: 4 }],
  }
  const snapshot = {
    ...policy, state: 'active', primary_id: 'main', primary_kbps: 13500,
    members: [
      { host_id: 'b', applied_kbps: 2209, state: 'active' },
      { host_id: 'a', applied_kbps: 3290, state: 'active' },
    ],
  }
  return { policy, snapshot, primaryName: '主站', names: new Map([['a', '备份'], ['b', '构建']]) }
}

async function render(props, locale = 'zh') {
  const app = vue.createSSRApp(component.default, props)
  app.use(i18n.createI18n({ legacy: false, locale, messages: {
    zh: { hostBandwidth: hostBandwidthZh }, en: { hostBandwidth: hostBandwidthEn },
  } }))
  const html = await renderToString(app)
  assert.doesNotMatch(html, /hostBandwidth\.|NaN|undefined|Infinity/)
  return html.replace(/<[^>]+>/g, ' ').replace(/\s+/g, ' ')
}

test('共享拓扑将设置的上限、实测速率和已确认的下发值分开，按主机标识关联成员', async () => {
  const props = fixture()
  const graph = await render(props)
  assert.match(graph, /公网出口 20 Mbps 预留 10 Mbps 其他主机上限 9 Mbps 余量 1 Mbps 已下发合计 5.499 Mbps/)
  assert.match(graph, /主站 受保护 预留 10 Mbps 发送 13.5 Mbps/)
  assert.match(graph, /备份 上限 6 Mbps 已下发 3.29 Mbps 构建 上限 4 Mbps 已下发 2.209 Mbps/)
  props.policy.total_mbps = 30
  props.policy.members[0].max_mbps = 8
  props.snapshot.primary_kbps = 0
  assert.match(await render(props, 'en'), /Others combined 19 Mbps .*Sending 0 Mbps 备份 Cap 8 Mbps Applied 3.29 Mbps/)
})

test('采样中断、下发失败和失效版本不会显示为已生效', async () => {
  const props = fixture()
  props.snapshot.primary_kbps = null
  props.snapshot.state = 'degraded'
  props.snapshot.members[0].state = 'degraded'
  props.snapshot.members[1].applied_kbps = 100
  const graph = await render(props)
  assert.match(graph, /发送 — 备份 上限 6 Mbps 已下发 100 Kbps 构建 上限 4 Mbps 已下发 —/)
  assert.doesNotMatch(graph, /已下发合计|2.209 Mbps/)
  props.snapshot.version = 'v3'
  assert.doesNotMatch(await render(props), /发送|已下发/)
})

test('固定限速只绘制所选主机和公网出口，停用后隐藏旧下发值', async () => {
  const props = fixture()
  Object.assign(props.policy, { mode: 'fixed', total_mbps: 8, reserve_mbps: 0, margin_mbps: 0, members: [] })
  Object.assign(props.snapshot, { mode: 'fixed', applied_kbps: 5000 })
  const graph = await render(props)
  assert.match(graph, /公网出口 主站 上限 8 Mbps 已下发 5 Mbps/)
  assert.doesNotMatch(graph, /发送|受保护|预留|余量|构建|备份/)
  props.snapshot.enabled = false
  assert.doesNotMatch(await render(props), /已下发/)
})

test('未选主机、临时无效数值和最多 16 个成员都可以预览，不回显未知标识', async () => {
  const props = fixture()
  props.primaryName = ''
  props.snapshot = undefined
  props.policy.members = []
  props.policy.total_mbps = null
  const draft = await render(props)
  assert.match(draft, /公网出口 — 受保护主机/)
  assert.doesNotMatch(draft, /其他主机上限|已下发/)
  props.policy.total_mbps = 20
  props.policy.members = Array.from({ length: 16 }, (_, i) => ({ host_id: 'unknown-' + i, max_mbps: 2 }))
  props.names.set('unknown-0', '长名称'.repeat(40))
  const many = await render(props)
  assert.equal(many.match(/上限 2 Mbps/g)?.length, 16)
  assert.ok(many.includes('长名称'.repeat(40)))
  assert.doesNotMatch(many, /unknown-/)
})
