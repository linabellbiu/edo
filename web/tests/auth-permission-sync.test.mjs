import assert from 'node:assert/strict'
import { test } from 'node:test'
import axios from 'axios'
import * as vue from 'vue'
import { loadFrontend } from './acceptanceHarness.mjs'

const profile = (permissions = ['cluster.read'], extra = {}) => ({ id: 'viewer', department_id: 'department-a', project_id: 'project-a', is_superuser: false, permissions, ...extra })
const deferred = () => { let resolve, reject; const promise = new Promise((yes, no) => { resolve = yes; reject = no }); return { promise, resolve, reject } }
const tick = () => new Promise(resolve => setImmediate(resolve))

function harness({ getProjects } = {}) {
  let project = 'project-a', now = 10_000
  const requests = [], intervals = new Map(), timeouts = new Map(), events = [], sockets = [], freshness = []
  const window = new EventTarget(), document = new EventTarget()
  document.hidden = false
  window.setInterval = (callback, delay) => { intervals.set(1, { callback, delay }); return 1 }
  window.clearInterval = id => intervals.delete(id)
  window.setTimeout = (callback, delay) => { timeouts.set(1, { callback: () => { timeouts.delete(1); callback() }, delay }); return 1 }
  window.clearTimeout = id => timeouts.delete(id)
  window.addEventListener('edo:projects-changed', () => events.push('projects-changed'))
  const api = {
    __esModule: true,
    default: { get: getProjects ?? (async () => ({ data: { projects: [{ id: project, is_active: true }] } })), post: async () => {} },
    getCurrentUser: () => { const request = deferred(); requests.push(request); return request.promise },
    login: async () => {}, loginLDAP: async () => {}, logout: async () => {},
    setAuthorizationFreshness: value => freshness.push(value),
  }
  const module = loadFrontend('../src/stores/auth.ts', {
    vue, pinia: { defineStore: (_, factory) => factory }, axios: { __esModule: true, default: axios }, '@/api/client': api,
    '@/utils/liveSocket': { openLiveSocket: options => { const socket = { ...options, closed: false }; sockets.push(socket); return () => { socket.closed = true } } },
  }, { window, document, Date: { now: () => now }, localStorage: { getItem: () => project, setItem: (_, value) => { project = value }, removeItem: () => { project = '' } } })
  const store = module.useAuthStore()
  store.user.value = profile(); store.loaded.value = true; store.authorizationState.value = 'ready'
  return { store, requests, intervals, timeouts, window, document, events, sockets, freshness, select: value => { project = value }, advance: value => { now += value }, denied: value => window.dispatchEvent(new CustomEvent('edo:permissions-stale', { detail: { project: value ?? project } })) }
}

test('项目目录短暂不可用后允许重读，合并并发核验并缓存明确的未登录结果', async () => {
  let reads = 0
  const second = deferred()
  const h = harness({ getProjects: async () => {
    reads++
    if (reads === 1) throw new axios.AxiosError('网关不可用', undefined, undefined, undefined, { status: 502 })
    return second.promise
  } })
  h.store.user.value = null
  h.store.loaded.value = false
  await h.store.ensureLoaded()
  assert.equal(h.store.loadFailed.value, true)
  const a = h.store.ensureLoaded(), b = h.store.ensureLoaded()
  assert.equal(reads, 2)
  second.reject(new axios.AxiosError('未登录', undefined, undefined, undefined, { status: 401 }))
  await Promise.all([a, b])
  assert.equal(h.store.user.value, null)
  assert.equal(h.store.loadFailed.value, false)
  await h.store.ensureLoaded()
  assert.equal(reads, 2)
  assert.equal(h.requests.length, 0)
})

test('会话恢复期间主动登录，迟到的旧身份不得覆盖新用户', async () => {
  const h = harness()
  h.store.user.value = null
  h.store.loadFailed.value = true
  const retry = h.store.ensureLoaded()
  await tick()
  const login = h.store.login('operator', 'synthetic-password')
  await tick()
  assert.equal(h.requests.length, 2)
  h.requests[1].resolve(profile([], { id: 'operator' }))
  await login
  h.requests[0].resolve(profile())
  await retry
  assert.equal(h.store.user.value.id, 'operator')
  assert.equal(h.store.loadFailed.value, false)
})

test('首登待改密时项目目录403仍加载身份，并保留改密页所需的访问', async () => {
  const h = harness({ getProjects: async () => {
    throw new axios.AxiosError('需要修改初始密码', undefined, undefined, undefined, { status: 403, data: { code: 'password_change_required' } })
  } })
  const login = h.store.login('admin', 'synthetic-password'); await tick()
  assert.equal(h.requests.length, 1)
  h.requests[0].resolve(profile(['config.update'], { is_superuser: true, must_change_password: true }))
  await login
  assert.equal(h.store.user.value.must_change_password, true)
  assert.equal(h.store.canAny(['config.update']), false)
  assert.equal(h.store.canAny([]), true)
  const stop = h.store.startPermissionSync()
  h.denied()
  assert.equal(h.sockets.length, 0)
  assert.equal(h.store.authorizationReady.value, true)
  stop()
})

test('无业务通知权限的普通用户，403触发去重刷新并移除旧权限', async () => {
  const h = harness(), stop = h.store.startPermissionSync()
  try {
    h.denied(); h.denied(); h.window.dispatchEvent(new Event('focus'))
    assert.equal(h.requests.length, 1)
    assert.equal(h.intervals.size, 0)
    h.requests[0].resolve(profile(['project.read'])); await tick()
    assert.equal(h.requests.length, 2)
    h.requests[1].resolve(profile(['project.read'])); await tick()
    assert.equal(h.store.canAny(['cluster.read']), false)
    assert.equal(h.store.canAny(['project.read']), true)
    assert.equal(h.store.user.value.id, 'viewer')
  } finally { stop() }
})

test('同一范围多个刷新入口共用一次请求，成功响应和权限集合正常更新', async () => {
  const h = harness()
  const one = h.store.refreshPermissions(), two = h.store.refreshPermissions()
  assert.equal(h.requests.length, 1)
  h.requests[0].resolve(profile(['project.read', 'kubernetes.workload.read']))
  await Promise.all([one, two])
  assert.deepEqual([...h.store.permissions.value], ['project.read', 'kubernetes.workload.read'])
})

test('连续连接仅在 resync 发起一次校准，等待的列表读取在同一身份恢复后继续', async () => {
  const h = harness(), stop = h.store.startPermissionSync(), socket = h.sockets[0]
  try {
    for (let index = 0; index < 6; index++) {
      h.advance(2000); socket.onState('connecting'); socket.onState('connected')
      assert.equal(h.requests.length, index)
      socket.onEvent({ type: 'resync' })
      const waiters = Array.from({ length: 8 }, () => h.store.waitForAuthorization(new AbortController().signal))
      assert.equal(h.requests.length, index + 1)
      h.requests[index].resolve(profile())
      assert.deepEqual(await Promise.all(waiters), Array(8).fill(true))
      await tick()
      assert.equal(h.requests.length, index + 1)
      socket.onState('disconnected')
    }
  } finally { stop() }
})

test('等候校准的列表读取在中止、切项目或校准失败时不继续', async () => {
  const h = harness(), stop = h.store.startPermissionSync(), socket = h.sockets[0]
  try {
    socket.onEvent({ type: 'resync' })
    const canceled = new AbortController(), active = new AbortController()
    const first = h.store.waitForAuthorization(canceled.signal), second = h.store.waitForAuthorization(active.signal)
    canceled.abort()
    assert.equal(await first, false)
    h.requests[0].reject(new Error('synthetic lookup failure'))
    assert.equal(await second, false)
    h.store.authorizationState.value = 'checking'
    const old = h.store.waitForAuthorization(active.signal)
    h.select('project-b'); h.store.user.value = profile(['project.read'], { project_id: 'project-b' })
    assert.equal(await old, false)
  } finally { stop() }
})

test('短期重复403被有界延后核验而不是静默丢弃，停止时取消待处理核验', async () => {
  const h = harness(), stop = h.store.startPermissionSync()
  h.denied(); h.requests[0].resolve(profile()); await tick()
  h.denied(); h.denied()
  assert.equal(h.requests.length, 1); assert.equal(h.timeouts.size, 1)
  h.advance(1000); h.timeouts.get(1).callback()
  assert.equal(h.requests.length, 2)
  h.requests[1].resolve(profile(['project.read'])); await tick()
  h.denied(); stop(); assert.equal(h.timeouts.size, 0)
})

test('慢身份响应期间发生403，旧权限快照丢弃并串行尾随核验，不等60秒校准', async () => {
  const h = harness(), stop = h.store.startPermissionSync()
  try {
    h.window.dispatchEvent(new Event('focus'))
    h.advance(2000); h.denied(); h.denied()
    assert.equal(h.requests.length, 1)
    // 旧请求的权限快照在撤权前生成，不能重新加回已经失效的终端权限。
    h.requests[0].resolve(profile(['cluster.read', 'host.terminal.open'])); await tick()
    assert.equal(h.store.canAny(['host.terminal.open']), false)
    assert.equal(h.requests.length, 2)
    h.requests[1].resolve(profile(['project.read'])); await tick()
    assert.equal(h.store.canAny(['cluster.read']), false)
    assert.equal(h.store.canAny(['project.read']), true)
  } finally { stop() }
})

test('一秒内发生的拒绝也使在途快照失效，多次突发仅合并一次尾随请求', async () => {
  const h = harness(), stop = h.store.startPermissionSync()
  try {
    h.window.dispatchEvent(new Event('focus')); h.advance(200)
    for (let index = 0; index < 30; index++) h.denied()
    assert.equal(h.requests.length, 1); assert.equal(h.timeouts.size, 0)
    h.requests[0].resolve(profile(['host.terminal.open'])); await tick()
    assert.equal(h.requests.length, 2); assert.equal(h.store.canAny(['host.terminal.open']), false)
    h.requests[1].resolve(profile(['project.read'])); await tick()
    assert.equal(h.requests.length, 2); assert.equal(h.store.canAny(['cluster.read']), false)
  } finally { stop() }
})

test('卸载、切项目或换用户后在途dirty响应不落盘，也不发起尾随请求', async () => {
  for (const action of ['stop', 'project', 'user']) {
    const h = harness(), stop = h.store.startPermissionSync()
    h.window.dispatchEvent(new Event('focus')); h.advance(2000); h.denied()
    if (action === 'stop') stop()
    if (action === 'project') { h.select('project-b'); h.store.user.value = profile(['project.read'], { project_id: 'project-b' }) }
    if (action === 'user') h.store.user.value = profile(['project.read'], { id: 'other-user' })
    h.requests[0].resolve(profile(['host.terminal.open'])); await tick()
    assert.equal(h.requests.length, 1); assert.equal(h.store.canAny(['host.terminal.open']), false)
    stop()
  }
})

test('持续403每轮最多原请求加一次尾随，仍dirty时只延后一次，稳定后恢复同步', async () => {
  const h = harness(), stop = h.store.startPermissionSync()
  try {
    h.window.dispatchEvent(new Event('focus'))
    for (let attempt = 0; attempt < 2; attempt++) {
      h.advance(2000)
      for (let burst = 0; burst < 100; burst++) h.denied()
      h.requests[attempt].resolve(profile(['host.terminal.open'])); await tick()
    }
    assert.equal(h.requests.length, 2)
    assert.equal(h.store.canAny(['host.terminal.open']), false)
    assert.equal(h.timeouts.size, 1); assert.equal(h.timeouts.get(1).delay, 1000)
    h.denied(); h.window.dispatchEvent(new Event('focus'))
    assert.equal(h.requests.length, 2); assert.equal(h.timeouts.size, 1)
    h.advance(1000); h.timeouts.get(1).callback()
    assert.equal(h.requests.length, 3)
    h.requests[2].resolve(profile(['project.read'])); await tick()
    assert.equal(h.requests.length, 3); assert.equal(h.timeouts.size, 0)
    assert.equal(h.store.canAny(['cluster.read']), false)
  } finally { stop() }
})

test('项目切换后旧身份响应不能恢复旧权限，也不能清理新项目身份', async () => {
  for (const failed of [false, true]) {
    const h = harness(), old = h.store.refreshPermissions()
    h.select('project-b'); h.store.user.value = profile(['project.read'], { project_id: 'project-b' })
    if (failed) h.requests[0].reject(new axios.AxiosError('denied', undefined, undefined, undefined, { status: 401 }))
    else h.requests[0].resolve(profile(['cluster.read', 'host.terminal.open']))
    await old
    assert.equal(h.store.user.value.project_id, 'project-b')
    assert.deepEqual([...h.store.permissions.value], ['project.read'])
  }
})

test('用户或部门切换后旧权限请求不回写', async () => {
  for (const identity of [{ id: 'other' }, { department_id: 'department-b' }]) {
    const h = harness(), old = h.store.refreshPermissions()
    h.store.user.value = profile(['project.read'], identity)
    h.requests[0].resolve(profile(['host.terminal.open'])); await old
    assert.deepEqual([...h.store.permissions.value], ['project.read'])
  }
})

test('服务端身份发生变化时清理旧页面会话，不把不同用户或部门权限混在一起', async () => {
  const h = harness(), pending = h.store.refreshPermissions()
  h.requests[0].resolve(profile(['host.terminal.open'], { id: 'other-user' })); await pending
  assert.equal(h.store.user.value, null)
  assert.equal(h.store.loaded.value, true)
})

test('退出和新登录使旧加载、旧刷新失效，不复活旧会话', async () => {
  const h = harness(), old = h.store.refreshPermissions()
  await h.store.logout()
  assert.equal(h.store.user.value, null)
  h.requests[0].resolve(profile(['host.terminal.open'])); await old
  assert.equal(h.store.user.value, null)
  const login = h.store.login('new-user', 'public-test-value'); await tick()
  h.requests[1].resolve(profile(['project.read'], { id: 'new-user' })); await login
  assert.equal(h.store.user.value.id, 'new-user')
  assert.deepEqual([...h.store.permissions.value], ['project.read'])
})

test('刷新401退出当前身份；403只清当前权限并保留其他项目的登录会话', async () => {
  for (const status of [401, 403]) {
    const h = harness(), pending = h.store.refreshPermissions()
    h.requests[0].reject(new axios.AxiosError('denied', undefined, undefined, undefined, { status }))
    await assert.rejects(pending)
    if (status === 401) assert.equal(h.store.user.value, null)
    else {
      assert.equal(h.store.user.value.id, 'viewer')
      assert.deepEqual(h.store.user.value.permissions, [])
      assert.deepEqual(h.events, ['projects-changed'])
    }
  }
})

test('网络失败保留有效身份，不伪造撤权或登出，后续可重新校准', async () => {
  const h = harness(), pending = h.store.refreshPermissions()
  h.requests[0].reject(new axios.AxiosError('offline'))
  await assert.rejects(pending)
  // 网络失败不撤权、不登出：身份与最近一次核验的权限保持不变。
  assert.equal(h.store.user.value.id, 'viewer')
  assert.deepEqual(h.store.user.value.permissions, ['cluster.read'])
  assert.equal(h.store.authorizationState.value, 'unavailable')
  const retry = h.store.refreshPermissions()
  h.requests[1].resolve(profile(['project.read'])); await retry
  assert.equal(h.store.canAny(['cluster.read']), false)
  assert.equal(h.store.canAny(['project.read']), true)
})

test('当前项目持续403不会递归触发项目选择器刷新或反复发出范围变更事件', async () => {
  const h = harness()
  for (let index = 0; index < 2; index++) {
    const pending = h.store.refreshPermissions()
    h.requests[index].reject(new axios.AxiosError('denied', undefined, undefined, undefined, { status: 403 }))
    await assert.rejects(pending)
  }
  assert.deepEqual(h.events, ['projects-changed'])
  assert.equal(h.store.user.value.id, 'viewer')
})

test('可见性与重新连接触发校准，保持空闲时不轮询，旧项目通知、隐藏页及卸载后不刷新', async () => {
  const h = harness(), stop = h.store.startPermissionSync()
  h.denied('project-b'); assert.equal(h.requests.length, 0)
  h.document.hidden = true; h.document.dispatchEvent(new Event('visibilitychange')); assert.equal(h.requests.length, 0)
  h.document.hidden = false; h.document.dispatchEvent(new Event('visibilitychange'))
  h.requests[0].resolve(profile()); await tick()
  h.advance(60_000); assert.equal(h.intervals.size, 0); assert.equal(h.requests.length, 1)
  h.sockets[0].onEvent({ type: 'resync' })
  assert.equal(h.requests.length, 2)
  h.requests[1].resolve(profile()); await tick()
  stop(); h.advance(60_000); h.denied(); h.window.dispatchEvent(new Event('focus'))
  assert.equal(h.requests.length, 2); assert.equal(h.intervals.size, 0)
})

test('初始化加载在退出后返回不能覆盖退出状态或恢复项目', async () => {
  const h = harness()
  h.store.loaded.value = false; h.store.user.value = null
  const load = h.store.ensureLoaded(); await tick()
  await h.store.logout(); h.requests[0].resolve(profile()); await load
  assert.equal(h.store.user.value, null)
  assert.equal(h.store.loaded.value, true)
})

test('独立授权通知无需业务查看权限；changed 立即冻结，旧快照只能由新核验替代', async () => {
  const h = harness(), stop = h.store.startPermissionSync(), socket = h.sockets[0]
  try {
    assert.equal(socket.path, '/api/v1/auth/events/ws')
    assert.equal(socket.protocol, 'edo-auth-v1')
    socket.onState('connecting'); socket.onState('connected')
    assert.equal(h.requests.length, 0, '握手不应抢在 resync 前发出一次必然作废的核验')
    socket.onEvent({ type: 'resync' })
    assert.equal(h.store.authorizationState.value, 'checking')
    // 核验未返回前沿用最近一次快照。
    assert.equal(h.store.canAny(['cluster.read']), true)
    assert.deepEqual(h.store.user.value.permissions, ['cluster.read'])
    assert.equal(h.requests.length, 1)
    // 在途核验期间已发生变更，其结果被丢弃，并串行发出一次新核验。
    socket.onEvent({ type: 'changed' })
    h.requests[0].resolve(profile(['host.terminal.open'])); await tick()
    assert.equal(h.requests.length, 2)
    assert.equal(h.store.authorizationReady.value, false)
    assert.equal(h.store.canAny(['cluster.read']), true)
    h.requests[1].resolve(profile(['host.terminal.open'])); await tick()
    assert.equal(h.store.authorizationReady.value, true)
    assert.equal(h.store.canAny(['cluster.read']), false)
    assert.equal(h.store.canAny(['host.terminal.open']), true)
    const before = h.requests.length
    socket.onEvent({ type: 'heartbeat' }); assert.equal(h.requests.length, before)
    h.advance(2000); socket.onEvent({ type: 'changed' })
    assert.equal(h.store.authorizationReady.value, false)
    assert.equal(h.requests.length, before + 1)
    h.requests[2].resolve(profile(['audit.read'])); await tick()
    assert.equal(h.sockets.length, 1, '等价 profile 新对象不能重连通知流')
  } finally { stop() }
})

test('实时通道断开保留最近一次核验的权限，不伪登出、不伪撤权；撤权事件到达仍立即生效', async () => {
  const h = harness()
  h.store.user.value = profile(['audit.read'], { is_superuser: true })
  const stop = h.store.startPermissionSync(), socket = h.sockets[0]
  try {
    socket.onState('connecting'); socket.onState('connected'); socket.onEvent({ type: 'resync' })
    h.requests[0].resolve(profile(['audit.read'], { is_superuser: true })); await tick()
    assert.equal(h.store.canAny(['user.delete']), true)
    // 断线只代表推送通道中断，REST 核验结果与身份保持不变。
    socket.onState('disconnected')
    assert.equal(h.store.authorizationState.value, 'ready')
    assert.equal(h.store.canAny(['user.delete']), true)
    assert.equal(h.store.user.value.is_superuser, true)
    // 断线期间收到的撤权通知仍须立即冻结权限并重新核验。
    socket.onEvent({ type: 'changed' })
    assert.equal(h.store.authorizationState.value, 'checking')
    // 在途核验（requests[0]）已完成；changed 之后的新核验需要越过 1 秒去重窗口。
    h.advance(1000); h.timeouts.get(1)?.callback(); await tick()
    assert.equal(h.requests.length, 2)
    h.requests[1].resolve(profile(['audit.read'], { is_superuser: true })); await tick()
    assert.equal(h.store.authorizationReady.value, true)
    h.advance(2000); socket.onState('connecting'); socket.onState('connected'); socket.onEvent({ type: 'resync' })
    assert.equal(h.requests.length, 3)
  } finally { stop() }
})

test('1008确实失效清身份；停止、退出和换用户关闭自身通知流并忽略旧事件', async () => {
  for (const action of ['stop', 'logout', 'user', 'denied']) {
    const h = harness(), stop = h.store.startPermissionSync(), old = h.sockets[0]
    old.onState('connecting'); old.onState('connected'); old.onEvent({ type: 'resync' })
    if (action === 'stop') stop()
    if (action === 'logout') await h.store.logout()
    if (action === 'user') h.store.user.value = profile(['project.read'], { id: 'new-viewer' })
    if (action === 'denied') old.onDenied()
    assert.equal(old.closed, true, action)
    const requests = h.requests.length, state = h.store.authorizationState.value
    old.onEvent({ type: 'changed' }); old.onState('disconnected'); old.onDenied()
    assert.equal(h.requests.length, requests)
    assert.equal(h.store.authorizationState.value, state)
    h.requests[0].resolve(profile(['host.terminal.open'])); await tick()
    assert.equal(h.store.canAny(['host.terminal.open']), false)
    if (action === 'logout' || action === 'denied') assert.equal(h.store.user.value, null)
    if (action === 'user') assert.equal(h.store.user.value.id, 'new-viewer')
    stop()
  }
})

test('手动重试重建已停止的通知流，未知消息不恢复授权；切项目不能使用旧超级权限', async () => {
  const h = harness(), stop = h.store.startPermissionSync(), old = h.sockets[0]
  try {
    old.onState('stopped')
    assert.equal(h.store.authorizationState.value, 'unavailable')
    const retry = h.store.retryAuthorization()
    assert.equal(h.sockets.length, 2); assert.equal(old.closed, true)
    const socket = h.sockets[1]
    socket.onState('connecting')
    h.requests[0].resolve(profile()); await tick()
    h.advance(1000); h.timeouts.get(1)?.callback(); await tick()
    socket.onState('connected')
    socket.onEvent({ type: 'resync' })
    h.requests[1].resolve(profile()); await retry
    assert.equal(h.store.authorizationReady.value, true)
    assert.equal(socket.onEvent({ type: 'other' }), false)
    h.store.user.value = profile([], { is_superuser: true })
    h.select('project-b')
    assert.equal(h.store.canAny(['user.delete']), false)
    await h.store.refreshPermissions()
    assert.equal(h.store.authorizationState.value, 'checking')
  } finally { stop() }
})

test('首次建连先保持checking待首条resync完成后进入ready，首连即断自动REST校准恢复', async () => {
  const h = harness(), stop = h.store.startPermissionSync(), socket = h.sockets[0]
  try {
    socket.onState('connecting')
    assert.equal(h.store.authorizationState.value, 'checking')
    assert.equal(h.requests.length, 0)
    socket.onState('connected')
    assert.equal(h.store.authorizationState.value, 'checking')
    assert.equal(h.requests.length, 0)
    socket.onEvent({ type: 'resync' })
    assert.equal(h.requests.length, 1)
    h.requests[0].resolve(profile()); await tick()
    assert.equal(h.store.authorizationState.value, 'ready')
    // 首次建连完成后，后续重连的 connecting 不再重复挂起整页
    socket.onState('disconnected')
    assert.equal(h.store.authorizationState.value, 'ready')
    socket.onState('connecting')
    assert.equal(h.store.authorizationState.value, 'ready')
  } finally { stop() }

  // 首次建连直接失败断开时，不卡死在 checking，自动发起 REST 校准
  const fallback = harness(), stopFallback = fallback.store.startPermissionSync(), firstSocket = fallback.sockets[0]
  try {
    firstSocket.onState('connecting')
    assert.equal(fallback.store.authorizationState.value, 'checking')
    firstSocket.onState('disconnected')
    assert.equal(fallback.requests.length, 1)
    fallback.requests[0].resolve(profile()); await tick()
    assert.equal(fallback.store.authorizationState.value, 'ready')
  } finally { stopFallback() }
})

test('已经核验的 GET 持续拒绝时保留业务错误，后台核验发现撤权仍立即作废', async () => {
  const h = harness(), stop = h.store.startPermissionSync()
  const denied = readPath => h.window.dispatchEvent(new CustomEvent('edo:permissions-stale', { detail: { project: 'project-a', readPath } }))
  const path = '/applications/a/operation-resources'
  try {
    denied(path)
    assert.equal(h.store.authorizationState.value, 'checking')
    h.requests[0].resolve(profile())
    await tick()
    assert.equal(h.store.authorizationState.value, 'ready')
    h.advance(1100)
    const start = h.freshness.length
    denied(path)
    assert.equal(h.store.authorizationState.value, 'ready')
    assert.equal(h.requests.length, 2)
    h.requests[1].resolve(profile())
    await tick()
    assert.deepEqual(h.freshness.slice(start), [])
    h.advance(1100)
    denied(path)
    h.requests[2].resolve(profile([]))
    await tick()
    assert.equal(h.store.canAny(['cluster.read']), false)
    assert.deepEqual(h.freshness.slice(start), [false, true])
    denied(path)
    assert.equal(h.store.authorizationState.value, 'checking')
  } finally { stop() }
})
