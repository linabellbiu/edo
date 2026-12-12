import assert from 'node:assert/strict'
import {test} from 'node:test'
import * as vue from 'vue'
import {componentHarness} from './acceptanceHarness.mjs'
const settle=async()=>{await vue.nextTick();await new Promise(resolve=>setImmediate(resolve));await vue.nextTick()}
function market(t,detect,repository=true){
 const auth=vue.reactive({user:{id:'actor',project_id:'p',permissions:['application.read','workflow.read','workflow.create',...(repository?['repository.read']:[])]},canAny(codes){return codes.some(code=>this.user.permissions.includes(code))}})
 const props=vue.reactive({applicationId:'one',mode:'quick',applications:[{id:'one',project_id:'p',is_active:true,repository_id:'r'},{id:'two',project_id:'p',is_active:true,repository_id:'r2'},{id:'foreign',owner_project_id:'elsewhere',is_active:true}],templates:[{id:'shared',name:'内网测试',revision:4,stages:[{name:'检查'}],is_active:true},{id:'disabled',is_active:false}]})
 const h=componentHarness('../src/components/ApplicationTemplateMarket.vue',{props,api:{
   get:async()=>({data:{workflow_presets:['go-host','docker-compose','docker-container'].map(key=>({key,name:key,steps:[]}))}}),
   post:async path=>path.endsWith('/delivery-profile')?detect(path):{data:{workflow:{id:'draft',application_id:'one'}}},
 },modules:{'@/stores/auth':{useAuthStore:()=>auth}},globals:{localStorage:{getItem:()=>auth.user.project_id}}})
 t.after(h.stop)
 return {...h,props,auth}
}
test('快速发布识别仓库，按匹配顺序展示且只在操作者确认时创建草稿',async t=>{
 const h=market(t,()=>({data:{markers:['go.mod','Dockerfile'],compose_path:'docker-compose.yml'}}))
 await settle()
 assert.deepEqual(h.state.allowedApps.value.map(item=>item.id),['one','two'])
 assert.equal(h.state.visible.value[0].id,'docker-compose')
 await h.state.create()
 assert.equal(h.requests.length,2)
 h.state.selected.value='preset:docker-compose'
 await h.state.create()
 assert.deepEqual(h.requests.at(-1).body,{draft:true,name:'',preset_key:'docker-compose',compose_path:'docker-compose.yml'})
 assert.equal(h.events.at(-1).name,'created')
})
test('没有仓库查看权限仍可选项目模板，过期版本与停用模板不能提交',async t=>{
 const h=market(t,()=>{throw Error('不应调仓库')},false); await settle()
 h.state.group.value='project'
 assert.deepEqual(h.state.visible.value.map(v=>v.id),['shared'])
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
 h.state.app.value='two';await settle()
 finish({data:{markers:['Dockerfile']}});await settle()
 assert.equal(h.state.visible.value[0].id,'go-host')
 h.auth.user.permissions=[];await settle()
 assert.equal(h.events.at(-1).name,'close')
 h.state.selected.value='preset:go-host'
 await h.state.create()
 assert.equal(h.requests.filter(req=>req.path.endsWith('/workflows')).length,0)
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
