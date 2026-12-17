import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { compileScript, parse } from '@vue/compiler-sfc'
import ts from 'typescript'
import * as vue from 'vue'
import { componentHarness } from './acceptanceHarness.mjs'

test('添加构建机拒绝 Docker 宿主机别名，保留可达的内网和公网入口', () => {
  const browser = { location: new URL('http://host.docker.internal:8080') }
  const { state, stop } = componentHarness('../src/components/BuildAgentSettings.vue', {
    props: { editable: true }, globals: { window: browser },
  })
  try {
    state.edit()
    assert.equal(state.addressMissing.value, true)
    browser.location = new URL('http://192.168.1.10:8080')
    state.edit()
    assert.equal(state.endpoints.private, browser.location.origin)
    state.state.value = { endpoints: { private: 'http://HOST.Docker.Internal.:8080', public: 'https://edo.example' } }
    state.edit()
    assert.equal(state.endpoints.private, '')
    assert.equal(state.endpoints.public, 'https://edo.example')
    state.endpoints.private = 'http://host.docker.internal'
    state.endpoints.public = 'https://host。docker。internal.:8443'
    assert.equal(state.privateBlocked.value, true)
    assert.equal(state.publicBlocked.value, true)
    state.endpoints.private = 'http://edo.lan:8080'
    state.endpoints.public = 'https://edo.example'
    assert.equal(state.privateBlocked.value || state.publicBlocked.value, false)
  } finally {
    stop()
  }
})

function connect({ success = true, publicOnly = false } = {}) {
  const source = readFileSync(new URL('../src/components/BuildAgentConnect.vue', import.meta.url), 'utf8')
  const script = compileScript(parse(source).descriptor, { id: 'build-agent-connect' }).content
  const output = ts.transpileModule(script, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 } }).outputText
  const copied = [], nodes = new Set(), notices = []
  const document = {
    createElement: () => ({ style: {}, remove() { nodes.delete(this) } }),
    body: { append: node => nodes.add(node) },
  }
  const modules = {
    vue, 'lucide-vue-next': { Copy: {} },
    'ant-design-vue': { message: { success: text => notices.push(text), warning: text => notices.push(text) } },
    '@/directives/copyFullText': { selectAndCopyFullText: async el => { copied.push(el.textContent); return success } },
  }
  const exports = {}
  new Function('require', 'exports', 'document', output)(name => modules[name], exports, document)
  const token = 'fixture.secret'
  const tokens = [{ network: 'public', url: 'https://example.org', token: 'fixture.public' }]
  if (!publicOnly) tokens.push({ network: 'private', url: 'http://edo.lan:8080', token })
  const state = exports.default.setup({ tokens }, { expose() {}, emit() {} })
  return { state, copied, nodes, notices, token }
}

test('接入命令仅启动交互流程，令牌单独复制且用完清除', async () => {
  const { state, copied, nodes, notices, token } = connect()
  assert.equal(state.command.value, './edo.sh agent start')
  state.mode.value = 'compose'
  const command = 'docker compose -f docker-compose.agent.yml run --rm register &&\ndocker compose -f docker-compose.agent.yml up -d'
  assert.equal(state.command.value, command)
  state.commandText.value = { textContent: state.command.value }
  await state.copy('命令')
  await state.copy('令牌')
  assert.deepEqual(copied, [command, token])
  assert.equal(nodes.size, 0)
  assert.deepEqual(notices, ['命令已复制', '令牌已复制'])
})

test('复制失败也清除临时明文，不误报成功', async () => {
  const { state, nodes, notices } = connect({ success: false })
  await state.copy('令牌')
  assert.equal(nodes.size, 0)
  assert.match(notices[0], /复制失败/)
})


test('同一台机器默认选择内网，切换后显示与复制使用同一个令牌', async () => {
  const { state, copied, token } = connect()
  assert.equal(state.selected.value.url, 'http://edo.lan:8080')
  await state.copy('令牌')
  state.network.value = 'public'
  assert.equal(state.selected.value.url, 'https://example.org')
  await state.copy('令牌')
  assert.deepEqual(copied, [token, 'fixture.public'])
  assert.equal(state.command.value, './edo.sh agent start')
})

test('只配置公网时直接选中公网，内网选项不可用', () => {
  const { state } = connect({ publicOnly: true })
  assert.equal(state.network.value, 'public')
  assert.equal(state.selected.value.url, 'https://example.org')
  assert.equal(state.networks[0].disabled, true)
})
