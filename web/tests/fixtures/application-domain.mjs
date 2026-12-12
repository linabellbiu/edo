import 'ant-design-vue/dist/reset.css'
import '/src/styles/vben.css'
import '/src/styles/resource-list.css'
import { createApp, h } from 'vue'
import { createPinia } from 'pinia'
import { createRouter, createMemoryHistory } from 'vue-router'
import { ConfigProvider, theme } from 'ant-design-vue'
import zhCN from 'ant-design-vue/es/locale/zh_CN'
import client from '/src/api/client'
import i18n from '/src/locales'
import { useAuthStore } from '/src/stores/auth'
import DevOpsView from '/src/views/DevOpsView.vue'
import PipelineEditorView from '/src/views/PipelineEditorView.vue'
import DomainView from '/src/views/DomainView.vue'

// 仅用于视觉回归。合成读写始终留在页面内存，不连接 DNS、网关或通知服务。
const params = new URLSearchParams(location.search)
const dns = params.has('dns'), dark = params.has('dark')
const project = 'domain-ui-preview'
const editor=params.has('editor')
const workflow={id:'wf',name:'发布流程',schema_version:1,revision:1,is_active:true,application_id:'app',
  source:{id:'src',type:'trigger',name:'代码源',config:{branch:'main',events:['manual']}},
  stages:[
    {id:'publish',name:'发布',tasks:[{id:'deploy',type:'deploy',name:'部署服务',config:{inline_deployment_plan:{kind:'compose_stack',deployment_target:{host_ids:['host','host2']}}}}]},
    {id:'route',name:'访问',tasks:[{id:'task',type:'register_domain',name:'注册域名',config:{domain:{domain_id:'zone',deploy_node_id:'deploy',label:'api',host_id:'host'}}}]},
  ]}
const app = {id:'app', project_id:project, name:'api', is_active:true, description:'', workflows:[workflow], sync_status:'synced'}
const api = { ...app,id:'other',name:'docs' }
const domain = {id:'zone', account_id:'account', name:'example.com', provider:'provider', account_name:'测试', is_active:true}
const policy = {enabled:false, gateway:'nginx', version:0, config_dir:'/etc/nginx/conf.d',record_type:'A',record_value:'',tls:false}
const channels = [{id:'1',name:'开发测试群',type:'feishu'}]
const workspace = {
  domains:[{id:'zone', name:'dev.example.com',gateway:'nginx',tls:true}], channels,
  bindings:[],
  lifetime:{application_id:'app', term:'permanent',channel_ids:[],version:0,expired:false},
}
const active = {id:'b',name:'api.dev.example.com',url:'https://api.dev.example.com',status:'active',workflow_id:'wf',node_id:'task'}
const hosts = [{id:'host',name:'测试主机甲'},{id:'host2',name:'测试主机乙'}]
const clusters = [{id:'cluster',name:'测试集群'}]
const expires = new Date(Date.now()+86400000).toISOString()
const certificates=[{id:'crt',name:'*.example.com',prefix:'*',email:'ops@example.com',status:'ready',version:1,
  expires_at:expires,renew_at:expires,targets:[{id:'t',kind:'nginx',host_id:'host',cert_path:'/etc/nginx/cert.pem',key_path:'/etc/nginx/key.pem',synced_at:expires}]}]
workspace.bindings=[active,{id:'pending',name:'old.example.com',status:'pending'}]
const existing = { ...workspace,bindings:[],lifetime:{application_id:'other',term:'1d',channel_ids:['1'],version:1,expires_at:expires} }
client.defaults.adapter = async config => {
  const method = config.method || 'get', path = config.url.split('?')[0]
  const payload = config.data ? JSON.parse(config.data) : {}
  let data
  if (method==='get') {
    const key = path.slice(1).replaceAll('-','_')
    data = ({
      '/applications':{applications:[app,api],application_domains:{app:workspace,other:existing}},
      '/applications/app/domain':workspace,
      '/applications/app/workflows/wf':{workflow,issues:[]},
      '/applications/app/workflows/wf/domains':workspace,
      '/applications/app/operation-resources':{application_id:'app',owner_project_id:project,access_project_id:project,hosts},
      '/dns/domains/zone/certificates':{hosts,clusters,certificates},
      '/applications/other/domain':existing,
      '/dns/providers':{providers:[{code:'provider',name:'合成服务商',fields:[]}]},
      '/dns/accounts':{accounts:[{id:'account',name:'测试',provider:'provider',is_active:true}]},
      '/dns/domains':{domains:[{...domain,registration_enabled:policy.enabled}]},
      '/dns/domains/zone/registration':{policy,hosts,certificates,bindings:params.has('bound')?[active]:[]},
    })[path] || {[key]:[]}
  } else if (['post','put'].includes(method) && path==='/dns/domains/zone/certificates') {
    const item = {id:String(certificates.length),...payload,name:payload.prefix==='@'?domain.name:payload.prefix+'.'+domain.name,
      version:payload.version+1,status:'pending',targets:payload.targets.map(({admin_key,...target})=>target)}
    if(method==='put') certificates.splice(certificates.findIndex(row=>row.id===item.id),1,item)
    else certificates.push(item)
    data = {}
  } else if (method==='delete' && path==='/applications/app/domain') {
    workspace.bindings=workspace.bindings.filter(item=>item.id!==payload.id)
    data = {}
  } else if (method==='put' && path==='/applications/app/lifetime') {
    workspace.lifetime = {...workspace.lifetime,...payload,version:payload.version+1,expires_at:payload.term==='permanent'?null:expires}
    data = {}
  } else if (method==='post' && path==='/notification-channels') {
    const channel = {id:String(channels.length+1),name:payload.name,type:payload.type}
    channels.push(channel)
    data = {channel}
  } else if (method==='put' && path==='/dns/domains/zone/registration') {
    delete payload.admin_key
    Object.assign(policy,payload,{version:payload.version+1})
    data = {}
  } else throw new Error('本地预览未登记操作')
  return {data:structuredClone(data),status:200,statusText:'OK',headers:{},config}
}
window.WebSocket = class extends EventTarget { readyState = 0; close() { this.readyState = 3 } }
localStorage.setItem('edo.project', project)
const pinia = createPinia(), auth = useAuthStore(pinia)
auth.user = {id:'preview', project_id:project, department_id:'department', is_superuser:!params.has('reader'),permissions:['dns.read']}
auth.loaded = true
auth.authorizationState = 'ready'
const router = createRouter({ history: createMemoryHistory(), routes: [{ path:'/',component:{ render:()=>null } }] })
await router.push(editor?'/?application=app&workflow=wf':params.has('notice') ? '/?access=1&application=other&project='+project : '/')
if (dark) document.documentElement.dataset.theme='dark'
createApp({render:()=>h(ConfigProvider,{locale:zhCN,theme:{algorithm:dark?theme.darkAlgorithm:theme.defaultAlgorithm}},
  {default:()=>editor?h(PipelineEditorView):dns?h(DomainView):h(DevOpsView,{section:'applications'})})}).use(pinia).use(i18n).use(router).mount('#root')
