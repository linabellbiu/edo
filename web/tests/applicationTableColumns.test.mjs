import assert from 'node:assert/strict'
import { test } from 'node:test'
import { reactive } from 'vue'
import { componentHarness } from './acceptanceHarness.mjs'

function table(t, width, storage) {
  const props = reactive({ userId: 'member', projectId: 'project', columns: [
    { key: 'application', title: '应用', width: 180, minWidth: 120 },
    { key: 'run', title: '最近运行', width: 300, minWidth: 220 },
    { key: 'actions', title: '操作', width: 120, minWidth: 100, fixed: 'right', align: 'right' },
  ] })
  const { state, stop } = componentHarness('../src/components/ApplicationTableColumns.vue', { props, globals: { localStorage: storage } })
  t.after(stop)
  state.available.value = width
  return { props, state, widths: () => state.columns.value.map(col => col.width) }
}

test('宽屏从实际宽度开始拖动，每列均可调整且保留右侧固定操作', t => {
  const { state, widths } = table(t, 900)
  assert.deepEqual(widths(), [270, 450, 180])
  assert.ok(state.columns.value.every(column => column.resizable))
  state.resize(278, state.columns.value[0])
  assert.deepEqual(widths(), [278, 442, 180])
  state.resize(410, state.columns.value[1])
  assert.deepEqual(widths(), [278, 410, 212])
  state.resize(182, state.columns.value[2])
  assert.deepEqual(widths(), [278, 440, 182])
  assert.equal(state.columns.value.at(-1).fixed, 'right')
  assert.equal(state.scrollX.value, 900)
})

test('窄屏保留滚动和最小宽度，禁用本地存储时键盘仍能调宽并恢复', t => {
  const { state, widths } = table(t, 375)
  const press = key => {
    const header = state.columns.value[1].customHeaderCell()
    assert.equal(header.tabindex, 0)
    let prevented = false
    header.onKeydown({ key, preventDefault: () => { prevented = true } })
    assert.ok(prevented)
  }
  press('ArrowRight')
  assert.deepEqual(widths(), [180, 308, 120])
  press('ArrowLeft')
  assert.deepEqual(widths(), [180, 300, 120])
  state.resize(0, state.columns.value[1])
  assert.equal(widths()[1], 220)
  assert.ok(state.scrollX.value > 375)
  press('Home')
  assert.deepEqual(widths(), [180, 300, 120])
})

test('列宽只在原用户与项目下还原，旧拖动回执不能跨项目写入', t => {
  const saved = new Map()
  const { state, props, widths } = table(t, 600, { getItem: key => saved.get(key), setItem: (key, value) => saved.set(key, value) })
  const original = state.columns.value[0]
  state.resize(208, original)
  props.projectId = 'other'
  state.resize(320, original)
  assert.deepEqual(widths(), [180, 300, 120])
  props.projectId = 'project'
  assert.deepEqual(widths(), [208, 272, 120])
  props.userId = 'other'
  assert.deepEqual(widths(), [180, 300, 120])
})
