import assert from 'node:assert/strict'
import { test } from 'node:test'
import { componentHarness } from './acceptanceHarness.mjs'

const department = {id:'team', name:'研发'}
const roles = [
  {id:'dev',display_name:'开发',permissions:['app.read']},
  {id:'ops',display_name:'运维',permissions:['app.update']},
]
const permissions = ['app.read','app.update','app.delete','app.create'].map(code=>({code,scope:'project'}))
const initial = {role_ids:['dev'], permission_overrides:{allow:['app.create'],deny:['app.delete']}, revision:'v1'}
const path = '/departments/team/access'
const member = {id:'member',username:'reader',department_id:department.id,
  role_names:{dev:'开发',ops:'运维'},role_ids:['ops'],permission_overrides:{allow:['app.delete'],deny:['app.read']},
  inherited_role_ids:initial.role_ids,inherited_permission_overrides:initial.permission_overrides}
const settle = () => new Promise(resolve=>setImmediate(resolve))
const writes = h => h.requests.filter(item=>item.method!=='get')

function organization(t, api={}, superuser=true) {
  const h=componentHarness('../src/views/OrganizationView.vue',{
    superuser, codes:['department.update','user.update','role.update'],
    api:{get:async url=>({data:structuredClone({
      '/departments':{departments:[department]},'/users':{users:[member]},'/roles':{roles},'/permissions':{permissions},
      [path]:initial,
    }[url] ?? {})}),...api},
  })
  t.after(h.stop)
  h.state.rows.value=[department]
  return h
}

test('部门角色多选与单独权限一起按版本保存，不涉及个人或项目',async t=>{
  const h=organization(t), s=h.state
  s.openDepartmentAccess(department)
  await settle()
  assert.deepEqual(s.accessForm.role_ids,['dev'])
  assert.deepEqual(s.accessRows.value.filter(row=>row.allowed).map(row=>row.item.code),['app.read','app.create'])
  s.accessForm.role_ids.push('ops')
  assert.deepEqual(s.accessSubject.value.role_ids,['dev'])
  assert.equal(s.accessRows.value.find(row=>row.item.code==='app.update').allowed,true)
  s.accessForm.effects['app.read']='deny'
  await s.saveAccess()
  assert.deepEqual(writes(h),[{method:'put',path,body:{revision:'v1',role_ids:['dev','ops'],
    permission_overrides:{allow:['app.create'],deny:['app.delete','app.read']}},options:undefined}])
  assert.equal(s.accessOpen.value,false)
  assert.ok(h.requests.some(r=>r.path==='/users'))
  assert.ok(!h.requests.some(r=>r.path.startsWith('/projects')))
})

test('清空部门授权显式提交空数组，冲突后关闭旧草稿，不重复提交',async t=>{
  const h=organization(t,{put:async()=>{throw {response:{status:409,data:{code:'department_access_conflict'}}}}})
  h.state.openDepartmentAccess(department)
  await settle()
  h.state.accessForm.role_ids=[]
  h.state.accessForm.effects={}
  await h.state.saveAccess()
  await h.state.saveAccess()
  assert.equal(writes(h).length,1)
  assert.deepEqual(writes(h)[0].body,{revision:'v1',role_ids:[],permission_overrides:{allow:[],deny:[]}})
  assert.equal(h.notifications.at(-1).value,'memberAccess.departmentConflict')
})

test('部门授权已保存但成员停用时明确报错，不能当成版本冲突重新提交',async t=>{
  const h=organization(t,{put:async()=>{throw {message:'保存后成员已停用',response:{status:409,data:{code:'department_access_saved_members_disabled'}}}}})
  h.state.openDepartmentAccess(department)
  await settle()
  h.state.accessForm.role_ids=[]
  await h.state.saveAccess()
  assert.equal(h.state.accessOpen.value,false)
  assert.deepEqual(h.notifications.at(-1),{kind:'error',value:'保存后成员已停用'})
})

test('非超管不能管理部门授权，成员继承的角色与单项允许同样核对委派范围',t=>{
  const h=organization(t,{},false)
  h.state.openDepartmentAccess(department)
  assert.equal(h.state.canManageDepartmentAccess.value,false)
  assert.deepEqual(h.requests,[])
  h.state.roles.value=[...roles,{id:'admin',display_name:'管理',permissions:['user.delete']}]
  h.state.permissions.value=permissions
  assert.equal(h.state.canManageUserAccess(member),true)
  assert.equal(h.state.canManageUserAccess({...member,inherited_role_ids:['admin']}),false)
  assert.equal(h.state.canManageUserAccess({...member,inherited_permission_overrides:{allow:['user.delete'],deny:[]}}),false)
})

test('部门授权迟到响应不能写入后续成员草稿，未加载完成禁止保存',async t=>{
  let finish
  const h=organization(t,{get:async url=>url===path?new Promise(resolve=>{finish=resolve}):{data:{roles,permissions}}})
  h.state.openDepartmentAccess(department)
  await settle()
  await h.state.saveAccess()
  assert.deepEqual(writes(h),[])
  h.state.closeAccess()
  h.state.openAccess(member)
  finish({data:initial})
  await settle()
  assert.equal(h.state.accessSubject.value.id,member.id)
  assert.deepEqual(h.state.accessForm.role_ids,['ops'])
  assert.equal(h.state.departmentAccess.value,null)
})

test('成员角色搜索含部门继承，权限预览合并，两层禁止优先且仅提交个人规则',async t=>{
  const h=organization(t), s=h.state
  await s.load()
  s.userRoleID.value='dev'
  s.memberQuery.value='开发'
  assert.deepEqual(s.filteredMembers.value.map(item=>item.id),['member'])
  assert.equal(s.userRoleLabels.value.get('member').find(role=>role.id==='dev').inherited,true)
  s.openAccess(member)
  await settle()
  assert.deepEqual(s.accessForm.role_ids,['ops'])
  assert.deepEqual(s.accessRows.value.filter(row=>row.allowed).map(row=>row.item.code),['app.update','app.create'])
  assert.ok(s.accessRows.value.every(row=>!row.changed))
  s.accessForm.effects['app.delete']='inherit'
  await s.saveAccess()
  assert.deepEqual(writes(h)[0].body,{role_ids:['ops'],allow:[],deny:['app.read']})
})

test('角色关联成员包含继承，同一角色由两个来源授予时成员不重复',t=>{
  const h=componentHarness('../src/views/AccessView.vue',{superuser:true})
  t.after(h.stop)
  h.state.memberContext.id='dev'
  h.state.users.value=[member,{...member,id:'both',role_ids:['dev']}]
  assert.deepEqual(h.state.associatedUsers.value.map(item=>item.id),['member','both'])
})
