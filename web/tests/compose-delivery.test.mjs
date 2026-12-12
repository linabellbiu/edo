import assert from 'node:assert/strict'
import {test} from 'node:test'
import * as vue from 'vue'
import * as yaml from 'yaml'
import {loadFrontend} from './acceptanceHarness.mjs'

const yamlModule=loadFrontend('../src/utils/kubernetesYaml.ts', {yaml})
const forms=loadFrontend('../src/utils/composeDelivery.ts', {'@/utils/kubernetesYaml':yamlModule,'@/utils/variableReference':loadFrontend('../src/utils/variableReference.ts')})
const settle=async()=>{await vue.nextTick();await new Promise(resolve=>setImmediate(resolve))}

function harness(post,registryPermissions=[]){
 const requests=[],events=[],notifications=[],unmounts=[]
 const storage={project:'project-a'}
 const auth=vue.reactive({user:{id:'operator',project_id:'project-a',permissions:['workflow.create','deployment_plan.create',...registryPermissions]},canAny(codes){return codes.some(code=>this.user.permissions.includes(code))}})
 const client={get:async(path,options)=>({data:{deployment_plans:[],workflow_templates:[],build_plans:[{id:'image-build',kind:'dockerfile',is_active:true,image_registry_id:'registry-a'}],image_registries:[{id:'registry-a',project_id:'project-a',name:'发布仓库',is_active:true}],applications:[],clusters:[],hosts:[],environments:[],endpoints:[]}}),post:async(path,body,options)=>{requests.push({path,body:JSON.parse(JSON.stringify(body)),options});return post?post():{data:{workflow:{id:'created'}}}}}
 const props=vue.reactive({open:true,applicationId:'application-a'})
 const component=loadFrontend('../src/components/DeliveryWorkflowDrawer.vue',{
  vue:{...vue,onMounted(){},onBeforeUnmount:fn=>unmounts.push(fn)},'vue-i18n':{useI18n:()=>({t:key=>key})},
  'ant-design-vue':{message:{error:value=>notifications.push(value),success:value=>notifications.push(value)}},
  '@/api/client':{__esModule:true,default:client},'@/api/resources':{apiErrorMessage:()=> '配置失败'},
  '@/api/delivery':{deliveryKinds:['docker','compose','kubernetes','script'],getDeliveryDefaults:async()=>[],oneDeliveryTask:()=>true},
  '@/api/infrastructure':loadFrontend('../src/api/infrastructure.ts'),
  '@/utils/composeDelivery':forms,'@/stores/auth':{useAuthStore:()=>auth},
 },{localStorage:{getItem:()=>storage.project},window:new EventTarget()}).default
 const scope=vue.effectScope();const state=scope.run(()=>component.setup(props,{expose(){},emit:(...args)=>events.push(args)}))
 return {state,requests,events,notifications,auth,storage,props,stop(){unmounts.forEach(fn=>fn());scope.stop()}}
}

function fill(state){
 Object.assign(state.form,{kind:'compose_existing',application:'application-a',environment:'env-a',host:'host-a',directory:'/srv/team-a',name:'团队发布'})
 Object.assign(state.composeForm.value,{compose_yaml:'name: another-stack\nservices:\n  web:\n    image: registry.example.com/engine:${EDO_IMAGE_TAG}\n  jobs:\n    image: registry.example.com/engine:${EDO_IMAGE_TAG}\n',services:[{service:'web',build_plan_id:'build-one',image_name:'engine'},{service:'jobs',build_plan_id:'build-one',image_name:'engine'}]})
 state.composeFields.value={validate:()=>Object.keys(forms.composeDeliveryErrors(state.composeForm.value)).length===0}
}

function serviceFields(){
 const model=vue.ref(forms.newComposeDeliveryForm())
 const component=loadFrontend('../src/components/ComposeDeliveryFields.vue',{
  vue:{...vue,useModel:()=>model},'@/utils/composeDelivery':forms,'@/utils/kubernetesYaml':yamlModule,
 }).default
 const props=vue.reactive({builds:[],disabled:false})
 return {model:model.value,props,state:component.setup(props,{expose(){}})}
}

test('读取服务列表时变量、YAML 或匹配出错就地说明，保留已配置服务和构建方案',()=>{
 const {state,model}=serviceFields()
 const original=model.services
 original[0].build_plan_id='chosen'
 original[0].image_name='team/app'
 const saved=model.compose_yaml
 for(const [variable,yamlText,field,expected] of [
  ['v1.0',saved,'tag_variable',/变量/],
  ['${CUSTOM_TAG}',saved,'compose_yaml',/没有服务.*CUSTOM_TAG/],
  ['${EDO_IMAGE_TAG}','services: [','compose_yaml',/YAML 无效/],
  ['${EDO_IMAGE_TAG}','name: empty','compose_yaml',/services/],
  ['${EDO_IMAGE_TAG}',saved+'    build: .\n','compose_yaml',/build/],
  ['${EDO_IMAGE_TAG}','services:\n  api:\n    image: example/api:stable\n','compose_yaml',/没有服务/],
 ]){
  model.tag_variable=variable;model.compose_yaml=yamlText
  state.readServices()
  assert.equal(model.services,original)
  assert.match(state.error(field),expected)
  assert.equal(state.submitted.value,false)
 }
 model.compose_yaml=saved+'  worker:\n    image: example:5000/team/worker:${EDO_IMAGE_TAG}\n  redis:\n    image: redis:7\n'
 state.readServices()
 assert.equal(state.yamlError.value,undefined)
 assert.deepEqual(model.services,[
  {service:'app',build_plan_id:'chosen',image_name:'team/app'},
  {service:'worker',build_plan_id:'',image_name:'worker'},
 ])
 assert.equal(state.validate(),false)
 assert.ok(state.error('build_1'))
})

test('读取服务不静默截断超过 32 项的匹配，也不影响手工指定的合法子集',()=>{
 const {state,model}=serviceFields()
 const original=model.services
 original[0].build_plan_id='chosen'
 model.compose_yaml+=Array.from({length:32},(_,i)=>'  service'+i+':\n    image: example/web:${EDO_IMAGE_TAG}\n').join('')
 state.readServices()
 assert.equal(model.services,original)
 assert.match(state.yamlError.value,/32/)
 assert.equal(state.validate(),true)
})

test('新建 Compose 不默认接管或使用 sudo，显式选择在同一主机保留，切换主机后需重新选择',async t=>{
 const h=harness();t.after(h.stop);await h.state.load()
 const s=h.state
 s.hosts.value=[{id:'host-a',use_sudo:true},{id:'host-b',use_sudo:true}]
 fill(s);await settle()
 const draft=s.composeForm.value
 assert.equal(draft.use_sudo,false)
 assert.equal(draft.adopt_existing,false)
 draft.use_sudo=true;draft.adopt_existing=true
 s.form.host='host-a';await settle()
 assert.equal(draft.use_sudo,true)
 assert.equal(draft.adopt_existing,true)
 s.form.host='host-b';await settle()
 assert.equal(draft.use_sudo,false)
 assert.equal(draft.adopt_existing,false)
 await s.create()
 assert.equal(h.requests[0].body.use_sudo,false)
 assert.equal(h.requests[0].body.adopt_existing,false)
})

test('Compose 页面保存内联正文、Tag 和服务映射，不要求额外汇总阶段',async t=>{
 const h=harness();t.after(h.stop);await h.state.load();fill(h.state);await h.state.create()
 assert.equal(h.requests.length,1)
 const request=h.requests[0]
 assert.equal(request.path,'/applications/application-a/compose-delivery-workflows')
 assert.equal(request.body.project_name,undefined)
 assert.equal(h.state.registryIssue.value,'delivery.registryDenied')
 assert.equal(h.state.composeRegistryHint.value,'delivery.composeRegistryHint')
 assert.equal('deployment_registry_id' in request.body,false)
 assert.match(request.body.compose_yaml,/name: another-stack/)
 assert.match(request.body.compose_yaml,/engine:\$\{EDO_IMAGE_TAG\}/)
 assert.equal(request.body.image_tag,'${EDO_GIT_TAG}')
 assert.equal(request.body.compose_file,undefined)
 assert.equal(request.body.env_file,undefined)
 assert.equal(request.body.target.working_directory,'')
 assert.equal(request.body.services.length,2)
 assert.equal(request.options.headers['X-EDO-Project-ID'],'project-a')
 assert.equal(h.events.filter(event=>event[0]==='created').length,1)
})

test('多服务 Compose 从脚本切换后可明确选择部署仓库，保留 YAML、Tag 与服务映射',async t=>{
 const h=harness(undefined,['image_registry.read','image_registry.execute']);t.after(h.stop)
 h.props.initialKind='script'
 const s=h.state
 await s.load();await settle()
 assert.equal(s.showRegistry.value,false)
 assert.equal(s.registryOptions.value.length,0)
 fill(s);await settle()
 assert.equal(s.showRegistry.value,true)
 assert.deepEqual(s.registryOptions.value.map(item=>item.value),['registry-a'])
 s.form.build='image-build'
 assert.equal(s.deploymentRegistry.value,undefined)
 assert.equal(s.composeRegistryHint.value,'delivery.composeRegistryHint')
 s.deploymentRegistry.value='registry-a'
 assert.equal(s.composeRegistryHint.value,'')
 const draft=JSON.parse(JSON.stringify(s.composeForm.value))
 await s.create()
 const {body}=h.requests[0]
 assert.equal(body.deployment_registry_id,'registry-a')
 for(const key of ['compose_yaml','image_tag','tag_variable','services'])assert.deepEqual(body[key],draft[key])
 assert.equal('deployment_image' in body,false)
})

test('Compose 不沿用其他发布方式的仓库，无效选择不能静默提交，清空后允许仅保存草稿',async t=>{
 const h=harness(undefined,['image_registry.read','image_registry.execute']);t.after(h.stop)
 const s=h.state
 await s.load();await settle()
 s.deploymentRegistry.value='registry-a'
 s.form.kind='compose_existing';s.selectKind();fill(s)
 assert.equal(s.deploymentRegistry.value,undefined)
 s.deploymentRegistry.value='other-project'
 await s.create()
 assert.equal(h.requests.length,0)
 assert.equal(s.registryIssue.value,'delivery.selectRegistry')
 s.deploymentRegistry.value='registry-a'
 s.deploymentRegistry.value=undefined
 assert.equal(s.registryIssue.value,'')
 assert.equal(s.composeRegistryHint.value,'delivery.composeRegistryHint')
 await s.create()
 assert.equal('deployment_registry_id' in h.requests[0].body,false)
})

test('重复服务和不安全健康地址在提交前逐字段提示',()=>{
 const value=forms.newComposeDeliveryForm();value.compose_yaml='services:\n  web:\n    image: registry.example.com/web:${EDO_IMAGE_TAG}\n  jobs:\n    image: registry.example.com/jobs:${EDO_IMAGE_TAG}\n';value.services=[{service:'web',build_plan_id:'one',image_name:'web'},{service:'web',build_plan_id:'two',image_name:'jobs'}];value.health_url='https://user:password@example.com/health'
 const errors=forms.composeDeliveryErrors(value)
 assert.equal(Boolean(errors.service_1),true);assert.equal(Boolean(errors.health_url),true)
 value.services[1].service='jobs';value.health_url='http://127.0.0.1:9000/ready'
 assert.deepEqual(forms.composeDeliveryErrors(value),{})
})

test('保存中切换项目会取消请求、清空草稿，不应用旧项目迟到成功',async t=>{
 let resolve;const pending=new Promise(yes=>{resolve=yes})
 const h=harness(()=>pending);t.after(h.stop);await h.state.load();fill(h.state)
 const saving=h.state.create();await settle();h.auth.user.project_id='project-b';h.storage.project='project-b';await settle()
 resolve({data:{workflow:{id:'old-project'}}});await saving
 assert.equal(h.requests[0].options.signal.aborted,true)
 assert.equal(h.events.some(event=>event[0]==='created'),false)
 assert.equal(h.state.composeForm.value.project_name,undefined)
 assert.deepEqual(h.notifications,[])
})

test('缺少流水线与部署方案创建权限不能通过向导创建草稿',async t=>{
 const h=harness();t.after(h.stop);h.auth.user.permissions=[];await h.state.load();fill(h.state);await h.state.create()
 assert.deepEqual(h.requests,[])
})

 test('镜像 Tag 默认引用当前流水线产物，裸变量名不能通过输入校验',()=>{
 const form=forms.newComposeDeliveryForm();assert.equal(form.tag_variable,'${EDO_IMAGE_TAG}')
 form.tag_variable='EDO_IMAGE_TAG';assert.ok(forms.composeDeliveryErrors(form).tag_variable)
 for(const value of ['${EDO_COMMIT_SHA}','${EDO_APP_CONFIG_PATH}','${EDO_IMAGE}','${EDO_GOARCH}']){
  form.tag_variable=value;assert.ok(forms.composeDeliveryErrors(form).tag_variable)
 }
 for(const value of ['${EDO_IMAGE_TAG}','${IMAGE_TAG}','${RELEASE_TAG}']){
  form.tag_variable=value;assert.equal(forms.composeDeliveryErrors(form).tag_variable,undefined)
 }
 })

test('仅有集群授权可以创建草稿，切换不会携带 SSH 主机组，拒绝越界命名空间和失效目标', async t => {
 const h=harness(); t.after(h.stop)
 h.auth.user.permissions.push('image_registry.read','image_registry.execute')
 Object.assign(h.props,{applicationName:'app',initialKind:'kubernetes',initialCluster:'cluster',initialNamespace:'old',initialWorkload:'app',initialContainer:'app'})
 await h.state.load();await settle()
 const s=h.state
 s.deploymentRegistry.value='registry-a'
 assert.equal(s.form.environment,'')
 s.clusters.value=[{id:'cluster',name:'独立集群',is_active:true,all_namespaces:false,namespaces:['team-a','team-b']}]
 Object.assign(s.form,{build:'image-build',environment:'old-group',host:'old-host'})
 assert.deepEqual(s.namespaceOptions.value.map(option=>option.value),['team-a','team-b'])
 await s.create()
 assert.equal(h.notifications.at(-1),'delivery.namespaceDenied')
 s.form.namespace='team-a'
 s.clusters.value[0].is_active=false
 await s.create()
 assert.equal(h.requests.length,0)
 s.clusters.value[0].is_active=true
 await s.create()
 assert.equal(h.requests.length,1)
 assert.equal(h.requests[0].path,'/applications/application-a/delivery-workflows')
 assert.deepEqual(h.requests[0].body.target,{name:'application_delivery',platform:'kubernetes',environment_id:'',host_id:'',runtime_id:'cluster',namespace:'team-a',workload_name:'app',container_name:'app',working_directory:''})
})

test('未分组的已授权主机可直接选择，明确选择主机组后按组过滤',async t=>{
 const h=harness();t.after(h.stop)
 h.auth.user.permissions.push('image_registry.read','image_registry.execute')
 await h.state.load();await settle()
 const s=h.state
 s.hosts.value=[{id:'host',name:'可用主机',is_active:true,environment_ids:[],capabilities:[{kind:'docker',status:'ready',runtime_id:'docker'}]}]
 assert.deepEqual(s.hostOptions.value,[{value:'host',label:'可用主机'}])
 s.form.environment='group'
 assert.deepEqual(s.hostOptions.value,[])
 s.selectKind()
 Object.assign(s.form,{host:'host',build:'image-build'})
 await s.create()
 assert.equal(h.requests[0].body.target.environment_id,'')
 assert.equal(h.requests[0].body.target.runtime_id,'docker')
})

test('按方案配置保留输入名称，新建后重新打开不会复用上一次名称',async t=>{
 const h=harness();t.after(h.stop)
 h.props.initialName='验收发布'
 await h.state.load()
 assert.equal(h.state.form.name,'验收发布')
 h.state.form.kind='kubernetes'
 h.state.selectKind()
 assert.equal(h.state.form.name,'验收发布')
 h.props.initialName=undefined
 await h.state.load()
 assert.equal(h.state.form.name,'')
})
