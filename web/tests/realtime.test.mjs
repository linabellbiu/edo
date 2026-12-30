import * as pagination from '../src/utils/pagination.ts'
import {runFilterModule} from './pipelineRunTestHarness.mjs'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { parse, compileScript } from '@vue/compiler-sfc'
import ts from 'typescript'
import * as vue from 'vue'

function loadSource(path, modules = {}, globals = {}) {
  const storage = new Map()
  globals = {localStorage: {getItem: key => storage.get(key) ?? null, setItem: (key, value) => storage.set(key, String(value)), removeItem: key => storage.delete(key)}, ...globals}
  const source = readFileSync(new URL(path, import.meta.url), 'utf8')
  const code = path.endsWith('.vue') ? compileScript(parse(source).descriptor, {id: 'realtime-test'}).content : source
  const compiled = ts.transpileModule(code, {compilerOptions: {module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022}}).outputText
  const module = {exports: {}}
  new Function('require', 'module', 'exports', ...Object.keys(globals), compiled)(name => modules[name] || (name === 'vue' ? vue : name === '@/utils/pipelineRunFilters' ? runFilterModule : {}), module, module.exports, ...Object.values(globals))
  return module.exports
}

function socketHarness() {
  const sockets = [], timers = new Map(), states = [], events = []
  let nextTimer = 0, denied = 0
  class FakeSocket {
    static CONNECTING = 0; static OPEN = 1; static CLOSED = 3
    readyState = 0
    constructor(url, protocol) { this.url = url; this.protocol = protocol; sockets.push(this) }
    open() { this.readyState = 1; this.onopen?.() }
    message(data) { this.onmessage?.({data: JSON.stringify(data)}) }
    close(code) { this.readyState = 3; this.closeCode = code; this.onclose?.({code}) }
  }
  const globals = {
    localStorage: {getItem: () => 'project-test'},
    WebSocket: FakeSocket, location: {host: 'localhost:5173', protocol: 'http:'},
    setTimeout: (callback, delay) => { timers.set(++nextTimer, {callback, delay}); return nextTimer },
    clearTimeout: id => timers.delete(id),
  }
  const socketUrl = loadSource('../src/utils/socketUrl.ts', {}, globals)
  const socketModule = loadSource('../src/utils/liveSocket.ts', { './socketUrl': socketUrl }, globals)
  const stop = socketModule.openLiveSocket({path: '/api/v1/events/ws', protocol: 'edo-state-v1', onState: value => states.push(value), onEvent: value => { events.push(value); return value.type !== 'complete' }, onDenied: () => denied++})
  assert.equal(new URL(sockets[0].url).searchParams.get('project_id'),'project-test')
  function fireTimer(match) {
    const entry = [...timers].find(([, timer]) => match(timer.delay))
    assert.ok(entry, '没有找到预期定时器')
    timers.delete(entry[0]); entry[1].callback()
  }
  return {sockets, timers, states, events, stop, fireTimer, socketModule, denied: () => denied}
}

test('异常断线退避重连；完成消息同步阻止重连', () => {
  const h = socketHarness()
  h.sockets[0].open(); h.sockets[0].close(1006)
  h.fireTimer(delay => delay >= 1000 && delay < 1500)
  assert.equal(h.sockets.length, 2)
  h.sockets[1].open(); h.sockets[1].close(1006)
  h.fireTimer(delay => delay >= 2000 && delay < 2500)
  h.sockets[2].open(); h.sockets[2].message({type: 'complete'})
  assert.equal(h.sockets[2].closeCode, 1000)
  assert.equal(h.timers.size, 0)
})

test('心跳超时触发恢复；权限失效停止重连', () => {
  const h = socketHarness()
  h.sockets[0].open()
  h.fireTimer(delay => delay === 45_000)
  assert.equal(h.sockets[0].closeCode, 1000)
  h.fireTimer(delay => delay < 2000)
  h.sockets[1].open(); h.sockets[1].close(1008)
  assert.equal(h.denied(), 1)
  assert.equal(h.timers.size, 0)
})

test('基础设施1013保留重连，与确认会话失效1008不同', () => {
  const h = socketHarness()
  h.sockets[0].open(); h.sockets[0].close(1013)
  assert.equal(h.denied(), 0)
  assert.equal(h.states.at(-1), 'disconnected')
  h.fireTimer(delay => delay >= 1000 && delay < 1500)
  assert.equal(h.sockets.length, 2)
  h.sockets[1].open(); h.sockets[1].message({type: 'heartbeat'})
  assert.equal(h.states.at(-1), 'connected')
  h.stop()
  assert.equal(h.timers.size, 0)
})

test('握手中离开页面不会创建重连，握手完成后关闭旧连接', () => {
  const h = socketHarness()
  h.stop(); h.sockets[0].open()
  assert.equal(h.sockets[0].closeCode, 1000)
  assert.equal(h.timers.size, 0)
  assert.deepEqual(h.states, ['connecting', 'stopped'])
})

test('超时及离开后未完成的握手会被回收', () => {
  const timedOut = socketHarness()
  timedOut.fireTimer(delay => delay === 10_000)
  assert.equal(timedOut.sockets[0].readyState, 3)
  timedOut.fireTimer(delay => delay < 2000)
  assert.equal(timedOut.sockets.length, 2)
  timedOut.stop()
  timedOut.fireTimer(delay => delay === 5000)
  assert.equal(timedOut.sockets[1].readyState, 3)
  assert.equal(timedOut.timers.size, 0)
})

test('多个页面订阅者只建立一个共享状态连接', async () => {
  let options, connects = 0, closes = 0
  const shared = loadSource('../src/utils/deliveryEvents.ts', {'./liveSocket': {openLiveSocket: value => { connects++; options = value; return () => closes++ }}})
  const firstEvents = [], secondEvents = []
  const first = shared.subscribeDeliveryEvents({scope:()=>({summary:['health']}), state() {}, event: value => firstEvents.push(value)})
  const second = shared.subscribeDeliveryEvents({scope:()=>({summary:['health']}), state() {}, event: value => secondEvents.push(value)})
  assert.equal(connects, 1)
  options.onOpen(()=>{})
  options.onEvent({type: 'resync'})
  await Promise.resolve()
  options.onEvent({type:'subscribed',revision:1})
  assert.equal(firstEvents.length, 1); assert.equal(secondEvents.length, 1)
  first(); assert.equal(closes, 0)
  second(); assert.equal(closes, 1)
})

function logDrawerHarness() {
  const pending = [], connections = [], document = new EventTarget()
  const visible = value => { document.hidden = !value; document.dispatchEvent(new Event('visibilitychange')) }
  let unmount
  const modules = {
    'ant-design-vue': {theme: {useToken: () => ({token: vue.ref({zIndexPopupBase: 1000})})}},
    vue: {...vue, watch() {}, onBeforeUnmount: fn => { unmount = fn }},
    '@/api/client': {default: {get: (path, options) => new Promise(resolve => pending.push({path, options, resolve}))}},
    '@/utils/liveSocket': {openLiveSocket: options => { const entry = {options, stopped: false}; connections.push(entry); return () => { entry.stopped = true } }},
  }
  const component = loadSource('../src/components/PipelineLogDrawer.vue', modules, {document}).default
  const props = {open: true, runID: 'first-run', initialStatus: 'running'}
  return {state: component.setup(props, {expose() {}}), props, pending, connections, visible, unmount: () => unmount()}
}

test('停止流水线需要确认；请求期间防重复，使用确认时的运行 ID 并回填真实状态', async () => {
  let confirmation, resolveRequest, canExecute = true
  const requests = []
  const modules = {
    vue: {...vue, onMounted() {}, onBeforeUnmount() {}, watch() {}},
    '@/composables/usePageSizePreference': { usePageSizePreference() {} },
    '@/utils/pagination': pagination,
    'vue-router': {useRoute: () => ({query: {view: 'runs'}}), useRouter: () => ({})},
    'vue-i18n': {useI18n: () => ({t: key => key, locale: vue.ref('zh-CN')})},
    'ant-design-vue': {Modal: {confirm: value => { confirmation = value }}, message: {success() {}, error() {}}},
    '@/stores/auth': {useAuthStore: () => ({canAny: () => canExecute})},
    '@/api/client': {default: {post: path => { requests.push(path); return new Promise(resolve => { resolveRequest = resolve }) }}},
  }
  const component = loadSource('../src/views/DevOpsView.vue', modules, {document: {hidden: true}}).default
  const state = component.setup({section: 'release-plans'}, {expose() {}})
  const first = {id: 'first', status: 'running', stage: 'build'}
  const second = {id: 'second', status: 'running', stage: 'deploy'}
  state.runs.value = [first, second]
  canExecute = false; state.confirmStopRun(first); assert.equal(confirmation, undefined)
  canExecute = true; state.confirmStopRun({...first, status: 'succeeded'}); assert.equal(confirmation, undefined)
  state.confirmStopRun(first); assert.ok(confirmation); assert.equal(requests.length, 0)
  const submitted = confirmation.onOk()
  assert.equal(state.stoppingRunID.value, 'first')
  await confirmation.onOk(); assert.equal(requests.length, 1)
  state.selectedRunID.value = 'second'
  resolveRequest({data: {pipeline_run: {...first, stage: 'stopping'}}})
  await submitted
  assert.deepEqual(requests, ['/pipeline-runs/first/stop'])
  assert.equal(state.runs.value[0].stage, 'stopping')
  assert.equal(state.runs.value[1].stage, 'deploy')
  assert.equal(state.stoppingRunID.value, '')
  assert.equal(state.runStatusLabel('running', 'stopping'), 'pipelineStop.stopping')
})

test('历史日志请求未返回时关闭抽屉，迟到响应不能重建连接或覆盖日志', async () => {
  const h = logDrawerHarness()
  const connect = h.state.connect()
  h.unmount()
  assert.equal(h.pending[0].options.signal.aborted, true)
  h.pending[0].resolve({data: {logs: [{id: 1, message: '过期日志'}], next_after_id: 1}})
  await connect
  assert.equal(h.connections.length, 0)
  assert.equal(h.state.logs.value.length, 0)
})

test('快速切换运行丢弃旧响应，重连使用最新游标且去重', async () => {
  const h = logDrawerHarness()
  const old = h.state.connect()
  h.props.runID = 'second-run'
  const current = h.state.connect()
  h.pending[1].resolve({data: {logs: [{id: 8}], next_after_id: 8}})
  await current
  h.pending[0].resolve({data: {logs: [{id: 1}], next_after_id: 1}})
  await old
  assert.equal(h.connections.length, 1)
  const options = h.connections[0].options
  options.onEvent({type: 'logs', logs: [{id: 8}, {id: 9}]})
  assert.match(options.path, /second-run\/logs\/ws\?after_id=9$/)
  assert.deepEqual(h.state.logs.value.map(log => log.id), [8, 9])
  assert.equal(options.onEvent({type: 'complete', status: 'succeeded'}), false)
  assert.equal(h.state.connection.value, 'complete')
})

test('运行列表仅在变更、重新可见和重连后同步，断线等待期间不轮询', async () => {
  let now = 100_000, subscriber
  const timers = new Map(), requests = []
  let id = 0
  const document = {hidden: false}
  const modules = {
    vue: {...vue, onMounted() {}, onBeforeUnmount() {}, watch() {}},
    '@/composables/usePageSizePreference': { usePageSizePreference() {} },
    '@/utils/pagination': pagination,
    'vue-router': {useRoute: () => ({query: {view: 'runs'}}), useRouter: () => ({})},
    'vue-i18n': {useI18n: () => ({t: key => key, locale: vue.ref('zh-CN')})},
    '@/stores/auth': {useAuthStore: () => ({canAny: () => true})},
    '@/api/client': {default: {get: async path => { requests.push(path); return {data: {pipeline_runs: [],total:0}} }}},
    '@/utils/deliveryEvents': {subscribeDeliveryEvents: value => { subscriber = value; return () => {} }},
  }
  const component = loadSource('../src/views/DevOpsView.vue', modules, {
    document, Date: {now: () => now},
    setTimeout: callback => { timers.set(++id, callback); return id }, clearTimeout: id => timers.delete(id),
  }).default
  const state = component.setup({section: 'release-plans'}, {expose() {}})
  const flush = async () => { const callbacks = [...timers.values()]; timers.clear(); for (const callback of callbacks) await callback() }
  state.connectDeliveryEvents(); subscriber.state('connected'); subscriber.event({type: 'resync'})
  await flush()
  assert.equal(requests.length, 1)
  for (let tick = 0; tick < 10; tick++) { now += 5000; state.refreshVisibleState(); await flush() }
  assert.equal(requests.length, 1)
  subscriber.event({type: 'changed', resources: ['application_sync']}); await flush()
  assert.equal(requests.length, 1, '代码轮询不能带动无关流水线列表查询')
  subscriber.event({type: 'changed', resources: ['pipeline_runs']}); await flush()
  assert.equal(requests.length, 2)
  document.hidden = true; subscriber.event({type: 'changed', resources: ['pipeline_runs']}); await flush()
  assert.equal(requests.length, 2)
  document.hidden = false; now += 2000; state.onDeliveryPageVisible(); await flush()
  assert.equal(requests.length, 3)
  subscriber.state('disconnected'); now += 30_000; state.refreshVisibleState(); await flush()
  assert.equal(requests.length, 3)
  subscriber.state('connected'); subscriber.event({type:'resync'}); await flush()
  assert.equal(requests.length, 4)
})

test('变更订阅在握手时首次读取，按对象过滤，隐藏及在途的变更各合并一次', async () => {
  const doc = Object.assign(new EventTarget(), { hidden: false })
  let socket, reads = 0, finish, closed = 0
  const shared = loadSource('../src/utils/deliveryEvents.ts', { './liveSocket': {
    openLiveSocket(options) { socket = options; return () => { closed++ } },
  } }, { document: doc })
  const stop = shared.observeChanges(['domain_certificates'], async () => {
    reads++
    await new Promise(resolve => { finish = resolve })
  }, 'zone-a')
  const changed = id => socket.onEvent({type:'changed', resources:['domain_certificates'], changes:[{resource:'domain_certificates',id}]})
  const complete = async () => { finish(); await new Promise(resolve => setImmediate(resolve)) }
  assert.equal(reads, 0)
  const sent=[]
  socket.onOpen(data=>sent.push(data))
  socket.onEvent({ type:'resync' })
  await Promise.resolve()
  socket.onEvent({type:'subscribed',revision:1})
  assert.equal(reads, 1)
  changed('zone-b')
  socket.onEvent({ type:'heartbeat' })
  await complete()
  assert.equal(reads, 1)
  doc.hidden = true
  doc.dispatchEvent(new Event('visibilitychange'))
  await Promise.resolve()
  assert.deepEqual(sent.at(-1).scope,{})
  changed('zone-a'); changed('zone-a')
  assert.equal(reads, 1)
  doc.hidden = false
  doc.dispatchEvent(new Event('visibilitychange'))
  await Promise.resolve()
  assert.deepEqual(sent.at(-1).scope,{domain_certificates:['zone-a']})
  socket.onEvent({type:'subscribed',revision:3})
  assert.equal(reads, 2)
  changed('zone-a'); changed('zone-a')
  await complete()
  assert.equal(reads, 3)
  await complete()
  socket.onEvent({ type:'resync' })
  assert.equal(reads, 4)
  changed('zone-a')
  stop()
  await complete()
  assert.equal(reads, 4)
  assert.equal(closed, 1)
})

test('主机角色共用页面连接，合并多集群范围并在确认后校准，断线、翻页和卸载不残留订阅', async () => {
  const h = socketHarness()
  h.stop()
  const shared = loadSource('../src/utils/deliveryEvents.ts', {'./liveSocket':h.socketModule},
    {localStorage:{getItem:()=> 'project-test'}})
  const page = [], reads = [], sent = []
  const stopPage = shared.subscribeDeliveryEvents({scope:()=>({hosts:[]}),state(){}, event:event=>page.push(event.type)})
  function watch(id) {
    return shared.subscribeDeliveryEvents({
      scope:()=>({cluster_topology:[id]}), state(){}, initial:()=>reads.push(id),
      event(event) { if (event.type==='resync' || event.changes?.some(change=>change.id===id)) reads.push(id) },
    })
  }
  const stops = ['a','b','c','d'].map(watch)
  async function connect(socket) {
    socket.send = data=>sent.push(JSON.parse(data))
    socket.open()
    socket.message({type:'resync'})
    await Promise.resolve()
  }
  const ack = (socket,revision)=>socket.message({type:'subscribed',revision})
  assert.equal(h.sockets.length,2,'四个订阅共用一个新连接')
  const socket = h.sockets[1]
  await connect(socket)
  assert.deepEqual(sent,[{type:'subscribe',revision:1,scope:{cluster_topology:['a','b','c','d'],hosts:[]}}])
  assert.deepEqual(reads,[])
  ack(socket,1)
  assert.deepEqual(reads.splice(0),['a','b','c','d'])
  socket.message({type:'changed',resources:['cluster_topology'],changes:[{resource:'cluster_topology',id:'d'}]})
  assert.deepEqual(reads.splice(0),['d'])
  stops[0]()
  const stopE=watch('e')
  await Promise.resolve()
  stops[1]()
  await Promise.resolve()
  ack(socket,2)
  assert.deepEqual(reads,[],'过期确认不能完成新订阅')
  assert.deepEqual(sent.at(-1).scope.cluster_topology,['c','d','e'])
  ack(socket,3)
  assert.deepEqual(reads.splice(0),['e'])
  socket.close(1006)
  h.fireTimer(delay=>delay<2000)
  const recovered=h.sockets.at(-1)
  await connect(recovered)
  assert.deepEqual(sent.at(-1),{type:'subscribe',revision:4,scope:{cluster_topology:['c','d','e'],hosts:[]}})
  ack(recovered,4)
  assert.deepEqual(reads.splice(0),['c','d','e'])
  stopE();stops[2]();stops[3]()
  await Promise.resolve()
  assert.deepEqual(sent.at(-1).scope,{hosts:[]})
  assert.equal(recovered.readyState,1)
  assert.deepEqual(page,['resync','resync'])
  stopPage()
  assert.equal(recovered.readyState,3)
})

test('100 个对象同屏只订阅 10 个，详情复用、翻页、清空和迟到消息按各自范围处理', async () => {
  const sent = [], changed = [], details = []
  let socket
  const shared = loadSource('../src/utils/deliveryEvents.ts', {
    './liveSocket': {openLiveSocket(options) { socket = options; return () => options.onState('stopped') }},
  })
  const items = Array.from({length:100},(_,i)=>String(i+100))
  const page = vue.ref(items.slice(0,10))
  const stop = shared.subscribeDeliveryEvents({
    scope:()=>({pipeline_runs:page.value.map(id=>'app:'+id), applications:page.value}),
    state(){}, initial(){}, event:event=>changed.push(event),
  })
  socket.onOpen(data=>sent.push(data))
  const confirm = async () => {
    await vue.nextTick()
    await Promise.resolve()
    socket.onEvent({type:'subscribed',revision:sent.at(-1).revision})
  }
  await confirm()
  assert.deepEqual(sent[0].scope.applications,items.slice(0,10))
  assert.equal(sent[0].scope.pipeline_runs.length,10)
  const detail = shared.subscribeDeliveryEvents({
    scope:()=>({pipeline_runs:['app:103']}), state(){}, initial(){}, event:event=>details.push(event),
  })
  await confirm()
  assert.equal(sent.length,1)
  page.value=items.slice(10,20)
  await confirm()
  assert.deepEqual(sent.at(-1).scope.pipeline_runs,['app:103',...page.value.map(id=>'app:'+id)])
  const changes = ['103','111','199'].map(application_id=>({resource:'pipeline_runs',id:'run-'+application_id,application_id}))
  const signal = {type:'changed',resources:['pipeline_runs'],changes}
  socket.onEvent(signal)
  assert.deepEqual(changed[0].changes, [changes[1]])
  assert.deepEqual(details[0].changes, [changes[0]])
  detail()
  page.value=[]
  await confirm()
  assert.deepEqual(sent.at(-1).scope,{applications:[],pipeline_runs:[]})
  socket.onEvent(signal)
  assert.equal(changed.length,1)
  socket.onEvent({type:'changed',resources:['applications']})
  assert.equal(changed.length,2,'空列表仍能收到新建通知')
  stop()
})

test('流水线日志隐藏时断开，返回沿已读游标接续，结束或撤权后不自行重开', async t => {
  for (const stop of ['complete','denied']) {
    const h = logDrawerHarness()
    t.after(h.unmount)
    const loading = h.state.connect()
    h.pending[0].resolve({data:{logs:[{id:7}],next_after_id:7}})
    await loading
    h.connections[0].options.onEvent({type:'logs',logs:[{id:8}]})
    h.visible(false)
    assert.equal(h.connections[0].stopped,true)
    h.connections[0].options.onEvent({type:'logs',logs:[{id:9}]})
    h.visible(true)
    assert.equal(h.pending.length,1)
    assert.match(h.connections[1].options.path,/after_id=8$/)
    h.connections[1].options.onEvent({type:'logs',logs:[{id:8},{id:9}]})
    assert.deepEqual(h.state.logs.value.map(log=>log.id),[7,8,9])
    if(stop==='denied') h.connections[1].options.onDenied()
    else h.connections[1].options.onEvent({type:'complete'})
    h.visible(false);h.visible(true)
    assert.equal(h.connections.length,2)
  }
})

test('统计、构建机分页和资源变更复用连接，快速换页和后台期间丢弃迟到的旧快照',async t=>{
  const sent=[], pages=[], totals=[], rows=[], document=new EventTarget()
  const page=vue.ref('1:10')
  let socket,opens=0
  const shared=loadSource('../src/utils/deliveryEvents.ts',{
    './liveSocket':{openLiveSocket(options){opens++;socket=options;return ()=>options.onState('stopped')}},
  },{document})
  const sub=(scope,event,snapshot)=>t.after(shared.subscribeDeliveryEvents({scope,initial(){},state(){},event,snapshot}))
  sub(()=>({summary:['hosts']}),event=>totals.push(event))
  sub(()=>({hosts:['visible']}),event=>rows.push(event))
  sub(()=>({build_agents:[page.value]}),()=>{},(_,key,data)=>pages.push([key,data]))
  socket.onOpen(value=>sent.push(value))
  const confirm=async()=>{
    await vue.nextTick();await Promise.resolve()
    socket.onEvent({type:'subscribed',revision:sent.at(-1).revision})
  }
  const push=(id,data)=>socket.onEvent({type:'snapshot',resource:'build_agents',id,data})
  await confirm()
  assert.equal(opens,1)
  assert.deepEqual(sent.at(-1).scope,{build_agents:['1:10'],hosts:['visible'],summary:['hosts']})
  socket.onEvent({type:'changed',summaries:['hosts']})
  assert.equal(rows.length,0)
  assert.equal(totals.length,1)
  push('1:10','first')
  page.value='2:10';page.value='3:10'
  await confirm()
  assert.deepEqual(sent.at(-1).scope.build_agents,['3:10'])
  push('1:10','old');push('3:10','current')
  document.hidden=true;document.dispatchEvent(new Event('visibilitychange'))
  await confirm()
  assert.deepEqual(sent.at(-1).scope,{})
  push('3:10','hidden')
  document.hidden=false;document.dispatchEvent(new Event('visibilitychange'))
  await confirm()
  push('3:10','resume')
  assert.deepEqual(pages,[['1:10','first'],['3:10','current'],['3:10','resume']])
  assert.equal(opens,1)
})

test('已连接时等待订阅确认，首屏渲染超过 250 毫秒也只加载一次，未连上时仍能读取快照', async t => {
  const timers = new Map()
  let socket, sequence = 0
  const api = loadSource('../src/utils/deliveryEvents.ts', {
    './liveSocket': {openLiveSocket(options) { socket = options; return () => {} }},
  }, {
    setTimeout(fn, delay) { timers.set(++sequence, { fn, delay }); return sequence },
    clearTimeout(key) { timers.delete(key) },
  })
  const expire = delay => {
    for (const [id, timer] of [...timers]) if (timer.delay === delay) {
      timers.delete(id)
      timer.fn()
    }
  }
  const reads = []
  const subscribe = id => api.subscribeDeliveryEvents({
    scope: () => ({ applications: [id] }), state() {},
    initial: () => reads.push(id), event: e => reads.push(e.type),
  })
  t.after(subscribe('first'))
  const sent = []
  socket.onOpen(frame => sent.push(frame))
  await Promise.resolve()
  expire(250)
  assert.deepEqual(reads, [])
  socket.onEvent({ type: 'subscribed', revision: sent.at(-1).revision })
  assert.deepEqual(reads, ['first'])
  assert.equal(timers.size, 0)
  const stop = subscribe('second')
  await Promise.resolve()
  expire(250)
  stop()
  expire(1500)
  assert.deepEqual(reads, ['first'])
  t.after(subscribe('slow'))
  await Promise.resolve()
  expire(250)
  expire(1500)
  assert.deepEqual(reads, ['first', 'slow'])
  socket.onEvent({ type: 'subscribed', revision: sent.at(-1).revision })
  assert.deepEqual(reads, ['first', 'slow', 'resync'])
  socket.onState('disconnected')
  t.after(subscribe('offline'))
  expire(250)
  assert.equal(reads.at(-1), 'offline')
})
