import assert from 'node:assert/strict'
import { test } from 'node:test'
import { reactive } from 'vue'
import { componentHarness } from './acceptanceHarness.mjs'

const settle = () => new Promise(resolve => setImmediate(resolve))
const group = { id:'dept/b', name:'产品部', is_active:true }
const project = (id, assigned=false, is_active=true) => ({id, name:id, assigned, is_active})
const catalog = [
  {...project('a',true), name:'服务', department_name:'产品部'},
  {...project('b'), name:'服务', department_name:'研发部'},
  project('c'), project('d',true,false), project('e',false,false),
  {...project('fallback'), is_default:true},
]
const writes = h => h.requests.filter(item=>item.method!=='get')
async function dialog(t, api={}, disabled=false){
  const props = reactive({ department:group, disabled })
  const h = componentHarness('../src/components/projects/DepartmentProjectsModal.vue',{
    props, api:{get: async()=>({data:{projects:catalog}}), ...api},
  })
  t.after(h.stop)
  await settle()
  return {...h,props}
}

test('部门节点只对可管理的目标显示项目分配，禁止普通管理员自行授予部门项目', async t => {
  for(const [superuser,codes,own,other] of [
    [false,['department.update'],false,false],
    [false,['project.member.update'],false,true],
    [true,[],true,true],
  ]){
    const h=componentHarness('../src/views/OrganizationView.vue',{codes,superuser})
    t.after(h.stop)
    const self={...group,id:h.auth.user.department_id}
    h.state.rows.value=[self,group]
    h.state.openDepartmentProjects(self)
    assert.equal(h.state.projectDepartment.value?.id===self.id,own)
    h.state.openDepartmentProjects(group)
    assert.equal(h.state.projectDepartment.value?.id===group.id,other)
    h.state.clearUserDrawers()
    assert.equal(h.state.projectDepartment.value,null)
    h.state.openDepartmentProjects({...group,id:'not-in-directory'})
    assert.equal(h.state.projectDepartment.value,null)
  }
})

test('同名项目按所属部门区分，筛选后仍保留选择，新增与移除多个项目仅确认一次',async t=>{
  const h=await dialog(t)
  assert.equal(h.requests[0].path,'/departments/dept%2Fb/projects')
  assert.deepEqual([...h.state.selected.value],['a','d'])
  assert.equal(h.state.labels.value.get('a'),'服务（产品部）')
  assert.equal(h.state.labels.value.get('b'),'服务（研发部）')
  assert.equal(h.state.labels.value.has('fallback'),false)
  for(const invalid of ['fallback','e','missing'])h.state.toggle(invalid,true)
  assert.equal(h.state.canSave.value,false)
  h.state.toggle('a',false)
  h.state.toggle('b',true)
  h.state.toggle('c',true)
  h.state.query.value='研发部'
  assert.deepEqual(h.state.visible.value.map(row=>row.id),['b'])
  assert.deepEqual(h.state.added.value.map(row=>row.id),['b','c'])
  assert.deepEqual(h.state.removed.value.map(row=>row.id),['a'])
  await h.state.save()
  assert.deepEqual(writes(h),[])
  h.state.requestSave()
  h.state.toggle('c',false)
  await Promise.all([h.state.save(),h.state.save()])
  assert.equal(writes(h).length,1)
  assert.deepEqual(writes(h)[0].body,{previous_project_ids:['a','d'],project_ids:['b','c','d']})
  assert.equal(writes(h)[0].path,h.requests[0].path)
  assert.deepEqual(h.events,[{name:'saved',args:[]}])
})

test('取消最后一个部门项目可保存空集合，停用的已有授权可取消并可在提交前反悔',async t=>{
  const h=await dialog(t)
  h.state.toggle('d',false)
  h.state.toggle('d',true)
  assert.equal(h.state.canSave.value,false)
  h.state.toggle('a',false)
  h.state.toggle('d',false)
  h.state.requestSave()
  await h.state.save()
  assert.deepEqual(writes(h)[0].body,{previous_project_ids:['a','d'],project_ids:[]})
})

test('按个人直授账号查找项目，直授名单不改变部门勾选或保存范围',async t=>{
  const projects=[
    {...project('direct'),direct_usernames:['reader']},
    {...project('both',true),direct_usernames:['reader','writer']},
    {...project('team',true),direct_usernames:[]},
  ]
  const h=await dialog(t,{get:async()=>({data:{projects}})})
  assert.deepEqual([...h.state.selected.value],['both','team'])
  h.state.query.value='READER'
  assert.deepEqual(h.state.visible.value.map(row=>row.id),['direct','both'])
  assert.equal(h.state.canSave.value,false)
  h.state.toggle('both',false)
  assert.deepEqual(h.state.visible.value[1].direct_usernames,['reader','writer'])
  h.state.requestSave()
  await h.state.save()
  assert.deepEqual(writes(h).map(r=>r.body),[{previous_project_ids:['both','team'],project_ids:['team']}])
})

test('冲突时保留草稿，禁止重复提交，显式重读后以最新项目集合为准',async t=>{
  let projects=catalog
  const h=await dialog(t,{get:async()=>({data:{projects}}),put:async()=>{throw Object.assign(new Error('授权变化'),{response:{status:409}})}})
  h.state.toggle('b',true)
  h.state.requestSave()
  await h.state.save()
  assert.equal(h.state.failure.value,'授权变化')
  assert.equal(h.state.reloadRequired.value,true)
  assert.deepEqual([...h.state.selected.value],['a','d','b'])
  h.state.requestSave()
  await h.state.save()
  assert.equal(writes(h).length,1)
  projects=[project('latest',true)]
  await h.state.load()
  assert.deepEqual([...h.state.selected.value],['latest'])
  assert.equal(h.state.reloadRequired.value,false)
  assert.equal(h.state.canSave.value,false)
})

test('失权时取消迟到响应和待提交的确认，不重放写操作',async t=>{
  let done
  const h=await dialog(t,{get:()=>new Promise(resolve=>{done=resolve})},true)
  assert.equal(h.requests.length,0)
  h.props.disabled=false
  h.props.disabled=true
  done({data:{projects:catalog}})
  await settle()
  assert.equal(h.state.projects.value.length,0)
  h.props.disabled=false
  done({data:{projects:catalog}})
  await settle()
  h.state.toggle('b',true)
  h.state.requestSave()
  h.props.disabled=true
  assert.equal(h.state.confirming.value,false)
  await h.state.save()
  assert.deepEqual(writes(h),[])
})

test('只继承部门项目时按需加载项目名称，保存账号权限不会复制为个人直授',async t=>{
  const h=componentHarness('../src/views/OrganizationView.vue',{superuser:true,api:{
    get:async path=>path.startsWith('/projects')?{data:{projects:catalog}}:{data:{}},
  }})
  t.after(h.stop)
  h.state.openAccess({id:'dev',username:'developer',project_ids:[],inherited_project_ids:['a','b']})
  await settle()
  assert.equal(h.requests.filter(item=>item.path==='/projects?scope=assignable').length,1)
  assert.deepEqual(h.state.accessForm.project_ids,[])
  await h.state.saveAccess()
  assert.equal('project_ids' in writes(h)[0].body,false)
  assert.equal('previous_project_ids' in writes(h)[0].body,false)
  assert.equal('inherited_project_ids' in writes(h)[0].body,false)
})

test('保存先触发权限复核时接受同一身份的已受理回执，不重放变更',async t=>{
  let reject
  const h=await dialog(t,{put:()=>new Promise((_,fail)=>{reject=fail})})
  h.state.toggle('b',true)
  h.state.requestSave()
  const pending=h.state.save()
  h.props.disabled=true
  reject(Object.assign(new Error('变更已受理'),{code:'EDO_MUTATION_ACKNOWLEDGED'}))
  await pending
  assert.equal(writes(h).length,1)
  assert.deepEqual(h.events,[{name:'saved',args:[]}])
  assert.equal(h.state.failure.value,'')
})
