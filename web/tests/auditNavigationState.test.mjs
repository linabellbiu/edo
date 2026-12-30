import assert from 'node:assert/strict'
import {test} from 'node:test'
import {webcrypto} from 'node:crypto'
import * as vue from 'vue'
import {createRouter,createMemoryHistory} from 'vue-router'
import axios,{AxiosError,isAxiosError} from 'axios'
import {componentHarness,loadFrontend} from './acceptanceHarness.mjs'

const records=(prefix,count)=>Array.from({length:count},(_,i)=>({id:`${prefix}-${i}`,action:prefix,result:'succeeded'}))
const page=(prefix,number,total=243,limit=100,snapshot='301')=>({
  audit_logs:records(prefix,Math.min(limit,total-(number-1)*limit)),page:number,total,limit,snapshot,
})
const responseFor=url=>{
  const number=Number(url.searchParams.get('page')),limit=Number(url.searchParams.get('limit'))
  return page(['first','second','last'][number-1]||'other',number,243,limit)
}
const storage=()=>{const values=new Map();return {values,getItem:key=>values.get(key)??null,setItem:(key,value)=>values.set(key,value),removeItem:key=>values.delete(key)}}
async function settle(){for(let i=0;i<5;i++){await vue.nextTick();await new Promise(resolve=>setImmediate(resolve))}}
function identity(){return vue.reactive({id:'operator-a',department_id:'department-a',project_id:'project-a',is_superuser:false,permissions:['audit.read','role.read']})}

async function navigation(t,{start='/access?view=audit',saved=storage(),actor=identity(),get,selectedProject,local=storage()}={}){
  if(selectedProject!==undefined)local.setItem('edo.project',selectedProject)
  const router=createRouter({history:createMemoryHistory(),routes:[{path:'/access',component:{}},{path:'/projects',component:{}}]})
  await router.push(start)
  const route=new Proxy({}, {get:(_target,key)=>router.currentRoute.value[key]})
  const mounted=[],unmounted=[]
  const profile=vue.ref(actor)
  const freshness=vue.ref('ready')
  const auth={get authorizationState(){return freshness.value},get user(){return profile.value},get permissions(){return new Set(profile.value.permissions)},canAny:codes=>freshness.value==='ready'&&(profile.value.is_superuser||!codes.length||codes.some(code=>profile.value.permissions.includes(code)))}
  const h=componentHarness('../src/views/AccessView.vue',{
    modules:{axios:{isAxiosError},'@/stores/auth':{useAuthStore:()=>auth},vue:{...vue,onMounted:callback=>mounted.push(callback),onBeforeUnmount:callback=>unmounted.push(callback)},'vue-router':{useRoute:()=>route,useRouter:()=>router}},
    globals:{window:{sessionStorage:saved,crypto:webcrypto,dispatchEvent(){},setInterval(){return 1},clearInterval(){}},localStorage:local},
    api:{get:async(path,options)=>{const url=new URL(path,'https://edo.example');return url.pathname==='/audit-logs'?{data:await(get?get(url,options):responseFor(url))}:{data:{users:[],roles:[],departments:[],permissions:[]}}}},
  })
  let stopped=false
  const stop=()=>{if(stopped)return;stopped=true;unmounted.forEach(callback=>callback());h.stop()}
  t.after(stop)
  await Promise.all(mounted.map(callback=>callback()));await settle()
  const navigate=async action=>{await new Promise((resolve,reject)=>{const remove=router.afterEach((_to,_from,failure)=>{remove();failure?reject(failure):resolve()});action()});await settle()}
  return {...h,router,route,actor,profile,freshness,saved,stop,navigate,auditRequests:()=>h.requests.filter(x=>x.path.startsWith('/audit-logs'))}
}

test('同范围授权核验清空审计正文，但在新页返回前保留表格尺寸，避免滚动归零',async t=>{
  let pending
  const h=await navigation(t,{selectedProject:'project-a',get:url=>pending?pending.promise:responseFor(url)})
  await h.state.changeAuditPage(2,100);await settle()
  h.state.auditTable.value={getBoundingClientRect:()=>({height:6930}),querySelector:()=>({getBoundingClientRect:()=>({width:1380,height:6842})})}
  const path=h.route.fullPath
  h.freshness.value='checking'
  assert.equal(h.state.audits.value.length,0,'核验期间不保留敏感正文')
  assert.deepEqual(h.state.auditLayout.value,{minHeight:'6930px','--audit-table-width':'1380px','--audit-table-height':'6842px'})
  pending=deferred()
  h.freshness.value='ready';await settle()
  assert.deepEqual(h.state.auditLayout.value,{minHeight:'6930px','--audit-table-width':'1380px','--audit-table-height':'6842px'})
  assert.equal(h.state.audits.value.length,0)
  pending.resolve(page('second',2));await settle()
  assert.equal(h.state.audits.value.length,100)
  assert.equal(h.state.auditLayout.value,undefined)
  assert.equal(h.route.fullPath,path)
  assert.equal(h.state.auditPage.value,2)
})

for(const change of ['unavailable','scope','denied-response','failed-response','unmount'])test(`审计尺寸占位在${change}后立即释放，不妨碍清场`,async t=>{
  let pending
  const h=await navigation(t,{selectedProject:'project-a',get:url=>pending?pending.promise:responseFor(url)})
  h.state.auditTable.value={getBoundingClientRect:()=>({height:6930}),querySelector:()=>({getBoundingClientRect:()=>({width:1380,height:6842})})}
  h.freshness.value='checking'
  assert.ok(h.state.auditLayout.value)
  if(change==='unavailable')h.freshness.value='unavailable'
  else if(change==='scope')h.profile.value={...h.profile.value,permissions:['user.read']}
  else if(change==='unmount')h.stop()
  else{
    pending=deferred();h.freshness.value='ready';await settle()
    pending.reject(change==='denied-response'?denied(403):new Error('暂不可用'));await settle()
  }
  assert.equal(h.state.auditLayout.value,undefined)
  assert.equal(h.state.audits.value.length,0)
})

test('授权checking同步清正文并取消旧响应，同权限恢复保持原审计页和位置',async t=>{
  const pending=[]
  let blocked=false
  const h=await navigation(t,{get:(url,options)=>blocked?new Promise(resolve=>pending.push({url,options,resolve})):responseFor(url)})
  await h.state.changeAuditPage(2,100);await settle()
  const path=h.router.currentRoute.value.fullPath,saved=[...h.saved.values.entries()]
  assert.equal(h.state.auditPage.value,2)
  blocked=true
  const old=h.state.changeAuditPage(3,100)
  h.freshness.value='checking'
  assert.equal(h.state.audits.value.length,0)
  assert.equal(pending[0].options.signal.aborted,true)
  assert.equal(h.state.auditPage.value,2)
  assert.equal(h.state.active.value,'audit')
  assert.deepEqual([...h.saved.values.entries()],saved)
  pending[0].resolve(page('stale-sensitive',3));await old
  assert.equal(h.state.audits.value.length,0)
  h.freshness.value='unavailable';await settle()
  assert.equal(h.router.currentRoute.value.fullPath,path)
  assert.equal(h.auditRequests().length,3)
  h.profile.value={...h.profile.value,permissions:[...h.profile.value.permissions].reverse()}
  h.freshness.value='ready';await settle()
  assert.equal(pending.length,2)
  assert.equal(pending[1].url.search,'?page=2&limit=100&snapshot=301')
  pending[1].resolve(page('fresh-second',2));await settle()
  assert.equal(h.state.auditPage.value,2)
  assert.equal(h.state.audits.value[0].action,'fresh-second')
})

test('检查期间真正撤权清理位置与编辑层，不以旧超级管理员绕过授权状态',async t=>{
  const h=await navigation(t,{actor:vue.reactive({...identity(),is_superuser:true})})
  await h.state.changeAuditPage(2,100);await settle()
  h.state.roleFormOpen.value=h.state.accessOpen.value=true
  h.state.removeRole({id:'role-a',display_name:'测试角色',permissions:[],in_use:false})
  assert.equal(h.confirmations.length,1)
  h.freshness.value='checking'
  assert.equal(h.state.canDelegatePermission('user.delete'),false)
  assert.equal(h.state.canManageRolePermissions({permissions:[]}),false)
  assert.equal(h.state.canManageUserAccess({id:'other',role_ids:[],permission_overrides:{allow:[]}}),false)
  assert.equal(h.state.roleFormOpen.value,false)
  assert.equal(h.state.accessOpen.value,false)
  assert.equal(h.confirmations.length,0)
  assert.ok(h.saved.values.has('edo.audit.positions'),'未知状态本身不能清位置')
  h.profile.value={...h.profile.value,is_superuser:false,permissions:[]}
  assert.equal(h.saved.values.has('edo.audit.positions'),false)
  h.freshness.value='ready';await settle()
  assert.equal(h.state.active.value,'')
  assert.equal(h.state.audits.value.length,0)
  assert.equal(h.state.auditPage.value,1)
})

const deferred=()=>{let resolve,reject;const promise=new Promise((yes,no)=>{resolve=yes;reject=no});return {promise,resolve,reject}}
const denied=status=>new AxiosError('访问已失效',undefined,undefined,undefined,{status,data:{},headers:{},config:{}})
function navigationStore(saved){
  const browser={history:{state:{position:1,forward:null}}}
  const store=loadFrontend('../src/stores/tabs.ts',{vue,pinia:{defineStore:(_id,factory)=>factory}},{window:browser,sessionStorage:saved,localStorage:{getItem:()=>null}}).useTabsStore()
  const {findNavigationItem}=loadFrontend('../src/router/navigation.ts')
  const visit=(route,position,back,forward=null)=>{browser.history.state={position,back,forward};const current={...route,meta:{title:findNavigationItem(route.fullPath)?.label}};store.visit(current);store.add(current)}
  return {store,browser,visit,findNavigationItem}
}

function authLifecycle(saved,initial){
  let response=structuredClone(initial),failure
  const api={__esModule:true,setAuthorizationFreshness(){},default:{get:async()=>({data:{projects:[{id:initial.project_id,is_active:true}]}}),post:async()=>{}},getCurrentUser:async()=>{if(failure)throw failure;return structuredClone(response)},login:async()=>{},loginLDAP:async()=>{},logout:async()=>{}}
  const module=loadFrontend('../src/stores/auth.ts',{vue,pinia:{defineStore:(_id,factory)=>factory},axios:{__esModule:true,default:axios},'@/api/client':api},{window:{sessionStorage:saved,dispatchEvent(){}},localStorage:{getItem:()=>initial.project_id,setItem(){},removeItem(){}}})
  const store=module.useAuthStore();store.user.value=structuredClone(initial);store.loaded.value=true;store.authorizationState.value='ready'
  return {store,respond:value=>{response=structuredClone(value);failure=undefined},fail:value=>{failure=value}}
}

test('实际审计SFC与官方Router：末页离开角色管理再正常后退保留页码、快照和总数',async t=>{
  const h=await navigation(t)
  await h.state.changeAuditPage(3,100);await settle()
  assert.equal(h.state.auditPage.value,3);assert.equal(h.state.audits.value.length,43);assert.equal(h.state.auditTotal.value,243)
  await h.router.push('/access?view=roles');await settle()
  assert.equal(h.state.audits.value.length,0);assert.equal(h.state.auditSnapshot.value,'');assert.equal(h.state.auditTotal.value,0)
  await h.navigate(()=>h.router.back())
  assert.equal(h.state.auditPage.value,3);assert.equal(h.state.audits.value.length,43)
  assert.equal(h.state.auditSnapshot.value,'301');assert.equal(h.state.auditTotal.value,243)
  await h.state.changeAuditPage(2,100);await settle()
  assert.equal(h.state.auditPage.value,2);assert.equal(h.state.audits.value[0].action,'second')
})

test('审计位置只保存分页元数据，同tab刷新正常重取原页而不保存审计行',async t=>{
  const saved=storage(),h=await navigation(t,{saved})
  await h.state.changeAuditPage(3,100);await settle()
  const path=h.router.currentRoute.value.fullPath
  assert.equal(typeof h.router.currentRoute.value.query.audit_position,'string')
  assert.ok(saved.values.size>0);assert.ok([...saved.values.values()].every(value=>!value.includes('"action"')&&!value.includes('last-')))
  h.stop()
  const restored=await navigation(t,{saved,start:path})
  assert.equal(restored.state.auditPage.value,3);assert.equal(restored.state.audits.value.length,43)
  assert.deepEqual(restored.auditRequests().map(x=>x.path),['/audit-logs?page=3&limit=100&snapshot=301'])
})

test('成功改每页条数后按用户和项目记忆，历史位置优先且恢复不覆盖新偏好',async t=>{
  const local=storage(),saved=storage(),h=await navigation(t,{local,saved})
  await h.state.changeAuditPage(3,100);await settle()
  await h.state.changeAuditPage(3,20);await settle()
  assert.equal(h.state.auditPage.value,1)
  assert.equal(h.state.audits.value.length,20)
  assert.equal(h.route.query.audit_position,undefined)
  assert.deepEqual(h.auditRequests().map(item=>item.path),[
    '/audit-logs?page=1&limit=100','/audit-logs?page=3&limit=100&snapshot=301','/audit-logs?page=1&limit=20&snapshot=301',
  ])
  await h.state.changeAuditPage(13,20);await settle()
  const path=h.route.fullPath
  assert.equal(h.state.audits.value.length,3)
  h.stop()
  const fresh=await navigation(t,{local})
  assert.deepEqual(fresh.auditRequests().map(item=>item.path),['/audit-logs?page=1&limit=20'])
  await fresh.state.changeAuditPage(1,50);await settle()
  fresh.stop()
  const history=await navigation(t,{local,saved,start:path})
  assert.deepEqual(history.auditRequests().map(item=>item.path),['/audit-logs?page=13&limit=20&snapshot=301'])
  assert.equal(history.state.audits.value.length,3)
  assert.equal(history.state.auditPageSize.value,20)
  history.stop()
  assert.equal((await navigation(t,{local})).state.auditPageSize.value,50)
  for(const field of ['id','project_id']){
    const actor=identity();actor[field]='other'
    assert.equal((await navigation(t,{local,actor})).state.auditPageSize.value,100)
  }
  assert.doesNotMatch(JSON.stringify([...local.values]),/snapshot|audit_position|action/)
})

test('更改条数失败、换身份后旧请求迟到都不改页或偏好，禁用存储仍能翻页',async t=>{
  const local=storage()
  let pending
  const h=await navigation(t,{local,get:url=>pending&&url.searchParams.get('limit')==='10'?pending.promise:responseFor(url)})
  await h.state.changeAuditPage(2,100);await settle()
  const before=h.route.fullPath
  pending=deferred()
  const failed=h.state.changeAuditPage(1,10)
  pending.reject(denied(500));await failed;await settle()
  assert.equal(h.state.auditPageSize.value,100)
  assert.equal(h.state.auditPage.value,2)
  assert.equal(h.state.audits.value.length,100)
  assert.equal(h.route.fullPath,before)
  assert.equal(local.values.size,0)
  pending=deferred()
  const stale=h.state.changeAuditPage(1,10)
  h.actor.id='operator-b'
  pending.resolve(page('old',1,243,10));await stale;await settle()
  assert.equal(h.state.auditPageSize.value,100)
  assert.equal(h.state.audits.value[0].action,'first')
  assert.equal(local.values.size,0)
  const blocked=await navigation(t,{local:{getItem(){throw Error('disabled')},setItem(){throw Error('quota')}}})
  await blocked.state.changeAuditPage(1,10);await settle()
  blocked.freshness.value='checking';blocked.freshness.value='ready';await settle()
  assert.equal(blocked.state.auditPageSize.value,10)
  await blocked.state.changeAuditPage(25,10);await settle()
  assert.equal(blocked.state.auditPage.value,25)
  assert.equal(blocked.state.audits.value.length,3)
})

test('无身份不加载审计，路由因权限回退到审计后只读取一次',async t=>{
  const actor=identity()
  actor.permissions=['audit.read']
  const h=await navigation(t,{actor,start:'/access?view=roles'})
  assert.equal(h.route.query.view,'audit')
  assert.deepEqual(h.auditRequests().map(item=>item.path),['/audit-logs?page=1&limit=100'])
  actor.id=''
  await h.state.refresh();await settle()
  assert.equal(h.auditRequests().length,1)
  assert.equal(h.state.audits.value.length,0)
  assert.equal(h.state.auditTotal.value,0)
})

test('离开并卸载Access后退出再同用户登录，旧位置不得复活',async t=>{
  const h=await navigation(t),saved=h.saved
  await h.state.changeAuditPage(2,100);await settle()
  const path=h.router.currentRoute.value.fullPath,original=JSON.parse(JSON.stringify(h.profile.value))
  await h.router.push('/projects');await settle();h.stop()
  const auth=authLifecycle(saved,original)
  await auth.store.logout()
  assert.equal(saved.values.has('edo.audit.positions'),false)
  await auth.store.login('operator-a','only-local-unit-placeholder')
  const restored=await navigation(t,{saved,start:path,actor:vue.reactive({...auth.store.user.value})})
  assert.equal(restored.state.auditPage.value,1);assert.equal(restored.router.currentRoute.value.query.audit_position,undefined)
  assert.deepEqual(restored.auditRequests().map(x=>x.path),['/audit-logs?page=1&limit=100'])
})

test('卸载期间等价auth/me新对象及权限顺序变化不误删位置；可同tab刷新恢复',async t=>{
  const h=await navigation(t),saved=h.saved
  await h.state.changeAuditPage(2,100);await settle()
  const path=h.router.currentRoute.value.fullPath,original=JSON.parse(JSON.stringify(h.profile.value));h.stop()
  const auth=authLifecycle(saved,original)
  auth.respond({...original,permissions:[...original.permissions].reverse()})
  await auth.store.refreshPermissions()
  assert.equal(saved.values.has('edo.audit.positions'),true)
  const restored=await navigation(t,{saved,start:path})
  assert.equal(restored.state.auditPage.value,2);assert.equal(restored.state.audits.value[0].action,'second')
})

test('卸载期间已观察到撤权再恢复同权限集合，旧位置仍不得复活',async t=>{
  const h=await navigation(t),saved=h.saved
  await h.state.changeAuditPage(2,100);await settle()
  const path=h.router.currentRoute.value.fullPath,original=JSON.parse(JSON.stringify(h.profile.value));h.stop()
  const auth=authLifecycle(saved,original)
  auth.respond({...original,permissions:['user.read']});await auth.store.refreshPermissions()
  assert.equal(saved.values.has('edo.audit.positions'),false)
  auth.respond(original);await auth.store.refreshPermissions()
  const restored=await navigation(t,{saved,start:path})
  assert.equal(restored.state.auditPage.value,1)
})

test('真实Tabs历史与Router：position只replace当前步骤，分页不增加标签或虚假返回，顶部返回及前进恢复',async t=>{
  const h=await navigation(t,{start:'/access?view=audit&keep=yes#audit-table'}),nav=navigationStore(storage())
  nav.visit(h.router.currentRoute.value,1)
  await h.state.changeAuditPage(2,100);await settle()
  assert.equal(h.route.hash,'#audit-table')
  const position=h.route.query.audit_position
  nav.visit(h.router.currentRoute.value,1)
  await h.state.changeAuditPage(3,100);await settle()
  assert.equal(h.route.query.audit_position,position)
  nav.visit(h.router.currentRoute.value,1)
  const auditPath=h.route.fullPath
  assert.equal(nav.store.history.value.length,1)
  assert.equal(nav.store.tabs.value.filter(tab=>tab.key==='/access').length,1)
  assert.equal(nav.findNavigationItem(auditPath).label,'nav.audit')
  assert.equal(nav.store.tabs.value.at(-1).path,auditPath)
  await h.router.push('/access?view=roles');await settle()
  nav.visit(h.router.currentRoute.value,2,auditPath)
  assert.equal(h.route.query.audit_position,undefined)
  assert.equal(nav.store.history.value.length,2)
  await h.navigate(()=>nav.store.back(h.router,h.route.fullPath))
  nav.visit(h.router.currentRoute.value,1,undefined,'/access?view=roles')
  assert.equal(h.state.auditPage.value,3);assert.equal(h.state.audits.value.length,43)
  assert.equal(h.route.query.keep,'yes');assert.equal(nav.store.canGoBack(h.route.fullPath),false)
  await h.navigate(()=>h.router.forward())
  assert.equal(h.route.query.view,'roles');assert.equal(h.state.audits.value.length,0)
  await h.navigate(()=>h.router.back())
  assert.equal(h.state.auditPage.value,3)
  await h.state.refresh();await settle()
  assert.equal(h.state.auditPage.value,1);assert.equal(h.route.query.audit_position,undefined);assert.equal(h.route.query.keep,'yes');assert.equal(h.route.hash,'#audit-table')
  nav.visit(h.router.currentRoute.value,1,undefined,'/access?view=roles')
  assert.equal(nav.store.history.value.length,2)
})

test('角色页不继承审计位置，包括深链进入与同组件切换',async t=>{
  const h=await navigation(t)
  await h.state.changeAuditPage(2,100);await settle()
  h.state.selectTab('roles');await settle()
  assert.equal(h.route.query.view,'roles');assert.equal(h.route.query.audit_position,undefined)
  const roleActor=identity()
  const roles=await navigation(t,{start:'/access?view=roles&audit_position=0123456789abcdef01234567&keep=yes',actor:roleActor})
  assert.equal(roles.route.query.view,'roles');assert.equal(roles.route.query.keep,'yes');assert.equal(roles.route.query.audit_position,undefined)
  assert.equal(roles.auditRequests().length,0)
})

for(const field of ['id','department_id','project_id','permissions','is_superuser'])test(`审计位置绑定稳定身份范围：${field}变化立即清场，迟到成功不能重建位置`,async t=>{
  let pending
  const h=await navigation(t,{get:url=>pending&&url.searchParams.get('page')==='3'?pending.promise:responseFor(url)})
  await h.state.changeAuditPage(2,100);await settle()
  const old=h.route.fullPath;pending=deferred()
  const loading=h.state.changeAuditPage(3,100);await settle()
  if(field==='permissions')h.profile.value.permissions=['user.read']
  else if(field==='is_superuser')h.profile.value.is_superuser=true
  else h.profile.value[field]='changed'
  assert.equal(h.state.audits.value.length,0)
  assert.equal(h.saved.values.has('edo.audit.positions'),false)
  pending.resolve(page('late-old',3));await loading;await settle()
  assert.ok(h.state.audits.value.every(row=>row.action!=='late-old'))
  assert.equal(h.route.query.audit_position,undefined)
  assert.equal(h.saved.values.has('edo.audit.positions'),false)
  assert.notEqual(old,h.route.fullPath)
})

for(const status of [401,403])test(`当前审计${status}同步清除快照、位置及正文且不自动循环重试`,async t=>{
  let failure
  const h=await navigation(t,{get:url=>{if(failure)throw failure;return responseFor(url)}})
  await h.state.changeAuditPage(2,100);await settle()
  failure=denied(status);const before=h.auditRequests().length
  await h.state.changeAuditPage(3,100);await settle()
  assert.equal(h.auditRequests().length,before+1)
  assert.equal(h.state.audits.value.length,0);assert.equal(h.state.auditSnapshot.value,'');assert.equal(h.state.auditTotal.value,0)
  assert.equal(h.route.query.audit_position,undefined);assert.equal(h.saved.values.has('edo.audit.positions'),false)
})

test('项目切换时客户端拦截的响应同步清除旧审计位置、快照、总数与正文',async t=>{
  const h=await navigation(t,{get:url=>{
    if(url.searchParams.get('page')==='3')throw new AxiosError('project changed','EDO_PROJECT_CHANGED')
    return responseFor(url)
  }})
  await h.state.changeAuditPage(2,100);await settle()
  assert.ok(h.route.query.audit_position)
  await h.state.changeAuditPage(3,100);await settle()
  assert.equal(h.state.auditSnapshot.value,'')
  assert.equal(h.state.auditTotal.value,0)
  assert.equal(h.state.audits.value.length,0)
  assert.equal(h.route.query.audit_position,undefined)
  assert.equal(h.saved.values.has('edo.audit.positions'),false)
  assert.equal(h.auditRequests().length,3)
})

test('等价profile新引用不清页，旧失败不能删除新位置，普通失败不破坏当前位置',async t=>{
  let pending,failure
  const h=await navigation(t,{get:url=>{if(failure)throw failure;return pending?pending.promise:responseFor(url)}})
  await h.state.changeAuditPage(2,100);await settle()
  const position=h.route.query.audit_position
  h.profile.value={...h.profile.value,permissions:[...h.profile.value.permissions].reverse()};await settle()
  assert.equal(h.state.auditPage.value,2);assert.equal(h.route.query.audit_position,position)
  pending=deferred();const oldResponse=pending,old=h.state.changeAuditPage(3,100);await settle()
  await h.router.push('/access?view=roles');await settle();pending=undefined
  await h.navigate(()=>h.router.back())
  assert.equal(h.state.auditPage.value,2)
  // 已中止请求的迟到拒绝不得清掉重新鉴权获取的位置。
  failure=denied(500)
  await h.state.refresh();await settle()
  assert.equal(h.state.auditPage.value,2);assert.equal(h.route.query.audit_position,position)
  assert.equal(h.saved.values.has('edo.audit.positions'),true)
  oldResponse.reject(denied(401));await old;await settle()
  assert.equal(h.state.auditPage.value,2);assert.equal(h.route.query.audit_position,position)
  assert.equal(h.saved.values.has('edo.audit.positions'),true)
})

test('其它路由卸载后通过真实顶部返回fallback重建审计39页；深链仅在本tab有界位置中恢复',async t=>{
  const get=url=>url.searchParams.get('page')==='39'?page('page39',39,3843,100,'4021'):page('first',1,3843,100,'4021')
  const saved=storage(),h=await navigation(t,{saved,get}),nav=navigationStore(storage())
  await h.state.changeAuditPage(39,100);await settle()
  assert.equal(h.auditRequests().length,2)
  assert.equal(h.state.auditPage.value,39)
  const auditPath=h.route.fullPath;nav.visit(h.router.currentRoute.value,1)
  await h.router.push('/projects');await settle();h.stop()
  nav.visit(h.router.currentRoute.value,2)
  await nav.store.back(h.router,h.route.fullPath)
  assert.equal(h.route.fullPath,auditPath)
  const returned=await navigation(t,{saved,start:h.route.fullPath,get})
  assert.equal(returned.state.auditPage.value,39);assert.equal(returned.state.audits.value.length,43)
  assert.equal(returned.auditRequests().at(-1).path,'/audit-logs?page=39&limit=100&snapshot=4021')
  const foreignTab=await navigation(t,{start:auditPath})
  assert.equal(foreignTab.state.auditPage.value,1)
  assert.equal(foreignTab.route.query.audit_position,undefined)
})

test('禁用或抛异常的会话存储不崩页，同组件RAM返回保留，重新挂载安全回首页',async t=>{
  const saved={getItem(){throw Error('disabled')},setItem(){throw Error('quota')},removeItem(){throw Error('disabled')}}
  const h=await navigation(t,{saved})
  await h.state.changeAuditPage(2,100);await settle()
  const path=h.route.fullPath
  await h.router.push('/access?view=roles');await settle();await h.navigate(()=>h.router.back())
  assert.equal(h.state.auditPage.value,2)
  h.stop()
  const reloaded=await navigation(t,{saved,start:path})
  assert.equal(reloaded.state.auditPage.value,1);assert.equal(reloaded.route.query.audit_position,undefined)
})

test('19位快照保留原字符串，直达第1001页，位置缓存只需固定字段且限制为40条、256KiB',async t=>{
  const snapshot='9223372036854775807'
  const h=await navigation(t,{get:url=>page('data',Number(url.searchParams.get('page')),100001,100,snapshot)})
  await h.state.changeAuditPage(1001,100);await settle()
  const cached=JSON.parse(h.saved.values.get('edo.audit.positions'))
  assert.equal(h.state.auditPage.value,1001);assert.equal(h.state.audits.value.length,1)
  assert.equal(h.auditRequests().length,2)
  assert.ok(h.auditRequests().at(-1).path.endsWith('page=1001&limit=100&snapshot=9223372036854775807'))
  assert.deepEqual(cached.positions,[{position:h.route.query.audit_position,page:1001,limit:100,snapshot,savedAt:cached.positions[0].savedAt}])
  assert.doesNotMatch(h.route.fullPath,/snapshot|9223372036854775807|1001/)
  for(const invalid of ['01','0','-1','9223372036854775808','10000000000000000000','uuid',9,null])assert.equal(h.state.validAuditSnapshot(invalid),false)
  for(let i=0;i<45;i++){
    await h.router.replace('/access?view=audit');await settle()
    await h.state.changeAuditPage(i+2,100);await settle()
  }
  const raw=h.saved.values.get('edo.audit.positions')
  assert.equal(JSON.parse(raw).positions.length,40)
  assert.ok(new TextEncoder().encode(raw).byteLength<=256*1024)
  assert.equal(JSON.parse(raw).positions.some(item=>item.page===1001),false)
})

test('损坏、过期、外来scope、未知或非法位置只重取首页，绝不携带外来快照',async t=>{
  const id='0123456789abcdef01234567',scope=JSON.stringify(['operator-a','department-a','project-a',false,['audit.read','role.read']])
  const valid={scope,positions:[{position:id,page:2,limit:100,snapshot:'301',savedAt:Date.now()}]}
  const cases=[
    {raw:'not-json'},
    {raw:JSON.stringify({...valid,scope:'foreign'})},
    {raw:JSON.stringify({...valid,positions:[{...valid.positions[0],savedAt:Date.now()-30*60_000}]})},
    ...[{snapshot:'9223372036854775808'},{snapshot:'几条记录'},{page:0},{page:1.5},{limit:7},{limit:'100'},{action:'secret'}]
      .map(invalid=>({raw:JSON.stringify({...valid,positions:[{...valid.positions[0],...invalid}]})})),
    {raw:JSON.stringify({...valid,positions:[{position:id,cursors:['','201'],savedAt:Date.now()}]})},
    {raw:JSON.stringify({...valid,rows:[{action:'must-not-restore'}]})},
    {raw:JSON.stringify({...valid,positions:Array.from({length:41},(_,i)=>({...valid.positions[0],position:i.toString(16).padStart(24,'0')}))})},
    {raw:JSON.stringify(valid),query:'audit_position=ffffffffffffffffffffffff'},
    {raw:JSON.stringify(valid),query:'audit_position=invalid'},
    {raw:JSON.stringify(valid),query:`audit_position=${id}&audit_position=${id}`},
    {raw:'x'.repeat(256*1024+1)},
  ]
  for(const item of cases){
    const saved=storage();saved.setItem('edo.audit.positions',item.raw)
    const h=await navigation(t,{saved,start:`/access?view=audit&keep=yes&${item.query||`audit_position=${id}`}`})
    assert.equal(h.state.auditPage.value,1);assert.equal(h.route.query.audit_position,undefined);assert.equal(h.route.query.keep,'yes')
    assert.deepEqual(h.auditRequests().map(request=>request.path),['/audit-logs?page=1&limit=100'])
    if(!item.query)assert.equal(saved.values.has('edo.audit.positions'),false)
    h.stop()
  }
})

for(const status of [401,403])test(`卸载期间auth/me ${status}也清除本功能缓存`,async t=>{
  const h=await navigation(t);await h.state.changeAuditPage(2,100);await settle()
  const original=JSON.parse(JSON.stringify(h.profile.value));h.stop()
  const auth=authLifecycle(h.saved,original);auth.fail(denied(status))
  await auth.store.refreshPermissions().catch(()=>{})
  assert.equal(h.saved.values.has('edo.audit.positions'),false)
})
