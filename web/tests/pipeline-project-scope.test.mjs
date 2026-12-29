import assert from 'node:assert/strict'
import { test } from 'node:test'
import * as vue from 'vue'
import { loadFrontend } from './acceptanceHarness.mjs'

const settle = async () => { await vue.nextTick(); await new Promise(resolve => setImmediate(resolve)); await vue.nextTick() }
const deferred = () => { let resolve, reject; const promise = new Promise((yes, no) => { resolve = yes; reject = no }); return { promise, resolve, reject } }
const permissions = ['workflow.read','workflow.update','workflow.create','workflow.execute','application.read','build_plan.read','deployment_plan.read','notification.read','notification.create','notification.execute','delivery_variable.read','application_database.read','deployment.read']
const graph = (project = 'project-a', patch = {}) => ({ id: `flow-${project}`, project_id: project, application_id: `app-${project}`, schema_version: 1, name: `流水线 ${project}`, revision: 3, is_active: false, source: { id:'source', type:'trigger', name:'代码源', config:{branch:'main',events:['manual']} }, stages:[{id:'stage',name:'检查',tasks:[{id:'shell',type:'shell',name:'脚本',config:{script:'echo ok',environment_variables:{MODE:'test'}}}]}], ...patch })

async function harness({ codes = permissions, superuser = false, project = 'project-a', selected = project, query, get, put, post, mount = true, task = false } = {}) {
  const requests=[],notifications=[],confirmations=[],mounted=[],unmounts=[],routeUpdates=[],routeLeaves=[],events=[],navigations=[],timers=new Map()
  let timerID=0,stopped=false
  const auth=vue.reactive({...(superuser?{authorizationState:'ready'}:{}),user:{id:'operator-a',department_id:'department-a',project_id:project,is_superuser:superuser,permissions:[...codes]},canAny(required){return !!this.user&&(this.user.is_superuser||required.some(code=>this.user.permissions.includes(code)))}})
  const storage={selected},localStorage={getItem:key=>key==='edo.project'?storage.selected:null}
  const window=new EventTarget();window.setTimeout=callback=>{const id=++timerID;timers.set(id,callback);return id};window.clearTimeout=id=>timers.delete(id)
  const document={body:{classList:{add(){},remove(){},toggle(){}}}},route=vue.reactive({query:query||{application:'app-project-a',workflow:'flow-project-a'},fullPath:'/pipeline-plans/editor'})
  const router={async replace(value){if(value.query)route.query={...value.query}},async push(value){navigations.push(value)},resolve:()=>({href:'/test'})}
  const client=Object.fromEntries(['get','put','post'].map(method=>[method,async(path,bodyOrOptions,options)=>{
    const request={method,path,body:method==='get'?undefined:JSON.parse(JSON.stringify(bodyOrOptions??null)),options:method==='get'?bodyOrOptions:options};requests.push(request)
    const handler={get,put,post}[method];if(handler){const value=await handler(request);if(value)return value}
    const projectID=request.options?.headers['X-EDO-Project-ID']||project,workflow=graph(projectID)
    const data=path==='/workflows'?{workflows:[{...workflow,kind:'application',application_name:`应用 ${projectID}`}]}:path==='/settings/builtin-variables'?{variables:[{id:'builtin',kind:'environment',name:'EDO_COMMIT',scopes:['pipeline_script'],syntax:'$EDO_COMMIT',label:'提交'}]}:path==='/applications'?{applications:[{id:`app-${projectID}`,project_id:projectID,name:`应用 ${projectID}`,workflows:[workflow]}]}:path==='/workflow-templates'?{workflow_templates:[{...workflow,application_id:''}]}:path==='/build-plans'?{build_plans:[{id:`build-${projectID}`,name:'构建',is_active:true}]}:path==='/deployment-plans'?{deployment_plans:[{id:`deploy-${projectID}`,name:'部署',is_active:true}]}:path==='/notification-channels'?{channels:[{id:`channel-${projectID}`,name:'渠道',is_active:true,type:'webhook'}]}:path==='/delivery-variables'?{variables:[{project_id:projectID,name:`KEY_${projectID}`,is_secret:true,value:'不得保留'}]}:path==='/application-databases'?{databases:[{id:`db-${projectID}`,project_id:projectID,name:'数据库'}]}:path==='/environments'?{environments:[{id:`env-${projectID}`,project_id:projectID,name:'环境'}]}:{workflow,workflow_template:workflow,issues:[],valid:true}
    return {data}
  }]))
  const props=vue.reactive({node:{id:'shell',type:'shell',name:'检查',config:{script:'echo ok'}},disabled:false,buildNodes:[]})
  const component=loadFrontend(task?'../src/components/PipelineTaskControls.vue':'../src/views/PipelineEditorView.vue',{
    vue:{...vue,onMounted:fn=>mounted.push(fn),onBeforeUnmount:fn=>unmounts.push(fn)},
    'vue-router':{useRoute:()=>route,useRouter:()=>router,onBeforeRouteUpdate:fn=>routeUpdates.push(fn),onBeforeRouteLeave:fn=>routeLeaves.push(fn)},
    '@/utils/deploymentExecution':loadFrontend('../src/utils/deploymentExecution.ts'),
    '@/stores/auth':{useAuthStore:()=>auth},'@/api/client':{__esModule:true,default:client},'@/api/resources':{apiErrorMessage:()=> '当前项目操作失败'},
    'ant-design-vue':{Modal:{confirm(config){const value={...config,destroyed:false,destroy(){this.destroyed=true;config.afterClose?.()}};confirmations.push(value);return value}},message:Object.fromEntries(['success','warning','error'].map(kind=>[kind,text=>notifications.push({kind,text})]))},
  },{localStorage,window,document}).default
  const scope=vue.effectScope();let state
  scope.run(()=>{state=component.setup(props,{expose(){},emit:(event,...values)=>events.push({event,values})})})
  if(mount)mounted.forEach(fn=>fn());await settle()
  const stop=()=>{if(stopped)return;stopped=true;unmounts.forEach(fn=>fn());scope.stop();timers.clear()}
  return {state,auth,storage,window,route,router,props,requests,notifications,confirmations,routeUpdates,routeLeaves,events,navigations,timers,stop}
}
const writes=h=>h.requests.filter(item=>item.method!=='get')
const changeProject=async(h,id)=>{h.storage.selected=id;h.window.dispatchEvent(new Event('edo:projects-changed'));h.auth.user.project_id=id;h.route.query={application:`app-${id}`,workflow:`flow-${id}`};h.state.resetScope?.();await settle()}

test('分配应用不触发来源项目资源读取，原项目流水线不可打开或保存',async t=>{
 for(const superuser of [false,true]){
  const workflow=graph('owner-project')
  const h=await harness({superuser,get:request=>{
   if(request.path==='/applications')return{data:{applications:[{id:'app-project-a',project_id:'owner-project',owner_project_id:'owner-project',access_project_id:'project-a',is_shared:true,name:'分配应用',workflows:[workflow]}]}}
   if(request.path.endsWith('/workflows/flow-project-a'))return{data:{workflow,issues:[]}}
  }})
  t.after(h.stop)
  h.auth.authorizationState='ready';await settle()
  assert.deepEqual(h.state.applications.value,[])
  assert.equal(h.state.workflow.value,null)
  assert.equal(h.state.canEdit.value,false)
  assert.deepEqual(h.state.buildPlans.value,[])
  assert.equal(h.requests.some(item=>item.path.endsWith('/operation-resources')),false)
  assert.equal(h.requests.some(item=>item.options.headers['X-EDO-Project-ID']==='owner-project'),false)
  await h.state.save(false)
  assert.deepEqual(writes(h),[])
 }
})

test('本项目引用目录挂起不阻塞应用图，迟到的外项目资源不进入候选',async t=>{
 const pending=deferred(),h=await harness({superuser:true,get:request=>request.path.endsWith('/operation-resources')?pending.promise:undefined})
 t.after(h.stop)
 assert.equal(h.state.workflow.value.id,'flow-project-a')
 assert.equal(h.state.loading.value,false)
 assert.equal(h.state.projectBuildPlans.value.length,1)
 const request=h.requests.find(item=>item.path.endsWith('/operation-resources'))
 assert.equal(request.options.headers['X-EDO-Project-ID'],'project-a')
 pending.resolve({data:{application_id:'app-project-a',owner_project_id:'owner-project',access_project_id:'project-a',build_plans:[{id:'owner-build',name:'原构建',is_active:true,kind:'dockerfile'}]}})
 await settle()
 assert.deepEqual(h.state.buildPlans.value.map(item=>item.id),['build-project-a'])
 h.state.selectNode('shell');h.state.updateSelectedNode({name:'本项目修改'})
 await h.state.save(false)
 const saved=writes(h).find(item=>item.method==='put')
 assert.equal(saved.path,'/applications/app-project-a/workflows/flow-project-a')
 assert.equal(saved.options.headers['X-EDO-Project-ID'],'project-a')
 assert.equal(saved.body.stages[0].tasks[0].name,'本项目修改')
 h.state.applicationID.value='other-app';await settle();assert.deepEqual(h.state.buildPlans.value,[])
})

test('所属项目取消方案关联后仍回显已有任务，仅限制普通用户的独立方案修改',async t=>{
 for(const projectAssociated of [true,false])for(const superuser of [false,true]){
  const workflow=graph('project-a',{stages:[{id:'stage',name:'构建部署',tasks:[{id:'build',type:'build',name:'构建',config:{build_plan_id:'retained-build'}},{id:'deploy',type:'deploy',name:'部署',config:{deployment_plan_id:'retained-deploy'}}]}]})
  const h=await harness({superuser,codes:[...permissions,'build_plan.update','deployment_plan.update'],get:request=>{
   if(request.path==='/build-plans')return{data:{build_plans:[]}}
   if(request.path==='/deployment-plans')return{data:{deployment_plans:[]}}
   if(request.path==='/applications/app-project-a/workflows/flow-project-a')return{data:{workflow,valid:true,issues:[]}}
   if(request.path==='/applications/app-project-a/operation-resources')return{data:{application_id:'app-project-a',owner_project_id:'project-a',access_project_id:'project-a',build_plans:[{id:'retained-build',name:'已有构建方案',kind:'dockerfile',is_active:true,project_associated:projectAssociated}],deployment_plans:[{id:'retained-deploy',name:'已有部署方案',kind:'script',is_active:true,project_associated:projectAssociated}],repositories:[],image_registries:[],delivery_variables:[],environments:[],clusters:[],databases:[],hosts:[],notification_channels:[]}}
  }});t.after(h.stop)
  h.auth.authorizationState='ready';await settle()
  assert.equal(h.state.operationResources.restricts(),false)
  h.state.selectNode('build');assert.equal(h.state.selectedLibraryBuildPlan.value.name,'已有构建方案');assert.equal(h.state.selectedNode.value.config.build_plan_id,'retained-build');assert.equal(h.state.canModifyBuildPlan.value,superuser||projectAssociated)
  h.state.selectNode('deploy');assert.equal(h.state.selectedLibraryDeploymentPlan.value.name,'已有部署方案');assert.equal(h.state.selectedNode.value.config.deployment_plan_id,'retained-deploy');assert.equal(h.state.canModifyDeploymentPlan.value,superuser||projectAssociated)
  assert.equal(h.state.canSelectApplicationPlan('build_plans','retained-build'),superuser||projectAssociated)
  assert.equal(h.state.canSelectApplicationPlan('deployment_plans','retained-deploy'),superuser||projectAssociated)
  assert.equal(h.state.buildPlanOptions.value.find(item=>item.value==='retained-build').disabled,!superuser&&!projectAssociated)
  assert.equal(h.state.deploymentPlanOptions('deploy').find(item=>item.value==='retained-deploy').disabled,!superuser&&!projectAssociated)
  h.state.selectedNode.value.config.deployment_plan_id=undefined;h.state.selectedNode.value.config.deployment_source='plan';h.state.changeLibraryDeploymentPlan('retained-deploy')
  if(!superuser&&!projectAssociated)assert.equal(h.state.selectedNode.value.config.deployment_plan_id,undefined,'移除项目关联的方案不能作为新任务关联')
  h.state.selectNode('build');h.state.selectedNode.value.config.build_plan_id=undefined;h.state.selectedNode.value.config.build_source='plan';h.state.changeLibraryBuildPlan('retained-build')
  if(!superuser&&!projectAssociated)assert.equal(h.state.selectedNode.value.config.build_plan_id,undefined)
  assert.deepEqual(writes(h),[])
 }
})

test('部署来源在流水线自定义和选择已有方案之间切换，保留本次自定义草稿且不新建库记录',async t=>{
 const custom={name:'流水线自定义',kind:'docker',timeout_seconds:600,deployment_target:{platform:'docker',environment_id:'env-project-a'}}
 const h=await harness();t.after(h.stop)
 h.state.stages.value[0].tasks=[{id:'deploy',type:'deploy',name:'部署',config:{deployment_plan_id:'existing'}}]
 h.state.selectNode('deploy');await settle();assert.equal(h.state.deploymentSource(h.state.selectedNode.value),'plan')
 h.state.changeDeploymentSource('inline');h.state.editInlineDeployment();await settle();h.state.applyInlineDeployment(custom)
 assert.equal(h.state.selectedNode.value.config.deployment_plan_id,undefined);assert.equal(h.state.selectedNode.value.config.inline_deployment_plan.name,custom.name)
 h.state.changeDeploymentSource('plan');assert.equal(h.state.selectedNode.value.config.inline_deployment_plan,undefined)
 assert.equal(h.state.selectedNode.value.config.deployment_plan_id,'existing')
 h.state.changeDeploymentSource('inline');assert.equal(h.state.selectedNode.value.config.inline_deployment_plan.name,custom.name)
 assert.equal(writes(h).length,0)
 await changeProject(h,'project-b');assert.equal(h.state.inlineDeploymentOpen.value,false)
})

const linkedPlan={id:'existing',name:'已关联方案',kind:'docker',is_active:true,timeout_seconds:120,deployment_target_id:'target',deployment_target:{id:'target',platform:'docker',environment_id:'env-project-a'}}
async function linkedHarness(options={}){
 const workflow=graph('project-a',{stages:[{id:'stage',name:'部署',tasks:[{id:'deploy',type:'deploy',name:'部署应用',config:{deployment_plan_id:'existing'}}]}]})
 const h=await harness({...options,get:request=>options.get?.(request)||(request.path==='/deployment-plans'?{data:{deployment_plans:[linkedPlan]}}:request.path==='/applications/app-project-a/workflows/flow-project-a'?{data:{workflow,issues:[]}}:undefined)})
 h.state.selectNode('deploy');await settle();return h
}

test('正常读取后自动回显已有库方案，重复来源事件和重新打开均不清空关联',async t=>{
 const h=await linkedHarness({codes:[...permissions,'deployment_plan.update']});t.after(h.stop)
 assert.equal(h.state.deploymentSource(h.state.selectedNode.value),'plan')
 assert.equal(h.state.selectedLibraryDeploymentPlan.value.name,'已关联方案')
 assert.equal(h.state.changingDeploymentPlanNodeID.value,'')
 h.state.changeDeploymentSource('plan');assert.equal(h.state.dirty.value,false)
 h.state.selectNode('source');h.state.selectNode('deploy');await settle()
 assert.equal(h.state.selectedNode.value.config.deployment_plan_id,'existing')
 h.state.modifyLinkedDeploymentPlan()
 assert.deepEqual(h.navigations.map(({path,query})=>({path,query})),[{path:'/deployment-plans',query:{plan:'existing',edit:'1'}}])
 assert.deepEqual(h.navigations[0].state.deployment_execution_handoff,{plan_id:'existing',user_id:'operator-a',project_id:'project-a',config_json:'{}'})
 assert.deepEqual(writes(h),[])
})

test('已有选择必须先更换，再选有效方案；切回选择方案恢复原关联',async t=>{
 const h=await linkedHarness();t.after(h.stop)
 h.state.deploymentPlans.value.push({...linkedPlan,id:'other',name:'另一方案'})
 h.state.changeLibraryDeploymentPlan('other');assert.equal(h.state.dirty.value,false)
 h.state.unlockDeploymentPlanSelection();assert.equal(h.state.changingDeploymentPlanNodeID.value,'deploy')
 h.state.closePanel();h.state.selectNode('deploy');await settle()
 assert.equal(h.state.changingDeploymentPlanNodeID.value,'')
 h.state.unlockDeploymentPlanSelection()
 h.state.changeLibraryDeploymentPlan('missing');assert.equal(h.state.selectedNode.value.config.deployment_plan_id,'existing')
 h.state.changeLibraryDeploymentPlan('other');assert.equal(h.state.selectedNode.value.config.deployment_plan_id,'other')
 assert.equal(h.state.changingDeploymentPlanNodeID.value,'')
 h.state.changeDeploymentSource('inline');h.state.changeDeploymentSource('plan')
 assert.equal(h.state.selectedNode.value.config.deployment_plan_id,'other')
})

test('停用或丢失方案可安全回显原选择，无查看或修改权限不允许跳转修改',async t=>{
 const inactive=await linkedHarness({get:r=>r.path==='/deployment-plans'?{data:{deployment_plans:[{...linkedPlan,is_active:false}]}}:undefined});t.after(inactive.stop)
 assert.deepEqual(inactive.state.deploymentPlanOptions('deploy').map(({label,disabled})=>({label,disabled})),[{label:'已关联方案',disabled:true}])
 assert.equal(inactive.state.selectedNode.value.config.deployment_plan_id,'existing')
 inactive.state.modifyLinkedDeploymentPlan();assert.deepEqual(inactive.navigations,[])
 const missing=await linkedHarness({get:r=>r.path==='/deployment-plans'?{data:{deployment_plans:[]}}:undefined});t.after(missing.stop)
 assert.equal(missing.state.deploymentPlanOptions('deploy')[0].label,'原部署方案不可用')
 assert.equal(missing.state.selectedNode.value.config.deployment_plan_id,'existing')
 const denied=await linkedHarness({codes:permissions.filter(code=>code!=='deployment_plan.read').concat('deployment_plan.update')});t.after(denied.stop)
 assert.equal(denied.state.selectedLibraryDeploymentPlan.value,undefined)
 assert.equal(denied.state.deploymentPlanOptions('deploy')[0].label,'无权查看原部署方案')
 denied.state.modifyLinkedDeploymentPlan();assert.deepEqual(denied.navigations,[])
})

// 真实用户与项目初始化通过页面正常的资源读取完成；不直接赋值绕过权限上下文。
test('流水线编辑按当前项目加载应用图及选项，所有请求固定范围',async t=>{
  const h=await harness();t.after(h.stop)
  assert.equal(h.state.workflow.value.id,'flow-project-a');assert.equal(h.state.canEdit.value,true)
  assert.ok(h.requests.every(request=>request.options.headers['X-EDO-Project-ID']==='project-a'));assert.deepEqual(writes(h),[])
})

test('未选项目、范围与已加载角色不匹配、没有read权限均不加载编辑器',async t=>{
  for(const options of [{selected:''},{selected:'project-b'},{codes:['workflow.update']}]){
    const h=await harness(options);t.after(h.stop);await h.state.loadResources();await h.state.save(true);h.state.requestSave();await h.state.validateGraph()
    assert.deepEqual(h.requests,[]);assert.equal(h.state.workflow.value,null);assert.equal(h.state.saveConfirmOpen.value,false);assert.ok(h.state.scopeError.value)
  }
})


test('只读角色可检查当前图，但不能保存启用或新增通知渠道',async t=>{
  const h=await harness({codes:['workflow.read','application.read']});t.after(h.stop)
  await h.state.validateGraph();assert.equal(h.requests.filter(item=>item.method==='post'&&item.path.endsWith('/validate')).length,1)
  assert.equal(await h.state.save(true),false);h.state.requestSave();h.state.openNotificationChannelModal();await h.state.createNotificationChannel()
  assert.equal(h.requests.filter(item=>item.method==='put').length,0);assert.equal(h.state.saveConfirmOpen.value,false);assert.equal(h.state.notificationChannelModalOpen.value,false);assert.ok(h.notifications.some(item=>item.text==='结构检查通过。'))
})

test('旧项目保存请求被冻结并中止，迟到成功不恢复图或抹掉新草稿',async t=>{
  const pending=deferred(),h=await harness({put:()=>pending.promise});t.after(h.stop)
  h.state.selectNode('source');h.state.updateSelectedNode({name:'旧草稿'});const saving=h.state.save(false,true)
  const request=writes(h)[0];assert.equal(request.options.headers['X-EDO-Project-ID'],'project-a')
  await changeProject(h,'project-b');assert.equal(request.options.signal.aborted,true)
  h.state.selectNode('source');h.state.updateSelectedNode({name:'新项目草稿'})
  pending.resolve({data:{workflow:graph('project-a',{name:'旧成功'}),issues:[]}});assert.equal(await saving,false)
  assert.equal(h.state.workflow.value.id,'flow-project-b');assert.equal(h.state.sources.value[0].name,'新项目草稿');assert.deepEqual(h.notifications,[])
})

test('旧启用确认与已排程自动保存回调在撤销角色后均不能写入',async t=>{
  const h=await harness();t.after(h.stop)
  h.state.workflow.value.is_active=true;h.state.requestSave();assert.equal(h.state.saveConfirmOpen.value,true)
  h.state.workflow.value.is_active=false;h.state.selectNode('source');h.state.updateSelectedNode({name:'待保存'});const callback=[...h.timers.values()][0]
  h.auth.user.permissions=['workflow.read'];await settle();await h.state.confirmSaveUpdate();await callback?.();await h.state.save(false)
  assert.equal(h.state.saveConfirmOpen.value,false);assert.deepEqual(writes(h),[]);assert.equal(h.state.canEdit.value,false)
})

test('项目选择变化但事件未派发，也不能以旧图向新项目修改',async t=>{
  const h=await harness();t.after(h.stop);h.storage.selected='project-b'
  await h.state.save(true);await h.state.validateGraph();h.state.requestSave();assert.deepEqual(writes(h),[])
})

test('迟到资源列表和详情不能覆盖新项目图、构建方案或渠道',async t=>{
  const pending=deferred(),h=await harness({get:request=>request.path==='/applications'&&request.options.headers['X-EDO-Project-ID']==='project-a'?pending.promise:undefined});t.after(h.stop)
  const old=h.requests.find(item=>item.path==='/applications');await changeProject(h,'project-b')
  pending.resolve({data:{applications:[{id:'app-project-a',name:'旧应用',workflows:[graph()]}]}});await settle()
  assert.equal(old.options.signal.aborted,true);assert.equal(h.state.workflow.value.id,'flow-project-b');assert.equal(h.state.buildPlans.value[0].id,'build-project-b');assert.equal(h.state.notificationChannels.value[0].id,'channel-project-b')
})

test('项目变更清空通知密钥草稿和确认，旧创建结果不会加入新任务',async t=>{
  const pending=deferred(),h=await harness({post:request=>request.path==='/notification-channels'?pending.promise:undefined});t.after(h.stop)
  h.state.selectNode('shell');h.state.openNotificationChannelModal();Object.assign(h.state.notificationChannelForm,{name:'旧渠道',endpoint:'https://example.test/hook',token:'旧密钥'})
  const creating=h.state.createNotificationChannel();await changeProject(h,'project-b')
  assert.equal(h.state.notificationChannelForm.token,'');assert.equal(h.state.notificationChannelModalOpen.value,false)
  pending.resolve({data:{channel:{id:'old-channel',name:'旧',is_active:true}}});await creating
  assert.ok(!h.state.notificationChannels.value.some(item=>item.id==='old-channel'));assert.deepEqual(h.notifications,[])
})

test('确认删除阶段后切图或撤权不会删除新图同名ID阶段',async t=>{
  const h=await harness();t.after(h.stop);h.state.removeStage(h.state.stages.value[0]);const confirmation=h.confirmations[0]
  await changeProject(h,'project-b');assert.equal(confirmation.destroyed,true);confirmation.onOk()
  assert.equal(h.state.stages.value.length,1);assert.equal(h.state.dirty.value,false)
})

test('路由切换等待期间切项目，旧详情响应不能更新图与路由身份',async t=>{
  const pending=deferred(),h=await harness({get:request=>request.path==='/workflow-templates/template-other'?pending.promise:undefined});t.after(h.stop)
  h.state.templates.value.push({...graph(),id:'template-other',application_id:''})
  const navigation=h.routeUpdates[0]({query:{template:'template-other'}});await settle();const request=h.requests.find(item=>item.path==='/workflow-templates/template-other')
  await changeProject(h,'project-b');pending.resolve({data:{workflow_template:{...graph(),id:'template-other'},issues:[]}})
  assert.equal(await navigation,false);assert.equal(request.options.signal.aborted,true);assert.equal(h.state.workflow.value.id,'flow-project-b');assert.equal(h.state.applicationID.value,'app-project-b')
})

test('403或卸载中止所有编辑请求，不保留受限图/脚本/内联输入',async t=>{
  const h=await harness({put:()=>{throw {response:{status:403}}}});t.after(h.stop)
  h.state.selectNode('source');h.state.updateSelectedNode({name:'不能保留'});h.state.environmentVariableTexts.shell='TOKEN=不应保留';await h.state.save(false)
  assert.equal(h.state.workflow.value,null);assert.deepEqual(h.state.sources.value,[]);assert.deepEqual({...h.state.environmentVariableTexts},{});assert.match(h.state.scopeError.value,/当前项目操作失败/)
  const late=deferred(),unmounted=await harness({put:()=>late.promise});t.after(unmounted.stop);const saving=unmounted.state.save(false);const request=writes(unmounted)[0];unmounted.stop();assert.equal(request.options.signal.aborted,true)
  late.resolve({data:{workflow:graph(),issues:[]}});assert.equal(await saving,false);assert.deepEqual(unmounted.notifications,[])
})

test('SQL 检查仅展示支持的方言，已有未知方言待用户重新选择',async t=>{
  const h=await harness({task:true});t.after(h.stop)
  assert.deepEqual(h.state.sqlDialects.map(item=>item.value),['postgres','ansi','tsql','bigquery','snowflake','oracle'])
  h.state.chooseTool('sqlfluff')
  assert.equal(h.events.at(-1).values[0].check.dialect,'postgres')
  h.props.node.config.check={tool:'sqlfluff',dialect:'unsupported',path:'sql'}
  assert.equal(h.state.selectedDialect.value,undefined)
  assert.equal(h.props.node.config.check.dialect,'unsupported')
  h.props.node.config.check.dialect='postgres'
  assert.equal(h.state.selectedDialect.value,'postgres')
})

test('任务引用只保留当前项目名称，不在内存中保留变量内容',async t=>{
  const h=await harness({task:true});t.after(h.stop)
  assert.deepEqual(h.state.variables.value,[{name:'KEY_project-a',is_secret:true}]);assert.deepEqual(h.state.variableOptions.value[0],{value:'KEY_project-a',label:'KEY_project-a',secret:true,format:undefined})
  assert.ok(h.requests.every(request=>request.options.headers['X-EDO-Project-ID']==='project-a'))
})

test('部署任务只额外选择共享引用，自动配置不重复出现，已有显式引用仍可编辑',async t=>{
  const h=await harness({task:true,get:request=>request.path==='/delivery-variables'?{data:{variables:[{project_id:'project-a',name:'APP_ENV',usage:'deploy',kind:'env_text',auto_deploy:true,is_secret:true,value:'不保留内容'},{project_id:'project-a',name:'SHARED',usage:'deploy',kind:'env',is_secret:false}]}}:undefined});t.after(h.stop)
  h.props.node.type='deploy';await settle()
  assert.deepEqual(h.state.variableOptions.value.map(item=>item.value),['SHARED'])
  assert.equal(JSON.stringify(h.state.variables.value).includes('不保留内容'),false)
  h.props.node.config.variable_names=['APP_ENV'];await settle()
  assert.deepEqual(h.state.variableOptions.value.map(item=>item.value),['APP_ENV','SHARED'])
})

test('任务引用角色撤销与切项目立即清理选项，旧响应不能回填',async t=>{
  const pending=deferred(),h=await harness({task:true,get:request=>request.path==='/delivery-variables'&&request.options.headers['X-EDO-Project-ID']==='project-a'?pending.promise:undefined});t.after(h.stop)
  h.storage.selected='project-b';h.window.dispatchEvent(new Event('edo:projects-changed'));h.auth.user.project_id='project-b';await settle()
  pending.resolve({data:{variables:[{project_id:'project-a',name:'OLD',is_secret:true}]}});await settle();assert.equal(h.state.variables.value[0].name,'KEY_project-b')
  h.auth.user.permissions=['workflow.read','workflow.update'];await settle();assert.deepEqual(h.state.variables.value,[]);assert.deepEqual(h.state.databases.value,[]);assert.deepEqual(h.state.environments.value,[])
})

test('禁用或没有workflow.update时任务配置回调不能发出本地修改',async t=>{
  const h=await harness({task:true,codes:['workflow.read','delivery_variable.read']});t.after(h.stop)
  h.state.chooseTool('migration');h.state.updateCache({paths:['.cache']});assert.deepEqual(h.events,[])
  h.auth.user.permissions=permissions;await settle();h.props.disabled=true;h.state.chooseTool('script');assert.deepEqual(h.events,[])
  h.props.disabled=false;h.state.chooseTool('script');assert.equal(h.events.length,1)
})

test('只有流水线查看权限时可从统一目录打开应用流水线，不额外要求应用查看权限',async t=>{
 const h=await harness({codes:['workflow.read']});t.after(h.stop)
 assert.equal(h.state.workflow.value.id,'flow-project-a');assert.ok(h.requests.some(r=>r.path==='/workflows'));assert.equal(h.requests.some(r=>r.path==='/applications'),false)
 assert.equal(h.state.canEdit.value,false)
})

test('构建任务不为已移除的变量表单读取资源，也不清空已有引用',async t=>{
 const h=await harness({task:true});t.after(h.stop)
 h.props.node={id:'build',type:'build',name:'镜像构建',config:{variable_names:['KEEP_ME'],variable_environment_id:'saved-group',image_tag:'old-tag'}}
 await settle();h.requests.length=0
 await h.state.load()
 assert.deepEqual(h.requests,[])
 assert.deepEqual(h.state.variables.value,[])
 assert.deepEqual(h.state.environments.value,[])
 assert.deepEqual(h.props.node.config.variable_names,['KEEP_ME'])
 assert.equal(h.props.node.config.variable_environment_id,'saved-group')
})

test('从常规配置修改镜像 Tag 保存时保留原项目变量与主机组引用',async t=>{
 for(const inline of [false,true]){
  const config={image_name:'saved-image',image_tag:'old-tag',variable_names:['KEEP_ME'],variable_environment_id:'saved-group',...(inline?{inline_build:{kind:'dockerfile',name:'内联构建',dockerfile_path:'Dockerfile',context_path:'.'}}:{build_plan_id:'build-project-a'})}
  const workflow=graph('project-a',{stages:[{id:'build-stage',name:'构建',tasks:[{id:'build',name:'镜像构建',type:'build',config}]}]})
  const h=await harness({get:r=>r.path==='/applications/app-project-a/workflows/flow-project-a'?{data:{workflow,issues:[]}}:undefined});t.after(h.stop)
  h.state.selectNode('build');h.state.updateSelectedNode({},{image_tag:'${EDO_GIT_TAG}'})
  await h.state.save(false)
  const saved=writes(h).find(r=>r.method==='put').body.stages[0].tasks[0].config
  assert.equal(saved.image_tag,'${EDO_GIT_TAG}')
  assert.equal(saved.image_name,'saved-image')
  assert.deepEqual(saved.variable_names,['KEEP_ME'])
  assert.equal(saved.variable_environment_id,'saved-group')
 }
})

const linkedBuildPlan={id:'shared-build',name:'通用镜像构建',kind:'dockerfile',dockerfile_path:'Dockerfile',context_path:'.',image_registry_id:'registry',is_active:true,timeout_seconds:1800}
async function linkedBuildHarness(options={}){
 const workflow=graph('project-a',{stages:[{id:'build-stage',name:'构建',tasks:[{id:'build',type:'build',name:'镜像构建',config:{build_plan_id:'shared-build',image_tag:'${EDO_GIT_TAG}',variable_names:['KEEP_ME']}}]}]})
 const h=await harness({...options,get:r=>options.get?.(r)||(r.path==='/build-plans'?{data:{build_plans:[linkedBuildPlan]}}:r.path==='/applications/app-project-a/workflows/flow-project-a'?{data:{workflow,issues:[]}}:undefined)})
 h.state.selectNode('build');await settle();return h
}
const scriptPlan={...linkedBuildPlan,kind:'script',script:'npm ci',runtime_image:'node:24-alpine'}
const scriptBuildOptions={get:r=>r.path==='/build-plans'?{data:{build_plans:[scriptPlan,{...linkedBuildPlan,id:'replacement'}]}}:undefined}
test('自定义构建的运行镜像按任务覆盖，清空后继续继承构建方案',async t=>{
 for(const clear of [false,true]){
  const h=await linkedBuildHarness(scriptBuildOptions);t.after(h.stop)
  assert.equal(h.state.selectedNode.value.config.runtime_image,undefined)
  h.state.updateSelectedBuildRuntimeImage('node:latest')
  await h.state.save(false)
  assert.equal(writes(h).length,0)
  assert.equal(h.state.propertyTab.value,'advanced')
  assert.match(h.notifications.at(-1).text,/latest/)
  h.state.updateSelectedBuildRuntimeImage('node:22-alpine')
  if(clear)h.state.updateSelectedBuildRuntimeImage('')
  assert.equal(h.state.selectedBuildPlan.value.runtime_image,'node:24-alpine')
  await h.state.save(false)
  const saved=writes(h).find(r=>r.method==='put').body.stages[0].tasks[0].config
  assert.equal(saved.runtime_image,clear?undefined:'node:22-alpine')
  assert.equal(saved.inline_build,undefined)
  assert.equal(saved.build_plan_id,'shared-build')
  assert.equal(writes(h).some(r=>r.path==='/build-plans'),false)
 }
})
test('切换方案来源独立保留运行镜像，修改内联镜像解除旧语言绑定，镜像构建禁用该字段',async t=>{
 const h=await linkedBuildHarness(scriptBuildOptions);t.after(h.stop)
 const config=()=>h.state.selectedNode.value.config
 h.state.updateSelectedBuildRuntimeImage('node:22-alpine')
 h.state.changeBuildSource('inline')
 assert.equal(config().runtime_image,undefined)
 assert.equal(config().inline_build.runtime_image,'alpine:3.22')
 h.state.updateSelectedNode({},{inline_build:{...config().inline_build,runtime_image:'node:24-alpine'},runtime_image:'node:24-alpine',toolchain_language:'nodejs',toolchain_version:'24'})
 h.state.changeBuildSource('plan')
 assert.equal(config().runtime_image,'node:22-alpine')
 assert.equal(config().toolchain_language,undefined)
 h.state.changeBuildSource('inline')
 assert.equal(config().toolchain_language,'nodejs')
 h.state.updateSelectedBuildRuntimeImage('node:20-alpine')
 h.state.changeBuildSource('plan')
 h.state.unlockBuildPlanSelection()
 h.state.changeLibraryBuildPlan('replacement')
 assert.equal(h.state.selectedBuildPlan.value.kind,'dockerfile')
 h.state.updateSelectedBuildRuntimeImage('node:18-alpine')
 assert.equal(config().runtime_image,undefined)
 h.state.changeBuildSource('inline')
 await h.state.save(false)
 const saved=writes(h).find(r=>r.method==='put').body.stages[0].tasks[0].config
 assert.equal(saved.inline_build.runtime_image,'node:20-alpine')
 assert.equal(saved.runtime_image,undefined)
 assert.equal(saved.toolchain_language,undefined)
 assert.equal(saved.toolchain_version,undefined)
})
test('构建任务回显通用方案，修改跳到准确方案且更换需要显式解锁',async t=>{
 const h=await linkedBuildHarness({codes:[...permissions,'build_plan.update']});t.after(h.stop)
 assert.equal(h.state.buildSource(h.state.selectedNode.value),'plan')
 assert.equal(h.state.selectedLibraryBuildPlan.value.dockerfile_path,'Dockerfile')
 assert.equal(h.state.canModifyBuildPlan.value,true)
 h.state.modifyLinkedBuildPlan()
 assert.deepEqual(h.navigations[0].query,{plan:'shared-build',edit:'1',return_to:'/pipeline-plans/editor'})
 h.state.buildPlans.value.push({...linkedBuildPlan,id:'replacement'})
 h.state.changeLibraryBuildPlan('replacement');assert.equal(h.state.selectedNode.value.config.build_plan_id,'shared-build')
 h.state.unlockBuildPlanSelection();h.state.changeLibraryBuildPlan('replacement')
 assert.equal(h.state.selectedNode.value.config.build_plan_id,'replacement')
 assert.equal(h.state.selectedNode.value.config.inline_build,undefined)
})
test('构建来源二选一并保留自定义和通用草稿，保存不创建通用方案记录',async t=>{
 const h=await linkedBuildHarness();t.after(h.stop)
 h.state.changeBuildSource('inline')
 h.state.updateSelectedNode({},{inline_build:{...linkedBuildPlan,id:'',context_path:'worker'},cache:{key:'keep-cache',paths:['.cache'],lock_files:[]},build_outputs:undefined})
 h.state.changeBuildSource('plan')
 assert.equal(h.state.selectedNode.value.config.inline_build,undefined)
 assert.equal(h.state.selectedNode.value.config.build_plan_id,'shared-build')
 assert.equal(h.state.selectedNode.value.config.cache,undefined)
 h.state.changeBuildSource('inline')
 assert.equal(h.state.selectedNode.value.config.inline_build.context_path,'worker')
 assert.equal(h.state.selectedNode.value.config.cache.key,'keep-cache')
 assert.equal(h.state.selectedNode.value.config.build_plan_id,undefined)
 assert.equal(h.state.selectedNode.value.config.image_tag,'${EDO_GIT_TAG}')
 await h.state.save(false)
 const write=writes(h).find(r=>r.method==='put')
 assert.equal(write.body.stages[0].tasks[0].config.inline_build.context_path,'worker')
 assert.equal(write.body.stages[0].tasks[0].config.build_plan_id,undefined)
 assert.deepEqual(write.body.stages[0].tasks[0].config.variable_names,['KEEP_ME'])
 assert.equal(writes(h).some(r=>r.path==='/build-plans'),false)
})

test('脚本方案切回当前任务配置保留构建类型，往返与保存不创建库方案',async t=>{
 const scriptPlan={...linkedBuildPlan,kind:'script',script:'printf shared',artifact_path:'dist'}
 const h=await linkedBuildHarness({get:r=>r.path==='/build-plans'?{data:{build_plans:[scriptPlan]}}:undefined});t.after(h.stop)
 assert.equal(h.state.selectedBuildPlan.value.kind,'script')
 h.state.changeBuildSource('inline')
 assert.equal(h.state.selectedNode.value.config.inline_build.kind,'script')
 h.state.updateSelectedNode({},{inline_build:{...h.state.selectedNode.value.config.inline_build,script:'printf task-local'}})
 h.state.changeBuildSource('plan')
 assert.equal(h.state.selectedBuildPlan.value.kind,'script')
 assert.equal(h.state.selectedLibraryBuildPlan.value.script,'printf shared')
 h.state.changeBuildSource('inline')
 assert.equal(h.state.selectedNode.value.config.inline_build.kind,'script')
 assert.equal(h.state.selectedNode.value.config.inline_build.script,'printf task-local')
 await h.state.save(false)
 const write=writes(h).find(r=>r.method==='put')
 assert.equal(write.body.stages[0].tasks[0].config.inline_build.kind,'script')
 assert.equal(write.body.stages[0].tasks[0].config.inline_build.script,'printf task-local')
 assert.equal(writes(h).some(r=>r.path==='/build-plans'),false)
})
test('原构建方案停用或无权查看时保留关联，不自动改成自定义或其他方案',async t=>{
 for(const canRead of [true,false]){
  const h=await linkedBuildHarness({codes:permissions.filter(code=>canRead||code!=='build_plan.read')});t.after(h.stop)
  if(canRead)h.state.projectBuildPlans.value=[{...linkedBuildPlan,is_active:false}]
  await settle()
  assert.equal(h.state.buildSource(h.state.selectedNode.value),'plan')
  assert.equal(h.state.selectedBuildPlanOptions.value[0].value,'shared-build')
  assert.equal(h.state.selectedBuildPlanOptions.value[0].disabled,true)
  assert.equal(h.state.selectedNode.value.config.build_plan_id,'shared-build')
  assert.equal(writes(h).length,0)
 }
})


for(const templateTarget of [undefined,'runtime'])test(`target 继承模板 ${templateTarget??'空值'}，库方案与内联任务均可覆盖且清空不回退`,async t=>{
 const plan={...linkedBuildPlan,...(templateTarget===undefined?{}:{target_stage:templateTarget})}
 const h=await linkedBuildHarness({get:r=>r.path==='/build-plans'?{data:{build_plans:[plan]}}:undefined});t.after(h.stop)
 assert.equal(h.state.selectedBuildTarget.value,templateTarget??'')
 assert.equal(h.state.selectedNode.value.config.target_stage,undefined)
 h.state.updateSelectedBuildTarget('builder')
 assert.equal(h.state.selectedBuildTarget.value,'builder')
 assert.equal(h.state.selectedLibraryBuildPlan.value.target_stage,templateTarget)
 assert.equal(h.state.selectedNode.value.config.inline_build,undefined)
 h.state.changeBuildSource('inline');assert.equal(h.state.selectedBuildTarget.value,'builder')
 h.state.changeBuildSource('plan');assert.equal(h.state.selectedBuildTarget.value,'builder')
 h.state.updateSelectedBuildTarget('')
 assert.equal(h.state.selectedBuildTarget.value,'')
 await h.state.save(false)
 const saved=writes(h).find(r=>r.method==='put').body.stages[0].tasks[0].config
 assert.equal(saved.target_stage,'')
 assert.equal(saved.build_plan_id,'shared-build')
 assert.equal(saved.inline_build,undefined)
 assert.equal(writes(h).some(r=>r.path.startsWith('/build-plans')),false)
 // 重新加载已保存任务，明确空值不能被非空模板覆盖。
 h.state.stages.value=[{id:'build-stage',name:'构建',tasks:[{id:'build',name:'镜像构建',type:'build',config:saved}]}]
 h.state.selectNode('build');assert.equal(h.state.selectedBuildTarget.value,'')
 h.auth.user.permissions=['workflow.read','build_plan.read'];await settle()
 h.state.stages.value=[{id:'build-stage',name:'构建',tasks:[{id:'build',name:'镜像构建',type:'build',config:saved}]}]
 h.state.selectNode('build');h.state.updateSelectedBuildTarget('forbidden')
 assert.equal(h.state.selectedNode.value.config.target_stage,'')
})

test('没有任务覆盖值时显示当前模板值，切换模板跟随新值，显式覆盖后保持任务优先',async t=>{
 const h=await linkedBuildHarness({get:r=>r.path==='/build-plans'?{data:{build_plans:[{...linkedBuildPlan,target_stage:'runtime'},{...linkedBuildPlan,id:'second',target_stage:'worker'}]}}:undefined});t.after(h.stop)
 assert.equal(h.state.selectedBuildTarget.value,'runtime')
 h.state.unlockBuildPlanSelection();h.state.changeLibraryBuildPlan('second')
 assert.equal(h.state.selectedBuildTarget.value,'worker')
 h.state.updateSelectedBuildTarget('custom')
 h.state.unlockBuildPlanSelection();h.state.changeLibraryBuildPlan('shared-build')
 assert.equal(h.state.selectedBuildTarget.value,'custom')
 assert.equal(h.state.selectedLibraryBuildPlan.value.target_stage,'runtime')
})

test('无效 target 即使切回常规配置也阻止保存并定位高级配置，修正后可以保存',async t=>{
 const h=await linkedBuildHarness();t.after(h.stop)
 h.state.changeBuildSource('inline')
 h.state.updateSelectedBuildTarget('web,api')
 h.state.propertyTab.value='common'
 await h.state.save(false)
 assert.equal(writes(h).length,0)
 assert.equal(h.state.propertyTab.value,'advanced')
 assert.equal(h.state.selectedNode.value.config.target_stage,'web,api')
 assert.match(h.notifications.at(-1).text,/只能填写一个阶段名/)
 h.state.updateSelectedBuildTarget('')
 await h.state.save(false)
 assert.equal(writes(h).find(r=>r.method==='put').body.stages[0].tasks[0].config.target_stage,'')
})


for(const fallback of [undefined,'linux/arm64'])test(`构建平台默认/继承 ${fallback??'amd64'}，任务选择覆盖并独立保存`,async t=>{
 const plan={...linkedBuildPlan,...(fallback?{platform:fallback}:{})}
 const h=await linkedBuildHarness({get:r=>r.path==='/build-plans'?{data:{build_plans:[plan]}}:undefined});t.after(h.stop)
 assert.equal(h.state.selectedBuildPlatform.value,fallback??'linux/amd64')
 h.state.updateSelectedBuildPlatform('linux/arm64')
 assert.equal(h.state.selectedBuildPlatform.value,'linux/arm64')
 assert.equal(h.state.selectedLibraryBuildPlan.value.platform,fallback)
 h.state.changeBuildSource('inline');h.state.changeBuildSource('plan')
 assert.equal(h.state.selectedBuildPlatform.value,'linux/arm64')
 await h.state.save(false)
 const saved=writes(h).find(r=>r.method==='put').body.stages[0].tasks[0].config
 assert.equal(saved.build_platform,'linux/arm64')
 assert.equal(writes(h).some(r=>r.path.startsWith('/build-plans')),false)
 h.auth.user.permissions=['workflow.read','build_plan.read'];await settle()
 h.state.stages.value=[{id:'build-stage',name:'构建',tasks:[{id:'build',name:'镜像构建',type:'build',config:saved}]}]
 h.state.selectNode('build');h.state.updateSelectedBuildPlatform('linux/amd64')
 assert.equal(h.state.selectedNode.value.config.build_platform,'linux/arm64')
})

for (const [path, key] of [['/applications', 'applications'], ['/workflow-templates', 'templates'], ['/build-plans', 'buildPlans'], ['/deployment-plans', 'deploymentPlans'], ['/notification-channels', 'notifications']]) {
  test(`目录 ${path} 挂起不阻塞流水线图，失败和重试不覆盖任务草稿`, async t => {
    const pending = deferred()
    let blocked = true
    const h = await harness({ get: request => request.path === path && blocked ? pending.promise : undefined })
    t.after(h.stop)
    assert.equal(h.state.workflow.value?.id, 'flow-project-a')
    assert.equal(h.state.loading.value, false)
    assert.equal(h.state.resourceStates[key].loading, true)
    assert.equal(h.state.workflowOptions.value[0].label, '流水线 project-a')
    h.state.selectNode('shell')
    h.state.updateSelectedNode({ name: '尚未保存的任务名称' })
    pending.reject(new Error('读取超时'))
    await settle()
    assert.equal(h.state.scopeError.value, '')
    assert.ok(h.state.resourceStates[key].error)
    assert.equal(h.state.stages.value[0].tasks[0].name, '尚未保存的任务名称')
    blocked = false
    await h.state.loadEditorResource(key)
    assert.equal(h.state.resourceStates[key].error, '')
    assert.equal(h.state.resourceStates[key].ready, true)
    assert.equal(h.state.stages.value[0].tasks[0].name, '尚未保存的任务名称')
    assert.equal(h.state.dirty.value, true)
    assert.deepEqual(writes(h), [])
  })
}

test('直接打开共用流水线不等待目录；加载中不能将方案误报为失效', async t => {
  const pending = deferred()
  const h = await harness({ query: { template: 'flow-project-a' }, get: request => ['/workflow-templates', '/build-plans', '/deployment-plans'].includes(request.path) ? pending.promise : undefined })
  t.after(h.stop)
  assert.equal(h.state.workflow.value?.id, 'flow-project-a')
  assert.equal(h.state.loading.value, false)
  assert.equal(h.state.templateOptions.value[0].label, '流水线 project-a')
  assert.match(h.state.resourceReferenceLabel('deploymentPlans', '原部署方案不可用'), /正在加载/)
  assert.match(h.state.resourceReferenceLabel('buildPlans', '原构建方案不可用'), /正在加载/)
  pending.resolve({ data: { workflow_templates: [], build_plans: [], deployment_plans: [] } })
  await settle()
  assert.equal(h.state.resourceReferenceLabel('deploymentPlans', '原部署方案不可用'), '原部署方案不可用')
})

test('目录过期响应不覆盖新项目，也不会清除新项目的加载状态', async t => {
  const old = deferred(), current = deferred()
  const h = await harness({ get: request => request.path === '/deployment-plans' ? (request.options.headers['X-EDO-Project-ID'] === 'project-a' ? old.promise : current.promise) : undefined })
  t.after(h.stop)
  await changeProject(h, 'project-b')
  old.resolve({ data: { deployment_plans: [{ id: 'old-secret-plan' }] } })
  await settle()
  assert.equal(h.state.workflow.value?.id, 'flow-project-b')
  assert.equal(h.state.resourceStates.deploymentPlans.loading, true)
  assert.deepEqual(h.state.deploymentPlans.value, [])
  current.resolve({ data: { deployment_plans: [{ id: 'new-plan' }] } })
  await settle()
  assert.deepEqual(h.state.deploymentPlans.value.map(plan => plan.id), ['new-plan'])
})

test('图读取失败显示错误可重试；切换流水线的只读等待不阻止离开', async t => {
  let failed = true
  const h = await harness({ get: request => {
    if (request.path === '/applications/app-project-a/workflows/flow-project-a' && failed) throw new Error('超时')
  } })
  t.after(h.stop)
  assert.equal(h.state.workflow.value, null)
  assert.equal(h.state.loading.value, false)
  assert.match(h.state.scopeError.value, /流水线加载失败/)
  failed = false
  await h.state.loadResources()
  assert.equal(h.state.workflow.value.id, 'flow-project-a')
  h.state.switching.value = true
  assert.equal(await h.routeLeaves[0](), true)
})


test('目录仍在读取时，浏览历史切换直接读取目标流水线，不被候选列表阻塞', async t => {
  const pending = deferred()
  const h = await harness({ get: request => {
    if (['/applications', '/workflow-templates'].includes(request.path)) return pending.promise
    if (request.path === '/applications/app-project-a/workflows/another-flow') return { data: { workflow: graph('project-a', { id: 'another-flow' }), issues: [] } }
    if (request.path === '/workflow-templates/another-template') return { data: { workflow_template: graph('project-a', { id: 'another-template', application_id: '' }), issues: [] } }
  } })
  t.after(h.stop)
  assert.equal(await h.routeUpdates[0]({ query: { application: 'app-project-a', workflow: 'another-flow' } }), true)
  assert.equal(h.state.workflow.value.id, 'another-flow')
  assert.equal(await h.routeUpdates[0]({ query: { template: 'another-template' } }), true)
  assert.equal(h.state.workflow.value.id, 'another-template')
  assert.deepEqual(writes(h), [])
})

test('在流水线里创建构建方案后选中新方案，保留任务草稿并且不跳转',async t=>{
 const workflow=graph('project-a',{stages:[{id:'stage',name:'构建',tasks:[{id:'build',name:'构建',type:'build',config:{image_name:'draft-image',image_tag:'draft-tag'}}]}]})
 const plan={id:'fresh',project_id:'project-a',name:'镜像构建',kind:'dockerfile',is_active:true}
 const plans=[]
 const h=await harness({codes:[...permissions,'build_plan.create'],get:r=>{
  if(r.path==='/applications/app-project-a/workflows/flow-project-a')return {data:{workflow,issues:[]}}
  if(r.path==='/build-plans')return {data:{build_plans:[...plans]}}
 }})
 t.after(h.stop)
 h.state.selectNode('build')
 h.state.changeBuildSource('plan')
 assert.equal(h.state.activeBuildPlans.value.length,0)
 plans.push(plan)
 await h.state.selectCreatedPlan('buildPlans',plan)
 assert.equal(h.state.selectedNode.value.config.build_plan_id,plan.id)
 assert.equal(h.state.selectedNode.value.config.image_tag,'draft-tag')
 assert.deepEqual(h.navigations,[])
 assert.deepEqual(writes(h),[])
})

test('代码源触发成功通知与下游任务的独立通知规则分别保存', async t => {
  const h = await harness()
  t.after(h.stop)
  h.state.selectNode('shell')
  h.state.addNotificationRule()
  const taskRule = h.state.selectedNode.value.config.notifications[0]
  assert.equal(taskRule.on_success, false)
  assert.equal(taskRule.on_failure, true)
  h.state.selectNode('source')
  h.state.addNotificationRule()
  const sourceRule = h.state.selectedNode.value.config.notifications[0]
  h.state.updateNotificationRule(sourceRule.id, { title: '触发 {{workflow.name}}', on_success: false, on_failure: true })
  h.state.requestTaskSave()
  await settle()
  const saved = writes(h).find(item => item.method === 'put').body
  assert.deepEqual(saved.source.config.events, ['manual'])
  assert.equal(saved.source.config.branch, 'main')
  assert.deepEqual(saved.source.config.notifications, [{
    ...sourceRule, channel_id: 'channel-project-a', on_success: true, on_failure: false, title: '触发 {{workflow.name}}',
  }])
  assert.deepEqual(saved.stages[0].tasks[0].config.notifications, [taskRule])
})

test('代码源新建通知渠道后回填成功规则，移除规则保留分支', async t => {
  const h = await harness({ post: r => r.path === '/notification-channels' ? { data: { channel: { id: 'created', name: '源通知', is_active: true } } } : undefined })
  t.after(h.stop)
  h.state.selectNode('source')
  h.state.openNotificationChannelModal()
  Object.assign(h.state.notificationChannelForm, { name: '源通知', endpoint: 'https://notify.example.test', title: '已触发', message: '{{git.ref}}' })
  await h.state.createNotificationChannel()
  const [rule] = h.state.selectedNode.value.config.notifications
  assert.deepEqual(rule, { id: rule.id, channel_id: 'created', on_success: true, on_failure: false, title: '已触发', message: '{{git.ref}}' })
  h.state.removeNotificationRule(rule.id)
  assert.deepEqual(h.state.selectedNode.value.config.notifications, [])
  assert.equal(h.state.selectedNode.value.config.branch, 'main')
})

test('在已有通知规则旁创建渠道只回填原规则，保留通知时机与模板',async t=>{
 const h=await harness({post:r=>r.path==='/notification-channels'?{data:{channel:{id:'new-channel',name:'发布通知',is_active:true}}}:undefined})
 t.after(h.stop)
 h.state.selectNode('shell')
 const rule={id:'rule',channel_id:'channel-project-a',title:'原标题',message:'原正文',on_failure:true,on_success:false}
 h.state.updateSelectedNode({},{notifications:[rule]})
 h.state.openNotificationChannelModal(rule)
 Object.assign(h.state.notificationChannelForm,{name:'发布通知',endpoint:'https://notify.example.test'})
 await h.state.createNotificationChannel()
 assert.deepEqual(h.state.selectedTask.value.config.notifications,[{...rule,channel_id:'new-channel'}])
 assert.equal(writes(h).length,1)
})

test('脚本任务添加变量后保留手动输入的名称并回填新变量',async t=>{
 const h=await harness({task:true,codes:[...permissions,'delivery_variable.create']})
 t.after(h.stop)
 h.props.node.config.variable_names=['EXISTING']
 h.state.variableCreated({name:'CREATED',id:'new',project_id:'project-a',usage:'build',kind:'env',is_active:true,is_secret:true})
 assert.deepEqual(h.events.at(-1),{event:'change',values:[{variable_names:['EXISTING','CREATED']}]})
 assert.ok(h.state.variableOptions.value.some(row=>row.value==='CREATED'&&row.secret))
})

test('迁移任务新建数据库配置后只切换数据库，保留迁移目录',async t=>{
 const h=await harness({task:true,codes:[...permissions,'application_database.create']})
 t.after(h.stop)
 h.props.node.config.migration={directory:'db/migrations'}
 h.state.databaseCreated({id:'new-db',name:'测试库',project_id:'project-a',is_active:true})
 assert.deepEqual(h.events.at(-1),{event:'change',values:[{migration:{directory:'db/migrations',database_id:'new-db'}}]})
 assert.ok(h.state.databases.value.some(row=>row.id==='new-db'))
})
