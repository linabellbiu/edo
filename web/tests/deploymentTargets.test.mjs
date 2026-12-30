import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { compileScript, parse } from '@vue/compiler-sfc'
import ts from 'typescript'
import * as vue from 'vue'
import * as yaml from 'yaml'
import { loadFrontend } from './acceptanceHarness.mjs'

const source = readFileSync(new URL('../src/views/DeploymentPlanView.vue', import.meta.url), 'utf8')
const { outputText } = ts.transpileModule(compileScript(parse(source).descriptor, { id: 'deployment-target-test' }).content, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022, esModuleInterop: true },
})
const cluster = { id: 'standalone-cluster', name: '独立验收集群', is_active: true }
const target = { id: 'target', platform: 'kubernetes', environment_id: 'env', runtime_id: cluster.id, namespace: 'acceptance', workload_name: 'api', container_name: 'api', rollout_timeout: 600 }
const plan = { id: 'plan', name: 'K8s 验收部署', kind: 'kubernetes', deployment_target_id: target.id, deployment_target: target, timeout_seconds: 600 }

function harness(t, denied = [], props = {}, query = {}, operationResources) {
  const requests = [], errors = [],events=[],replacements=[],infrastructureReads=[]
  const route=vue.reactive({query:{...query}})
  props=vue.reactive(props)
  const permissions = (props.inline?['workflow.read','workflow.update','cluster.read','deployment.read']:['deployment_plan.read', 'deployment_plan.create', 'deployment_plan.update', 'cluster.read', 'cluster.execute', 'deployment.read']).filter(permission => !denied.includes(permission))
  const auth = vue.reactive({ loaded: true, user: { id: 'test-user', department_id: 'test-department', project_id: 'test-project', permissions }, canAny: codes => codes.some(code => auth.user.permissions.includes(code)) })
  let state
  const modules = {
    '@/composables/useApplicationOperationResources': loadFrontend('../src/composables/useApplicationOperationResources.ts', {vue:{...vue,inject:()=>operationResources}}),
 '@/utils/kubernetesDeployment': loadFrontend('../src/utils/kubernetesDeployment.ts'),
    vue: { ...vue, onMounted() {}, onBeforeUnmount() {} },
    'vue-i18n': { useI18n: () => ({ t: key => key, locale: vue.ref('zh-CN') }) },
    'vue-router': { useRoute: () => route, useRouter: () => ({ resolve: () => ({ href: '/resource' }), async replace(value){replacements.push(value);route.query={...value.query}} }) },
    'ant-design-vue': { message: { error: value => errors.push(value), success() {} } },
    '@/utils/kubernetesYaml': loadFrontend('../src/utils/kubernetesYaml.ts', {yaml}),
    '@/utils/deploymentExecution': loadFrontend('../src/utils/deploymentExecution.ts'),
    '@/utils/dockerDeployment': loadFrontend('../src/utils/dockerDeployment.ts'),
    '@/utils/deploymentHostAvailability': loadFrontend('../src/utils/deploymentHostAvailability.ts'),
    '@/stores/auth': { useAuthStore: () => auth },
    '@/utils/resourceList': loadFrontend('../src/utils/resourceList.ts', { vue, '@/stores/auth': { useAuthStore: () => auth } }),
    '@/utils/pagination': loadFrontend('../src/utils/pagination.ts'),
    '@/api/resources': { apiErrorMessage: () => '请求失败' },
    '@/api/infrastructure': { environmentIDsOf: host => host.environment_ids || [] },
    '@/api/client': { __esModule: true, default: {
      get: async path => {
        if(path==='/deployment-plans/infrastructure-options'){
          infrastructureReads.push(path)
          return {data:{hosts:state.projectHosts.value,environments:state.projectEnvironments.value,clusters:state.projectClusters.value,endpoints:state.projectDocker.value}}
        }
        assert.equal(path,'/deployment-plans')
        if(props.inline)requests.push({method:'GET',path})
        return {data:{deployment_plans:state.plans.value}}
      },
      post: async (path, body) => {
        requests.push({ method: 'POST', path, body })
        if (path !== '/deployment-plans') return { data: {} }
        const saved = { ...body, id: 'plan' }
        if (body.deployment_target) Object.assign(saved, { deployment_target_id: 'target', deployment_target: { ...body.deployment_target, id: 'target' } })
        if (saved.deployment_target?.environment_id === '') delete saved.deployment_target.environment_id
        state.plans.value = [saved]
        return { data: { deployment_plan: saved } }
      },
      put: async (path, body) => {
        requests.push({ method: 'PUT', path, body })
        const saved = { ...body, id: 'plan', deployment_target_id: 'target', deployment_target: { ...body.deployment_target, id: 'target' } }
        if (saved.deployment_target.environment_id === '') delete saved.deployment_target.environment_id
        if (saved.deployment_target.platform === 'kubernetes') delete saved.deployment_target.host_id
        state.plans.value = [saved]
        return { data: { deployment_plan: saved } }
      },
    } },
  }
  const storage = { getItem: key => key === 'edo.project' ? 'test-project' : null }
  modules['@/api/projectInfrastructureAuthorization'] = loadFrontend('../src/api/projectInfrastructureAuthorization.ts', modules, { localStorage: storage })
  const module = { exports: {} }
  new Function('require', 'module', 'exports', 'localStorage', 'window', outputText)(name => modules[name] || {}, module, module.exports,
    storage, { addEventListener() {}, removeEventListener() {} })
  const scope = vue.effectScope()
  t.after(() => scope.stop())
  state = scope.run(() => module.exports.default.setup(props, { expose() {},emit:(name,value)=>events.push({name,value}) }))
  state.projectEnvironments.value = [{ id: 'env', name: '测试环境', is_active: true }, { id: 'other-env', name: '另一环境', is_active: true }]
  state.projectClusters.value = [{ ...cluster }]
  return { state, requests, errors,props,events,permissions,auth,route,replacements,infrastructureReads }
}

const settle=async()=>{await vue.nextTick();await new Promise(resolve=>setImmediate(resolve));await vue.nextTick()}
test('共享应用内联部署只回显精确引用，目录挂起不阻塞打开且不会读取目标项目设施或检查连接',async t=>{
 const host={id:'owner-host',name:'原部署主机',mode:'ssh',is_active:true,environment_ids:['owner-env'],capabilities:[{kind:'docker',status:'ready',runtime_id:'owner-docker'}]}
 const snapshot=vue.ref(),resources={loading:vue.ref(true),error:vue.ref(''),restricts:id=>id==='shared-app',rows:(key,id)=>id==='shared-app'?(snapshot.value?.[key]||[]):[],reload:async()=>{}}
 const inlineValue={name:'共享应用部署',kind:'docker',timeout_seconds:600,execution_config:{deployment_registry_id:'owner-registry'},deployment_target:{platform:'docker',environment_id:'owner-env',host_id:'owner-host',runtime_id:'owner-docker'}}
 const h=harness(t,[],{inline:true,inlineOpen:false,applicationID:'shared-app',inlineValue},{},resources)
 h.auth.user.permissions.push('cluster.execute')
 h.state.projectHosts.value=[{...host,id:'target-unrelated-host'}];h.state.projectDocker.value=[{id:'target-unrelated-docker',name:'目标项目运行时',is_active:true}]
 h.props.inlineOpen=true;await settle()
 assert.equal(h.state.formOpen.value,true);assert.equal(h.state.form.runtime_id,'owner-docker');assert.equal(h.state.targetOptionsPending.value,true)
 assert.deepEqual(h.state.hosts.value,[]);assert.deepEqual(h.requests,[]);assert.deepEqual(h.infrastructureReads,[])
 snapshot.value={hosts:[host],environments:[{id:'owner-env',name:'原环境',is_active:true,hosts:[host]}],docker_endpoints:[{id:'owner-docker',name:'原 Docker 运行时',is_active:true}],clusters:[]};resources.loading.value=false;await settle()
 assert.deepEqual(h.state.hosts.value.map(item=>item.id),['owner-host']);assert.deepEqual(h.state.docker.value.map(item=>item.id),['owner-docker']);assert.equal(h.state.executionTargetError.value,'')
 assert.equal(h.state.canTestInfrastructure.value,false);await h.state.testConnection();assert.deepEqual(h.requests,[])
 h.state.form.timeout_seconds=720;await h.state.save()
 const saved=h.events.find(event=>event.name==='save-inline')?.value
 assert.equal(saved.timeout_seconds,720);assert.equal(saved.deployment_target.host_id,'owner-host');assert.equal(saved.deployment_target.runtime_id,'owner-docker')
 assert.deepEqual(h.errors,[]);assert.deepEqual(h.requests,[]);assert.deepEqual(h.infrastructureReads,[])
})

test('修改链接在数据加载后精确打开指定方案，只消费编辑参数且不执行写入',async t=>{
 const h=harness(t,[],{}, {plan:'chosen',edit:'1',keep:'value'})
 h.state.plans.value=[plan,{...plan,id:'chosen',name:'准确方案',timeout_seconds:900}]
 await h.state.refresh();await settle()
 assert.equal(h.state.formOpen.value,true);assert.equal(h.state.editingID.value,'chosen')
 assert.equal(h.state.form.name,'准确方案');assert.equal(h.state.form.timeout_seconds,900)
 assert.deepEqual({...h.route.query},{plan:'chosen',keep:'value'})
 assert.equal(h.replacements.length,1);assert.deepEqual(h.requests,[])
 h.state.formOpen.value=false;await h.state.refresh();await settle()
 assert.equal(h.state.formOpen.value,false)
})

test('只定位链接不打开编辑；无权限、无目标和范围变化不打开其他方案',async t=>{
 for(const options of [{query:{plan:'plan'}},{query:{plan:'missing',edit:'1'}},{denied:['deployment_plan.update'],query:{plan:'plan',edit:'1'}},{denied:['deployment_plan.read'],query:{plan:'plan',edit:'1'}}]){
  const h=harness(t,options.denied||[],{},options.query)
  h.state.plans.value=[plan];await h.state.refresh();await settle()
  assert.equal(h.state.formOpen.value,false);assert.equal(h.state.editingID.value,'');assert.deepEqual(h.requests,[])
 }
 const changed=harness(t,[],{}, {plan:'plan',edit:'1'})
 changed.auth.user.project_id='other-project';changed.state.plans.value=[plan]
 await changed.state.refresh();await settle();assert.equal(changed.state.formOpen.value,false)
})

test('流水线内创建方案只提交给流水线，不读取或写入方案库，也不要求方案库创建权限',async t=>{
 const h=harness(t,[],{inline:true,inlineOpen:false,inlineKinds:['docker','compose']})
 h.state.projectHosts.value=[{id:'docker-host',name:'测试主机',mode:'ssh',is_active:true,environment_ids:['env'],capabilities:[{kind:'docker',status:'ready',runtime_id:'docker-runtime'}]}]
 h.state.projectDocker.value=[{id:'docker-runtime',host_id:'docker-host',is_active:true}]
 h.props.inlineOpen=true;await settle()
 assert.deepEqual(h.infrastructureReads,['/deployment-plans/infrastructure-options'])
 assert.equal(h.state.targetOptionsPending.value,false)
 assert.equal(h.state.formOpen.value,true);assert.equal(h.state.form.reusable,false)
 h.state.changeEnvironment('env');h.state.form.name='当前流水线方案'
 h.state.form.execution_config={...h.state.form.execution_config,deployment_registry_id:'saved-registry'}
 await h.state.save()
 assert.deepEqual(h.errors,[]);assert.equal(h.requests.filter(r=>r.path==='/deployment-plans').length,0)
 const saved=h.events.find(event=>event.name==='save-inline')?.value
 assert.equal(saved.name,'当前流水线方案');assert.equal(saved.deployment_target.environment_id,'env');assert.equal(saved.kind,'docker')
 assert.ok(h.events.some(event=>event.name==='update:inlineOpen'&&event.value===false))
})

test('独立集群无关联主机时，编辑显示实际名称及 K8s 方式，修改超时可保存且不发送虚构主机', async t => {
  const { state, requests, errors } = harness(t)
  state.edit(plan)
  assert.equal(state.form.kind, 'kubernetes')
  assert.equal(state.form.runtime_id, cluster.id)
  assert.equal(state.form.host_id, '')
  assert.deepEqual(state.availableKindOptions.value.map(option => option.value), ['kubernetes'])
  assert.equal(state.kubernetesRuntimeOptions.value[0].label, cluster.name)
  assert.equal(state.executionTargetError.value, '')
  assert.equal(state.validate(), '')
  state.form.timeout_seconds = 1200
  await state.save()
  const saved = requests.find(request => request.method === 'PUT')
  assert.equal(saved.path, '/deployment-plans/plan')
  assert.equal(saved.body.timeout_seconds, 1200)
  assert.equal(saved.body.deployment_target.rollout_timeout, 1200)
  assert.equal(saved.body.deployment_target.runtime_id, cluster.id)
  assert.equal(saved.body.deployment_target.host_id, '')
  assert.equal(saved.body.deployment_target.namespace, 'acceptance')
  assert.equal(state.formOpen.value, false)
  assert.deepEqual(errors, [])
})

test('创建固定 K8s 方案及切换环境不依赖环境主机，也不丢失独立集群', t => {
  const { state } = harness(t)
  state.create()
  state.form.reusable = false
  state.changeEnvironment('env')
  assert.equal(state.form.kind, 'kubernetes')
  state.changeKubernetesRuntime(cluster.id)
  Object.assign(state.form, { name: '新 K8s 方案', namespace: 'test', workload_name: 'web', container_name: 'web' })
  assert.equal(state.form.execution_config.deployment_registry_id,undefined)
  assert.deepEqual(state.form.execution_config.deployment_inputs,[])
  assert.equal(state.validate(), '')
  state.changeEnvironment('other-env')
  assert.equal(state.form.runtime_id, cluster.id)
  assert.equal(state.form.host_id, '')
  assert.equal(state.validate(), '')
})

test('K8s 连接检查直接使用所选集群；旧主机关联与多个环境主机均不产生歧义', async t => {
  const { state, requests, errors } = harness(t)
  state.projectHosts.value = ['first', 'second'].map(id => ({ id, is_active: true, environment_ids: ['env'], capabilities: [] }))
  state.edit({ ...plan, deployment_target: { ...target, host_id: 'old-host' } })
  assert.equal(state.form.host_id, '')
  assert.equal(state.executionTargetError.value, '')
  await state.testConnection()
  assert.deepEqual(requests, [{ method: 'POST', path: `/kubernetes/clusters/${cluster.id}/ping`, body: undefined }])
  assert.deepEqual(errors, [])
})

test('停用或不可读集群仍明确阻止保存和检查，不把 UUID 当成有效名称', async t => {
  const disabled = harness(t)
  disabled.state.projectClusters.value = [{ ...cluster, is_active: false }]
  disabled.state.edit(plan)
  const option = disabled.state.kubernetesRuntimeOptions.value.find(item => item.value === cluster.id)
  assert.equal(option.label, cluster.name)
  assert.equal(option.disabled, true)
  assert.equal(disabled.state.executionTargetError.value, 'deploymentTarget.clusterUnavailable')
  assert.ok(disabled.state.validate())
  await disabled.state.testConnection()
  assert.deepEqual(disabled.requests, [])
  const denied = harness(t, ['cluster.read'])
  denied.state.edit(plan)
  assert.equal(denied.state.executionTargetError.value, 'deploymentTarget.clusterPermission')
  await denied.state.testConnection()
  assert.deepEqual(denied.requests, [])
})

test('未指定主机的旧 Docker、Compose 和脚本配置继续唯一解析已就绪主机', t => {
  const { state } = harness(t)
  state.projectDocker.value = [{ id: 'docker-first', is_active: true }, { id: 'docker-second', is_active: true }]
  state.projectHosts.value = ['first', 'second'].map(id => ({
    id, is_active: true, mode: 'ssh', environment_ids: ['env'],
    capabilities: [{ kind: 'docker', status: 'ready', runtime_id: `docker-${id}` }, { kind: 'ssh', status: 'ready' }],
  }))
  state.form.reusable = false
  state.form.environment_id = 'env'
  for (const kind of ['docker', 'compose', 'script']) {
    state.form.kind = kind
    state.reconcileExecutionTarget()
    assert.equal(state.form.host_id, '')
    assert.match(state.executionTargetError.value, /多台/)
  }
  state.projectHosts.value = state.hosts.value.slice(0, 1)
  state.form.kind = 'docker'
  state.reconcileExecutionTarget()
  assert.equal(state.form.host_id, 'first')
  assert.equal(state.form.runtime_id, 'docker-first')
  assert.equal(state.executionTargetError.value, '')
})

function dockerHostHarness(t) {
  const result = harness(t)
  result.state.projectHosts.value = [{
    id: 'docker-host', name: '测试主机', mode: 'ssh', is_active: true, environment_ids: ['env'],
    capabilities: [{ kind: 'docker', status: 'ready', runtime_id: 'docker-runtime' }, { kind: 'ssh', status: 'ready' }],
  }]
  result.state.projectDocker.value = [{ id: 'docker-runtime', host_id: 'docker-host', is_active: true }]
  return result
}

function composePlan(workloadName = '') {
  return {
    id: 'plan', name: 'Compose 测试方案', kind: 'compose', service_name: 'app',
    compose_yaml: 'services:\n  app:\n    restart: no\n', timeout_seconds: 120,
    deployment_target_id: 'target', deployment_target: {
      id: 'target', platform: 'docker', environment_id: 'env', host_id: 'docker-host',
      runtime_id: 'docker-runtime', workload_name: workloadName, rollout_timeout: 120,
    },
  }
}

test('新建 Docker Compose 只有通用入口，原单镜像方案保留身份且显示同一名称', t => {
  const {state}=harness(t)
  assert.deepEqual(state.kindOptions.filter(option=>option.value.startsWith('compose')).map(option=>[option.value,option.label]),[['compose_stack','Docker Compose']])
  state.edit(composePlan())
  state.form.reusable=true
  const choices=state.availableKindOptions.value.filter(option=>option.value.startsWith('compose'))
  assert.deepEqual(choices.map(option=>[option.value,option.label]),[['compose','Docker Compose']])
  assert.equal(state.form.kind,'compose')
  assert.equal(state.editingID.value,'plan')
})

test('Compose 编辑仅改 YAML 保存不把服务名写入容器名，也不继承旧误填值', async t => {
  for (const previousName of ['', 'old-container']) {
    const { state, requests, errors } = dockerHostHarness(t)
    state.edit(composePlan(previousName))
    state.form.compose_yaml += '# 仅修改测试配置\n'
    state.form.execution_config={...state.form.execution_config,deployment_registry_id:'saved-registry'}
    await state.save()
    const saved = requests.find(x => x.method === 'PUT')
    assert.ok(saved)
    assert.equal(saved.body.deployment_target.workload_name, '')
    assert.equal(saved.body.service_name, 'app')
    assert.equal(saved.body.deployment_target.host_id, 'docker-host')
    assert.equal(saved.body.deployment_target.runtime_id, 'docker-runtime')
    assert.equal(saved.body.deployment_target.environment_id, 'env')
    assert.equal(saved.body.compose_yaml, composePlan().compose_yaml + '# 仅修改测试配置\n')
    assert.deepEqual(errors, [])
  }
})

test('Compose 服务改名只写独立服务字段，目标容器名称保持空', async t => {
  const { state, requests, errors } = dockerHostHarness(t)
  state.edit(composePlan())
  state.form.service_name = 'api'
  state.form.compose_yaml = 'services:\n  api:\n    restart: no\n'
  state.form.execution_config={...state.form.execution_config,deployment_registry_id:'saved-registry'}
  await state.save()
  const saved = requests.find(x => x.method === 'PUT')
  assert.equal(saved.body.service_name, 'api')
  assert.equal(saved.body.deployment_target.workload_name, '')
  assert.deepEqual(errors, [])
})

test('Compose、Docker 和 K8s 草稿分别恢复服务名及目标名，不互相污染', t => {
  const { state } = dockerHostHarness(t)
  state.edit(composePlan())
  state.form.service_name = 'api'
  state.changeKind('docker')
  assert.equal(state.form.workload_name, '')
  assert.equal(state.form.service_name, '')
  state.form.workload_name = 'docker-app'
  state.changeKind('compose')
  assert.equal(state.form.service_name, 'api')
  assert.equal(state.form.workload_name, '')
  state.changeKind('kubernetes')
  assert.equal(state.form.workload_name, '')
  state.form.workload_name = 'kube-app'
  state.changeKind('compose')
  assert.equal(state.form.service_name, 'api')
  state.changeKind('docker')
  assert.equal(state.form.workload_name, 'docker-app')
  state.changeKind('kubernetes')
  assert.equal(state.form.workload_name, 'kube-app')
})

test('Docker 显式容器名称和留空自动命名的提交语义不变', async t => {
  for (const name of ['', 'docker-app']) {
    const { state, requests, errors } = dockerHostHarness(t)
    const dockerPlan = composePlan(name)
    dockerPlan.kind = 'docker'
    dockerPlan.service_name = name
    state.edit(dockerPlan)
    state.form.service_name = '不可混入Docker的Compose服务名'
    state.form.execution_config={...state.form.execution_config,deployment_registry_id:'saved-registry'}
    await state.save()
    const saved = requests.find(x => x.method === 'PUT')
    assert.equal(saved.body.deployment_target.workload_name, name)
    assert.equal(saved.body.service_name, name)
    assert.deepEqual(errors, [])
  }
})

test('脚本提交继续清空容器名称，不混入Compose服务字段', async t => {
  const { state, requests, errors } = dockerHostHarness(t)
  const scriptPlan = composePlan('ignored-container')
  scriptPlan.kind = 'script'
  scriptPlan.script = 'printf test\n'
  scriptPlan.deployment_target.platform = 'ssh'
  state.edit(scriptPlan)
  state.form.service_name = 'ignored-service'
  await state.save()
  const saved = requests.find(x => x.method === 'PUT')
  assert.equal(saved.body.deployment_target.workload_name, '')
  assert.equal(saved.body.service_name, '')
  assert.deepEqual(errors, [])
})

test('新建可复用Compose默认服务app且不生成部署目标', async t => {
  const { state, requests, errors } = dockerHostHarness(t)
  state.create()
  state.changeKind('compose')
  state.form.name = '可复用Compose'
  state.form.execution_config={...state.form.execution_config,deployment_registry_id:'saved-registry'}
  await state.save()
  const saved = requests.find(x => x.method === 'POST')
  assert.equal(saved.body.service_name, 'app')
  assert.equal(saved.body.deployment_target, undefined)
  assert.deepEqual(errors, [])
})

test('Compose 服务输入绑定独立服务字段，不再绑定单容器名称', () => {
  assert.ok(source.includes('<a-input v-model:value="form.service_name"'))
})

test('Docker 和两种 compose 方案保存前必须有显式仓库，上游显示值不能绕过校验',async t=>{
 for(const kind of ['docker','compose','compose_stack']){
  const {state,requests,errors}=dockerHostHarness(t)
  state.create();state.changeKind(kind);state.form.name='必须保存仓库'
  state.form.execution_config={}
  assert.equal(state.validate(),'请选择并保存镜像仓库')
  await state.save();assert.deepEqual(requests,[]);assert.deepEqual(errors,['请选择并保存镜像仓库'])
  state.form.execution_config={deployment_registry_id:'chosen-registry'}
  await state.save()
  assert.equal(requests.find(item=>item.method==='POST').body.execution_config.deployment_registry_id,'chosen-registry')
 }
})

test('未分组主机可以检查连接和保存，主机移组后不改变保存的 UUID',async t=>{
 const h=harness(t)
 const host={id:'ungrouped',name:'未分组执行主机',mode:'ssh',is_active:true,environment_ids:[],capabilities:[{kind:'ssh',status:'ready'}]}
 h.state.projectHosts.value=[host]
 h.state.create()
 Object.assign(h.state.form,{kind:'script',reusable:false,name:'未分组部署',script:'printf test',environment_id:'',host_ids:[host.id],host_id:host.id,timeout_seconds:600})
 h.state.reconcileExecutionTarget()
 assert.equal(h.state.validate(),'')
 await h.state.testConnection()
 assert.ok(h.requests.some(request=>request.path==='/hosts/ungrouped/ping?capability=ssh'))
 await h.state.save()
 const saved=h.requests.find(request=>request.path==='/deployment-plans')?.body
 assert.deepEqual(saved?.deployment_target.host_ids,[host.id])
 assert.equal(saved.deployment_target.environment_id,'')
 host.environment_ids=['other-env']
 h.state.edit(h.state.plans.value[0]);await settle()
 assert.deepEqual(h.infrastructureReads,['/deployment-plans/infrastructure-options'])
 assert.deepEqual(h.state.form.host_ids,[host.id])
 assert.equal(h.state.validate(),'')
})

test('Kubernetes新建无需主机组即可选择集群、检查连接并保存，保留完整目标身份',async t=>{
 const {state,requests,errors}=harness(t)
 state.edit({...plan,deployment_target:{...target,environment_id:''}})
 assert.equal(state.form.environment_id,'');assert.equal(state.form.runtime_id,cluster.id)
 assert.equal(state.validate(),'')
 await state.testConnection()
 assert.deepEqual(requests,[{method:'POST',path:`/kubernetes/clusters/${cluster.id}/ping`,body:undefined}])
 await state.save()
 const saved=requests.find(row=>row.method==='PUT')
 assert.equal(saved.body.deployment_target.environment_id,'')
 assert.equal(saved.body.deployment_target.runtime_id,cluster.id)
 assert.equal(saved.body.deployment_target.namespace,'acceptance')
 assert.equal(saved.body.deployment_target.host_id,'')
 assert.equal(saved.body.deployment_target.host_ids,undefined)
 assert.deepEqual(errors,[])
})

test('编辑部署方案保留原命名空间供核对，按当前授权限制提交并清除主机组残留',async t=>{
 const {state,requests}=harness(t)
 state.projectClusters.value=[{...cluster,all_namespaces:false,namespaces:['team']}]
 state.edit(plan)
 assert.equal(state.form.namespace,'acceptance')
 assert.match(state.validate(),/授权/)
 await state.save()
 assert.equal(requests.length,0)
 state.form.namespace='team'
 await state.save()
 const saved=requests.find(request=>request.method==='PUT')
 assert.equal(saved.body.deployment_target.namespace,'team')
 assert.equal(saved.body.deployment_target.environment_id,'')
})

test('快速发布保存的单台 Docker 主机没有主机组时，重开、检查与保存仍指向该主机', async t => {
  const {state, requests, errors} = dockerHostHarness(t)
  const host = state.projectHosts.value[0]
  host.environment_ids = []
  state.projectHosts.value.push({...host, id:'other-host', capabilities:[{kind:'docker',status:'ready',runtime_id:'other-docker'}]})
  state.projectDocker.value.push({id:'other-docker',host_id:'other-host',is_active:true})
  const saved = composePlan()
  saved.kind = 'docker'
  saved.deployment_target.environment_id = ''
  saved.execution_config = {deployment_registry_id:'saved-registry'}
  state.edit(saved)
  assert.equal(state.executionTargetError.value, '')
  assert.equal(state.form.host_id, host.id)
  assert.equal(state.form.runtime_id, 'docker-runtime')
  await state.testConnection()
  await state.save()
  assert.deepEqual(errors, [])
  const result = requests.find(x=>x.method==='PUT').body.deployment_target
  assert.equal(result.environment_id, '')
  assert.equal(result.host_id, host.id)
  assert.equal(result.runtime_id, 'docker-runtime')
  assert.equal(result.host_ids, undefined)
  const response = state.plans.value[0]
  assert.equal(Object.hasOwn(response.deployment_target, 'environment_id'), false)
  state.edit(response)
  assert.equal(state.savedTargetMatchesForm(response), true)
  const changed = patch => ({...response, deployment_target:{...response.deployment_target, ...patch}})
  assert.equal(state.savedTargetMatchesForm(changed({environment_id:'other-env'})), false)
  assert.equal(state.savedTargetMatchesForm(changed({host_id:'other-host'})), false)
  assert.equal(state.savedTargetMatchesForm(changed({runtime_id:'other-docker'})), false)
})

test('已保存的单台主机移组后不能改选组里另一台，失效后禁止保存', async t => {
  const {state, requests} = dockerHostHarness(t)
  const host = state.projectHosts.value[0]
  host.environment_ids = ['new-group']
  state.projectHosts.value.push({...host, id:'remaining',environment_ids:['env'],capabilities:[{kind:'docker',status:'ready',runtime_id:'dock2'}]})
  state.projectDocker.value.push({id:'dock2',host_id:'remaining',is_active:true})
  state.edit(composePlan())
  assert.equal(state.form.host_id, host.id)
  assert.equal(state.form.runtime_id,'docker-runtime')
  host.is_active = false
  state.reconcileExecutionTarget()
  assert.match(state.executionTargetError.value, /原执行主机不可用/)
  await state.testConnection()
  await state.save()
  assert.deepEqual(requests, [])
})
