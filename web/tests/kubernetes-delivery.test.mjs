import assert from 'node:assert/strict'
import {test} from 'node:test'
import * as vue from 'vue'
import {componentHarness,loadFrontend} from './acceptanceHarness.mjs'

const resolve=async()=>{await vue.nextTick();await new Promise(done=>setImmediate(done));await vue.nextTick()}
function drawer(t,{write=true,stale=false,get,rollouts=false}={}){
 const code=rollouts?'kubernetes.rollout':'kubernetes.helm'
 const auth=vue.reactive({user:{id:'user',project_id:'project',permissions:[code+'.read',...(write?[code+'.update']:[])]},canAny(codes){return codes.some(code=>this.user.permissions.includes(code))}})
 const item={metadata:{name:'release',namespace:'team',uid:'uid',resourceVersion:'12',generation:2},phase:'Ready',current:true,canChange:true}
 const props=vue.reactive({clusters:[{name:'集群',id:'cluster'}],scopes:[{cluster:'cluster',namespaces:['team']}],catalogs:{}})
 const sessions=[],document=new EventTarget()
 const events=loadFrontend('../src/composables/useKubeResourceEvents.ts',{vue,'@/api/kubernetes':{
  KubeWatchError:class extends Error {},
  streamKubeEvents:(cluster,namespaces,project,signal,notify,resource)=>{
   sessions.push({cluster,namespaces,project,signal,notify,resource})
   notify({type:'ready'});return new Promise(()=>{})
  },
 }},{document})
 const h=componentHarness('../src/components/KubeDeliveryDrawer.vue',{props,api:{get:get||(()=>({data:{items:[item]},headers:{stale}})),post:()=>({data:{preview:true}}),patch:()=>({data:{preview:false}})},modules:{'@/composables/useKubeResourceEvents':events,'@/stores/auth':{useAuthStore:()=>auth},'@/api/kubernetes':{readKubeSnapshotMeta:headers=>headers||{}}},globals:{setInterval:()=>1,clearInterval(){},document:{hidden:false},localStorage:{getItem:()=>auth.user.project_id}}})
 t.after(h.stop)
 return {...h,auth,props,sessions,document}
}
test('Chart 变更由预检结果锁定目标和版本，用户确认后只写入一次',async t=>{
 const h=drawer(t);await resolve()
 const s=h.state
 s.selectedUID.value='uid';s.version.value='1.0.4'
 await s.change('version',true)
 assert.deepEqual(h.requests.map(row=>row.method),['get'])
 await s.change('version')
 assert.equal(h.requests[1].path,'/deployments/clusters/cluster/helmreleases/release/preview')
 assert.equal(h.requests[1].options.params.namespace,'team')
 assert.equal(h.requests[1].body.resource_version,'12')
 assert.equal(h.requests[1].body.uid,'uid')
 s.version.value='1.0.5'
 await s.change('version',true)
 assert.equal(h.requests.length,2)
 s.version.value='1.0.4'
 await s.change('version',true)
 assert.deepEqual(h.requests[2].body,h.requests[1].body)
 assert.equal(h.requests[2].method,'patch')
 assert.equal(h.requests.filter(row=>row.method==='patch').length,1)
 assert.equal(s.preview.value,undefined)
})
test('只读或过期快照不发起变更，撤权后关闭抽屉',async t=>{
 for(const settings of [{write:false},{stale:true}]){
  const h=drawer(t,settings);await resolve()
  h.state.selectedUID.value='uid'
  await h.state.change('version')
  assert.equal(h.requests.length,1)
  h.auth.user.permissions=[]
  assert.equal(h.events.at(-1).name,'close')
  assert.deepEqual(h.state.results.value,[])
 }
})
test('切换命名空间后丢弃旧 Rollout 请求',async t=>{
 let finish
 const first=new Promise(ok=>finish=ok)
 const h=drawer(t,{rollouts:true,get:(_,opts)=>opts.params.namespace==='team'?first:{data:{items:[{metadata:{uid:'new'}}]}}})
 h.props.scopes[0].namespaces=['team','other'];h.state.namespace.value='other';await resolve()
 finish({data:{items:[{metadata:{uid:'old'}}]}});await resolve()
 assert.deepEqual(h.state.results.value.map(row=>row.metadata.uid),['new'])
 assert.equal(h.requests[0].path,'/deployments/clusters/cluster/rollouts')
 assert.equal(h.sessions[0].signal.aborted,true)
 assert.deepEqual(h.sessions[1].namespaces,['other'])
 assert.equal(h.sessions[1].resource,'rollouts')
 h.sessions[0].notify({type:'reset'});await resolve()
 assert.equal(h.requests.length,2)
})

test('Helm 订阅忽略心跳，预检期间不覆盖确认内容，取消后仅补读一次',async t=>{
 const h=drawer(t);await resolve()
 const first=h.sessions[0]
 assert.deepEqual([first.cluster,first.namespaces,first.project,first.resource],['cluster',['team'],'project','helmreleases'])
 first.notify({type:'ping'});await resolve();assert.equal(h.requests.length,1)
 h.state.selectedUID.value='uid';h.state.version.value='2.0.0'
 await h.state.change('version')
 first.notify({type:'reset'});first.notify({type:'reset'});await resolve()
 assert.equal(h.requests.length,2);assert.equal(h.state.preview.value.body.version,'2.0.0')
 h.state.preview.value=undefined;await resolve()
 assert.equal(h.requests.length,3)
 h.document.hidden=true;h.document.dispatchEvent(new Event('visibilitychange'))
 assert.equal(first.signal.aborted,true)
 h.document.hidden=false;h.document.dispatchEvent(new Event('visibilitychange'));await resolve()
 assert.equal(h.sessions.length,2);assert.equal(h.requests.length,4)
 h.stop();assert.equal(h.sessions[1].signal.aborted,true)
})
