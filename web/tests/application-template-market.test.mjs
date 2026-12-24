import assert from 'node:assert/strict'
import {test} from 'node:test'
import * as vue from 'vue'
import {componentHarness} from './acceptanceHarness.mjs'
const settle=async()=>{await vue.nextTick();await new Promise(resolve=>setImmediate(resolve));await vue.nextTick()}
function market(t,detect,repository=true){
 const auth=vue.reactive({user:{id:'actor',project_id:'p',permissions:['application.read','workflow.read','workflow.create',...(repository?['repository.read']:[])]},canAny(codes){return codes.some(code=>this.user.permissions.includes(code))}})
 const props=vue.reactive({applicationId:'one',applications:[{id:'one',project_id:'p',is_active:true,repository_id:'r'},{id:'two',project_id:'p',is_active:true,repository_id:'r2'},{id:'foreign',owner_project_id:'elsewhere',is_active:true}],templates:[{id:'shared',name:'内网测试',revision:4,stages:[{name:'检查'}],is_active:true},{id:'disabled',is_active:false}]})
 const h=componentHarness('../src/components/ApplicationTemplateMarket.vue',{props,api:{
   get:async()=>({data:{workflow_presets:['blank','go-host','docker-compose','nodejs-kubernetes','docker-container','docker-kubernetes','python-host']
    .map(key=>({key,name:key,steps:[{name:'镜像构建'}]}))}}),
   post:async path=>path.endsWith('/delivery-profile')?detect(path):{data:{workflow:{id:'draft',application_id:'one'}}},
 },modules:{'@/stores/auth':{useAuthStore:()=>auth}},globals:{localStorage:{getItem:()=>auth.user.project_id}}})
 t.after(h.stop)
 return {...h,props,auth}
}
test('应用表单中的创建入口只回填新草稿，无需预先保存应用，也不向已有应用写入',async t=>{
 const h=market(t,()=>{throw Error('不应识别仓库')})
 Object.assign(h.props,{forApplicationForm:true,applications:[],templates:[]})
 await settle()
 h.state.selected.value='preset:docker-compose'
 h.state.name.value='  订单服务  '
 await h.state.create()
 assert.deepEqual(h.events.at(-1),{name:'draft',args:[{presetKey:'docker-compose',presetName:'Docker Compose',name:'订单服务'}]})
 assert.deepEqual(h.requests.map(req=>req.path),['/workflow-presets'])
})

test('模板市场按需识别仓库，只在操作者确认时创建草稿',async t=>{
 const h=market(t,()=>({data:{markers:['go.mod','Dockerfile'],compose_path:'docker-compose.yml'}}))
 await settle()
 assert.equal(h.requests.some(req=>req.path.endsWith('/delivery-profile')),false)
 await h.state.detect()
 assert.deepEqual(h.state.allowedApps.value.map(item=>item.id),['one','two'])
 assert.deepEqual(h.state.builtinOptions.value.map(item=>[item.name,item.icon]),[['Docker','docker'],['Docker Compose','docker'],['K8s','kubernetes']])
 assert.equal(h.state.recommendedID.value,'docker-compose')
 assert.equal(h.state.detectedFiles.value,'Dockerfile、docker-compose.yml')
 await h.state.create()
 assert.equal(h.requests.length,2)
 h.state.selected.value='preset:docker-compose'
 await h.state.create()
 assert.deepEqual(h.requests.at(-1).body,{draft:true,name:'',preset_key:'docker-compose',compose_path:'docker-compose.yml'})
 assert.equal(h.events.at(-1).name,'created')
})
test('没有仓库查看权限仍可选项目模板，过期版本与停用模板不能提交',async t=>{
 const h=market(t,()=>{throw Error('不应调仓库')},false); await settle()
 await h.state.detect()
 h.state.group.value='project'
 assert.equal(h.state.builtinOptions.value.length,0)
 assert.deepEqual(h.state.projectOptions.value.map(v=>v.id),['shared'])
 h.state.selected.value='project:shared:4'
 h.props.templates[0].revision++
 await h.state.create()
 assert.equal(h.requests.length,1)
 h.state.selected.value='project:shared:5'
 await h.state.create()
 assert.deepEqual(h.requests.at(-1).body,{draft:true,name:'',workflow_template_id:'shared',expected_template_revision:5})
})
test('切换应用废弃迟到识别结果，撤权关闭市场',async t=>{
 let finish
 const first=new Promise(resolve=>finish=resolve)
 const h=market(t,path=>path.includes('/one/')?first:{data:{markers:['go.mod']}})
 await settle()
 const pending=h.state.detect()
 h.state.app.value='two';await settle()
 await h.state.detect()
 finish({data:{markers:['Dockerfile']}});await pending
 assert.equal(h.state.recommendedID.value,'')
 assert.equal(h.state.detectedFiles.value,'')
 h.auth.user.permissions=[];await settle()
 assert.equal(h.events.at(-1).name,'close')
 h.state.selected.value='preset:docker-container'
 await h.state.create()
 assert.equal(h.requests.filter(req=>req.path.endsWith('/workflows')).length,0)
})

test('搜索支持 K8s 全称和任务名，筛选隐藏的选项不允许提交',async t=>{
 const h=market(t,()=>({data:{markers:['package.json','Dockerfile']}}))
 await settle()
 await h.state.detect()
 assert.equal(h.state.recommendedID.value,'docker-container')
 h.state.group.value='preset'
 assert.equal(h.state.projectOptions.value.length,0)
 h.state.query.value='镜像构建'
 assert.equal(h.state.builtinOptions.value.length,3)
 h.state.selected.value='preset:docker-container'
 h.state.query.value='Kubernetes'
 await h.state.create()
 assert.equal(h.requests.filter(req=>req.path.endsWith('/workflows')).length,0)
 assert.deepEqual(h.state.builtinOptions.value.map(item=>item.id),['docker-kubernetes'])
 h.state.query.value='k8s'
 h.state.selected.value='preset:docker-kubernetes'
 await h.state.create()
 assert.equal(h.requests.at(-1).body.preset_key,'docker-kubernetes')
 assert.equal(h.requests.at(-1).body.compose_path,undefined)
})

test('模板市场只显示接口中可用的内置部署，项目模板保留原名称',async t=>{
 const h=market(t,()=>({data:{markers:[]}}))
 await settle()
 h.state.presets.value=[{key:'docker-container',steps:[]},{key:'go-kubernetes',steps:[]}]
 assert.deepEqual(h.state.builtinOptions.value.map(item=>item.name),['Docker'])
 assert.equal(h.state.projectOptions.value[0].name,'内网测试')
 h.state.selected.value='preset:docker-container'
 h.state.name.value=' 容器发布 '
 await h.state.create()
 assert.equal(h.requests.at(-1).body.preset_key,'docker-container')
 assert.equal(h.requests.at(-1).body.name,'容器发布')
})

test('按方案配置带入同一应用已输入的流水线名称，撤权后不打开配置',async t=>{
 const h=market(t,()=>({data:{markers:[]}}))
 h.props.canConfigure=true
 await settle()
 h.state.name.value='  验收发布  '
 h.state.configure()
 assert.deepEqual(h.events.at(-1),{name:'configure',args:['one','验收发布']})
 h.auth.user.permissions=[]
 await settle()
 h.state.configure()
 assert.equal(h.events.filter(e=>e.name==='configure').length,1)
})
