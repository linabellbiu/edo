import assert from 'node:assert/strict'
import { test } from 'node:test'
import { readFileSync } from 'node:fs'
import { parse } from '@vue/compiler-sfc'
import * as vue from 'vue'
import { loadFrontend } from './acceptanceHarness.mjs'

const flush = () => new Promise(resolve => setImmediate(resolve))
const run = (id, changes = {}) => ({ id, application_id: 'app', workflow_id: 'flow', status: 'succeeded', ref: 'refs/tags/v1', trigger: 'poll_tag', created_at: '2026-11-13T01:00:00Z', ...changes })
function harness(readable = true, initialHistory = false) {
  const requests = [], mounts = [], unmounts = [], listeners = new Map(), timers = new Map()
  const doc = { hidden: false, addEventListener: (name, fn) => listeners.set(name, fn), removeEventListener: name => listeners.delete(name) }
  const props = vue.reactive({ applicationId: 'app', workflowId: 'flow', scopeKey: 'project-a', initialHistory })
  const auth = vue.reactive({ readable, authorizationState: 'ready', canAny() { return this.readable } })
  let subscriber, unsubscribed = 0, id = 0
  const component = loadFrontend('../src/components/ApplicationWorkflowRuns.vue', {
    'vue-i18n': { useI18n: () => ({ t: key => key }) },
    vue: { ...vue, onMounted: fn => mounts.push(fn), onBeforeUnmount: fn => unmounts.push(fn) },
    '@/stores/auth': { useAuthStore: () => auth },
    '@/api/client': { __esModule: true, default: { get: (path, options) => new Promise((resolve, reject) => requests.push({ path, options, resolve, reject })) } },
    '@/api/resources': { apiErrorMessage: error => error.message },
    '@/utils/deliveryEvents': { subscribeDeliveryEvents: value => { subscriber = value; value.initial?.(); return () => { unsubscribed++ } } },
  }, { document: doc, setTimeout: fn => { timers.set(++id, fn); return id }, clearTimeout: id => timers.delete(id), setInterval: () => ++id, clearInterval() {} }).default
  const scope = vue.effectScope()
  const state = scope.run(() => component.setup(props, { expose() {}, emit() {} }))
  mounts.forEach(fn => fn())
  const resolve = (offset, records = [], total = records.length) => requests[offset].resolve({ data: { pipeline_runs: records, total } })
  return { state, props, auth, requests, resolve, doc, listeners, timers, get subscriber() { return subscriber }, get unsubscribed() { return unsubscribed }, stop() { unmounts.forEach(fn => fn()); scope.stop() } }
}

test('当前默认直接显示，仅展开时按流水线读取最近 10 条历史记录，关闭不隐藏当前', async () => {
  const h = harness()
  assert.equal(h.state.historyExpanded.value, false)
  assert.equal(h.requests.length, 1)
  assert.deepEqual(h.requests[0].options.params, { application_id: 'app', workflow_id: 'flow', order: 'desc', status_group: 'active', limit: 200 })
  const active = run('current', { status: 'running', created_at: '2026-11-01T00:00:00Z' })
  h.resolve(0, [active, active, run('wrong', { workflow_id: 'another', status: 'running' })]); await flush()
  assert.deepEqual(h.state.active.value.map(item => item.id), ['current'])
  h.state.toggleHistory({}); await vue.nextTick()
  assert.equal(h.requests.length, 2)
  assert.deepEqual(h.requests[1].options.params, { application_id: 'app', workflow_id: 'flow', status_group: 'finished', page: 1, page_size: 10, order: 'desc' })
  h.resolve(1, [...Array.from({ length: 55 }, (_, i) => run(`history-${i}`)), run('other', { workflow_id: 'another' })]); await flush()
  assert.equal(h.state.history.value.length, 10)
  assert.equal(h.state.hasMore.value, true)
  assert.equal(h.state.historyLoading.value, false)
  h.state.historyExpanded.value = false; await vue.nextTick()
  assert.deepEqual(h.state.active.value.map(item => item.id), ['current'])
  assert.equal(h.state.history.value.length, 0)
  assert.equal(h.requests.length, 2)
  h.stop()
})

const pageRows = (start, count = 10, workflow_id = 'flow') => Array.from({ length: count }, (_, index) => run(String(start-index), { workflow_id }))
const scrollBottom = state => state.onHistoryScroll({ currentTarget: { scrollHeight: 900, clientHeight: 300, scrollTop: 600 } })

test('同一应用的两条流水线可同时展开，各自翻页、收起和取消请求', async () => {
  const first = harness(), second = harness()
  second.props.workflowId = 'other'
  await vue.nextTick()
  assert.deepEqual(first.subscriber.scope(), {pipeline_runs:['workflow:flow']})
  assert.deepEqual(second.subscriber.scope(), {pipeline_runs:['workflow:other']})
  first.state.toggleHistory({}); second.state.toggleHistory({}); await vue.nextTick()
  first.resolve(1, pageRows(23), 23); second.resolve(2, pageRows(14, 10, 'other'), 14); await flush()
  first.state.onHistoryScroll({ currentTarget: { scrollHeight: 900, clientHeight: 300, scrollTop: 10 } })
  assert.equal(first.requests.length, 2)
  scrollBottom(first.state); scrollBottom(first.state)
  assert.equal(first.requests.length, 3)
  assert.equal(second.requests.length, 3)
  assert.deepEqual(first.requests[2].options.params, { application_id: 'app', workflow_id: 'flow', order: 'desc', status_group: 'finished', page: 2, page_size: 10 })
  scrollBottom(second.state)
  assert.equal(second.requests[3].options.params.workflow_id, 'other')
  first.state.toggleHistory({}); await vue.nextTick()
  assert.equal(first.requests[2].options.signal.aborted, true)
  assert.equal(second.requests[3].options.signal.aborted, false)
  first.resolve(2, pageRows(13), 23); second.resolve(3, pageRows(4, 4, 'other'), 14); await flush()
  assert.deepEqual(first.state.history.value, [])
  assert.deepEqual(second.state.history.value.map(item => item.id), pageRows(14, 14).map(item => item.id))
  assert.equal(second.state.hasMore.value, false)
  scrollBottom(second.state)
  assert.equal(second.requests.length, 4)
  first.state.toggleHistory({}); await vue.nextTick()
  assert.equal(first.requests[3].options.params.page, 1)
  first.stop(); second.stop()
})

test('滚动翻页失败时保留已加载记录，重试同页，可继续加载超过 50 条的历史', async () => {
  const h = harness()
  h.state.toggleHistory({}); await vue.nextTick()
  h.resolve(1, pageRows(53), 53); await flush()
  scrollBottom(h.state)
  h.requests[2].reject(new Error('历史读取失败')); await flush()
  assert.equal(h.state.history.value.length, 10)
  assert.equal(h.state.historyError.value, '历史读取失败')
  scrollBottom(h.state)
  assert.equal(h.requests.length, 3)
  const retry = h.state.load('finished', h.state.failedPage)
  assert.equal(h.requests[3].options.params.page, 2)
  h.resolve(3, pageRows(43), 53); await retry
  assert.equal(h.state.historyError.value, '')
  for (let page = 3; page <= 6; page++) {
    scrollBottom(h.state)
    assert.equal(h.requests.at(-1).options.params.page, page)
    h.resolve(page + 1, pageRows(63 - page * 10, page === 6 ? 3 : 10), 53); await flush()
  }
  assert.deepEqual(h.state.history.value.map(item => item.id), pageRows(53, 53).map(item => item.id))
  assert.equal(h.state.hasMore.value, false)
  h.stop()
})

test('翻页期间的实时更新不取消翻页，分页边界移动时去重并保留已加载记录', async () => {
  const h = harness()
  h.state.toggleHistory({}); await vue.nextTick()
  h.resolve(1, pageRows(23), 23); await flush()
  scrollBottom(h.state)
  h.state.refresh()
  assert.equal(h.requests[2].options.signal.aborted, false)
  h.resolve(3)
  h.resolve(2, pageRows(14), 24); await flush()
  assert.equal(h.requests[4].options.params.page, 1)
  h.resolve(4, pageRows(24), 24); await flush()
  assert.deepEqual(h.state.history.value.map(item => item.id), pageRows(24, 20).map(item => item.id))
  h.state.refresh()
  scrollBottom(h.state)
  h.resolve(5); h.resolve(6, pageRows(25), 25); await flush()
  assert.equal(h.requests[7].options.params.page, 3)
  h.resolve(7, pageRows(5, 5), 25); await flush()
  assert.deepEqual(h.state.history.value.map(item => item.id), pageRows(25, 25).map(item => item.id))
  assert.equal(h.state.hasMore.value, false)
  h.stop()
})

test('历史为空时触底不再请求，刷新后可看到新完成的流水线', async () => {
  const h = harness()
  h.state.toggleHistory({}); await vue.nextTick()
  h.resolve(1); await flush()
  scrollBottom(h.state)
  assert.equal(h.requests.length, 2)
  h.state.refresh()
  h.resolve(2); h.resolve(3, [run('finished')]); await flush()
  assert.deepEqual(h.state.history.value.map(item => item.id), ['finished'])
  h.stop()
})

test('切换范围或撤权时收起历史并取消旧读取，不自动打开新范围历史', async () => {
  for (const revoke of [false, true]) {
    const h = harness()
    h.resolve(0); await flush()
    h.state.toggleHistory({}); await vue.nextTick()
    if (revoke) h.auth.readable = false
    else { h.props.workflowId = 'other-flow'; h.props.scopeKey = 'project-b' }
    await vue.nextTick()
    assert.equal(h.state.historyExpanded.value, false)
    assert.equal(h.requests[1].options.signal.aborted, true)
    assert.equal(h.requests.slice(2).some(request => request.options.params.status_group === 'finished'), false)
    h.resolve(1, [run('old-history')]); await flush()
    assert.deepEqual(h.state.history.value, [])
    if (!revoke) { h.resolve(2, [run('new-active', { status: 'running', workflow_id: 'other-flow' })]); await flush() }
    assert.equal(h.state.active.value.length, revoke ? 0 : 1)
    h.stop()
  }
})

test('键盘收起历史后恢复入口焦点，快速重开、切换范围或撤权后不抢焦点', async () => {
  const h = harness()
  let focused = 0
  const click = { currentTarget: { isConnected: true, focus(options) { assert.equal(options.preventScroll, true); focused++ } } }
  h.state.toggleHistory(click); await vue.nextTick()
  await h.state.collapseHistory()
  assert.equal(focused, 1)
  h.state.toggleHistory(click); await vue.nextTick()
  const closing = h.state.collapseHistory()
  h.state.toggleHistory(click)
  await closing
  assert.equal(focused, 1)
  const changing = h.state.collapseHistory()
  h.props.workflowId = 'another'
  await changing
  assert.equal(focused, 1)
  h.auth.readable = false; await vue.nextTick()
  h.state.toggleHistory(click)
  assert.equal(h.state.historyExpanded.value, false)
  assert.equal(focused, 1)
  h.stop()
})

test('历史收起时新执行自动出现，完成后移入历史且不重复', async () => {
  const h = harness()
  h.resolve(0); await flush()
  h.subscriber.event({ type: 'changed', resources: ['pipeline_runs'] })
  h.timers.values().next().value()
  h.resolve(1, [run('new', { status: 'running' })]); await flush()
  assert.deepEqual(h.state.active.value.map(item => item.id), ['new'])
  assert.equal(h.state.historyExpanded.value, false)
  h.state.toggleHistory({}); await vue.nextTick()
  h.state.refresh()
  h.resolve(4, [run('new')]); await flush()
  assert.deepEqual(h.state.active.value, [], '历史先返回时立即移出当前区域')
  h.resolve(3, [run('new', { status: 'running' })]); await flush()
  assert.deepEqual(h.state.active.value, [], '迟到的当前列表不重复显示已结束的执行')
  assert.deepEqual(h.state.history.value.map(item => item.id), ['new'])
  h.stop()
})

test('收起历史仅取消历史读取，迟到历史不能隐藏或改写当前进度', async () => {
  const h = harness(), active = run('current', { status: 'running' })
  h.state.toggleHistory({}); await vue.nextTick()
  h.state.historyExpanded.value = false; await vue.nextTick()
  assert.equal(h.requests[0].options.signal.aborted, false)
  assert.equal(h.requests[1].options.signal.aborted, true)
  h.resolve(1, [run('current')]); h.resolve(0, [active]); await flush()
  assert.deepEqual(h.state.active.value.map(item => item.id), ['current'])
  assert.deepEqual(h.state.history.value, [])
  assert.equal(h.unsubscribed, 0, '关闭历史保留当前订阅')
  h.stop()
})

test('切换流水线、项目和权限后取消旧读取，迟到响应不能串入新范围', async () => {
  const h = harness()
  h.props.workflowId = 'other-flow'; h.props.scopeKey = 'project-b'
  await vue.nextTick()
  assert.equal(h.requests[0].options.signal.aborted, true)
  h.resolve(0, [run('old', { status: 'running' })])
  h.resolve(1, [run('new', { workflow_id: 'other-flow', status: 'running' }), run('wrong-app', { application_id: 'another', workflow_id: 'other-flow', status: 'running' })])
  await flush()
  assert.deepEqual(h.state.active.value.map(item => item.id), ['new'])
  const pending = h.state.load('active')
  h.auth.readable = false
  await vue.nextTick()
  assert.equal(h.requests[2].options.signal.aborted, true)
  h.resolve(2, [run('late', { workflow_id: 'other-flow', status: 'running' })])
  await pending
  assert.deepEqual(h.state.active.value, [])
  assert.equal(h.state.allowed.value, false)
  assert.ok(h.unsubscribed > 0)
  h.stop()
})

test('历史失败不阻断当前同步，当前读取失败保留数据并明确提示', async () => {
  const h = harness()
  h.state.toggleHistory({}); await vue.nextTick()
  h.resolve(0, [run('saved', { status: 'running' })]); await flush()
  assert.equal(h.state.loading.value, false)
  assert.equal(h.state.historyLoading.value, true)
  h.requests[1].reject(new Error('读取历史执行失败')); await flush()
  assert.deepEqual(h.state.active.value.map(item => item.id), ['saved'])
  assert.equal(h.state.historyError.value, '读取历史执行失败')
  assert.equal(h.state.error.value, '')
  h.state.refresh()
  h.requests[2].reject(new Error('读取执行记录失败')); h.resolve(3, [run('history')]); await flush()
  assert.deepEqual(h.state.active.value.map(item => item.id), ['saved'])
  assert.deepEqual(h.state.history.value.map(item => item.id), ['history'])
  assert.equal(h.state.error.value, '读取执行记录失败')
  assert.equal(h.state.historyError.value, '')
  const retry = h.state.load('active'); h.resolve(4); await retry
  assert.equal(h.state.error.value, '')
  assert.ok(h.requests.every(request => request.path === '/pipeline-runs'))
  h.stop()
})

test('详情保留历史手动运行的原始快照，返回恢复焦点，撤权清除详情', async () => {
  const h = harness()
  h.state.toggleHistory({}); await vue.nextTick()
  const first = run('first', {
    trigger: 'manual', commit_sha: 'a'.repeat(40),
    execution_graph: { schema_version: 1, source: { id: 'source', type: 'trigger', name: '触发' }, stages: [
      { id: 'build', name: '构建', tasks: [{ id: 'image', type: 'build', name: '镜像' }], timing: { state: 'skipped', running: false, duration_ms: null } },
      { id: 'deploy', name: '部署', tasks: [{ id: 'deploy-app', type: 'deploy', name: '部署应用' }], timing: { state: 'succeeded', running: false, duration_ms: 500 } },
    ] },
  })
  const second = run('second', { status: 'failed', message: '部署失败' })
  h.resolve(1, [first, second]); await flush()
  let focused = false
  const click = { currentTarget: { isConnected: true, focus() { focused = true } } }
  await h.state.openDetails(run('other'), click)
  assert.equal(h.state.selectedRun.value, undefined)
  await h.state.openDetails(second, click)
  assert.equal(h.state.selectedRun.value.id, 'second')
  assert.equal(h.requests.length, 2, '拓扑复用运行快照')
  await h.state.backToHistory()
  assert.equal(h.state.selectedRun.value, undefined)
  assert.equal(focused, true)
  assert.deepEqual(h.state.history.value.map(item => item.id), ['first', 'second'])
  await h.state.openDetails(run('first'), click)
  assert.deepEqual(h.state.selectedRun.value, first)
  assert.deepEqual(h.requests.map(request => request.path), ['/pipeline-runs', '/pipeline-runs'])
  h.auth.readable = false
  await vue.nextTick()
  assert.equal(h.state.selectedRun.value, undefined)
  assert.equal(h.state.historyExpanded.value, false)
  assert.equal(h.state.history.value.length, 0)
  h.stop()
})

test('运行事件合并刷新，页面隐藏和关闭时取消请求，无权限不读取', async () => {
  const denied = harness(false)
  assert.equal(denied.requests.length, 0); assert.equal(denied.subscriber, undefined); denied.stop()
  const h = harness()
  h.resolve(0); await flush()
  h.subscriber.event({ type: 'changed', resources: ['application_sync'] })
  assert.equal(h.timers.size, 0)
  for (let i = 0; i < 3; i++) h.subscriber.event({ type: 'changed', resources: ['pipeline_runs'] })
  assert.equal(h.timers.size, 1)
  h.timers.values().next().value()
  assert.equal(h.requests.length, 2)
  h.doc.hidden = true; h.listeners.get('visibilitychange')()
  assert.equal(h.requests[1].options.signal.aborted, true)
  h.doc.hidden = false; h.listeners.get('visibilitychange')()
  assert.equal(h.requests.length, 3)
  h.stop()
  assert.equal(h.requests[2].options.signal.aborted, true)
  assert.equal(h.listeners.size, 0)
})

test('流水线运行事件只更新对应应用与流水线，慢请求完成后合并补读', async () => {
  const h = harness()
  const notify = (application_id, workflow_id) => h.subscriber.event({
    type: 'changed', resources: ['pipeline_runs'],
    changes: [{ resource: 'pipeline_runs', id: 'run', application_id, workflow_id }],
  })
  notify('other', 'flow')
  notify('app', 'other')
  assert.equal(h.timers.size, 0)
  notify('app', 'flow')
  notify('app', 'flow')
  assert.equal(h.timers.size, 1)
  h.timers.values().next().value()
  assert.equal(h.requests.length, 1)
  assert.equal(h.requests[0].options.signal.aborted, false)
  h.resolve(0); await flush()
  assert.equal(h.requests.length, 2)
  h.props.pauseEvents = true; await vue.nextTick()
  assert.equal(h.unsubscribed, 1)
  h.stop()
})

test('应用关联流水线自动展示当前执行，操作列箭头在当前行展开历史，详情单独打开', () => {
  const source = readFileSync(new URL('../src/views/DevOpsView.vue', import.meta.url), 'utf8'), elements = []
  function walk(node) { if (node.type === 1) elements.push(node); for (const child of node.children || []) walk(child) }
  walk(parse(source).descriptor.template.ast)
  const table = elements.find(node => node.tag === 'a-table' && node.props.some(prop => prop.name === 'class' && prop.value?.content === 'apps-workflow-table'))
  const prop = name => table.props.find(prop => prop.type === 7 && prop.arg?.content === name)?.exp?.content
  assert.equal(prop('show-expand-column'), 'false')
  assert.equal(prop('data-source'), 'drawerWorkflows')
  assert.equal(prop('expanded-row-keys'), 'drawerWorkflows.map(item=>item.workflow.id)')
  const expanded = table.children.find(node => node.type === 1 && node.props.some(prop => prop.name === 'slot' && prop.arg?.content === 'expandedRowRender'))
  assert.equal(expanded.children[0].tag, 'ApplicationWorkflowRuns')
  assert.equal(expanded.children[0].props.some(prop => prop.name === 'if'), false)
  const actions = elements.find(node => node.tag === 'ResourceRowActions' && node.props.some(prop => prop.exp?.content === "workflowColumn.key==='actions'"))
  const toggle = actions.children.find(node => node.tag === 'a-button' && node.props.some(prop => prop.arg?.content === 'aria-expanded'))
  assert.ok(toggle.children.some(child => child.tag === 'ChevronDown'))
  assert.match(toggle.loc.source, /workflowRunPanels.get\(item.workflow.id\)\?\.toggleHistory/)
  assert.match(toggle.loc.source, /aria-controls/)
  const runs = readFileSync(new URL('../src/components/ApplicationWorkflowRuns.vue', import.meta.url), 'utf8')
  assert.doesNotMatch(runs, /当前没有正在执行的流水线/)
  assert.match(runs, /@scroll.passive="onHistoryScroll"/)
  assert.match(runs, /<a-drawer :open="!!selectedRun"/)
  assert.ok(runs.indexOf('v-for="run in history"') < runs.indexOf('<a-drawer'))
})

test('进度从触发开始，按快照合并并行任务，保留未知与失败，不用总状态补造阶段成功', () => {
  const component = loadFrontend('../src/components/PipelineRunStages.vue', {
    vue, 'vue-i18n': { useI18n: () => ({ t: key => key, locale: vue.ref('zh-CN') }) },
    '@/utils/pipelineRunProgress': loadFrontend('../src/utils/pipelineRunProgress.ts'),
    '@/utils/pipelineStageTiming': loadFrontend('../src/utils/pipelineStageTiming.ts'),
  }).default
  const record = vue.reactive(run('latest', { status: 'running', current_node_id: 'a', execution_graph: { source: { id: 'event', type: 'trigger' }, stages: [
    { id: 'build', name: '构建', tasks: [{ id: 'a', name: 'api' }, { id: 'b', name: 'web' }], timing: { state: 'running', running: true, duration_ms: 1000 } },
    { id: 'deploy', name: '发布', tasks: [{ id: 'c', name: '主机' }] },
  ] } }))
  const { rows } = component.setup({ run: record }, { expose() {} })
  assert.deepEqual(rows.value.map(step => step.key), ['trigger', 'stage:build', 'stage:deploy'])
  assert.equal(rows.value[0].caption, 'pipelineRunGraph.origin.tag')
  assert.equal(rows.value[1].live, true)
  assert.equal(rows.value[2].label, '状态未知')
  record.status = 'failed'
  assert.equal(rows.value[1].live, false)
  assert.equal(rows.value[1].label, '状态未知')
  record.execution_graph.stages[0].timing = { state: 'failed', running: false, duration_ms: 1500 }
  assert.equal(rows.value[1].label, '失败')
  assert.equal(rows.value[0].state, 'triggered')
  record.current_node_id = 'event'
  assert.equal(rows.value[0].state, 'failed')
  record.execution_graph = undefined
  assert.deepEqual(rows.value.map(step => step.key), ['trigger'])
  record.trigger = ''
  assert.deepEqual(rows.value, [])
})

test('从最近运行打开时只展开有权限的指定流水线，切换身份后不重开历史', async () => {
  const h = harness(true, true)
  await vue.nextTick()
  assert.equal(h.state.historyExpanded.value, true)
  assert.deepEqual(h.requests.map(r => r.options.params.status_group), ['active', 'finished'])
  assert.equal(h.requests[1].options.params.workflow_id, 'flow')
  h.props.scopeKey = 'another'
  await vue.nextTick()
  assert.equal(h.state.historyExpanded.value, false)
  assert.equal(h.requests[1].options.signal.aborted, true)
  h.stop()
  const denied = harness(false, true)
  await vue.nextTick()
  assert.equal(denied.state.historyExpanded.value, false)
  assert.equal(denied.requests.length, 0)
  denied.stop()
})
