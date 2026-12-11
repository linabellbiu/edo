import assert from 'node:assert/strict'
import {test} from 'node:test'
import {readFileSync} from 'node:fs'
import {componentHarness, loadFrontend} from './acceptanceHarness.mjs'

const {projectSelectOptions, explicitProjectIDs} = loadFrontend('../src/utils/projectOptions.ts')

test('同名项目用部门名称区分，名称唯一时保持简洁', () => {
  const options = projectSelectOptions([
    {id: 'a', name: '默认项目', department_name: '研发部'},
    {id: 'b', name: '默认项目', department_name: '运维部'},
    {id: 'c', name: '发布平台', department_name: '研发部'},
    {id: 'd', name: '默认项目'},
  ])
  assert.deepEqual(options, [
    {value: 'a', label: '默认项目（研发部）'},
    {value: 'b', label: '默认项目（运维部）'},
    {value: 'c', label: '发布平台'},
    {value: 'd', label: '默认项目'},
  ])
})

test('动态默认项目不参与手动分配，旧默认改成普通项目后按原名称保留', () => {
  const projects = [
    {id: 'global', name: '用户自定义兜底名称', is_default: true},
    {id: 'former-default', name: '默认项目', is_default: false},
    {id: 'disabled', name: '停用普通项目', is_default: false, is_active: false},
  ]
  assert.deepEqual(projectSelectOptions(projects), [
    {value: 'former-default', label: '默认项目'},
    {value: 'disabled', label: '停用普通项目'},
  ])
  assert.deepEqual(explicitProjectIDs(['global', 'former-default', 'disabled'], projects), ['former-default', 'disabled'])
  assert.deepEqual(explicitProjectIDs([], projects), [], '不把自动兜底写为手动成员')
  assert.deepEqual(explicitProjectIDs(['unreadable'], projects), ['unreadable'], '不静默清除未读取的既有普通项目，由后端核验')
})

for (const [view, collection, edit] of [
  ['AccessView', 'projects', 'editAccess'],
  ['OrganizationView', 'assignableProjects', 'openAccess'],
]) test(`${view}编辑及保存用户项目时不提交自动默认成员`, async t => {
  const h = componentHarness(`../src/views/${view}.vue`, {superuser: true})
  t.after(h.stop)
  h.auth.authorizationState = 'ready'
  h.state[collection].value = [
    {id: 'global', name: '自定义全局名称', is_default: true},
    {id: 'ordinary', name: '普通项目', is_default: false},
  ]
  h.state[edit]({id: 'user-a', username: 'member', role_ids: [], project_ids: ['global', 'ordinary'], permission_overrides: {allow: [], deny: []}})
  assert.deepEqual([...h.state.accessForm.project_ids], ['ordinary'])
  assert.deepEqual(h.state.projectOptions.value.map(item => item.value), ['ordinary'])
  // 即使旧表单残留默认 ID，提交也不得将动态成员固化。
  h.state.accessForm.project_ids.push('global')
  await h.state.saveAccess()
  const request = h.requests.find(item => item.method === 'put' && item.path === '/users/user-a/access')
  assert.ok(request, '应保存普通项目分配')
  assert.deepEqual(request.body.project_ids, ['ordinary'])
})

test('组织页项目目录的迟到响应不能跨操作者改写项目草稿', async t => {
  let resolve
  const h = componentHarness('../src/views/OrganizationView.vue', {
    superuser: true,
    api: {get: path => path.includes('/projects') ? new Promise(done => {resolve = done}) : Promise.resolve({data: {roles: [], permissions: []}})},
  })
  t.after(h.stop)
  h.auth.authorizationState = 'ready'
  const pending = h.state.loadAssignableProjects()
  h.auth.user.id = 'other-operator'
  h.state.accessForm.project_ids = ['other-project']
  resolve({data: {projects: [{id: 'other-project', name: '旧目录默认项目', is_default: true}]}})
  await pending
  assert.deepEqual(h.state.assignableProjects.value, [])
  assert.deepEqual([...h.state.accessForm.project_ids], ['other-project'])
  assert.deepEqual(h.notifications, [])
})

test('用户访问配置复用同一套项目选项，不各自拼接名称', () => {
  for (const file of ['../src/views/AccessView.vue', '../src/views/OrganizationView.vue']) {
    const source = readFileSync(new URL(file, import.meta.url), 'utf8')
    assert.match(source, /projectSelectOptions\(/, `${file} 未复用项目选项`)
    assert.doesNotMatch(source, /\{value:\s*item\.id,\s*label:\s*item\.name\}/, `${file} 仍在直接拼接项目名称`)
  }
})
