import {runFilterModule} from './pipelineRunTestHarness.mjs'
import {readFileSync} from 'node:fs'
import {parse, compileScript} from '@vue/compiler-sfc'
import ts from 'typescript'
import * as vue from 'vue'
import * as uuid from 'uuid'

export function loadFrontend(path, modules = {}, globals = {}) {
  const source = readFileSync(new URL(path, import.meta.url), 'utf8')
  const script = path.endsWith('.vue') ? compileScript(parse(source).descriptor, {id:'acceptance-test'}).content : source
  const output = ts.transpileModule(script, {compilerOptions:{module:ts.ModuleKind.CommonJS,target:ts.ScriptTarget.ES2022,esModuleInterop:true}}).outputText
  const module = {exports:{}}
  new Function('require','module','exports',...Object.keys(globals),output)(name => modules[name] ?? (name === '@/utils/pagination' ? loadFrontend('../src/utils/pagination.ts',modules,globals)
    : name === '@/composables/usePageSizePreference' ? loadFrontend('../src/composables/usePageSizePreference.ts',{vue,'@/stores/auth':{useAuthStore:()=>({})},...modules},globals)
    : name === '@/utils/applicationProject' ? loadFrontend('../src/utils/applicationProject.ts') : name === '@/api/projectInfrastructureAuthorization' ? loadFrontend('../src/api/projectInfrastructureAuthorization.ts', modules, globals) : name === '@/composables/useApplicationOperationResources' ? loadFrontend('../src/composables/useApplicationOperationResources.ts', {...modules, vue: {...vue, ...modules.vue, inject:()=>undefined, provide(){}}}, globals) : name === 'uuid' ? uuid : name === '@/utils/deploymentCommandPreview' ? loadFrontend('../src/utils/deploymentCommandPreview.ts') : name === '@/utils/kubernetesPlanOverride' ? loadFrontend('../src/utils/kubernetesPlanOverride.ts') : name === '@/utils/kubernetesCommonOptions' ? loadFrontend('../src/utils/kubernetesCommonOptions.ts') : name === '@/utils/hostRuntime' ? loadFrontend('../src/utils/hostRuntime.ts') : name === '@/utils/deploymentHostAvailability' ? loadFrontend('../src/utils/deploymentHostAvailability.ts') : name === '@/utils/kubernetesDeployment' ? loadFrontend('../src/utils/kubernetesDeployment.ts') : name === '@/utils/projectOptions' ? loadFrontend('../src/utils/projectOptions.ts') : name === '@/utils/buildTarget' ? loadFrontend('../src/utils/buildTarget.ts') : name === '@/utils/pipelineRunFilters' ? runFilterModule : {}),module,module.exports,...Object.values(globals))
  return module.exports
}

export function componentHarness(path, {codes = [], superuser = false, query = {}, props = {}, api: customAPI = {}, modules = {}, globals = {}} = {}) {
  const requests=[], notifications=[], confirmations=[], replacements=[], locations=[], events=[]
  const user={id:'operator',department_id:'department-a',is_superuser:superuser,permissions:[...codes]}
  const auth={user,permissions:new Set(codes),canAny:required=>user.is_superuser||!required.length||required.some(code=>auth.permissions.has(code))}
  const route=vue.reactive({path:'/test',fullPath:'/test',query:{...query}})
  const dataFor = path => ({
    '/users':{users:[]},'/roles':{roles:[]},'/departments':{departments:[]},'/permissions':{permissions:[]},
    '/deployment-plans/infrastructure-options':{hosts:[],environments:[],clusters:[],endpoints:[]},
    '/audit-logs':{audit_logs:[]},'/identity-providers':{providers:[]},'/projects':{projects:[]},
  })[path.split('?')[0]] || {}
  const client=Object.fromEntries(['get','post','put','patch','delete'].map(method=>[method,async(path,body,options)=>{
    requests.push({method,path,body:body===undefined?undefined:JSON.parse(JSON.stringify(body)),options})
    return customAPI[method] ? customAPI[method](path,body,options) : {data:dataFor(path)}
  }]))
  const scope=vue.effectScope()
  let state
  const component=loadFrontend(path,{
    vue:{...vue,onMounted(){},onBeforeUnmount(){},onUnmounted(){}},
    'vue-i18n':{useI18n:()=>({t:key=>key,locale:vue.ref('zh-CN')})},
    'vue-router':{useRoute:()=>route,useRouter:()=>({replace:value=>{replacements.push(value);return Promise.resolve()},push:value=>{replacements.push(value);return Promise.resolve()}})},
    'ant-design-vue':{Modal:{confirm:value=>confirmations.push(value),destroyAll:()=>confirmations.splice(0)},message:Object.fromEntries(['error','warning','success','info'].map(kind=>[kind,value=>notifications.push({kind,value})]))},
    '@/stores/auth':{useAuthStore:()=>auth},
    get '@/utils/memberPermissions'() {return loadFrontend('../src/utils/memberPermissions.ts')},
    get '@/utils/dockerDeployment'() {return loadFrontend('../src/utils/dockerDeployment.ts')},
    '@/api/client':{__esModule:true,default:client},
    '@/api/resources':{apiErrorMessage:error=>error?.message||'操作失败',isMutationAcknowledged:error=>error?.code==='EDO_MUTATION_ACKNOWLEDGED'},
    ...modules,
  },{
    location:{origin:'https://edo.example',assign:path=>locations.push(path)},
    window:{dispatchEvent(){},setInterval(){return 1},clearInterval(){},location:{assign:path=>locations.push(path)}},
    ...globals,
  }).default
  scope.run(()=>{state=component.setup(props, {expose(){},emit:(name,...args)=>events.push({name,args})})})
  return {state,auth,route,requests,notifications,confirmations,replacements,locations,events,stop:()=>scope.stop()}
}

export function resourcePaginationModules() {
  return {
    '@/components/EdoPagination.vue': { __esModule: true, default: { render: () => null } },
    '@/utils/pagination': loadFrontend('../src/utils/pagination.ts'),
    '@/composables/usePageSizePreference': loadFrontend('../src/composables/usePageSizePreference.ts', { vue, '@/stores/auth': { useAuthStore: () => ({}) } }),
  }
}
