import assert from 'node:assert/strict'
import test from 'node:test'
import * as vue from 'vue'
import { componentHarness, loadFrontend } from './acceptanceHarness.mjs'

const metrics = loadFrontend('../src/utils/deliveryOverview.ts')

test('首页成功率不含排队，平均耗时按有起止时间的记录加权，空样本不伪报 0%', () => {
  const totals = metrics.deliveryTotals([
    { total: 300, succeeded: 240, failed: 30, timed: 200, duration_ms: 200000, rollbacks: 2 },
    { total: 100, succeeded: 60, failed: 0, timed: 50, duration_ms: 300000, rollbacks: 1 },
  ])
  assert.equal(totals.total, 400)
  assert.equal(metrics.successRate(totals), '90.9%')
  assert.equal(metrics.meanDuration(totals), '2.0 秒')
  assert.equal(metrics.meanDuration(metrics.deliveryTotals([])), '—')
  assert.equal(metrics.successRate(metrics.deliveryTotals([])), '—')
})

test('监控页按北京时间跳转到失败运行，超过 200 条时保留全量计数', () => {
  const summary = metrics.failureSummary([{ date: '2026-12-12', pipeline: 920, release_plan: 81 }])
  assert.equal(summary.pipelineTotal, 920)
  assert.equal(summary.releasePlanTotal, 81)
  assert.equal(new Date(summary.buckets[0].start).toISOString(), '2026-12-11T16:00:00.000Z')
  assert.equal(new Date(summary.buckets[0].end).toISOString(), '2026-12-12T16:00:00.000Z')
})

test('首页各区块独立加载并按项目和权限隔离，延迟返回不覆盖新项目', async t => {
  const pending = [], mounted = [], unmount = []
  const auth = vue.reactive({ user: { id: 'reader', project_id: 'first', permissions: ['deployment.read'] }, authorizationState: 'ready', authorizationReady: true })
  const modules = {
    vue: { ...vue, onMounted: fn => mounted.push(fn), onBeforeUnmount: fn => unmount.push(fn) },
    '@/api/client': { get: (path, request) => new Promise(resolve => pending.push({ path, ...request, resolve })) },
    '@/stores/auth': { useAuthStore: () => auth },
    '@/api/resources': { apiErrorMessage: () => '读取失败' },
  }
  const { useOverviewData } = loadFrontend('../src/composables/useOverviewData.ts', modules, { window: { setInterval() {}, clearInterval() {} } })
  const scope = vue.effectScope()
  t.after(() => { unmount.forEach(fn => fn()); scope.stop() })
  const active = scope.run(() => useOverviewData('/deployments/overview', () => auth.user.permissions.includes('deployment.read'), () => 30))
  scope.run(() => useOverviewData('/pipeline-runs/overview', () => false))
  mounted.forEach(fn => fn())
  assert.equal(pending.length, 1)
  assert.equal(pending[0].params.days, 30)
  auth.user = { ...auth.user }
  assert.equal(pending.length, 1)
  auth.user.project_id = 'second'
  assert.equal(pending[0].signal.aborted, true)
  pending[1].resolve({ data: 'second' })
  pending[0].resolve({ data: 'old' })
  await vue.nextTick()
  assert.equal(active.data.value, 'second')
  auth.user.permissions = []
  assert.equal(active.data.value, undefined)
  assert.equal(pending.length, 2)
})

test('首页快速发布只允许具备应用及流水线草稿权限的用户进入', async t => {
  const h = componentHarness('../src/views/OverviewView.vue', {
    codes: ['application.read', 'workflow.read', 'workflow.create'],
    modules: { vue: { ...vue, onMounted() {}, onBeforeUnmount() {} }, '@/stores/system': { useSystemStore: () => ({}) } },
  })
  t.after(h.stop)
  assert.equal(h.state.canConfigureDelivery.value, true)
  await h.state.quickRelease()
  assert.deepEqual(h.replacements.at(-1), { path: '/applications', query: { delivery_kind: 'quick' } })
})
