import assert from 'node:assert/strict'
import test from 'node:test'
import * as vue from 'vue'
import { componentHarness, loadFrontend } from './acceptanceHarness.mjs'

const binding = { id:'binding-a', status:'active', name:'web.demo.example.com', url:'https://web.demo.example.com' }
const term = { application_id:'app-a', term:'permanent', version:0, expired:false, channel_ids:[] }
const workspace = {
  lifetime:term, channels:[{id:'ch',name:'测试群',type:'wecom'}],
  domains:[{id:'zone',name:'demo.example.com',gateway:'nginx',tls:true}], targets:[],
}
const policy = {
  enabled:true, version:4, gateway:'apisix', admin_url:'https://gateway.example.com', has_admin_key:true,
  local_upstream_host:'local.example.com', subdomain:'demo', record_type:'A', record_value:'192.0.2.1',
  email:'example@example.com', directory_url:'', tls:true,
}

async function drawer(t, {admin=false, response={}, api={}, props={}}={}) {
  const auth=vue.reactive({user:{id:'operator',project_id:'p',department_id:'d',is_superuser:admin,permissions:['application.read','application.update']},authorizationReady:true,authorizationState:'ready'})
  const calls=[], win=new EventTarget(), storage={ project:'p', getItem(){return this.project} }
  const snapshot=admin?{policy,hosts:[{id:'host',name:'主机'}],...response}:{...workspace,...response}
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
  const h=componentHarness('../src/components/'+(admin?'DomainRegistrationDrawer':'ApplicationDomainDrawer')+'.vue',{modules,globals,props:{...defaults,...props}})
  t.after(h.stop)
  await h.state.load()
  return {...h,auth,win,storage,calls,writes:()=>calls.filter(c=>c.method!=='get')}
}

test('自动注册仅在选定网关后生效，切换管理地址不能沿用原密钥，改证书账户必须重新确认', async t=>{
  const {state:s,writes}=await drawer(t,{admin:true})
  assert.equal(s.canSave.value,true)
  assert.equal(s.adminKey.value,'')
  s.adminKey.value='previous-address-key'
  s.form.value.admin_url='https://new.example.com'
  assert.equal(s.adminKey.value,'')
  await s.submit()
  assert.equal(writes().length,0)
  s.adminKey.value='new-key'
  s.form.value.email='owner@example.com'
  await vue.nextTick()
  assert.equal(s.canSave.value,false)
  s.accepted.value=true
  s.form.value.directory_url='https://ca.example.com/acme'
  await vue.nextTick()
  assert.equal(s.canSave.value,false)
  s.accepted.value=true
  await s.submit()
  const [request]=writes()
  assert.equal(request.path,'/dns/domains/zone/registration')
  assert.equal(request.method,'put')
  assert.equal(request.body.version,4)
  assert.equal(request.body.accept_terms,true)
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
  const {state:s,writes}=await drawer(t,{admin:true,response:{policy:{...policy,enabled:false}}})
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
test('申请允许未部署的应用自动生成名称，成功后读取后台状态，不能重复提交',async t=>{
  let submissions=0
  const {state:s,writes,events}=await drawer(t,{api:{
    get:async()=>({data:{...workspace,binding:submissions?{...binding,status:'pending'}:undefined}}),
    post:async()=>{submissions++;return {}},
  }})
  await Promise.all([s.requestDomain(),s.requestDomain()])
  await vue.nextTick()
  assert.deepEqual(writes(),[{path:'/applications/app-a/domain',method:'post',body:{domain_id:'zone',label:'',target_id:''}}])
  assert.equal(s.binding.value.status,'pending')
  assert.ok(events.some(e=>e.name==='changed'))
  await s.requestDomain()
  assert.equal(submissions,1)
})
test('部署有多个端口必须选择，未匹配目标的失败记录可指定端口重试',async t=>{
  const targets=[{id:'port-a',name:'主机甲 8080'},{id:'port-b',name:'主机乙 9080'}]
  const h=await drawer(t,{response:{targets}})
  await h.state.requestDomain()
  assert.equal(h.writes().length,0)
  h.state.targetID.value='port-b'
  h.state.label.value=' demo '
  await h.state.requestDomain()
  assert.deepEqual(h.writes()[0].body,{domain_id:'zone',label:'demo',target_id:'port-b'})
  const retry=await drawer(t,{response:{targets,binding:{...binding,status:'failed'}}})
  await retry.state.retryDomain()
  assert.equal(retry.writes().length,0)
  retry.state.targetID.value='port-a'
  await retry.state.retryDomain()
  assert.deepEqual(retry.writes(),[{method:'post',path:'/applications/app-a/domain/retry',body:{id:binding.id,target_id:'port-a'}}])
})
test('停用时只能释放准确确认过的域名，不能申请或重试',async t=>{
  const {state:s,writes}=await drawer(t,{props:{application:{id:'app-a',name:'web',is_active:false}},response:{binding:{...binding,status:'failed'}}})
  await s.retryDomain()
  await s.release()
  s.releaseID.value='old-binding'
  await s.release()
  assert.equal(writes().length,0)
  s.releaseID.value=binding.id
  await s.release()
  assert.deepEqual(writes(),[{method:'delete',path:'/applications/app-a/domain',body:{id:binding.id}}])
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
  s.label.value='unsaved-label'
  await s.load(false)
  await s.saveLifetime()
  assert.equal(s.label.value,'unsaved-label')
  assert.deepEqual(writes(),[{method:'put',path:'/applications/app-a/lifetime',body:{term:'1d',channel_ids:['ch'],renew:false,version:0}}])
})
test('已到期支持续期，也可改长期并清空通知渠道',async t=>{
  const response={lifetime:{...term,term:'3d',expired:true,version:7,channel_ids:['ch'],expires_at:'2026-01-03T00:00:00Z'}}
  const h=await drawer(t,{response})
  assert.equal(h.state.canRegister.value,false)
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
  const {state:s,writes,storage,win,events}=await drawer(t,{api:{post:async()=>{throw {axios:true,response:{status:409,data:{code}},message:'提交失败'}}}})
  s.label.value='bad'
  await s.requestDomain()
  assert.equal(s.stale.value,false)
  assert.equal(s.label.value,'bad')
  code='application_domain_version'
  await s.requestDomain()
  assert.equal(s.stale.value,true)
  await s.requestDomain()
  assert.equal(writes().length,2)
  await s.load()
  storage.project='p2'
  win.dispatchEvent(new Event('edo:projects-changed'))
  await s.requestDomain()
  assert.equal(writes().length,2)
  assert.ok(events.some(e=>e.name==='close'))
})
test('仅展示服务端已激活且域名与访问地址一致的 http(s) 链接',()=>{
  const summary=vue.reactive({binding:{...binding}})
  const {state:s,stop}=componentHarness('../src/components/ApplicationDomainSummary.vue',{props:{summary}})
  assert.equal(s.href.value,binding.url)
  for(const value of ['javascript:alert(1)','https://elsewhere.example.com','https://user@web.demo.example.com']) {
    summary.binding.url=value
    assert.equal(s.href.value,undefined)
  }
  summary.binding.url=binding.url
  summary.binding.status='releasing'
  assert.equal(s.href.value,undefined)
  stop()
})
