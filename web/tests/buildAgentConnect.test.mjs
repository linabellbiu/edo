import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { compileScript, parse } from '@vue/compiler-sfc'
import ts from 'typescript'
import * as vue from 'vue'
import { componentHarness } from './acceptanceHarness.mjs'

test('添加构建机只提交令牌类型，默认内网且不读取浏览器地址', async () => {
  const calls = []
  const settings = { version: 1, nodes: [], queued: 0 }
  const client = { request: async request => {
    calls.push(request.data)
    return {data: {settings, token: 'fixture.' + request.data.network, network: request.data.network}}
  }}
  const { state, stop } = componentHarness('../src/components/BuildAgentSettings.vue', {
    props: { editable: true }, modules: { '@/api/client': { __esModule: true, default: client } },
    globals: { window: { get location() { throw Error('不能自动读取页面地址') } } },
  })
  try {
    state.state.value = settings
    state.edit()
    assert.equal(state.network.value, 'private')
    state.network.value = 'public'
    state.node.name = '公网机'
    await state.save('post', '', state.node)
    assert.deepEqual(calls[0], { id: '', name: '公网机', capacity: 1, load_limit: 90, enabled: true, network: 'public', expected_version: 1 })
    assert.deepEqual(state.issued.value, {network:'public', token:'fixture.public'})
    state.issued.value = undefined
    state.edit()
    assert.equal(state.network.value, 'private')
    state.node.name = '内网机'
    await state.save('post','',state.node)
    assert.equal(calls[1].network,'private')
    assert.deepEqual(state.issued.value, {network:'private', token:'fixture.private'})
    state.edit({id:'x',name:'公网机',capacity:1,load_limit:90,enabled:true})
    await state.save('put','x',state.node)
    assert.equal('network' in calls[2], false)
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
  const token = publicOnly ? 'fixture.public' : 'fixture.secret'
  const access = { network: publicOnly ? 'public' : 'private', token }
  const state = exports.default.setup({ access }, { expose() {}, emit() {} })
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


test('确认弹窗只显示和复制已签发的令牌，切换启动方式不会切换令牌', async () => {
  for (const publicOnly of [false,true]) {
    const { state, copied, token } = connect({publicOnly})
    assert.equal(state.scope.value, publicOnly ? '公网' : '内网')
    await state.copy('令牌')
    state.mode.value = 'compose'
    await state.copy('令牌')
    assert.deepEqual(copied, [token, token])
  }
})

test('表单和接入步骤不再展示或自动填入控制面地址', () => {
  const source = name => readFileSync(new URL('../src/components/'+name+'.vue', import.meta.url),'utf8')
  assert.doesNotMatch(source('BuildAgentSettings'), /endpoints|控制面内网地址|控制面公网地址|window.location/)
  assert.match(source('BuildAgentConnect'), /在终端输入控制面.*地址，再粘贴/)
  assert.doesNotMatch(source('BuildAgentConnect'), /selected.url|access.url|host.docker.internal/)
})
