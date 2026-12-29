import { test } from 'node:test'
import assert from 'node:assert/strict'
import * as vue from 'vue'
import { loadFrontend } from './acceptanceHarness.mjs'

const context = loadFrontend('../src/components/companion/kitContext.ts')
const { kitZh, kitEn } = loadFrontend('../src/locales/kit.ts')
const id = 'e58c70d6-1e7d-4ab9-899e-eef3d6503716'

test('按页面和视图选择中英文提示，资源上下文只接受白名单 UUID', () => {
  assert.equal(context.pageTip('/release-plans', { view: 'runs' }), 'Runs')
  assert.equal(context.pageTip('/hosts', { view: 'clusters' }), 'Kube')
  for (const page of ['/', '/hosts', '/credentials', '/build-plans', '/repositories', '/release-plans', '/system-monitor', '/settings', '/unknown']) {
    const key = 'tip' + context.pageTip(page, {})
    assert.ok(kitZh[key] && kitEn[key])
  }
  const query = { run: id, token: 'private', application: ['untrusted'], workflow: 'arbitrary text', password: 'do-not-share' }
  assert.equal(context.pageContext('/release-plans', query, '运行记录'), '运行记录 / run=' + id)
  assert.equal(context.pageContext('/credentials', query, '凭据'), '凭据')
  assert.equal(context.pageContext('/pipeline-plans/editor', query, '流水线'), '流水线')
  assert.equal(context.pageContext('/pipeline-plans/editor', { ...query, workflow: id }, '流水线'), '流水线 / workflow=' + id)
  assert.deepEqual(Object.keys(kitZh).sort(), Object.keys(kitEn).sort())
})

test('提示只来自实际失败状态，不复制错误、凭据、查询或资源描述', () => {
  const app = { id, sync_status: 'failed', sync_message: 'private', name: 'untrusted' }
  assert.deepEqual(context.inspectResult('get', '/applications?password=secret', { applications: [app] }), { kind: 'problemApp', id })
  const failed = { ...app, status: 'failed' }
  assert.deepEqual(context.inspectResult('get', '/pipeline-runs/latest-by-workflow', { pipeline_runs: [failed] }), { kind: 'problemRun', id })
  assert.deepEqual(context.inspectResult('get', '/deployments/locations', { deployments: [failed] }), { kind: 'problemDeploy', id })
  assert.deepEqual(context.inspectResult('get', '/health/ready', { status: 'degraded' }), { kind: 'problemHealth', urgent: true })
  assert.equal(context.inspectResult('get', '/applications', { applications: [{ status: 'succeeded' }] }), undefined)
  assert.equal(context.inspectResult('get', '/unknown', { pipeline_runs: [failed] }), undefined)
  assert.equal(context.inspectError('get', '/auth/me', undefined, 503), undefined)
  assert.equal(context.inspectError('get', '/assistant/status', 'ERR_NETWORK'), undefined)
  assert.equal(context.inspectError('get', '/hosts', 'ERR_CANCELED'), undefined)
  assert.equal(context.inspectError('get', '/hosts', undefined, 403), undefined)
  assert.deepEqual(context.inspectError('get', '/hosts', undefined, 503), { kind: 'problemServer', urgent: true })
})

test('监听器只有在同一运行从执行中变为成功时庆祝，关闭后忽略迟到的响应', () => {
  const signals = []
  let receive, removed
  const client = { interceptors: { response: { use(callback) { receive = callback; return 7 }, eject(value) { removed = value } } } }
  const { observeKitSignals } = loadFrontend('../src/components/companion/kitSignals.ts', {
    '@/api/client': { __esModule: true, default: client }, './kitContext': context,
  })
  const stop = observeKitSignals(signal => signals.push(signal))
  function read(status) {
    const response = { config: { url: '/pipeline-runs/' + id, method: 'get' }, data: { pipeline_run: { id, status } } }
    assert.equal(receive(response), response)
  }
  read('succeeded'); read('running'); read('succeeded'); read('succeeded')
  stop(); read('failed')
  assert.equal(removed, 7)
  assert.deepEqual(signals, [{ kind: 'success' }])
})

test('偏好按账号、引导进度按项目隔离，关闭记忆立即删除进度并且不落盘对话', async t => {
  const storage = new Map()
  const localStorage = { getItem: key => storage.get(key), setItem: (key, value) => storage.set(key, value), removeItem: key => storage.delete(key) }
  const { useKitPreferences } = loadFrontend('../src/components/companion/kitPreferences.ts', { vue }, { localStorage })
  const scope = vue.effectScope()
  t.after(() => scope.stop())
  const create = (user, project) => scope.run(() => useKitPreferences(user, project))
  const a = create('one', 'alpha')
  assert.equal(a.prefs.tips, false)
  a.prefs.tips = true
  a.prefs.seasonal = true
  a.memory.pages.push('Applications')
  Object.assign(a.memory, { step: 2, pending: 'Applications' })
  await vue.nextTick()
  assert.equal(create('one', 'alpha').memory.step, 2)
  assert.equal(create('one', 'beta').memory.pages.length, 0)
  assert.equal(create('one', 'beta').prefs.seasonal, true)
  assert.equal(create('one', 'beta').prefs.tips, true)
  assert.equal(create('two', 'alpha').prefs.seasonal, false)
  assert.equal(create('two', 'alpha').memory.pages.length, 0)
  a.prefs.remember = false
  await vue.nextTick()
  a.memory.pages.push('Hosts')
  await vue.nextTick()
  assert.equal(storage.has('edo.kit.progress.one.alpha'), false)
  assert.deepEqual([...storage.keys()], ['edo.kit.options.one'])
  storage.set('edo.kit.options.one', '{"size":"99","tips":"true","content":"private","roam":true,"seasonal":true}')
  const restored = create('one', 'alpha')
  assert.equal('roam' in restored.prefs, false)
  assert.equal(restored.prefs.seasonal, true)
  assert.equal(restored.prefs.size, 'normal')
  assert.equal(restored.prefs.tips, false)
  assert.equal('content' in restored.prefs, false)
})
