import {infrastructureEvents} from './infraRealtimeHarness.mjs'
import assert from 'node:assert/strict'
import {test} from 'node:test'
import {readFileSync} from 'node:fs'
import * as vue from 'vue'
import * as yaml from 'yaml'
import {parse,compileTemplate} from '@vue/compiler-sfc'
import {loadFrontend,componentHarness} from './acceptanceHarness.mjs'

const helpers=loadFrontend('../src/utils/k3sProvision.ts',{yaml})
const k3dHelpers=loadFrontend('../src/utils/k3dProvision.ts')
const datastoreHelpers=loadFrontend('../src/utils/k3sDatastore.ts',{yaml})
const settle=async()=>{await vue.nextTick();await new Promise(resolve=>setImmediate(resolve));await vue.nextTick()}
const deferred=()=>{let resolve,reject;const promise=new Promise((yes,no)=>{resolve=yes;reject=no});return {promise,resolve,reject}}
const catalog={version:'v1.37.1+k3s1',default_version:'v1.37.1+k3s1',catalog_version:'2026-10-26',sources:['https://docs.k3s.io/cli/server'],server:[],agent:[],installer:[]}
const targetVersion='v1.35.5+k3s1'
const host=id=>({id,name:`Host ${id}`,mode:'ssh',address:`192.0.2.${id}`,is_builtin:false,is_active:true,capabilities:[],credential_configured:true})
const preflightCheck=(status='passed')=>({id:'memory',name:'内存',status,message:status==='failed'?'可用内存不足，请扩容后重试':'满足角色最低要求'})
const preflightReport=(passed=true)=>({checked_at:new Date().toISOString(),passed,checks:[],hosts:[{host_id:'1',host_name:'Host 1',role:'server',hostname:'master-a',passed,checks:[preflightCheck(passed?'passed':'failed')]}]})
const reportFor=body=>({...preflightReport(),hosts:(body.action==='join'?(body.join_host_ids??[]).map(id=>({id,role:body.join_role??'agent'})):[{id:body.server_host_id,role:body.mode==='k3d'?'host':'server'},...(body.mode==='k3d'?[]:(body.agent_host_ids??[]).map(id=>({id,role:'agent'})))]).map(item=>({host_id:item.id,host_name:`Host ${item.id}`,role:item.role,hostname:`node-${item.id}`,passed:true,checks:[preflightCheck()]}))})
const preflightFailure=report=>({message:'前置检查未通过',response:{status:409,data:{code:'k3s_preflight_failed',message:'前置检查未通过',preflight:report}}})
const nativeSources=(download_source='official_cn',system_image_registry='registry.cn-hangzhou.aliyuncs.com')=>({download_source,installer_url:download_source==='official_cn'?'https://rancher-mirror.rancher.cn/k3s/k3s-install.sh':'https://get.k3s.io',artifact_url:download_source==='official_cn'?'https://rancher-mirror.rancher.cn/k3s':'https://github.com/k3s-io/k3s/releases/download',...(download_source==='official_cn'?{mirror:'cn'}:{}),system_image_registry})
const plan=()=>({id:'plan-1',action:'create',sources:nativeSources(),expires_at:new Date(Date.now()+300000).toISOString(),hosts:[{id:'1',name:'Host 1',address:'192.0.2.1',role:'server'}],server_config:'disable: []',agent_config:'',commands:[],warnings:[],preflight:preflightReport()})
const k3dFixtureImage='swr.cn-north-4.myhuaweicloud.com/ddn-k8s/docker.io/rancher/k3s:v1.37.1-k3s1'
const k3dPlan=(config={agents:1,api_port:16443,bind_address:'192.0.2.1'})=>({...plan(),sources:undefined,mode:'k3d',k3d:{...k3dHelpers.defaultK3dConfig(),image:k3dFixtureImage,...config},endpoint:`https://${config.bind_address}:${config.api_port}`,hosts:[{id:'1',name:'Host 1',address:'192.0.2.1',role:'host'}],preflight:{...preflightReport(),hosts:[{...preflightReport().hosts[0],role:'host'}]}})
const permissions=['cluster.create','cluster.execute','cluster.update','cluster.read','kubernetes.node.create']

function harness({action='create',codes=permissions,api={},assumeDetected=true}={}){
  const requests=[],timers=[],mounts=[],unmounts=[],listeners=new Map(),storage={project:'project-a'}
  let previewed
  const auth=vue.reactive({user:{id:'operator',project_id:'project-a'},canAny(required){return Boolean(this.user)&&required.some(code=>codes.includes(code))}})
  const props=vue.reactive({open:false,action,cluster:action==='join'?'cluster-a':'',endpoint:action==='join'?'https://cluster.example:6443':'',hosts:[host('1'),host('2')]})
  const methods={
    getLocalK3dRuntime:async signal=>{requests.push({method:'local-runtime',signal});return {bind_address:'0.0.0.0',api_host:'builder.fixture',architecture:'arm64'}},
    getK3sCatalog:async(cluster,signal)=>{requests.push({method:'catalog',cluster,signal});return cluster?{...catalog,default_version:targetVersion,target_version:targetVersion}:catalog},
    checkK3sPreflight:async(body,signal)=>{requests.push({method:'check',body,signal});return reportFor(body)},
    getLastFailedK3sInstallation:async(cluster,action,signal)=>{requests.push({method:'last-failure',cluster,action,signal});return undefined},
    previewK3sPlan:async(body,signal)=>{
      requests.push({method:'preview',body,signal});previewed=body
      if(body.mode==='k3d')return k3dPlan(body.k3d)
      const sources=nativeSources(body.download_source,body.system_image_registry)
      if(body.action==='join')delete sources.system_image_registry
      return {...plan(),sources}
    },
    startK3sInstallation:async(id,signal)=>{requests.push({method:'start',id,signal});return {id:'run-1',action,mode:previewed?.mode,k3d:previewed?.k3d,status:'pending',hosts:[],logs:''}},
    getK3sInstallation:async(id,signal)=>{requests.push({method:'poll',id,signal});return {id,action,mode:previewed?.mode,k3d:previewed?.k3d,status:'running',hosts:[],logs:'installing'}},
    ...api,
  }
  const realtime=infrastructureEvents()
  const ctx=componentHarness('../src/components/K3sProvisionDrawer.vue',{
    codes,props,modules:{...realtime.modules,vue:{...vue,onMounted:fn=>mounts.push(fn),onBeforeUnmount:fn=>unmounts.push(fn)},'@/api/k3s':methods,'@/utils/k3sProvision':helpers,'@/utils/k3sDatastore':datastoreHelpers,'@/utils/k3dProvision':k3dHelpers,'@/api/infrastructure':{listHosts:async()=>{requests.push({method:'hosts',project:storage.project});return props.hosts}},'@/utils/time':{formatDateTime:String},'@/stores/auth':{useAuthStore:()=>auth}},
    globals:{window:{addEventListener:(name,fn)=>listeners.set(name,fn),removeEventListener:(name,fn)=>{if(listeners.get(name)===fn)listeners.delete(name)}},localStorage:{getItem:()=>storage.project},setTimeout:(fn,delay)=>{fn.delay=delay;timers.push(fn);return timers.length},clearTimeout(){},setInterval(){return 1},clearInterval(){}},
  })
  // 父抽屉逻辑测试模拟镜像子表单已读取到一个国内版本，子表单另有真实加载交互覆盖。
  vue.watch(()=>ctx.state.form.mode,mode=>{if(mode==='k3d'){if(!ctx.state.form.k3d.image)ctx.state.form.k3d.image=k3dFixtureImage;ctx.state.k3dImageReady.value=true}},{flush:'sync'})
  mounts.forEach(fn=>fn())
  // k3d 计划/执行用例使用已检测夹具；原生流程不注入检测结果。
  const preview=ctx.state.preview
  ctx.state.preview=()=>{
    if(assumeDetected&&ctx.state.isK3d.value&&ctx.state.canCheck.value){ctx.state.preflight.value=reportFor(ctx.state.input());ctx.state.checkedInput.value=ctx.state.signature.value;ctx.state.checkedContext.value=ctx.state.context.value}
    return preview()
  }
  return {...ctx,realtime,auth,props,requests,timers,listeners,storage,stop(){unmounts.forEach(fn=>fn());ctx.stop()},async open(){props.open=true;await settle()},ready(){Object.assign(ctx.state.form,{name:'Production',server_host_id:action==='create'?'1':'',worker_host_ids:action==='create'?['1']:[],join_host_ids:action==='join'?['2']:[]})}}
}

test('K3s 参数目录按用途和搜索词筛选，默认值保留 false、0 和独立数组',()=>{
  const options=[{name:'secrets-encryption',label:'加密',description:'保护 Secret',group:'安全',type:'boolean',default:false},{name:'etcd-expose-metrics',label:'指标',description:'etcd 指标',group:'存储',type:'boolean',default:false}]
  assert.deepEqual(helpers.k3sOptionGroups(options,'SECRET').map(group=>group.name),['安全'])
  assert.equal(helpers.k3sDefaultValue(options[0]),false)
  assert.equal(helpers.k3sDefaultValue({type:'integer',default:0}),0)
  const list={type:'string[]',default:['a']},value=helpers.k3sDefaultValue(list);value.push('b');assert.deepEqual(list.default,['a'])
  assert.equal(helpers.k3sOptionDefaultText({type:'boolean',default:false}),'关闭')
})

test('覆盖 YAML 允许 false 和空列表，拒绝重复键、未知范围和非对象',()=>{
  helpers.validateK3sOverrides('server:\n  disable: []\n  secrets-encryption: false\nagent:\n  node-label: []')
  for(const text of ['server: 1','server: []','- server','server: {}\nserver: {}','unexpected: {}'])assert.throws(()=>helpers.validateK3sOverrides(text))
})

test('安装主机只显示启用的远程主机，已有 Kubernetes 关联与缺少凭据分别说明',()=>{
  assert.deepEqual(helpers.availableK3sHosts([host('1'),{...host('2'),is_active:false},{...host('3'),mode:'local'},{...host('4'),is_builtin:true}]).map(item=>item.id),['1'])
  assert.match(helpers.k3sHostDisabledReason({...host('1'),credential_configured:false}),/凭据/)
  assert.match(helpers.k3sHostDisabledReason({...host('1'),capabilities:[{kind:'kubernetes',runtime_id:'c'}]}),/已关联/)
})

test('主机回填只补空值，控制平面和Worker任一入口可先选，同机只提交一次安装',async()=>{
  const ctx=harness({assumeDetected:false})
  try{
    await ctx.open();ctx.state.form.name='Single node'
    ctx.state.serverHostSelection.value='1';await settle()
    assert.deepEqual(ctx.state.workerHostSelection.value,['1'])
    assert.equal(ctx.state.agentOptions.value.find(option=>option.value==='1').disabled,false)
    await ctx.state.checkPreflight();assert.equal(ctx.state.canPreview.value,true)
    let payload=ctx.requests.find(item=>item.method==='check').body
    assert.equal(payload.server_host_id,'1');assert.deepEqual(payload.agent_host_ids,[])
    assert.deepEqual(ctx.state.selectedHosts.value.map(item=>item.id),['1'])
    ctx.state.serverHostSelection.value='2';await settle()
    assert.deepEqual(ctx.state.workerHostSelection.value,['1'],'已填Worker不再跟随控制平面改变')
    assert.equal(ctx.state.preflight.value,undefined)
    assert.deepEqual(ctx.state.input().agent_host_ids,['1'])
    ctx.state.workerHostSelection.value=[];await settle()
    assert.equal(ctx.state.form.server_host_id,'2','清空Worker不清空已选控制平面')
    ctx.state.serverHostSelection.value='';await settle();assert.equal(ctx.state.canCheck.value,false)
    ctx.state.workerHostSelection.value=['1'];await settle()
    assert.equal(ctx.state.form.server_host_id,'1');assert.deepEqual(ctx.state.workerHostSelection.value,['1'])
    await ctx.state.checkPreflight();await ctx.state.preview()
    payload=ctx.requests.find(item=>item.method==='preview').body
    assert.equal(payload.server_host_id,'1');assert.deepEqual(payload.agent_host_ids,[])
    assert.equal(ctx.requests.some(item=>item.method==='start'),false)
  }finally{ctx.stop()}
})

test('确认角色按最终配置展示：Server 默认兼任 Worker，显式禁用 Agent 时只显示 Master',()=>{
  const server={id:'1',name:'Host 1',role:'server'}
  const both=['控制平面（Master）','工作节点（Worker）'],master=['控制平面（Master）']
  assert.deepEqual(helpers.k3sPlanHostRoleLabels(server),both)
  assert.deepEqual(helpers.k3sPlanHostRoleLabels(server,'disable-agent: false'),both)
  assert.deepEqual(helpers.k3sPlanHostRoleLabels(server,'disable-agent: true'),master)
  assert.deepEqual(helpers.k3sPlanHostRoleLabels({...server,config:'disable-agent: false'},'disable-agent: true'),both,'主机最终配置优先')
  assert.deepEqual(helpers.k3sPlanHostRoleLabels({...server,config:'disable-agent: true'},'disable-agent: false'),master)
  for(const config of ['disable-agent: [','disable-agent: true\ndisable-agent: false','- invalid','null'])assert.deepEqual(helpers.k3sPlanHostRoleLabels({...server,config}),master,'无法确认配置时不伪造 Worker')
  assert.deepEqual(helpers.k3sPlanHostRoleLabels({...server,role:'agent'}),['工作节点（Worker）'])
})

test('确认页同时展示同机双角色及独立 Worker，不增加重复 Agent 安装，k3d 仍只显示宿主机',async()=>{
  const payloads=[],ctx=harness({api:{previewK3sPlan:async body=>{payloads.push(body);return body.mode==='k3d'?k3dPlan(body.k3d):({...plan(),hosts:[...plan().hosts,...body.agent_host_ids.map(id=>({...host(id),role:'agent'}))]})}}})
  try{
    await ctx.open();ctx.ready();await ctx.state.preview()
    assert.deepEqual(ctx.state.reviewHosts.value.map(host=>[host.id,host.roleLabels]),[['1',['控制平面（Master）','工作节点（Worker）']]])
    assert.deepEqual(payloads[0].agent_host_ids,[])
    ctx.state.plan.value=undefined;ctx.state.workerHostSelection.value=['2'];await settle();await ctx.state.preview()
    assert.deepEqual(ctx.state.reviewHosts.value.map(host=>[host.id,host.roleLabels]),[['1',['控制平面（Master）','工作节点（Worker）']],['2',['工作节点（Worker）']]])
    assert.deepEqual(payloads.at(-1).agent_host_ids,['2'])
    ctx.state.form.mode='k3d';await settle();ctx.ready();await settle();await ctx.state.preview()
    assert.deepEqual(ctx.state.reviewHosts.value.map(host=>host.roleLabels),[['k8s.k3dHost']])
    assert.equal(ctx.requests.some(request=>request.method==='start'),false)
  }finally{ctx.stop()}
})

test('A/A回填后用户改为A/B即分别保留，再改控制平面、删除Worker或切换模式均不覆盖',async()=>{
  const ctx=harness()
  try{
    await ctx.open();ctx.state.serverHostSelection.value='1';await settle()
    assert.deepEqual(ctx.state.workerHostSelection.value,['1'])
    ctx.state.workerHostSelection.value=['2'];await settle()
    assert.equal(ctx.state.form.server_host_id,'1');assert.deepEqual(ctx.state.workerHostSelection.value,['2'])
    assert.deepEqual(ctx.state.input().agent_host_ids,['2'])
    ctx.state.serverHostSelection.value='2';await settle()
    assert.deepEqual(ctx.state.workerHostSelection.value,['2']);assert.deepEqual(ctx.state.input().agent_host_ids,[])
    ctx.state.serverHostSelection.value='1';await settle()
    assert.deepEqual(ctx.state.workerHostSelection.value,['2']);assert.deepEqual(ctx.state.input().agent_host_ids,['2'])
    ctx.state.workerHostSelection.value=['1','2','2'];await settle()
    assert.deepEqual(ctx.state.input().agent_host_ids,['2'])
    ctx.state.workerHostSelection.value=['2'];await settle()
    assert.equal(ctx.state.form.server_host_id,'1','移除同名Worker不替换控制平面')
    ctx.state.form.mode='k3d';await settle();ctx.state.serverHostSelection.value='2';await settle()
    assert.equal('agent_host_ids' in ctx.state.input(),false)
    ctx.state.form.mode='native';await settle()
    assert.equal(ctx.state.form.server_host_id,'1');assert.deepEqual(ctx.state.workerHostSelection.value,['2'])
    ctx.state.workerHostSelection.value=[];await settle()
    ctx.state.form.profile='custom';await settle()
    assert.deepEqual(ctx.state.workerHostSelection.value,[],'其他配置变化不重新补齐手动清空的输入框')
    ctx.state.serverHostSelection.value='2';await settle()
    assert.deepEqual(ctx.state.workerHostSelection.value,['2'],'再次选择时仅补空值')
  }finally{ctx.stop()}
})

test('先选Worker同样只补空控制平面，用户修改两侧后不再互相替换',async()=>{
  const ctx=harness()
  try{
    await ctx.open();ctx.state.workerHostSelection.value=['2','1','1'];await settle()
    assert.equal(ctx.state.form.server_host_id,'2')
    assert.deepEqual(ctx.state.workerHostSelection.value,['2','1'])
    assert.deepEqual(ctx.state.input().agent_host_ids,['1'])
    ctx.state.workerHostSelection.value=['1'];await settle()
    assert.equal(ctx.state.form.server_host_id,'2');assert.deepEqual(ctx.state.input().agent_host_ids,['1'])
    ctx.state.serverHostSelection.value='1';await settle()
    assert.deepEqual(ctx.state.workerHostSelection.value,['1'])
    ctx.state.serverHostSelection.value='';await settle()
    assert.deepEqual(ctx.state.workerHostSelection.value,['1'])
    ctx.state.workerHostSelection.value=['2'];await settle()
    assert.equal(ctx.state.form.server_host_id,'2','重新选择时允许补空控制平面')
  }finally{ctx.stop()}
})

test('自定义禁用Server Agent保留纯控制平面，切换配置不再追加用户未选Worker',async()=>{
  const ctx=harness()
  try{
    await ctx.open();ctx.ready();ctx.state.form.profile='custom';ctx.state.form.server_options={'disable-agent':true};await settle()
    assert.equal(ctx.state.serverRunsAgent.value,false);assert.deepEqual(ctx.state.workerHostSelection.value,[])
    assert.equal(ctx.state.agentOptions.value.some(option=>option.value==='1'),false)
    ctx.state.workerHostSelection.value=['2'];await settle()
    assert.equal(ctx.state.form.server_host_id,'1');assert.deepEqual(ctx.state.input().agent_host_ids,['2'])
    ctx.state.form.overrides='server:\n  disable-agent: false';await settle()
    assert.deepEqual(ctx.state.workerHostSelection.value,['2'])
    ctx.state.form.overrides='server:\n  disable-agent: null';await settle()
    assert.equal(ctx.state.serverRunsAgent.value,true)
    ctx.state.form.overrides='server:\n  disable-agent: true';await settle()
    assert.deepEqual(ctx.state.workerHostSelection.value,['2'])
    ctx.state.form.profile='default';await settle()
    assert.deepEqual(ctx.state.workerHostSelection.value,['2'])
    assert.deepEqual(ctx.state.input().server_options,{})
  }finally{ctx.stop()}
})

test('新建与重开表单默认国内来源，显式来源选择保持独立，加入节点继续继承集群镜像仓库',async()=>{
  for(const action of ['create','join']){
    const ctx=harness({action})
    try{
      await ctx.open();ctx.ready()
      assert.equal(ctx.state.form.download_source,'official_cn')
      assert.equal(ctx.state.input().system_image_registry,action==='create'?'registry.cn-hangzhou.aliyuncs.com':undefined)
      ctx.state.form.download_source='official';assert.equal(ctx.state.input().download_source,'official');ctx.state.form.profile='custom';await settle();assert.equal(ctx.state.form.download_source,'official');ctx.state.form.download_source='official_cn';ctx.state.form.system_image_source='official'
      assert.equal(ctx.state.input().download_source,'official_cn')
      ctx.state.form.profile='custom';await settle();assert.equal(ctx.state.input().download_source,'official_cn')
      ctx.state.form.profile='default';await settle();await ctx.state.preview()
      assert.equal(ctx.requests.find(item=>item.method==='preview').body.download_source,'official_cn')
      assert.equal(ctx.state.plan.value.sources.installer_url,'https://rancher-mirror.rancher.cn/k3s/k3s-install.sh')
      assert.equal(ctx.state.plan.value.sources.artifact_url,'https://rancher-mirror.rancher.cn/k3s')
      assert.equal(ctx.requests.some(item=>['check','start'].includes(item.method)),false)
      assert.equal(ctx.state.input().system_image_registry,action==='create'?'':undefined)
      ctx.props.open=false;await settle();ctx.props.open=true;await settle()
      assert.equal(ctx.state.form.download_source,'official_cn')
      assert.equal(ctx.state.form.system_image_source,'community_cn')
      assert.equal(ctx.state.plan.value,undefined)
    }finally{ctx.stop()}
  }
})

test('原生安装表单删除重复说明卡片，保留实际版本配置与确认信息',()=>{
  const source=readFileSync(new URL('../src/components/K3sProvisionDrawer.vue',import.meta.url),'utf8')
  const {descriptor,errors}=parse(source)
  assert.deepEqual(errors,[])
  assert.deepEqual(compileTemplate({source:descriptor.template.content,filename:'K3sProvisionDrawer.vue',id:'native-k3s-install'}).errors,[])
  assert.doesNotMatch(descriptor.template.content,/nativeInstallTitle|nativeInstallHint|nativeInstallConfirmTitle|nativeInstallConfirmHint/)
  assert.doesNotMatch(descriptor.template.content,/default-install|nativeRuntimeHint|serverWorkerHint|使用 K3s 默认配置|确认目标和配置后，直接执行/)
  assert.match(descriptor.template.content,/<template v-if="form.profile==='custom'&&catalog">/)
})

test('原生安装不要求Docker主机能力，默认不注入运行时参数且保留官方自选cri-dockerd',async()=>{
  const ctx=harness({api:{getK3sCatalog:async()=>({...catalog,server:[{name:'docker',type:'boolean',default:false}]})}})
  try{
    await ctx.open();ctx.ready();assert.deepEqual(ctx.props.hosts[0].capabilities,[])
    assert.equal(ctx.state.hostOptions.value.find(item=>item.value==='1').disabled,false)
    assert.equal(ctx.state.canCheck.value,true);await ctx.state.preview()
    const input=ctx.requests.find(item=>item.method==='preview').body
    assert.deepEqual(input.server_options,{});assert.deepEqual(input.agent_options,{});assert.deepEqual(input.installer,{})
    ctx.state.form.profile='custom';ctx.state.form.server_options={docker:true};await settle()
    assert.equal(ctx.state.serverOptionChoices.value.find(item=>item.name==='docker').unsupported_reason,undefined)
    assert.deepEqual(ctx.state.input().server_options,{docker:true})
  }finally{ctx.stop()}
})

test('官方主机命令预览不触发安装或容器回退，确认仅提交计划ID且受理不冒充成功',async()=>{
  const commands=['curl --fail --location https://get.k3s.io -o /tmp/edo-k3s-install.sh\nsudo env INSTALL_K3S_VERSION=v1.37.1+k3s1 sh /tmp/edo-k3s-install.sh server --config /etc/rancher/k3s/config.yaml']
  const starts=[],pending=deferred(),ctx=harness({api:{previewK3sPlan:async()=>({...plan(),sources:nativeSources('official',''),commands}),startK3sInstallation:(id,signal)=>{starts.push({id,signal});return pending.promise}}})
  try{
    await ctx.open();ctx.ready();Object.assign(ctx.state.form,{download_source:'official',system_image_source:'official'});await ctx.state.preview()
    assert.deepEqual(ctx.state.plan.value.commands,commands);assert.deepEqual(starts,[])
    const source=readFileSync(new URL('../src/components/K3sProvisionDrawer.vue',import.meta.url),'utf8')
    assert.match(source,/v-for="\(command,index\) in plan.commands"[^>]*>\{\{ command \}\}/)
    const saving=ctx.state.execute();await ctx.state.execute();assert.equal(starts.length,1)
    assert.equal(starts[0].id,'plan-1');assert.equal(starts[0].signal.aborted,false)
    pending.resolve({id:'native-install-1',action:'create',status:'pending',hosts:[],logs:''});await saving
    assert.equal(ctx.state.installation.value.status,'pending')
    assert.ok(!ctx.events.some(event=>['created','completed'].includes(event.name)))
    assert.ok(!ctx.requests.some(item=>/docker|k3d|container/i.test(item.method)))
  }finally{ctx.stop()}
})

test('原生创建仍要求全部动作权限，deployment.read可替代cluster.read而不放宽写权限',async()=>{
  const required=['cluster.create','cluster.execute','cluster.update','cluster.read']
  for(const missing of required){
    const ctx=harness({codes:permissions.filter(code=>code!==missing)})
    try{await ctx.open();ctx.ready();assert.equal(ctx.state.canExecute.value,false,missing);await ctx.state.preview();assert.ok(!ctx.requests.some(item=>item.method==='preview'),missing)}finally{ctx.stop()}
  }
  const ctx=harness({codes:[...permissions.filter(code=>code!=='cluster.read'),'deployment.read']})
  try{await ctx.open();ctx.ready();assert.equal(ctx.state.canExecute.value,true);await ctx.state.preview();assert.equal(ctx.requests.filter(item=>item.method==='preview').length,1)}finally{ctx.stop()}
})

test('创建提供原生与k3d模式，k3d只发送单宿主和容器配置，切换分别保留草稿',async()=>{
  const ctx=harness()
  try{
    await ctx.open();ctx.ready();assert.equal(ctx.state.form.mode,'native')
    Object.assign(ctx.state.form,{name:'Native draft',worker_host_ids:['2'],profile:'custom',server_options:{disable:['traefik']},agent_options:{'node-label':['worker']},installer:{version:'v1.37.1+k3s1'},overrides:'server:\n  disable: []',endpoint:'https://native.example:6443'})
    ctx.state.form.mode='k3d';await settle();Object.assign(ctx.state.form,{name:'Container draft',server_host_id:'1'});await settle()
    assert.equal(ctx.state.form.k3d.bind_address,'192.0.2.1');assert.equal(ctx.state.form.k3d.agents,1);assert.equal(ctx.state.form.k3d.api_port,16443)
    ctx.state.form.k3d.agents=3;await ctx.state.preview()
    const payload=ctx.requests.find(item=>item.method==='preview').body
    assert.deepEqual(payload,{action:'create',mode:'k3d',name:'Container draft',server_host_id:'1',profile:'default',endpoint:'https://192.0.2.1:16443',k3d:{...k3dHelpers.defaultK3dConfig(),image:k3dFixtureImage,agents:3,api_port:16443,bind_address:'192.0.2.1'}})
    assert.equal(ctx.state.showServerOptions.value,false);assert.equal(ctx.state.showAgentOptions.value,false);assert.deepEqual(ctx.state.selectedHosts.value.map(host=>host.id),['1'])
    ctx.state.form.mode='native';await settle();assert.equal(ctx.state.plan.value,undefined);assert.equal(ctx.state.form.name,'Native draft');assert.deepEqual(ctx.state.form.worker_host_ids,['2'])
    assert.deepEqual(ctx.state.form.server_options,{disable:['traefik']});assert.equal(ctx.state.form.endpoint,'https://native.example:6443');assert.equal(ctx.state.input().mode,'native');assert.equal('k3d' in ctx.state.input(),false)
    ctx.state.form.mode='k3d';await settle();assert.equal(ctx.state.form.name,'Container draft');assert.equal(ctx.state.form.k3d.agents,3)
  }finally{ctx.stop()}
})

test('加入节点固定原生模式，不允许切换字段泄漏k3d或绕过原生参数',async()=>{
  const ctx=harness({action:'join'})
  try{
    await ctx.open();ctx.ready();ctx.state.form.mode='k3d';ctx.state.form.k3d.agents=8;await settle();await ctx.state.preview()
    const payload=ctx.requests.find(item=>item.method==='preview').body
    assert.equal(payload.mode,'native');assert.equal('k3d' in payload,false);assert.equal(ctx.state.isK3d.value,false);assert.equal(ctx.state.showAgentOptions.value,true)
    const source=readFileSync(new URL('../src/components/K3sProvisionDrawer.vue',import.meta.url),'utf8')
    assert.match(source,/<a-form-item v-if="action==='create'" :label="t\('k8s.installMode'\)"/)
  }finally{ctx.stop()}
})

test('k3d资源默认值可编辑，修改使检测失效，确认使用资源快照且切换模式保留草稿',async()=>{
  const ctx=harness({assumeDetected:false})
  try{
    await ctx.open();ctx.state.form.mode='k3d';await settle();ctx.ready();await settle()
    assert.deepEqual(ctx.state.form.k3d.server_resources,{cpu_millis:2000,memory_mib:2048})
    assert.deepEqual(ctx.state.form.k3d.worker_resources,{cpu_millis:1000,memory_mib:1024})
    await ctx.state.checkPreflight();assert.equal(ctx.state.canPreview.value,true)
    ctx.state.setK3dCPU('server_resources',1.751);ctx.state.form.k3d.server_resources.memory_mib=3072
    ctx.state.setK3dCPU('worker_resources',0.625);ctx.state.form.k3d.worker_resources.memory_mib=768
    await settle();assert.equal(ctx.state.canPreview.value,false);assert.equal(ctx.state.preflight.value,undefined)
    await ctx.state.checkPreflight();await ctx.state.preview()
    const payload=ctx.requests.find(item=>item.method==='preview').body
    assert.deepEqual(payload.k3d.server_resources,{cpu_millis:1751,memory_mib:3072})
    assert.deepEqual(payload.k3d.worker_resources,{cpu_millis:625,memory_mib:768})
    assert.deepEqual(ctx.state.k3dConfig.value.server_resources,payload.k3d.server_resources)
    assert.equal(ctx.state.planModeValid.value,true)
    ctx.state.form.k3d.server_resources.memory_mib=4096;await settle()
    assert.equal(ctx.state.plan.value,undefined);assert.equal(payload.k3d.server_resources.memory_mib,3072,'编辑不能改写已提交的资源值')
    ctx.state.form.mode='native';await settle();ctx.state.form.mode='k3d';await settle()
    assert.deepEqual(ctx.state.form.k3d.server_resources,{cpu_millis:1751,memory_mib:4096})
    assert.deepEqual(ctx.state.form.k3d.worker_resources,{cpu_millis:625,memory_mib:768})
    ctx.state.form.k3d.agents=0;await settle();assert.equal(ctx.state.canCheck.value,true)
    ctx.state.form.k3d.agents=2;await settle();assert.equal(ctx.state.form.k3d.worker_resources.memory_mib,768)
  }finally{ctx.stop()}
})

test('k3d缺失、零值和不受支持的资源不能检测或预览，并显示具体原因',async()=>{
  const ctx=harness({assumeDetected:false})
  try{
    await ctx.open();ctx.state.form.mode='k3d';await settle();ctx.ready();await settle()
    for(const role of ['server_resources','worker_resources']){
      for(const [field,value] of [['cpu_millis',null],['cpu_millis',0],['cpu_millis',9],['cpu_millis',10.5],['cpu_millis',Infinity],['memory_mib',null],['memory_mib',0],['memory_mib',5],['memory_mib',8.5]]){
        const previous=ctx.state.form.k3d[role][field];ctx.state.form.k3d[role][field]=value;await settle()
        assert.equal(ctx.state.canCheck.value,false,`${role}.${field}=${value}`)
        assert.match(ctx.state.k3dResourceErrors.value[role],field==='cpu_millis'?/CPU/:/内存/)
        await ctx.state.checkPreflight();await ctx.state.preview()
        ctx.state.form.k3d[role][field]=previous;await settle()
      }
    }
    assert.ok(!ctx.requests.some(item=>['check','preview','start'].includes(item.method)))
    ctx.state.setK3dCPU('server_resources',null);assert.equal(ctx.state.canCheck.value,false)
    ctx.state.setK3dCPU('server_resources',2);assert.equal(ctx.state.canCheck.value,true)
  }finally{ctx.stop()}
})

test('k3d地址必须显式IP且节点数端口有界，域名SSH地址不猜NAS网卡，零worker可用',async()=>{
  const ctx=harness()
  try{
    await ctx.open();ctx.props.hosts[0].address='nas-forward.example';ctx.state.form.mode='k3d';await settle();ctx.ready();await settle()
    assert.equal(ctx.state.form.k3d.bind_address,'');assert.equal(ctx.state.canCheck.value,false)
    for(const address of ['0.0.0.0','127.0.0.1','::1','nas.example','192.0.2.1:16443']){ctx.state.form.k3d.bind_address=address;assert.equal(ctx.state.canCheck.value,false,address)}
    ctx.state.form.k3d.bind_address='192.168.10.24'
    for(const [key,value] of [['agents',-1],['agents',9],['agents',1.5],['api_port',0],['api_port',1],['api_port',1023],['api_port',65536]]){
      const previous=ctx.state.form.k3d[key];ctx.state.form.k3d[key]=value;assert.equal(ctx.state.canCheck.value,false,`${key}=${value}`);ctx.state.form.k3d[key]=previous
    }
    ctx.state.form.k3d.agents=0;ctx.state.form.k3d.api_port=1024;assert.equal(ctx.state.canCheck.value,true);await ctx.state.preview()
    assert.equal(ctx.requests.find(item=>item.method==='preview').body.k3d.agents,0)
    assert.equal(ctx.requests.find(item=>item.method==='preview').body.k3d.api_port,1024)
  }finally{ctx.stop()}
})

test('切换模式取消旧预览并清除计划，切回相同草稿也不接受旧响应',async()=>{
  const pending=deferred(),ctx=harness({api:{previewK3sPlan:()=>pending.promise}})
  try{
    await ctx.open();ctx.ready();const waiting=ctx.state.preview(),old=ctx.state.input()
    ctx.state.form.mode='k3d';await settle();assert.equal(ctx.state.busy.value,false);assert.equal(ctx.state.plan.value,undefined)
    ctx.state.form.mode='native';await settle();assert.deepEqual(ctx.state.input(),old)
    pending.resolve(plan());await waiting;assert.equal(ctx.state.plan.value,undefined)
  }finally{ctx.stop()}
})

test('k3d预览必须回显正确模式、单宿主和完整配置，旧native或不完整响应不允许确认',async()=>{
  for(const response of [plan(),{...k3dPlan(),k3d:undefined},{...k3dPlan(),hosts:[]},{...k3dPlan(),hosts:[...k3dPlan().hosts,...k3dPlan().hosts]},{...k3dPlan(),hosts:[{...k3dPlan().hosts[0],id:'wrong-host'}]},{...k3dPlan(),hosts:[{...k3dPlan().hosts[0],role:'server'}]},{...k3dPlan(),endpoint:'https://wrong.example:16443'},k3dPlan({agents:7,api_port:16443,bind_address:'192.0.2.1'}),{...k3dPlan(),k3d:{...k3dPlan().k3d,server_resources:undefined}},k3dPlan({...k3dPlan().k3d,server_resources:{cpu_millis:3000,memory_mib:2048}}),k3dPlan({...k3dPlan().k3d,worker_resources:{cpu_millis:1000,memory_mib:4096}})]){
    const ctx=harness({api:{previewK3sPlan:async()=>response}})
    try{await ctx.open();ctx.state.form.mode='k3d';await settle();ctx.ready();await settle();await ctx.state.preview();assert.equal(ctx.state.plan.value,undefined);assert.equal(ctx.state.error.value,'k8s.installModeMismatch');await ctx.state.execute();assert.ok(!ctx.requests.some(item=>item.method==='start'))}finally{ctx.stop()}
  }
})

test('k3d接受host角色预检但不绕过失败项，确认使用plan ID且安装显示服务端模式',async()=>{
  const ctx=harness()
  try{
    await ctx.open();ctx.state.form.mode='k3d';await settle();ctx.ready();await settle();await ctx.state.preview()
    assert.equal(ctx.state.planPreflightPassed.value,true);assert.equal(ctx.state.planModeValid.value,true);assert.equal(ctx.state.displayMode.value,'k3d');assert.equal(ctx.state.k3dConfig.value.agents,1)
    ctx.state.plan.value.preflight.hosts[0].checks[0].status='failed';await ctx.state.execute();assert.ok(!ctx.requests.some(item=>item.method==='start'))
    ctx.state.plan.value.preflight.hosts[0].checks[0].status='passed';await ctx.state.execute()
    assert.equal(ctx.requests.find(item=>item.method==='start').id,'plan-1');assert.equal(ctx.state.installation.value.status,'pending');assert.equal(ctx.state.displayMode.value,'k3d')
    assert.ok(!ctx.events.some(event=>event.name==='created'))
    const report=componentHarness('../src/components/K3sPreflightReport.vue',{props:{report:k3dPlan().preflight},modules:{'@/utils/time':{formatDateTime:String},'@/stores/hostTerminals':{terminalActorContext:()=>''}},globals:{localStorage:{getItem:()=>''}}})
    try{assert.equal(report.state.groups.value[0].name,k3dPlan().preflight.hosts[0].host_name);assert.equal(report.state.failedGroups.value.length,0)}finally{report.stop()}
  }finally{ctx.stop()}
})

test('历史缺少mode按native显示，k3d详情只显示服务端容器数量，不沿用当前草稿',async()=>{
  const ctx=harness()
  try{
    await ctx.open();ctx.state.form.mode='k3d';await settle();ctx.state.form.k3d.agents=8
    ctx.state.installation.value={id:'legacy',status:'succeeded'};assert.equal(ctx.state.displayMode.value,'native');assert.equal(ctx.state.currentStep.value,2);assert.equal(ctx.state.k3dConfig.value,undefined)
    ctx.state.installation.value={id:'k3d-run',mode:'k3d',k3d:{agents:2,api_port:17443,bind_address:'192.168.10.24'},status:'succeeded'}
    assert.equal(ctx.state.displayMode.value,'k3d');assert.equal(ctx.state.currentStep.value,3);assert.equal(ctx.state.k3dConfig.value.agents,2);assert.equal(ctx.state.k3dConfig.value.api_port,17443)
    ctx.state.form.mode='native';await settle();ctx.state.configureAgain();assert.equal(ctx.state.form.mode,'k3d');assert.equal(ctx.state.installation.value,undefined)
  }finally{ctx.stop()}
})

test('原生配置以只读折叠YAML展示，k3d不渲染原生配置，目标版本仅加入时显示',()=>{
  const {descriptor}=parse(readFileSync(new URL('../src/components/K3sProvisionDrawer.vue',import.meta.url),'utf8'))
  const elements=[]
  function visit(node,ancestors=[]){if(node.type===1)elements.push({node,ancestors});for(const child of node.children??[])visit(child,[...ancestors,node])}
  visit(descriptor.template.ast)
  const yaml=elements.filter(({node})=>node.tag==='YamlCodeEditor')
  assert.equal(yaml.length,4)
  for(const {node,ancestors} of yaml){
    for(const flag of ['readonly','collapsible','default-collapsed','fullscreen'])assert.ok(node.props.some(prop=>prop.type===6&&prop.name===flag),flag)
    assert.ok(ancestors.some(parent=>parent.props?.some(prop=>prop.type===7&&prop.name==='if'&&prop.exp.content==="displayMode==='native'")))
    assert.equal(node.props.some(prop=>prop.type===7&&prop.name==='on'&&prop.arg?.content==='update:modelValue'),false)
  }
  const target=elements.map(item=>item.node).find(node=>node.tag==='div'&&node.children?.some(child=>child.tag==='dt'&&child.children?.some(text=>text.content==='目标集群版本')))
  assert.equal(target.props.find(prop=>prop.type===7&&prop.name==='if').exp.content,"action==='join'&&plan.target_version")
})

test('K3s安装角色明确区分Master和Worker，未知值不推断为工作节点',()=>{
  assert.equal(helpers.k3sHostRoleLabel('server'),'控制平面（Master）')
  assert.equal(helpers.k3sHostRoleLabel('agent'),'工作节点（Worker）')
  assert.equal(helpers.k3sHostRoleLabel(undefined),'节点')
})

test('添加Master需要明确Server凭据并发送统一join字段，创建流程保持原字段',async()=>{
  const ctx=harness({action:'join'}),created=harness()
  try{
    await ctx.open();assert.equal(ctx.state.form.join_role,'agent')
    ctx.state.form.join_role='server';await settle();ctx.state.form.join_host_ids=['1']
    assert.equal(ctx.state.canCheck.value,false);ctx.state.form.server_token='   ';assert.equal(ctx.state.canCheck.value,false)
    ctx.state.form.server_token='K10fixture-ca::server-fixture-password';assert.equal(ctx.state.canCheck.value,true)
    await ctx.state.preview();const request=ctx.requests.find(item=>item.method==='preview').body
    assert.equal(request.join_role,'server');assert.deepEqual(request.join_host_ids,['1']);assert.equal(request.server_token,'K10fixture-ca::server-fixture-password')
    assert.equal('agent_host_ids' in request,false);assert.equal('server_host_id' in request,false)
    assert.equal(ctx.state.showServerOptions.value,true);assert.equal(ctx.state.showAgentOptions.value,false);assert.equal(ctx.state.defaultVersion.value,targetVersion)
    await created.open();created.ready();created.state.form.server_token='must-not-send';created.state.form.join_host_ids=['2'];await created.state.preview()
    const create=created.requests.find(item=>item.method==='preview').body
    assert.equal(create.server_host_id,'1');assert.deepEqual(create.agent_host_ids,[]);assert.equal('join_role' in create,false);assert.equal('join_host_ids' in create,false);assert.equal('server_token' in create,false)
  }finally{ctx.stop();created.stop()}
})

test('Worker不发送Server凭据或隐藏控制平面参数，Master不发送工作节点参数',async()=>{
  for(const role of ['agent','server']){
    const ctx=harness({action:'join'});try{
      await ctx.open();ctx.state.form.join_role=role;await settle();ctx.state.form.join_host_ids=['2'];ctx.state.form.profile='custom';ctx.state.form.server_token='fixture-server-credential'
      ctx.state.form.server_options={'node-label':['master-only']};ctx.state.form.agent_options={'node-label':['worker-only']};await settle();await ctx.state.preview()
      const request=ctx.requests.find(item=>item.method==='preview').body
      assert.deepEqual(request.server_options,role==='server'?{'node-label':['master-only']}:{})
      assert.deepEqual(request.agent_options,role==='agent'?{'node-label':['worker-only']}:{})
      assert.equal('server_token' in request,role==='server')
    }finally{ctx.stop()}
  }
})

test('Master选项目录标明禁止初始化与拆分控制平面，覆盖配置按当前角色校验',async()=>{
  const ctx=harness({action:'join',api:{getK3sCatalog:async()=>({...catalog,default_version:targetVersion,target_version:targetVersion,server:[{name:'cluster-init'},{name:'disable-agent'},{name:'node-label'}]})}})
  try{
    await ctx.open();ctx.state.form.join_role='server';await settle()
    assert.ok(ctx.state.serverOptionChoices.value.find(item=>item.name==='cluster-init').unsupported_reason)
    assert.ok(ctx.state.serverOptionChoices.value.find(item=>item.name==='disable-agent').unsupported_reason)
    assert.equal(ctx.state.serverOptionChoices.value.find(item=>item.name==='node-label').unsupported_reason,undefined)
    assert.match(ctx.state.overridesPlaceholder.value,/^server:/);assert.doesNotMatch(ctx.state.overridesPlaceholder.value,/^agent:/m)
    helpers.validateK3sOverrides('server:\n  node-label: [master]\ninstaller:\n  version: v1.35.5+k3s1','server')
    assert.throws(()=>helpers.validateK3sOverrides('agent:\n  node-label: [worker]','server'),/仅接受 server/)
    assert.throws(()=>helpers.validateK3sOverrides('server:\n  disable: []','agent'),/仅接受 agent/)
  }finally{ctx.stop()}
})

test('添加Master禁用原始组件参数并拒绝非空YAML，创建和Worker规则不变',async()=>{
  const names=['etcd-arg','kube-apiserver-arg','kube-controller-manager-arg','kube-scheduler-arg','kube-cloud-controller-manager-arg','kube-controller-arg','kube-cloud-controller-arg']
  const options=names.map(name=>({name,type:'string[]',description:'原始参数'}))
  const create=harness({api:{getK3sCatalog:async()=>({...catalog,server:options})}})
  const join=harness({action:'join',api:{getK3sCatalog:async()=>({...catalog,server:options})}})
  try{
    await create.open();assert.ok(create.state.serverOptionChoices.value.every(option=>!option.unsupported_reason))
    await join.open();join.state.form.join_role='server';await settle()
    for(const name of names){
      assert.match(join.state.serverOptionChoices.value.find(option=>option.name===name).unsupported_reason,/原始参数覆盖目标集群/)
      assert.throws(()=>helpers.validateK3sOverrides(`server:\n  ${name}: [unsafe=value]`,'server'),/成员、认证、TLS/)
      assert.doesNotThrow(()=>helpers.validateK3sOverrides(`server:\n  ${name}: [custom=value]`))
      assert.doesNotThrow(()=>helpers.validateK3sOverrides(`agent:\n  ${name}: [custom=value]`,'agent'))
      assert.doesNotThrow(()=>helpers.validateK3sOverrides(`server:\n  ${name}: []`,'server'))
      assert.doesNotThrow(()=>helpers.validateK3sOverrides(`server:\n  ${name}: null`,'server'))
    }
    assert.equal(join.state.serverOptionChoices.value.some(option=>option.name==='cloud-controller-manager-arg'),false)
    join.state.form.join_host_ids=['1'];join.state.form.server_token='fixture-server-credential';join.state.form.profile='custom'
    for(const name of [...names,'cloud-controller-manager-arg']){
      join.state.form.overrides=`server:\n  ${name}: [unsafe=value]`;await settle();await join.state.preview()
      assert.equal(join.requests.some(item=>item.method==='preview'),false,name);assert.match(join.state.error.value,/原始参数/)
    }
  }finally{create.stop();join.stop()}
})

test('切换节点角色清理目标主机、凭据、自定义参数与旧计划',async()=>{
  const ctx=harness({action:'join'});try{
    await ctx.open();ctx.state.form.join_role='server';await settle();Object.assign(ctx.state.form,{join_host_ids:['1'],server_token:'fixture-server-credential',profile:'custom',server_options:{'node-label':['master']},overrides:'server:\n  node-label: [master]'})
    await settle();await ctx.state.preview();assert.ok(ctx.state.plan.value)
    ctx.state.form.join_role='agent';await settle()
    assert.equal(ctx.state.form.server_token,'');assert.deepEqual(ctx.state.form.join_host_ids,[]);assert.deepEqual(ctx.state.form.server_options,{});assert.deepEqual(ctx.state.form.agent_options,{});assert.equal(ctx.state.form.overrides,'')
    assert.equal(ctx.state.plan.value,undefined);assert.equal(ctx.state.visiblePreflight.value,undefined);assert.equal(ctx.state.optionTab.value,'agent')
  }finally{ctx.stop()}
})

test('Master凭据在关闭、项目或集群切换、权限撤销和卸载后清空',async()=>{
  for(const change of ['close','project','cluster','permission','unmount']){
    const ctx=harness({action:'join'});try{
      await ctx.open();ctx.state.form.join_role='server';await settle();ctx.state.form.server_token='fixture-server-credential'
      if(change==='close')ctx.props.open=false
      if(change==='project'){ctx.storage.project='project-b';ctx.listeners.get('edo:projects-changed')?.({type:'edo:projects-changed'})}
      if(change==='cluster')ctx.props.cluster='cluster-b'
      if(change==='permission')ctx.auth.user=null
      if(change==='unmount')ctx.stop()
      await settle();assert.equal(ctx.state.form.server_token,'',change)
    }finally{ctx.stop()}
  }
})

test('角色切换后的迟到Master预览不能恢复旧计划，任务接收后清除凭据',async()=>{
  const pending=deferred(),ctx=harness({action:'join',api:{previewK3sPlan:()=>pending.promise}})
  const accepted=harness({action:'join'})
  try{
    await ctx.open();ctx.state.form.join_role='server';await settle();ctx.state.form.join_host_ids=['1'];ctx.state.form.server_token='fixture-server-credential';await settle()
    const operation=ctx.state.preview();ctx.state.form.join_role='agent';await settle();pending.resolve(plan());await operation
    assert.equal(ctx.state.plan.value,undefined);await ctx.state.execute();assert.equal(ctx.requests.some(item=>item.method==='start'),false)
    await accepted.open();accepted.state.form.join_role='server';await settle();accepted.state.form.join_host_ids=['1'];accepted.state.form.server_token='fixture-server-credential';await settle();await accepted.state.preview();await accepted.state.execute()
    assert.ok(accepted.state.installation.value);assert.equal(accepted.state.form.server_token,'')
  }finally{ctx.stop();accepted.stop()}
})

test('Master与Worker的加入批次均不超过20台，凭据只通过密码控件输入',async()=>{
  for(const role of ['agent','server']){const ctx=harness({action:'join'});try{await ctx.open();ctx.state.form.join_role=role;await settle();ctx.state.form.server_token='fixture-server-credential';ctx.state.form.join_host_ids=Array.from({length:21},(_,index)=>String(index));assert.equal(ctx.state.canCheck.value,false);await ctx.state.preview();assert.equal(ctx.requests.some(item=>item.method==='preview'),false)}finally{ctx.stop()}}
  const source=readFileSync(new URL('../src/components/K3sProvisionDrawer.vue',import.meta.url),'utf8')
  assert.match(source,/<a-input-password v-model:value="form.server_token"/);assert.doesNotMatch(source,/\{\{\s*form.server_token\s*\}\}/)
  assert.match(source,/SQLite、外置数据存储或无法确认的目标会被阻断/)
})

test('Master每计划只能单台逐次加入，Worker保留多选并仍发送数组',async()=>{
  const ctx=harness({action:'join'})
  try{
    await ctx.open();ctx.state.form.join_role='server';await settle();ctx.state.form.server_token='fixture-server-credential'
    ctx.state.form.join_host_ids=['1','2'];assert.equal(ctx.state.canCheck.value,false);await ctx.state.preview();assert.equal(ctx.requests.some(item=>item.method==='preview'),false)
    ctx.state.joinHostSelection.value='1';assert.deepEqual(ctx.state.form.join_host_ids,['1']);assert.equal(ctx.state.canCheck.value,true);await ctx.state.preview();assert.deepEqual(ctx.requests.find(item=>item.method==='preview').body.join_host_ids,['1'])
    ctx.state.form.join_role='agent';await settle();ctx.state.joinHostSelection.value=['1','2'];assert.deepEqual(ctx.state.form.join_host_ids,['1','2']);assert.equal(ctx.state.canCheck.value,true);await ctx.state.preview();assert.deepEqual(ctx.requests.filter(item=>item.method==='preview').at(-1).body.join_host_ids,['1','2'])
    const source=readFileSync(new URL('../src/components/K3sProvisionDrawer.vue',import.meta.url),'utf8');assert.match(source,/Master 每个计划仅加入 1 台/)
  }finally{ctx.stop()}
})

test('默认安装不提交隐藏的自定义参数；自定义参数和覆盖文本完整进入预览',async()=>{
  const ctx=harness();try{
    await ctx.open();ctx.ready();ctx.state.form.server_options={'secrets-encryption':false};ctx.state.form.overrides='server:\n  disable: []'
    await ctx.state.preview();let payload=ctx.requests.find(item=>item.method==='preview').body
    assert.deepEqual(payload.server_options,{});assert.deepEqual(payload.installer,{});assert.equal(payload.overrides,'')
    ctx.state.form.profile='custom';ctx.state.form.installer={version:'v1.37.1+k3s1',channel:'',INSTALL_K3S_BIN_DIR:'/opt/bin'};await settle();assert.equal(ctx.state.plan.value,undefined)
    await ctx.state.preview();payload=ctx.requests.filter(item=>item.method==='preview').at(-1).body
    assert.deepEqual(payload.server_options,{'secrets-encryption':false});assert.equal(payload.overrides,'server:\n  disable: []')
    assert.deepEqual(payload.installer,{version:'v1.37.1+k3s1',INSTALL_K3S_BIN_DIR:'/opt/bin'})
  }finally{ctx.stop()}
})

test('国内源默认勾选官方系统镜像参数，取消勾选与切换安装方式保留明确选择，自定义空前缀阻断',async()=>{
  const ctx=harness()
  try{
    await ctx.open();ctx.ready()
    assert.equal(ctx.state.useSystemImageRegistry.value,true)
    assert.equal(ctx.state.input().system_image_registry,'registry.cn-hangzhou.aliyuncs.com')
    assert.equal(ctx.state.input().download_source,'official_cn')
    assert.equal(ctx.state.canPreview.value,true)
    await ctx.state.preview();assert.equal(ctx.state.planSourceValid.value,true)
    assert.equal(ctx.requests.find(item=>item.method==='preview').body.system_image_registry,'registry.cn-hangzhou.aliyuncs.com')
    assert.equal(ctx.state.plan.value.sources.system_image_registry,'registry.cn-hangzhou.aliyuncs.com')
    ctx.state.form.profile='custom';await settle()
    assert.equal(ctx.state.plan.value,undefined);assert.equal(ctx.state.canPreview.value,true)
    assert.equal(ctx.state.input().download_source,'official_cn')
    assert.equal(ctx.state.input().system_image_registry,'registry.cn-hangzhou.aliyuncs.com')
    ctx.state.form.download_source='official'
    assert.equal(ctx.state.useSystemImageRegistry.value,false)
    assert.equal(ctx.state.input().system_image_registry,'')
    ctx.state.form.download_source='official_cn'
    assert.equal(ctx.state.useSystemImageRegistry.value,true)
    assert.equal(ctx.state.input().system_image_registry,'registry.cn-hangzhou.aliyuncs.com')
    ctx.state.useSystemImageRegistry.value=false;await settle()
    assert.equal(ctx.state.input().system_image_registry,'')
    ctx.state.form.profile='default';await settle();assert.equal(ctx.state.useSystemImageRegistry.value,false)
    await ctx.state.preview();assert.equal(ctx.state.plan.value.sources.system_image_registry,'')
    ctx.state.useSystemImageRegistry.value=true;await settle()
    assert.equal(ctx.state.input().system_image_registry,'registry.cn-hangzhou.aliyuncs.com')
    ctx.state.form.system_image_source='custom'
    assert.equal(ctx.state.canPreview.value,false)
    ctx.state.form.profile='default';await settle();assert.equal(ctx.state.canPreview.value,false)
    ctx.state.form.custom_system_image_registry=' registry.example.com:5000/team '
    assert.equal(ctx.state.input().system_image_registry,'registry.example.com:5000/team')
    ctx.state.form.download_source='official';await settle()
    assert.equal(ctx.state.input().system_image_registry,'registry.example.com:5000/team','自定义前缀不被默认值覆盖')
    await ctx.state.preview();assert.equal(ctx.state.planSourceValid.value,true)
    ctx.state.form.system_image_source='official';await settle()
    assert.equal(ctx.state.input().system_image_registry,'')
    ctx.state.form.profile='custom';await settle();assert.equal(ctx.state.input().system_image_registry,'')
  }finally{ctx.stop()}
})

test('加入Master和Worker均能选国内下载源，但默认与自定义都不发送顶层系统镜像源',async()=>{
  for(const role of ['agent','server'])for(const profile of ['default','custom']){
    const ctx=harness({action:'join'})
    try{
      await ctx.open();ctx.state.form.join_role=role;await settle();ctx.ready()
      Object.assign(ctx.state.form,{profile,server_token:role==='server'?'explicit-test-token':'',download_source:'official_cn',system_image_source:'custom',custom_system_image_registry:'must-not-send.example/team'})
      const input=ctx.state.input()
      assert.equal(input.download_source,'official_cn')
      assert.equal(Object.hasOwn(input,'system_image_registry'),false)
      await ctx.state.preview()
      assert.equal(ctx.state.planSourceValid.value,true)
      assert.equal(ctx.state.sourceFacts.value.find(item=>item.label==='k8s.systemImageSource').value,'k8s.systemImageInheritedUnrecorded')
    }finally{ctx.stop()}
  }
})

test('仅新建时系统镜像高级选项由常规控件管理，加入Master保留原有高级校验入口',async()=>{
  for(const action of ['create','join']){
    const ctx=harness({action,api:{getK3sCatalog:async()=>({...catalog,server:[{name:'system-default-registry',type:'string'}]})}})
    try{
      await ctx.open();ctx.state.form.join_role='server';await settle()
      assert.equal(Boolean(ctx.state.serverOptionChoices.value[0].managed),action==='create')
    }finally{ctx.stop()}
  }
})

test('下载源和系统镜像源往返切换均取消旧预检，旧成功或失败不能恢复计划',async()=>{
  for(const field of ['download_source','system_image_source','custom_system_image_registry'])for(const failure of [false,true]){
    const pending=deferred(),signals=[]
    const ctx=harness({api:{previewK3sPlan:(_,signal)=>{signals.push(signal);return pending.promise}}})
    try{
      await ctx.open();ctx.ready();ctx.state.form.profile='custom'
      if(field==='custom_system_image_registry')Object.assign(ctx.state.form,{system_image_source:'custom',custom_system_image_registry:'one.example/team'})
      const previous=ctx.state.form[field],request=ctx.state.preview()
      assert.equal(ctx.state.busy.value,true)
      ctx.state.form[field]=field==='download_source'?(previous==='official_cn'?'official':'official_cn'):field==='system_image_source'?(previous==='community_cn'?'official':'community_cn'):'two.example/team'
      assert.equal(signals[0].aborted,true)
      assert.equal(ctx.state.busy.value,false)
      ctx.state.form[field]=previous
      if(failure)pending.reject(preflightFailure(preflightReport(false)))
      else pending.resolve({...plan(),sources:nativeSources('official',field==='custom_system_image_registry'?'one.example/team':'')})
      await request;await settle()
      assert.equal(ctx.state.plan.value,undefined)
      assert.equal(ctx.state.visiblePreflight.value,undefined)
      assert.equal(ctx.state.error.value,'')
      await ctx.state.execute()
      assert.ok(!ctx.requests.some(item=>item.method==='start'))
    }finally{ctx.stop()}
  }
})

test('k3d完全省略原生来源字段并隔离草稿，切回native恢复明确来源选择',async()=>{
  const ctx=harness()
  try{
    await ctx.open();ctx.ready()
    Object.assign(ctx.state.form,{profile:'custom',download_source:'official_cn',system_image_source:'community_cn'})
    ctx.state.form.mode='k3d';await settle();ctx.ready();await settle()
    Object.assign(ctx.state.form,{download_source:'official_cn',system_image_source:'custom',custom_system_image_registry:'hidden.example/team'})
    const input=ctx.state.input()
    assert.equal(Object.hasOwn(input,'download_source'),false)
    assert.equal(Object.hasOwn(input,'system_image_registry'),false)
    await ctx.state.preview()
    assert.equal(ctx.state.planSourceValid.value,true)
    ctx.state.form.mode='native';await settle()
    assert.equal(ctx.state.plan.value,undefined)
    assert.equal(ctx.state.form.download_source,'official_cn')
    assert.equal(ctx.state.form.system_image_source,'community_cn')
    assert.equal(ctx.state.input().system_image_registry,'registry.cn-hangzhou.aliyuncs.com')
  }finally{ctx.stop()}
})

test('原生计划来源缺失或与选择不符不能确认，完整的服务端来源才可执行',async()=>{
  const selected=nativeSources()
  for(const sources of [undefined,{...selected,download_source:'official'},{...selected,installer_url:''},{...selected,artifact_url:''},{...selected,system_image_registry:'other.example'}]){
    const ctx=harness({api:{previewK3sPlan:async()=>({...plan(),sources})}})
    try{
      await ctx.open();ctx.ready();await ctx.state.preview()
      assert.equal(ctx.state.plan.value,undefined)
      assert.equal(ctx.state.error.value,'k8s.installSourceMismatch')
      ctx.state.plan.value={...plan(),sources}
      assert.equal(ctx.state.planSourceValid.value,false)
      await ctx.state.execute()
      assert.ok(!ctx.requests.some(item=>item.method==='start'))
    }finally{ctx.stop()}
  }
  const ctx=harness()
  try{
    await ctx.open();ctx.ready();await ctx.state.preview();await ctx.state.execute()
    assert.equal(ctx.requests.find(item=>item.method==='start').id,'plan-1')
  }finally{ctx.stop()}
})

test('计划和执行结果仅展示冻结来源，旧记录未记录且加入继承不伪造为官方',async()=>{
  for(const action of ['create','join']){
    const ctx=harness({action})
    try{
      await ctx.open();ctx.ready();await ctx.state.preview()
      assert.equal(ctx.state.frozenSources.value.download_source,'official_cn')
      const sources=nativeSources('official_cn','frozen.example/team')
      ctx.state.installation.value={id:'recorded-run',status:'succeeded',sources}
      Object.assign(ctx.state.form,{download_source:'official',system_image_source:'official',custom_system_image_registry:''})
      assert.deepEqual(ctx.state.frozenSources.value,sources)
      assert.equal(ctx.state.sourceFacts.value.find(item=>item.label==='k8s.systemImageSource').value,'frozen.example/team')
      assert.equal(ctx.state.sourceFacts.value.find(item=>item.key==='installer_url').value,sources.installer_url)
      assert.equal(ctx.state.sourceFacts.value.some(item=>['download_source','mirror'].includes(item.key)),false)
      ctx.state.installation.value={id:'old-run',status:'succeeded'}
      assert.equal(ctx.state.frozenSources.value,undefined)
      assert.equal(ctx.state.sourceFacts.value.find(item=>item.key==='installer_url').value,'k8s.sourceNotRecorded')
      assert.equal(ctx.state.sourceFacts.value.find(item=>item.label==='k8s.systemImageSource').value,action==='join'?'k8s.systemImageInheritedUnrecorded':'k8s.sourceNotRecorded')
    }finally{ctx.stop()}
  }
})

test('原生两种安装方式均可选择下载与系统镜像源，中英文语义区分两类来源',()=>{
  const source=readFileSync(new URL('../src/components/K3sProvisionDrawer.vue',import.meta.url),'utf8')
  const {descriptor}=parse(source)
  assert.deepEqual(compileTemplate({source:descriptor.template.content,filename:'K3sProvisionDrawer.vue',id:'k3s-sources'}).errors,[])
  assert.match(source,/<div class="form-columns source-options">/)
  assert.match(source,/<a-form-item :label="t\('k8s.systemImageSource'\)"/)
  assert.match(source,/v-model:checked="useSystemImageRegistry"/)
  assert.match(source,/v-if="useSystemImageRegistry" v-model:value="form.system_image_source"/)
  assert.match(source,/v-else :value="t\('k8s.systemImageInherited'\)" disabled/)
  for(const facts of ['summarySourceFacts','downloadSourceFacts','sourceFacts'])assert.ok(source.includes(`v-for="fact in ${facts}"`))
  const {kubernetesZh:zh,kubernetesEn:en}=loadFrontend('../src/locales/kubernetes.ts')
  for(const key of ['installDownloadSource','downloadOfficial','downloadOfficialCn','systemImageSource','useSystemImageRegistry','systemImageRegistryOptOut','systemImageOfficial','systemImageCommunityCn','systemImageCustom','systemImagePrefixHint','systemImageJoinHint','sourceIndependentHint','sourceNotRecorded','installSourceMismatch']){
    assert.equal(typeof zh[key],'string',key);assert.equal(typeof en[key],'string',key)
  }
  assert.doesNotMatch(source,/downloadSourceHint|选择安装脚本与 K3s 二进制的下载来源/)
  assert.match(zh.sourceIndependentHint,/仍使用官方/)
})

test('创建默认使用目录版本，加入旧集群默认跟随目标精确版本，参数目录基线保持独立',async()=>{
  for(const action of ['create','join']){
    const ctx=harness({action})
    try{
      await ctx.open();const expected=action==='join'?targetVersion:catalog.version
      assert.equal(ctx.requests.find(item=>item.method==='catalog').cluster,action==='join'?'cluster-a':'')
      assert.equal(ctx.state.defaultVersion.value,expected);assert.equal(ctx.state.catalog.value.version,catalog.version)
      ctx.state.form.profile='custom';await settle()
      assert.match(ctx.state.overridesPlaceholder.value,new RegExp(expected.replaceAll('+','\\+').replaceAll('.','\\.')))
      assert.equal(Boolean(ctx.state.versionMismatch.value),action==='join')
      assert.equal(ctx.state.input().installer.version,undefined)
      ctx.state.form.installer.version=catalog.version;assert.equal(Boolean(ctx.state.versionMismatch.value),false)
    }finally{ctx.stop()}
  }
  const template=readFileSync(new URL('../src/components/K3sProvisionDrawer.vue',import.meta.url),'utf8')
  assert.doesNotMatch(template,/安装版本：\{\{ defaultVersion \}\}/)
  assert.match(template,/:placeholder="defaultVersion"/)
  assert.match(template,/参数基于 \{\{ catalog.version \}\}/)
  assert.match(template,/加入节点必须固定精确版本，不能仅填写通道/)
})

test('预览显示服务端确认的最终安装版本和目标版本，覆盖选择不沿用表单默认猜测',async()=>{
  for(const action of ['create','join']){
    const finalVersion=action==='join'?'v1.35.4+k3s1':'v1.36.2+k3s1'
    const ctx=harness({action,api:{previewK3sPlan:async()=>({...plan(),action,version:finalVersion,...(action==='join'?{target_version:targetVersion}:{})})}})
    try{
      await ctx.open();ctx.ready();if(action==='join')ctx.state.form.join_host_ids=['2']
      ctx.state.form.profile='custom';ctx.state.form.overrides=`installer:\n  version: ${finalVersion}`;await settle();await ctx.state.preview()
      assert.equal(ctx.state.plan.value.version,finalVersion)
      assert.equal(ctx.state.plan.value.target_version,action==='join'?targetVersion:undefined)
      assert.notEqual(ctx.state.plan.value.version,ctx.state.defaultVersion.value)
    }finally{ctx.stop()}
  }
  const template=readFileSync(new URL('../src/components/K3sProvisionDrawer.vue',import.meta.url),'utf8')
  assert.match(template,/v-if="plan.version"><dt>安装版本<\/dt><dd><code>\{\{ plan.version \}\}/)
  assert.match(template,/v-if="action==='join'&&plan.target_version"><dt>目标集群版本<\/dt>/)
})

test('参数目录读取只为加入节点传递 cluster_id 并保留取消信号',async()=>{
  const requests=[],api=loadFrontend('../src/api/k3s.ts',{'@/api/client':{__esModule:true,default:{get:async(path,options)=>{requests.push({path,options});return {data:catalog}}}}})
  const controller=new AbortController()
  await api.getK3sCatalog('',controller.signal);await api.getK3sCatalog('cluster/a',controller.signal)
  assert.deepEqual(requests.map(item=>item.options.params),[{}, {cluster_id:'cluster/a'}])
  assert.ok(requests.every(item=>item.path==='/kubernetes/k3s/options'&&item.options.signal===controller.signal))
})

test('自定义 YAML 无效时不调用预览，调整主机保留独立Worker并在请求中排除同机重复安装',async()=>{
  const ctx=harness();try{
    await ctx.open();ctx.ready();ctx.state.form.profile='custom';ctx.state.form.overrides='server: []';await settle();await ctx.state.preview()
    assert.equal(ctx.requests.some(item=>item.method==='preview'),false);assert.match(ctx.state.error.value,/YAML 对象/)
    ctx.state.form.server_host_id='';await settle();ctx.state.form.worker_host_ids=['1','2'];ctx.state.form.server_host_id='1';await settle();assert.deepEqual(ctx.state.input().agent_host_ids,['2']);assert.equal(ctx.state.form.endpoint,'');assert.equal(ctx.state.endpointPlaceholder.value,'https://192.0.2.1:6443')
    ctx.state.form.server_host_id='2';await settle();assert.deepEqual(ctx.state.workerHostSelection.value,['1','2']);assert.deepEqual(ctx.state.input().agent_host_ids,['1']);assert.equal(ctx.state.form.endpoint,'');assert.equal(ctx.state.endpointPlaceholder.value,'https://192.0.2.2:6443')
  }finally{ctx.stop()}
})

test('自定义监听端口与 YAML 覆盖由预览解析，自动地址不作为手动 6443 传给后端',async()=>{
  const ctx=harness();try{
    await ctx.open();ctx.ready();ctx.state.form.profile='custom';ctx.state.form.server_options={'https-listen-port':7443};await settle()
    assert.equal(ctx.state.endpointPlaceholder.value,'https://192.0.2.1:7443');assert.equal(ctx.state.input().endpoint,'')
    ctx.state.form.overrides='server:\n  https-listen-port: 8443';assert.equal(ctx.state.endpointPlaceholder.value,'https://192.0.2.1:8443');await ctx.state.preview()
    assert.equal(ctx.requests.find(item=>item.method==='preview').body.endpoint,'')
    ctx.state.form.endpoint='https://proxy.example:6443';ctx.state.form.server_host_id='2';await settle()
    assert.equal(ctx.state.input().endpoint,'https://proxy.example:6443')
    assert.equal(helpers.k3sAutomaticEndpoint({...host('1'),address:'2001:db8::1'},{'https-listen-port':7443}),'https://[2001:db8::1]:7443')
    assert.equal(helpers.k3sAutomaticEndpoint(host('1'),{'https-listen-port':7443},'server:\n  https-listen-port: null'),'https://192.0.2.1:6443')
  }finally{ctx.stop()}
})

test('配置变更和关闭后返回的预览不覆盖新状态，过期计划不能开始安装',async()=>{
  const pending=deferred(),ctx=harness({api:{previewK3sPlan:()=>pending.promise}});try{
    await ctx.open();ctx.ready();const request=ctx.state.preview();ctx.state.form.name='Changed';pending.resolve(plan());await request;assert.equal(ctx.state.plan.value,undefined)
    ctx.state.plan.value={...plan(),expires_at:new Date(Date.now()-1000).toISOString()};ctx.state.now.value=Date.now();await ctx.state.execute();assert.equal(ctx.requests.some(item=>item.method==='start'),false)
  }finally{ctx.stop()}
  const late=deferred(),closed=harness({api:{previewK3sPlan:()=>late.promise}});try{
    await closed.open();closed.ready();const request=closed.state.preview();closed.props.open=false;await settle();late.resolve(plan());await request;assert.equal(closed.state.plan.value,undefined)
  }finally{closed.stop()}
})

test('节点安装使用当前集群，选择工作节点是必要条件，缺少执行或关联权限不能预览',async()=>{
  const ctx=harness({action:'join'});try{
    await ctx.open();assert.equal(ctx.state.canCheck.value,false);ctx.state.form.join_host_ids=['2'];assert.equal(ctx.state.canCheck.value,true)
    await ctx.state.preview();const payload=ctx.requests.find(item=>item.method==='preview').body
    assert.equal(payload.action,'join');assert.equal(payload.cluster_id,'cluster-a');assert.equal(payload.join_role,'agent');assert.deepEqual(payload.join_host_ids,['2']);assert.equal('server_host_id' in payload,false);assert.equal('agent_host_ids' in payload,false);assert.equal('server_token' in payload,false)
  }finally{ctx.stop()}
  for(const missing of ['cluster.execute','cluster.update']){
    const denied=harness({codes:permissions.filter(code=>code!==missing)});try{await denied.open();denied.ready();await denied.state.preview();assert.equal(denied.requests.some(item=>item.method==='preview'),false)}finally{denied.stop()}
  }
})

test('前置检查失败展示逐主机阻断报告，不创建可执行计划，配置变化后清空结果',async()=>{
  const report=preflightReport(false),ctx=harness({api:{previewK3sPlan:async()=>{throw preflightFailure(report)}}})
  try{
    await ctx.open();ctx.ready();await settle();await ctx.state.preview()
    assert.deepEqual(ctx.state.visiblePreflight.value,report);assert.equal(ctx.state.plan.value,undefined)
    assert.match(ctx.state.error.value,/前置检查/);await ctx.state.execute()
    assert.equal(ctx.requests.some(item=>item.method==='start'),false)
    ctx.state.form.worker_host_ids=['2'];await settle();assert.equal(ctx.state.visiblePreflight.value,undefined)
    assert.equal(ctx.state.error.value,'')
  }finally{ctx.stop()}
})

test('迟到的预检失败不能覆盖修改后的主机、项目或已关闭的配置',async()=>{
  for(const change of ['host','project','close']){
    const pending=deferred(),ctx=harness({api:{previewK3sPlan:()=>pending.promise}})
    try{
      await ctx.open();ctx.ready();await settle();const request=ctx.state.preview()
      if(change==='host')ctx.state.form.server_host_id='2'
      if(change==='project')ctx.storage.project='project-b'
      if(change==='close')ctx.props.open=false
      await settle();pending.reject(preflightFailure(preflightReport(false)));await request;await settle()
      assert.equal(ctx.state.visiblePreflight.value,undefined,change);assert.equal(ctx.state.plan.value,undefined,change)
      assert.equal(ctx.state.error.value,'',change)
    }finally{ctx.stop()}
  }
})

test('k3d缺失、不完整或有阻断的旧预检不能开始安装，提示项允许已通过的计划执行',async()=>{
  const ctx=harness()
  try{
    await ctx.open();ctx.state.form.mode='k3d';await settle();ctx.ready();ctx.state.form.k3d.bind_address='192.0.2.1';await settle()
    const invalid=[undefined,{}, {...preflightReport(),hosts:[]}, {...preflightReport(),checked_at:'invalid'}, {...preflightReport(),checks:[preflightCheck('failed')]}, {...preflightReport(),hosts:[{...preflightReport().hosts[0],passed:false}]}, {...preflightReport(),hosts:[{...preflightReport().hosts[0],checks:[preflightCheck('failed')]}]}]
    for(const report of invalid){
      ctx.state.plan.value={...k3dPlan(),preflight:report};assert.equal(ctx.state.planPreflightPassed.value,false)
      await ctx.state.execute();assert.equal(ctx.requests.some(item=>item.method==='start'),false)
    }
    const report=reportFor(ctx.state.input());report.hosts[0].checks.push({...preflightCheck('warning'),id:'swap',name:'Swap',message:'Swap 已开启，请核对 kubelet 配置'})
    ctx.state.plan.value={...k3dPlan(),preflight:report};assert.equal(ctx.state.planPreflightPassed.value,true)
    await ctx.state.execute();assert.equal(ctx.requests.filter(item=>item.method==='start').length,1)
  }finally{ctx.stop()}
})

test('开始安装时的预检冲突返回配置页显示新报告，重新检查前不能重用旧计划',async()=>{
  const report={...preflightReport(false),hosts:[{...preflightReport(false).hosts[0],role:'host'}]},ctx=harness({api:{startK3sInstallation:async()=>{throw preflightFailure(report)}}})
  try{
    await ctx.open();ctx.state.form.mode='k3d';await settle();ctx.ready();ctx.state.form.k3d.bind_address='192.0.2.1';await settle();await ctx.state.preview();assert.equal(ctx.state.planPreflightPassed.value,true)
    await ctx.state.execute();assert.equal(ctx.state.plan.value,undefined);assert.deepEqual(ctx.state.visiblePreflight.value,report)
    assert.equal(ctx.state.installation.value,undefined);assert.equal(ctx.state.planPreflightPassed.value,false)
    await ctx.state.execute();assert.equal(ctx.state.installation.value,undefined)
    ctx.auth.user=null;await settle();assert.equal(ctx.state.visiblePreflight.value,undefined)
  }finally{ctx.stop()}
})

test('报告只按准确主机保留不满足项，不展示通过和警告明细',()=>{
  const report=preflightReport(false)
  report.checks=[{id:'target',name:'目标集群',status:'passed',message:'集群版本已核对'}]
  report.hosts.push({host_id:'2',host_name:'Host 2',role:'agent',hostname:'worker-a',passed:true,checks:[preflightCheck('warning')]})
  const ctx=componentHarness('../src/components/K3sPreflightReport.vue',{props:{report},modules:{'@/utils/time':{formatDateTime:String},'@/stores/hostTerminals':{terminalActorContext:()=>''}},globals:{localStorage:{getItem:()=>''}}})
  try{
    assert.equal(ctx.state.failed.value,1);assert.equal(ctx.state.failedGroups.value.length,1)
    assert.equal(ctx.state.failedGroups.value[0].name,report.hosts[0].host_name)
    assert.match(ctx.state.failedGroups.value[0].checks[0].message,/扩容/)
    assert.equal(ctx.state.failedGroups.value[0].checks.every(check=>check.status==='failed'),true)
  }finally{ctx.stop()}
})

test('预检预览沿用取消信号并给多主机检查预留请求预算',async()=>{
  const requests=[],api=loadFrontend('../src/api/k3s.ts',{'@/api/client':{__esModule:true,default:{post:async(path,body,options)=>{requests.push({path,body,options});return {data:plan()}}}}})
  const controller=new AbortController(),body={action:'create'}
  await api.previewK3sPlan(body,controller.signal)
  assert.equal(requests[0].options.signal,controller.signal);assert.equal(requests[0].options.timeout,180000)
})

test('原生配置可直接生成确认计划，生成计划不检测也不自动开始安装',async()=>{
  const ctx=harness({assumeDetected:false})
  try{
    await ctx.open();ctx.ready();assert.equal(ctx.state.currentStep.value,0)
    assert.equal(ctx.state.canPreview.value,true)
    await ctx.state.preview();assert.ok(ctx.state.plan.value);assert.equal(ctx.state.currentStep.value,1)
    assert.equal(ctx.requests.some(item=>['check','start'].includes(item.method)),false)
    ctx.state.plan.value.preflight=undefined
    assert.equal(ctx.state.planPreflightPassed.value,true)
    await ctx.state.execute();assert.equal(ctx.state.currentStep.value,2)
    assert.equal(ctx.requests.filter(item=>item.method==='start').length,1)
    assert.equal(ctx.requests.some(item=>item.method==='check'),false)
  }finally{ctx.stop()}
})

test('独立安装前检测只请求报告，通过后才允许单独生成计划，检测不创建任务',async()=>{
  for(const mode of ['k3d']){
    const ctx=harness({assumeDetected:false})
    try{
      await ctx.open();ctx.ready();ctx.state.form.mode=mode;await settle();ctx.ready()
      if(mode==='k3d')ctx.state.form.k3d.bind_address='192.0.2.1'
      assert.equal(ctx.state.canCheck.value,true);assert.equal(ctx.state.canPreview.value,false)
      await ctx.state.preview();assert.equal(ctx.requests.some(item=>item.method==='preview'),false)
      await ctx.state.checkPreflight();assert.equal(ctx.state.preflight.value.passed,true);assert.equal(ctx.state.canPreview.value,true);assert.equal(ctx.state.currentStep.value,1)
      assert.equal(ctx.requests.filter(item=>item.method==='check').length,1);assert.equal(ctx.requests.find(item=>item.method==='check').body.mode,mode)
      assert.equal(ctx.state.plan.value,undefined);assert.equal(ctx.state.installation.value,undefined);assert.equal(ctx.requests.some(item=>['preview','start'].includes(item.method)),false)
      await ctx.state.preview();assert.ok(ctx.state.plan.value);assert.equal(ctx.state.currentStep.value,2);assert.equal(ctx.requests.filter(item=>item.method==='preview').length,1);assert.equal(ctx.requests.some(item=>item.method==='start'),false)
    }finally{ctx.stop()}
  }
})

test('k3d检测不满足即阻断计划，警告不冒充不满足，重新检测也不会自动修复或安装',async()=>{
  let failed=true
  const ctx=harness({assumeDetected:false,api:{checkK3sPreflight:async body=>{const report=reportFor(body);report.passed=!failed;report.hosts[0].passed=!failed;report.hosts[0].checks=[preflightCheck(failed?'failed':'warning')];return report}}})
  try{
    await ctx.open();ctx.state.form.mode='k3d';await settle();ctx.ready();ctx.state.form.k3d.bind_address='192.0.2.1';await ctx.state.checkPreflight();assert.equal(ctx.state.preflight.value.passed,false);assert.equal(ctx.state.canPreview.value,false)
    await ctx.state.preview();await ctx.state.execute();assert.equal(ctx.requests.some(item=>['preview','start'].includes(item.method)),false)
    failed=false;await ctx.state.checkPreflight();assert.equal(ctx.state.canPreview.value,true);assert.equal(ctx.state.preflight.value.hosts[0].checks[0].status,'warning');assert.equal(ctx.state.plan.value,undefined)
  }finally{ctx.stop()}
})

test('检测绑定主机、参数、来源与模式，任意配置变化使旧诊断和计划失效但原生不依赖诊断',async()=>{
  const ctx=harness({assumeDetected:false})
  try{
    await ctx.open();ctx.ready();ctx.state.form.profile='custom'
    for(const change of [()=>{ctx.state.form.name='Changed'},()=>{ctx.state.form.server_host_id='2'},()=>{ctx.state.form.download_source='official'},()=>{ctx.state.useSystemImageRegistry.value=!ctx.state.useSystemImageRegistry.value},()=>{ctx.state.form.installer={INSTALL_K3S_VERSION:'v1.36.0+k3s1'}},()=>{ctx.state.form.server_options={'node-label':['environment=test']}}]){
      await ctx.state.checkPreflight();assert.equal(ctx.state.canPreview.value,true)
      change();await settle();assert.equal(ctx.state.preflight.value,undefined);assert.equal(ctx.state.canPreview.value,true);assert.equal(ctx.state.plan.value,undefined)
    }
    await ctx.state.checkPreflight();ctx.state.form.mode='k3d';await settle();assert.equal(ctx.state.preflight.value,undefined);assert.equal(ctx.state.checkedInput.value,'');assert.equal(ctx.state.canPreview.value,false)
    ctx.state.form.mode='native';await settle();assert.equal(ctx.state.canPreview.value,true)
  }finally{ctx.stop()}
})

test('独立检测结果核对准确主机和角色，不接受空检查、错目标、重复或损坏报告',async()=>{
  const reports=[undefined,{...preflightReport(),checked_at:'invalid'}, {...preflightReport(),hosts:[]}, {...preflightReport(),hosts:[{...preflightReport().hosts[0],host_id:'other'}]}, {...preflightReport(),hosts:[{...preflightReport().hosts[0],role:'host'}]}, {...preflightReport(),hosts:[preflightReport().hosts[0],preflightReport().hosts[0]]}, {...preflightReport(),hosts:[{...preflightReport().hosts[0],checks:[]}]}]
  for(const report of reports){
    const ctx=harness({assumeDetected:false,api:{checkK3sPreflight:async()=>report}})
    try{await ctx.open();ctx.ready();await ctx.state.checkPreflight();assert.equal(ctx.state.reportPassed(ctx.state.preflight.value),false);assert.equal(ctx.state.error.value,'安装前检测结果不完整，请重新检测。');assert.equal(ctx.state.plan.value,undefined)}finally{ctx.stop()}
  }
})

test('检测请求中可关闭取消，快速重试和关闭后的迟到结果不创建计划或恢复旧报告',async()=>{
  const pending=deferred(),ctx=harness({assumeDetected:false,api:{checkK3sPreflight:(body,signal)=>{ctx.requests.push({method:'check',body,signal});return pending.promise}}})
  try{
    await ctx.open();ctx.ready();const work=ctx.state.checkPreflight();assert.equal(ctx.state.checking.value,true);assert.equal(ctx.state.currentStep.value,0)
    await ctx.state.checkPreflight();assert.equal(ctx.requests.filter(item=>item.method==='check').length,1)
    ctx.state.close();assert.deepEqual(ctx.events.at(-1),{name:'update:open',args:[false]});ctx.props.open=false;await settle()
    assert.equal(ctx.requests.find(item=>item.method==='check').signal.aborted,true);assert.equal(ctx.state.checking.value,false)
    pending.resolve(preflightReport());await work;assert.equal(ctx.state.preflight.value,undefined);assert.equal(ctx.state.plan.value,undefined)
  }finally{ctx.stop()}
})

test('检测中配置/模式/项目/权限改变均丢弃迟到响应，原始输入和凭据不进入报告',async()=>{
  for(const change of [ctx=>{ctx.state.form.name='New'},ctx=>{ctx.state.form.mode='k3d'},ctx=>{ctx.storage.project='project-b';ctx.listeners.get('edo:projects-changed')({type:'edo:projects-changed'})},ctx=>{ctx.auth.user=null}]){
    const pending=deferred(),ctx=harness({assumeDetected:false,api:{checkK3sPreflight:()=>pending.promise}})
    try{await ctx.open();ctx.ready();const work=ctx.state.checkPreflight();change(ctx);await settle();pending.resolve(preflightReport());await work;assert.equal(ctx.state.preflight.value,undefined);assert.equal(ctx.state.checkedInput.value,'');assert.equal(ctx.state.plan.value,undefined)}finally{ctx.stop()}
  }
  const ctx=harness({assumeDetected:false,codes:['cluster.read']})
  try{await ctx.open();ctx.ready();await ctx.state.checkPreflight();assert.equal(ctx.requests.some(item=>item.method==='check'),false)}finally{ctx.stop()}
})

test('Worker和Master独立检测保留正确加入角色，切角色旧检测不能用于新角色计划',async()=>{
  const ctx=harness({action:'join',assumeDetected:false})
  try{
    await ctx.open();ctx.ready();await ctx.state.checkPreflight();assert.equal(ctx.state.preflight.value.hosts[0].role,'agent');assert.equal(ctx.state.canPreview.value,true)
    ctx.state.form.join_role='server';await settle();assert.equal(ctx.state.canPreview.value,false);ctx.state.form.join_host_ids=['2'];ctx.state.form.server_token='fixture-server-token';await settle()
    await ctx.state.checkPreflight();assert.equal(ctx.state.preflight.value.hosts[0].role,'server');assert.equal(ctx.state.canPreview.value,true);assert.equal(JSON.stringify(ctx.state.preflight.value).includes('fixture-server-token'),false)
  }finally{ctx.stop()}
})

test('独立检测API只调用preflight端点，保留取消信号和多主机预算，不请求plans',async()=>{
  const requests=[],api=loadFrontend('../src/api/k3s.ts',{'@/api/client':{__esModule:true,default:{post:async(path,body,options)=>{requests.push({path,body,options});return {data:preflightReport()}}}}}),controller=new AbortController(),body={action:'create',mode:'native'}
  await api.checkK3sPreflight(body,controller.signal);assert.equal(requests.length,1);assert.equal(requests[0].path,'/kubernetes/k3s/preflight');assert.equal(requests[0].options.signal,controller.signal);assert.equal(requests[0].options.timeout,180000)
})

test('用户触发检测后聚焦报告或安全失败，配置校验和网络失败不生成计划',async()=>{
  const ctx=harness({assumeDetected:false}),focus=[]
  try{await ctx.open();ctx.ready();ctx.state.preflightView.value={focus:()=>focus.push('report')};await ctx.state.checkPreflight();assert.deepEqual(focus,['report']);assert.equal(ctx.state.plan.value,undefined)}finally{ctx.stop()}
  const failed=harness({assumeDetected:false,api:{checkK3sPreflight:async()=>{throw Error('检测暂时不可用')}}})
  try{await failed.open();failed.ready();failed.state.errorRegion.value={focus:()=>focus.push('error')};await failed.state.checkPreflight();assert.equal(focus.at(-1),'error');assert.equal(failed.state.error.value,'检测暂时不可用');assert.equal(failed.state.canPreview.value,true);assert.equal(failed.state.plan.value,undefined)}finally{failed.stop()}
})

test('上一次失败只展示日志，新建保持配置步骤，真实任务完成后重开不恢复旧进度',async()=>{
  let fail=true
  const previous={id:'old-run',action:'create',status:'failed',logs:'上次失败日志',cluster_id:'removed'}
  const ctx=harness({api:{getLastFailedK3sInstallation:async()=>previous,startK3sInstallation:async()=>({id:'current-run',status:'running',logs:'本次开始'}),getK3sInstallation:async id=>{if(fail)throw Error('network unavailable');return {id,action:'create',status:'succeeded',logs:'ready',cluster:{id:'cluster-b',name:'Existing'}}}}})
  try{
    await ctx.open();assert.equal(ctx.state.previousFailureLogs.value.text,'上次失败日志');assert.equal(ctx.state.installation.value,undefined);assert.equal(ctx.state.currentStep.value,0)
    assert.equal(ctx.requests.some(item=>['poll','start'].includes(item.method)),false)
    ctx.ready();await ctx.state.preview();await ctx.state.execute();await ctx.state.refreshInstallation()
    assert.equal(ctx.state.installation.value.status,'running');assert.equal(ctx.state.pollError.value,'network unavailable')
    fail=false;await ctx.state.refreshInstallation();await ctx.state.refreshInstallation()
    assert.equal(ctx.state.installation.value.status,'succeeded');assert.equal(ctx.events.filter(item=>item.name==='created').length,1);assert.equal(ctx.events.filter(item=>item.name==='completed').length,1)
    ctx.props.open=false;await settle();ctx.props.open=true;await settle();assert.equal(ctx.state.installation.value,undefined);assert.equal(ctx.state.currentStep.value,0)
    assert.equal(ctx.state.previousFailureLogs.value.text,'上次失败日志')
  }finally{ctx.stop()}
})

test('安装进度断线恢复后校准，关闭停止请求，重开保留本次真实运行任务',async()=>{
  let fail=true
  const ctx=harness({api:{startK3sInstallation:async()=>({id:'persisted-run',status:'running',logs:'23:20:28 开始安装'}),getK3sInstallation:async id=>{if(fail)throw Error('进度暂时不可用');return {id,status:'running',hosts:[{id:'1',stage:'installer_start',stage_started_at:'2026-10-28T23:20:28+08:00',progress_updated_at:'2026-10-28T23:21:28+08:00'}],logs:'23:21:28 等待服务启动'}}}})
  try{
    await ctx.open();ctx.ready();await ctx.state.preview();await ctx.state.execute();await settle()
    assert.equal(ctx.state.installation.value.logs,'23:20:28 开始安装');assert.equal(ctx.state.pollError.value,'进度暂时不可用');assert.equal(ctx.timers.length,0)
    fail=false;ctx.realtime.reconnect();await settle();assert.equal(ctx.state.installation.value.hosts[0].stage,'installer_start');assert.equal(ctx.state.pollError.value,'')
    ctx.props.open=false;await settle();const before=ctx.requests.length
    assert.equal(ctx.realtime.subscribers.size,0);ctx.realtime.change('k3s_installations','persisted-run');await settle();assert.equal(ctx.requests.length,before)
    ctx.props.open=true;await settle();assert.equal(ctx.state.installation.value.id,'persisted-run')
  }finally{ctx.stop()}
})

test('关闭重开拒绝迟到日志覆盖，失权清空上次日志及本次任务并停止请求',async()=>{
  const pending=deferred();let reads=0
  const ctx=harness({api:{getLastFailedK3sInstallation:async()=>({id:'old',action:'create',status:'failed',logs:'旧失败'}),getK3sInstallation:async id=>++reads===1?pending.promise:{id,status:'running',logs:'重新打开后的当前日志'}}})
  try{
    await ctx.open();ctx.ready();await ctx.state.preview();await ctx.state.execute();await settle();assert.equal(reads,1)
    ctx.props.open=false;await settle();ctx.props.open=true;await settle()
    pending.resolve({id:'run-1',status:'running',logs:'迟到日志'});await settle()
    assert.equal(ctx.state.installation.value.logs,'重新打开后的当前日志')
    ctx.auth.user=null;await settle();assert.equal(ctx.state.installation.value,undefined);assert.equal(ctx.state.previousFailure.value,undefined)
    const count=ctx.requests.length;await ctx.state.refreshInstallation();await ctx.state.loadPreviousFailure();assert.equal(ctx.requests.length,count)
  }finally{ctx.stop()}
})

test('安装进度仅在当前任务变化后补读，后台和读请求期间合并通知',async()=>{
  const first=deferred();let reads=0
  const ctx=harness({api:{getK3sInstallation:async id=>++reads===1?first.promise:{id,status:'running',logs:'最新反馈'}}})
  try{
    await ctx.open();ctx.ready();await ctx.state.preview();await ctx.state.execute();await settle()
    assert.equal(reads,1)
    const id=ctx.state.installation.value.id
    ctx.realtime.change('k3s_installations',id);ctx.realtime.change('k3s_installations',id)
    assert.equal(reads,1)
    first.resolve({id,status:'running',logs:'首次读取'});await settle();assert.equal(reads,2)
    assert.equal(ctx.state.installation.value.logs,'最新反馈')
    ctx.realtime.change('cluster_rbac',id);ctx.realtime.change('k3s_installations','other')
    await settle();assert.equal(reads,2)
    ctx.realtime.visible(false)
    ctx.realtime.change('k3s_installations',id);ctx.realtime.change('k3s_installations',id)
    await settle();assert.equal(reads,2)
    ctx.realtime.visible(true);await settle();assert.equal(reads,3);assert.equal(ctx.timers.length,0)
  }finally{ctx.stop()}
})

test('部分安装失败仍通知父页面刷新，并可进入已创建集群继续添加剩余节点',async()=>{
  const ctx=harness({codes:[...permissions,'kubernetes.node.read'],api:{getK3sInstallation:async id=>({id,action:'create',status:'failed',error:'agent failed',cluster_id:'partial-cluster',cluster:{id:'partial-cluster',name:'Production'},hosts:[{id:'1',name:'Host 1',status:'succeeded'},{id:'2',name:'Host 2',status:'failed'}]})}})
  try{
    await ctx.open();ctx.ready();await settle();ctx.state.plan.value=plan();await ctx.state.execute();await ctx.state.refreshInstallation();await ctx.state.refreshInstallation()
    assert.equal(ctx.events.filter(item=>item.name==='completed').length,1);assert.equal(ctx.events.filter(item=>item.name==='created').length,0)
    assert.equal(ctx.state.installation.value.cluster.id,'partial-cluster');ctx.state.manageCreatedCluster()
    assert.deepEqual(ctx.replacements.at(-1),{path:'/kubernetes',query:{cluster:'partial-cluster',view:'overview'}})
    assert.deepEqual(ctx.events.at(-1),{name:'update:open',args:[false]})
  }finally{ctx.stop()}
})

test('上一失败日志按动作请求，项目变化丢弃迟到计划，退出登录清空安装记录',async()=>{
  const pending=deferred(),ctx=harness({api:{previewK3sPlan:()=>pending.promise}})
  try{
    await ctx.open();assert.equal(ctx.requests.find(item=>item.method==='last-failure').action,'create');ctx.ready();const request=ctx.state.preview()
    ctx.auth.user.project_id='project-b';await settle();pending.resolve(plan());await request
    assert.equal(ctx.state.plan.value,undefined);assert.equal(ctx.state.form.name,'')
    ctx.state.installation.value={id:'private',status:'running',logs:'private log'};ctx.auth.user=null;await settle()
    assert.equal(ctx.state.installation.value,undefined);assert.deepEqual(ctx.state.hosts.value,[]);assert.equal(ctx.state.loading.value,false)
  }finally{ctx.stop()}
  const requests=[],api=loadFrontend('../src/api/k3s.ts',{'@/api/client':{__esModule:true,default:{get:async(path,options)=>{requests.push({path,options});return {data:{installations:[]}}}}}})
  await api.listK3sInstallations('cluster-a','join')
  assert.deepEqual(requests[0].options.params,{limit:10,action:'join',cluster_id:'cluster-a'})
})

test('跨标签页切换实际项目清空旧安装数据并取消请求，重新读取主机，不依赖旧 auth 项目',async()=>{
  const pending=deferred(),ctx=harness({api:{previewK3sPlan:()=>pending.promise}})
  try{
    await ctx.open();ctx.ready();const request=ctx.state.preview(),signal=ctx.state.request
    ctx.state.installation.value={id:'old-run',status:'running',logs:'private old-project log'}
    ctx.state.previousFailure.value={id:'old-history',status:'failed',logs:'旧日志'}
    ctx.props.hosts=[host('3')];ctx.storage.project='project-b';ctx.listeners.get('storage')({type:'storage',key:'edo.project'});await settle()
    assert.equal(signal.signal.aborted,true);assert.equal(ctx.state.installation.value,undefined);assert.equal(ctx.state.previousFailure.value,undefined)
    assert.equal(ctx.state.form.name,'');assert.equal(ctx.auth.user.project_id,'project-a');assert.equal(ctx.requests.filter(item=>item.method==='hosts').at(-1).project,'project-b')
    pending.resolve(plan());await request;assert.equal(ctx.state.plan.value,undefined)
    ctx.state.plan.value=plan();ctx.storage.project='';ctx.listeners.get('storage')({type:'storage',key:null});await settle();assert.equal(ctx.state.plan.value,undefined)
    ctx.state.plan.value=plan();ctx.storage.project='project-c';ctx.listeners.get('edo:projects-changed')({type:'edo:projects-changed'});await settle();assert.equal(ctx.state.plan.value,undefined)
  }finally{ctx.stop()}
  assert.equal(ctx.listeners.size,0)
})

test('未触发项目事件时也丢弃旧项目迟到响应并阻止提交旧计划',async()=>{
  const pending=deferred(),ctx=harness({api:{previewK3sPlan:()=>pending.promise}})
  try{
    await ctx.open();ctx.ready();const request=ctx.state.preview();ctx.storage.project='project-b';pending.resolve(plan());await request;await settle()
    assert.equal(ctx.state.plan.value,undefined);assert.equal(ctx.state.form.name,'')
    ctx.state.plan.value=plan();ctx.storage.project='project-c';await ctx.state.execute();await settle()
    assert.equal(ctx.requests.some(item=>item.method==='start'),false);assert.equal(ctx.state.plan.value,undefined)
  }finally{ctx.stop()}
})

const kubeAPI=loadFrontend('../src/api/kubernetes.ts')
const workspace=loadFrontend('../src/utils/kubernetesWorkspace.ts')
function completionHarness(view){
  const pending=deferred(),replacement=deferred(),reads=[],storage={project:'project-a'},auth=vue.reactive({user:{id:'operator',project_id:'project-a',permissions:[...permissions]},canAny:codes=>codes.some(code=>permissions.includes(code))})
  const ctx=componentHarness(`../src/views/${view}.vue`,{codes:permissions,query:{view:view==='HostView'?'clusters':'overview'},api:{get:async(path,options)=>{
    const actor=auth.user.id
    reads.push({path,actor,signal:options?.signal})
    return view==='KubernetesView'&&actor!=='operator'?replacement.promise:pending.promise
  }},modules:{
    '@/stores/auth':{useAuthStore:()=>auth},'@/api/kubernetes':kubeAPI,'@/utils/kubernetesWorkspace':workspace,
    '@/utils/resourceList':{useResourceList:()=>({pagination:{},changePage(){}})},'@/api/infrastructure':{listHosts:async()=>[],listEnvironments:async()=>[]},
  },globals:{localStorage:{getItem:()=>storage.project},document:{hidden:false}}})
  return {...ctx,pending,replacement,reads,storage,auth}
}

test('两个父页面的安装完成回调在等待刷新后核对用户、实际项目、权限和集群选择',async()=>{
  for(const view of ['HostView','KubernetesView'])for(const change of ['project','user','permission','cluster']){
    const ctx=completionHarness(view)
    try{
      const request=view==='HostView'?ctx.state.clusterProvisionCompleted({action:'create',status:'succeeded',cluster_id:'new-cluster'}):ctx.state.provisionCompleted({action:'create',status:'succeeded',cluster_id:'new-cluster'})
      if(change==='project')ctx.storage.project='project-b'
      if(change==='user')ctx.auth.user.id='other-user'
      if(change==='permission')ctx.auth.user.permissions=[]
      if(change==='cluster'){if(view==='HostView')ctx.route.query.cluster='user-picked';else ctx.state.selectedClusters.value=['user-picked']}
      if(view==='KubernetesView'&&change==='user'){
        await settle()
        assert.equal(ctx.reads[0].signal.aborted,true)
        assert.ok(ctx.reads.some(read=>read.actor==='other-user'&&read.path==='/kubernetes/clusters'))
        ctx.replacement.resolve({data:{clusters:[{id:'other-user-cluster',is_active:true,default_namespace:'default'}]}})
      }
      ctx.pending.resolve({data:{clusters:[{id:'new-cluster',is_active:true,default_namespace:'default'},{id:'user-picked',is_active:true,default_namespace:'default'}]}});await request;await settle()
      if(view==='HostView')assert.equal(ctx.replacements.length,0,`${view}:${change}`)
      else if(change==='user')assert.equal(ctx.state.cluster.value,'other-user-cluster')
      else if(change==='cluster')assert.deepEqual(ctx.state.selectedClusters.value,['user-picked'])
      else assert.notEqual(ctx.state.cluster.value,'new-cluster',`${view}:${change}`)
    }finally{ctx.stop()}
  }
})

test('上下文保持不变时安装完成仍选中新集群',async()=>{
  for(const view of ['HostView','KubernetesView']){
    const ctx=completionHarness(view)
    try{
      const request=view==='HostView'?ctx.state.clusterProvisionCompleted({action:'create',status:'succeeded',cluster_id:'new-cluster'}):ctx.state.provisionCompleted({action:'create',status:'succeeded',cluster_id:'new-cluster'})
      ctx.pending.resolve({data:{clusters:[{id:'old-cluster',is_active:true},{id:'new-cluster',is_active:true,default_namespace:'default'}]}});await request;await settle()
      if(view==='HostView')assert.equal(ctx.replacements.at(-1).query.cluster,'new-cluster')
      else assert.equal(ctx.state.cluster.value,'new-cluster')
    }finally{ctx.stop()}
  }
})

test('数据库选择位于安装方式下方，默认SQLite，两种安装方式均传递etcd且使旧计划失效',async()=>{
  const ctx=harness({assumeDetected:false})
  try{
    await ctx.open();ctx.ready()
    assert.equal(ctx.state.form.datastore,'sqlite')
    assert.equal(ctx.state.input().datastore,'sqlite')
    await ctx.state.checkPreflight();assert.equal(ctx.state.canPreview.value,true)
    ctx.state.form.datastore='etcd';await settle()
    assert.equal(ctx.state.preflight.value,undefined);assert.equal(ctx.state.canPreview.value,true)
    for(const profile of ['default','custom']){
      ctx.state.form.profile=profile;await settle();await ctx.state.checkPreflight();await ctx.state.preview()
      const payload=ctx.requests.filter(item=>item.method==='preview').at(-1).body
      assert.equal(payload.profile,profile);assert.equal(payload.datastore,'etcd')
      ctx.state.plan.value=undefined
    }
    ctx.state.form.mode='k3d';await settle();assert.equal(ctx.state.input().datastore,undefined)
    ctx.state.form.mode='native';await settle();assert.equal(ctx.state.form.datastore,'etcd')
    const {descriptor}=parse(readFileSync(new URL('../src/components/K3sProvisionDrawer.vue',import.meta.url),'utf8'))
    const template=descriptor.template.content
    assert.ok(template.indexOf("t('k8s.datastoreType')")>template.indexOf('label="安装方式"'))
    assert.ok(template.indexOf("t('k8s.datastoreType')")<template.indexOf("form.profile==='custom'&&catalog"))
    const {kubernetesZh:zh}=loadFrontend('../src/locales/kubernetes.ts')
    assert.match(zh.datastoreSqliteHint,/多个工作节点.*不支持多控制平面/)
    assert.match(zh.datastoreEtcdHint,/3 或 5.*单节点仍不具备高可用/)
  }finally{ctx.stop()}
})

test('高级数据库连接按YAML优先级回显，默认安装忽略隐藏草稿，加入节点不提交类型',async()=>{
  const ctx=harness()
  try{
    await ctx.open();ctx.ready();ctx.state.form.profile='custom'
    ctx.state.form.server_options={'datastore-endpoint':'postgres://db.invalid/k3s'};await settle()
    assert.equal(ctx.state.customDatastore.value,true);assert.equal(ctx.state.input().datastore,undefined)
    ctx.state.form.overrides='server:\n  datastore-endpoint: null';await settle()
    assert.equal(ctx.state.customDatastore.value,false);assert.equal(ctx.state.input().datastore,'sqlite')
    ctx.state.form.overrides='server:\n  datastore-endpoint: postgres://other.invalid/k3s';await settle()
    assert.equal(ctx.state.customDatastore.value,true)
    ctx.state.form.profile='default';await settle()
    assert.equal(ctx.state.customDatastore.value,false);assert.equal(ctx.state.input().datastore,'sqlite')
    ctx.state.form.profile='custom';await settle();assert.equal(ctx.state.customDatastore.value,true)
    ctx.props.open=false;await settle();ctx.props.open=true;await settle()
    assert.equal(ctx.state.form.datastore,'sqlite')
  }finally{ctx.stop()}
  const join=harness({action:'join'})
  try{await join.open();join.ready();assert.equal(join.state.input().datastore,undefined)}finally{join.stop()}
})

test('权限报告提供准确主机配置入口，保留安装草稿，保存后必须重新检测且不自动安装',async()=>{
  const blocked=()=>{const report=preflightReport(false);report.hosts[0].privilege={distribution:'Ubuntu 24.04',account:'standard',sudo:'passwordless',sudo_enabled:false,ready:false,message:'账号可以 sudo，但 EDO 未启用',guidance:['打开主机配置','测试连接并保存']};return report}
  const ctx=harness({assumeDetected:false,api:{checkK3sPreflight:async()=>blocked()}})
  try{
    await ctx.open();ctx.ready();ctx.state.form.name='保留安装草稿';ctx.state.form.datastore='etcd';await settle()
    await ctx.state.checkPreflight();assert.equal(ctx.state.reportPassed(ctx.state.preflight.value),false)
    ctx.state.configurePrivilegeHost('2');assert.equal(ctx.state.hostConfigOpen.value,false)
    ctx.state.configurePrivilegeHost('1');assert.equal(ctx.state.hostConfigOpen.value,true)
    assert.equal(ctx.state.privilegeEditingHost.value.id,'1');assert.equal(ctx.state.canCheck.value,false)
    await ctx.state.privilegeHostSaved();assert.equal(ctx.state.hostConfigOpen.value,false)
    assert.equal(ctx.state.preflight.value,undefined);assert.equal(ctx.state.checkedInput.value,'')
    assert.equal(ctx.state.form.name,'保留安装草稿');assert.equal(ctx.state.form.datastore,'etcd');assert.equal(ctx.state.form.server_host_id,'1')
    assert.equal(ctx.requests.some(item=>['preview','start'].includes(item.method)),false)
    ctx.state.preflight.value=blocked();ctx.state.configurePrivilegeHost('1');assert.equal(ctx.state.hostConfigOpen.value,true)
    ctx.storage.project='changed';ctx.listeners.get('edo:projects-changed')?.({type:'edo:projects-changed'});await settle()
    assert.equal(ctx.state.hostConfigOpen.value,false);assert.equal(ctx.state.privilegeEditingHost.value,undefined)
  }finally{ctx.stop()}
})

test('权限检测数据缺失或与通过状态矛盾时阻断，正常环境失败仍保留已验证的权限事实',async()=>{
  const ctx=harness({assumeDetected:false})
  try{
    await ctx.open();ctx.ready()
    const report=preflightReport();report.hosts[0].privilege={distribution:'CentOS 9',account:'standard',sudo:'not_installed',sudo_enabled:false,ready:false,message:'没有 sudo',guidance:[]}
    ctx.state.preflight.value=report;ctx.state.checkedInput.value=ctx.state.signature.value;ctx.state.checkedContext.value=ctx.state.context.value
    assert.equal(ctx.state.reportPassed(ctx.state.preflight.value),false)
    assert.equal(ctx.state.readPreflight({...report,hosts:[{...report.hosts[0],privilege:{...report.hosts[0].privilege,sudo:'invented'}}]}),undefined)
    report.passed=false;report.hosts[0].passed=false;report.hosts[0].checks=[preflightCheck('failed')]
    report.hosts[0].privilege={...report.hosts[0].privilege,account:'root',sudo:'not_needed',ready:true}
    assert.ok(ctx.state.readPreflight(report));assert.equal(ctx.state.reportPassed(report),false)
  }finally{ctx.stop()}
})


test('上一失败日志API在服务端筛选失败后只取一条，空记录与错误响应不会伪造日志',async()=>{
  const requests=[];let installations=[]
  const api=loadFrontend('../src/api/k3s.ts',{'@/api/client':{__esModule:true,default:{get:async(path,options)=>{requests.push({path,options});return {data:{installations}}}}}})
  const controller=new AbortController()
  assert.equal(await api.getLastFailedK3sInstallation('cluster-a','join',controller.signal),undefined)
  assert.deepEqual(requests[0].options.params,{limit:1,action:'join',status:'failed',cluster_id:'cluster-a'});assert.equal(requests[0].options.signal,controller.signal)
  installations=[{id:'failure',action:'create',status:'failed',logs:'真实失败日志'}]
  assert.equal((await api.getLastFailedK3sInstallation('','create')).id,'failure')
  for(const value of [[{...installations[0],status:'succeeded'}],[...installations,...installations],null]){installations=value;await assert.rejects(api.getLastFailedK3sInstallation('','create'),/信息不完整/)}
})

test('上一失败日志读取异常或迟到不影响配置步骤，当前范围变化后清理日志',async()=>{
  const pending=deferred();let calls=0
  const ctx=harness({api:{getLastFailedK3sInstallation:()=>++calls===1?pending.promise:Promise.resolve(undefined)}})
  try{
    await ctx.open();assert.equal(ctx.state.currentStep.value,0);assert.equal(ctx.state.failureLoading.value,true)
    ctx.auth.user.project_id='project-b';await settle();pending.resolve({id:'old',action:'create',status:'failed',logs:'旧项目日志'});await settle()
    assert.equal(ctx.state.previousFailure.value,undefined);assert.equal(ctx.state.installation.value,undefined)
  }finally{ctx.stop()}
  const failed=harness({api:{getLastFailedK3sInstallation:async()=>{throw Error('日志暂时无法读取')}}})
  try{await failed.open();failed.ready();assert.equal(failed.state.failureError.value,'日志暂时无法读取');assert.equal(failed.state.currentStep.value,0);assert.equal(failed.state.canPreview.value,true)}finally{failed.stop()}
})

test('已结束任务重新打开回到配置，已移除连接的历史UUID不能用于管理集群',async()=>{
  for(const status of ['failed','succeeded','interrupted']){
    const ctx=harness({api:{startK3sInstallation:async()=>({id:'done',status,cluster_id:'removed-connection',logs:'历史日志'})}})
    try{await ctx.open();ctx.ready();await ctx.state.preview();await ctx.state.execute();ctx.state.manageCreatedCluster();assert.equal(ctx.replacements.length,0);ctx.props.open=false;await settle();ctx.props.open=true;await settle();assert.equal(ctx.state.currentStep.value,0);assert.equal(ctx.state.installation.value,undefined)}finally{ctx.stop()}
  }
})


test('切换安装模式或加入角色后继续读取上一失败日志，丢弃被取消的旧响应',async()=>{
  for(const action of ['create','join']){
    const pending=deferred();let reads=0
    const ctx=harness({action,api:{getLastFailedK3sInstallation:()=>++reads===1?pending.promise:Promise.resolve({id:'latest',action,status:'failed',logs:'本范围的最新失败日志'})}})
    try{
      await ctx.open();if(action==='create')ctx.state.form.mode='k3d';else ctx.state.form.join_role='server';await settle()
      assert.equal(ctx.state.previousFailureLogs.value.text,'本范围的最新失败日志');assert.equal(ctx.state.failureLoading.value,false)
      pending.resolve({id:'old',action,status:'failed',logs:'被取消的旧响应'});await settle()
      assert.equal(ctx.state.previousFailureLogs.value.text,'本范围的最新失败日志');assert.equal(ctx.state.installation.value,undefined)
    }finally{ctx.stop()}
  }
})

const localK3dHost=()=>({id:'local-fixture',name:'任意本地主机名称',address:'localhost',mode:'local',is_builtin:true,is_active:true,credential_configured:false,architecture:'amd64',capabilities:[{kind:'docker',status:'ready'}]})
test('k3d 根据本地 Docker 能力选择主机，运行时检测提供地址与架构，计划可正常确认',async()=>{
  const local=localK3dHost()
  const h=harness({api:{previewK3sPlan:async body=>({...k3dPlan(body.k3d),endpoint:body.endpoint,hosts:[{id:local.id,name:local.name,address:local.address,role:'host'}],preflight:reportFor(body)})}})
  try{
    h.props.hosts.push(local);await h.open();h.ready()
    assert.equal(h.state.hostChoices.value.some(host=>host.id===local.id),false)
    h.state.form.mode='k3d';h.state.form.name='Local cluster';h.state.form.server_host_id=local.id;await settle()
    assert.equal(h.state.hostOptions.value.find(option=>option.value===local.id).disabled,false)
    assert.equal(h.state.k3dArchitecture.value,'arm64')
    assert.equal(h.state.form.k3d.bind_address,'0.0.0.0')
    assert.equal(h.state.k3dEndpoint.value,'https://builder.fixture:16443')
    assert.equal(h.state.canCheck.value,true)
    await h.state.checkPreflight();await h.state.preview();await settle()
    assert.ok(h.state.plan.value);assert.equal(h.state.planModeValid.value,true)
    assert.equal(h.state.canExecute.value,true);assert.equal(h.state.localRuntime.value.api_host,'builder.fixture')
    h.state.plan.value=undefined;await settle();h.state.form.k3d_api_host='custom.fixture';h.state.form.k3d.api_port=18443;await settle()
    assert.equal(h.state.input().endpoint,'https://custom.fixture:18443')
  }finally{h.stop()}
})
test('本地 Docker 未就绪明确禁用，运行时读取失败阻止检测，迟到响应不覆盖远程配置',async()=>{
 const local=localK3dHost(),pending=deferred()
 const h=harness({api:{getLocalK3dRuntime:()=>pending.promise}})
 try{
  h.props.hosts.push(local);await h.open();h.ready();h.state.form.mode='k3d';h.state.form.server_host_id=local.id;await settle()
  assert.equal(h.state.canCheck.value,false)
  h.state.form.server_host_id='2';await settle()
  pending.resolve({bind_address:'0.0.0.0',api_host:'late.fixture',architecture:'arm64'});await settle()
  assert.equal(h.state.form.k3d.bind_address,'192.0.2.2');assert.equal(h.state.form.k3d_api_host,'')
  local.capabilities=[];h.state.hosts.value=h.state.hosts.value.map(host=>host.id===local.id?local:host)
  assert.match(h.state.hostOptions.value.find(option=>option.value===local.id).label,/Docker 能力未就绪/)
  assert.equal(h.state.hostOptions.value.find(option=>option.value===local.id).disabled,true)
 }finally{h.stop()}
 const bad=harness({api:{getLocalK3dRuntime:async()=>{throw new Error('Docker 未运行')}}})
 try{bad.props.hosts.push(localK3dHost());await bad.open();bad.ready();bad.state.form.mode='k3d';bad.state.form.server_host_id=local.id;await settle();assert.equal(bad.state.canCheck.value,false);assert.match(bad.state.localRuntimeError.value,/Docker 未运行/)}finally{bad.stop()}
})

test('安装日志页接受资源级通知，切换项目即清空并断开',async()=>{
  const realtime=infrastructureEvents(),props=vue.reactive({installationID:'task-a'})
  const auth=vue.reactive({user:{id:'admin',project_id:'first'},canAny:()=>true,authorizationState:'ready'})
  let reads=0
  const h=componentHarness('../src/views/InstallationLogView.vue',{props,modules:{
    ...realtime.modules,'@/stores/auth':{useAuthStore:()=>auth},'@/utils/k3sProvision':helpers,
    '@/api/k3s':{getK3sInstallation:async id=>({id,status:'running',logs:'进度 '+(++reads)})}
  },globals:{localStorage:{getItem:()=>auth.user.project_id}}})
  try{
    await settle();assert.equal(reads,1)
    realtime.change('k3s_installations','other');await settle();assert.equal(reads,1)
    realtime.broad('k3s_installations');await settle();assert.equal(h.state.installation.value.logs,'进度 2')
    auth.user.project_id='second';h.state.syncProject();await settle()
    assert.equal(h.state.installation.value,undefined);assert.equal(realtime.subscribers.size,0)
    realtime.reconnect();await settle();assert.equal(reads,2)
  }finally{h.stop()}
})
