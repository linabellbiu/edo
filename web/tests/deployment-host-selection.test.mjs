import assert from 'node:assert/strict'
import test from 'node:test'
import * as vue from 'vue'
import {componentHarness,loadFrontend} from './acceptanceHarness.mjs'
const groupModule=loadFrontend('../src/utils/hostGroups.ts')
const component=(props)=>componentHarness('../src/components/DeploymentHostSelection.vue',{props,modules:{'@/utils/hostGroups':groupModule}})
const selectionEvents=h=>h.events.filter(event=>event.name!=='validation-change')
const defaults={groupID:'group',groups:[{id:'group',name:'主机组'}]}
const hosts=[{id:'a',name:'主机 A'},{id:'b',name:'主机 B'}]

test('主机树与已选主机按同一份后台快照显示状态，SSH 可用不覆盖 Docker 不可达',async t=>{
 const {hostRuntimeState}=loadFrontend('../src/utils/hostRuntime.ts')
 const host={id:'alpha',name:'应用主机',is_active:true,capabilities:[
  {kind:'ssh',status:'ready'},{kind:'docker',runtime_id:'engine',status:'unreachable'},
 ]}
 const props=vue.reactive({...defaults,ready:true,hosts:[host],allHosts:[host],modelValue:[host.id]})
 const h=component(props);t.after(h.stop)
 const node=()=>h.state.treeData.value[0].children[0]
 const selected=()=>h.state.selectedHosts.value[0]
 assert.equal(h.state.treeData.value[0].host,undefined)
 assert.equal(node().host,selected().host)
 assert.equal(hostRuntimeState(node().host).className,'unavailable')
 assert.equal(hostRuntimeState(selected().host).label,'运行时不可达')
 props.hosts[0].capabilities[1].status='ready'
 await vue.nextTick()
 assert.equal(hostRuntimeState(node().host).className,'ready')
 assert.equal(hostRuntimeState(selected().host).label,'运行时已连接')
 assert.deepEqual(selectionEvents(h),[])
})

test('未分组主机保留等待检测和未关联运行时，失效的原选择不显示其他主机的状态',t=>{
 const {hostRuntimeState}=loadFrontend('../src/utils/hostRuntime.ts')
 const pending={id:'pending',name:'待检测',is_active:true,capabilities:[{kind:'kubernetes',runtime_id:'k8s',status:'unchecked'}]}
 const ssh={id:'ssh',name:'执行机',is_active:true,capabilities:[{kind:'ssh',status:'ready'}]}
 const h=component({groups:[],ready:true,hosts:[],allHosts:[pending,ssh],modelValue:['gone']});t.after(h.stop)
 const [first,second,missing]=h.state.treeData.value
 assert.equal(hostRuntimeState(first.host).className,'unchecked')
 assert.equal(hostRuntimeState(second.host).className,'neutral')
 assert.equal(missing.host,undefined)
 assert.equal(h.state.selectedHosts.value[0].host,undefined)
 assert.deepEqual(selectionEvents(h),[])
})

test('主机连接异常向上汇报，恢复后清除提示，不改写当前选择',async t=>{
 const props=vue.reactive({...defaults,hosts,allHosts:hosts,ready:false,modelValue:['b'],hostIssues:{b:'Docker 连接未就绪'},disabled:true})
 const h=component(props);t.after(h.stop)
 const validation=()=>h.events.filter(event=>event.name==='validation-change').at(-1)?.args[0]
 assert.equal(validation(),'')
 props.ready=true;await vue.nextTick()
 assert.equal(validation(),'主机 B：Docker 连接未就绪')
 assert.equal(h.state.error.value,validation())
 assert.deepEqual(selectionEvents(h),[])
 props.hostIssues={};await vue.nextTick()
 assert.equal(validation(),'')
 assert.deepEqual(props.modelValue,['b'])
 assert.deepEqual(selectionEvents(h),[])
})

test('等主机组加载完成后默认全选，不把加载中的空列表保存为全不选',async t=>{
 const props=vue.reactive({...defaults,hosts:[],ready:false,disabled:false})
 const h=component(props);t.after(h.stop)
 assert.equal(selectionEvents(h).length,0)
 props.hosts=hosts;props.ready=true;await vue.nextTick()
 assert.deepEqual(selectionEvents(h),[{name:'update:modelValue',args:[['a','b']]}])
})

test('保存的部分勾选、全不选和旧单主机都不会被重载或新增主机扩大',async t=>{
 for(const selection of [['a'],[]]){
  const props=vue.reactive({...defaults,hosts:[...hosts],ready:true,modelValue:selection})
  const h=component(props);t.after(h.stop)
  props.hosts=[...hosts,{id:'c',name:'主机 C'}];await vue.nextTick()
  assert.deepEqual(h.state.selected.value,selection);assert.equal(selectionEvents(h).length,0)
 }
 const old=component({...defaults,hosts,ready:true,legacyHostID:'a'});t.after(old.stop)
 assert.deepEqual(old.state.selected.value,['a']);assert.equal(selectionEvents(old).length,0)
})

test('撤权只读不会自动改写主机选择，不可用原主机保留为需处理项',t=>{
 const h=component({...defaults,hosts,ready:true,disabled:true,modelValue:['missing']});t.after(h.stop)
 assert.deepEqual(h.state.missing.value,['missing']);assert.equal(selectionEvents(h).length,0)
})


test('树形子组和主机分别定位，跨组勾选保留已选主机并按 UUID 去重',t=>{
 const groups=[{id:'root',name:'研发'},{id:'group',name:'生产',parent_id:'root'},{id:'test',name:'测试',parent_id:'root'}]
 const props=vue.reactive({...defaults,groups,hosts,hostOptions:{group:hosts,test:[{id:'c',name:'主机 C'},hosts[0]]},ready:true,modelValue:['a']})
 const h=component(props);t.after(h.stop)
 assert.equal(h.state.treeData.value[0].checkable,false,'纯组织节点不能作为空的主机执行范围')
 assert.equal(h.state.treeData.value[0].children[0].title,'生产')
 assert.equal(h.state.treeData.value[0].children[0].children[0].hostID,'a')
 assert.equal(h.state.treeValue.value[0].halfChecked,true)
 h.state.choose([{value:'group:test'}],[],{triggerValue:'group:test',checked:true})
 assert.deepEqual(selectionEvents(h).at(-1),{name:'change',args:[{groupID:'group',hostIDs:['a','c']}]})
 h.state.choose([{value:'host:test:c'}],[],{triggerValue:'host:test:c',checked:true})
 assert.deepEqual(selectionEvents(h).at(-1).args,[{groupID:'group',hostIDs:['a','c']}])
 assert.deepEqual(props.modelValue,['a'])
})

test('下拉逐台取消、组内全选和清除均保持精确 UUID，不自动扩展下级组',t=>{
 const h=component({...defaults,hosts,hostOptions:{group:hosts},ready:true,modelValue:['a','b']});t.after(h.stop)
 assert.equal(h.state.treeValue.value[0].halfChecked,false)
 h.state.choose([{value:'group:group'}],[],{triggerValue:'host:group:a',checked:false})
 assert.deepEqual(selectionEvents(h).at(-1).args,[{groupID:'group',hostIDs:['b']}])
 h.state.choose([{value:'host:group:a'}],[],{triggerValue:'group:group',checked:false})
 assert.deepEqual(selectionEvents(h).at(-1).args,[{groupID:'group',hostIDs:[]}])
 h.state.choose(undefined)
 assert.deepEqual(selectionEvents(h).at(-1).args,[{groupID:'',hostIDs:[]}])
})

test('只读或未加载时拒绝树选择；Kubernetes 只选组不写主机',t=>{
 for(const patch of [{ready:false},{disabled:true}]){
  const h=component({...defaults,hosts,ready:true,modelValue:['a'],...patch});t.after(h.stop)
  h.state.choose([{value:'group:group'}],[],{triggerValue:'group:group',checked:true});assert.deepEqual(selectionEvents(h),[])
 }
 const h=component({...defaults,hosts,ready:true,groupOnly:true});t.after(h.stop)
 assert.equal(h.state.treeValue.value,'group:group');assert.deepEqual(selectionEvents(h),[])
 h.state.choose('group:group');assert.deepEqual(selectionEvents(h).at(-1).args,[{groupID:'group',hostIDs:[]}])
 assert.equal(h.state.treeData.value[0].children,undefined)
})


test('未分组主机可选择，跨组移动或退出所有组后准确回显且不自动改写',async t=>{
 const a={id:'a',name:'主机 A'},b={id:'b',name:'未分组主机'}
 const props=vue.reactive({...defaults,hosts:[a],allHosts:[a,b],hostOptions:{group:[a]},ready:true,modelValue:['a']})
 const h=component(props);t.after(h.stop)
 const ungrouped=h.state.treeData.value.find(node=>node.hostID==='b')
 assert.ok(ungrouped&&!ungrouped.children)
 h.state.choose([{value:ungrouped.key}],[],{triggerValue:ungrouped.key,checked:true})
 assert.deepEqual(selectionEvents(h).at(-1).args,[{groupID:'group',hostIDs:['a','b']}])
 h.events.length=0
 props.hosts=[];props.hostOptions={group:[],other:[a]};props.groups=[...defaults.groups,{id:'other',name:'新组'}]
 await vue.nextTick()
 assert.deepEqual(h.state.missing.value,[])
 assert.ok(h.state.treeValue.value.some(node=>node.value==='host:other:a'))
 assert.deepEqual(selectionEvents(h),[])
 props.hostOptions={group:[],other:[]};await vue.nextTick()
 assert.ok(h.state.treeValue.value.some(node=>node.value==='host::a'))
 assert.deepEqual(selectionEvents(h),[])
})

test('只有未分组主机且没有组时仍可保存精确选择，不选其他主机',t=>{
 const h=component({groups:[],hosts:[],allHosts:hosts,ready:true,modelValue:['a']});t.after(h.stop)
 assert.equal(h.state.error.value,'')
 assert.ok(h.state.treeValue.value.some(node=>node.value==='host::a'))
 h.state.choose([{value:'host::b'}],[],{triggerValue:'host::b',checked:true})
 assert.deepEqual(selectionEvents(h).at(-1).args,[{groupID:'',hostIDs:['a','b']}])
})

test('未归组及旧本地环境主机作为根级独立选项，逐台选择并保存回显',async t=>{
 const local={id:'local',name:'本地',mode:'local'},remote={id:'remote',name:'独立主机'}
 const props=vue.reactive({groups:[{id:'edo-local-environment',name:'本地环境'},...defaults.groups],hosts:[],allHosts:[local,remote,hosts[0]],hostOptions:{'edo-local-environment':[local],group:[hosts[0]]},ready:true,modelValue:[]})
 const h=component(props);t.after(h.stop)
 assert.ok(!h.state.treeData.value.some(node=>node.groupID==='edo-local-environment'))
 assert.ok(!h.state.treeData.value.some(node=>node.title==='未分组'))
 assert.deepEqual(h.state.treeData.value.filter(node=>node.hostID).map(node=>node.hostID),['local','remote'])
 h.state.choose([{value:'host::local'}],[],{triggerValue:'host::local',checked:true})
 props.modelValue=selectionEvents(h).at(-1).args[0].hostIDs;await vue.nextTick()
 h.state.choose([{value:'host::remote'}],[],{triggerValue:'host::remote',checked:true})
 const saved=JSON.parse(JSON.stringify(selectionEvents(h).at(-1).args[0]))
 assert.deepEqual(saved,{groupID:'',hostIDs:['local','remote']})
 props.modelValue=saved.hostIDs;await vue.nextTick()
 assert.deepEqual(h.state.treeValue.value.filter(node=>node.value.startsWith('host::')).map(node=>node.value),['host::local','host::remote'])
 assert.equal(h.state.error.value,'')
})

test('独立不可用主机保留原因且拒绝新增勾选，已选失效主机可单独取消',async t=>{
 const props=vue.reactive({groups:[],hosts:[],allHosts:hosts,hostIssues:{b:'Docker 连接未就绪'},ready:true,modelValue:[]})
 const h=component(props);t.after(h.stop)
 const unavailable=h.state.treeData.value.find(node=>node.hostID==='b')
 assert.equal(unavailable.unavailableReason,'Docker 连接未就绪');assert.equal(unavailable.disabled,true)
 h.state.choose([{value:'host::a'}],[],{triggerValue:'host::a',checked:true})
 assert.deepEqual(selectionEvents(h).at(-1).args[0],{groupID:'',hostIDs:['a']})
 const count=selectionEvents(h).length;h.state.choose([{value:'host::b'}],[],{triggerValue:'host::b',checked:true});assert.equal(selectionEvents(h).length,count)
 props.modelValue=['a','b'];await vue.nextTick()
 assert.deepEqual(h.state.missing.value,[]);assert.equal(h.state.error.value,'主机 B：Docker 连接未就绪')
 assert.equal(h.state.treeData.value.find(node=>node.hostID==='b').disabled,false)
 h.state.choose([{value:'host::a'}],[],{triggerValue:'host::b',checked:false})
 assert.deepEqual(selectionEvents(h).at(-1).args[0],{groupID:'',hostIDs:['a']})
 h.state.choose(undefined)
 assert.deepEqual(selectionEvents(h).at(-1).args[0],{groupID:'',hostIDs:[]})
})

test('没有可用独立主机时仍展示主机和原因，已有分组内的不可用主机仍在原组',t=>{
 const h=component({...defaults,hosts:[],allHosts:hosts,hostOptions:{group:[hosts[0]]},hostIssues:{a:'主机已停用',b:'SSH 连接未就绪'},ready:true,modelValue:[]});t.after(h.stop)
 const independent=h.state.treeData.value.find(node=>node.hostID==='b')
 assert.equal(independent.disabled,true);assert.equal(independent.children,undefined)
 assert.equal(h.state.treeData.value[0].children[0].hostID,'a')
})

test('不可用原因按当前部署所需能力解释，不读取或回显凭据',()=>{
 const {deploymentHostUnavailableReason:reason}=loadFrontend('../src/utils/deploymentHostAvailability.ts')
 const host={is_active:true,mode:'ssh',capabilities:[{kind:'ssh',status:'ready'}]}
 assert.equal(reason({...host,is_active:false},'script'),'主机已停用')
 assert.equal(reason({...host,capabilities:[]},'script'),'SSH 连接未就绪')
 assert.equal(reason({...host,mode:'local',capabilities:[]},'compose_stack'),'本地执行能力未就绪')
 assert.equal(reason(host,'compose_stack'),'未配置 Docker 能力')
 assert.equal(reason({...host,capabilities:[...host.capabilities,{kind:'docker',status:'unreachable',runtime_id:'runtime'}]},'compose_stack'),'Docker 连接未就绪')
})
