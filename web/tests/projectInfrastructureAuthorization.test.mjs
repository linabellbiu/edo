import assert from 'node:assert/strict'
import {test} from 'node:test'
import * as vue from 'vue'
import axios from 'axios'
import {loadFrontend} from './acceptanceHarness.mjs'

const settle=async()=>{for(let i=0;i<8;i++)await Promise.resolve();await vue.nextTick()}
const deferred=()=>{let resolve,reject;const promise=new Promise((yes,no)=>{resolve=yes;reject=no});return {promise,resolve,reject}}
const snapshot=(project='project-a',mode='inherited')=>({project_id:project,revision:'a'.repeat(64),mode,hosts:[{id:'host-a',name:'主机A',selected:true,available:true}],clusters:[{id:'cluster-a',name:'集群A',selected:true,available:true,all_namespaces:false,namespaces:['dev']}],can_assign_hosts:true,can_assign_clusters:true})
function harness(t,{get,put,mode='inherited'}={}){
 const requests=[],events=[],notifications=[],closes=[]
 const auth=vue.reactive({user:{id:'operator',project_id:'access-project',department_id:'department',is_superuser:false,permissions:['project.resource.read','project.resource.assign','cluster.update']},authorizationState:'ready'})
 const props=vue.reactive({open:true,projectId:'project-a'})
 const client={get:async(path,options)=>{requests.push({method:'get',path,options});return get?get(path,options):{data:snapshot(decodeURIComponent(path.split('/')[2]),mode)}},put:async(path,body,options)=>{requests.push({method:'put',path,body:structuredClone(body),options});return put?put(path,body,options):{data:{}}}}
 const api=loadFrontend('../src/api/projectInfrastructureAuthorization.ts',{'@/api/client':{__esModule:true,default:client}})
 const component=loadFrontend('../src/components/projects/ProjectInfrastructureAuthorizationDrawer.vue',{
  vue:{...vue,onBeforeUnmount:fn=>closes.push(fn)},axios:{isAxiosError:axios.isAxiosError},'vue-i18n':{useI18n:()=>({t:key=>key})},
  'ant-design-vue':{message:{success:value=>notifications.push(value)}},'@/stores/auth':{useAuthStore:()=>auth},
  '@/api/resources':{apiErrorMessage:error=>error.message,isMutationAcknowledged:error=>error.code==='EDO_MUTATION_ACKNOWLEDGED'},
  '@/api/projectInfrastructureAuthorization':api,
 },{window:new EventTarget(),localStorage:{getItem:()=>auth.user.project_id}}).default
 const scope=vue.effectScope();const state=scope.run(()=>component.setup(props,{expose(){},emit:(...event)=>events.push(event)}))
 t.after(()=>{closes.forEach(fn=>fn());scope.stop()})
 return {state,auth,props,requests,events,notifications}
}
test('首次启用需受控确认，精确主机和命名空间进入完整替换请求',async t=>{
 const h=harness(t);await settle();h.state.namespaceText.value['cluster-a']='dev\nqa'
 h.state.requestSave();assert.equal(h.state.confirming.value,true);assert.equal(h.requests.filter(row=>row.method==='put').length,0)
 await h.state.save()
 const request=h.requests.find(row=>row.method==='put')
 assert.deepEqual(request.body,{revision:'a'.repeat(64),hosts:['host-a'],clusters:[{id:'cluster-a',all_namespaces:false,namespaces:['dev','qa']}]})
 assert.equal(h.events.some(event=>event[0]==='saved'),true)
})
test('空命名空间不能冒充全部，明确全部时只提交显式标记',async t=>{
 const h=harness(t);await settle();h.state.namespaceText.value['cluster-a']=''
 h.state.requestSave();assert.equal(h.state.confirming.value,false);assert.equal(h.requests.filter(row=>row.method==='put').length,0)
 h.state.preview.value.clusters[0].all_namespaces=true;h.state.requestSave();await h.state.save()
 assert.deepEqual(h.requests.find(row=>row.method==='put').body.clusters,[{id:'cluster-a',all_namespaces:true,namespaces:[]}])
})
test('添加已有主机支持跨筛选多选，保留已分配主机和集群，确认前不写入',async t=>{
 const data=snapshot()
 data.hosts.push({id:'host-b',name:'备用',department_name:'研发',selected:false,available:true})
 data.additional_hosts=[{id:'host-c',name:'发布',department_name:'运维',selected:false,available:true}]
 const {state,requests}=harness(t,{get:async()=>({data})});await settle()
 state.pickerOpen.value=true
 assert.equal(state.canSave.value,false)
 state.hostSearch.value='研发';assert.deepEqual(Array.from(state.matchingHosts.value,h=>h.id),['host-b'])
 state.toggleHost('host-b',true)
 state.hostSearch.value='发布';assert.deepEqual(Array.from(state.matchingHosts.value,h=>h.id),['host-c'])
 state.toggleHost('host-c',true);state.addHosts()
 assert.equal(state.candidates.value.length,0)
 assert.equal(state.selectedHosts.value.length,3)
 state.requestSave();assert.equal(state.confirming.value,true)
 assert.equal(requests.length,1)
 await state.save()
 assert.deepEqual(requests.at(-1).body,{revision:data.revision,hosts:['host-a','host-b'],added_host_ids:['host-c'],clusters:[{id:'cluster-a',all_namespaces:false,namespaces:['dev']}]})
})
test('取消选择、移除和切换项目不会写入或带走已有主机选择',async t=>{
 const {state,props,requests}=harness(t);await settle()
 state.selectedHosts.value[0].selected=false
 state.pickerOpen.value=true;state.toggleHost('host-a',true);state.closePicker()
 assert.equal(state.selectedHosts.value.length,0)
 assert.equal(state.pendingHostIDs.value.length,0)
 state.pickerOpen.value=true;state.toggleHost('host-a',true)
 props.projectId='project-b';await settle()
 assert.equal(state.pickerOpen.value,false)
 assert.equal(state.pendingHostIDs.value.length,0)
 assert.equal(requests.some(r=>r.method==='put'),false)
})
test('同身份短暂核验权限禁用保存并保留勾选和命名空间草稿',async t=>{
 const h=harness(t);await settle();h.state.preview.value.hosts[0].selected=false;h.state.namespaceText.value['cluster-a']='draft-namespace'
 const original=h.state.preview.value,reads=h.requests.length
 h.auth.authorizationState='checking';await settle();assert.equal(h.state.canSave.value,false)
 h.auth.authorizationState='ready';await settle()
 assert.equal(h.state.preview.value,original);assert.equal(h.state.preview.value.hosts[0].selected,false)
 assert.equal(h.state.namespaceText.value['cluster-a'],'draft-namespace');assert.equal(h.requests.length,reads)
})
test('等价用户资料替换与权限重排不清除草稿或关闭启用确认',async t=>{
 const h=harness(t);await settle();h.state.preview.value.hosts[0].selected=false;h.state.namespaceText.value['cluster-a']='draft-namespace'
 h.state.requestSave();assert.equal(h.state.confirming.value,true)
 const original=h.state.preview.value,reads=h.requests.length
 h.auth.user={...h.auth.user,permissions:[...h.auth.user.permissions].reverse()};await settle()
 assert.equal(h.state.preview.value,original);assert.equal(h.state.preview.value.hosts[0].selected,false)
 assert.equal(h.state.namespaceText.value['cluster-a'],'draft-namespace');assert.equal(h.state.confirming.value,true)
 assert.equal(h.requests.length,reads);assert.equal(h.requests.filter(row=>row.method==='put').length,0)
})
test('409保留草稿并阻止重复写，只有主动重读才覆盖',async t=>{
 const error=new axios.AxiosError('授权已变化',undefined,undefined,undefined,{status:409})
 const h=harness(t,{mode:'independent',put:async()=>{throw error}});await settle();h.state.namespaceText.value['cluster-a']='draft'
 await h.state.save();assert.equal(h.state.conflict.value,true);assert.equal(h.state.namespaceText.value['cluster-a'],'draft')
 await h.state.save();assert.equal(h.requests.filter(row=>row.method==='put').length,1)
 await h.state.load();assert.equal(h.state.conflict.value,false);assert.equal(h.state.namespaceText.value['cluster-a'],'dev')
})
test('保存结果不明或核验中取消写请求，保留草稿并提示重读，不应用迟到成功',async t=>{
 const pending=deferred();const h=harness(t,{mode:'independent',put:()=>pending.promise});await settle()
 h.state.namespaceText.value['cluster-a']='draft';const writing=h.state.save();await settle()
 h.auth.authorizationState='checking';await settle();assert.equal(h.requests.find(row=>row.method==='put').options.signal.aborted,true)
 h.auth.authorizationState='ready';await settle();pending.resolve({data:{}});await writing
 assert.equal(h.state.conflict.value,true);assert.equal(h.state.namespaceText.value['cluster-a'],'draft');assert.equal(h.events.some(event=>event[0]==='saved'),false)
 assert.equal(h.state.canSave.value,false);assert.equal(h.requests.filter(row=>row.method==='put').length,1)
})
test('项目切换取消旧读取并清草稿，迟到旧项目响应不回填',async t=>{
 const first=deferred();const h=harness(t,{get:path=>path.includes('/project-a/')?first.promise:Promise.resolve({data:snapshot('project-b')})})
 h.props.projectId='project-b';await settle();assert.equal(h.requests[0].options.signal.aborted,true)
 first.resolve({data:snapshot('project-a')});await settle()
 assert.equal(h.state.preview.value.project_id,'project-b');assert.equal(h.requests.filter(row=>row.method==='put').length,0)
})
test('权限刷新中断写入时只读核对已生效的主机和命名空间，关闭抽屉',async t=>{
 const pending=deferred()
 const original=snapshot()
 original.additional_hosts=[{id:'host-b',name:'新主机',selected:false,available:true}]
 const saved=snapshot('project-a','independent')
 saved.revision='b'.repeat(64)
 saved.hosts.push({...original.additional_hosts[0],selected:true})
 saved.clusters[0].namespaces=['dev','qa']
 let reads=0
 const h=harness(t,{get:async()=>({data:++reads===1?original:saved}),put:()=>pending.promise})
 await settle()
 h.state.pickerOpen.value=true
 h.state.toggleHost('host-b',true)
 h.state.addHosts()
 h.state.namespaceText.value['cluster-a']='qa,dev'
 h.state.requestSave()
 const writing=h.state.save()
 h.auth.authorizationState='checking'
 assert.equal(h.requests[1].options.signal.aborted,true)
 h.auth.authorizationState='ready'
 await settle()
 pending.reject(new axios.CanceledError())
 await writing
 assert.deepEqual(h.requests.map(row=>row.method),['get','put','get'])
 assert.deepEqual(h.events,[['saved'],['update:open',false]])
 assert.deepEqual(h.notifications,['projectInfrastructureAuthorization.saved'])
})
test('新版本的命名空间和提交不符，禁止误报成功，保留草稿',async t=>{
 const pending=deferred()
 let reads=0
 const h=harness(t,{get:async()=>{
  const data=snapshot('project-a','independent')
  if(++reads>1) data.revision='c'.repeat(64)
  return {data}
 },put:()=>pending.promise})
 await settle()
 h.state.namespaceText.value['cluster-a']='qa'
 const writing=h.state.save()
 h.auth.authorizationState='checking'
 h.auth.authorizationState='ready'
 await settle()
 pending.resolve({status:204})
 await writing
 assert.equal(h.state.namespaceText.value['cluster-a'],'qa')
 assert.equal(h.state.canSave.value,false)
 assert.equal(h.state.error.value,'projectInfrastructureAuthorization.writeUnknown')
 assert.equal(h.events.length+h.notifications.length,0)
 assert.deepEqual(h.requests.map(row=>row.method),['get','put','get'])
})
test('项目授权收到无正文成功回执时不误报写入结果未知',async t=>{
 const h=harness(t,{mode:'independent',put:async()=>{throw new axios.AxiosError('已受理','EDO_MUTATION_ACKNOWLEDGED')}})
 await settle()
 h.state.preview.value.hosts[0].selected=false
 await h.state.save()
 assert.deepEqual(h.events,[['saved'],['update:open',false]])
 assert.equal(h.state.error.value,'')
 assert.equal(h.requests.filter(row=>row.method==='put').length,1)
})
