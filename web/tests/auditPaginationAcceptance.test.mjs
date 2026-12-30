import assert from 'node:assert/strict'
import {readFileSync} from 'node:fs'
import {test} from 'node:test'
import {parse} from '@vue/compiler-sfc'
import * as vue from 'vue'
import {renderToString} from 'vue/server-renderer'
import {createI18n} from 'vue-i18n'
import {AxiosError,isAxiosError} from 'axios'
import {componentHarness,loadFrontend} from './acceptanceHarness.mjs'

const records=(prefix,count)=>Array.from({length:count},(_,i)=>({id:`${prefix}-${i}`,action:prefix,resource_type:'test',result:'succeeded'}))
const {default:i18n}=loadFrontend('../src/locales/index.ts',{'vue-i18n':{createI18n}})
const page=(prefix,number=1,total=251,snapshot='301',limit=100)=>({
  audit_logs:records(prefix,Math.min(limit,total-(number-1)*limit)),page:number,total,limit,snapshot:total?snapshot:'',
})
const pageFor=url=>{
  const number=Number(url.searchParams.get('page'))
  return page(['first','second','last'][number-1],number)
}
const settle=()=>new Promise(resolve=>setImmediate(resolve))

function audit(t,{codes=['audit.read'],get}={}) {
  const identity=vue.reactive({id:'operator-a',department_id:'department-a',project_id:'project-a',is_superuser:false,permissions:[...codes]})
  const auth={user:identity,get permissions(){return new Set(identity.permissions)},canAny:required=>identity.is_superuser||!required.length||required.some(code=>identity.permissions.includes(code))}
  const unmount=[]
  const h=componentHarness('../src/views/AccessView.vue',{
    query:{view:'audit'},
    modules:{'vue-i18n':{useI18n:()=>i18n.global},axios:{isAxiosError},'@/stores/auth':{useAuthStore:()=>auth},vue:{...vue,onMounted(){},onBeforeUnmount:callback=>unmount.push(callback)}},
    api:{get:async(path,options)=>{
      const url=new URL(path,'https://edo.example')
      if(url.pathname==='/audit-logs')return {data:await get(url,options)}
      return {data:{users:[],departments:[],roles:[],permissions:[]}}
    }},
  })
  t.after(h.stop)
  return {...h,identity,unmount,auditRequests:()=>h.requests.filter(item=>item.path.startsWith('/audit-logs'))}
}

function pendingAudit(t,options={}) {
  const pending=[]
  const h=audit(t,{...options,get:(url,request)=>new Promise((resolve,reject)=>pending.push({url,request,resolve,reject}))})
  return {...h,pending}
}

test('首次仅请求第1页100条，能直达第100页并原样使用服务端19位快照',async t=>{
  const snapshot='9223372036854775806'
  const h=audit(t,{get:url=>{
    const number=Number(url.searchParams.get('page'))
    return page('data',number,9907,snapshot)
  }})
  await h.state.refresh()
  assert.deepEqual(h.auditRequests().map(item=>item.path),['/audit-logs?page=1&limit=100'])
  assert.equal(h.state.audits.value.length,100)
  assert.equal(h.state.auditTotal.value,9907)
  assert.equal(h.state.auditPage.value,1)
  assert.equal(h.state.auditSnapshot.value,snapshot)
  await h.state.changeAuditPage(100,100)
  assert.equal(h.state.auditPage.value,100)
  assert.equal(h.state.audits.value.length,7)
  assert.equal(h.auditRequests().length,2)
  assert.equal(h.auditRequests()[1].path,'/audit-logs?page=100&limit=100&snapshot='+snapshot)
})

test('审计可前后翻页，只保留当前页且不重复或越界请求，翻回首页仍用原快照',async t=>{
  const h=audit(t,{get:pageFor})
  await h.state.refresh()
  for(const invalid of [0,-1,1,1.5,4,NaN])await h.state.changeAuditPage(invalid,100)
  for(const invalid of [0,3,51,200,'10'])await h.state.changeAuditPage(1,invalid)
  assert.equal(h.auditRequests().length,1)
  await h.state.changeAuditPage(2,100)
  assert.equal(h.state.auditPage.value,2);assert.equal(h.state.audits.value.length,100)
  assert.equal(h.state.audits.value[0].action,'second')
  await h.state.changeAuditPage(3,100)
  assert.equal(h.state.auditPage.value,3);assert.equal(h.state.audits.value.length,51)
  assert.equal(h.state.auditTotal.value,251)
  await h.state.changeAuditPage(4,100);assert.equal(h.auditRequests().length,3)
  await h.state.changeAuditPage(2,100)
  assert.equal(h.state.auditPage.value,2);assert.equal(h.state.audits.value[0].action,'second')
  await h.state.changeAuditPage(1,100)
  assert.equal(h.state.auditPage.value,1);assert.equal(h.state.audits.value[0].action,'first')
  assert.deepEqual(h.auditRequests().map(item=>item.path),[
    '/audit-logs?page=1&limit=100','/audit-logs?page=2&limit=100&snapshot=301','/audit-logs?page=3&limit=100&snapshot=301',
    '/audit-logs?page=2&limit=100&snapshot=301','/audit-logs?page=1&limit=100&snapshot=301',
  ])
})

test('审计刷新从最新首页重新请求，成功后更新总数和快照',async t=>{
  let refreshed=false
  const h=audit(t,{get:url=>refreshed?page('fresh',1,501,'900'):pageFor(url)})
  await h.state.refresh();await h.state.changeAuditPage(2,100)
  assert.equal(h.state.auditPage.value,2)
  refreshed=true;await h.state.refresh()
  assert.equal(h.state.auditPage.value,1);assert.equal(h.state.audits.value[0].action,'fresh')
  assert.equal(h.state.auditTotal.value,501);assert.equal(h.state.auditSnapshot.value,'900')
  assert.equal(h.auditRequests().length,3)
  assert.equal(h.auditRequests().at(-1).path,'/audit-logs?page=1&limit=100')
})

test('服务端按可见范围校正至末页或空页时一次请求即显示正确页码和记录',async t=>{
  const h=audit(t,{get:url=>url.searchParams.has('snapshot')?page('new-last',2,110,'160'):page('first')})
  await h.state.refresh();await h.state.changeAuditPage(3,100)
  assert.equal(h.state.auditPage.value,2)
  assert.equal(h.state.auditTotal.value,110)
  assert.equal(h.state.audits.value.length,10)
  assert.equal(h.state.auditSnapshot.value,'160')
  assert.equal(h.auditRequests().length,2)
  const empty=audit(t,{get:url=>url.searchParams.has('snapshot')?page('empty',1,0):page('first')})
  await empty.state.refresh();await empty.state.changeAuditPage(2,100)
  assert.equal(empty.state.auditPage.value,1)
  assert.equal(empty.state.auditTotal.value,0)
  assert.equal(empty.state.auditSnapshot.value,'')
  assert.deepEqual(empty.state.audits.value,[])
  await empty.state.changeAuditPage(1,10)
  assert.equal(empty.auditRequests().length,2)
})

test('审计翻页失败保留页号、记录和快照，重试不跳过失败页，错误不暴露内部信息',async t=>{
  let failures=0
  const h=audit(t,{get:url=>{
    if(url.searchParams.get('page')==='3'&&failures++===0)throw new Error('internal details')
    return pageFor(url)
  }})
  await h.state.refresh();await h.state.changeAuditPage(2,100);await h.state.changeAuditPage(3,100)
  assert.equal(h.state.auditPage.value,2);assert.equal(h.state.auditTotal.value,251)
  assert.equal(h.state.audits.value[0].action,'second');assert.equal(h.state.auditSnapshot.value,'301')
  assert.equal(h.state.auditLoading.value,false)
  assert.match(h.notifications.at(-1).value,/审计日志.*失败/)
  assert.doesNotMatch(h.notifications.at(-1).value,/internal details/)
  await h.state.changeAuditPage(3,100)
  assert.equal(h.state.auditPage.value,3);assert.equal(h.state.audits.value[0].action,'last')
  assert.equal(h.auditRequests().at(-1).path,'/audit-logs?page=3&limit=100&snapshot=301')
  assert.equal(h.state.auditError.value,'')
})

test('审计刷新失败保留原页上下文，不把第二页旧记录冒充第一页',async t=>{
  let fail=false
  const h=audit(t,{get:url=>{
    if(fail)throw new Error('刷新失败')
    return pageFor(url)
  }})
  await h.state.refresh();await h.state.changeAuditPage(2,100)
  fail=true;await h.state.refresh()
  assert.equal(h.state.auditPage.value,2);assert.equal(h.state.audits.value[0].action,'second')
  assert.equal(h.state.auditSnapshot.value,'301')
  assert.match(h.notifications.at(-1).value,/审计日志.*失败/)
})

test('刷新接管正在读取的旧页，迟到旧成功不得覆盖首页和新快照',async t=>{
  const h=pendingAudit(t)
  const initial=h.state.refresh();h.pending[0].resolve(page('first'));await initial
  const next=h.state.changeAuditPage(2,100),refresh=h.state.refresh()
  h.pending[2].resolve(page('fresh',1,540,'900'));await refresh
  h.pending[1].resolve(page('old-second',2));await next
  assert.equal(h.pending[1].request.signal.aborted,true)
  assert.equal(h.state.auditPage.value,1);assert.equal(h.state.audits.value[0].action,'fresh')
  assert.equal(h.state.auditSnapshot.value,'900');assert.equal(h.state.auditLoading.value,false)
})

test('旧审计错误不弹出且finally不能结束仍在读取的新页loading',async t=>{
  const h=pendingAudit(t)
  const old=h.state.refresh(),current=h.state.refresh()
  h.pending[0].reject(new Error('过时请求失败'));await old
  const loadingBeforeCurrent=h.state.auditLoading.value,notificationsBeforeCurrent=[...h.notifications]
  h.pending[1].resolve(page('current',1,10));await current
  assert.equal(loadingBeforeCurrent,true);assert.deepEqual(notificationsBeforeCurrent,[])
  assert.equal(h.state.audits.value[0].action,'current');assert.equal(h.state.auditLoading.value,false)
})

test('审计分页忙碌时不重复读取或更改条数，响应页码、快照或数量非法时保留原页',async t=>{
  const h=pendingAudit(t)
  const initial=h.state.refresh();h.pending[0].resolve(page('first'));await initial
  const invalid=[{page:1},{snapshot:9223372036854775807},{snapshot:'0'},{snapshot:''},{snapshot:'302'},{limit:20},{total:-1},{audit_logs:[]}]
  for(const [index,patch] of invalid.entries()){
    const next=h.state.changeAuditPage(2,100)
    await h.state.changeAuditPage(2,100);await h.state.changeAuditPage(3,100);await h.state.changeAuditPage(1,10)
    assert.equal(h.pending.length,index+2)
    h.pending.at(-1).resolve({...page('second',2),...patch});await next
    assert.equal(h.state.auditPage.value,1)
    assert.equal(h.state.audits.value[0].action,'first')
    assert.match(h.state.auditError.value,/审计日志.*失败/)
  }
})

test('离开审计视图立即清空并取消旧页，再进入只请求首页一次',async t=>{
  const h=pendingAudit(t,{codes:['audit.read','role.read']})
  const initial=h.state.refresh();h.pending[0].resolve(page('first'));await initial
  const next=h.state.changeAuditPage(2,100)
  h.route.query.view='roles';await vue.nextTick()
  assert.equal(h.state.audits.value.length,0);assert.equal(h.state.auditTotal.value,0)
  assert.equal(h.requests.filter(item=>item.path==='/roles').length,1)
  h.pending[1].resolve(page('old-second',2));await next
  assert.equal(h.state.audits.value.length,0)
  h.route.query.view='audit';await vue.nextTick()
  assert.equal(h.pending.length,3);assert.equal(h.pending[2].url.search,'?page=1&limit=100')
  h.pending[2].resolve(page('fresh',1,2));await settle()
  assert.equal(h.state.auditPage.value,1);assert.equal(h.state.audits.value[0].action,'fresh')
})

for(const field of ['id','department_id','project_id']) {
  test(`审计访问上下文${field}变化立即丢弃旧页，并从新范围首页读取`,async t=>{
    const h=pendingAudit(t)
    const initial=h.state.refresh();h.pending[0].resolve(page('first'));await initial
    const next=h.state.changeAuditPage(2,100)
    h.identity[field]='changed';await vue.nextTick()
    assert.equal(h.state.audits.value.length,0);assert.equal(h.pending[2].url.search,'?page=1&limit=100')
    h.pending[1].resolve(page('old-scope',2));await next
    assert.equal(h.state.audits.value.length,0)
    h.pending[2].resolve(page('new-scope',1));await settle()
    assert.equal(h.state.audits.value[0].action,'new-scope');assert.equal(h.state.auditPage.value,1)
  })
}

test('撤销审计权限立即取消读取清空记录；恢复后只读取新首页',async t=>{
  const h=pendingAudit(t)
  const initial=h.state.refresh();h.pending[0].resolve(page('first'));await initial
  const next=h.state.changeAuditPage(2,100)
  h.identity.permissions=[];await vue.nextTick()
  assert.equal(h.state.audits.value.length,0);assert.equal(h.state.active.value,'')
  h.pending[1].reject(new Error('已撤销的旧请求失败'));await next
  assert.deepEqual(h.notifications,[]);assert.equal(h.pending.length,2)
  h.identity.permissions=['audit.read'];await vue.nextTick()
  assert.equal(h.pending.length,3);assert.equal(h.pending[2].url.search,'?page=1&limit=100')
  h.pending[2].resolve(page('restored',1));await settle()
  assert.equal(h.state.audits.value[0].action,'restored')
})

test('没有审计权限不发请求，组件卸载后旧响应和旧错误均失效',async t=>{
  const denied=audit(t,{codes:[],get:async()=>{assert.fail('无权限不得读取审计')}})
  await denied.state.refresh();assert.equal(denied.auditRequests().length,0)
  for(const reject of [false,true]) {
    const h=pendingAudit(t)
    const pending=h.state.refresh()
    h.unmount.forEach(callback=>callback())
    if(reject)h.pending[0].reject(new Error('卸载后的旧错误'))
    else h.pending[0].resolve(page('old'))
    await pending
    assert.equal(h.unmount.length,1);assert.equal(h.pending[0].request.signal.aborted,true)
    assert.equal(h.state.audits.value.length,0);assert.deepEqual(h.notifications,[])
  }
})

for(const status of [401,403]) {
  test(`审计接口返回${status}时即使身份缓存未刷新也清空旧页和快照，保留明确错误`,async t=>{
    const h=audit(t,{get:async url=>{
      if(url.searchParams.get('page')==='3')throw new AxiosError('internal details','ERR_BAD_REQUEST',undefined,undefined,{status,data:{message:'sensitive'}})
      return pageFor(url)
    }})
    await h.state.refresh();await h.state.changeAuditPage(2,100);await h.state.changeAuditPage(3,100)
    assert.equal(h.identity.permissions.includes('audit.read'),true)
    assert.equal(h.state.audits.value.length,0);assert.equal(h.state.auditPage.value,1)
    assert.equal(h.state.auditTotal.value,0);assert.equal(h.state.auditSnapshot.value,'')
    assert.equal(h.state.auditLoading.value,false)
    assert.match(h.state.auditError.value,/审计日志/);assert.doesNotMatch(h.state.auditError.value,/sensitive|internal details/)
    assert.equal(h.notifications.at(-1).value,h.state.auditError.value)
  })
}

test('审计接口500仍保留原页上下文和可重试快照',async t=>{
  const h=audit(t,{get:async url=>{
    if(url.searchParams.has('snapshot'))throw new AxiosError('internal details','ERR_BAD_RESPONSE',undefined,undefined,{status:500,data:{message:'sensitive'}})
    return page('first')
  }})
  await h.state.refresh();await h.state.changeAuditPage(2,100)
  assert.equal(h.state.audits.value.length,100);assert.equal(h.state.audits.value[0].action,'first')
  assert.equal(h.state.auditTotal.value,251);assert.equal(h.state.auditSnapshot.value,'301')
  assert.match(h.state.auditError.value,/审计日志.*失败/);assert.doesNotMatch(h.state.auditError.value,/internal details|sensitive/)
})

test('迟到旧403不得清空刷新后的合法页或替换新快照',async t=>{
  const h=pendingAudit(t)
  const initial=h.state.refresh();h.pending[0].resolve(page('first'));await initial
  const old=h.state.changeAuditPage(2,100),current=h.state.refresh()
  h.pending[2].resolve(page('current',1,540,'900'));await current
  h.pending[1].reject(new AxiosError('已过期范围拒绝','ERR_BAD_REQUEST',undefined,undefined,{status:403}));await old
  assert.equal(h.state.audits.value.length,100);assert.equal(h.state.audits.value[0].action,'current')
  assert.equal(h.state.auditSnapshot.value,'900');assert.equal(h.state.auditTotal.value,540)
  assert.equal(h.state.auditError.value,'');assert.deepEqual(h.notifications,[])
})

test('审计结果按真实枚举展示中文与状态色，未知值不冒充成功',t=>{
  const h=audit(t,{get:async()=>page('first',1,0)})
  assert.deepEqual(h.state.auditResult('succeeded'),{label:'成功',color:'success'})
  assert.deepEqual(h.state.auditResult('failed'),{label:'失败',color:'error'})
  assert.deepEqual(h.state.auditResult('denied'),{label:'拒绝',color:'warning'})
  for(const value of ['success','unexpected','',null,undefined])assert.deepEqual(h.state.auditResult(value),{label:'未知',color:'default'})
})

function accessElements() {
  const source=readFileSync(new URL('../src/views/AccessView.vue',import.meta.url),'utf8')
  const ast=parse(source).descriptor.template.ast
  const elements=[]
  function visit(node){if(node.type===1)elements.push(node);for(const child of node.children||[])visit(child)}
  visit(ast)
  return elements
}

test('审计共用分页绑定真实页号、总数、每页条数和切换事件，核验时保留尺寸并隐藏',async t=>{
  const pager=accessElements().find(node=>node.tag==='EdoPagination')
  const render=vue.compile(pager.loc.source)
  const h=audit(t,{get:pageFor})
  let props
  const html=()=>renderToString(vue.createSSRApp({
    render,components:{EdoPagination:{setup(_,{attrs}){props=attrs;return ()=>vue.h('nav')}}},
    setup:()=>({...h.state,t:i18n.global.t}),
  }))
  assert.doesNotMatch(await html(),/<nav/)
  await h.state.refresh()
  assert.match(await html(),/aria-label="审计日志分页"/)
  assert.equal(props['data-kit-id'],'audit-pagination')
  assert.equal(props.current,1)
  assert.equal(props.total,251)
  assert.equal(props['page-size'],100)
  assert.equal(props.disabled,false)
  await props.onChange(3,100);await html()
  assert.equal(props.current,3)
  assert.equal(props.total,251)
  assert.equal(h.state.audits.value.length,51)
  h.state.auditLoading.value=true;await html()
  assert.equal(props.disabled,true)
  h.state.auditLayout.value={'--audit-table-height':'6842px'}
  h.state.resetAuditPagination(false,true)
  assert.doesNotMatch(await html(),/<nav/)
  assert.ok(h.state.auditLayout.value)
})

test('模板绑定：仅审计ResourceTable关闭本地分页，其他列表继续使用默认分页',()=>{
  const elements=accessElements()
  const tables=elements.filter(node=>node.tag==='ResourceTable')
  const binding=(node,name)=>node.props.find(prop=>prop.type===7&&prop.name==='bind'&&prop.arg?.content===name)?.exp?.content
  const audits=tables.filter(node=>binding(node,'rows')==='audits')
  assert.equal(audits.length,1);assert.equal(binding(audits[0],'pagination'),'false')
  assert.ok(audits[0].props.some(prop=>prop.name==='keep-header'))
  for(const table of tables.filter(node=>binding(node,'rows')!=='audits'))assert.equal(binding(table,'pagination'),undefined)
})
