import assert from 'node:assert/strict'
import {test} from 'node:test'
import {readFileSync} from 'node:fs'
import {componentHarness, loadFrontend} from './acceptanceHarness.mjs'

const {projectSelectOptions, explicitProjectIDs, directProjectChange, isUserProjectsConflict} = loadFrontend('../src/utils/projectOptions.ts')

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

test('个人直授按集合比较，保留撤销最后一个直授时的空数组，仅识别直授冲突', () => {
  assert.deepEqual(directProjectChange(['b', 'a'], ['a', 'b', 'a'], []), {})
  assert.deepEqual(directProjectChange(['a'], [], []), {previous_project_ids:['a'], project_ids:[]})
  assert.deepEqual(directProjectChange(undefined, ['b'], []), {previous_project_ids:[], project_ids:['b']})
  assert.equal(isUserProjectsConflict({response:{status:409, data:{code:'project_last_owner'}}}), false)
})

const accessEditors = [
  ['AccessView', 'projects', 'editAccess'],
  ['OrganizationView', 'assignableProjects', 'openAccess'],
]
for (const [view, collection, edit] of accessEditors) test(`${view}编辑直授项目只提交原始与目标直授，不包含自动默认和部门继承`, async t => {
  const h = componentHarness(`../src/views/${view}.vue`, {superuser: true})
  t.after(h.stop)
  h.auth.authorizationState = 'ready'
  h.state[collection].value = [
    {id: 'global', name: '自定义全局名称', is_default: true},
    {id: 'ordinary', name: '普通项目', is_default: false},
    {id: 'inherited', name: '继承项目'},
    {id: 'new', name: '新项目'},
  ]
  h.state[edit]({id: 'user-a', username: 'member', role_ids: [], project_ids: ['global', 'ordinary'], inherited_project_ids: ['ordinary', 'inherited'], permission_overrides: {allow: [], deny: []}})
  assert.deepEqual([...h.state.accessForm.project_ids], ['ordinary'])
  assert.deepEqual(h.state.projectOptions.value.map(item => item.value), ['ordinary', 'inherited', 'new'])
  // 即使旧表单残留默认 ID，提交也不得将动态成员固化。
  h.state.accessForm.project_ids.push('global', 'new')
  await h.state.saveAccess()
  const request = h.requests.find(item => item.method === 'put' && item.path === '/users/user-a/access')
  assert.ok(request, '应保存普通项目分配')
  assert.deepEqual(request.body.previous_project_ids, ['ordinary'])
  assert.deepEqual(request.body.project_ids, ['new', 'ordinary'])
})

for (const [view, collection, edit] of accessEditors) test(`${view}仅改角色不重写他人可能已撤销的个人直授`, async t => {
  const h = componentHarness(`../src/views/${view}.vue`, {superuser:true})
  t.after(h.stop)
  h.state[collection].value = [{id:'a',name:'研发'}, {id:'b',name:'测试'}]
  h.state[edit]({id:'user-a', username:'member', role_ids:[], project_ids:['a','b'], permission_overrides:{allow:[], deny:[]}})
  h.state.accessForm.project_ids.reverse()
  h.state.accessForm.role_ids.push('reader')
  await h.state.saveAccess()
  assert.deepEqual(h.requests.find(item=>item.method==='put').body, {role_ids:['reader'], allow:[], deny:[]})
})

for (const [view, collection, edit] of accessEditors) test(`${view}直授并发变更后重新读取成员，失效表单不能重放，重新打开后看到最新授权`, async t => {
  const before = {id:'user-a', username:'member', role_ids:[], project_ids:['old'], permission_overrides:{allow:[], deny:[]}}
  const latest = {...before, project_ids:['new'], inherited_project_ids:['inherited']}
  const catalog = [{id:'old',name:'旧项目'}, {id:'new',name:'新项目'}, {id:'inherited',name:'部门项目'}]
  const h = componentHarness(`../src/views/${view}.vue`, {superuser:true, api:{
    get:async path=>({data:path.startsWith('/users')?{users:[latest]}:path.startsWith('/projects')?{projects:catalog}:{}}),
    put:async()=>{throw {response:{status:409, data:{code:'user_projects_conflict'}}}},
  }})
  t.after(h.stop)
  h.state[collection].value = catalog
  h.state[edit](before)
  h.state.accessForm.project_ids = []
  await h.state.saveAccess()
  assert.equal(h.state.accessOpen.value,false)
  assert.equal(h.state.editingUser.value,null)
  assert.deepEqual(h.notifications,[{kind:'warning',value:'memberAccess.projectsConflict'}])
  await h.state.saveAccess()
  const writes=h.requests.filter(item=>item.method==='put')
  assert.equal(writes.length,1)
  assert.deepEqual(writes[0].body.project_ids,[])
  assert.deepEqual(writes[0].body.previous_project_ids,['old'])
  const members = h.state.members ?? h.state.users
  h.state[edit](members.value[0])
  await new Promise(resolve=>setImmediate(resolve))
  assert.deepEqual([...h.state.accessForm.project_ids], ['new'])
  assert.deepEqual([...h.state.editingUser.value.inherited_project_ids], ['inherited'])
  assert.equal(h.state.projectOptions.value.find(item=>item.value==='inherited').label,'部门项目')
})

test('角色页个人直授保存已受理时关闭旧表单，授权复核不应重放写操作', async t => {
  const h = componentHarness('../src/views/AccessView.vue', {superuser:true, api:{
    put:async()=>{throw Object.assign(new Error('已受理'),{code:'EDO_MUTATION_ACKNOWLEDGED'})},
  }})
  t.after(h.stop)
  h.state.editAccess({id:'user-a', username:'member', role_ids:[], project_ids:[], permission_overrides:{allow:[], deny:[]}})
  h.state.accessForm.project_ids = ['new']
  await h.state.saveAccess()
  assert.equal(h.state.accessOpen.value,false)
  assert.equal(h.state.editingUser.value,null)
  await h.state.saveAccess()
  assert.equal(h.requests.filter(item=>item.method==='put').length,1)
  assert.deepEqual(h.notifications,[{kind:'info',value:'已受理'}])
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
