import assert from 'node:assert/strict'
import { test } from 'node:test'
import * as vue from 'vue'
import { componentHarness } from './acceptanceHarness.mjs'

const settle = async () => { await vue.nextTick(); await new Promise(resolve => setImmediate(resolve)); await vue.nextTick() }
const profile = () => ({ id: 'operator', department_id: 'department-a', project_id: 'project-a', is_superuser: false, permissions: ['user.read', 'user.create', 'role.read', 'role.update', 'department.read'] })
const accessEditors = ['roleFormOpen', 'accessOpen']
const orgEditors = ['createUserOpen', 'departmentOpen', 'userDepartmentOpen', 'accessOpen']

function makeAuth(identity) {
  return {
    get user() { return identity.user },
    get authorizationState() { return identity.authorizationState },
    get permissions() { return new Set(identity.user?.permissions ?? []) },
    canAny: codes => identity.authorizationState === 'ready' && codes.some(code => identity.user?.permissions.includes(code)),
  }
}

function harness(t, api = {}) {
  let selectedProject = 'project-a'
  const identity = vue.reactive({ user: profile(), authorizationState: 'ready' })
  const auth = makeAuth(identity)
  const globals = { localStorage: { getItem: () => selectedProject } }
  const modules = { '@/stores/auth': { useAuthStore: () => auth } }
  const access = componentHarness('../src/views/AccessView.vue', { query: { view: 'roles' }, api, modules, globals })
  const org = componentHarness('../src/views/OrganizationView.vue', { api, modules, globals })
  t.after(() => { access.stop(); org.stop() })
  for (const key of accessEditors) access.state[key].value = true
  for (const key of orgEditors) org.state[key].value = true
  Object.assign(org.state.createUserForm, { username: 'draft', nickname: '未提交', password: 'draft-only-value', department_id: 'department-a', role_ids: ['reader'] })
  org.state.form.name = '待保存部门'
  org.state.editingUser.value = { id: 'target-user' }
  org.state.accessForm.effects['user.read'] = 'deny'
  access.state.roleForm.display_name = '待保存角色'
  access.state.editingUser.value = { id: 'target-user' }
  access.state.accessForm.effects['user.read'] = 'deny'
  return { access, org, identity, select: project => { selectedProject = project } }
}

test('同一身份权限短暂核验保留真实表单草稿，但同步阻断提交并关闭旧下拉及确认框', async t => {
  const h = harness(t)
  const draft = structuredClone({ ...h.org.state.createUserForm, role_ids: [...h.org.state.createUserForm.role_ids] })
  h.org.state.createUserSelectOpen.roles = true
  h.org.confirmations.push({ title: '旧操作确认' })
  h.access.confirmations.push({ title: '旧角色确认' })
  h.identity.authorizationState = 'checking'
  assert.ok(accessEditors.every(key => h.access.state[key].value))
  assert.ok(orgEditors.every(key => h.org.state[key].value))
  assert.deepEqual({ ...h.org.state.createUserForm }, draft)
  assert.equal(h.org.state.createUserSelectOpen.roles, false)
  assert.equal(h.org.confirmations.length, 0)
  assert.equal(h.access.confirmations.length, 0)
  assert.equal(h.org.state.canCreateUser.value, false)
  await h.org.state.submitCreateUser()
  assert.equal(h.org.requests.filter(request => request.method !== 'get').length, 0)
  h.identity.user = { ...profile(), permissions: [...profile().permissions].reverse() }
  h.identity.authorizationState = 'ready'
  await settle()
  assert.ok(accessEditors.every(key => h.access.state[key].value))
  assert.ok(orgEditors.every(key => h.org.state[key].value))
  assert.deepEqual({ ...h.org.state.createUserForm }, draft)
  assert.equal(h.access.state.roleForm.display_name, '待保存角色')
  assert.equal(h.org.state.form.name, '待保存部门')
  assert.equal(h.org.state.editingUser.value.id, 'target-user')
  assert.equal(h.org.state.accessForm.effects['user.read'], 'deny')
  assert.ok(h.org.requests.some(request => request.path === '/users'))
})

test('checking 转为 unavailable 即使布尔就绪值没变，也必须关闭原表单', async t => {
  const h = harness(t)
  h.identity.authorizationState = 'checking'
  assert.equal(h.org.state.createUserOpen.value, true)
  h.identity.authorizationState = 'unavailable'
  assert.ok(accessEditors.every(key => !h.access.state[key].value))
  assert.ok(orgEditors.every(key => !h.org.state[key].value))
  assert.equal(h.access.state.editingUser.value, null)
  assert.equal(h.org.state.editingUser.value, null)
  h.identity.authorizationState = 'ready'
  await settle()
  assert.ok(accessEditors.every(key => !h.access.state[key].value), '恢复连接不能自动重开已失效的表单')
  assert.ok(orgEditors.every(key => !h.org.state[key].value), '恢复连接不能自动重开已失效的表单')
})

for (const refreshing of [false, true]) test(`${refreshing ? '短暂核验中' : '周期刷新时'}实际身份或有效权限改变，旧编辑上下文立即关闭`, async t => {
  for (const field of ['id', 'department_id', 'project_id', 'is_superuser', 'permissions', 'session', 'selected-project']) await t.test(field, async t => {
    const h = harness(t)
    if (refreshing) h.identity.authorizationState = 'checking'
    if (field === 'session') h.identity.user = null
    else if (field === 'selected-project') { h.select('project-b'); h.identity.authorizationState = 'checking'; h.identity.user = { ...h.identity.user } }
    else h.identity.user = { ...h.identity.user, [field]: field === 'permissions' ? ['user.read'] : field === 'is_superuser' ? true : 'other' }
    assert.ok(accessEditors.every(key => !h.access.state[key].value), field)
    assert.ok(orgEditors.every(key => !h.org.state[key].value), field)
    assert.equal(h.access.state.editingUser.value, null)
    assert.equal(h.org.state.editingUser.value, null)
    h.identity.authorizationState = 'ready'
    await settle()
    assert.ok(accessEditors.every(key => !h.access.state[key].value))
    assert.ok(orgEditors.every(key => !h.org.state[key].value))
  })
})
