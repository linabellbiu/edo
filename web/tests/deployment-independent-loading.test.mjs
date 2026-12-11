import assert from 'node:assert/strict'
import { test } from 'node:test'
import * as vue from 'vue'
import { componentHarness, loadFrontend } from './acceptanceHarness.mjs'

const deferred=()=>{let resolve,reject;const promise=new Promise((yes,no)=>{resolve=yes;reject=no});return {promise,resolve,reject}}
const settle=()=>new Promise(resolve=>setImmediate(resolve))
const plan={id:'plan-a',name:'部署方案',kind:'docker',timeout_seconds:600,is_active:true,deployment_target_id:'target-a',deployment_target:{id:'target-a',environment_id:'group-a',host_id:'host-a',runtime_id:'docker-a'}}
const permissions=['deployment_plan.read','deployment_plan.update','workflow.read','workflow.update','cluster.read','deployment.read']
const candidates=hosts=>({hosts,environments:[{id:'group-a',is_active:true}],endpoints:[{id:'docker-a',is_active:true}],clusters:[]})
function harness(t,{readCandidates=()=>Promise.resolve(candidates([])),props={}}={}){
 const storage={project:'project-a'},auth=vue.reactive({loaded:true,authorizationReady:true,user:{id:'user-a',project_id:'project-a',permissions},canAny:keys=>keys.some(key=>permissions.includes(key))})
 const signals=[],reads=[],localStorage={getItem:()=>storage.project}
 const get=async(path,options)=>{
  reads.push({path,project:options?.headers?.['X-EDO-Project-ID']})
  if(path==='/deployment-plans/infrastructure-options')return {data:await readCandidates(options)}
  assert.equal(path,'/deployment-plans')
  return {data:{deployment_plans:[plan]}}
 }
 const infrastructure=loadFrontend('../src/api/projectInfrastructureAuthorization.ts',{'@/api/client':{__esModule:true,default:{get}}},{localStorage})
 const h=componentHarness('../src/views/DeploymentPlanView.vue',{props:vue.reactive(props),codes:permissions,api:{get},modules:{'@/stores/auth':{useAuthStore:()=>auth},'@/api/infrastructure':{environmentIDsOf:host=>host.environment_ids||[]},'@/api/projectInfrastructureAuthorization':{deploymentInfrastructureOptions:signal=>{signals.push(signal);return infrastructure.deploymentInfrastructureOptions(signal)}},'@/utils/resourceList':loadFrontend('../src/utils/resourceList.ts',{vue,'vue-i18n':{useI18n:()=>({t:key=>key})}})},globals:{localStorage,window:{addEventListener(){},removeEventListener(){}}}})
 t.after(()=>{h.state.cancelResourceReads();h.stop();assert.deepEqual(h.requests.filter(request=>request.method!=='get'),[])})
 return {...h,auth,storage,signals,reads}
}

test('部署方案列表不等待候选目录，编辑保留已有目标，失败可单独重试',async t=>{
 const pending=deferred();let retry=false
 const h=harness(t,{readCandidates:()=>retry?Promise.resolve(candidates([{id:'host-a',is_active:true,environment_ids:['group-a'],capabilities:[{kind:'docker',status:'ready',runtime_id:'docker-a'}]}])):pending.promise})
 await h.state.refresh()
 assert.equal(h.state.loading.value,false)
 assert.equal(h.state.plans.value[0].id,'plan-a')
 assert.equal(h.state.resourcePending.value.hosts,true)
 assert.equal(h.reads.filter(read=>read.path==='/deployment-plans/infrastructure-options').length,1,'各候选目录共用一次读取')
 h.state.edit(plan)
 assert.equal(h.state.form.host_id,'host-a');assert.equal(h.state.form.runtime_id,'docker-a')
 assert.equal(h.state.targetOptionsPending.value,true)
 pending.reject(new Error('候选目录读取失败'));await settle()
 assert.equal(h.state.resourceErrors.value.hosts,'候选目录读取失败')
 assert.equal(h.state.form.runtime_id,'docker-a')
 assert.match(h.state.validate(),/执行目标读取失败/)
 retry=true;await h.state.readPlanResource('hosts')
 assert.equal(h.state.resourceErrors.value.hosts,undefined)
 assert.equal(h.state.targetOptionsFailed.value,true,'重读主机不清除其他目录的真实失败')
 await Promise.all(['environments','docker'].map(key=>h.state.readPlanResource(key)))
 assert.equal(h.state.targetOptionsFailed.value,false)
 assert.equal(h.state.form.runtime_id,'docker-a')
 assert.equal(h.state.plans.value[0].id,'plan-a')
 assert.equal(h.reads.filter(read=>read.path==='/deployment-plans').length,1,'候选重试不重新加载方案列表')
})

test('流水线内联部署编辑立即显示，辅助候选请求不阻塞表单且不清空保存的目标',async t=>{
 const pending=deferred()
 const h=harness(t,{props:{inline:true,inlineOpen:true,inlineValue:{...plan,deployment_target:plan.deployment_target}},readCandidates:()=>pending.promise})
 await settle()
 assert.equal(h.state.formOpen.value,true)
 assert.equal(h.state.form.name,'部署方案')
 assert.equal(h.state.form.runtime_id,'docker-a')
 assert.equal(h.state.resourcePending.value.hosts,true)
 assert.deepEqual(h.reads,[{path:'/deployment-plans/infrastructure-options',project:'project-a'}])
 pending.resolve(candidates([]));await settle()
 assert.equal(h.state.form.runtime_id,'docker-a','选项到达也不自动替换原关联')
})

for(const outcome of ['success','failure'])test(`切换项目中止旧候选请求，迟到${outcome}不会污染新项目`,async t=>{
 const old=deferred(),fresh=deferred()
 const h=harness(t,{readCandidates:options=>options.headers['X-EDO-Project-ID']==='project-a'?old.promise:fresh.promise})
 await h.state.refresh()
 const oldSignals=[...h.signals]
 h.storage.project='project-b';h.state.syncProject();h.auth.user.project_id='project-b';await settle()
 assert.equal(oldSignals.length,4)
 assert.ok(oldSignals.every(signal=>signal.aborted))
 assert.deepEqual(h.reads.filter(read=>read.path==='/deployment-plans/infrastructure-options').map(read=>read.project),['project-a','project-b'])
 fresh.resolve(candidates([{id:'new-host',is_active:true,capabilities:[]}]));await settle()
 if(outcome==='success')old.resolve(candidates([{id:'old-host',is_active:true,capabilities:[]}]))
 else old.reject(new Error('旧项目目录读取失败'))
 await settle()
 assert.deepEqual(h.state.hosts.value.map(host=>host.id),['new-host'])
 assert.deepEqual(h.state.resourceErrors.value,{})
})
