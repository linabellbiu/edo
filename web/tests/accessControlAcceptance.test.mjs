import assert from 'node:assert/strict'
import {test} from 'node:test'
import {validate as validateUUID} from 'uuid'
import {componentHarness} from './acceptanceHarness.mjs'

const catalog=[
  {code:'application.read',scope:'project',group:'发布',resource:'application',resource_name:'应用',action:'read',action_name:'查看',name:'查看应用',description:'查看项目应用'},
  {code:'application.create',scope:'project',group:'发布',resource:'application',resource_name:'应用',action:'create',action_name:'创建',name:'创建应用',description:'创建项目应用'},
  {code:'user.read',scope:'platform',group:'安全',resource:'user',resource_name:'用户',action:'read',action_name:'查看',name:'查看用户',description:'查看用户'},
  {code:'user.delete',scope:'platform',group:'安全',resource:'user',resource_name:'用户',action:'delete',action_name:'删除',name:'删除用户',description:'删除用户',dangerous:true},
  {code:'role.update',scope:'platform',group:'安全',resource:'role',resource_name:'角色',action:'update',action_name:'修改',name:'修改角色',description:'修改角色'},
]
const role=(id,permissions=[])=>({id,name:id,display_name:'角色 '+id,description:'说明',permissions,in_use:false})
const user=(id='member')=>({id,username:id,nickname:'成员',department_id:'department-a',is_superuser:false,is_active:true,role_ids:[],permission_overrides:{allow:[],deny:[]},effective_permissions:[]})
function access(t,options={}) {
  const h=componentHarness('../src/views/AccessView.vue',{codes:['role.read','role.create','role.update','role.delete','user.read','user.update',...catalog.map(item=>item.code)],query:{view:'roles'},...options})
  h.state.permissions.value=structuredClone(catalog)
  t.after(h.stop)
  return h
}
const writes=h=>h.requests.filter(item=>item.method!=='get')

test('访问控制页签与数据读取逐项按权限决定，审计只读不会加载用户角色和凭据',async t=>{
  const h=access(t,{codes:['audit.read'],query:{view:'roles'},api:{get:async()=>({data:{audit_logs:[],total:0,page:1,limit:100,snapshot:''}})}})
  assert.deepEqual(h.state.tabs.value.map(item=>item.key),['audit'])
  assert.equal(h.state.active.value,'audit')
  await h.state.refresh()
  assert.deepEqual(h.requests.map(item=>item.path),['/audit-logs?page=1&limit=100'])
  assert.deepEqual(h.notifications,[])
  assert.deepEqual(h.state.users.value,[])
  assert.deepEqual(h.state.roles.value,[])
  assert.equal(h.state.canDelegatePermission('user.delete'),false)
})

test('创建角色提交原子权限集，成功后关闭并清空表单且刷新目录',async t=>{
  const h=access(t)
  h.state.editingRoleID.value='old';h.state.roleForm.permissions=['old.permission']
  h.state.createRole()
  assert.equal(h.state.roleFormOpen.value,true)
  assert.equal(validateUUID(h.state.roleForm.name),true)
  assert.deepEqual(h.state.roleForm.permissions,[])
  Object.assign(h.state.roleForm,{name:'reviewer',display_name:'审核员',description:'只读审核',permissions:['user.read']})
  await h.state.saveRole()
  assert.deepEqual(writes(h),[{method:'post',path:'/roles',body:{name:'reviewer',display_name:'审核员',description:'只读审核',permissions:['user.read']},options:undefined}])
  assert.equal(h.state.roleFormOpen.value,false)
  assert.equal(h.state.saving.value,false)
  assert.equal(h.state.roleForm.name,'')
  assert.deepEqual(h.state.roleForm.permissions,[])
  assert.ok(h.requests.some(item=>item.path==='/permissions'))
})

test('创建角色自动生成 UUID 角色标识并允许重新生成或用户修改，编辑已有角色不覆盖原标识',async t=>{
  const h=access(t)
  h.state.createRole()
  const generated=h.state.roleForm.name
  assert.equal(validateUUID(generated),true)
  h.state.regenerateRoleName()
  const regenerated=h.state.roleForm.name
  assert.equal(validateUUID(regenerated),true)
  assert.notEqual(regenerated,generated)
  h.state.roleForm.display_name='发布角色'
  await h.state.saveRole()
  assert.deepEqual(writes(h)[0],{method:'post',path:'/roles',body:{name:regenerated,display_name:'发布角色',description:'',permissions:[]},options:undefined})

  h.state.editRoleBasic(role('existing-role',['user.read']))
  h.state.regenerateRoleName()
  assert.equal(h.state.roleForm.name,'existing-role')
})

test('角色基本信息和权限保存使用独立接口，不互相覆盖字段',async t=>{
  const h=access(t),item=role('role-a',['user.read'])
  h.state.editRoleBasic(item)
  h.state.roleForm.display_name='新名称'
  h.state.roleForm.permissions.push('user.delete')
  assert.deepEqual(item.permissions,['user.read'])
  await h.state.saveRole()
  assert.deepEqual(writes(h)[0],{method:'patch',path:'/roles/role-a/basic',body:{name:'role-a',display_name:'新名称',description:'说明'},options:undefined})
  h.state.editRolePermissions(item)
  h.state.roleForm.permissions=['user.read','user.delete']
  await h.state.saveRole()
  assert.deepEqual(writes(h)[1],{method:'put',path:'/roles/role-a/permissions',body:{permissions:['user.read','user.delete']},options:undefined})
})

test('角色保存被拒绝时保留抽屉及当前输入，不显示成功消息',async t=>{
  const h=access(t,{api:{put:async()=>{throw new Error('权限已变化')}}})
  h.state.editRolePermissions(role('role-a',['user.read']))
  h.state.roleForm.permissions=['user.read','user.delete']
  await h.state.saveRole()
  assert.equal(h.state.roleFormOpen.value,true)
  assert.deepEqual(h.state.roleForm.permissions,['user.read','user.delete'])
  assert.equal(h.state.saving.value,false)
  assert.deepEqual(h.notifications,[{kind:'error',value:'权限已变化'}])
})

// 同步实际目录组件的选择事件到角色表单，验证筛选后的保存内容。
function roleCatalog(t, page) {
  const child = componentHarness('../src/components/PermissionCatalog.vue', {props:{
    get rows() { return page.roleRows.value },
    get disabled() { return page.saving.value },
    canDelegate:page.canDelegatePermission,
  }})
  t.after(child.stop)
  const s = child.state
  const toggle = (rows, checked) => {
    s.toggle(rows, checked)
    for (const event of child.events.splice(0)) {
      assert.equal(event.name, 'toggle')
      page.toggleRolePermissions(...event.args)
    }
  }
  return { ...s, toggle }
}

test('权限分组批量勾选只改变可委派项，半选状态正确且不修改原角色',t=>{
  const {state:page}=access(t,{codes:['role.update','user.read']})
  const s=roleCatalog(t,page)
  const resource=()=>s.visibleGroups.value[1].resources[0]
  assert.equal(resource().checked,false)
  s.toggle(resource().items,true)
  assert.deepEqual(page.roleForm.permissions,['user.read'])
  assert.equal(resource().checked,true)
  assert.equal(resource().partial,false)
  s.toggle(resource().items,false)
  assert.deepEqual(page.roleForm.permissions,[])
  const project=()=>s.visibleGroups.value[0].resources[0]
  assert.equal(project().checked,false)
  s.toggle([project().items[0]],true)
  assert.equal(project().partial,true)
  s.toggle(project().items,true)
  assert.deepEqual(page.roleForm.permissions,['application.read','application.create'])
})

test('角色权限目录、勾选状态和搜索取交集，重新创建或编辑时重置筛选',t=>{
  const {state:page}=access(t)
  let s=roleCatalog(t,page)
  const visible=()=>s.visibleGroups.value.flatMap(group=>
    group.resources.flatMap(resource=>resource.items.map(row=>row.item.code)))
  const item=role('reviewer',['application.read','user.read','role.update'])
  page.editRolePermissions(item)
  s.filter.value='checked'
  assert.deepEqual(visible(),item.permissions)
  s.query.value='  READ  '
  assert.deepEqual(visible(),['application.read','user.read'])
  s.groupName.value='安全'
  assert.deepEqual(visible(),['user.read'])
  s.filter.value='unchecked'
  assert.deepEqual(s.visibleGroups.value,[])
  s.query.value='用户'
  assert.deepEqual(visible(),['user.delete'])
  s.groupName.value='发布'
  s.query.value='项目应用'
  assert.deepEqual(visible(),['application.create'])
  s.toggle(page.roleRows.value.filter(row=>row.item.code==='application.create'),true)
  assert.deepEqual(visible(),[])
  s.filter.value='checked'
  assert.deepEqual(visible(),['application.read','application.create'])
  s.toggle(page.roleRows.value.filter(row=>row.item.code==='application.read'),false)
  assert.deepEqual(visible(),['application.create'])

  for (const open of [()=>page.createRole(),()=>page.editRolePermissions(item)]) {
    s.groupName.value='安全'
    s.resourceKey.value='user'
    s.filter.value='checked'
    s.query.value='用户'
    open()
    s=roleCatalog(t,page)
    assert.equal(s.groupName.value,'')
    assert.equal(s.resourceKey.value,'')
    assert.equal(s.filter.value,'all')
    assert.equal(s.query.value,'')
    assert.deepEqual(visible(),catalog.map(permission=>permission.code))
  }
})

test('权限目录按组展开资源，筛选无匹配项仍保留导航，返回上级或全部时清除资源范围',t=>{
  const {state:page}=access(t)
  const s=roleCatalog(t,page)
  const directory=()=>s.directory.value.map(entry=>[entry.group,entry.resource])
  const select=(group,resource='')=>{
    const index=s.directory.value.findIndex(entry=>entry.group===group && entry.resource===resource)
    assert.notEqual(index,-1)
    s.selectDirectory(index)
    assert.equal(s.groupName.value,group)
    assert.equal(s.resourceKey.value,resource)
  }
  const resources=()=>s.visibleGroups.value.flatMap(group=>group.resources.map(entry=>entry.key))
  page.editRolePermissions(role('operator',['application.read','role.update']))
  const top=[['',''],['发布',''],['安全','']]
  assert.deepEqual(directory(),top)
  select('安全')
  const expanded=[...top,['安全','user'],['安全','role']]
  assert.deepEqual(directory(),expanded)
  select('安全','user')
  assert.deepEqual(directory(),expanded)
  assert.deepEqual(resources(),['user'])
  s.filter.value='checked'
  assert.deepEqual(resources(),[])
  assert.deepEqual(directory(),expanded)
  assert.deepEqual(s.directory.value.map(entry=>entry.count),[2,1,1,0,1])
  select('安全')
  assert.deepEqual(resources(),['role'])
  s.filter.value='all'
  select('安全','user')
  select('发布')
  assert.deepEqual(directory(),top)
  assert.deepEqual(resources(),['application'])
  select('安全')
  select('安全','user')
  select('')
  assert.deepEqual(resources(),['application','user','role'])
  assert.deepEqual(page.roleForm.permissions,['application.read','role.update'])
})

test('筛选后按资源勾选或取消只改变当前匹配项，切换目录并保存保留隐藏权限',async t=>{
  const h=access(t),page=h.state,s=roleCatalog(t,page)
  const item=role('editor',['application.read','application.create','user.read'])
  page.editRolePermissions(item)
  s.groupName.value='发布'
  s.filter.value='checked'
  s.query.value='查看'
  s.toggle(s.visibleGroups.value[0].resources[0].items,false)
  assert.deepEqual(s.visibleGroups.value,[])
  assert.deepEqual(page.roleForm.permissions,['application.create','user.read'])
  s.groupName.value='安全'
  s.query.value='用户'
  s.filter.value='unchecked'
  const users=s.visibleGroups.value[0].resources[0]
  assert.deepEqual(users.items.map(row=>row.item.code),['user.delete'])
  s.toggle(users.items,true)
  assert.deepEqual(s.visibleGroups.value,[])
  assert.deepEqual(item.permissions,['application.read','application.create','user.read'])
  assert.deepEqual(writes(h),[])
  await page.saveRole()
  assert.deepEqual(writes(h),[{method:'put',path:'/roles/editor/permissions',
    body:{permissions:['application.create','user.read','user.delete']},options:undefined}])
})

test('未勾选权限中单项和批量操作都遵守委派范围',t=>{
  const {state:page}=access(t,{codes:['role.create','user.read']})
  const s=roleCatalog(t,page)
  page.createRole()
  s.groupName.value='安全'
  s.filter.value='unchecked'
  s.query.value='用户'
  s.toggle(page.roleRows.value.filter(row=>row.item.code==='user.delete'),true)
  assert.deepEqual(page.roleForm.permissions,[])
  s.toggle(s.visibleGroups.value[0].resources[0].items,true)
  assert.deepEqual(page.roleForm.permissions,['user.read'])
  const remaining=s.visibleGroups.value[0].resources[0]
  assert.deepEqual(remaining.items.map(row=>row.item.code),['user.delete'])
  assert.equal(remaining.disabled,true)
  assert.equal(remaining.checked,false)
  assert.equal(remaining.partial,false)
})

test('角色选项保留项目权限角色并排除超出可委派范围的平台角色，自身访问不可提升',t=>{
  const h=access(t,{codes:['user.update','user.read']})
  h.state.roles.value=[role('platform',['user.read']),role('project',['application.read']),role('too-strong',['user.delete'])]
  assert.deepEqual(h.state.delegableRoleOptions.value.map(item=>[item.value,item.disabled]),[['platform',false],['project',false],['too-strong',true]])
  assert.equal(h.state.canManageUserAccess({...user('operator'),role_ids:['platform']}),false)
  assert.equal(h.state.canManageUserAccess({...user(),role_ids:['platform']}),true)
  assert.equal(h.state.canManageUserAccess({...user(),role_ids:['project']}),true)
  assert.equal(h.state.canManageUserAccess({...user(),role_ids:['too-strong']}),false)
  assert.equal(h.state.canManageRolePermissions(role('too-strong',['user.delete'])),false)
})

test('用户级拒绝优先于角色允许，继承不产生额外规则，权限覆盖原子提交',async t=>{
  const h=access(t)
  h.state.roles.value=[role('reader',['user.read']),role('manager',['user.delete'])]
  const target={...user(),role_ids:['reader'],permission_overrides:{allow:['role.update'],deny:['user.read']}}
  h.state.editAccess(target)
  const permission=code=>h.state.accessRows.value.find(row=>row.item.code===code)
  assert.deepEqual(permission('user.read').roles,['角色 reader'])
  assert.equal(permission('user.read').allowed,false)
  assert.equal(permission('role.update').allowed,true)
  h.state.accessForm.role_ids.push('manager')
  assert.deepEqual(target.role_ids,['reader'])
  h.state.accessForm.effects['role.update']='inherit'
  assert.equal(permission('role.update').allowed,false)
  assert.equal(permission('role.update').changed,true)
  assert.equal(permission('user.delete').allowed,true)
  assert.equal(permission('user.read').effect,'deny')
  await h.state.saveAccess()
  assert.deepEqual(writes(h)[0],{method:'put',path:'/users/member/access',body:{role_ids:['reader','manager'],allow:[],deny:['user.read']},options:undefined})
  assert.equal(h.state.accessOpen.value,false)
})

test('用户权限保存失败保留目标用户和覆盖草稿，不关闭抽屉',async t=>{
  const h=access(t,{api:{put:async()=>{throw new Error('不能修改该用户')}}})
  h.state.editAccess(user('exact-user'))
  h.state.accessForm.effects['user.read']='deny'
  await h.state.saveAccess()
  assert.equal(h.state.accessOpen.value,true)
  assert.equal(h.state.editingUser.value.id,'exact-user')
  assert.equal(h.state.accessForm.effects['user.read'],'deny')
  assert.equal(h.state.saving.value,false)
  assert.deepEqual(h.notifications,[{kind:'error',value:'不能修改该用户'}])
})

test('角色删除先确认并禁止仍在使用的角色，成功才刷新角色列表',async t=>{
  const h=access(t)
  h.state.removeRole({...role('busy'),in_use:true,visible_member_count:2})
  assert.equal(h.confirmations[0].okButtonProps.disabled,true)
  assert.equal(writes(h).length,0)
  h.state.removeRole(role('unused'))
  assert.equal(h.confirmations[1].okButtonProps.disabled,false)
  await h.confirmations[1].onOk()
  assert.equal(writes(h)[0].path,'/roles/unused')
  assert.equal(writes(h)[0].method,'delete')
})

test('用户停用与删除分别确认，接口失败向确认层抛出且不显示成功',async t=>{
  const h=componentHarness('../src/views/OrganizationView.vue',{codes:['user.read','user.update','user.delete'],api:{delete:async()=>{throw new Error('用户仍被引用')},patch:async()=>{throw new Error('禁止修改用户')}}})
  t.after(h.stop)
  h.state.removeUser(user('exact-user'))
  assert.equal(writes(h).length,0)
  await assert.rejects(h.confirmations[0].onOk(),/用户仍被引用/)
  h.state.toggleUser(user('exact-user'))
  await assert.rejects(h.confirmations[1].onOk(),/禁止修改用户/)
  assert.deepEqual(writes(h).map(item=>[item.method,item.path,item.body]),[['delete','/users/exact-user',undefined],['patch','/users/exact-user/status',{active:false}]])
  assert.equal(h.notifications.some(item=>item.kind==='success'),false)
})

test('创建用户采用操作者部门，分页加载完整成员后角色和状态筛选组合生效',async t=>{
  const first=Array.from({length:200},(_,i)=>({...user('member-'+i),nickname:'成员'+i,department_name:'研发',role_ids:i===0?['reader']:[],role_names:i===0?{reader:'只读'}:{}}))
  const last={...user('last'),nickname:'最后一位',is_active:false,department_name:'财务',role_ids:['reader'],role_names:{reader:'只读'}}
  const h=componentHarness('../src/views/OrganizationView.vue',{codes:['user.read','user.create'],api:{get:async(path,config)=>path==='/users'?{data:{users:config?.params?.offset===0?first:[last]}}:{data:{departments:[{id:'department-a',name:'研发',parent_id:'',member_count:201,is_default:true}]}}}})
  t.after(h.stop)
  await h.state.load()
  assert.equal(h.state.members.value.length,201)
  assert.deepEqual(h.requests.filter(item=>item.path==='/users').map(item=>item.body.params),[{limit:200,offset:0},{limit:200,offset:200}])
  h.state.userRoleID.value='reader';h.state.userStatus.value='inactive';h.state.memberQuery.value='最后'
  assert.deepEqual(h.state.filteredMembers.value.map(item=>item.id),['last'])
  h.state.openCreateUser()
  assert.equal(h.state.createUserForm.department_id,'department-a')
})
