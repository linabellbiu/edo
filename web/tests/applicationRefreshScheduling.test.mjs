import assert from 'node:assert/strict'
import {test} from 'node:test'
import * as vue from 'vue'
import * as instances from '../src/utils/deploymentInstances.ts'
import {loadFrontend} from './acceptanceHarness.mjs'

function harness(watch = () => {}, section = 'applications') {
  const timers=new Map(),requests=[],reads=[],subscriptions=[],storage=new Map([['edo.project','project-a']])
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
    '@/api/client':{__esModule:true,default:{get:async (path, options)=>{requests.push(path);reads.push({path,ids:options?.params?.ids?.split(',')});return {data:{applications:[],repositories:[],credentials:[],workflow_templates:[],build_plans:[],image_registries:[],pipeline_runs:[],release_plans:[],deployments:[],deployment_plans:[],hosts:[],clusters:[]}}}}},
  },globals).default
  const state=component.setup({section},{expose(){}})
  async function fire(delay){const entry=[...timers].find(([,timer])=>timer.delay===delay);assert.ok(entry,`未找到 ${delay}ms 定时器`);timers.delete(entry[0]);await entry[1].callback()}
  return {state,timers,requests,reads,subscriptions,document,auth,storage,fire}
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
  assert.deepEqual(h.reads[0].ids,ids('app-',20,20))
  assert.equal(s.applications.value.length,80,'只移除本次核对中已不可见的 20 个应用，其他页保留')
  assert.deepEqual(scope(),{applications:ids('app-',40,20),application_sync:ids('app-',40,20)})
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

test('流水线抽屉同屏只挂载 10 条，优先展示指定运行，收起后只留应用最近一条',async()=>{
  const h=harness(vue.watch), s=h.state
  const flows=Array.from({length:100},(_,i)=>({id:'flow-'+i,source:{config:{}},stages:[]}))
  s.applications.value=[{id:'app',project_id:'project-a',name:'app',workflows:flows}]
  s.runs.value=[{id:'run',application_id:'app',workflow_id:'flow-88',row_id:1}]
  s.connectDeliveryEvents()
  const {scope}=h.subscriptions[0].subscriber
  assert.deepEqual(scope().workflows,['flow-88'])
  s.openApplicationRuns(s.pagedApplicationCards.value[0])
  await vue.nextTick()
  const shown=()=>s.drawerWorkflows.value.map(row=>row.workflow.id)
  assert.deepEqual(shown(),['flow-88',...flows.slice(0,9).map(row=>row.id)])
  assert.deepEqual(scope().workflows,shown())
  s.changeWorkflowPage(2,10)
  assert.deepEqual(shown(),flows.slice(9,19).map(row=>row.id))
  assert.deepEqual(scope().workflows,['flow-88',...shown()])
  s.closeApplicationDetails()
  assert.deepEqual(scope().workflows,['flow-88'])
  s.stopDeliveryUpdates()
})

test('单个应用的运行、同步及部署变化只核对对应的应用，迟到的旧页信号不读其他应用',async()=>{
  const h=harness(),s=h.state
  s.applications.value=Array.from({length:100},(_,index)=>({id:'app-'+index,project_id:'project-a',name:'app-'+index,workflows:[]}))
  s.connectDeliveryEvents()
  const {event}=h.subscriptions[0].subscriber
  const emit=()=>event({type:'changed',resources:['pipeline_runs','deployments','application_sync'],changes:[
    {resource:'pipeline_runs',id:'run',application_id:'app-2'},
    {resource:'deployments',id:'deployment',application_id:'app-2'},
    {resource:'application_sync',id:'app-2'},
  ]})
  emit();emit();await h.fire(300)
  assert.deepEqual(h.reads.map(({path,ids})=>[path,ids]),[
    ['/pipeline-runs/latest-by-workflow',['app-2']],['/deployments/locations',['app-2']],['/applications',['app-2']],
  ])
  assert.equal(s.applications.value.length,99)
  emit();s.changeApplicationPage(2,10);await h.fire(300)
  assert.equal(h.reads.length,3)
  s.stopDeliveryUpdates()
})

test('发布计划仅补读本页成员的运行历史，不以流水线最近一次运行代替计划执行', async()=>{
  const h=harness(undefined,'release-plans'),s=h.state
  s.releasePlans.value=['a','b'].map(id=>({id,groups:[{applications:[{application_id:'app-'+id}]}]}))
  s.releasePlanWorkspace.value={visiblePlanIDs:['a']}
  h.auth.canAny=permissions=>!permissions.includes('application.read')
  s.connectDeliveryEvents()
  const {scope,event}=h.subscriptions[0].subscriber
  assert.deepEqual(scope().pipeline_runs,['app:app-a'])
  event({type:'changed',resources:['pipeline_runs'],changes:[
    {resource:'pipeline_runs',id:'run-a',application_id:'app-a'},
    {resource:'pipeline_runs',id:'run-b',application_id:'app-b'},
  ]})
  await h.fire(300)
  assert.deepEqual(h.reads,[{path:'/pipeline-runs?limit=200',ids:['app-a']}])
  s.stopDeliveryUpdates()
})

test('实例分页切换同步修改 Docker 和运行时订阅，关闭释放所有实例', async()=>{
  const h=harness(vue.watch),s=h.state
  const records=[]
  const workflows=Array.from({length:100},(_,i)=>{
    const id='flow-'+i,target={platform:'docker',host_id:'host-'+i,runtime_id:'endpoint-'+i}
    const {planID,targetID}=instances.workflowDeploymentIDs(id,'deploy')
    records.push({...target,id:'record-'+i,application_id:'app',workflow_id:id,pipeline_run_id:'run-'+i,deployment_plan_id:planID,target_id:targetID,deployment_plan_kind:'docker',container_name:'sample-'+i,row_id:i+1,status:'succeeded'})
    return {id,source:{config:{}},stages:[{tasks:[{id:'deploy',type:'deploy',config:{inline_deployment_plan:{kind:'docker',deployment_target:target}}}]}]}
  })
  s.applications.value=[{id:'app',project_id:'project-a',name:'app',workflows}]
  s.deployments.value=records
  s.connectDeliveryEvents()
  const {scope}=h.subscriptions[0].subscriber
  assert.equal(scope().deployment_runtime,undefined)
  const card=s.pagedApplicationCards.value[0]
  s.toggleApplicationDetails(card,'deployments');await vue.nextTick()
  assert.equal(card.deploymentInstances.length,100)
  const check=offset=>{
    const expected=card.deploymentInstances.slice(offset,offset+10)
    assert.deepEqual(scope().deployment_runtime,expected.map(record=>record.id))
    assert.deepEqual(scope().docker_containers,expected.map(record=>record.runtime_id))
    assert.deepEqual(h.reads.filter(read=>read.path==='/hosts').at(-1)?.ids,expected.map(record=>record.host_id).sort())
    assert.ok(!h.requests.includes('/kubernetes/clusters'))
    assert.deepEqual(scope().deployment_plans,[],'内联部署没有独立方案可订阅')
  }
  check(0)
  s.changeInstancePage(2,10);await vue.nextTick()
  check(10)
  assert.equal(h.requests.filter(path=>path.endsWith('/runtime')).length,20)
  s.closeApplicationDetails()
  assert.equal(scope().deployment_runtime,undefined)
  assert.equal(scope().docker_containers,undefined)
  s.stopDeliveryUpdates()
})
