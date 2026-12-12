import assert from 'node:assert/strict'
import { test } from 'node:test'
import axios from 'axios'
import { loadFrontend, componentHarness } from './acceptanceHarness.mjs'

function harness(globals = {}) {
  let project = 'project-a'
  const requests = []
  const module = loadFrontend('../src/api/client.ts', { axios: { __esModule: true, default: axios } }, {
    localStorage: { getItem: key => key === 'edo.project' ? project : null },
    ...globals,
  })
  const client = module.default
  client.defaults.adapter = async config => {
    requests.push(config)
    const data = config.url === '/auth/me' ? { user: { id: 'member', project_id: config.headers.get('X-EDO-Project-ID'), permissions: ['workflow.update'] } } : {}
    return { data, status: 200, statusText: 'OK', headers: {}, config }
  }
  return { module, client, requests, select: value => { project = value } }
}

test('未知授权阻断业务读写但不阻断正常身份复核，已发送请求不自动重放', async () => {
  const h = harness()
  h.module.setAuthorizationFreshness(false)
  await assert.rejects(h.client.post('/roles', {}), error => ['EDO_AUTHORIZATION_PENDING', 'EDO_AUTHORIZATION_CHANGED'].includes(error.code))
  await assert.rejects(h.client.get('/audit-logs'), error => ['EDO_AUTHORIZATION_PENDING', 'EDO_AUTHORIZATION_CHANGED'].includes(error.code))
  assert.equal(h.requests.length, 0)
  await h.module.getCurrentUser()
  await h.client.get('/projects')
  assert.equal(h.requests.length, 2)
  h.module.setAuthorizationFreshness(true)
  await h.client.get('/audit-logs')
  assert.equal(h.requests.length, 3)
})

test('公开就绪接口不等待权限校准，保留真实 503 并拒绝反代错误页', async () => {
  const h = harness()
  await h.module.getCurrentUser()
  h.module.setAuthorizationFreshness(false)
  h.select('project-b')
  const payload = { status: 'failed', checks: { database: 'failed', redis: 'ok', nats: 'ok', builder: 'ok' } }
  let data = payload
  h.client.defaults.adapter = async config => {
    assert.equal(config.url, '/health/ready')
    assert.equal(config.headers.has('X-EDO-Project-ID'), false)
    assert.equal(config.validateStatus(503), true)
    return { config, status: 503, data }
  }
  assert.deepEqual(await h.module.getReadyStatus(), payload)
  data = '<html>Service unavailable</html>'
  await assert.rejects(h.module.getReadyStatus(), /未返回有效状态/)
})

test('未知授权期间的旧业务响应即使随后重新核验通过也不能恢复敏感正文', async () => {
  for (const failed of [false, true]) {
    const h = harness()
    let finish
    h.client.defaults.adapter = config => new Promise((resolve, reject) => {
      finish = () => failed ? reject(new axios.AxiosError('old failure', undefined, config)) : resolve({ data: { audit_logs: ['old'] }, status: 200, headers: {}, config })
    })
    const request = h.client.get('/audit-logs'); await new Promise(resolve => setImmediate(resolve))
    h.module.setAuthorizationFreshness(false); h.module.setAuthorizationFreshness(true)
    finish()
    await assert.rejects(request, { code: 'EDO_AUTHORIZATION_CHANGED' })
  }
})

test('普通请求使用当前项目，显式固定项目头与空项目头不会被选择器覆盖', async () => {
  const h = harness()
  await h.client.get('/applications')
  assert.equal(h.requests[0].headers.get('X-EDO-Project-ID'), 'project-a')
  await h.client.post('/delivery-variables', {}, { headers: { 'x-edo-project-id': 'project-a' } })
  h.select('')
  await h.client.get('/delivery-variables', { headers: { 'X-EDO-Project-ID': '' } })
  assert.equal(h.requests[1].headers.get('X-EDO-Project-ID'), 'project-a')
  assert.equal(h.requests[2].headers.get('X-EDO-Project-ID'), '')
  h.select('project-b')
  await assert.rejects(h.client.post('/delivery-variables', {}, { headers: { 'X-EDO-Project-ID': 'project-a' } }), { code: 'EDO_PROJECT_CHANGED' })
  assert.equal(h.requests.length, 3)
})

test('当前业务403通知权限核验，原始POST只发送一次；认证403与401不递归通知', async () => {
  const window = new EventTarget(), events = [], h = harness({ window })
  window.addEventListener('edo:permissions-stale', event => events.push(event.detail))
  let status = 403, calls = 0
  h.client.defaults.adapter = async config => {
    calls++
    throw new axios.AxiosError('denied', 'ERR_BAD_REQUEST', config, undefined, { status, config })
  }
  await assert.rejects(h.client.post('/applications', {}), error => error.response.status === 403)
  assert.equal(calls, 1)
  assert.deepEqual(events, [{ project: 'project-a' }])
  await assert.rejects(h.module.getCurrentUser())
  await assert.rejects(h.client.get('/projects'))
  status = 401; await assert.rejects(h.client.get('/applications'))
  assert.equal(events.length, 1)
})

test('集群自身的授权拒绝保留局部403，不触发全站权限核验或重放请求', async () => {
  for (const code of ['kubernetes_resource_forbidden', 'kubernetes_rbac_forbidden']) {
    const window = new EventTarget(), events = [], h = harness({ window })
    window.addEventListener('edo:permissions-stale', event => { events.push(event.detail); h.module.setAuthorizationFreshness(false) })
    let calls = 0
    h.client.defaults.adapter = async config => {
      calls++
      throw new axios.AxiosError('denied', 'ERR_BAD_REQUEST', config, undefined, { status: 403, config, data: { code, message: '没有读取此集群资源的权限' } })
    }
    for (const path of ['/kubernetes/clusters/test/namespaces', '/kubernetes/clusters/test/resources/pods']) {
      await assert.rejects(h.client.get(path), error => error.response?.status === 403 && error.response.data.code === code)
    }
    await assert.rejects(h.client.post('/kubernetes/clusters/test/resources/deployments', {}), error => error.response?.status === 403)
    assert.equal(calls, 3)
    assert.deepEqual(events, [])
  }
})

test('Kubernetes 的项目级拒绝和未知403仍核验权限，集群错误码不能影响其他接口', async () => {
  for (const [url, code] of [
    ['/kubernetes/clusters/test/namespaces', 'forbidden'],
    ['/kubernetes/clusters/test/namespaces', 'authorization_changed'],
    ['/kubernetes/clusters/test/namespaces', undefined],
    ['/applications', 'kubernetes_rbac_forbidden'],
    ['/kubernetes/clusters', 'kubernetes_rbac_forbidden'],
  ]) {
    const window = new EventTarget(), events = [], h = harness({ window })
    window.addEventListener('edo:permissions-stale', event => events.push(event.detail))
    h.client.defaults.adapter = async config => {
      throw new axios.AxiosError('denied', 'ERR_BAD_REQUEST', config, undefined, { status: 403, config, data: { code } })
    }
    await assert.rejects(h.client.get(url), error => error.response?.status === 403)
    assert.deepEqual(events, [{ project: 'project-a', readPath: url }])
  }
})

test('旧项目403不会请求刷新新项目权限，正常2xx响应保持原数据对象', async () => {
  const window = new EventTarget(), events = [], h = harness({ window })
  window.addEventListener('edo:permissions-stale', event => events.push(event.detail))
  const data = { cached: ['resource'] }
  h.client.defaults.adapter = async config => ({ data, status: 200, statusText: 'OK', headers: {}, config })
  assert.equal((await h.client.get('/applications')).data, data)
  let finish
  h.client.defaults.adapter = config => new Promise((_, reject) => { finish = () => reject(new axios.AxiosError('denied', undefined, config, undefined, { status: 403, config })) })
  const old = h.client.get('/applications'); await new Promise(resolve => setImmediate(resolve))
  h.select('project-b'); finish()
  await assert.rejects(old, { code: 'EDO_PROJECT_CHANGED' })
  assert.equal(events.length, 0)
})

test('旧项目业务响应晚到时不能回写到新项目，包含成功和失败响应', async () => {
  for (const success of [true, false]) {
    const h = harness()
    await h.module.getCurrentUser()
    let finish
    h.client.defaults.adapter = config => new Promise((resolve, reject) => { finish = () => success ? resolve({ data: { applications: [{ id: 'project-a-app' }] }, status: 200, headers: {}, statusText: 'OK', config }) : reject(new axios.AxiosError('权限不足', 'ERR_BAD_REQUEST', config)) })
    const pending = h.client.get('/applications')
    await new Promise(done => setImmediate(done))
    h.select('project-b'); finish()
    await assert.rejects(pending, { code: 'EDO_PROJECT_CHANGED' })
  }
})

test('已获取项目权限后切项目，所有旧页面业务读写均不能发往新项目', async () => {
  const h = harness()
  await h.module.getCurrentUser()
  h.select('project-b')
  for (const method of ['get', 'post', 'put', 'patch', 'delete']) {
    await assert.rejects(h.client[method]('/applications', {}), error => error.code === 'EDO_PROJECT_CHANGED')
  }
  assert.equal(h.requests.length, 1)
  await h.client.get('/projects')
  await h.module.getCurrentUser()
  await h.client.post('/applications', {})
  assert.equal(h.requests.at(-1).headers.get('X-EDO-Project-ID'), 'project-b')
})

test('固定到其他项目的请求不能借用当前项目已加载权限', async () => {
  const h = harness()
  await h.module.getCurrentUser()
  await assert.rejects(h.client.put('/workflow-templates/template', {}, { headers: { 'X-EDO-Project-ID': 'project-b' } }), { code: 'EDO_PROJECT_CHANGED' })
  assert.equal(h.requests.length, 1)
})

test('旧项目身份响应晚到时拒绝使用，不覆盖当前项目授权上下文', async () => {
  const h = harness()
  let resolve
  h.client.defaults.adapter = config => new Promise(done => { resolve = () => done({ data: { user: { id: 'member', project_id: 'project-a' } }, status: 200, statusText: 'OK', headers: {}, config }) })
  const old = h.module.getCurrentUser()
  await new Promise(done => setImmediate(done))
  h.select('project-b'); resolve()
  await assert.rejects(old, { code: 'EDO_PROJECT_CHANGED' })
})

test('项目切换错误提供可恢复提示，不能误报网络不通', async () => {
  const h = harness()
  await h.module.getCurrentUser(); h.select('project-b')
  const resources = loadFrontend('../src/api/resources.ts', { axios: { __esModule: true, default: axios }, '@/api/client': { __esModule: true, default: h.client } })
  await assert.rejects(h.client.post('/build-plans', {}), error => resources.apiErrorMessage(error) === '项目已切换，请刷新页面后重试')
})

test('当前项目失效后的自动选择也重建整个页面，不能把旧表单留给新项目', async t => {
  const storage = new Map([['edo.project', 'project-a']])
  let profileRequests = 0
  const h = componentHarness('../src/components/ProjectSelector.vue', {
    codes: ['application.create'],
    modules: { '@/api/client': { __esModule: true, default: { get: async () => ({ data: { projects: [{ id: 'project-b', name: '项目 B', is_active: true }] } }) }, getCurrentUser: async () => { profileRequests++; return { id: 'operator', project_id: 'project-b' } } } },
    globals: { localStorage: { getItem: key => storage.get(key), setItem: (key, value) => storage.set(key, value), removeItem: key => storage.delete(key) } },
  })
  t.after(h.stop)
  h.auth.authorizationState = 'ready'
  h.auth.user.project_id = 'project-a'
  await h.state.reload()
  assert.equal(storage.get('edo.project'), 'project-b')
  assert.deepEqual(h.locations, ['/projects'])
  assert.equal(profileRequests, 0)
  assert.equal(h.auth.user.project_id, 'project-a')
})

test('项目列表旧响应在用户切换后不修改新用户选择，也不启动身份刷新', async t => {
  let finish, refreshes = 0
  const storage = new Map([['edo.project', 'project-a']])
  const h = componentHarness('../src/components/ProjectSelector.vue', {
    api: { get: () => new Promise(resolve => { finish = () => resolve({ data: { projects: [{ id: 'old-project', is_active: true }] } }) }) },
    globals: { localStorage: { getItem: key => storage.get(key), setItem: (key, value) => storage.set(key, value), removeItem: key => storage.delete(key) } },
  })
  t.after(h.stop)
  h.auth.authorizationState = 'ready'
  h.auth.refreshPermissions = async () => { refreshes++ }
  const old = h.state.reload(); h.auth.user.id = 'other-user'; storage.set('edo.project', 'project-b'); finish(); await old
  assert.equal(storage.get('edo.project'), 'project-b')
  assert.equal(refreshes, 0); assert.deepEqual(h.locations, [])
})

test('旧用户项目列表失败不向新用户显示过期错误', async t => {
  let fail
  const h = componentHarness('../src/components/ProjectSelector.vue', {
    api: { get: () => new Promise((_, reject) => { fail = () => reject(new Error('旧用户项目请求失败')) }) },
    globals: { localStorage: { getItem: () => 'project-a' } },
  })
  t.after(h.stop)
  h.auth.authorizationState = 'ready'
  const old = h.state.reload(); h.auth.user.id = 'new-user'; fail(); await old
  assert.deepEqual(h.notifications, [])
})

test('拒绝事件区分只读路径，不传递查询参数', async () => {
  const window = new EventTarget(), events = [], h = harness({ window })
  window.addEventListener('edo:permissions-stale', event => events.push(event.detail))
  h.client.defaults.adapter = async config => { throw new axios.AxiosError('denied', 'ERR_BAD_REQUEST', config, undefined, { status: 403, config }) }
  await assert.rejects(h.client.get('/applications/a/operation-resources?version=x'))
  assert.deepEqual(events, [{ project: 'project-a', readPath: '/applications/a/operation-resources' }])
})

test('令牌操作固定当前项目，应用和仓库的凭据范围拒绝保留后端提示且不触发授权重载', async () => {
  const window = new EventTarget(), events = [], h = harness({ window })
  window.addEventListener('edo:permissions-stale', event => events.push(event.detail))
  await h.client.get('/git-credentials')
  await h.client.post('/git-credentials', { scope: 'project' })
  await h.client.get('/git-credentials/a/secret')
  await h.client.put('/git-credentials/a', { name: 'updated' })
  await h.client.delete('/git-credentials/a')
  assert.equal(h.requests.length, 5)
  for (const request of h.requests) assert.equal(request.headers.get('X-EDO-Project-ID'), 'project-a')
  const data = { code: 'credential_scope_denied', message: '请选择可用于此应用的令牌' }
  h.client.defaults.adapter = async config => {
    throw new axios.AxiosError('denied', 'ERR_BAD_REQUEST', config, undefined, { status: 403, config, data })
  }
  for (const path of ['/applications', '/applications/app-id', '/repositories', '/repositories/repo-id/test']) {
    await assert.rejects(h.client.post(path, {}), error => error.response?.data.message === data.message)
  }
  assert.deepEqual(events, [])
  await assert.rejects(h.client.get('/users'))
  assert.deepEqual(events, [{ project: 'project-a', readPath: '/users' }])
})
