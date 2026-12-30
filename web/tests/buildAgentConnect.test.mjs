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
    assert.equal(state.editing.value, true)
    assert.equal(state.locked.value, true)
    await state.save('post', '', state.node)
    assert.equal(calls.length, 1)
    state.closeEditor()
    assert.equal(state.editing.value, false)
    assert.equal(state.issued.value, undefined)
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

function settingsFixture(t) {
  const calls = []
  const props = vue.reactive({ editable: true })
  const settings = { version: 4, enabled: true, wait_seconds: 5,
    heartbeat_seconds: 5, offline_seconds: 10, nodes: [{ id: 'a', name: 'ci', enabled: true, active: 0 }], queued: 0 }
  const client = { request: async request => {
    calls.push(request)
    return { data: { settings: { ...settings, ...request.data, version: 5, nodes: request.method === 'delete' ? [] : settings.nodes } } }
  }}
  const { state, stop } = componentHarness('../src/components/BuildAgentSettings.vue', {
    props, modules: { '@/api/client': { __esModule: true, default: client } },
  })
  t.after(stop)
  state.apply(settings)
  return { state, props, calls, node: state.state.value.nodes[0] }
}

test('构建机设置仅保存调度和心跳参数，旧接口返回的工具链镜像不会被带回', async t => {
  const { state, calls } = settingsFixture(t)
  state.apply({ ...state.state.value, workspace_image: 'node:24' })
  assert.equal(state.dirty.value, false)
  state.form.wait_seconds = 12
  assert.equal(state.dirty.value, true)
  assert.equal(state.invalid.value, false)
  await state.save('put', '', state.form)
  assert.deepEqual(calls, [{ method: 'put', url: '/settings/build-agents', params: { page: 1, page_size: 10 },
    data: { expected_version: 4, enabled: true, wait_seconds: 12, heartbeat_seconds: 5, offline_seconds: 10 } }])
  assert.equal(state.dirty.value, false)
  const source = readFileSync(new URL('../src/components/BuildAgentSettings.vue', import.meta.url), 'utf8')
  assert.doesNotMatch(source, /workspace_image|自定义构建工具链|运行镜像/)
})

test('等待连接的构建机确认后直接删除，仅提交目标 ID 与确认时的版本', async t => {
  const { state, node, calls } = settingsFixture(t)
  state.requestRemoval(node)
  assert.equal(state.removal.value.name, 'ci')
  assert.equal(calls.length, 0)
  await state.save('delete', 'other', {})
  assert.equal(calls.length, 0)
  await Promise.all([state.save('delete', 'a', {}), state.save('delete', 'a', {})])
  assert.deepEqual(calls, [{ method: 'delete', url: '/settings/build-agents/a', params: { page: 1, page_size: 10 }, data: { expected_version: 4 } }])
  assert.equal(state.removal.value, undefined)
  assert.deepEqual(state.state.value.nodes, [])
})

test('删除确认期间复核任务、版本与授权，不能覆盖未保存配置', async t => {
  const { state, props, node, calls } = settingsFixture(t)
  state.form.wait_seconds++
  state.requestRemoval(node)
  assert.equal(state.removal.value, undefined)
  state.form.wait_seconds--
  state.requestRemoval(node)
  node.active = 1
  assert.match(state.removalBlocked.value, /任务/)
  await state.save('delete', 'a', {})
  node.active = 0
  state.state.value.version++
  assert.match(state.removalBlocked.value, /变更/)
  await state.save('delete', 'a', {})
  props.editable = false
  assert.equal(state.removal.value, undefined)
  state.requestRemoval(node)
  await state.save('delete', 'a', {})
  assert.equal(calls.length, 0)
})

function connect({ success = true, publicOnly = false, pending = false } = {}) {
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
  const events = []
  let creates = 0
  const props = vue.reactive({
    network: access.network, access: pending ? undefined : access,
    saving: false, disabled: false,
    create: async () => { creates++; props.access = access },
  })
  const state = exports.default.setup(props, { expose() {}, emit: (...args) => events.push(args) })
  return { state, copied, nodes, notices, token, props, events, creates: () => creates }
}

test('接入命令仅启动交互流程，令牌单独复制且用完清除', async () => {
  const { state, copied, nodes, notices, token } = connect()
  assert.equal(state.command.value, './edo.sh agent start')
  state.mode.value = 'compose'
  const command = 'docker compose -f docker-compose.agent.yml pull --policy missing agent docker-builder &&\ndocker compose -f docker-compose.agent.yml run --rm register --if-missing &&\ndocker compose -f docker-compose.agent.yml up -d'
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


test('同一弹窗只显示和复制已签发的令牌，切换启动方式不会切换令牌', async () => {
  for (const publicOnly of [false,true]) {
    const { state, copied, token } = connect({publicOnly})
    assert.equal(state.scope.value, publicOnly ? '公网' : '内网')
    await state.copy('令牌')
    state.mode.value = 'compose'
    await state.copy('令牌')
    assert.deepEqual(copied, [token, token])
  }
})

test('创建时一次签发并复制，复制失败留在原处重试且不能更换已签发的范围', async () => {
  const { state, props, events, copied, token, notices, nodes, creates } = connect({pending:true, success:false})
  props.disabled = true
  await state.createAndCopy()
  assert.equal(creates(), 0)
  props.disabled = false
  props.saving = true
  await state.createAndCopy()
  state.chooseNetwork('public')
  assert.deepEqual(events, [])
  props.saving = false
  state.chooseNetwork('private')
  await state.createAndCopy()
  state.chooseNetwork('public')
  props.disabled = true
  await state.createAndCopy()
  assert.deepEqual(events, [['update:network','private']])
  assert.equal(creates(), 1)
  assert.deepEqual(copied, [token,token])
  assert.equal(nodes.size, 0)
  assert.ok(notices.every(text => text.includes('复制失败')))
})

test('令牌类型和一次性令牌在添加表单同一个弹窗，编辑不签发', () => {
  const source = name => readFileSync(new URL('../src/components/'+name+'.vue', import.meta.url),'utf8')
  const editor = source('BuildAgentSettings')
  const connect = source('BuildAgentConnect')
  assert.match(editor, /<a-modal\b[^]*?<BuildAgentConnect v-if="editing && !node.id"[^]*?<\/a-modal>/)
  assert.doesNotMatch(connect, /<a-modal|下一步/)
  assert.match(connect, /aria-label="令牌类型"[^]*?<a-input-password[^]*?创建并复制令牌/)
})

test('表单和接入步骤不再展示或自动填入控制面地址', () => {
  const source = name => readFileSync(new URL('../src/components/'+name+'.vue', import.meta.url),'utf8')
  assert.doesNotMatch(source('BuildAgentSettings'), /endpoints|控制面内网地址|控制面公网地址|window.location/)
  assert.match(source('BuildAgentConnect'), /在终端输入控制面.*地址，再粘贴/)
  assert.doesNotMatch(source('BuildAgentConnect'), /selected.url|access.url|host.docker.internal/)
})
