import type { PipelineExecutionGraph, PipelineStageTiming, WorkflowNodeType } from '@/types/pipeline'

// 触发在快照中单独存放，计入任务总数，但不改变配置的阶段数。
export function pipelineTaskCount(flow: Pick<PipelineExecutionGraph, 'source' | 'stages'>) {
  return (flow.stages || []).reduce((total, stage) => total + stage.tasks.length, flow.source?.id ? 1 : 0)
}

// 按首次出现的顺序汇总配置中的任务，同名并行任务也分别计数。
export function pipelineTaskGroups(flow: Pick<PipelineExecutionGraph, 'source' | 'stages'>) {
  const groups = new Map<WorkflowNodeType, string[]>()
  if (flow.source?.id) groups.set('trigger', [flow.source.name])
  for (const stage of flow.stages || []) {
    for (const task of stage.tasks) {
      const names = groups.get(task.type)
      if (names) names.push(task.name)
      else groups.set(task.type, [task.name])
    }
  }
  return Array.from(groups, ([type, names]) => ({ type, names }))
}

export function pipelineTriggerKey(trigger?: string) {
  switch (trigger) {
    case 'manual': return 'pipelineRunGraph.origin.manual'
    case 'retry': return 'pipelineRunGraph.origin.retry'
    case 'release_plan': return 'pipelineRunGraph.origin.releasePlan'
    case 'tag': case 'poll_tag': case 'tag_push': return 'pipelineRunGraph.origin.tag'
    case 'push': case 'poll_push': case 'branch_push': return 'pipelineRunGraph.origin.push'
    case 'pr': case 'poll_pr': case 'pull_request': return 'pipelineRunGraph.origin.pr'
    case 'webhook': return 'pipelineRunGraph.origin.webhook'
    default: return 'pipelineRunGraph.origin.other'
  }
}

export interface PipelineRunProgressRecord {
  id: string
  status: string
  stage?: string
  current_node_id?: string
  execution_graph?: PipelineExecutionGraph
  timing?: PipelineStageTiming
}

// 只有运行仍停留在触发节点时，整条流水线的状态才属于触发任务。
export function pipelineTriggerProgress(run: PipelineRunProgressRecord) {
  const atSource = run.current_node_id
    ? run.current_node_id === run.execution_graph?.source?.id
    : run.stage === 'trigger'
  return atSource ? pipelineRunProgress(run) : null
}

export function pipelineRunProgress(run: PipelineRunProgressRecord) {
  const stages = run.execution_graph?.stages || []
  const current = stages.find(stage => (stage.tasks || []).some(task => task.id === run.current_node_id))
  const failed = stages.find(stage => stage.timing?.state === 'failed')
  const active = stages.filter(stage => stage.timing?.running)
  const executed = stages.filter(stage => stage.timing && !['pending', 'not_executed', 'unavailable', 'skipped'].includes(stage.timing.state))
  const source = run.current_node_id && run.current_node_id === run.execution_graph?.source?.id ? run.execution_graph.source.name : ''
  const phase = ({ checkout: '拉取代码', build: '构建', deploy: '部署', register_domain: '注册域名', approval: '审核', manual: '人工放行' } as Record<string, string>)[run.stage || '']
  let label = '等待执行', state = 'pending', breathing = false
  if (run.status === 'succeeded') { label = '成功'; state = 'succeeded' }
  else if (run.status === 'failed') { label = '失败'; state = 'failed' }
  else if (run.status === 'canceled') { label = '已停止'; state = 'canceled' }
  else if (run.status === 'skipped') { label = '已跳过'; state = 'skipped' }
  else if (run.stage === 'stopping') { label = '停止中'; state = 'waiting' }
  else if (run.status === 'awaiting_approval') { label = '等待审核'; state = 'waiting' }
  else if (run.status === 'blocked' || run.stage === 'manual') { label = '等待放行'; state = 'waiting' }
  else if (run.status === 'running' && run.stage === 'workflow_waiting') { label = '等待前次运行'; state = 'waiting' }
  else if (run.status === 'running' && run.stage === 'queued') { label = '排队中'; state = 'waiting' }
  else if (run.status === 'running') { label = '运行中'; state = 'running'; breathing = true }

  const terminal = ['succeeded', 'failed', 'canceled', 'skipped'].includes(run.status)
  const stageName = (run.status === 'failed' ? failed?.name : '') ||
    (!terminal ? active.map(stage => stage.name).join('、') : '') || current?.name || source ||
    (terminal ? executed.at(-1)?.name : '') || phase || ''
  return { state, label, breathing, stageName }
}
