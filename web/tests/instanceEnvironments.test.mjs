import { test } from 'node:test'
import assert from 'node:assert/strict'
import { nextTick, reactive } from 'vue'
import { componentHarness } from './acceptanceHarness.mjs'
import { instanceEnvironmentsZh } from '../src/locales/instanceEnvironments.ts'

const endpoint = '/applications/app/instance-environments'
const flow = (id, branch = 'main', task = { type: 'deploy' }) => ({
  id, name: '同名发布', application_id: 'app', project_id: 'project',
  source: { config: { branch } }, stages: [{ tasks: [task] }],
})
const rows = [
  { id: 'one', workflow_id: 'release', ref: 'refs/heads/main' },
  { id: 'two', workflow_id: 'worker', ref: 'refs/heads/main' },
  { id: 'three', workflow_id: 'preview', ref: 'refs/heads/test' },
  { id: 'legacy' },
]
const initial = {
  revision: 7,
  environments: [{ name: '生产', workflow_ids: ['release', 'worker'] }, { name: '测试', workflow_ids: ['preview'] }],
}
async function mount(overrides = {}, api = {}) {
  const props = reactive({
    applicationID: 'app', projectID: 'project', editable: true, ready: true,
    instances: rows, history: [{ id: 'previous', workflow_id: 'preview' }],
    waiting: [{ bindings: [{ id: 'worker', name: '发布' }, { id: 'preview', name: '预览' }], attempt: { workflow_id: 'worker', status: 'failed' } }],
    workflows: [flow('release'), flow('worker'), flow('preview', 'test'), flow('build', 'main', { type: 'build' }),
      flow('disabled', 'main', { type: 'deploy', disabled: true }), { ...flow('foreign'), project_id: 'other' }, { ...flow('other'), application_id: 'other' }],
    ...overrides,
  })
  const fixture = componentHarness('../src/components/ApplicationInstanceEnvironments.vue', {
    props,
    api: {
      get: async () => ({ data: structuredClone(initial) }),
      put: async (_, body) => ({ data: { ...body, revision: body.revision + 1 } }),
      ...api,
    },
    modules: {
      axios: { isAxiosError: () => true },
      'vue-i18n': { useI18n: () => ({ t: key => instanceEnvironmentsZh[key.split('.')[1]] }) },
    },
  })
  await new Promise(resolve => setImmediate(resolve))
  return { ...fixture, props }
}
test('从未创建环境的应用保留所有实例、待部署流水线和历史，不根据分支生成环境', async () => {
  const { state, requests, stop } = await mount({}, {
    get: async () => ({ data: { revision: 0, environments: [] } }),
  })
  assert.equal(state.environments.value.length, 0)
  assert.equal(state.environmentName('release'), '')
  assert.deepEqual(state.instances.value.map(row => row.id), ['one', 'two', 'three', 'legacy'])
  assert.deepEqual(state.waiting.value[0].bindings.map(binding => binding.id), ['worker', 'preview'])
  assert.equal(state.history.value[0].id, 'previous')
  assert.equal(requests.length, 1)
  stop()
})

test('同名流水线、同分支多实例按应用流水线 ID 筛选，待部署与历史不混入其他环境', async () => {
  const { state, requests, stop } = await mount()
  assert.equal(requests[0].path, endpoint)
  assert.equal(requests[0].body.headers['X-EDO-Project-ID'], 'project')
  assert.deepEqual(state.filters.value.map(item => item.label), ['全部 (4)', '生产 (2)', '测试 (1)', '未分配 (1)'])
  assert.equal(state.environmentTone('release'), 'production')
  assert.equal(state.environmentTone('preview'), 'test')
  assert.equal(state.environmentTone(), 'unassigned')
  state.selected.value = '生产'
  assert.deepEqual(state.instances.value.map(row => row.id), ['one', 'two'])
  assert.deepEqual(state.history.value, [])
  assert.equal(state.waiting.value[0].attempt.status, 'failed')
  state.selected.value = '测试'
  assert.deepEqual(state.instances.value.map(row => row.id), ['three'])
  assert.equal(state.history.value[0].id, 'previous')
  assert.equal(state.waiting.value[0].attempt, undefined)
  assert.deepEqual(state.waiting.value[0].bindings.map(item => item.id), ['preview'])
  state.selected.value = state.filters.value.at(-1).value
  assert.deepEqual(state.instances.value.map(row => row.id), ['legacy'])
  assert.equal(state.waiting.value.length, 0)
  assert.equal(requests.length, 1)
  stop()
})
test('空实例可先建环境，过滤禁用部署、纯构建、跨应用和跨项目流水线；调整归属和删除不操作实例', async () => {
  const { state, requests, stop } = await mount({ instances: [] })
  assert.deepEqual(state.options.value.map(option => option.value), ['release', 'worker', 'preview'])
  state.open('create')
  state.name.value = ' 开发 '
  state.chosen.value = ['worker', 'preview']
  assert.deepEqual(state.transfers.value, ['生产', '测试'])
  await state.save()
  assert.deepEqual(requests[1].body, { revision: 7, environments: [
    { name: '生产', workflow_ids: ['release'] }, { name: '测试', workflow_ids: [] }, { name: '开发', workflow_ids: ['worker', 'preview'] },
  ] })
  assert.equal(state.selected.value, '开发')
  assert.equal(state.environmentTone('worker'), 'development')
  state.open('edit')
  state.name.value = '生产'
  await state.save()
  assert.equal(requests.length, 2)
  state.name.value = '开发联调'
  await state.save()
  assert.equal(requests[2].body.revision, 8)
  assert.equal(state.environmentName('worker'), '开发联调')
  assert.equal(state.environmentTone('worker'), 'custom')
  state.open('remove')
  await state.save()
  assert.equal(requests[3].body.revision, 9)
  assert.deepEqual(requests[3].body.environments, requests[1].body.environments.slice(0, 2))
  assert.equal(state.environmentName('worker'), '未分配')
  assert.equal(state.environmentTone('worker'), 'unassigned')
  assert.ok(requests.slice(1).every(req => req.method === 'put' && req.path === endpoint && req.options.headers['X-EDO-Project-ID'] === 'project'))
  stop()
})
test('仅查看时不可写，版本冲突后不可重提，切换应用后忽略迟到响应', async () => {
  let finish
  const { state, requests, props, stop } = await mount({ editable: false }, {
    put: async () => { throw { response: { status: 409 } } },
    get: async path => path === endpoint ? { data: initial } : new Promise(resolve => { finish = resolve }),
  })
  state.open('edit')
  assert.equal(state.editor.value, undefined)
  props.editable = true
  state.open('create')
  state.name.value = '开发'
  await state.save()
  assert.ok(state.stale.value)
  await state.save()
  assert.equal(requests.length, 2)
  props.applicationID = 'other'
  await nextTick()
  assert.equal(state.environments.value.length, 0)
  props.applicationID = 'app'
  await nextTick()
  finish({ data: { revision: 1, environments: [{ name: '其他应用', workflow_ids: [] }] } })
  await new Promise(resolve => setImmediate(resolve))
  assert.deepEqual(state.environments.value, initial.environments)
  stop()
})
