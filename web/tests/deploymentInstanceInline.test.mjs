import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { loadFrontend } from './acceptanceHarness.mjs'
import * as vue from 'vue'

const view = readFileSync(new URL('../src/views/DevOpsView.vue', import.meta.url), 'utf8')
const css = readFileSync(new URL('../src/styles/application-workspace.css', import.meta.url), 'utf8')
const rollbackModal = readFileSync(new URL('../src/components/DeploymentRollbackModal.vue', import.meta.url), 'utf8')
const scalePanel = readFileSync(new URL('../src/components/WorkloadScalePanel.vue', import.meta.url), 'utf8')

const itemStart = view.indexOf('class="application-deployment-item"')
const itemEnd = view.indexOf('</Transition>', itemStart)
const item = view.slice(itemStart, itemEnd)
const detailsIndex = item.indexOf('<Transition name="deployment-details">')
const summaryEnd = item.indexOf('</component>')

test('实例加粗流水线、任务与分支，并按运行权限显示部署版本的 Git 提交说明', () => {
  const summary = item.slice(0, summaryEnd)
  assert.match(summary, /auth\.canAny\(\['pipeline_run\.read'\]\) && record\.commit_message\?\.trim\(\)/)
  assert.match(summary, /:title="record\.commit_message"[\s\S]*?v-copy-full-text class="source-commit" tabindex="0"[\s\S]*?MessageSquareText[\s\S]*?>{{ record\.commit_message }}/)
  assert.doesNotMatch(summary, /card\.run|latestRun/)
  assert.match(css, /\.source-pipeline, \.source-version \{[^}]*color: var\(--edo-text\)[^}]*font-weight: 700/)
})

test('K8s 部署实例在行内展示命名空间、工作负载、副本与镜像，不再依赖展开', () => {
  assert.ok(view.includes('function deploymentDetailsAvailable(record:DeploymentRecord)'))
  assert.match(view, /deploymentDetailsAvailable\(record\)\?'button':'div'/)
  assert.match(view, /:aria-expanded="deploymentDetailsAvailable\(record\)\?deploymentDetailsOpen\(record\):undefined"/)
  const inline = item.slice(summaryEnd, detailsIndex)
  assert.ok(view.includes(':instances="card.deploymentInstances"'))
  assert.ok(view.includes('v-for="record in visibleDeploymentInstances"'))
  assert.ok(view.includes('pageRows(filteredDeploymentInstances.value,instancePage)'))
  assert.ok(!inline.includes('editInstanceGroup(record)'))
  assert.ok(!inline.includes('<dt>位置</dt>'))
  for (const label of ['命名空间', '工作负载', '副本', '镜像']) assert.ok(inline.includes('<dt>' + label + '</dt>'), label)
  assert.ok(inline.includes('application-instance-meta'))
  // 事实行出现在展开区之前，且不再留在详情里
  const details = item.slice(detailsIndex)
  assert.ok(!details.includes('<dt>工作负载</dt>'))
  assert.ok(!details.includes('<dt>副本</dt>'))
  assert.ok(!details.includes('application-deployment-actions'), '操作按钮不应只在展开区显示')
})

test('行内操作包含日志、停止、重启、扩缩容与回退，K8s 日志按真实 Pod 身份打开', () => {
  const inline = item.slice(summaryEnd, detailsIndex)
  for (const label of ['日志', '停止', '重启', '扩缩容']) {
    const matcher = new RegExp('>' + label + '<')
    assert.match(inline, matcher)
  }
  assert.ok(inline.includes('openDeploymentRollback(record)') && inline.includes('deploymentRollbackTitle(record)'), '行内回退入口')
  assert.ok(view.includes("record.deployment_plan_kind==='compose_stack'?rollbackT('rollback.stackTitle'):rollbackT('rollback.title')"), '项目回退和上一镜像回退分开标注')
  assert.ok(view.includes('async function openKubernetesDeploymentLogs(record:DeploymentRecord)'))
  assert.ok(view.includes('readApplicationPods(record,request.signal'))
  assert.ok(view.includes('applicationPodLogPath(record,pod,project)'))
  assert.ok(!view.includes('item.name.startsWith(workload'))
  assert.ok(view.includes("kubernetes.workload.read"))
  assert.ok(view.includes('if(!pod){message.warning('), '没有运行中的 Pod 时必须明确提示')
})

test('应用内 Pod 列表按部署 UID 查询，固定日志的项目、Pod UID 和容器，拒绝同名重建或只读共享',async()=>{
  const api=loadFrontend('../src/api/kubernetes.ts')
  const record={id:'deploy',runtime_id:'cluster-a',namespace:'team',workload_name:'api',kubernetes_uid:'original',container_name:'server'}
  const reads=[],signal=new AbortController().signal
  const object={kind:'Deployment',metadata:{name:'api',uid:'original',namespace:'team',resourceVersion:'1'},spec:{template:{spec:{containers:[{name:'sidecar'},{name:'server'}]}}}}
  const diagnostics={uid:'original',state:'ok',revisions:[
    {uid:'rs-old',pods:[{uid:'old',name:'api-old',phase:'Running'}]},
    {uid:'rs',current:true,pods:[{uid:'',name:'replaced'},{uid:'current',name:'api-current',phase:'Running'}]},
  ]}
  const client={get:async(url,{params})=>{reads.push([url,params]);return {data:url.endsWith('diagnostics')?diagnostics:{object}}}}
  const {readApplicationPods,readApplicationWorkload,applicationPodLogPath}=loadFrontend('../src/utils/applicationWorkload.ts',{
    '@/api/client':{__esModule:true,default:client},'@/api/kubernetes':api,
  })
  const base='/kubernetes/clusters/cluster-a/resources/deployments/api'
  const detail=await readApplicationWorkload(record,signal,'changed')
  assert.equal(detail.object,object)
  const result=await readApplicationPods(record,signal,'changed')
  assert.deepEqual(reads,[[base,{namespace:'team'}],[base+'/diagnostics',{namespace:'team',uid:'original'}]])
  assert.deepEqual(result.items.map(item=>item.uid),['current','old'])
  assert.equal(applicationPodLogPath(record,result.items[0],'selected'),'/api/v1/kubernetes/clusters/cluster-a/namespaces/team/pods/api-current/containers/server/logs/ws?project_id=selected&pod_uid=current')
  for(const invalid of [{shared_read_only:true},{kubernetes_uid:''},{container_name:''}]){
    await assert.rejects(readApplicationPods({...record,...invalid},signal,'changed'),api.KubeResourceChanged)
    await assert.rejects(readApplicationWorkload({...record,...invalid},signal,'changed'),api.KubeResourceChanged)
    assert.equal(applicationPodLogPath({...record,...invalid},result.items[0],'selected'),'')
  }
  assert.equal(reads.length,2)
  for(const mismatch of [{container_name:'absent'},{kubernetes_uid:'new'},{namespace:'new'},{workload_name:'other'}]){
    await assert.rejects(readApplicationWorkload({...record,...mismatch},signal,'changed'),api.KubeResourceChanged)
  }
  diagnostics.uid='replacement'
  await assert.rejects(readApplicationPods(record,signal,'changed'),api.KubeResourceChanged)
})

test('停止与重启先二次确认，扩缩容使用真实运行时副本与 HPA 状态', () => {
  assert.ok(view.includes('Modal.confirm({'))
  assert.equal(view.match(/confirmDeploymentRuntimeAction\(record,'stop'\)/g)?.length >= 1, true)
  assert.equal(view.match(/confirmDeploymentRuntimeAction\(record,'restart'\)/g)?.length >= 1, true)
  assert.ok(view.includes("operation:'stop'") === false)
  assert.ok(view.includes("'/resources/horizontalpodautoscalers/'"), '自动伸缩必须读取真实 HPA')
  assert.ok(view.includes('scaleAutoscaler.error=apiErrorMessage(error)') || view.includes('scaleAutoscaler.error=apiErrorMessage(error)'))
  assert.ok(view.includes('<WorkloadScalePanel') && view.includes('自动伸缩'))
  assert.ok(scalePanel.includes(':disabled="!canSubmit"'), '副本数未变化时不能提交')
})

test('资源更新后重新打开，旧快照期间只读显示回执，等待当前副本组同步且关闭后停止重读',async t=>{
  const api=loadFrontend('../src/api/kubernetes.ts')
  const record={id:'deploy',runtime_id:'cluster',namespace:'team',workload_name:'api',kubernetes_uid:'uid',container_name:'app'}
  const object=(generation,resourceVersion,cpu)=>({
    kind:'Deployment',metadata:{name:'api',namespace:'team',uid:'uid',generation,resourceVersion},
    spec:{replicas:1,template:{spec:{containers:[{name:'app',image:'demo',resources:{requests:{cpu}}}]}}},
  })
  let current=object(1,'z','100m'),items=[],readPods=0,scheduled,unmount,events
  const component=loadFrontend('../src/components/ApplicationWorkloadResources.vue',{
    vue:{...vue,onBeforeUnmount:fn=>{unmount=fn}},'vue-router':{onBeforeRouteLeave(){},onBeforeRouteUpdate(){}},
    'vue-i18n':{useI18n:()=>({t:key=>key})},'@/api/kubernetes':api,
    '@/composables/useKubeResourceEvents':{useKubeResourceEvents:options=>{events=options}},
    '@/utils/applicationWorkload':{
      deploymentType:api.kubeTypes.find(item=>item.resource==='deployments'),workloadIdentity:()=>record.id,
      readApplicationWorkload:async()=>({object:current}),readApplicationPods:async()=>{readPods++;return {items,state:'ok'}},
    },
  },{document:{hidden:false},setTimeout:fn=>{scheduled=fn;return fn},clearTimeout:fn=>{if(scheduled===fn)scheduled=undefined}}).default
  const state=component.setup({record,project:'p',writable:true},{emit(){},expose(){}})
  t.after(()=>unmount())
  const tick=async(resource='deployments')=>{
    assert.equal(scheduled,undefined,'空闲期间没有定时重读')
    assert.ok(events.scope())
    assert.equal(events.matches({resource:'deployments',namespace:'team',name:'other'}),false)
    assert.equal(events.matches({resource,namespace:'team',name:'api'}),true)
    events.refresh()
    const dispatch=scheduled
    events.refresh()
    assert.equal(scheduled,dispatch)
    scheduled=undefined
    dispatch()
    await new Promise(resolve=>setImmediate(resolve))
  }
  state.saved(object(2,'a','60m'))
  await state.open()
  assert.equal(state.detail.value.object.spec.template.spec.containers[0].resources.requests.cpu,'60m')
  assert.equal(state.detail.value.object.spec.template.spec.containers[0].image,undefined)
  assert.equal(state.writable.value,false)
  assert.equal(readPods,0)
  await tick()
  assert.equal(state.writable.value,false)
  current=object(2,'b','60m')
  await tick()
  assert.equal(state.writable.value,true)
  assert.equal(state.detail.value.object.metadata.resourceVersion,'b')
  assert.equal(state.waitingPods.value,true)
  assert.equal(readPods,1)
  items=[{name:'api-123',uid:'pod',current:true}]
  await tick('pods')
  assert.equal(events.scope(),'')
  assert.equal(state.waitingPods.value,false)
  assert.deepEqual(state.pods.value.items,items)
  assert.equal(scheduled,undefined)
  state.close()
  state.saved(object(3,'c','80m'))
  await state.open()
  assert.equal(state.writable.value,false)
  events.refresh()
  assert.equal(typeof scheduled,'function')
  state.close()
  assert.equal(events.scope(),'')
  assert.equal(scheduled,undefined)
  assert.equal(readPods,2)
})

test('回退弹窗先列历史版本，点击回退后再二次确认', () => {
  assert.match(rollbackModal, /<details[^>]+earlierHistory\.length[\s\S]*?v-for="entry in earlierHistory"/)
  assert.ok(rollbackModal.includes('function pickRollback(entry: HistoryEntry)'))
  assert.ok(rollbackModal.includes("stage.value = 'confirm'"))
  assert.ok(rollbackModal.includes("stage === 'confirm'"))
  assert.ok(rollbackModal.includes('rollback-action') === false)
  assert.ok(rollbackModal.includes('!entry.rollbackable'), '只能回退服务端核对的上一镜像')
  assert.match(rollbackModal, /@click="pickRollback\(previous\)"/)
  assert.doesNotMatch(rollbackModal, /rollback\.onlyPrevious|@click="pickRollback\(entry\)"/, '更早的版本只读，保留明确的上一版操作')
})

test('行内条与空状态样式只作用于部署实例列表', () => {
  assert.ok(css.includes('.application-deployment-inline'))
  assert.ok(css.includes('.application-instance-meta'))
  assert.ok(css.includes('.application-instance-meta > .meta-image dd'))
  assert.ok(css.includes('.application-deployment-summary.is-static'))
  assert.ok(css.includes('.scale-dialog') && css.includes('.scale-panel'))
})
