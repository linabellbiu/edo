import assert from 'node:assert/strict'
import {readFileSync} from 'node:fs'
import {test} from 'node:test'
import {compileScript,parse} from '@vue/compiler-sfc'
import {renderToString} from '@vue/server-renderer'
import * as vue from 'vue'
import ts from 'typescript'
import postcss from 'postcss'

const source=readFileSync(new URL('../src/components/PageToolbar.vue',import.meta.url),'utf8')
const compiled=compileScript(parse(source).descriptor,{id:'toolbar-layout',inlineTemplate:true}).content
const output=ts.transpileModule(compiled,{compilerOptions:{module:ts.ModuleKind.CommonJS,target:ts.ScriptTarget.ES2022}}).outputText
const module={exports:{}}
new Function('require','module','exports',output)(name=>{assert.equal(name,'vue');return vue},module,module.exports)
const PageToolbar=module.exports.default
const styles=postcss.parse(readFileSync(new URL('../src/styles/vben.css',import.meta.url),'utf8'))
function declarations(selector){
  const result={}
  styles.walkRules(rule=>{if(rule.parent.type!=='atrule'&&rule.selectors.includes(selector))for(const declaration of rule.nodes)if(declaration.type==='decl')result[declaration.prop]=declaration.value})
  return result
}
const render=(slots,props={})=>renderToString(vue.createSSRApp({render:()=>vue.h(PageToolbar,props,slots)}))
const input=()=>vue.h('input',{'data-test':'search','aria-label':'合成搜索'})
const status=()=>vue.h('select',{'data-test':'status','aria-label':'合成状态'},[vue.h('option','全部')])

for(const order of ['status-first','search-first'])test(`共用工具栏左侧筛选按声明顺序输出，不强制搜索第一位：${order}`,async()=>{
  const controls=order==='status-first'?[status(),input()]:[input(),status()]
  const html=await render({filters:()=>controls,default:()=>[vue.h('button',{'data-test':'refresh'},'刷新'),vue.h('button',{'data-test':'create'},'新建')]})
  const first=order==='status-first'?'status':'search',second=order==='status-first'?'search':'status'
  assert.ok(html.indexOf('page-toolbar-filters')<html.indexOf(`data-test="${first}"`))
  assert.ok(html.indexOf(`data-test="${first}"`)<html.indexOf(`data-test="${second}"`))
  assert.ok(html.indexOf(`data-test="${second}"`)<html.indexOf('page-toolbar-actions'))
  assert.ok(html.indexOf('data-test="refresh"')<html.indexOf('data-test="create"'))
})

test('纯操作工具栏保持右侧布局，只有筛选时不生成空操作区，真实摘要仍可展示',async()=>{
  const actions=await render({default:()=>vue.h('button','刷新')})
  assert.ok(actions.includes('page-toolbar-actions'));assert.ok(!actions.includes('page-toolbar-filters'))
  const filters=await render({filters:input},{summary:'共 2 个合成资源'})
  assert.ok(filters.includes('共 2 个合成资源'));assert.ok(filters.includes('page-toolbar-filters'))
  assert.ok(!filters.includes('page-toolbar-actions'))
})

test('筛选左对齐、操作右对齐，窄屏自然换行且不使用视觉重排',()=>{
  assert.equal(declarations('.page-toolbar')['flex-wrap'],'wrap')
  assert.equal(declarations('.page-toolbar-filters')['justify-content'],'flex-start')
  assert.equal(declarations('.page-toolbar-filters')['min-width'],'0')
  assert.equal(declarations('.page-toolbar-filters')['max-width'],'100%')
  assert.equal(declarations('.page-toolbar-filters')['flex-wrap'],'wrap')
  assert.equal(declarations('.page-toolbar-actions')['justify-content'],'flex-end')
  assert.equal(declarations('.page-toolbar-actions')['margin-inline-start'],'auto')
  styles.walkRules(rule=>{
    if(!rule.selector.includes('.page-toolbar'))return
    rule.walkDecls(declaration=>{
      assert.notEqual(declaration.prop,'order','不能让视觉顺序与键盘顺序不同')
      if(declaration.prop==='flex-direction')assert.ok(!declaration.value.includes('reverse'))
    })
  })
})
