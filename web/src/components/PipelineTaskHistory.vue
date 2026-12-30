<script setup lang="ts">
import PaginatedRows from '@/components/PaginatedRows.vue'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { GitBranch } from 'lucide-vue-next'
import client from '@/api/client'
import { apiErrorMessage } from '@/api/resources'
import { pipelineTriggerProgress, pipelineTriggerKey } from '@/utils/pipelineRunProgress'
import PipelineRunGraph from './PipelineRunGraph.vue'
import PipelineTriggerInfo from './PipelineTriggerInfo.vue'
import SessionPopoutLink from './SessionPopoutLink.vue'
import type { PipelineExecutionGraph, PipelineRunGraphNode, PipelineTriggerInfo as TriggerInfo } from '@/types/pipeline'
const props=defineProps<{runId:string;updatedAt?:string;graph?:PipelineExecutionGraph;currentNodeId?:string;status:string;stage?:string;triggerRun?: TriggerInfo & {id:string}}>()
const { t } = useI18n()
const emit=defineEmits<{'task-logs':[node:Pick<PipelineRunGraphNode,'id'|'name'>]}>()
interface Task {id:string;node_id:string;name:string;status:string;stage:string;message:string;started_at?:string;finished_at?:string}
interface Finding {file:string;line:number;rule:string;severity:string;message:string}
interface Report {id:string;node_id:string;name:string;kind:string;status:string;summary:string;findings:string}
const deliveries=ref<Array<{id:string;status:string;state:string;attempts:number;message:string}>>([])
const tasks=ref<Task[]>([]),reports=ref<Report[]>([])
// 触发始终是首个任务，已有节点记录时复用该记录和原日志身份。
const triggerInfo = computed(() => props.triggerRun?.id === props.runId ? props.triggerRun : undefined)
const taskRows = computed(() => {
 const source = props.graph?.source
 if (!source?.id || source.type !== 'trigger') return tasks.value
 const recorded = tasks.value.find(task => task.node_id === source.id)
 if (recorded) return [recorded, ...tasks.value.filter(task => task.node_id !== source.id)]
 const progress = pipelineTriggerProgress({ id: props.runId, status: props.status, stage: props.stage, current_node_id: props.currentNodeId, execution_graph: props.graph })
 return [{
  id: `trigger:${source.id}`, node_id: source.id, isTrigger: true, name: t('pipelineRunGraph.node.trigger'),
  status: progress?.state ?? 'triggered', statusLabel: progress?.label ?? t('pipelineRunGraph.triggered'),
  stage: source.name || '—', message: triggerInfo.value ? t(pipelineTriggerKey(triggerInfo.value.trigger)) : '—',
 }, ...tasks.value]
})
type Section='tasks'|'reports'|'deliveries'
const sectionLabels:Record<Section,string>={tasks:'任务状态',reports:'检查报告',deliveries:'检查结果回传'}
const errors=ref<Partial<Record<Section,string>>>({}),loading=ref<Partial<Record<Section,boolean>>>({})
const pending=new Map<Section,{runID:string;controller:AbortController;promise:Promise<void>;again:boolean}>()
let disposed=false
function cancel(){for(const request of pending.values())request.controller.abort();pending.clear();loading.value={}}
function loadSection(section:Section):Promise<void>{
 const runID=props.runId,previous=pending.get(section)
 if(previous?.runID===runID){previous.again=true;return previous.promise}
 previous?.controller.abort()
 const controller=new AbortController(),path={tasks:'tasks',reports:'check-reports',deliveries:'check-deliveries'}[section]
 const current=()=>!disposed&&!controller.signal.aborted&&props.runId===runID&&pending.get(section)?.controller===controller
 loading.value[section]=true;delete errors.value[section]
 const promise=(async()=>{
  try{
   const {data}=await client.get<{tasks?:Task[];reports?:Report[];deliveries?:typeof deliveries.value}>(`/pipeline-runs/${encodeURIComponent(runID)}/${path}`,{signal:controller.signal})
   if(!current())return
   if(section==='tasks')tasks.value=data.tasks||[]
   else if(section==='reports')reports.value=data.reports||[]
   else deliveries.value=data.deliveries||[]
  }catch(cause){if(current())errors.value[section]=apiErrorMessage(cause)}
  finally{const request=pending.get(section);if(request?.controller===controller){const again=current()&&request.again;pending.delete(section);delete loading.value[section];if(again)void loadSection(section)}}
 })()
 pending.set(section,{runID,controller,promise,again:false})
 return promise
}
function load(){return Promise.all((['tasks','reports','deliveries'] as Section[]).map(loadSection))}
watch(()=>[props.runId,props.updatedAt,props.status],(value,previous)=>{
 if(!previous||value[0]!==previous[0]){cancel();tasks.value=[];reports.value=[];deliveries.value=[];errors.value={}}
 void load()
},{immediate:true})
onBeforeUnmount(()=>{disposed=true;cancel()})
function findings(report:Report):Finding[]{try{return JSON.parse(report.findings)}catch{return []}}
function summary(report:Report){
 try{
  const v=JSON.parse(report.summary)
  return [
   ...(typeof v.tests==='number'?[{label:`${v.tests} 个用例`},{label:`${v.failed||0} 个失败`,tone:v.failed?'danger':undefined}]:[]),
   ...(typeof v.coverage==='number'?[{label:`覆盖率 ${v.coverage.toFixed(2)}%`}]:[]),
   {label:`${v.issues||0} 个问题`,tone:v.issues?'warning':undefined},
  ]
 }catch{return [{label:'报告无法读取',tone:'warning'}]}
}
function label(status:string){return ({running:'执行中',succeeded:'成功',failed:'失败',skipped:'已跳过',canceled:'已停止',blocked:'等待放行',awaiting_approval:'等待审核',passed:'通过',invalid:'报告无效'} as Record<string,string>)[status]||status}
function stageLabel(stage:string){return ({queued:'排队中',checkout:'准备代码',shell:'执行脚本',build:'构建',deploy:'部署',register_domain:'注册域名',database_migration:'数据库变更',completed:'完成',failed:'失败',canceled:'已停止',manual:'等待放行',approval:'等待审核',retrying:'等待重试'} as Record<string,string>)[stage]||'—'}
function color(status:string){return ({triggered:'green',succeeded:'green',passed:'green',failed:'red',invalid:'red',running:'blue',waiting:'gold',awaiting_approval:'gold',blocked:'gold'} as Record<string,string>)[status]||'default'}
</script>
<template>
 <div class="task-history">
  <PipelineRunGraph compact :run-id="runId" :graph="graph" :current-node-id="currentNodeId" :status="status" :stage="stage" :tasks="taskRows" @task-logs="emit('task-logs',$event)"/>
  <a-alert v-for="(error,section) in errors" :key="section" type="error" show-icon :message="`${sectionLabels[section]}：${error}`"><template #action><a-button size="small" :loading="loading[section]" @click="loadSection(section)">重试</a-button></template></a-alert>
  <span v-if="loading.tasks" class="task-history-loading" role="status">{{tasks.length?'正在更新任务状态…':'正在读取任务状态…'}}</span>
  <a-table v-if="taskRows.length" size="small" bordered :data-source="taskRows" :pagination="false" row-key="id" :columns="[{title:'任务',dataIndex:'name'},{title:'状态',key:'status'},{title:'当前阶段',key:'stage'},{title:'说明',dataIndex:'message'}]">
   <template #bodyCell="{column,record}">
    <template v-if="column.dataIndex==='name'">
     <span class="edo-meta task-actions">
      <button type="button" class="task-log-link" :aria-label="record.node_id===graph?.source.id?t('pipelineRunGraph.triggerDetails.log'):`查看任务日志：${record.name}`" @click="emit('task-logs',{id:record.node_id,name:record.name})">
       <GitBranch v-if="record.node_id===graph?.source.id" :size="14" aria-hidden="true"/>{{record.name}}
      </button>
      <SessionPopoutLink kind="pipeline-log" :run-i-d="runId" :node-i-d="record.node_id" :title="`任务日志：${record.name}`" />
     </span>
    </template>
    <template v-else-if="column.dataIndex==='message' && record.node_id===graph?.source.id && triggerInfo">
     <PipelineTriggerInfo :record="triggerInfo"/>
     <span v-if="!record.isTrigger && record.message">{{record.message}}</span>
    </template>
    <a-tag v-else-if="column.key==='status'" :color="color(record.status)">{{record.statusLabel ?? (record.status==='running'&&record.stage==='queued'?'排队中':label(record.status))}}</a-tag>
    <template v-else-if="column.key==='stage'">{{record.isTrigger ? record.stage : stageLabel(record.stage)}}</template>
   </template>
  </a-table>
  <a-alert v-for="delivery in deliveries.filter(v=>v.status!=='obsolete')" :key="delivery.id" :type="delivery.status==='delivered'?'success':delivery.status==='failed'?'warning':'info'" show-icon :message="`仓库检查结果：${delivery.message}（已尝试 ${delivery.attempts} 次）`"/>
  <span v-if="loading.reports&&!reports.length" class="task-history-loading" role="status">正在读取检查报告…</span>
  <a-collapse v-if="reports.length">
   <a-collapse-panel v-for="report in reports" :key="report.id">
    <template #header>
      <span class="edo-meta">
        <a-tag :color="color(report.status)">{{label(report.status)}}</a-tag>
        <span class="edo-tag">{{report.kind}}</span>
        {{report.name}}
        <span v-for="metric in summary(report)" :key="metric.label" class="edo-tag" :data-tone="metric.tone">{{metric.label}}</span>
      </span>
    </template>
    <PaginatedRows v-slot="{ rows }" :rows="findings(report)" preference-key="report-findings">
     <a-list size="small" :data-source="rows" :pagination="false">
     <template #renderItem="{item}"><a-list-item><div><a-tag>{{item.severity}}</a-tag><strong>{{item.file}}{{item.line?`:${item.line}`:''}}</strong><code> {{item.rule}}</code><p class="finding-message">{{item.message}}</p></div></a-list-item></template>
     </a-list>
    </PaginatedRows>
   </a-collapse-panel>
  </a-collapse>
 </div>
</template>
<style scoped>
.task-history :deep(.ant-table-thead th){white-space:nowrap}
.task-history{min-width:0;container-type:inline-size}
@container (max-width:560px) {
 .task-history :deep(.ant-table-thead){position:absolute;width:1px;height:1px;overflow:hidden;clip-path:inset(50%)}
 .task-history :deep(.ant-table-content table),.task-history :deep(.ant-table-tbody){display:block}
 .task-history :deep(.ant-table-tbody>tr.ant-table-row){
  display:grid;grid-template-columns:minmax(0,1fr) 5em 25%;align-items:center;
  gap:5px 8px;padding:10px 12px;border-inline-end:1px solid var(--edo-border);border-bottom:1px solid var(--edo-border)
 }
 .task-history :deep(.ant-table-tbody>tr.ant-table-row>td.ant-table-cell){padding:0;border:0!important;min-width:0;overflow-wrap:anywhere}
 .task-history :deep(.ant-table-row>td:nth-child(2)){text-align:center}
 .task-history :deep(.ant-table-row .ant-tag){margin-inline-end:0}
 .task-history :deep(.ant-table-row>td:nth-child(3)){text-align:end;color:var(--edo-muted)}
 .task-history :deep(.ant-table-row>td:last-child){grid-column:1 / -1}
 .task-actions{max-width:100%}
}
.task-actions,.task-log-link{display:inline-flex;flex-wrap:nowrap;align-items:center;gap:5px}
.task-log-link svg{flex:none}
.task-log-link{overflow-wrap:anywhere}
.task-log-link{padding:2px 0;border:0;background:none;color:var(--edo-primary);font:inherit;text-align:left;cursor:pointer}.task-log-link:hover{text-decoration:underline}.task-log-link:focus-visible{outline:2px solid var(--edo-primary);outline-offset:2px}.task-history-loading{color:var(--edo-muted);font-size:12px}.task-history{display:grid;gap:16px}.finding-message{white-space:pre-wrap;overflow-wrap:anywhere;margin:8px 0 0}.task-history :deep(.ant-table-wrapper){overflow:auto}</style>
