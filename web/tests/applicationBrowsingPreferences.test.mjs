import assert from 'node:assert/strict'
import { test } from 'node:test'
import { loadFrontend } from './acceptanceHarness.mjs'

function preferences() {
  const values = new Map(), writes = []
  const storage = { blocked: false, getItem(key) { if (this.blocked) throw new Error('存储不可用'); return values.get(key) ?? null }, setItem(key, value) { if (this.blocked) throw new Error('存储不可用'); values.set(key, value); writes.push({ key, value }) } }
  const module = loadFrontend('../src/utils/applicationBrowsingPreferences.ts', {}, { localStorage: storage })
  return { ...module, values, writes, storage }
}

test('应用状态和刷新频率按当前用户、项目独立保存，序列化仅包含浏览偏好', () => {
  const h = preferences()
  h.writeApplicationBrowsingPreferences('user:a', 'project/b', { filter: 'running', refreshMode: '30s', token: '不应保存' })
  h.writeApplicationBrowsingPreferences('user:b', 'project/b', { filter: 'inactive', refreshMode: 'off' })
  h.writeApplicationBrowsingPreferences('user:a', 'project/c', { filter: 'all', refreshMode: '1h' })
  assert.deepEqual(h.readApplicationBrowsingPreferences('user:a', 'project/b'), { filter: 'running', refreshMode: '30s' })
  assert.deepEqual(h.readApplicationBrowsingPreferences('user:b', 'project/b'), { filter: 'inactive', refreshMode: 'off' })
  assert.deepEqual(h.readApplicationBrowsingPreferences('user:a', 'project/c'), { filter: 'all', refreshMode: '1h' })
  assert.equal(h.writes.length, 3)
  assert.ok(h.writes[0].key.includes('user%3Aa:project%2Fb'))
  assert.deepEqual(JSON.parse(h.writes[0].value), { filter: 'running', refreshMode: '30s' })
  assert.deepEqual(h.readApplicationBrowsingPreferences('different', 'project/b'), { filter: 'all', refreshMode: 'auto' })
})

test('缺少身份或项目时不读取或写入其他范围的应用偏好', () => {
  const h = preferences()
  for (const [user, project] of [[undefined, 'project'], ['user', undefined], ['', 'project'], ['user', '']]) {
    h.writeApplicationBrowsingPreferences(user, project, { filter: 'inactive', refreshMode: '5s' })
    assert.deepEqual(h.readApplicationBrowsingPreferences(user, project), { filter: 'all', refreshMode: 'auto' })
  }
  assert.equal(h.writes.length, 0)
})

test('旧需要关注筛选、非法频率、损坏和超长记录均安全回到当前默认值', () => {
  const h = preferences()
  h.writeApplicationBrowsingPreferences('user', 'project', { filter: 'running', refreshMode: '30s' })
  const key = h.writes[0].key
  for (const raw of [JSON.stringify({ filter: 'attention', refreshMode: 'bad-mode' }), '{', ' '.repeat(4_097), 'null', '[]']) {
    h.values.set(key, raw)
    assert.deepEqual(h.readApplicationBrowsingPreferences('user', 'project'), { filter: 'all', refreshMode: 'auto' })
  }
  h.values.set(key, JSON.stringify({ filter: 'inactive', refreshMode: '5s', other: true }))
  assert.deepEqual(h.readApplicationBrowsingPreferences('user', 'project'), { filter: 'inactive', refreshMode: '5s' })
})

test('浏览器存储失败仍保留本次会话选择，恢复后可继续持久化且不串用户和项目', () => {
  const h = preferences()
  h.writeApplicationBrowsingPreferences('user', 'project', { filter: 'all', refreshMode: 'auto' })
  h.storage.blocked = true
  h.writeApplicationBrowsingPreferences('user', 'project', { filter: 'inactive', refreshMode: '2h' })
  assert.deepEqual(h.readApplicationBrowsingPreferences('user', 'project'), { filter: 'inactive', refreshMode: '2h' })
  assert.deepEqual(h.readApplicationBrowsingPreferences('other', 'project'), { filter: 'all', refreshMode: 'auto' })
  h.storage.blocked = false
  assert.deepEqual(h.readApplicationBrowsingPreferences('user', 'project'), { filter: 'inactive', refreshMode: '2h' })
  h.writeApplicationBrowsingPreferences('user', 'project', { filter: 'running', refreshMode: '15m' })
  assert.deepEqual(h.readApplicationBrowsingPreferences('user', 'project'), { filter: 'running', refreshMode: '15m' })
  const result = h.readApplicationBrowsingPreferences('user', 'project')
  result.refreshMode = 'off'
  assert.equal(h.readApplicationBrowsingPreferences('user', 'project').refreshMode, '15m')
})

test('关和自动不伪装成固定间隔，各频率按实际时间计算', () => {
  const h = preferences()
  assert.deepEqual(h.APPLICATION_STATUS_FILTERS, ['all', 'running', 'inactive'])
  const expected = { off: null, auto: null, '5s': 5_000, '10s': 10_000, '30s': 30_000, '1m': 60_000, '5m': 300_000, '15m': 900_000, '30m': 1_800_000, '1h': 3_600_000, '2h': 7_200_000, '1d': 86_400_000 }
  assert.deepEqual(h.APPLICATION_REFRESH_OPTIONS.map(option => option.value), Object.keys(expected))
  for (const [mode, interval] of Object.entries(expected)) {
    assert.equal(h.isApplicationRefreshMode(mode), true)
    assert.equal(h.applicationRefreshInterval(mode), interval)
  }
  for (const mode of ['', undefined, '60s', 30]) assert.equal(h.isApplicationRefreshMode(mode), false)
})
