import assert from 'node:assert/strict'
import { test } from 'node:test'
import * as vue from 'vue'
import axios from 'axios'
import { componentHarness, loadFrontend } from './acceptanceHarness.mjs'

const settle = async () => { await new Promise(resolve => setImmediate(resolve)); await vue.nextTick() }
const projects = [
  { id: 'a', name: '开发', department_name: '研发', inherited: true, selected: true },
  { id: 'b', name: '测试', department_name: '质量', inherited: true, selected: false },
  { id: 'c', name: '发布', department_name: '运维', inherited: false, selected: false },
]
function modal(t, put) {
  const calls = [], props = vue.reactive({ host: { id: 'host-A', name: '本地' }, disabled: false })
  const client = {
    async get(path) {
      calls.push({ path })
      return { data: { host_id: 'host-A', revision: 'v1', projects: structuredClone(projects) } }
    },
    async put(path, body) { calls.push({ path, body }); return put ? put() : { status: 204 } },
  }
  const api = loadFrontend('../src/api/projectInfrastructureAuthorization.ts', { '@/api/client': { __esModule: true, default: client } })
  const h = componentHarness('../src/components/projects/HostProjectsModal.vue', { props, modules: {
    axios, '@/api/projectInfrastructureAuthorization': api,
  } })
  t.after(h.stop)
  return { ...h, calls, props }
}

test('主机菜单批量授权，筛选不丢选择，只提交变更并确认继承切换', async t => {
  const { state, calls, events } = modal(t)
  await settle()
  assert.equal(state.canSave.value, false)
  assert.deepEqual([...state.selected.value], ['a'])
  state.toggle('b', true)
  state.query.value = '运维'
  assert.deepEqual(state.visible.value.map(row => row.id), ['c'])
  state.toggle('c', true)
  await state.save()
  assert.equal(state.confirming.value, true)
  assert.equal(calls.length, 1)
  await state.save()
  assert.deepEqual(calls[1], { path: '/hosts/host-A/project-authorization', body: { revision: 'v1', add: ['b', 'c'], remove: [] } })
  assert.equal(events[0].name, 'close')
})

test('取消主机授权发生冲突后，重新读取前不得重放写入', async t => {
  const { state, calls, events } = modal(t, () => { throw new Error('授权已更新') })
  await settle()
  state.toggle('a', false)
  await state.save()
  await state.save()
  await state.save()
  assert.deepEqual(calls.map(c => c.body).filter(Boolean), [{ revision: 'v1', add: [], remove: ['a'] }])
  assert.equal(state.canSave.value, false)
  assert.equal(events.length, 0)
  await state.load()
  assert.deepEqual([...state.selected.value], ['a'])
  assert.equal(state.failure.value, '')
})

test('复核权限、切换主机期间不沿用旧目标', async t => {
  const { state, calls, props } = modal(t)
  await settle()
  state.toggle('c', true)
  props.disabled = true
  await state.save()
  props.host = { id: 'host-B', name: '另一台' }
  props.disabled = false
  await state.save()
  assert.equal(calls.length, 1)
})

test('核验尚未结束时收到成功回执，关闭弹窗且不要求重提', async t => {
  let reject
  const { state, props, events, notifications, calls } = modal(t, () => new Promise((_, no) => { reject = no }))
  await settle()
  state.toggle('c', true)
  const saving = state.save()
  props.disabled = true
  reject(new axios.AxiosError('已受理', 'EDO_MUTATION_ACKNOWLEDGED'))
  await saving
  assert.deepEqual(events.map(event => event.name), ['close'])
  assert.equal(notifications[0].kind, 'success')
  assert.equal(state.failure.value, '')
  assert.equal(calls.filter(call => call.body).length, 1)
})

test('保存请求超时没有成功回执，保留选择，重读前禁止再次保存', async t => {
  const { state, events, notifications, calls } = modal(t, () => { throw new axios.AxiosError('timeout', 'ECONNABORTED') })
  await settle()
  state.toggle('c', true)
  await state.save()
  await state.save()
  assert.equal(state.failure.value, 'projectInfrastructureAuthorization.writeUnknown')
  assert.equal(state.selected.value.has('c'), true)
  assert.equal(calls.filter(call => call.body).length, 1)
  assert.equal(events.length + notifications.length, 0)
})

test('切换主机后丢弃旧主机的成功回执，不关闭新弹窗', async t => {
  let reject
  const { state, props, events, notifications } = modal(t, () => new Promise((_, no) => { reject = no }))
  await settle()
  state.toggle('c', true)
  const saving = state.save()
  props.host = { id: 'host-B', name: '另一台' }
  reject(new axios.AxiosError('已受理', 'EDO_MUTATION_ACKNOWLEDGED'))
  await saving
  assert.equal(events.length + notifications.length, 0)
})

test('授权已落库但策略通知失败，保留 202 提示', async t => {
  const { state, events, notifications } = modal(t, () => ({ status: 202, data: { message: '授权已保存，请重新读取当前权限' } }))
  await settle()
  state.toggle('c', true)
  await state.save()
  assert.deepEqual(notifications, [{ kind: 'warning', value: '授权已保存，请重新读取当前权限' }])
  assert.equal(events[0].name, 'close')
})
