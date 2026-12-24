import assert from 'node:assert/strict'
import { test } from 'node:test'
import * as vue from 'vue'
import { componentHarness } from './acceptanceHarness.mjs'

const tick = () => new Promise(resolve => setImmediate(resolve))

function loginPage(t, { query = {}, check, getProviders = async () => [] } = {}) {
  let mount, unmount
  const timers = new Map()
  const auth = { user: null, loadFailed: false, ensureLoaded: () => check(auth) }
  const h = componentHarness('../src/views/LoginView.vue', {
    query: { reason: 'unavailable', redirect: '/hosts', ...query },
    modules: {
      vue: { ...vue, onMounted: fn => { mount = fn }, onUnmounted: fn => { unmount = fn } },
      '@/stores/auth': { useAuthStore: () => auth },
      '@/stores/preferences': { usePreferencesStore: () => ({}) },
      '@/api/client': { __esModule: true, default: {}, getLoginProviders: getProviders },
      axios: { __esModule: true, default: { isAxiosError: () => false } },
    },
    globals: {
      setInterval: () => 1, clearInterval() {},
      setTimeout(fn, delay) { timers.set(fn, delay); return fn },
      clearTimeout: fn => timers.delete(fn),
    },
  })
  h.route.path = '/login'
  h.route.hash = '#form'
  t.after(() => { unmount(); h.stop() })
  mount()
  return { ...h, auth, timers, unmount }
}

test('登录页短暂故障恢复后仅移除旧错误标记，重新读取失败的登录方式，保留输入', async t => {
  let checks = 0, reads = 0
  const h = loginPage(t, {
    check(auth) { auth.loadFailed = ++checks === 1 },
    async getProviders() {
      if (++reads === 1) throw new Error('暂时不可用')
      return [{ id: 'mail', type: 'email' }]
    },
  })
  await tick()
  assert.equal(h.auth.loadFailed, true)
  assert.equal(h.timers.size, 1)
  h.state.username.value = 'operator'
  h.timers.keys().next().value()
  await tick()
  assert.equal(h.auth.loadFailed, false)
  assert.equal(h.state.error.value, '')
  assert.equal(h.state.username.value, 'operator')
  assert.equal(h.state.providers.value[0].id, 'mail')
  assert.equal(h.timers.size, 0)
  assert.deepEqual(h.replacements, [{ path: '/login', query: { redirect: '/hosts' }, hash: '#form' }])
})

test('会话仍有效时恢复原页面，不重复登录', async t => {
  const h = loginPage(t, { check(auth) { auth.user = { id: 'operator' } } })
  await tick()
  assert.deepEqual(h.replacements, ['/hosts'])
  assert.equal(h.timers.size, 0)
})

test('连续失败会停止自动重试，手动重试成功后拒绝外站跳转', async t => {
  let failed = true
  const h = loginPage(t, {
    query: { redirect: '//other.invalid' },
    check(auth) { auth.loadFailed = failed; if (!failed) auth.user = { id: 'operator' } },
  })
  await tick()
  for (let i = 0; i < 5; i++) {
    assert.equal(h.timers.size, 1)
    h.timers.keys().next().value()
    await tick()
  }
  assert.equal(h.timers.size, 0)
  failed = false
  await h.state.checkSession()
  assert.deepEqual(h.replacements, ['/'])
})

test('登录中断恢复检查，迟到的结果不会重发登录或覆盖表单错误', async t => {
  let finish, logins = 0
  const h = loginPage(t, { check: () => new Promise(resolve => { finish = resolve }) })
  h.auth.login = async () => { logins++; throw new Error('登录失败') }
  h.state.username.value = 'operator'
  h.state.password.value = 'synthetic-password'
  await h.state.submit()
  finish()
  await tick()
  assert.equal(logins, 1)
  assert.equal(h.state.error.value, 'loginAuth.unavailable')
  assert.deepEqual(h.replacements, [])
  assert.equal(h.timers.size, 0)
})

test('离开登录页取消待执行的会话重试', async t => {
  const h = loginPage(t, { check(auth) { auth.loadFailed = true } })
  await tick()
  assert.equal(h.timers.size, 1)
  h.unmount()
  assert.equal(h.timers.size, 0)
})
