import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { compileScript, parse } from '@vue/compiler-sfc'
import ts from 'typescript'
import * as vue from 'vue'

const source = readFileSync(new URL('../src/components/ApplicationVersions.vue',import.meta.url),'utf8')
const { outputText } = ts.transpileModule(compileScript(parse(source).descriptor,{id:'application-versions'}).content,{
  compilerOptions:{module:ts.ModuleKind.CommonJS,target:ts.ScriptTarget.ES2022,esModuleInterop:true},
})
function setup(t) {
  const props = vue.reactive({applicationID:'app',instances:[{id:'release'}],canPromote:true,canRollback:true,workflows:[]})
  const gets=[],posts=[],events=[],navigation=[]
  const modules={
    vue:{...vue,onBeforeUnmount:fn=>t.after(fn)},
    'ant-design-vue':{message:{success(){}}},
    'vue-router':{useRouter:()=>({push:route=>navigation.push(route)})},
    '@/api/client':{__esModule:true,default:{
      get:(path,options)=>new Promise((resolve,reject)=>gets.push({path,options,resolve,reject})),
      post:(path,body,options)=>new Promise((resolve,reject)=>posts.push({path,body,options,resolve,reject})),
    }},
    '@/api/resources':{apiErrorMessage:()=>'目标发生变化'},
  }
  const module={exports:{}}
  new Function('require','module','exports',outputText)(name=>modules[name]||{},module,module.exports)
  const scope=vue.effectScope()
  t.after(()=>scope.stop())
  const state=scope.run(()=>module.exports.default.setup(props,{expose(){},emit:(...args)=>events.push(args)}))
  return {props,state,gets,posts,events,navigation}
}
const row={id:'release',number:6,artifact_id:'asset',digest:'sha256:original',commit_sha:'previous',target_name:'测试环境'}
const preview={artifact_id:row.artifact_id,digest:row.digest,confirmation:'snapshot',targets:[{id:'other'}]}
const flush=()=>new Promise(resolve=>setImmediate(resolve))

test('当前版本按部署记录识别，同名旧版本与版本比较均展示真实目标',t=>{
  const {props,state}=setup(t)
  const target={...row,namespace:'test',workload_name:'api',container_name:'web'}
  const older={...target,id:'older'}
  assert.equal(state.current.value.has(target.id),true)
  assert.equal(state.current.value.has(older.id),false)
  assert.equal(state.displayLocation(target),'测试环境 / test / api / web')
  assert.equal(state.displayLocation(older),state.displayLocation(target))
  assert.equal(state.facts(target).部署位置,state.displayLocation(target))
  props.instances=[]
  assert.equal(state.current.value.has(target.id),false)
})

test('发布版本基于成功部署分页，可跨页比较制品、来源和目标',async t=>{
  const {state,gets}=setup(t)
  assert.equal(gets[0].path,'/applications/app/versions')
  gets[0].resolve({data:{versions:[row],before:6}})
  await flush()
  state.selected.value=['release']
  const pending=state.load(true)
  assert.equal(gets[1].options.params.before,6)
  gets[1].resolve({data:{versions:[{...row,id:'older',number:5,commit_sha:'older',target_name:'其他环境'}],before:0}})
  await pending
  state.selected.value.push('older')
  assert.equal(state.rows.value.length,2)
  assert.deepEqual(state.differences.value.filter(item=>item.changed).map(item=>item.key),['部署位置','提交'])
  assert.equal(state.differences.value.find(item=>item.key==='制品摘要').changed,false)
})

test('预览仅接受最新目标，确认绑定审核快照，重复点击不会重复创建',async t=>{
  const {state,posts,events,navigation}=setup(t)
  state.source.value=row
  const old=state.checkTarget('first')
  const checking=state.checkTarget('second')
  assert.equal(posts[0].options.signal.aborted,true)
  posts[1].resolve({data:{preview}})
  await checking
  posts[0].resolve({data:{preview:{...preview,confirmation:'old'}}})
  await old
  const submitting=state.promote()
  await state.promote()
  assert.equal(posts.length,3)
  assert.equal(posts[2].path,'/applications/app/versions/release/promotion')
  assert.deepEqual(posts[2].body,{workflow_id:'second',confirmation:'snapshot'})
  posts[2].resolve({data:{pipeline_run:{id:'run'}}})
  await submitting
  assert.deepEqual(events,[['promoted']])
  assert.equal(navigation[0].query.run,'run')
})

test('制品摘要变化或撤销权限后禁止晋级',async t=>{
  const {props,state,posts}=setup(t)
  state.source.value=row
  const checking=state.checkTarget('other')
  posts[0].resolve({data:{preview:{...preview,digest:'sha256:replacement'}}})
  await checking
  await state.promote()
  assert.equal(posts.length,1)
  assert.ok(state.promotionError.value)
  state.preview.value=preview
  props.canPromote=false
  await state.promote()
  await vue.nextTick()
  assert.equal(posts.length,1)
  assert.equal(state.source.value,undefined)
})
