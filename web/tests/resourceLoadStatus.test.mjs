import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import * as vue from 'vue'
import { parse } from '@vue/compiler-sfc'
import { loadFrontend } from './acceptanceHarness.mjs'

function status(t){
 const props=vue.reactive({errors:{},pending:{},labels:{repositories:'代码仓库',hosts:'主机名称',deployments:'部署记录'}}),events=[]
 const component=loadFrontend('../src/components/ResourceLoadStatus.vue',{
  vue:{...vue,useId:()=> 'resource-status-preview'},'vue-i18n':{useI18n:()=>({t:(key,values)=>values?`${key}:${values.count}`:key})},
 }).default
 const scope=vue.effectScope(),state=scope.run(()=>component.setup(props,{expose(){},emit:(name,keys)=>events.push({name,keys})}))
 t.after(()=>scope.stop());return {props,state,events}
}

test('多个相同错误只展示一份原因，但保留准确资源范围和真实失败数量',t=>{
 const h=status(t)
 h.props.errors={repositories:'暂时无法读取',hosts:'暂时无法读取',deployments:'没有读取权限'}
 assert.equal(h.state.label.value,'resourceLoadStatus.failed:3')
 assert.deepEqual(h.state.groups.value,[{message:'暂时无法读取',keys:['repositories','hosts']},{message:'没有读取权限',keys:['deployments']}])
 h.props.pending.hosts=true;h.state.retry(h.state.groups.value[0].keys)
 assert.deepEqual(h.events,[{name:'retry',keys:['repositories']}])
 h.props.pending.repositories=true;h.state.retry(h.state.groups.value[0].keys)
 assert.equal(h.events.length,1)
 delete h.props.errors.repositories;delete h.props.errors.hosts
 assert.deepEqual(h.state.groups.value,[{message:'没有读取权限',keys:['deployments']}])
})

test('无错误和后台加载共用同一固定状态入口，不把等待或重试显示成新增提示行',t=>{
 const h=status(t)
 assert.equal(h.state.label.value,'resourceLoadStatus.title')
 h.props.pending.repositories=true
 assert.equal(h.state.label.value,'resourceLoadStatus.title');assert.deepEqual(h.state.pendingKeys.value,['repositories'])
 h.state.retry(['repositories']);assert.deepEqual(h.events,[])
 const source=readFileSync(new URL('../src/components/ResourceLoadStatus.vue',import.meta.url),'utf8')
 assert.match(source,/\.resource-load-status\{width:132px;height:32px;flex:0 0 132px/)
 assert.match(source,/trigger="click"/);assert.match(source,/aria-haspopup="dialog"/)
 assert.match(source,/@keydown\.esc\.stop\.prevent="open = false"/)
 assert.doesNotMatch(source,/:loading=|is-busy/)
})

test('DevOps 工作区把读取错误保留在工具栏；应用将诊断合并进刷新菜单',()=>{
 const source=readFileSync(new URL('../src/views/DevOpsView.vue',import.meta.url),'utf8')
 assert.doesNotMatch(source,/<a-alert[^>]*v-for="\(error,key\) in resourceErrors"/)
 const {descriptor}=parse(source),entries=[]
 function visit(node,parents=[]){if(node.type===1&&['ResourceLoadStatus','RefreshControl'].includes(node.tag))entries.push({node,parents});for(const child of node.children||[])visit(child,[...parents,node])}
 visit(descriptor.template.ast)
 const isOwnerEntry=({node})=>node.props.some(prop=>prop.type===7&&prop.name==='bind'&&prop.arg?.content==='errors'&&prop.exp?.content==='applicationOwnerErrors')
 const refreshEntries=entries.filter(entry=>entry.node.tag==='RefreshControl')
 const toolbarEntries=entries.filter(entry=>entry.node.tag==='ResourceLoadStatus'&&!isOwnerEntry(entry)),ownerEntries=entries.filter(isOwnerEntry)
 assert.equal(toolbarEntries.length,4)
 for(const {node,parents} of toolbarEntries){
  assert.ok(!node.props.some(prop=>prop.type===7&&['if','show','for'].includes(prop.name)))
  assert.ok(parents.some(parent=>parent.type===1&&(parent.tag==='PageToolbar'||parent.props.some(prop=>prop.type===7&&prop.name==='slot'&&prop.arg?.content==='toolbar-status'))))
 }
 assert.equal(refreshEntries.length,1,'应用只保留一个刷新及诊断入口')
 const refresh=refreshEntries[0]
 assert.ok(refresh.parents.some(parent=>parent.type===1&&parent.tag==='PageToolbar'))
 for(const [key,value] of [['errors','resourceStatusErrors'],['pending','resourceStatusPending'],['labels','resourceLabels']]){
  assert.ok(refresh.node.props.some(prop=>prop.type===7&&prop.name==='bind'&&prop.arg?.content===key&&prop.exp?.content===value),`刷新菜单保留真实 ${key}`)
 }
 assert.ok(refresh.node.props.some(prop=>prop.type===7&&prop.name==='on'&&prop.arg?.content==='retry'&&prop.exp?.content==='retryResourceReads'),'重试仍按准确资源范围执行')
 assert.equal(ownerEntries.length,1)
 const ownerEntry=ownerEntries[0]
 assert.ok(ownerEntry.node.props.some(prop=>prop.type===7&&prop.name==='if'&&prop.exp?.content==='applicationOwnerEditing'))
 assert.ok(ownerEntry.parents.some(parent=>parent.type===1&&parent.tag==='a-drawer'))
 assert.ok(ownerEntry.parents.some(parent=>parent.type===1&&parent.tag==='header'))
 for(const file of ['BuildPlanWorkspace','ReleasePlanWorkspace']){
  const workspace=readFileSync(new URL(`../src/components/${file}.vue`,import.meta.url),'utf8')
  assert.match(workspace,/<PageToolbar>\s*<slot name="toolbar-status"\s*\/>/)
 }
})
