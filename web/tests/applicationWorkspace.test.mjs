import * as pagination from '../src/utils/pagination.ts'
import * as gitReference from '../src/utils/gitReference.ts'
import * as applicationProject from '../src/utils/applicationProject.ts'
import * as preferences from '../src/utils/applicationBrowsingPreferences.ts'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { parse, compileScript } from '@vue/compiler-sfc'
import ts from 'typescript'
import * as vue from 'vue'
import * as instances from '../src/utils/deploymentInstances.ts'
import * as compose from '../src/utils/composeRuntime.ts'
import {runFilterModule} from './pipelineRunTestHarness.mjs'

const source = readFileSync(new URL('../src/views/DevOpsView.vue', import.meta.url), 'utf8')
const { outputText } = ts.transpileModule(compileScript(parse(source).descriptor, { id: 'application-workspace-test' }).content, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022, esModuleInterop: true },
})
const workflow = (id, name) => ({ id, name, is_active: true, source: { config: { branch: 'main', events: ['push'] } }, stages: [] })
const application = (id, changes = {}) => ({ id, project_id:'project-a', name: id, description: '', repository_id: 'repo', is_active: true, sync_status: 'synced', workflows: [workflow(`${id}-flow`, `${id} 流水线`)], ...changes })

function harness({ allowed = true, executeAllowed = true, logsAllowed = true, terminalAllowed = true, section = 'applications', permissionWarnings = [], hidden = true, watchChanges = false } = {}) {
  const requests = [], submissions = [], pending = [], runtimePending = [], errors = [], navigation = [], scrolls = [], confirmations = []
  const route = vue.reactive({ query: {} })
  let state
  const auth = vue.reactive({ authorizationState: 'ready', canAny: permissions => allowed && (!permissions.includes('pipeline_run.execute') || executeAllowed) && (!permissions.includes('cluster.read') || logsAllowed) && (!permissions.includes('terminal.open') || terminalAllowed) })
  const client = {
    put: (path, payload, options) => new Promise((resolve, reject) => { requests.push(path); submissions.push({ path, payload, options }); pending.push({ resolve, reject }) }),
    post: (path, payload) => new Promise((resolve, reject) => { requests.push(path); submissions.push({ path, payload }); pending.push({ resolve, reject }) }),
    get: async (path, options) => {
      requests.push(path)
      if (path.endsWith('/repository-refs')) return { data: { branches: [{ name: 'main', sha: 'commit-main' }], tags: [], manual_sources: [{ id: 'source', name: '代码源' }], artifacts: [{ id: 'old-artifact', name: '已有镜像', kind: 'oci_image' }], permission_warnings: options?.params?.manual_run ? permissionWarnings : undefined } }
      if (path.endsWith('/runtime')) return new Promise((resolve, reject) => runtimePending.push({ path, minutes: options?.params?.usage_minutes, resolve, reject }))
      return { data: { applications: [...state.applications.value], pipeline_runs: [...state.runs.value], deployment_plans: [...state.deploymentPlans.value], deployments: [...state.deployments.value], containers: [] } }
    },
  }
  const modules = {
    '@/composables/usePageSizePreference': { usePageSizePreference() {} },
    '@/utils/pagination': pagination,
    '@/utils/applicationProject': applicationProject,
    '@/utils/gitReference': gitReference,
    '@/utils/applicationBrowsingPreferences': preferences,
    vue: { ...vue, onMounted() {}, onBeforeUnmount() {}, watch: watchChanges ? vue.watch : () => {} },
    'vue-router': { useRoute: () => route, useRouter: () => ({ push: value => navigation.push(value), replace: ({ query }) => { route.query = query } }) },
    'vue-i18n': { useI18n: () => ({ t: key => key, locale: vue.ref('zh-CN') }) },
    'ant-design-vue': { Modal: { confirm: value => confirmations.push(value) }, message: { error: value => errors.push(value), warning: value => errors.push(value), success() {} } },
    axios: { isAxiosError: () => false },
    '@/stores/auth': { useAuthStore: () => auth },
    '@/api/client': { __esModule: true, default: client },
    '@/api/resources': { apiErrorMessage: () => '检查更新失败' },
    '@/utils/deploymentInstances': instances,
    '@/utils/composeRuntime': compose,
    '@/utils/pipelineRunFilters': runFilterModule,
  }
  const module = { exports: {} }
  new Function('require', 'module', 'exports', 'document', 'localStorage', outputText)(name => modules[name] || {}, module, module.exports, {
    hidden,
    getElementById: id => ({ scrollIntoView: options => scrolls.push({ id, options }) }),
  }, { getItem: () => 'project-a' })
  state = module.exports.default.setup({ section }, { expose() {} })
  state.applications.value = [application('api'), application('web', { is_active: false })]
  state.repositories.value = [{ id: 'repo', name: 'Platform' }]
  return { state, requests, submissions, pending, runtimePending, errors, navigation, route, scrolls, confirmations, auth }
}

function allowManual(application, id = 'second-flow') {
  const flow = { ...workflow(id, id), source: { id: 'source', type: 'trigger', config: { events: ['manual', 'push'], branch: 'main' } } }
  application.workflows.push(flow)
  return flow
}

function assignedInstances() {
  const h = harness(), { auth, state } = h
  auth.user = { id:'operator', project_id:'project-a' }
  const app = state.applications.value[0], flow = app.workflows[0]
  Object.assign(app,{ owner_project_id:'owner', project_id:'owner', access_project_id:'project-a', is_shared:true })
  const kube = { platform:'kubernetes', runtime_id:'cluster', namespace:'test', workload_name:'api', container_name:'api' }
  flow.stages = [{tasks:[
    {id:'container',type:'deploy',config:{deployment_plan_id:'docker-plan'}},
    {id:'workload',type:'deploy',config:{inline_deployment_plan:{kind:'kubernetes',deployment_target:kube}}},
  ]}]
  const derived = instances.workflowDeploymentIDs(flow.id,'workload')
  const common = { shared_read_only:true, application_id:app.id, project_id:'owner', workflow_id:flow.id, pipeline_run_id:'run', status:'succeeded', created_at:'2026-12-01T12:00:00Z' }
  const docker = {...common,id:'docker',platform:'docker',deployment_plan_kind:'docker',deployment_plan_id:'docker-plan',target_id:'host',runtime_id:'endpoint',container_name:'api'}
  const workload = {...common,...kube,id:'workload',deployment_plan_kind:'kubernetes',deployment_plan_id:derived.planID,target_id:derived.targetID}
  state.deployments.value=[docker,workload]
  state.resourceReady.value.deployments=true
  return {...h,app,flow,docker,workload,card:()=>state.applicationCards.value[0]}
}

test('分配项目不展示原项目流水线、运行、仓库和实例，含有效部署引用', () => {
  const { state, auth, app, flow, docker, workload, card, requests } = assignedInstances()
  app.repository={id:'repo',name:'来源仓库'}
  state.runs.value=[{id:'run',application_id:app.id,workflow_id:flow.id,project_id:'owner'}]
  assert.equal(card().assigned,true)
  assert.equal(card().countReady,false)
  state.toggleApplicationDetails(card(),'deployments')
  assert.equal(state.applicationDrawerOpen.value,false)
  assert.equal(card().run,undefined)
  assert.equal(card().repository,undefined)
  assert.deepEqual(card().workflowSummaries,[])
  assert.deepEqual(card().deploymentInstances,[])
  auth.user.is_superuser=true
  for(const patch of [
    {shared_read_only:false},{project_id:'another'},{application_id:'web'},{workflow_id:'old-flow'},
    {deployment_plan_id:'retired'},{target_id:''},{pipeline_run_id:''},{status:'failed'},{runtime_deleted_at:'2026-12-02'},
  ])state.deployments.value.push({...docker,id:'unrelated',...patch})
  assert.deepEqual(card().deploymentInstances,[])
  flow.stages[0].tasks[1].config.inline_deployment_plan.deployment_target.namespace='changed'
  assert.deepEqual(card().deploymentInstances,[])
  flow.stages[0].tasks[0].config.deployment_plan_id='different'
  assert.deepEqual(card().deploymentInstances,[])
  assert.deepEqual(card().locations,{waiting:[],history:[]})
  state.deployments.value=[workload]
  const config=flow.stages[0].tasks[1].config
  config.deployment_plan_id='template'
  config.deployment_override={plan_snapshot:{kind:'kubernetes'},deployment_target:config.inline_deployment_plan.deployment_target}
  delete config.inline_deployment_plan
  assert.deepEqual(card().deploymentInstances,[],'阶段覆盖位置已修改，不能展示同一方案在原位置的记录')
  config.deployment_override.deployment_target.namespace=workload.namespace
  assert.deepEqual(card().deploymentInstances,[])
  app.access_project_id='other'
  assert.deepEqual(state.projectApplications([app]),[])
  assert.deepEqual(requests,[])
})

test('分配项目有无流水线读取权限均不能读取部署摘要', async () => {
  const { auth, state, flow, card, docker, requests } = assignedInstances()
  const permissions=vue.reactive(new Set(['application.read','deployment.read']))
  auth.canAny = codes=>codes.some(code=>permissions.has(code))
  flow.stages=null
  assert.deepEqual(card().deploymentInstances,[])
  permissions.add('workflow.read')
  assert.deepEqual(card().deploymentInstances,[])
  permissions.delete('workflow.read')
  await state.loadDeploymentRuntime(docker)
  permissions.delete('deployment.read')
  assert.deepEqual(requests,[])
  assert.deepEqual(state.deploymentRuntimeStates.value,{})
})

test('被分配应用不读取其他项目运行摘要、Docker 目录、日志及控制入口', async () => {
  const { state, requests, confirmations, card, docker, workload } = assignedInstances()
  state.toggleApplicationDetails(card(),'deployments')
  assert.equal(state.applicationDrawerOpen.value,false)
  state.refreshVisibleDeploymentRuntime()
  assert.deepEqual(requests,[])
  for(const record of [docker,workload]){
    state.toggleDeploymentDetails(record)
    state.confirmDeploymentRuntimeAction(record,'restart')
    state.confirmDeploymentRuntimeRemoval(record)
    state.openScaleDialog(record)
    state.openDeploymentRollback(record)
    await state.openInstanceLogs(record)
    assert.equal(state.deploymentDetailsOpen(record),false)
  }
  await state.openDeploymentTerminal(docker)
  assert.equal(state.scaleDialog.open,false)
  assert.equal(state.rollbackDialog.open,false)
  assert.deepEqual(confirmations,[])
  assert.deepEqual(requests,[])
})

test('SSH Compose 多镜像正确识别，不显示 Shell 配置；状态完整后提供受限运行操作',()=>{
  const {state}=harness()
  const record={id:'compose',deployment_plan_kind:'compose_stack',platform:'ssh',status:'succeeded'}
  assert.equal(state.deploymentKind(record),'compose')
  assert.equal(state.lifecycleScriptAvailable(record,'restart'),false)
  state.deploymentRuntimeStates.value.compose={kind:'compose',name:'example',state:'running',running:true,services:[{name:'api',state:'running',count:1,ready_count:1}]}
  assert.equal(state.currentDeploymentStatus(record).label,'运行中')
  assert.equal(state.lifecycleScriptAvailable(record,'restart'),true)
  state.deploymentRuntimeStates.value.compose.services.push({name:'worker',state:'missing',count:0,ready_count:0})
  state.deploymentRuntimeStates.value.compose.running=false
  state.deploymentRuntimeStates.value.compose.state='partial'
  assert.equal(state.currentDeploymentStatus(record).label,'部分服务异常')
  assert.equal(state.lifecycleScriptAvailable(record,'stop'),false)
  for(const value of ['unhealthy','missing','paused','starting','unknown'])assert.notEqual(compose.composeRuntimeStatus(value).label,'已停止')
})

test('Compose 已完成任务显示完成，运行确认只包含常驻服务，失败或执行中任务阻止操作',()=>{
  const {state,confirmations,submissions}=harness()
  const target={id:'target',platform:'ssh',host_id:'host',environment_id:'env',working_directory:'/srv/example'}
  const record={...target,id:'compose',target_id:'target',application_id:'api',pipeline_run_id:'run',deployment_plan_id:'plan',deployment_plan_kind:'compose_stack',status:'succeeded',created_at:'2026-11-06T06:00:00Z'}
  state.deploymentPlans.value=[{id:'plan',kind:'compose_stack',deployment_target:target}]
  state.applications.value[0].workflows[0].stages=[{tasks:[{type:'deploy',config:{deployment_plan_id:'plan'}}]}]
  state.deployments.value=[record]
  const setup={name:'setup',state:'completed',count:1,ready_count:1,run_to_completion:true}
  const api={name:'api',state:'running',count:1,ready_count:1}
  const runtime={kind:'compose',name:'example',state:'running',running:true,services:[api,setup]}
  state.deploymentRuntimeStates.value.compose=runtime
  assert.deepEqual(compose.composeRuntimeStatus('completed',true),{tone:'success',label:'已完成',live:false})
  assert.equal(state.currentDeploymentStatus(record).label,'运行中')
  for(const action of ['stop','restart']){
    assert.equal(state.lifecycleScriptAvailable(record,action),true)
    state.confirmDeploymentRuntimeAction(record,action)
    assert.match(confirmations.at(-1).content,/Compose 服务：api。/)
    assert.doesNotMatch(confirmations.at(-1).content,/setup/)
  }
  assert.equal(submissions.length,0,'确认前不能写入')
  for(const value of ['failed','completing','missing']){
    setup.state=value
    assert.equal(state.lifecycleScriptAvailable(record,'restart'),false)
    state.confirmDeploymentRuntimeAction(record,'restart')
  }
  assert.equal(confirmations.length,2,'失败或未完成的任务不能进入执行确认')
  setup.state='completed'
  runtime.services=[setup]
  runtime.state='completed'
  runtime.running=false
  state.deploymentRuntimeStates.value.compose=runtime
  assert.equal(state.currentDeploymentStatus(record).label,'已完成')
  assert.equal(state.lifecycleScriptAvailable(record,'restart'),false,'不提供重跑已完成任务的入口')
})

function composeContainerHarness(options) {
  const result=harness(options),{state}=result
  const target={id:'target',platform:'ssh',host_id:'host',environment_id:'env',working_directory:'/srv/example'}
  const record={...target,id:'compose',target_id:'target',application_id:'api',pipeline_run_id:'run',deployment_plan_id:'plan',deployment_plan_kind:'compose_stack',status:'succeeded',created_at:'2026-11-06T06:00:00Z'}
  state.deploymentPlans.value=[{id:'plan',kind:'compose_stack',deployment_target:target}]
  state.applications.value[0].workflows[0].stages=[{tasks:[{type:'deploy',config:{deployment_plan_id:'plan'}}]}]
  state.deployments.value=[record]
  state.toggleApplicationDetails(state.applicationCards.value[0],'deployments')
  state.expandedDeployments.value.compose=true
  const containers=['a','b'].map((id,index)=>({id:id.repeat(64),name:`example-api-${index+1}`,state:'running',running:true}))
  const runtime={runtime_id:'frozen-endpoint',kind:'compose',name:'example',state:'running',running:true,services:[{name:'api',state:'running',count:2,ready_count:2,containers}]}
  state.deploymentRuntimeStates.value.compose=runtime
  return {...result,record,runtime,containers}
}

test('Compose 容器日志和终端复核冻结范围，精确连接所选副本且不读取全主机容器',async()=>{
  for(const action of ['logs','terminal']){
    const {state,record,runtime,containers,runtimePending,requests,submissions}=composeContainerHarness()
    const opening=state.openComposeContainerStream(record,containers[1].id,action)
    assert.deepEqual(requests,['/deployments/compose/runtime'])
    assert.equal(state.terminal.value.open,false)
    runtimePending[0].resolve({data:{runtime}})
    await opening
    const view=action==='logs'?state.containerLogs.value:state.terminal.value
    assert.equal(view.open,true)
    assert.match(view.path,new RegExp(`/frozen-endpoint/containers/${containers[1].id}/`))
    assert.equal(submissions.length,0)
    state.deploymentRuntimeStates.value.compose.services[0].containers=containers.slice(0,1)
    state.syncComposeContainerContext()
    assert.equal(state.terminal.value.open,false,'容器失效后关闭原终端')
    assert.equal(state.containerLogs.value.open,false,'容器失效后关闭原日志')
  }
})

test('Compose 容器替换、停止、撤权、切换项目或关闭详情后不自动改连其他副本',async()=>{
  for(const variant of ['replaced','stopped','unavailable','endpoint','permission','project','closed']){
    const {state,auth,record,runtime,containers,runtimePending}=composeContainerHarness()
    const opening=state.openComposeContainerStream(record,containers[1].id,'terminal')
    if(variant==='replaced')runtime.services[0].containers=containers.slice(0,1)
    if(variant==='stopped'){containers[1].state='exited';containers[1].running=false}
    if(variant==='unavailable')containers[1].terminal_unavailable_reason='终端条件不满足'
    if(variant==='endpoint')runtime.runtime_id='other-endpoint'
    if(variant==='permission')auth.authorizationState='checking'
    if(variant==='project')state.planExecutionSelectedProject.value='other-project'
    if(variant==='closed')state.applicationDrawerOpen.value=false
    runtimePending[0].resolve({data:{runtime}})
    await opening
    assert.equal(state.terminal.value.open,false,variant)
    assert.equal(state.composeContainerOpening.value,'',variant)
  }
  for(const options of [{logsAllowed:false},{terminalAllowed:false}]){
    const {state,record,containers,requests}=composeContainerHarness(options)
    await state.openComposeContainerStream(record,containers[0].id,'terminal')
    assert.equal(requests.length,0,'缺少日志或终端权限不能读取目标并发起连接')
  }
})

test('手动执行绑定准确流水线，选完版本前不创建运行，确认后复用完整执行链', async () => {
  const { state, requests, submissions, pending } = harness()
  allowManual(state.applications.value[0], 'first-flow')
  allowManual(state.applications.value[0], 'second-flow')
  await state.openManual('api', 'second-flow')
  assert.equal(state.manualWorkflowID.value, 'second-flow')
  assert.equal(state.manualApplicationID.value, 'api')
  assert.equal(state.commitOpen.value, true)
  assert.deepEqual(requests, ['/applications/api/workflows/second-flow/repository-refs'])
  assert.equal(submissions.length, 0)
  const execution = state.executeCommit()
  assert.equal(submissions[0].path, '/applications/api/workflows/second-flow/pipeline-runs')
  pending[0].resolve({ data: { pipeline_run: { id: 'run-second', workflow_id: 'second-flow' } } })
  await new Promise(resolve => setImmediate(resolve))
  assert.deepEqual(submissions[1], { path: '/pipeline-runs/run-second/execute', payload: { ref: 'refs/heads/main', commit_sha: 'commit-main', source_node_id: 'source' } })
  pending[1].resolve({ data: {} })
  await execution
  assert.equal(state.commitOpen.value, false)
  assert.equal(state.manualWorkflowID.value, '')
})

test('手动执行支持已有制品，执行参数不混入代码版本', async () => {
  const { state, submissions, pending } = harness()
  allowManual(state.applications.value[0])
  await state.openManual('api', 'second-flow')
  state.manualExecutionMode.value = 'artifact'
  state.selectedArtifactID.value = 'old-artifact'
  const execution = state.executeCommit()
  pending[0].resolve({ data: { pipeline_run: { id: 'artifact-run' } } })
  await new Promise(resolve => setImmediate(resolve))
  assert.deepEqual(submissions[1], { path: '/pipeline-runs/artifact-run/execute', payload: { artifact_id: 'old-artifact', source_node_id: 'source' } })
  pending[1].resolve({ data: {} })
  await execution
})

test('无执行权限、应用停用、流水线未启用或关闭手动启动时，展示准确原因且禁止读取版本和执行', async () => {
  for (const variant of ['permission', 'application', 'workflow', 'manual', 'missing']) {
    const { state, requests } = harness({ executeAllowed: variant !== 'permission' })
    const application = state.applications.value[0], flow = allowManual(application)
    if (variant === 'application') application.is_active = false
    if (variant === 'workflow') flow.is_active = false
    if (variant === 'manual') flow.source.config.events = ['push']
    const requested = variant === 'missing' ? 'deleted-flow' : flow.id
    const reason = state.manualWorkflowUnavailableReason(application, variant === 'missing' ? undefined : flow)
    assert.ok(reason)
    assert.equal(reason, ({ permission: 'manualRun.permissionDenied', application: 'releasePlanExecution.reason.applicationDisabled', workflow: 'manualRun.workflowDisabled', manual: 'releasePlanExecution.reason.manualSourceMissing', missing: 'manualRun.workflowMissing' })[variant])
    await state.openManual('api', requested)
    assert.deepEqual(requests, [])
    assert.equal(state.commitOpen.value, false)
  }
})

test('执行前重新校验当前流水线状态，取消读取后迟到响应不会重开弹窗', async () => {
  const { state, submissions } = harness()
  const flow = allowManual(state.applications.value[0])
  const opening = state.openManual('api', flow.id)
  state.resetManualFlow()
  await opening
  assert.equal(state.commitOpen.value, false)
  await state.openManual('api', flow.id)
  flow.is_active = false
  await state.executeCommit()
  assert.equal(submissions.length, 0)
})

test('手动执行入口只在流水线运行页，应用详情不保留重复入口', () => {
  const nodes = []
  function walk(node) { if (node.type === 1) nodes.push(node); for (const child of node.children || []) walk(child) }
  walk(parse(source).descriptor.template.ast)
  const actions = nodes.filter(node => node.props.some(prop => prop.type === 7 && prop.name === 'on' && prop.exp?.content.startsWith('openManual(')))
  assert.equal(actions.length, 0)
  const picker = nodes.filter(node => node.props.some(prop => prop.type === 7 && prop.name === 'on' && prop.exp?.content === 'openManualPicker'))
  assert.equal(picker.length, 1)
  assert.match(picker[0].props.find(prop => prop.type === 7 && prop.name === 'if').exp.content, /props.section==='release-plans'&&releaseView==='runs'/)
})

test('运行页先显式选择应用和流水线，不默认取第一条；切换应用清除旧流水线', async () => {
  const { state, requests, pending } = harness()
  allowManual(state.applications.value[0], 'first-flow')
  allowManual(state.applications.value[0], 'second-flow')
  state.openManualPicker()
  assert.equal(state.manualPicker.open, true)
  assert.equal(state.manualPicker.applicationID, '')
  assert.equal(state.manualPicker.workflowID, '')
  await state.continueManualPicker()
  assert.deepEqual(requests, [])
  state.changeManualApplication('api')
  assert.equal(state.manualPicker.workflowID, '')
  assert.deepEqual(state.manualWorkflowOptions.value.map(item => item.value), ['first-flow', 'second-flow'])
  state.manualPicker.workflowID = 'second-flow'
  await state.continueManualPicker()
  assert.equal(state.manualWorkflowID.value, 'second-flow')
  assert.equal(state.commitOpen.value, true)
  assert.equal(state.manualPicker.open, false)
  assert.deepEqual(requests, ['/applications/api/workflows/second-flow/repository-refs'])
  assert.equal(pending.length, 0)
  state.changeManualApplication('web')
  assert.equal(state.manualPicker.workflowID, '')
})

test('运行页已限定应用和流水线时直接选择版本，仍需用户确认才创建运行', async () => {
  const permissionWarnings=['部署任务“应用发布”需要 Kubernetes 的「修改工作负载」权限。']
  const {state,route,requests,submissions}=harness({section:'release-plans',permissionWarnings})
  allowManual(state.applications.value[0],'first-flow')
  allowManual(state.applications.value[0],'second-flow')
  route.query={view:'runs',application:'api',workflow:'second-flow'}
  await state.openManualPicker()
  assert.equal(state.manualPicker.open,false)
  assert.equal(state.manualWorkflowID.value,'second-flow')
  assert.equal(state.commitOpen.value,true)
  assert.deepEqual(state.manualPermissionWarnings.value,permissionWarnings)
  assert.deepEqual(requests,['/applications/api/workflows/second-flow/repository-refs'])
  assert.deepEqual(submissions,[])
  route.query={view:'runs',application:'api'}
  state.openManualPicker()
  assert.equal(state.manualPicker.open,true)
  assert.deepEqual(state.manualPermissionWarnings.value,[])
  assert.equal(state.manualPicker.applicationID,'api')
  assert.equal(state.manualPicker.workflowID,'')
})

test('限定的流水线停用、缺失、无手动触发或未获授权时不读取版本、不换用其他流水线',async()=>{
  for(const variant of ['inactive','missing','unavailable','automatic','denied']){
    const {state,route,requests}=harness({section:'release-plans',executeAllowed:variant!=='denied'})
    const selected=allowManual(state.applications.value[0],'selected')
    allowManual(state.applications.value[0],'other')
    if(variant==='inactive')selected.is_active=false
    if(variant==='automatic')selected.source.config.events=['push']
    if(variant==='unavailable')state.applications.value[0].workflows=null
    route.query={view:'runs',application:'api',workflow:variant==='missing'?'deleted':'selected'}
    await state.openManualPicker()
    assert.equal(state.commitOpen.value,false)
    assert.equal(state.manualPicker.open,false)
    assert.deepEqual(requests,[])
  }
})

test('运行准备返回时原选择已失效，不以其他项目或清空后的版本继续提交', async () => {
  const { state, route, submissions, pending } = harness({ section: 'release-plans' })
  allowManual(state.applications.value[0])
  route.query = { view: 'runs', application: 'api', workflow: 'second-flow' }
  await state.openManualPicker()
  const execution = state.executeCommit()
  state.resetManualFlow()
  pending[0].resolve({ data: { pipeline_run: { id: 'previous' } } })
  await execution
  assert.equal(submissions.length, 1)
  assert.equal(state.currentRun.value, null)
})

test('没有执行或应用读取权限时不能从运行页打开手动执行选择', () => {
  for (const options of [{ allowed: false }, { executeAllowed: false }]) {
    const { state, requests } = harness(options)
    state.openManualPicker()
    assert.equal(state.manualPicker.open, false)
    assert.deepEqual(requests, [])
  }
})

test('应用摘要按运行时间选取最新记录，名称和入口定位该次绑定的流水线', () => {
  const { state, navigation } = harness()
  state.applications.value[0].workflows.push({ ...workflow('second', '生产发布'), workflow_template: { id: 'template', name: '通用模板' } })
  state.runs.value = [
    { id: 'old', application_id: 'api', workflow_id: 'api-flow', status: 'failed', created_at: '2026-09-08T01:00:00Z', updated_at: '2026-09-08T03:00:00Z' },
    { id: 'latest', application_id: 'api', workflow_id: 'second', status: 'succeeded', created_at: '2026-09-08T02:00:00Z' },
  ]
  const card = state.applicationCards.value[0]
  assert.equal(card.run.id, 'latest')
  assert.equal(card.state.tone, 'success')
  assert.equal(card.repository.name, 'Platform')
  assert.equal(card.latestWorkflowName, '生产发布')
  assert.equal(state.workflowDisplayName(card.workflowSummaries[1].workflow), '生产发布')
  state.openApplicationWorkflow(card.application.id, card.workflowSummaries[1].workflow.id)
  assert.equal(state.openApplicationLatestRun, undefined)
  assert.deepEqual(navigation, ['/pipeline-plans/editor?application=api&workflow=second'])
})

test('搜索覆盖应用、仓库和流水线，状态筛选与数量联动', () => {
  const { state } = harness()
  assert.deepEqual(state.applicationFilters.value.map(item=>item.key),['all','running','inactive'])
  state.runs.value = [{ id: 'running', application_id: 'api', status: 'running', created_at: '2026-09-08T02:00:00Z' }]
  state.applicationSearch.value = ' platform '
  assert.equal(state.visibleApplicationCards.value.length, 2)
  state.applicationFilter.value = 'running'
  assert.deepEqual(state.visibleApplicationCards.value.map(card => card.application.id), ['api'])
  state.applicationSearch.value = 'WEB 流水线'
  assert.equal(state.visibleApplicationCards.value.length, 0)
  assert.equal(state.applicationFilters.value.find(item => item.key === 'inactive').count, 1)
  state.applicationFilter.value = 'inactive'
  assert.equal(state.visibleApplicationCards.value[0].application.id, 'web')
  state.resetApplicationFilters()
  assert.equal(state.visibleApplicationCards.value.length, 2)
})

test('应用表格只显示当前页，筛选项数量按完整列表统计', () => {
  const { state } = harness()
  state.applications.value = Array.from({ length: 23 }, (_, i) => application(`app-${i}`))
  state.changeApplicationPage(3, 10)
  assert.deepEqual(state.pagedApplicationCards.value.map(card => card.application.id), ['app-20', 'app-21', 'app-22'])
  assert.equal(state.applicationFilters.value.find(item => item.key === 'all').count, 23)
  state.changeApplicationPage(1, 20)
  assert.equal(state.pagedApplicationCards.value.length, 20)
  assert.equal(state.pagedApplicationCards.value[0].application.id, 'app-0')
})

test('应用详情始终绑定当前抽屉，切换资源与后台同步保留上下文，关闭后停止刷新', async () => {
  const { state, requests } = harness()
  const [first, second] = state.applicationCards.value
  state.toggleApplicationDetails(first)
  state.toggleApplicationDetails(second)
  state.toggleApplicationDetails(first, 'deployments')
  assert.equal(state.applicationDetailsOpen('api'), true)
  assert.equal(state.applicationDetailsOpen('web'), false)
  assert.equal(state.applicationDetailTab('api'), 'deployments')
  assert.equal(requests.length, 0, '没有实例时不读取运行资源')
  state.applicationSearch.value = 'web'
  assert.equal(state.applicationDrawerCard.value.application.id, 'api')
  await state.refreshApplicationState()
  assert.equal(state.applicationSearch.value, 'web')
  assert.equal(state.applicationDetailsOpen('api'), true)
  assert.equal(state.applicationDetailTab('api'), 'deployments')
  assert.equal(state.applicationDetailsOpen('web'), false)
  state.resetApplicationFilters()
  assert.deepEqual(state.expandedApplicationIDs.value, ['api'])
  state.applicationDrawerOpen.value = false
  assert.equal(state.applicationDetailsOpen('api'), false)
  assert.equal(state.applicationDetailsOpen('web'), false)
  assert.equal(state.applicationTableRow(first).id, 'application-api')
  assert.ok(!state.applicationTableRowClass(second).includes('is-expanded'))
})

test('最近运行打开关联流水线时按当前应用显示数量，空列表和已有流水线均不触发创建', async () => {
  const { state, auth, submissions, navigation } = harness()
  auth.user = { id: 'operator', project_id: 'project-a' }
  state.applications.value.push(application('target', { workflows: [] }))
  await state.refresh()
  for (const [id, count] of [['target', 0], ['api', 1]]) {
    const card = state.applicationCards.value.find(item => item.application.id === id)
    state.openApplicationRuns(card)
    assert.equal(state.applicationDrawerOpen.value, true)
    assert.equal(state.applicationDrawerTitle.value, 'applicationCard.linkedWorkflows')
    assert.equal(state.applicationDrawerCard.value.application.id, id)
    assert.equal(state.drawerWorkflows.value.length, count)
    assert.equal(state.templateMarketOpen.value, false)
    assert.equal(state.deliveryOpen.value, false)
  }
  assert.deepEqual(submissions, [])
  assert.deepEqual(navigation, [])
})

test('独立的项目模板入口仍按应用创建流水线，确认前不写入，创建后进入该草稿', async () => {
  const { state, route, auth, submissions, navigation } = harness()
  auth.user = { id: 'operator', project_id: 'project-a' }
  auth.canAny = codes => codes.some(code => ['application.read', 'workflow.read', 'workflow.create'].includes(code))
  route.query = { delivery_kind: 'templates', application: 'api' }
  state.consumeDeliveryRequest()
  assert.equal(state.templateMarketOpen.value, true)
  assert.equal(state.deliveryApplicationID.value, 'api')
  assert.deepEqual(submissions, [])
  assert.deepEqual(navigation, [])
  await state.deliveryCreated({ workflow: { application_id: 'api', id: 'draft' } })
  assert.equal(state.templateMarketOpen.value, false)
  assert.deepEqual(navigation, [{ path: '/pipeline-plans/editor', query: { application: 'api', workflow: 'draft' } }])
})

test('应用内流水线只保留名称跳转，摘要和整行没有重复编辑器入口', () => {
  const template = parse(source).descriptor.template.ast
  const elements = []
  function walk(node) {
    if (node.type === 1) elements.push(node)
    for (const child of node.children || []) walk(child)
  }
  const appRoot = template.children.find(node => node.type === 1).children.find(node => node.type === 1 && node.props.some(prop => prop.type === 6 && prop.name === 'class' && prop.value?.content === 'apps-workspace'))
  assert.ok(appRoot)
  walk(appRoot)
  const hasClass = (node, name) => node.props.some(prop => prop.type === 6 && prop.name === 'class' && prop.value?.content.split(' ').includes(name))
  const workflowLinks = elements.filter(node => node.props.some(prop => prop.type === 7 && prop.name === 'on' && prop.exp?.content.includes('openApplicationWorkflow(')))
  assert.equal(workflowLinks.length, 1)
  assert.equal(workflowLinks[0].tag, 'button')
  assert.ok(hasClass(workflowLinks[0], 'apps-workflow-name'))
  const caption = elements.find(node => node.tag === 'ApplicationLatestRun')
  assert.ok(caption.props.some(prop => prop.arg?.content === 'run' && prop.exp?.content === 'card.run'))
  assert.ok(elements.find(node => hasClass(node, 'apps-run-hint')).loc.source.includes('card.latestWorkflowName'))
  assert.equal(caption.props.some(prop => prop.type === 7 && prop.name === 'on'), false)
  assert.equal(elements.filter(node => hasClass(node, 'apps-table')).length, 1)
  assert.equal(elements.filter(node => hasClass(node, 'apps-workflow-table')).length, 1)
})

test('应用详情只有紧凑标题，工具栏和空状态均不提供创建流水线或配置切换', () => {
  const elements = []
  function walk(node, output = elements) {
    if (node.type === 1) output.push(node)
    for (const child of node.children || []) walk(child, output)
  }
  walk(parse(source).descriptor.template.ast)
  const drawer = elements.find(node => node.tag === 'ResourceDetailDrawer' && node.props.some(prop => prop.type === 7 && prop.name === 'model' && prop.exp?.content === 'applicationDrawerOpen'))
  assert.ok(drawer)
  const slot = name => drawer.children.find(node => node.type === 1 && node.props.some(prop => prop.name === 'slot' && prop.arg?.content === name))
  assert.equal(slot('actions'), undefined)
  assert.equal(slot('extra'), undefined)
  const title = slot('title').loc.source
  assert.match(title, /applicationDrawerTitle/)
  assert.match(title, /applicationDrawerTab==='workflows'.*applicationDrawerCard\.workflowSummaries\.length/)
  assert.ok(title.includes('applicationDrawerCard.application.name'))
  assert.doesNotMatch(drawer.loc.source, /createWorkflow|openApplicationWorkflowCreator|toggleApplicationDetails\(/)
  assert.ok(drawer.loc.source.includes('applicationCard.noWorkflows'))
  assert.doesNotMatch(source, /发布版本|ApplicationVersions|'versions'|\/promotion/)
  const click = node => node.props.find(prop => prop.type === 7 && prop.name === 'on' && prop.arg?.content === 'click')?.exp?.content
  for (const handler of ['edit(card.application)', 'confirmResourceStatus(card.application)']) {
    const item = elements.find(node => node.tag === 'a-menu-item' && click(node) === handler)
    assert.ok(item, `列表菜单保留 ${handler}`)
    assert.ok(item.props.some(prop => prop.type === 7 && prop.name === 'if' && prop.exp?.content === 'canUpdate'))
  }
})

test('应用只读时隐藏操作列，仅能检查更新时不显示空的更多菜单', () => {
  const { state, auth } = harness()
  auth.user = { id: 'operator', project_id: 'project-a' }
  auth.authorizationReady = true
  const permissions = vue.reactive(new Set(['application.read', 'deployment.read', 'pipeline_run.read', 'artifact.read', 'workflow.read', 'pipeline_run.execute']))
  auth.canAny = codes => codes.some(code => permissions.has(code))
  const hasActions = () => state.applicationColumns.value.some(column => column.key === 'actions')
  assert.equal(hasActions(), false)
  assert.equal(state.hasApplicationMoreActions.value, false)
  permissions.add('application.execute')
  assert.equal(hasActions(), true)
  assert.equal(state.hasApplicationMoreActions.value, false)
  permissions.delete('application.execute')
  for (const code of ['application.update', 'application.assign', 'application.delete']) {
    permissions.add(code)
    assert.equal(hasActions(), true, code)
    assert.equal(state.hasApplicationMoreActions.value, true, code)
    permissions.delete(code)
    assert.equal(state.hasApplicationMoreActions.value, false, code)
  }
})

test('1280 像素展开侧栏时，发布成员的关联资源和固定操作列同时可见', () => {
  const { state, auth } = harness()
  const permissions = vue.reactive(new Set(['application.read', 'application.execute', 'application.update', 'delivery_variable.read']))
  auth.canAny = codes => codes.some(code => permissions.has(code))
  const columns = state.applicationColumns.value
  assert.deepEqual(columns.map(column => column.key), ['application', 'repository', 'run', 'resources', 'actions'])
  assert.equal(columns.at(-1).fixed, 'right')
  assert.ok(columns.find(column => column.key === 'run').width > columns.find(column => column.key === 'resources').width)
  // 展开侧栏、内容区两侧留白和表格边框占用的宽度。
  const available = 1280 - 224 - 2 * 18 - 2
  assert.ok(columns.reduce((width, column) => width + column.width, 0) <= available)
  permissions.delete('delivery_variable.read')
  permissions.delete('application.execute')
  for (const key of ['resources', 'actions']) {
    assert.ok(state.applicationColumns.value.find(column => column.key === key).width < columns.find(column => column.key === key).width)
  }
})

test('部署实例和环境变量入口位于关联资源并保留权限和展开状态，操作列不再提供重复详情入口', () => {
  const elements = []
  function walk(node, output = elements) {
    if (node.type === 1) output.push(node)
    for (const child of node.children || []) walk(child, output)
  }
  walk(parse(source).descriptor.template.ast)
  const directive = (node, name, arg) => node.props.find(prop => prop.type === 7 && prop.name === name && (!arg || prop.arg?.content === arg))?.exp?.content
  const hasClass = (node, name) => node.props.some(prop => prop.type === 6 && prop.name === 'class' && prop.value?.content.split(' ').includes(name))
  const resources = elements.find(node => hasClass(node, 'apps-resource-switch'))
  assert.equal(directive(resources, 'else-if'), "column.key==='resources'")
  const environment = resources.children.find(node => node.type === 1 && directive(node, 'on', 'click') === "toggleApplicationDetails(card,'environment')")
  assert.ok(environment, '环境变量入口必须随当前应用行放在关联资源列')
  assert.equal(environment.tag, 'button')
  assert.equal(directive(environment, 'if'), 'canReadApplicationConfiguration')
  assert.equal(directive(environment, 'bind', 'class'), "{'is-selected':applicationDetailsOpen(card.application.id)&&applicationDetailTab(card.application.id)==='environment'}")
  assert.equal(directive(environment, 'bind', 'aria-expanded'), "applicationDetailsOpen(card.application.id)&&applicationDetailTab(card.application.id)==='environment'")
  assert.equal(directive(environment, 'bind', 'aria-controls'), 'applicationDetailsOpen(card.application.id)?`application-details-${card.application.id}`:undefined')
  assert.match(directive(environment, 'bind', 'aria-label'), /card\.application\.name/)
  const rowActions = elements.find(node => node.tag === 'ResourceRowActions' && directive(node, 'else-if') === "column.key==='actions'")
  assert.equal(directive(rowActions, 'bind', 'more'), 'hasApplicationMoreActions')
  const actions = []
  walk(rowActions, actions)
  assert.deepEqual(actions.filter(node => node.tag === 'a-menu-item').map(node => directive(node, 'on', 'click')), [
    'edit(card.application)', 'confirmResourceStatus(card.application)', 'openApplicationAssignment(card.application)', 'confirmDeleteApplication(card.application)',
  ])
  assert.deepEqual(actions.filter(node => node.tag === 'a-button').map(node => directive(node, 'on', 'click')), ['checkApplicationUpdates(card.application)'])
  const title = elements.find(node => hasClass(node, 'apps-title'))
  assert.ok(title.children.some(node => node.tag === 'strong' && !directive(node, 'on', 'click')))
  assert.ok(!title.children.some(node => node.tag === 'button'))
  assert.ok(!resources.children.some(node => node.type === 1 && directive(node, 'on', 'click')?.includes('workflows')))
  const repo = elements.find(node => directive(node, 'else-if') === "column.key==='repository'")
  assert.ok(repo.children.some(node => node.type === 1 && hasClass(node, 'apps-sync')))
  assert.ok(!elements.some(node => hasClass(node, 'apps-location') || directive(node, 'else-if') === "column.key==='location'"))
  const deployments = resources.children.find(node => node.tag === 'button' && directive(node, 'on', 'click') === "toggleApplicationDetails(card,'deployments')")
  assert.ok(deployments)
  assert.equal(directive(deployments, 'if'), 'canReadDeployments')
  assert.match(directive(deployments, 'bind', 'aria-expanded'), /applicationDetailTab\(card.application.id\)==='deployments'/)
  assert.match(deployments.loc.source, /card.countReady\?card.deploymentInstances.length:'—'/)
  assert.ok(!elements.some(node => directive(node, 'on', 'click') === "toggleApplicationDetails(applicationDrawerCard,'deployments')"))
  const variablesView = elements.find(node => node.tag === 'DeliveryVariablesView')
  assert.equal(directive(variablesView, 'else-if'), "applicationDetailTab(card.application.id)==='environment'")
  assert.equal(directive(variablesView, 'bind', 'application-id'), 'card.application.id')
  assert.equal(directive(variablesView, 'bind', 'initial-host-group'), 'applicationConfigGroup')
  assert.equal(directive(variablesView, 'on', 'host-group-change'), 'applicationConfigGroup=$event')
})

test('从列表打开流水线、实例和配置时标题对应，主机组不跨应用或关闭后沿用', () => {
  const { state, auth, requests } = harness()
  const [first, second] = state.applicationCards.value
  state.toggleApplicationDetails(first, 'environment')
  state.applicationConfigGroup.value = 'group-a'
  for (const tab of ['workflows', 'deployments']) {
    state.toggleApplicationDetails(state.applicationDrawerCard.value, tab)
    assert.equal(state.applicationDrawerTab.value, tab)
    assert.equal(state.applicationDrawerTitle.value, tab === 'workflows' ? 'applicationCard.linkedWorkflows' : 'applicationCard.deploymentInstances')
    state.toggleApplicationDetails(state.applicationDrawerCard.value, 'environment')
    assert.equal(state.applicationDrawerTab.value, 'environment')
    assert.equal(state.applicationDrawerTitle.value, 'applicationWorkspace.environmentConfiguration')
    assert.equal(state.applicationConfigGroup.value, 'group-a')
    assert.equal(state.applicationDrawerCard.value.application.id, first.application.id)
    assert.equal(state.applicationDrawerOpen.value, true)
  }
  state.toggleApplicationDetails(second, 'environment')
  assert.equal(state.applicationConfigGroup.value, '')
  state.applicationConfigGroup.value = 'group-b'
  state.closeApplicationDetails()
  state.toggleApplicationDetails(second, 'environment')
  assert.equal(state.applicationConfigGroup.value, '')
  auth.canAny = permissions => !permissions.includes('delivery_variable.read')
  assert.equal(state.canReadApplicationConfiguration.value, false)
  assert.equal(state.applicationDrawerTab.value, 'workflows')
  assert.deepEqual(requests, [])
})

test('关联资源打开准确应用的环境配置，切换应用后不沿用前一应用作用域', () => {
  const { state, requests } = harness()
  const [first, second] = state.applicationCards.value
  state.toggleApplicationDetails(first, 'environment')
  assert.equal(state.applicationDrawerOpen.value, true)
  assert.equal(state.applicationDrawerCard.value.application.id, 'api')
  assert.equal(state.applicationDetailTab('api'), 'environment')
  state.toggleApplicationDetails(second, 'environment')
  assert.equal(state.applicationDrawerCard.value.application.id, 'web')
  assert.equal(state.applicationDetailTab('web'), 'environment')
  assert.equal(state.applicationDetailsOpen('api'), false)
  assert.equal(requests.length, 0, '打开环境配置不读取部署运行资源')
  state.applicationDrawerOpen.value = false
  assert.equal(state.applicationDetailsOpen('web'), false)
})

test('仓库不可用时不把仓库入口变成重复的应用配置入口', () => {
  const { state, navigation } = harness()
  state.repositories.value = []
  state.openApplicationLink(state.applicationCards.value[0])
  assert.deepEqual(navigation, [])
  assert.equal(state.formOpen.value, false)
  const denied = harness({ allowed: false })
  denied.state.openApplicationLink(denied.state.applicationCards.value[0])
  assert.deepEqual(denied.navigation, [])
})

test('从运行定位应用时清除阻挡目标的筛选，抽屉只打开准确应用', async () => {
  const { state, route, scrolls } = harness()
  state.toggleApplicationDetails(state.applicationCards.value[1])
  state.applicationSearch.value = 'missing'
  route.query.application = 'api'
  await state.revealActiveApplication()
  assert.equal(state.visibleApplicationCards.value.length, 2)
  assert.equal(state.applicationDetailsOpen('web'), false)
  assert.equal(state.applicationDrawerCard.value.application.id, 'api')
  assert.deepEqual(scrolls, [{ id: 'application-api', options: { behavior: 'instant', block: 'nearest' } }])
})

test('检查更新只加载当前应用、阻止重复提交，失败后解除加载并允许重试', async () => {
  const { state, requests, pending, errors } = harness()
  const app = state.applications.value[0]
  const first = state.checkApplicationUpdates(app)
  await state.checkApplicationUpdates(app)
  assert.equal(requests.length, 1)
  assert.equal(state.checkingApplicationIDs.value.api, true)
  assert.equal(state.loading.value, false)
  pending[0].reject(new Error('test failure'))
  await first
  assert.deepEqual(errors, ['检查更新失败'])
  assert.equal(state.checkingApplicationIDs.value.api, undefined)
  const retry = state.checkApplicationUpdates(app)
  pending[1].resolve({ data: {} })
  await retry
  assert.equal(requests.filter(path => path === '/applications/api/sync').length, 2)
  assert.equal(state.loading.value, false)
  assert.equal(state.checkingApplicationIDs.value.api, undefined)
})

test('缺少执行权限或已在检查时，不发送检查更新请求', async () => {
  const denied = harness({ allowed: false })
  await denied.state.checkApplicationUpdates(denied.state.applications.value[0])
  assert.equal(denied.requests.length, 0)
  const checking = harness()
  checking.state.applications.value[0].sync_status = 'checking'
  await checking.state.checkApplicationUpdates(checking.state.applications.value[0])
  assert.equal(checking.requests.length, 0)
})

test('仅刷新当前抽屉的部署资源，筛选列表不影响详情，关闭抽屉停止刷新', async () => {
  const { state, requests, runtimePending } = harness()
  const target = { id: 'target', platform: 'docker', runtime_id: 'docker' }
  state.deploymentPlans.value = [{ id: 'plan', kind: 'docker', deployment_target: target }]
  state.applications.value[0].workflows[0].stages = [{ tasks: [{ type: 'deploy', config: { deployment_plan_id: 'plan' } }] }]
  state.deployments.value = [{ ...target, id: 'record', application_id: 'api', pipeline_run_id: 'run', deployment_plan_id: 'plan', target_id: 'target', status: 'succeeded', created_at: '2026-09-08T02:00:00Z' }]
  const card = state.applicationCards.value[0], record = card.deploymentInstances[0]
  assert.ok(record)
  state.expandedDeployments.value.record = true
  state.toggleApplicationDetails(card)
  state.refreshVisibleDeploymentRuntime()
  assert.equal(requests.length, 0, '查看流水线时不轮询部署资源')
  state.toggleApplicationDetails(card, 'deployments')
  await new Promise(resolve => setImmediate(resolve))
  state.deploymentRuntimeStates.value.record = { kind: 'docker', running: true, state: 'running' }
  const refreshing = state.loadDeploymentRuntime(record, true)
  assert.equal(state.currentDeploymentStatus(record).label, '运行中', '后台刷新不能闪回检查中')
  runtimePending[0].reject(new Error('test failure'))
  await refreshing
  assert.equal(state.currentDeploymentStatus(record).label, '状态不可用')
  const retry = state.loadDeploymentRuntime(record, true)
  assert.equal(state.currentDeploymentStatus(record).label, '状态不可用', '重试过程中保留错误状态')
  runtimePending[1].resolve({ data: { runtime: { kind: 'docker', running: true, state: 'running' } } })
  await retry
  assert.equal(state.currentDeploymentStatus(record).label, '运行中')
  const before = requests.length
  state.applicationSearch.value = 'web'
  state.refreshVisibleDeploymentRuntime()
  assert.ok(requests.length > before, '列表筛选不应停止仍在查看的抽屉资源刷新')
  state.applicationDrawerOpen.value = false
  const closed = requests.length
  state.refreshVisibleDeploymentRuntime()
  assert.equal(requests.length, closed, '关闭抽屉后不继续请求资源')
})

test('失败记录不混入当前部署实例，回退保留来源运行、筛选及应用抽屉上下文', () => {
  const { state, navigation, submissions } = harness()
  const target = { id: 'target', platform: 'kubernetes', runtime_id: 'cluster', namespace: 'test', workload_name: 'api', container_name: 'api' }
  state.deploymentPlans.value = [{ id: 'plan', kind: 'kubernetes', deployment_target: target }]
  const app = state.applications.value[0]
  app.workflows[0].stages = [{ tasks: [{ type: 'deploy', config: { deployment_plan_id: 'plan' } }] }]
  const success = { ...target, id: 'good', application_id: 'api', pipeline_run_id: 'old-run', deployment_plan_id: 'plan', target_id: 'target', status: 'succeeded', image: 'registry/api@good', created_at: '2026-10-24T01:00:00Z' }
  const failed = { ...success, id: 'failed', pipeline_run_id: 'failed-run', status: 'failed', image: 'registry/api@bad', created_at: '2026-10-24T01:01:00Z' }
  state.deployments.value = [success, failed]
  state.runs.value = [{ id: 'failed-run', application_id: 'api', status: 'failed' }]
  const card = state.applicationCards.value[0]
  state.toggleApplicationDetails(card, 'deployments')
  state.applicationSearch.value = 'web'
  state.applicationPageState.current = 2
  assert.deepEqual(card.deploymentInstances.map(item => item.id), ['good'])
  assert.ok(!('failed' in card))
  assert.deepEqual(card.locations.waiting, [])
  assert.ok(!source.includes('application-failed-deployments'))
  state.openDeploymentRollback(failed)
  assert.equal(state.rollbackDialog.sourceID, 'failed')
  assert.equal(state.rollbackDialog.pipelineRunID, 'failed-run')
  assert.deepEqual(submissions, [], '打开回退入口本身不能写入')
  const task = { ...failed, id: 'rollback', operation: 'rollback', rollback_source_id: failed.id, image: success.image, status: 'queued', created_at: '2026-10-24T01:02:00Z' }
  state.acceptRollbackRecord(task)
  assert.deepEqual(state.applicationCards.value[0].deploymentInstances.map(item => item.id), ['good'])
  assert.equal(state.runs.value[0].status, 'failed', '回退不改写原失败运行')
  state.deployments.value = state.deployments.value.map(item => item.id === task.id ? { ...task, status: 'succeeded' } : item)
  state.completeRollbackRecord({ ...task, status: 'succeeded' })
  assert.deepEqual(state.applicationCards.value[0].deploymentInstances.map(item => item.id), ['rollback'])
  assert.equal(state.expandedDeployments.value.rollback, true)
  assert.equal(state.applicationDrawerID.value, 'api')
  assert.equal(state.applicationDetailTab('api'), 'deployments')
  assert.equal(state.applicationSearch.value, 'web')
  assert.equal(state.applicationPageState.current, 2)
  assert.deepEqual(navigation, [])
})

function singleDockerInstance(options){
  const context=harness(options)
  const {state}=context
  const target={id:'target',platform:'docker',runtime_id:'endpoint',container_name:'api'}
  const record={...target,id:'docker',target_id:target.id,application_id:'api',pipeline_run_id:'run',deployment_plan_id:'plan',deployment_plan_kind:'docker',status:'succeeded',created_at:'2026-12-12T06:00:00Z'}
  state.deploymentPlans.value=[{id:'plan',kind:'docker',deployment_target:target}]
  state.applications.value[0].workflows[0].stages=[{tasks:[{type:'deploy',config:{deployment_plan_id:'plan'}}]}]
  state.deployments.value=[record]
  state.toggleApplicationDetails(state.applicationCards.value[0],'deployments')
  const id='d'.repeat(64)
  state.deploymentRuntimeStates.value.docker={deployment_id:record.id,kind:'docker',resource_id:id,state:'running',running:true}
  return {...context,record,id}
}

async function finishRuntimeUsage(request, record, cpu) {
  request.resolve({data:{runtime:{
    deployment_id:record.id,kind:'docker',running:true,state:'running',
    usage:{state:'ok',interval_seconds:60,samples:[{at:new Date().toISOString(),cpu_millicores:cpu,memory_bytes:1024}]},
  }}})
  await new Promise(resolve=>setImmediate(resolve))
}

test('实例采样仅重读变更的部署，读取期间连续更新只补读一次', async () => {
  const {state,record,runtimePending,requests}=singleDockerInstance({hidden:false})
  const before=requests.length
  const changed=id=>state.refreshVisibleDeploymentRuntime(new Map([['deployment_runtime',new Set([id])]]))
  changed('unrelated')
  assert.equal(requests.length,before)
  changed(record.id);changed(record.id);changed(record.id)
  assert.deepEqual(requests.slice(before),['/deployments/docker/runtime'])
  await finishRuntimeUsage(runtimePending[0],record,1)
  assert.equal(runtimePending.length,2)
  await finishRuntimeUsage(runtimePending[1],record,2)
  assert.equal(runtimePending.length,2)
  assert.equal(state.deploymentRuntimeStates.value.docker.usage.samples[0].cpu_millicores,2)
})

test('部署实例与 Docker 端点订阅随环境筛选变化，关闭详情后不再订阅',async()=>{
  const {state,record,requests}=singleDockerInstance({hidden:false})
  const target={...state.deploymentPlans.value[0].deployment_target,id:'worker-target',runtime_id:'worker-endpoint',container_name:'worker'}
  state.deploymentPlans.value.push({id:'worker-plan',kind:'docker',deployment_target:target})
  state.applications.value[0].workflows.push({...workflow('worker-flow','测试发布'),stages:[{tasks:[{type:'deploy',config:{deployment_plan_id:'worker-plan'}}]}]})
  state.deployments.value.push({...record,...target,id:'worker',target_id:target.id,workflow_id:'worker-flow',deployment_plan_id:'worker-plan'})
  const selected=vue.ref('worker-flow')
  state.setDeploymentEnvironment({matches:id=>!selected.value||selected.value===id})
  const scope=state.deliveryEventScope
  assert.deepEqual(scope().deployment_runtime,['worker'])
  assert.deepEqual(scope().docker_containers,['worker-endpoint'])
  const before=requests.length
  state.refreshVisibleDeploymentRuntime(new Map([['deployment_runtime',new Set(['docker'])],['docker_containers',new Set(['endpoint'])]]))
  assert.equal(requests.length,before)
  selected.value=''
  assert.deepEqual(scope().deployment_runtime.sort(),['docker','worker'])
  assert.deepEqual(scope().docker_containers.sort(),['endpoint','worker-endpoint'])
  state.refreshVisibleDeploymentRuntime(new Map([['docker_containers',new Set(['worker-endpoint'])]]))
  assert.deepEqual(requests.slice(before),['/docker/endpoints/worker-endpoint/containers?all=true'])
  state.closeApplicationDetails()
  assert.equal(scope().deployment_runtime,undefined)
  assert.equal(scope().docker_containers,undefined)
})

test('3 天与 7 天复用同一段历史，缩回小时范围后只补读最后选定的精度', async () => {
  const {state,record,runtimePending}=singleDockerInstance()
  const ranges=()=>runtimePending.map(request=>request.minutes)
  state.setDeploymentUsageRange(record,4320)
  state.setDeploymentUsageRange(record,10080)
  await finishRuntimeUsage(runtimePending[0],record,1)
  assert.deepEqual(ranges(),[4320])
  state.refreshVisibleDeploymentRuntime()
  assert.deepEqual(ranges(),[4320,10080])
  for(const minutes of [1440,720,360])state.setDeploymentUsageRange(record,minutes)
  await finishRuntimeUsage(runtimePending[1],record,2)
  assert.deepEqual(ranges(),[4320,10080,360])
  await finishRuntimeUsage(runtimePending[2],record,3)
  state.setDeploymentUsageRange(record,720)
  await finishRuntimeUsage(runtimePending[3],record,4)
  state.setDeploymentUsageRange(record,1440)
  await finishRuntimeUsage(runtimePending[4],record,5)
  state.setDeploymentUsageRange(record,60)
  assert.deepEqual(ranges(),[4320,10080,360,720,1440])
})

test('实例趋势读取期间从 15 切到 30 再到 60 分钟，只补读最后一次选择，收起后恢复默认范围', async () => {
  const {state,record,runtimePending}=singleDockerInstance()
  const ranges=()=>runtimePending.map(request=>request.minutes)
  state.refreshVisibleDeploymentRuntime()
  assert.deepEqual(ranges(),[undefined])
  state.setDeploymentUsageRange(record,30)
  state.setDeploymentUsageRange(record,60)
  assert.deepEqual(ranges(),[undefined],'切换跨度不打断在途请求或另起并发读取')
  await finishRuntimeUsage(runtimePending[0],record,1)
  assert.deepEqual(ranges(),[undefined,60],'初始摘要返回后只补读最后一次选择的 60 分钟')
  await finishRuntimeUsage(runtimePending[1],record,2)
  assert.equal(state.deploymentRuntimeStates.value[record.id].usage.samples[0].cpu_millicores,2)
  state.refreshVisibleDeploymentRuntime()
  assert.deepEqual(ranges(),[undefined,60,60])
  state.setDeploymentUsageRange(record,0)
  await finishRuntimeUsage(runtimePending[2],record,3)
  assert.deepEqual(ranges(),[undefined,60,60],'收起后不再补读已取消的趋势范围')
  state.refreshVisibleDeploymentRuntime()
  assert.deepEqual(ranges(),[undefined,60,60,undefined],'收起后原有刷新应恢复默认跨度')
  state.setDeploymentUsageRange(record,30)
  state.setDeploymentUsageRange(record,0)
  await finishRuntimeUsage(runtimePending[3],record,4)
  assert.deepEqual(ranges(),[undefined,60,60,undefined],'初始范围返回前已收起，不再补读 30 分钟')
})

test('同一 Docker 运行时的两个实例独立选择趋势跨度，5 和 15 分钟复用默认数据', async () => {
  const {state,record,runtimePending}=singleDockerInstance()
  const target={...state.deploymentPlans.value[0].deployment_target,id:'worker-target',container_name:'worker'}
  const worker={...record,id:'worker',target_id:target.id,deployment_plan_id:'worker-plan',container_name:target.container_name}
  state.deploymentPlans.value.push({id:worker.deployment_plan_id,kind:'docker',deployment_target:target})
  state.applications.value[0].workflows[0].stages[0].tasks.push({type:'deploy',config:{deployment_plan_id:worker.deployment_plan_id}})
  state.deployments.value.push(worker)
  const calls=item=>runtimePending.filter(request=>request.path==='/deployments/'+item.id+'/runtime')
  state.refreshVisibleDeploymentRuntime()
  for(const item of [record,worker])await finishRuntimeUsage(calls(item)[0],item,1)
  state.setDeploymentUsageRange(record,5)
  state.setDeploymentUsageRange(record,15)
  await new Promise(resolve=>setImmediate(resolve))
  assert.equal(runtimePending.length,2,'默认范围内切换不应另外请求运行状态')
  state.setDeploymentUsageRange(record,30)
  state.setDeploymentUsageRange(worker,60)
  await finishRuntimeUsage(calls(worker)[1],worker,20)
  await finishRuntimeUsage(calls(record)[1],record,10)
  state.refreshVisibleDeploymentRuntime()
  assert.deepEqual(calls(record).map(request=>request.minutes),[undefined,30,30])
  assert.deepEqual(calls(worker).map(request=>request.minutes),[undefined,60,60])
  await finishRuntimeUsage(calls(record)[2],record,11)
  await finishRuntimeUsage(calls(worker)[2],worker,21)
  state.setDeploymentUsageRange(worker,15)
  state.refreshVisibleDeploymentRuntime()
  assert.deepEqual(calls(record).map(request=>request.minutes),[undefined,30,30,30])
  assert.deepEqual(calls(worker).map(request=>request.minutes),[undefined,60,60,undefined])
  for(const item of [record,worker])await finishRuntimeUsage(calls(item)[3],item,2)
})

test('容器操作完成后忽略迟到的刷新结果，重建后同名旧容器不能用于日志和终端',async()=>{
  const {state,record,id,runtimePending}=singleDockerInstance()
  const previous=state.deploymentRuntimeStates.value.docker
  const next='e'.repeat(64)
  const pending=state.loadDeploymentRuntime(record,true)
  state.containerControlCompleted({...previous,resource_id:next})
  runtimePending[0].resolve({data:{runtime:previous,snapshot:{state:'stale'}}})
  await pending
  assert.equal(state.deploymentRuntimeStates.value.docker.resource_id,next)
  assert.equal(state.deploymentRuntimeSnapshots.value.docker,undefined)
  state.dockerRuntimeContainers.value.endpoint=[{id,names:['/api']}]
  assert.equal(state.dockerContainerForDeployment(record),undefined)
  state.dockerRuntimeContainers.value.endpoint.push({id:next,names:['/api']})
  assert.equal(state.dockerContainerForDeployment(record).id,next)
  const lateFailure=state.loadDeploymentRuntime(record,true)
  state.containerControlCompleted({...previous,resource_id:next,running:false,state:'exited'})
  runtimePending[1].reject(new Error('迟到的读取失败'))
  await lateFailure
  assert.equal(state.deploymentRuntimeErrors.value.docker,undefined)
  assert.equal(state.deploymentRuntimeStates.value.docker.running,false)
})

test('单容器操作无需展开，停止、重启和重建始终绑定当前容器并复核权限',()=>{
  const {state,auth,submissions,record,id}=singleDockerInstance()
  assert.equal(state.deploymentDetailsAvailable(record),false)
  state.completeRollbackRecord(record)
  assert.equal(state.deploymentDetailsOpen(record),false,'回退成功后不应展开没有详情的容器或重复显示过期状态')
  state.deploymentRuntimeErrors.value[record.id]='未能读取实例'
  assert.equal(state.deploymentDetailsOpen(record),true,'仍可显示真实的实例错误')
  delete state.deploymentRuntimeErrors.value[record.id]
  for(const action of ['stop','restart','recreate']){
    if(action==='recreate')state.openComposeContainerControl(record,id,action)
    else state.confirmDeploymentRuntimeAction(record,action)
    assert.deepEqual({...state.containerControlDialog},{open:true,deploymentID:'docker',containerID:id,action})
    state.syncComposeContainerContext()
    assert.equal(state.containerControlDialog.open,true)
    state.containerControlDialog.open=false
  }
  state.openComposeContainerControl(record,id,'stop')
  state.deploymentRuntimeStates.value.docker.resource_id='e'.repeat(64)
  state.syncComposeContainerContext()
  assert.equal(state.containerControlDialog.open,false,'原容器已被替换')
  state.openComposeContainerControl(record,id,'recreate')
  assert.equal(state.containerControlDialog.open,false)
  auth.canAny=permissions=>!permissions.includes('deployment.container.stop')
  state.confirmDeploymentRuntimeAction(record,'stop')
  assert.equal(state.containerControlDialog.open,false,'撤权后不再打开')
  state.closeApplicationDetails()
  state.confirmDeploymentRuntimeAction(record,'restart')
  assert.equal(state.containerControlDialog.open,false)
  assert.deepEqual(submissions,[],'打开确认框不直接执行')
})

test('Compose 容器仍要求对应的服务列表可见，收起后关闭确认框',()=>{
  const {state,record,containers}=composeContainerHarness()
  state.openComposeContainerControl(record,containers[0].id,'restart')
  assert.equal(state.containerControlDialog.open,true)
  state.expandedDeployments.value.compose=false
  state.syncComposeContainerContext()
  assert.equal(state.containerControlDialog.open,false)
  state.openComposeContainerControl(record,containers[0].id,'stop')
  assert.equal(state.containerControlDialog.open,false)
})

test('期限提醒仅在所属项目打开期限页签，无需 DNS 权限，切换项目清空域名摘要', async () => {
  const {state,auth,route,errors,requests}=harness()
  auth.user={id:'actor',project_id:'project-a'}
  auth.authorizationReady=true
  auth.canAny=required=>required.some(code=>['application.read','application.update'].includes(code))
  const app=state.applications.value[0]
  Object.assign(app,{project_id:'project-a',owner_project_id:'project-a'})
  await state.resourceReaders.applications()
  const reads=requests.length
  route.query={application:app.id,project:'project-b',access:'1'}
  await state.revealActiveApplication()
  assert.equal(state.domainAppID.value,'')
  assert.deepEqual(errors,['applicationDomain.project'])
  route.query.project='project-a'
  await state.revealActiveApplication()
  assert.equal(state.domainAppID.value,app.id)
  assert.equal(state.domainTab.value,'lifetime')
  assert.equal(state.applicationDrawerOpen.value,false)
  assert.equal(requests.length,reads)
  state.applicationDomains.value={[app.id]:{bindings:[{name:'api.example.com'},{name:'docs.example.com'}]}}
  state.applicationSearch.value='docs.example.com'
  assert.deepEqual(state.visibleApplicationCards.value.map(item=>item.application.id),[app.id])
  state.resetResourceStatus()
  assert.deepEqual(state.applicationDomains.value,{})
  assert.equal(state.domainApp.value,undefined)
})

test('被分配应用在当前项目不可管理域名，自有应用需同时拥有读取和修改权限', () => {
  const {state,auth}=harness()
  const app=state.applications.value[0]
  const allowed=vue.reactive(new Set(['application.read','application.update']))
  auth.user={id:'actor',project_id:'project-a',is_superuser:false}
  auth.canAny=required=>required.some(code=>allowed.has(code))
  Object.assign(app,{owner_project_id:'owner',access_project_id:'project-a'})
  assert.equal(state.canManageDomain(app),false)
  auth.user.is_superuser=true
  assert.equal(state.canManageDomain(app),false)
  auth.user.is_superuser=false
  app.owner_project_id='project-a'
  assert.equal(state.canManageDomain(app),true)
  allowed.delete('application.read')
  assert.equal(state.canManageDomain(app),false)
  allowed.add('application.read')
  allowed.delete('application.update')
  assert.equal(state.canManageDomain(app),false)
})

test('同一主机的实例独立展示，主机改名不改变实例归属，撤权后无法按实例查找', async () => {
  const context = harness({logsAllowed:false}), {state,auth} = context
  auth.user = {id:'user',project_id:'project-a'}
  auth.authorizationReady = true
  const app = state.applications.value[0], flow = app.workflows[0]
  const tasks = [], records = []
  for (const [index, name] of ['A', 'B'].entries()) {
    const host = 'shared'
    const target = { platform:'docker', host_id:'host-'+host, runtime_id:'runtime-'+host }
    const {planID,targetID} = instances.workflowDeploymentIDs(flow.id,name)
    tasks.push({id:name,type:'deploy',config:{inline_deployment_plan:{kind:'docker',deployment_target:target}}})
    records.push({...target, id:'instance-'+name, row_id:2-index, application_id:app.id, pipeline_run_id:'run',
      deployment_plan_id:planID, target_id:targetID, deployment_plan_kind:'docker', container_name:'service-'+name, status:'succeeded', host_name:'主机'+host})
  }
  flow.stages = [{tasks}]
  await state.resourceReaders.applications()
  state.resourceReady.value.deployments = true
  state.deployments.value = records
  state.toggleApplicationDetails(state.applicationCards.value[0],'deployments')
  const current = () => state.applicationDrawerCard.value.deploymentInstances
  assert.deepEqual(current().map(row => row.id), ['instance-A','instance-B'])
  assert.deepEqual(state.instanceContext(current()[0]), ['service-A','applicationWorkspace.host 主机shared'])
  state.locationHosts.value = [{id:'host-shared',name:'新主机名'}]
  assert.deepEqual(current().map(row => row.id), ['instance-A','instance-B'])
  assert.equal(state.infrastructureName(current()[1]), '新主机名')
  state.applicationSearch.value = 'service-B'
  assert.equal(state.visibleApplicationCards.value.length, 1)
  auth.canAny = codes => !codes.includes('deployment.read')
  assert.deepEqual(state.visibleApplicationCards.value, [])
})

test('关联资源只统计最近成功实例，最新失败、重复发布不增加数量，撤权后不显示实例', async () => {
  const { state, auth, requests } = harness({ hidden: false, watchChanges: true })
  const app = state.applications.value[0], flow = app.workflows[0]
  const target = { platform: 'docker', host_id: 'host', runtime_id: 'runtime' }
  flow.stages = [{ tasks: [{ id: 'deploy', type: 'deploy', config: {
    inline_deployment_plan: { kind: 'docker', deployment_target: target },
  } }] }]
  const { planID, targetID } = instances.workflowDeploymentIDs(flow.id, 'deploy')
  const record = { ...target, application_id: app.id, pipeline_run_id: 'run', deployment_plan_id: planID,
    target_id: targetID, deployment_plan_kind: 'docker', container_name: 'sample', status: 'succeeded' }
  state.deployments.value = [{ ...record, id: 'failed', row_id: 3, status: 'failed' },
    { ...record, id: 'success', row_id: 2 }, { ...record, id: 'old', row_id: 1 }]
  const card = () => state.applicationCards.value[0]
  assert.equal(requests.length, 0, '主表不预取容器列表')
  state.toggleApplicationDetails(card(), 'deployments')
  assert.equal(state.applicationDrawerTab.value, 'deployments')
  assert.ok(!card().countReady)
  state.resourceReady.value.deployments = true
  state.locationHosts.value = [{ id: 'host', name: '主机 A' }]
  assert.deepEqual(card().deploymentInstances.map(item => item.id), ['success'])
  assert.equal(card().countReady, true)
  assert.deepEqual(state.instanceResources(card().deploymentInstances[0]),['sample'])
  assert.equal(state.infrastructureName(card().deploymentInstances[0]),'主机 A')
  await vue.nextTick()
  auth.canAny = codes => !codes.includes('deployment.read')
  assert.deepEqual(card().deploymentInstances, [])
  assert.deepEqual(requests, ['/deployments/success/runtime','/docker/endpoints/runtime/containers?all=true'], '只读取当前可见的成功实例和一次容器列表')
})

test('部署实例从该次发布读取流水线和分支，回退无可靠版本时不冒用当前分支', () => {
  const { state, auth } = harness()
  const card = state.applicationCards.value[0]
  const deployment = { workflow_id: 'api-flow', workflow_name: '发布时的名称', task_name: '部署', ref: 'refs/heads/feature/auth', trigger: 'push' }
  assert.equal(state.recordSource(card, deployment), '发布时的名称 / 部署 / instanceEnvironments.branch feature/auth')
  assert.equal(state.instanceVersion({ ...deployment, ref: 'refs/tags/v1.2.0', trigger: 'retry' }), 'instanceEnvironments.tag v1.2.0')
  assert.equal(state.instanceVersion({ ref: 'refs/pull/22/head', source_branch: 'feature/test', target_branch: 'main' }), 'instanceEnvironments.branch feature/test → main')
  assert.equal(state.recordSource(card, { ...deployment, operation: 'rollback', ref: '' }), '发布时的名称 / 部署 / instanceEnvironments.rollback')
  auth.canAny = codes => !codes.includes('pipeline_run.read')
  assert.equal(state.instanceVersion(deployment), '')
})
