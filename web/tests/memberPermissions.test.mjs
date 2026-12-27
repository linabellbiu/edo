import assert from 'node:assert/strict'
import {test} from 'node:test'
import {reactive, nextTick} from 'vue'
import {componentHarness, loadFrontend} from './acceptanceHarness.mjs'

const {permissionRows, matchesPermission} = loadFrontend('../src/utils/memberPermissions.ts')

const catalog = [
  {code: 'repo.read', name: '查看仓库', group: '持续交付', resource: 'repository', resource_name: '代码仓库', action: 'read', action_name: '浏览', description: '检查同步状态', scope: 'project'},
  {code: 'repo.write', name: '修改仓库', scope: 'project'},
  {code: 'repo.delete', name: '删除仓库', scope: 'project', dangerous: true},
  {code: 'user.read', name: '查看成员', scope: 'platform'},
]
const roles = [
  {id: 'dev', display_name: '开发', permissions: ['repo.read', 'repo.read']},
  {id: 'dev2', display_name: '开发', permissions: ['repo.read']},
  {id: 'ops', display_name: '运维', permissions: ['repo.read', 'repo.write']},
]

test('合并所选角色，按目录顺序列出来源，调整选择顺序不算修改', () => {
  const rows = permissionRows(catalog, roles, ['ops', 'dev', 'dev'], {}, {role_ids: ['dev', 'ops']})
  assert.deepEqual(rows.map(row => row.item), catalog)
  assert.deepEqual(rows.map(row => row.roles), [['开发', '运维'], ['运维'], [], []])
  assert.deepEqual(rows.map(row => row.allowed), [true, true, false, false])
  assert.ok(rows.every(row => !row.changed && row.effect === 'inherit'))
})

test('同名角色不重复展示，来源按角色 ID 区分，个人禁止优先于角色授权', () => {
  const original = {role_ids: ['dev', 'ops'], permission_overrides: {allow: ['repo.write'], deny: ['repo.write']}}
  const [read, write] = permissionRows(catalog, roles, ['dev2', 'ops'], {'repo.write': 'deny'}, original)
  assert.deepEqual(read.beforeRoles, read.roles)
  assert.ok(read.allowed && read.beforeAllowed && read.changed)
  assert.equal(write.beforeEffect, 'deny')
  assert.ok(!write.allowed && !write.beforeAllowed && !write.changed)
  const [both] = permissionRows(catalog, roles, ['dev', 'dev2'], {}, {})
  assert.deepEqual(both.roles, ['开发'])
})

test('撤销个人设置后跟随新角色，即使允许结果未变也保留个人设置变化', () => {
  const original = {role_ids: ['dev'], permission_overrides: {allow: ['repo.read', 'user.read'], deny: ['repo.write']}}
  const [read, write, remove, user] = permissionRows(catalog, roles, ['dev', 'ops'], {'repo.delete': 'allow', 'user.read': 'inherit'}, original)
  assert.ok(read.allowed && read.beforeAllowed && read.changed)
  assert.equal(read.beforeEffect, 'allow')
  assert.equal(read.effect, 'inherit')
  assert.ok(!write.beforeAllowed && write.allowed && write.changed)
  assert.deepEqual(write.roles, ['运维'])
  assert.ok(remove.allowed && !remove.beforeAllowed && remove.item.dangerous && remove.changed)
  assert.ok(user.beforeAllowed && !user.allowed && user.changed)
  const [pinned] = permissionRows(catalog, roles, ['dev'], {'repo.read': 'allow'}, {role_ids: ['dev']})
  assert.ok(pinned.allowed && pinned.beforeAllowed && pinned.changed)
})

test('保留目录外的保存项、角色授权和新增个人设置，不推断所属范围', () => {
  const hidden = [
    {id: 'old', display_name: '旧角色', permissions: ['old.read']},
    {id: 'new', display_name: '', name: 'new-role', permissions: ['new.read']},
    {id: 'unused', display_name: '无关角色', permissions: ['unused.read']},
  ]
  const original = {role_ids: ['old'], permission_overrides: {allow: ['old.allow'], deny: ['old.deny']}}
  const effects = {'old.deny': 'deny', 'new.allow': 'allow', 'unused': 'inherit'}
  const rows = permissionRows([], hidden, ['new'], effects, original)
  assert.deepEqual(rows.map(row => row.item.code).sort(), ['new.allow', 'new.read', 'old.allow', 'old.deny', 'old.read'])
  assert.ok(rows.every(row => row.item.unknown && row.item.scope === undefined))
  assert.deepEqual(rows.find(row => row.item.code === 'new.read').roles, ['new-role'])
  assert.deepEqual(rows.filter(row => !row.changed).map(row => row.item.code), ['old.deny'])
})

test('按名称、说明、编码、资源、分组及修改前后的角色查找，忽略首尾空白和英文大小写', () => {
  const [read] = permissionRows(catalog, roles, ['ops'], {}, {role_ids: ['dev']})
  for (const query of ['  ', ' 查看仓库 ', 'REPO.READ', 'Repository', '代码仓库', '同步状态', '持续交付', '浏览', '运维', '开发']) {
    assert.equal(matchesPermission(read, query), true, query)
  }
  assert.equal(matchesPermission(read, '删除仓库'), false)
})

function drawer(t, extra = {}) {
  const props = reactive({
    member: {id:'member', username:'alice', role_ids:['dev']},
    rows: permissionRows(catalog, roles, ['dev'], {}, {role_ids:['dev']}),
    roleIds: ['dev'], projectIds: ['project'], originalProjects: ['project'],
    projectOptions: [{value:'project', label:'发布平台'}], roleOptions: [{value:'dev', label:'开发'}],
    canDelegate: code => code !== 'user.read', disabled:false, saving:false, loading:false, catalogReady:true,
    ...extra,
  })
  const h = componentHarness('../src/components/MemberAccessDrawer.vue', {props})
  t.after(h.stop)
  return {...h, props}
}

test('个人设置不能授予超出委派范围的权限，保存及权限复核期间锁定编辑', t => {
  const {state, props, events} = drawer(t)
  const member = props.rows.find(row => row.item.code === 'user.read')
  assert.equal(state.options(member).find(option => option.value === 'allow').disabled, true)
  state.setEffect(member, 'allow')
  state.setEffect(member, 'forged')
  state.setEffect({...member, item:{code:'old', unknown:true}}, 'allow')
  state.requestSave()
  assert.deepEqual(events, [])
  for (const key of ['saving','disabled','loading','catalogReady']) {
    props[key] = !props[key]
    state.setEffect(member, 'deny')
    assert.deepEqual(events, [])
    props[key] = !props[key]
  }
  state.setEffect(member, 'deny')
  state.setEffect(member, 'inherit')
  assert.deepEqual(events, [{name:'effect', args:['user.read','deny']}, {name:'effect', args:['user.read','inherit']}])
})

function memberCatalog(t, {state, props}) {
  const h = componentHarness('../src/components/PermissionCatalog.vue', {props: {
    get rows() { return props.rows },
    get disabled() { return state.locked.value },
    canDelegate: props.canDelegate,
    matches: state.matches,
  }})
  t.after(h.stop)
  state.catalog.value = {resetFilters:h.state.resetFilters}
  const visible = () => h.state.visibleGroups.value.flatMap(group =>
    group.resources.flatMap(resource => resource.items.map(row => row.item.code)))
  return {...h, visible}
}

test('共用目录按勾选、资源、范围及来源筛选，查看变更展示全部修改和高风险授权', t => {
  const rows = permissionRows(catalog, roles, ['dev'], {'repo.delete':'allow'}, {
    role_ids:['dev'], permission_overrides:{allow:[],deny:['repo.read']},
  })
  const member = drawer(t, {rows})
  const {state} = member
  const {state:browser, visible} = memberCatalog(t, member)
  assert.equal(state.selectedCount.value, 2)
  assert.equal(state.personalCount.value, 1)
  browser.filter.value = 'checked'
  assert.deepEqual(visible(), ['repo.read', 'repo.delete'])
  browser.filter.value = 'unchecked'
  assert.deepEqual(visible(), ['repo.write', 'user.read'])
  state.selectView('personal')
  assert.deepEqual(visible(), ['repo.delete'])
  assert.equal(browser.details.value, true)
  state.selectView('personal')
  assert.equal(state.newRisks.value[0].item.code, 'repo.delete')
  assert.equal(state.liftedDenials.value[0].item.code, 'repo.read')
  state.scope.value = 'platform'
  assert.deepEqual(visible(), ['user.read'])
  browser.resourceKey.value = 'repository'
  assert.equal(visible().length, 0)
  state.scope.value = 'project'
  browser.query.value = '开发'
  assert.deepEqual(visible(), ['repo.read'])
  state.selectView('changed')
  assert.deepEqual(visible(), ['repo.read','repo.delete'])
  assert.equal(browser.details.value, true)
})

test('成员勾选只提交与角色不同的规则，勾回原状态保留原有个人设置', t => {
  const original = {role_ids:['dev'], permission_overrides:{allow:['repo.read'],deny:['repo.delete']}}
  const effects = {'repo.read':'allow', 'repo.delete':'deny'}
  const rows = () => permissionRows(catalog, roles, ['dev'], effects, original)
  const member = drawer(t, {rows:rows()})
  const {state, props, events} = member
  const toggle = (code, checked, expected) => {
    state.togglePermissions([code],checked)
    assert.deepEqual(events.splice(0), [{name:'effect',args:[code,expected]}])
    effects[code] = expected
    props.rows = rows()
  }
  toggle('repo.read',false,'deny')
  toggle('repo.read',true,'allow')
  toggle('repo.delete',true,'allow')
  toggle('repo.delete',false,'deny')
  toggle('repo.write',true,'allow')
  toggle('repo.write',false,'inherit')
  assert.equal(state.hasChanges.value,false)
})

test('部门继承可搜索，个人禁止撤销后恢复继承，批量勾选不能覆盖部门禁止', t => {
  const original = {inherited_role_ids:['dev'],inherited_permission_overrides:{allow:['repo.write'],deny:['repo.delete']}}
  const rows = permissionRows(catalog, roles, [], {'repo.read':'deny','repo.write':'deny'}, original)
  const {state,events} = drawer(t,{member:original,rows})
  assert.equal(state.matches(rows[0],'开发'),true)
  assert.equal(state.canCheck('repo.delete'),false)
  state.setEffect(rows[2],'allow')
  state.togglePermissions(['repo.read','repo.write','repo.delete'],true)
  assert.deepEqual(events,[{name:'effect',args:['repo.read','inherit']},{name:'effect',args:['repo.write','inherit']}])
})

test('成员批量选择不固定角色授权，不改筛选外、未知或不可委派权限，撤权后拒绝迟到事件', t => {
  const items = catalog.map(item=>({...item,group:'交付',resource:'repo'}))
  const rows = permissionRows(items,roles,['dev'],{'old.deny':'deny'},{role_ids:['dev']})
  const member = drawer(t,{rows})
  const browser = memberCatalog(t,member)
  const {state,props,events} = member
  browser.state.query.value = '仓库'
  const current = browser.state.visibleGroups.value[0].resources[0]
  assert.ok(current.partial)
  browser.state.toggle(current.items,true)
  assert.deepEqual(browser.events,[{name:'toggle',args:[['repo.write','repo.delete'],true]}])
  state.togglePermissions(...browser.events[0].args)
  assert.deepEqual(events.splice(0),[
    {name:'effect',args:['repo.write','allow']}, {name:'effect',args:['repo.delete','allow']},
  ])
  state.togglePermissions(['user.read','old.deny','unknown'],true)
  props.disabled = true
  state.togglePermissions(['repo.read'],false)
  assert.deepEqual(events,[])
  props.disabled = false
  state.togglePermissions(['repo.read'],false)
  assert.deepEqual(events,[{name:'effect',args:['repo.read','deny']}])
  props.rows = permissionRows(items,roles,['dev'],{'repo.read':'deny'},{role_ids:['dev']})
  assert.deepEqual(state.newDenials.value.map(row=>row.item.code),['repo.read'])
  state.togglePermissions(['repo.read'],true)
  assert.deepEqual(events.at(-1),{name:'effect',args:['repo.read','inherit']})
})

test('只调整项目也能核对变化，移出项目先确认，复核权限时作废确认', async t => {
  const {props, state, events} = drawer(t)
  assert.equal(state.hasChanges.value, false)
  props.projectIds = []
  assert.equal(state.hasChanges.value, true)
  assert.equal(state.assignments.value.removedProjects, '发布平台')
  state.requestSave()
  assert.equal(state.confirming.value, true)
  assert.deepEqual(events, [])
  props.disabled = true
  await nextTick()
  assert.equal(state.confirming.value, false)
  props.disabled = false
  state.requestSave()
  assert.deepEqual(events, [])
  state.requestSave()
  assert.deepEqual(events, [], '重复点击保存不能跳过移出项目确认')
  state.confirmRemoval()
  assert.deepEqual(events, [{name:'save', args:[]}])
})

test('权限结果不变时也显示角色调整，项目顺序变化不产生变更', t => {
  const {props, state} = drawer(t, {projectIds:['p1','p2'], originalProjects:['p2','p1']})
  assert.equal(state.hasChanges.value, false)
  props.roleIds = []
  assert.equal(state.assignments.value.removedRoles, '开发')
  assert.equal(state.hasChanges.value, true)
})

test('Esc 只关闭当前下拉，前一个菜单的延迟关闭不会影响新菜单', t => {
  const {state, events} = drawer(t)
  const roles = state.selectMenu('roles')
  const projects = state.selectMenu('projects')
  roles.onDropdownVisibleChange(true)
  projects.onDropdownVisibleChange(true)
  roles.onDropdownVisibleChange(false)
  assert.equal(state.selectMenu('projects').open, true)
  const calls = []
  const escape = {key:'Escape', preventDefault:()=>calls.push('prevent'), stopPropagation:()=>calls.push('stop')}
  state.closeMenu({...escape, key:'Tab'})
  assert.deepEqual(calls, [])
  state.closeMenu(escape)
  state.closeMenu(escape)
  assert.deepEqual(calls, ['prevent','stop'])
  assert.equal(state.selectMenu('projects').open, false)
  assert.deepEqual(events, [{name:'projects', args:[]}])
})

test('项目重叠时单独撤销直授仍保留部门访问，移除最终来源才提示失去资源访问', t => {
  const {props,state,events}=drawer(t,{
    member:{id:'member',username:'alice',role_ids:['dev'],inherited_project_ids:['project','hidden']},
    projectOptions:[{value:'project',label:'发布平台'},{value:'direct',label:'客户管理'}],
    originalProjects:['project','direct'],projectIds:['project','direct'],
  })
  assert.deepEqual(state.inheritedNames.value,['发布平台','memberAccess.unavailableProject'])
  props.projectIds=['direct']
  assert.equal(state.assignments.value.retainedProjects,'发布平台')
  assert.equal(state.assignments.value.removedProjects,'')
  props.projectIds=[]
  assert.equal(state.assignments.value.removedProjects,'客户管理')
  state.requestSave()
  assert.equal(state.confirming.value,true)
  assert.deepEqual(events,[])
  state.confirmRemoval()
  assert.deepEqual(events,[{name:'save',args:[]}])
})
