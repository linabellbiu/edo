<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Tooltip } from 'ant-design-vue'
import { Check, ChevronRight, CircleDot, Clock3, GitBranch, Globe2, Hand, Package, Rocket, Server, ShieldCheck, TerminalSquare, X } from 'lucide-vue-next'

import type { PipelineExecutionGraph, PipelineExecutionStage, PipelineRunGraphNode, WorkflowNodeType } from '@/types/pipeline'
import PipelineStageDurations from './PipelineStageDurations.vue'
import SessionPopoutLink from './SessionPopoutLink.vue'

const props = defineProps<{
  runId?: string
  graph?: PipelineExecutionGraph
  currentNodeId?: string
  status: string
  stage?: string
  tasks?: Array<{node_id:string;status:string;stage:string;message:string}>
  compact?: boolean
}>()
const emit = defineEmits<{'task-logs': [node: PipelineRunGraphNode]}>()
const { t } = useI18n()
const viewport = ref<HTMLDivElement | null>(null)

const nodeMeta = computed<Record<WorkflowNodeType, { label: string; color: string; icon: typeof GitBranch }>>(() => ({
  trigger: { label: t('pipelineRunGraph.node.trigger'), color: '#5475f7', icon: GitBranch },
  build: { label: t('pipelineRunGraph.node.build'), color: '#4f72f2', icon: Package },
  shell: { label: t('pipelineRunGraph.node.shell'), color: '#3985c6', icon: TerminalSquare },
  manual: { label: t('pipelineRunGraph.node.manual'), color: '#9b62d0', icon: Hand },
  approval: { label: t('pipelineRunGraph.node.approval'), color: '#de962e', icon: ShieldCheck },
  deploy: { label: t('pipelineRunGraph.node.deploy'), color: '#27a875', icon: Rocket },
  register_domain: { label: t('pipelineRunGraph.node.register_domain'), color: '#27a875', icon: Globe2 },
}))

const currentState = computed(() => {
	if (props.stage === 'stopping') return { key: 'waiting', label: t('pipelineStop.stopping'), icon: Clock3 }
  if (props.status === 'succeeded') return { key: 'succeeded', label: t('pipelineRunGraph.state.succeeded'), icon: Check }
  if (props.status === 'failed') return { key: 'failed', label: t('pipelineRunGraph.state.failed'), icon: X }
  if (props.status === 'skipped') return { key: 'canceled', label: t('pipelineRunGraph.state.skipped'), icon: Check }
  if (props.status === 'canceled') return { key: 'canceled', label: t('pipelineStop.stopped'), icon: X }
  if (props.status === 'blocked') return { key: 'waiting', label: t('pipelineRunGraph.state.blocked'), icon: Clock3 }
  if (props.status === 'awaiting_approval') return { key: 'waiting', label: t('pipelineRunGraph.state.awaitingApproval'), icon: Clock3 }
  if (props.stage === 'manual') return { key: 'waiting', label: t('pipelineRunGraph.state.awaitingManual'), icon: Clock3 }
  if (props.status === 'ready' && props.stage === 'deploy_succeeded') return { key: 'succeeded', label: t('pipelineRunGraph.state.nodeSucceeded'), icon: Check }
  if (props.status === 'running' && props.stage === 'workflow_waiting') return { key: 'waiting', label: t('pipelineRunGraph.state.workflowWaiting'), icon: Clock3 }
  if (props.status === 'running' && props.stage === 'queued') return { key: 'waiting', label: t('pipelineRunGraph.state.queued'), icon: Clock3 }
  if (props.status === 'running') return { key: 'running', label: t('pipelineRunGraph.state.running'), icon: CircleDot }
  if (props.status === 'detected') return { key: 'pending', label: t('pipelineRunGraph.state.detected'), icon: CircleDot }
  if (props.status === 'ready') return { key: 'pending', label: t('pipelineRunGraph.state.ready'), icon: Clock3 }
  return { key: 'pending', label: t('pipelineRunGraph.state.pending'), icon: Clock3 }
})

const nodes = computed(() => {
  const result: PipelineRunGraphNode[] = []
  if (props.graph?.source?.id) result.push(props.graph.source)
  for (const stage of props.graph?.stages || []) result.push(...(stage.tasks || []))
  return result
})
const executionCount = computed(() => nodes.value.length)

function nodeState(node:PipelineRunGraphNode){
 const task=props.tasks?.find(item=>item.node_id===node.id)
 if(!task)return node.id===props.currentNodeId?currentState.value:null
 if(task.status==='triggered')return {key:'succeeded',label:t('pipelineRunGraph.triggered'),icon:Check}
 if(node.type==='trigger' && (task.status==='waiting'||task.status==='pending'))return currentState.value
 const meta:Record<string,{key:string;label:string;icon:typeof Check}>={succeeded:{key:'succeeded',label:'成功',icon:Check},failed:{key:'failed',label:'失败',icon:X},canceled:{key:'canceled',label:'已停止',icon:X},skipped:{key:'canceled',label:'已跳过',icon:Check},running:{key:task.stage==='queued'?'waiting':'running',label:task.stage==='queued'?'排队中':'执行中',icon:CircleDot},awaiting_approval:{key:'waiting',label:'等待审核',icon:Clock3},blocked:{key:'waiting',label:'等待放行',icon:Clock3}}
 return meta[task.status]||null
}
function stageBatches(stage:PipelineExecutionStage){
 if(!stage.batches?.length)return stage.tasks.map(node=>[node])
 return stage.batches.map(ids=>ids.flatMap(id=>{const node=stage.tasks.find(node=>node.id===id);return node?[node]:[]}))
}
function nodeClasses(node:PipelineRunGraphNode){const state=nodeState(node);return [{current:!!state},state?.key||'idle']}
function nodeDisplayName(node: PipelineRunGraphNode) {
  return node.execution_task_name || node.name
}
function nodeDescription(node: PipelineRunGraphNode) {
  if (node.type === 'trigger') return t('pipelineRunGraph.node.trigger')
  return node.execution_host_name
    ? `${nodeDisplayName(node)}（执行主机：${node.execution_host_name}）`
    : node.name
}
function openTaskLogs(node: PipelineRunGraphNode) {
  emit('task-logs', { ...node, name: nodeDescription(node) })
}

watch(() => [props.currentNodeId, nodes.value.length], async () => {
  await nextTick()
  const container = viewport.value
  const current = container?.querySelector<HTMLElement>('.run-node[aria-current="step"]') ?? container?.querySelector<HTMLElement>('.run-node.current')
  if (!container || !current) return
  const containerRect = container.getBoundingClientRect()
  const currentRect = current.getBoundingClientRect()
  const left = Math.max(0, container.scrollLeft + currentRect.left - containerRect.left - (container.clientWidth - currentRect.width) / 2)
  container.scrollTo({ left, behavior: window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' })
}, { immediate: true, flush: 'post' })
</script>

<template>
  <section class="run-graph" :class="{'is-compact':compact}" :aria-label="t('pipelineRunGraph.ariaLabel')">
    <header>
      <div>
        <strong>{{ t('pipelineRunGraph.title') }}</strong>
        <span v-if="nodes.length">{{ t('pipelineRunGraph.nodeCount', { count: executionCount }) }}</span>
      </div>
      <span v-if="nodes.length" class="current-summary" :class="currentState.key">
        <i v-if="currentState.key === 'running'" class="summary-breathing-light" aria-hidden="true" />
        <component v-else :is="currentState.icon" :size="14" />{{ currentState.label }}
      </span>
    </header>
    <div v-if="nodes.length" ref="viewport" class="topology-viewport">
      <div class="topology-flow">
        <div v-if="graph?.source?.id" class="task-log-entry">
         <button
          type="button"
          class="run-node source task-log-button"
          :class="nodeClasses(graph.source)"
          :style="{ '--node-color': nodeMeta[graph.source.type]?.color || '#718096' }"
          :aria-current="graph.source.id === currentNodeId ? 'step' : undefined"
          :aria-label="t('pipelineRunGraph.triggerDetails.log')"
          :title="t('pipelineRunGraph.triggerDetails.log')"
          @click="openTaskLogs(graph.source)"
        >
          <span class="node-icon"><component :is="nodeMeta[graph.source.type]?.icon || CircleDot" :size="17" /></span>
          <span class="node-copy"><small>{{ nodeMeta[graph.source.type]?.label }}</small><strong>{{ graph.source.name }}</strong></span>
          <span v-if="nodeState(graph.source)" class="node-state" :title="nodeState(graph.source)?.label">
            <i v-if="nodeState(graph.source)?.key === 'running'" class="node-breathing-light" aria-hidden="true" />
            <component v-else :is="nodeState(graph.source)?.icon" :size="13" />
          </span>
         </button>
         <SessionPopoutLink v-if="runId" kind="pipeline-log" :run-i-d="runId" :node-i-d="graph.source.id" :title="`任务日志：${nodeDescription(graph.source)}`" />
        </div>
        <ChevronRight v-if="graph?.stages?.length" class="stage-arrow" :size="20" />
        <template v-for="(pipelineStage, stageIndex) in graph?.stages || []" :key="pipelineStage.id">
          <section class="run-stage">
            <header><div><strong>{{ pipelineStage.name }}</strong><PipelineStageDurations :stages="[pipelineStage]" :show-name="false"/></div><small>阶段 {{ stageIndex + 1 }}</small></header>
            <div class="run-task-chain">
              <template v-for="(batch, batchIndex) in stageBatches(pipelineStage)" :key="batchIndex">
                <ChevronRight v-if="batchIndex" class="task-arrow" :size="17" />
                <div class="run-batch"><small v-if="batch.length>1" class="parallel-label">并行执行</small>
                <template v-for="node in batch" :key="node.id">
                <div class="task-log-entry">
                <Tooltip :title="nodeDescription(node)" :trigger="['hover', 'focus']">
                <button
                  type="button"
                  class="run-node task-log-button"
                  :aria-label="`查看任务日志：${nodeDescription(node)}`"
                  @click="openTaskLogs(node)"
                  :class="nodeClasses(node)"
                  :style="{ '--node-color': nodeMeta[node.type]?.color || '#718096' }"
                  :aria-current="node.id === currentNodeId ? 'step' : undefined"
                >
                  <span class="node-icon"><component :is="nodeMeta[node.type]?.icon || CircleDot" :size="17" /></span>
                  <span class="node-copy">
                    <small>{{ nodeMeta[node.type]?.label }}<template v-if="node.environment">，环境：{{ node.environment }}</template></small>
                    <strong :class="{ 'frozen-name': !node.execution_task_name }">{{ nodeDisplayName(node) }}</strong>
                    <span v-if="node.execution_host_name" class="edo-tag execution-host"><Server :size="12" aria-hidden="true"/><span>{{ node.execution_host_name }}</span></span>
                  </span>
                  <span v-if="nodeState(node)" class="node-state" :title="nodeState(node)?.label">
                    <i v-if="nodeState(node)?.key === 'running'" class="node-breathing-light" aria-hidden="true" />
                    <component v-else :is="nodeState(node)?.icon" :size="13" />
                  </span>
                </button>
                </Tooltip>
                <SessionPopoutLink v-if="runId" kind="pipeline-log" :run-i-d="runId" :node-i-d="node.id" :title="`任务日志：${nodeDescription(node)}`" />
                </div>
                </template></div>
              </template>
            </div>
          </section>
          <ChevronRight v-if="stageIndex < (graph?.stages?.length || 0) - 1" class="stage-arrow" :size="20" />
        </template>
      </div>
    </div>
    <div v-else class="graph-empty"><CircleDot :size="20" /><span>{{ t('pipelineRunGraph.empty') }}</span></div>
  </section>
</template>

<style scoped>
.task-log-entry{display:flex;align-items:center;gap:5px}
.run-graph{overflow:hidden;border:1px solid var(--edo-border);border-radius:13px;background:color-mix(in srgb,var(--edo-surface-soft) 78%,var(--edo-surface))}
.run-graph>header{display:flex;min-height:52px;align-items:center;justify-content:space-between;gap:14px;padding:9px 14px;border-bottom:1px solid color-mix(in srgb,var(--edo-border) 78%,transparent);background:color-mix(in srgb,var(--edo-surface) 82%,transparent)}
.run-graph>header strong,.run-graph>header span{display:block}.run-graph>header strong{font-size:13px}.run-graph>header>div span{margin-top:1px;color:var(--edo-muted);font-size:11px}
.current-summary{display:flex!important;align-items:center;gap:6px;padding:5px 9px;border-radius:999px;color:var(--edo-muted);background:var(--edo-surface-soft);font-size:12px;font-weight:600;white-space:nowrap}.current-summary.running{color:var(--edo-primary);background:var(--edo-primary-soft)}.summary-breathing-light{width:8px;height:8px;flex:0 0 8px;border-radius:50%;background:currentColor;animation:state-light-breathe 1.9s ease-in-out infinite}.current-summary.waiting{color:#b97813;background:color-mix(in srgb,#e7a33b 14%,var(--edo-surface))}.current-summary.succeeded{color:#188e59;background:color-mix(in srgb,#28b66e 13%,var(--edo-surface))}.current-summary.failed{color:#d94b58;background:color-mix(in srgb,#ed5965 12%,var(--edo-surface))}.current-summary.canceled{color:var(--edo-muted);background:var(--edo-surface-soft)}
.topology-viewport{overflow-x:auto;padding:18px;background-image:radial-gradient(circle,color-mix(in srgb,var(--edo-muted) 13%,transparent) 1px,transparent 1.2px);background-size:18px 18px;scrollbar-width:thin}.topology-flow{display:flex;width:max-content;min-width:100%;align-items:center}.stage-arrow,.task-arrow{flex:0 0 auto;color:color-mix(in srgb,var(--edo-muted) 58%,var(--edo-border))}.stage-arrow{margin:0 10px}.task-arrow{margin:0 6px}
.run-stage{padding:10px 12px 13px;border:1px solid var(--edo-border);border-radius:10px;background:color-mix(in srgb,var(--edo-surface) 92%,transparent)}.run-stage>header{display:flex;align-items:center;justify-content:space-between;gap:18px;margin-bottom:9px}.run-stage>header strong{font-size:11px}.run-stage>header small{color:var(--edo-muted);font-size:9px}.run-task-chain{display:flex;align-items:center}.run-batch{display:grid;gap:8px}.parallel-label{font-size:12px;color:var(--edo-muted)}
.run-node{--state-color:var(--edo-primary);display:grid;width:194px;height:68px;align-items:center;grid-template-columns:36px minmax(0,1fr) 20px;gap:9px;padding:9px 10px;border:1px solid color-mix(in srgb,var(--edo-border) 90%,transparent);border-radius:10px;color:var(--edo-text);background:var(--edo-surface);box-shadow:0 1px 2px rgb(28 36 55 / 4%),0 6px 17px rgb(28 36 55 / 6%)}.run-node.source{width:184px}.node-icon{display:grid;width:36px;height:36px;place-items:center;border:1px solid color-mix(in srgb,var(--node-color) 13%,transparent);border-radius:9px;color:var(--node-color);background:color-mix(in srgb,var(--node-color) 12%,var(--edo-surface))}.node-copy{min-width:0}.node-copy small,.node-copy strong{display:block;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.node-copy small{color:var(--edo-muted);font-size:10px}.node-copy strong{margin-top:3px;font-size:12.5px}.node-state{display:grid;width:20px;height:20px;place-items:center;border:1px solid color-mix(in srgb,var(--state-color) 16%,transparent);border-radius:50%;color:var(--state-color);background:color-mix(in srgb,var(--state-color) 12%,var(--edo-surface))}.node-breathing-light{width:7px;height:7px;border-radius:50%;background:currentColor;animation:state-light-breathe 1.9s ease-in-out infinite}
.run-node.current{border-color:color-mix(in srgb,var(--state-color) 84%,var(--edo-border));box-shadow:0 0 0 3px color-mix(in srgb,var(--state-color) 7%,transparent),0 10px 24px rgb(30 45 75 / 11%)}.run-node.current.running{--state-color:#4f7df3;animation:running-border-breathe 2.2s ease-in-out infinite;will-change:border-color,box-shadow}.run-node.current.waiting{--state-color:#d99a2b}.run-node.current.succeeded{--state-color:#28aa70}.run-node.current.failed{--state-color:#e65361}.run-node.current.canceled,.run-node.current.pending{--state-color:#8e96a3}
.task-log-button{font:inherit;text-align:left;cursor:pointer}.task-log-button:hover{background:var(--edo-primary-soft)}.task-log-button:focus-visible{outline:2px solid var(--edo-primary);outline-offset:4px}
.task-log-button{height:auto;min-height:78px}.node-copy .frozen-name{white-space:normal;overflow-wrap:anywhere;line-height:1.5}.execution-host{margin-top:3px}
.graph-empty{display:flex;min-height:128px;align-items:center;justify-content:center;gap:8px;color:var(--edo-muted);font-size:12px}
.is-compact>header{min-height:42px;padding:6px 10px}.is-compact .topology-viewport{padding:10px}.is-compact .run-stage{padding:7px 8px 9px}.is-compact .run-stage>header{margin-bottom:6px}
.is-compact .run-node{width:172px;height:56px;grid-template-columns:28px minmax(0,1fr) 18px;gap:7px;padding:7px 8px;border-radius:8px}.is-compact .run-node.source{width:162px}.is-compact .node-icon{width:28px;height:28px;border-radius:7px}.is-compact .node-copy strong{font-size:12px}.is-compact .stage-arrow{margin:0 6px}.is-compact .graph-empty{min-height:90px}
.is-compact .task-log-button{width:210px;height:auto;min-height:70px}
@keyframes state-light-breathe{0%,100%{opacity:.58;transform:scale(.78);box-shadow:0 0 0 2px color-mix(in srgb,currentColor 9%,transparent)}50%{opacity:1;transform:scale(1);box-shadow:0 0 0 5px color-mix(in srgb,currentColor 15%,transparent),0 0 11px color-mix(in srgb,currentColor 36%,transparent)}}
@keyframes running-border-breathe{0%,100%{border-color:color-mix(in srgb,var(--state-color) 58%,var(--edo-border));box-shadow:0 0 0 2px color-mix(in srgb,var(--state-color) 4%,transparent),0 8px 20px rgb(30 45 75 / 8%)}50%{border-color:var(--state-color);box-shadow:0 0 0 4px color-mix(in srgb,var(--state-color) 14%,transparent),0 0 20px color-mix(in srgb,var(--state-color) 13%,transparent),0 11px 26px rgb(30 45 75 / 12%)}}
@media(max-width:640px){.run-graph>header{align-items:flex-start;flex-direction:column}.current-summary{align-self:flex-start}.topology-viewport{padding:12px}}
@media(prefers-reduced-motion:reduce){.run-node.current.running,.summary-breathing-light,.node-breathing-light{animation:none}.run-node.current.running{border-color:var(--state-color);box-shadow:0 0 0 3px color-mix(in srgb,var(--state-color) 10%,transparent),0 10px 24px rgb(30 45 75 / 11%)}}
</style>
