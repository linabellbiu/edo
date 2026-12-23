import assert from 'node:assert/strict'
import test from 'node:test'
import * as vue from 'vue'
import { componentHarness, loadFrontend } from './acceptanceHarness.mjs'

const binding = { id:'binding-a', status:'active', name:'web.dev.example.com', url:'https://web.dev.example.com' }
const term = { application_id:'app-a', term:'permanent', version:0, expired:false, channel_ids:[] }
const workspace = {
  lifetime:term, channels:[{id:'ch',name:'测试群',type:'wecom'}],
  domains:[{id:'zone',name:'dev.example.com',gateway:'nginx',tls:true}], bindings:[],
}
const policy = {
  enabled:true, version:4, gateway:'apisix', admin_url:'https://gateway.example.com', has_admin_key:true,
  local_upstream_host:'local.example.com', subdomain:'dev', record_type:'A', record_value:'192.0.2.1',
  certificate_id:'dev-cert', tls:true,
}

const certificate={id:'dev-cert',prefix:'*.dev',name:'*.dev.example.com',status:'ready',version:5,email:'example@example.com',directory_url:'',targets:[],in_use:false}
const certificates=[certificate,{...certificate,id:'zone-cert',prefix:'*',name:'*.example.com'}]
const dns=['dns.read','dns.create','dns.update','dns.delete','dns.execute','cluster.read']
const host=['host.terminal.open','terminal.file.read','terminal.file.upload','terminal.file.edit']
const cluster=['kubernetes.config.read','kubernetes.secret.read','kubernetes.config.create']
async function drawer(t, {admin=false, component='', permissions=admin?dns:['application.read','application.update'], response={}, api={}, props={}}={}) {
  const auth=vue.reactive({user:{id:'operator',project_id:'p',department_id:'d',is_superuser:false,permissions},authorizationReady:true,authorizationState:'ready',canAny:codes=>codes.some(code=>permissions.includes(code))})
  const calls=[], win=new EventTarget(), storage={ project:'p', getItem(){return this.project} }
  const snapshot=admin?{policy,certificates,hosts:[{id:'host',name:'主机'}],clusters:[{id:'cluster',name:'集群'}],...response}:{...workspace,...response}
  const client=Object.fromEntries(['get','post','put','delete'].map(method=>[method,async(path,body,options)=>{
    const config=method==='get'||method==='delete'?body:options
    assert.equal(config.headers['X-EDO-Project-ID'],'p')
    calls.push({path,method,body:method==='delete'?config.data:body})
    if (api[method]) return api[method](path,body,config)
    return {data:structuredClone(snapshot)}
  }]))
  const globals={ window:win,localStorage:storage }
  const modules={
    vue:{...vue,onBeforeUnmount:fn=>vue.onScopeDispose(fn),onMounted(){}},
    '@/stores/auth':{useAuthStore:()=>auth},
    '@/api/client':{__esModule:true,default:client},
    '@/api/resources':{isMutationAcknowledged:e=>e.code==='EDO_MUTATION_ACKNOWLEDGED',apiErrorMessage:e=>e.message},
    axios:{isAxiosError:e=>e.axios===true},
  }
  win.clearInterval=()=>{}
  modules['@/composables/useDomainDrawer']=loadFrontend('../src/composables/useDomainDrawer.ts',modules,globals)
  const defaults=admin?{domain:{id:'zone',name:'example.com'}}:{application:{id:'app-a',name:'web',is_active:true},initialTab:'domain',canCreateChannel:true}
  const h=componentHarness('../src/components/'+(component || (admin?'DomainRegistrationDrawer':'ApplicationDomainDrawer'))+'.vue',{modules,globals,props:{...defaults,...props}})
  t.after(h.stop)
  await h.state.load()
  return {...h,auth,win,storage,calls,writes:()=>calls.filter(c=>c.method!=='get')}
}

test('自动注册仅在选定网关后生效，切换管理地址不能沿用原密钥，仅关联已签发证书', async t=>{
  const {state:s,writes}=await drawer(t,{admin:true})
  assert.equal(s.canSave.value,true)
  assert.equal(s.adminKey.value,'')
  s.adminKey.value='previous-address-key'
  s.form.value.admin_url='https://new.example.com'
  assert.equal(s.adminKey.value,'')
  await s.submit()
  assert.equal(writes().length,0)
  s.adminKey.value='new-key'
  await s.submit()
  const [request]=writes()
  assert.equal(request.path,'/dns/domains/zone/registration')
  assert.equal(request.method,'put')
  assert.equal(request.body.version,4)
  assert.equal(request.body.certificate_id,'dev-cert')
  for (const key of ['accept_terms','email','directory_url','tls']) assert.ok(!(key in request.body))
  assert.equal(request.body.admin_key,'new-key')
  assert.equal(request.body.local_upstream_host,policy.local_upstream_host)
  assert.equal(s.adminKey.value,'')
})
test('已有托管域名仍能关闭，关闭只提交原配置，不转发未保存密钥或执行删除', async t=>{
  const {state:s,writes}=await drawer(t,{admin:true,response:{bindings:[binding]}})
  assert.equal(s.locked.value,true)
  assert.equal(s.canSave.value,false)
  s.adminKey.value='unsaved'
  s.form.value.enabled=false
  s.form.value.record_value='192.0.2.11'
  await s.submit()
  assert.equal(writes().length,1)
  assert.equal(writes()[0].body.enabled,false)
  assert.equal(writes()[0].body.record_value,policy.record_value)
  assert.equal(writes()[0].body.admin_key,'')
})
test('Nginx 必选有效主机及目录，也不传播 APISIX 凭据', async t=>{
  const {state:s,writes}=await drawer(t,{admin:true,permissions:[...dns,...host],response:{policy:{...policy,enabled:false}}})
  s.form.value.enabled=true
  s.adminKey.value='value'
  s.form.value.gateway='nginx'
  await vue.nextTick()
  assert.equal(s.adminKey.value,'')
  assert.equal(s.canSave.value,false)
  s.form.value.host_id='host'
  await s.submit()
  assert.equal(writes()[0].body.config_dir,'/etc/nginx/conf.d')
  assert.equal(writes()[0].body.admin_key,'')
  assert.equal(writes()[0].body.admin_url,'')
})
test('证书范围为单层通配，自动匹配已签发证书，禁止空前缀、错配与未就绪证书',async t=>{
  const { state:s }=await drawer(t,{admin:true,response:{certificates:[...certificates,{...certificate,id:'pending',prefix:'*.pending',status:'issuing'}]}})
  for (const [value,id] of [['*','zone-cert'],['dev','dev-cert'],['pending',''],['api','']]) {
    s.updatePrefix(value)
    assert.equal(s.form.value.certificate_id,id)
  }
  for (const value of ['','*.dev','a.b','-x','x-','@']) {
    s.updatePrefix(value)
    assert.equal(s.canSave.value,false)
  }
})
test('域名只读用户看不到写操作，旧版证书只允许切换原策略',async t=>{
  const reader=await drawer(t,{admin:true,permissions:['dns.read']})
  assert.equal(reader.state.writable.value,false)
  await reader.state.submit()
  assert.equal(reader.writes().length,0)
  const {state:s,writes}=await drawer(t,{admin:true,response:{policy:{...policy,certificate_id:''}}})
  assert.ok(s.legacy.value)
  assert.equal(s.canSave.value,false)
  s.form.value.enabled=false
  await s.submit()
  assert.deepEqual(writes()[0].body,{enabled:false,version:4})
})
test('应用无新增入口，多条流水线各自绑定，重试和释放仅操作所选绑定',async t=>{
  const bindings=[binding,{...binding,id:'second',status:'failed',workflow_id:'flow',node_id:'task'}]
  const {state:s,writes}=await drawer(t,{response:{bindings}})
  assert.equal(s.requestDomain,undefined)
  assert.equal(s.bindings.value.length,2)
  await s.retryDomain(binding.id)
  await s.retryDomain('second')
  s.releaseID.value=binding.id
  await s.release()
  assert.deepEqual(writes(),[{method:'post',path:'/applications/app-a/domain/retry',body:{id:'second'}},{method:'delete',path:'/applications/app-a/domain',body:{id:binding.id}}])
})
test('只有旧版未绑定端口的申请在多目标时允许补选，重试拒绝失效端口和跨流水线改绑',async t=>{
  const bindings=[{...binding,status:'pending'},{...binding,id:'flow-a',workflow_id:'flow',status:'failed'},{...binding,id:'fixed',target_id:'a',status:'failed'}]
  const {state:s,writes}=await drawer(t,{response:{bindings,targets:[{id:'a',name:'HTTP'},{id:'b',name:'HTTPS'}]}})
  await s.retryDomain(binding.id)
  s.legacyTargets.value[binding.id]='old'
  await s.retryDomain(binding.id)
  assert.equal(writes().length,0)
  for(const {id} of bindings){
    s.legacyTargets.value[id]='b'
    await s.retryDomain(id)
  }
  assert.deepEqual(writes().map(row=>row.body),[{id:binding.id,target_id:'b'},{id:'flow-a'},{id:'fixed'}])
})
test('停用时只能释放准确确认过的域名，不能申请或重试',async t=>{
  const {state:s,writes}=await drawer(t,{props:{application:{id:'app-a',name:'web',is_active:false}},response:{bindings:[{...binding,status:'failed'}]}})
  await s.retryDomain(binding.id)
  await s.release()
  s.releaseID.value='old-binding'
  await s.release()
  assert.equal(writes().length,0)
  s.releaseID.value=binding.id
  await s.release()
  assert.deepEqual(writes(),[{method:'delete',path:'/applications/app-a/domain',body:{id:binding.id}}])
})
test('域名来源和通知渠道分别提供标签字段，名称内的标点保留原文',async t=>{
  const application={id:'app-a',name:'web',is_active:true,workflows:[{id:'flow',name:'发布 (测试)',stages:[{tasks:[{id:'task',name:'注册/更新'}]}]}]}
  const {state:s}=await drawer(t,{props:{application}})
  assert.deepEqual(s.source({...binding,workflow_id:'flow',node_id:'task'}),['发布 (测试)','注册/更新'])
  assert.deepEqual(s.source({...binding,workflow_id:'flow',node_id:'missing'}),['发布 (测试)'])
  assert.deepEqual(s.source({...binding,workflow_id:'gone'}),['applicationDomain.pipelineBinding'])
  assert.deepEqual(s.source(binding),['applicationDomain.legacyBinding'])
  assert.equal(s.channelOptions.value[0].name,'测试群')
  assert.equal(s.channelOptions.value[0].channelType,'wecom')
})
test('默认长期，设置短期须选择有效渠道，自动更新域名进度保留期限草稿与版本',async t=>{
  const {state:s,writes}=await drawer(t)
  assert.equal(s.term.value,'permanent')
  assert.equal(s.validLifetime.value,false)
  assert.deepEqual(s.terms,['permanent','1d','3d','7d','1m'])
  s.term.value='1d'
  await s.saveLifetime()
  s.channelIDs.value=['unknown']
  await s.saveLifetime()
  assert.equal(writes().length,0)
  s.channelIDs.value=['ch']
  await s.load(false)
  await s.saveLifetime()
  assert.deepEqual(writes(),[{method:'put',path:'/applications/app-a/lifetime',body:{term:'1d',channel_ids:['ch'],renew:false,version:0}}])
})
test('已到期支持续期，也可改长期并清空通知渠道',async t=>{
  const response={lifetime:{...term,term:'3d',expired:true,version:7,channel_ids:['ch'],expires_at:'2026-01-03T00:00:00Z'}}
  const h=await drawer(t,{response})
  assert.equal(h.state.lifetime.value.expired,true)
  h.state.term.value='1m'
  await h.state.saveLifetime()
  assert.deepEqual(h.writes()[0].body,{term:'1m',channel_ids:['ch'],renew:true,version:7})
  await h.state.load()
  h.state.term.value='permanent'
  await h.state.saveLifetime()
  assert.deepEqual(h.writes()[1].body,{term:'permanent',channel_ids:[],renew:false,version:7})
})
test('渠道创建校验权限，切换类型清空地址和加签密钥，结果只保留选项所需字段',async t=>{
  const denied=await drawer(t,{props:{canCreateChannel:false}})
  denied.state.openChannel()
  assert.equal(denied.state.channel.value,undefined)
  const channel={type:'email',id:'new',name:'演示通知'}
  const {state:s,writes}=await drawer(t,{api:{post:async()=>({data:{channel:{...channel,endpoint:'未展示',token:'未展示'}}})}})
  s.term.value='7d'
  s.openChannel()
  assert.deepEqual(s.channelTypes,['feishu','dingtalk','wecom','email'])
  Object.assign(s.channel.value,{name:channel.name,endpoint:'https://bot.example.com',token:'value',type:'email'})
  assert.equal(s.channel.value.endpoint,'')
  assert.equal(s.channel.value.token,'')
  s.channel.value.endpoint='dev@example.com'
  await s.createChannel()
  assert.deepEqual(writes(),[{method:'post',path:'/notification-channels',body:{name:channel.name,type:'email',endpoint:'dev@example.com',token:''}}])
  assert.deepEqual(s.channels.value.at(-1),channel)
  assert.deepEqual(s.channelIDs.value,['new'])
  assert.equal(s.channel.value,undefined)
})
test('参数校验保留草稿，版本冲突禁止覆盖，切换项目后不重放写请求',async t=>{
  let code='application_domain_conflict'
  const {state:s,writes,storage,win,events}=await drawer(t,{api:{put:async()=>{throw {axios:true,response:{status:409,data:{code}},message:'提交失败'}}}})
  s.term.value='1d'
  s.channelIDs.value=['ch']
  await s.saveLifetime()
  assert.equal(s.stale.value,false)
  assert.equal(s.term.value,'1d')
  code='application_domain_version'
  await s.saveLifetime()
  assert.equal(s.stale.value,true)
  await s.saveLifetime()
  assert.equal(writes().length,2)
  await s.load()
  s.term.value='1d'
  s.channelIDs.value=['ch']
  storage.project='p2'
  win.dispatchEvent(new Event('edo:projects-changed'))
  await s.saveLifetime()
  assert.equal(writes().length,2)
  assert.ok(events.some(e=>e.name==='close'))
})
test('仅展示服务端已激活且域名与访问地址一致的 http(s) 链接',()=>{
  const summary=vue.reactive({bindings:[{...binding}]})
  const {state:s,stop}=componentHarness('../src/components/ApplicationDomainSummary.vue',{props:{summary}})
  assert.equal(s.href(summary.bindings[0]),binding.url)
  for(const value of ['javascript:alert(1)','https://elsewhere.example.com','https://user@web.dev.example.com']) {
    summary.bindings[0].url=value
    assert.equal(s.href(summary.bindings[0]),undefined)
  }
  summary.bindings[0].url=binding.url
  summary.bindings[0].status='releasing'
  assert.equal(s.href(summary.bindings[0]),undefined)
  stop()
})

const certDrawer=(t,options={})=>drawer(t,{admin:true,component:'DomainCertificateDrawer',...options})
test('独立证书允许根域、通配和指定子域，可不配置网关，邮箱或签发机构变化后必须重新确认',async t=>{
  const {state:s,writes}=await certDrawer(t,{permissions:['dns.read','dns.create'],response:{certificates:[]}})
  s.edit()
  s.form.value.email='account@example.com'
  assert.equal(s.valid.value,false)
  s.consent.value=true
  for (const prefix of ['','*.*','a.*','..api','a@','-api','api-']) {
    s.form.value.prefix=prefix
    assert.equal(s.valid.value,false,prefix)
  }
  for (const prefix of ['@','*','*.dev','api','web.dev']) {
    s.form.value.prefix=prefix
    assert.equal(s.valid.value,true,prefix)
  }
  s.form.value.email='owner@example.com'
  assert.equal(s.valid.value,false)
  s.consent.value=true
  s.form.value.directory_url='https://ca.example.com/acme'
  assert.equal(s.valid.value,false)
  s.consent.value=true
  await s.submit()
  assert.equal(writes()[0].method,'post')
  assert.equal(writes()[0].path,'/dns/domains/zone/certificates')
  assert.equal(writes()[0].body.accept_terms,true)
  assert.equal(writes()[0].body.prefix,'web.dev')
  assert.deepEqual(writes()[0].body.targets,[])
})
test('多目标同步支持 SSH 主机、Nginx、APISIX 和 Kubernetes，按权限授权，不发送状态字段',async t=>{
  const {state:s,writes}=await certDrawer(t,{permissions:[...dns,...host,...cluster]})
  s.edit(certificate)
  s.form.value.prefix='*.dev'
  const targets=[
    {kind:'host',host_id:'host',cert_path:'/srv/cert.pem',key_path:'/srv/key.pem'},
    {kind:'nginx',host_id:'host',cert_path:'/etc/nginx/cert.pem',key_path:'/etc/nginx/key.pem'},
    {kind:'apisix',admin_url:'https://gate.example.com',admin_key:'new-value'},
    {kind:'kubernetes',cluster_id:'cluster',namespace:'dev',secret_name:'web-tls'},
  ]
  for (const [index,fields] of targets.entries()) {
    s.addTarget()
    s.changeKind(index,fields.kind)
    assert.equal(s.valid.value,false)
    Object.assign(s.form.value.targets[index],fields)
    assert.equal(s.valid.value,true)
  }
  await s.submit()
  const [request]=writes()
  assert.equal(request.method,'put')
  assert.equal(request.body.version,5)
  assert.equal(request.body.id,'dev-cert')
  assert.deepEqual(JSON.parse(JSON.stringify(request.body.targets)),targets)
})
test('保留既有目标身份和空密钥，修改地址后必须新建目标并重新填写密钥',async t=>{
  const saved={kind:'apisix',id:'gateway',admin_url:'https://old.example.com',has_admin_key:true}
  const item={...certificate,targets:[saved]}
  const {state:s,writes}=await certDrawer(t,{response:{certificates:[item]}})
  s.edit(item)
  const target=s.form.value.targets[0]
  assert.equal(s.retained(target).id,'gateway')
  assert.equal(target.admin_key,'')
  assert.equal(s.valid.value,true)
  target.admin_key='for-old-gateway'
  s.updateAdminURL(target,'https://new.example.com')
  assert.equal(s.valid.value,false)
  assert.equal(target.admin_key,'')
  assert.equal(s.retained(target),undefined)
  target.admin_key='for-new-gateway'
  await s.submit()
  assert.deepEqual(JSON.parse(JSON.stringify(writes()[0].body.targets)),[{kind:'apisix',admin_url:'https://new.example.com',admin_key:'for-new-gateway'}])
})
test('独立证书的读取、创建、修改、删除、重试按 DNS 权限分别校验，正在使用时不可删除',async t=>{
  const {state:s,writes}=await certDrawer(t,{permissions:['dns.read','dns.execute','dns.delete']})
  s.edit()
  s.edit(certificate)
  assert.equal(s.form.value,undefined)
  assert.equal(s.canTarget('host'),false)
  assert.equal(s.canTarget('kubernetes'),false)
  s.removing.value={...certificate,in_use:true}
  await s.remove()
  assert.equal(writes().length,0)
  await s.retry({...certificate,status:'failed'})
  s.removing.value=certificate
  await s.remove()
  assert.deepEqual(writes(),[
    {method:'post',path:'/dns/domains/zone/certificates/dev-cert/retry',body:{version:5}},
    {method:'delete',path:'/dns/domains/zone/certificates/dev-cert',body:{version:5}},
  ])
})
test('流水线侧仅查询当前应用当前流水线，改部署任务清除不再适用的目标字段',async t=>{
  const props={applicationID:'app-a',workflowID:'wf',node:{id:'node',config:{domain:{deploy_node_id:'first',label:'web',domain_id:'zone',host_id:'h1',port:80,service:'old'}}},hosts:[],deployments:[],disabled:false}
  const response={bindings:[{...binding,node_id:'node',workflow_id:'wf'},{...binding,id:'elsewhere',node_id:'node',workflow_id:'other'}]}
  const {state:s,writes,calls,events}=await drawer(t,{component:'PipelineDomainFields',props,response})
  assert.equal(calls[0].path,'/applications/app-a/workflows/wf/domains')
  assert.equal(s.bindings.value.length,1)
  s.change({deploy_node_id:'second'})
  assert.deepEqual(JSON.parse(JSON.stringify(events.at(-1).args[0])),{deploy_node_id:'second',domain_id:'zone',label:'web'})
  assert.equal(writes().length,0)
})
test('主机同步和 Nginx 网关必须有目标主机权限，单证书限制 24 个同步目标',async t=>{
  const {state:s}=await certDrawer(t)
  s.edit()
  assert.equal(s.canTarget('host'),false)
  assert.equal(s.canTarget('nginx'),false)
  assert.equal(s.canTarget('kubernetes'),false)
  for(let i=0;i<25;i++)s.addTarget()
  assert.equal(s.form.value.targets.length,24)
  assert.ok(s.form.value.targets.every(item=>item.kind==='apisix'))
  const policyView=await drawer(t,{admin:true,response:{policy:{...policy,gateway:'nginx',host_id:'host',config_dir:'/etc/nginx/conf.d'}}})
  assert.equal(policyView.state.canSave.value,false)
  policyView.state.form.value.enabled=false
  assert.equal(policyView.state.canSave.value,true)
})
