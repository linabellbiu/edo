import assert from 'node:assert/strict'
import {test} from 'node:test'
import {runListHarness,runFilterModule as filters} from './pipelineRunTestHarness.mjs'

const records=Array.from({length:225},(_,i)=>({id:`run-${i+1}`,row_id:i+1,application_id:'app',status:i%2?'succeeded':'failed'}))
test('运行筛选默认按ID倒序，日期按上海时区包含结束日，URL保留上下文',()=>{
  assert.deepEqual(filters.parsePipelineRunFilters({}),{status:'',from:'',to:'',order:'desc',page:1,pageSize:10,application:'',workflow:''})
  const range=filters.pipelineRunDateBounds(['2026-10-23','2026-10-24'])
  assert.deepEqual(range,{from:'2026-10-22T16:00:00.000Z',to:'2026-10-24T16:00:00.000Z'})
  assert.deepEqual(filters.pipelineRunDateRange(range),['2026-10-23','2026-10-24'])
  const query=filters.pipelineRunRouteQuery({view:'runs',project:'p',run:'old'}, {...filters.parsePipelineRunFilters({}),status:'failed',order:'asc',page:2,...range})
  assert.equal(query.project,'p');assert.equal(query.run,undefined);assert.equal(query.page,'2');assert.equal(query.order,'asc')
  assert.equal(filters.parsePipelineRunFilters({page:'NaN',page_size:'200',order:'drop'}).pageSize,10)
  assert.deepEqual(filters.pipelineRunDateBounds(['2026-02-30','2026-03-01']),{from:'',to:''})
})
test('流水线作用域按应用与流水线读取记录，筛选分页保留作用域，查看全部后清除',async()=>{
  const scoped=filters.parsePipelineRunFilters({application:'app-1',workflow:'flow-1'})
  assert.equal(scoped.application,'app-1');assert.equal(scoped.workflow,'flow-1')
  assert.deepEqual(filters.pipelineRunRequestParams(scoped),{application_id:'app-1',workflow_id:'flow-1',order:'desc',page:1,page_size:10})
  const invalid=filters.parsePipelineRunFilters({application:'../etc',workflow:'x'.repeat(80)})
  assert.equal(invalid.application,'');assert.equal(invalid.workflow,'')
  const kept=filters.pipelineRunRouteQuery({view:'runs',application:'app-1',workflow:'flow-1',project:'p'},{...scoped,status:'failed',page:2})
  assert.equal(kept.application,'app-1');assert.equal(kept.workflow,'flow-1');assert.equal(kept.project,'p');assert.equal(kept.status,'failed');assert.equal(kept.page,'2')
  const cleared=filters.pipelineRunRouteQuery({view:'runs',application:'app-1',workflow:'flow-1'},{...scoped,application:'',workflow:''})
  assert.equal(cleared.application,undefined);assert.equal(cleared.workflow,undefined);assert.equal(cleared.view,'runs')
})
test('作用域列表只请求该流水线的运行，查看全部记录回到项目范围',async()=>{
  const {state,route,requests}=runListHarness({records,query:{application:'app-1',workflow:'flow-1'}})
  await state.loadRunPage()
  const request=requests.find(item=>item.path==='/pipeline-runs')
  assert.equal(request.params.application_id,'app-1');assert.equal(request.params.workflow_id,'flow-1')
  assert.equal(state.runScopeActive.value,true);assert.equal(state.runScopeApplicationName.value,'所选应用');assert.equal(state.runScopeWorkflowName.value,'所选流水线')
  state.changeRunFilters({status:'failed'})
  assert.equal(route.query.application,'app-1');assert.equal(route.query.workflow,'flow-1');assert.equal(route.query.status,'failed')
  state.clearRunScope()
  assert.equal(route.query.application,undefined);assert.equal(route.query.workflow,undefined);assert.equal(route.query.view,'runs');assert.equal(route.query.page,undefined)
})
test('筛选和分页交给服务端，超过200条仍能准确翻页，刷新保留条件',async()=>{
  const {state,route,requests}=runListHarness({records,query:{status:'failed',order:'asc',page:'11'}})
  await state.loadRunPage()
  assert.equal(requests[0].params.status,'failed');assert.equal(requests[0].params.order,'asc')
  assert.equal(state.runTotal.value,113);assert.equal(state.runs.value[0].id,'run-201')
  assert.equal(state.runFilters.value.page,11)
  await state.refreshRunState();assert.equal(route.query.page,'11');assert.equal(state.runs.value[0].id,'run-201')
  state.changeRunFilters({status:'succeeded'});assert.equal(route.query.page,undefined);assert.equal(route.query.status,'succeeded')
})
test('运行记录优先使用网址条数，切换条数保留上一页查询，返回时不重复截取服务端结果',async()=>{
  const saved=[]
  const pagePreferences={readPageSize:()=>20,savePageSize:(...args)=>saved.push(args)}
  const {state,route,requests,history}=runListHarness({records,query:{page:'3'},pagePreferences})
  state.planExecutionSelectedProject.value='project'
  await state.loadRunPage()
  assert.equal(requests[0].params.page_size,20)
  assert.deepEqual(state.runListEntries.value.map(row=>row.id),records.slice(40,60).map(row=>row.id))
  assert.deepEqual(state.deliveryEventScope().pipeline_runs,records.slice(40,60).map(row=>row.id))
  await state.changeRunPage(4,20)
  await state.changeRunPage(1,10)
  assert.deepEqual(history.map(query=>[query.page,query.page_size]),[['3','20'],['4','20'],[undefined,'10']])
  assert.deepEqual(saved,[['reviewer','project','pipeline-runs',10]])
  await state.changeRunPage(5,10)
  await state.loadRunPage()
  assert.equal(requests[1].params.page_size,10)
  assert.equal(requests[1].params.page,5)
  assert.deepEqual(state.runListEntries.value.map(row=>row.id),records.slice(40,50).map(row=>row.id))
  assert.deepEqual(state.deliveryEventScope().pipeline_runs,records.slice(40,50).map(row=>row.id))
  assert.equal(saved.length,1)
  route.query=history[0]
  await state.loadRunPage()
  assert.equal(requests[2].params.page_size,20)
  assert.equal(requests[2].params.page,3)
})
test('准确打开筛选列表之外的历史运行，关闭后恢复原列表与分页',async()=>{
  const {state,route}=runListHarness({records,query:{status:'succeeded',page:'2',run:'run-225'}})
  await state.loadRunPage();await state.revealRequestedRun()
  assert.equal(state.detachedRun.value.id,'run-225');assert.equal(state.runDrawerEntry.value.id,'run-225')
  assert.equal(state.runs.value.some(row=>row.id==='run-225'),false)
  assert.equal(state.deliveryEventScope().pipeline_runs.length,11)
  assert.equal(state.deliveryEventScope().pipeline_runs.at(-1),'run-225')
  state.collapseAllRuns();assert.equal(route.query.run,undefined);assert.equal(route.query.status,'succeeded');assert.equal(route.query.page,'2')
  assert.equal(state.deliveryEventScope().pipeline_runs.length,10)
})
test('切换项目后丢弃原项目迟到的运行详情，即使地址栏仍是同一个运行',async()=>{
  let complete
  const {state,auth,requests}=runListHarness({query:{run:'run-1'},get:()=>new Promise(resolve=>{complete=resolve})})
  state.planExecutionSelectedProject.value='project'
  const reading=state.revealRequestedRun()
  assert.equal(requests[0].headers['X-EDO-Project-ID'],'project')
  state.planExecutionSelectedProject.value='other'
  auth.user.project_id='other'
  complete({data:{pipeline_run:{id:'run-1',project_id:'project'}}})
  await reading
  assert.equal(state.detachedRun.value,null)
  assert.equal(state.runDrawerOpen.value,false)
})
test('快速切换筛选时忽略迟到响应，错误保留可重试提示',async()=>{
  const pending=[]
  const {state,route}=runListHarness({get:()=>new Promise((resolve,reject)=>pending.push({resolve,reject}))})
  const first=state.loadRunPage();route.query.status='failed';const second=state.loadRunPage()
  pending[1].resolve({data:{pipeline_runs:[records[0]],total:1}});await second
  pending[0].resolve({data:{pipeline_runs:[records[1]],total:100}});await first
  assert.equal(state.runs.value[0].status,'failed');assert.equal(state.runTotal.value,1)
  const third=state.loadRunPage();pending[2].reject(new Error('查询失败，请重试'));await third
  assert.equal(state.runListError.value,'查询失败，请重试');assert.equal(state.runListLoading.value,false)
})
test('同次发布跨页的运行由独立请求完整载入，筛选不截断详情',async()=>{
  const groupRuns=records.slice(0,12).map(row=>({...row,release_plan_id:'plan',release_plan_execution_id:'batch'}))
  const {state,requests}=runListHarness({get:async(_path,{params})=>({data:params.release_plan_execution_id?{pipeline_runs:groupRuns,total:12}:{pipeline_runs:groupRuns.slice(0,10),total:12}})})
  await state.loadRunPage();const group=state.runListEntries.value[0]
  state.runDrawerEntryID.value=group.id;await state.loadExecutionGroup(group)
  assert.equal(state.runDrawerEntry.value.runs.length,12)
  assert.deepEqual(state.deliveryEventScope().pipeline_runs,groupRuns.map(item=>item.id))
  assert.equal(requests[1].params.release_plan_execution_id,'batch');assert.equal(requests[1].params.status,undefined)
})
