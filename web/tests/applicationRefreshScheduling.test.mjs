import assert from 'node:assert/strict'
import {test} from 'node:test'
import * as vue from 'vue'
import * as instances from '../src/utils/deploymentInstances.ts'
import {loadFrontend} from './acceptanceHarness.mjs'

function harness(watch = () => {}) {
  const timers=new Map(),requests=[],subscriptions=[],storage=new Map([['edo.project','project-a']])
  const document={hidden:false},auth=vue.reactive({user:{id:'operator'},authorizationReady:true,canAny:()=>true})
  let id=0
  const globals={document,localStorage:{getItem:key=>storage.get(key)||null,setItem:(key,value)=>storage.set(key,value)},setTimeout:(callback,delay)=>{timers.set(++id,{callback,delay});return id},clearTimeout:key=>timers.delete(key)}
  const component=loadFrontend('../src/views/DevOpsView.vue',{
    vue:{...vue,watch,onMounted(){},onBeforeUnmount(){},onActivated(){},onDeactivated(){}},
    'vue-i18n':{useI18n:()=>({t:key=>key,locale:vue.ref('zh-CN')})},
    'vue-router':{useRoute:()=>({query:{}}),useRouter:()=>({})},
    '@/stores/auth':{useAuthStore:()=>auth},
    '@/utils/deliveryEvents':{subscribeDeliveryEvents:subscriber=>{const subscription={subscriber,stopped:false};subscriptions.push(subscription);return ()=>{subscription.stopped=true}}},
    '@/utils/applicationBrowsingPreferences':loadFrontend('../src/utils/applicationBrowsingPreferences.ts',{},globals),
    '@/utils/deploymentInstances':instances,
    '@/api/client':{__esModule:true,default:{get:async path=>{requests.push(path);return {data:{applications:[],repositories:[],credentials:[],workflow_templates:[],build_plans:[],image_registries:[],pipeline_runs:[],release_plans:[],deployments:[],deployment_plans:[],hosts:[],clusters:[]}}}}},
  },globals).default
  const state=component.setup({section:'applications'},{expose(){}})
  async function fire(delay){const entry=[...timers].find(([,timer])=>timer.delay===delay);assert.ok(entry,`未找到 ${delay}ms 定时器`);timers.delete(entry[0]);await entry[1].callback()}
  return {state,timers,requests,subscriptions,document,auth,storage,fire}
}

test('100 个应用只订阅当前 10 行，翻页和搜索替换范围，详情独立保留，分配应用只订阅基本信息',async()=>{
  const h=harness(vue.watch), s=h.state
  s.applications.value=Array.from({length:100},(_,index)=>({
    id:'app-'+index,name:'app-'+index,project_id:'project-a',is_active:index!==99,
    workflows:[{id:'flow-'+index,workflow_template_id:'tpl-'+index,source:{config:{}},stages:[
      {tasks:[{type:'deploy',config:{deployment_plan_id:'plan-'+index}}]},
    ]}],
  }))
  await vue.nextTick()
  s.resourceReady.value.applications=true
  s.connectDeliveryEvents()
  const {scope}=h.subscriptions[0].subscriber
  const ids=(prefix,start=0,count=10)=>Array.from({length:count},(_,i)=>prefix+(i+start))
  assert.deepEqual(scope().applications,ids('app-'))
  assert.deepEqual(scope().application_sync,ids('app-'))
  assert.deepEqual(scope().pipeline_runs,ids('app:app-'))
  assert.deepEqual(scope().workflows,ids('flow-'))
  assert.deepEqual(scope().workflow_templates,ids('tpl-'))
  assert.deepEqual(scope().deployment_plans,ids('plan-'))
  assert.deepEqual(scope().deployments,ids('app:app-'))
  s.changeApplicationPage(2,10); await vue.nextTick()
  assert.deepEqual(scope().applications,ids('app-',10))
  assert.deepEqual(scope().pipeline_runs,ids('app:app-',10))
  assert.equal(h.timers.size,1)
  s.toggleApplicationDetails(s.pagedApplicationCards.value[0])
  s.applicationSearch.value='app-99'; await vue.nextTick()
  assert.deepEqual(scope().applications,['app-99','app-10'])
  s.closeApplicationDetails()
  assert.deepEqual(scope().applications,['app-99'])
  s.applicationSearch.value='';s.applicationFilter.value='inactive';await vue.nextTick()
  assert.deepEqual(scope().pipeline_runs,['app:app-99'])
  Object.assign(s.applications.value[99],{project_id:'owner',owner_project_id:'owner',access_project_id:'project-a',is_shared:true})
  assert.deepEqual(scope(),{applications:['app-99']})
  s.applicationFilter.value='running';await vue.nextTick()
  assert.deepEqual(scope(),{applications:[],pipeline_run_list:[]})
  s.applicationFilter.value='all';await vue.nextTick()
  s.changeApplicationPage(2,20);await vue.nextTick()
  assert.deepEqual(scope().applications,ids('app-',20,20))
  h.auth.canAny=codes=>codes.includes('application.read')
  assert.deepEqual(scope(),{applications:ids('app-',20,20),application_sync:ids('app-',20,20)})
  assert.equal(h.timers.size,1)
  await h.fire(300)
  assert.deepEqual(h.requests,['/applications'])
  assert.deepEqual(scope(),{applications:[]})
  s.stopDeliveryUpdates()
  assert.equal(h.subscriptions[0].stopped,true)
  assert.deepEqual(scope(),{})
})

test('关闭应用自动更新后不订阅事件、不轮询；手动刷新仍可执行',async()=>{
  const h=harness();h.state.connectDeliveryEvents()
  assert.equal(h.subscriptions.length,1)
  h.state.setApplicationRefreshMode('off')
  assert.equal(h.subscriptions[0].stopped,true)
  h.state.refreshVisibleState();h.state.onDeliveryPageVisible()
  assert.equal(h.timers.size,0)
  assert.equal(h.requests.length,0)
  const manual=h.state.manuallyRefreshApplications()
  assert.equal(h.state.applicationManualRefreshing.value,true)
  await manual
  assert.ok(h.requests.includes('/applications'))
  assert.equal(h.state.applicationManualRefreshing.value,false)
})

test('固定间隔只合并变更，不空轮询，切换频率保留在途变更且复用连接',async()=>{
  const h=harness();h.state.connectDeliveryEvents()
  h.state.setApplicationRefreshMode('5s')
  assert.equal(h.subscriptions[0].stopped,false)
  const change=name=>h.subscriptions[0].subscriber.event({type:'changed',resources:[name]})
  change('hosts');change('deployment_runtime')
  h.state.refreshVisibleState()
  assert.equal(h.timers.size,0)
  assert.equal(h.requests.length,0)
  change('pipeline_runs');change('pipeline_runs')
  assert.deepEqual([...h.timers.values()].map(timer=>timer.delay),[5000])
  await h.fire(5000)
  assert.deepEqual(h.requests,['/pipeline-runs/latest-by-workflow'])
  assert.equal(h.timers.size,0)
  assert.equal(h.state.applicationManualRefreshing.value,false,'后台刷新不显示手动旋转')
  h.state.setApplicationRefreshMode('1d')
  assert.equal(h.timers.size,0)
  change('application_sync')
  assert.deepEqual([...h.timers.values()].map(timer=>timer.delay),[86_400_000])
  h.state.setApplicationRefreshMode('auto')
  assert.equal(h.subscriptions.length,1)
  await h.fire(300)
  assert.deepEqual(h.requests,['/pipeline-runs/latest-by-workflow','/applications'])
  assert.equal(h.timers.size,0)
  h.subscriptions[0].subscriber.event({type:'resync'})
  await h.fire(300)
  assert.equal(h.requests.filter(path=>path==='/applications').length,2)
})

test('关闭自动更新会取消已排队的后台请求，但保留用户操作后的回填',async()=>{
  const h=harness();h.state.connectDeliveryEvents()
  h.subscriptions[0].subscriber.event({type:'resync'})
  h.state.setApplicationRefreshMode('off')
  assert.equal(h.timers.size,0)
  h.state.setApplicationRefreshMode('auto')
  h.subscriptions[1].subscriber.event({type:'changed',resources:['application_sync']})
  h.state.queueDeliveryRefresh()
  h.state.setApplicationRefreshMode('off')
  await h.fire(300)
  assert.ok(h.requests.includes('/applications'))
  assert.ok(h.requests.includes('/deployments/locations'))
})

test('隐藏页面暂存变化，无变化时恢复不读取；切换项目丢弃旧调度',async()=>{
  const h=harness();h.state.connectDeliveryEvents();h.state.setApplicationRefreshMode('10s')
  h.document.hidden=true;h.state.onDeliveryPageVisible()
  h.document.hidden=false;h.state.onDeliveryPageVisible()
  assert.equal(h.timers.size,0)
  h.document.hidden=true;h.state.onDeliveryPageVisible()
  h.subscriptions[0].subscriber.event({type:'changed',resources:['deployments']})
  assert.equal(h.timers.size,0)
  h.document.hidden=false;h.state.onDeliveryPageVisible();h.state.onDeliveryPageVisible()
  assert.deepEqual([...h.timers.values()].map(timer=>timer.delay),[10_000])
  h.state.planExecutionSelectedProject.value='project-b'
  await h.fire(10_000)
  assert.equal(h.requests.length,0)
})

test('模式与状态按用户和项目分别恢复，旧范围的手动刷新不会遗留旋转状态',()=>{
  const h=harness()
  h.state.applicationFilter.value='inactive';h.state.setApplicationRefreshMode('off')
  h.state.planExecutionSelectedProject.value='project-b';h.state.resetApplicationRefreshScope()
  assert.equal(h.state.applicationFilter.value,'all')
  assert.equal(h.state.applicationRefreshMode.value,'auto')
  h.state.applicationManualRefreshing.value=true
  h.state.planExecutionSelectedProject.value='project-a';h.state.resetApplicationRefreshScope()
  assert.equal(h.state.applicationFilter.value,'inactive')
  assert.equal(h.state.applicationRefreshMode.value,'off')
  assert.equal(h.state.applicationManualRefreshing.value,false)
  h.auth.user.id='another-operator';h.state.resetApplicationRefreshScope()
  assert.equal(h.state.applicationRefreshMode.value,'auto')
  h.state.setApplicationRefreshMode('off')
})
