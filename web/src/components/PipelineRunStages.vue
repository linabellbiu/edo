<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { Check, Clock3, Minus, X } from 'lucide-vue-next'
import { vCopyFullText } from '@/directives/copyFullText'
import type { PipelineExecutionStage } from '@/types/pipeline'
import { pipelineTriggerKey, pipelineTriggerProgress, type PipelineRunProgressRecord } from '@/utils/pipelineRunProgress'
import { stageStateLabel } from '@/utils/pipelineStageTiming'
import PipelineStageDurations from './PipelineStageDurations.vue'

const props = defineProps<{ run: PipelineRunProgressRecord & { trigger?: string }; compact?: boolean }>()
const { t, locale } = useI18n()
interface Step {
  key: string
  name: string
  state: string
  label: string
  live: boolean
  stage?: PipelineExecutionStage
  caption?: string
}
function linkState(target: Step) {
  if (target.live) return 'is-flowing'
  if (target.state === 'succeeded') return 'is-complete'
  if (target.state === 'failed') return 'is-failed'
}
const rows = computed(() => {
  const { run } = props
  const terminal = ['succeeded', 'failed', 'canceled', 'skipped'].includes(run.status)
  const steps: Step[] = []
  // 触发是运行入口。没有单独计时的事件显示触发方式，不把排队或构建耗时算给它。
  if (run.execution_graph?.source?.id || run.trigger) {
    const progress = pipelineTriggerProgress(run)
    const origin = run.trigger ? t(pipelineTriggerKey(run.trigger)) : t('pipelineRunGraph.triggered')
    const current = progress && (locale.value === 'en-US'
      ? (run.stage === 'workflow_waiting' ? t('pipelineRunGraph.state.workflowWaiting') : stageStateLabel(progress.state, locale.value))
      : progress.label)
    steps.push({
      key: 'trigger', name: t('pipelineRunGraph.trigger'), state: progress?.state ?? 'triggered',
      label: current ? origin + ' ' + current : origin, live: !!progress?.breathing,
      caption: current ?? (run.trigger === 'manual' ? t('applicationCard.trigger.manual') : origin),
    })
  }
  for (const stage of run.execution_graph?.stages || []) {
    const stale = terminal && stage.timing?.running
    const state = stale ? 'unavailable' : stage.timing?.state || 'unavailable'
    steps.push({
      key: 'stage:' + stage.id, name: stage.name, state,
      label: stageStateLabel(state, locale.value),
      live: !terminal && state === 'running' && !!stage.timing?.running,
      stage: stale ? { ...stage, timing: undefined } : stage,
    })
  }
  return steps
})
</script>

<template>
  <ol v-if="rows.length" :key="run.id" class="pipeline-run-stages" :class="{ 'is-compact': compact }" :aria-label="t('pipelineRunGraph.progress')">
    <li v-for="(row, index) in rows" :key="row.key" :data-state="row.state" :aria-current="row.live ? 'step' : undefined"
        :style="{ '--step-index': Math.min(index, 5) }"
        :aria-label="row.name + ' ' + row.label" :title="row.name + ' ' + row.label">
      <span class="pipeline-stage-name" v-copy-full-text>{{ row.name }}</span>
      <span class="pipeline-stage-track" aria-hidden="true">
        <span v-if="index" class="stage-link incoming" :class="linkState(row)" />
        <span v-if="rows[index + 1]" class="stage-link outgoing" :class="linkState(rows[index + 1])" />
        <i :key="row.state" class="pipeline-stage-dot" :class="{ 'is-live': row.live }">
          <Check v-if="row.state === 'succeeded' || row.state === 'triggered'" class="stage-check" :size="10" />
          <X v-else-if="row.state === 'failed' || row.state === 'canceled'" :size="10" />
          <Clock3 v-else-if="['queued', 'waiting', 'blocked', 'awaiting_approval'].includes(row.state)" :size="10" />
          <Minus v-else-if="!row.live" :size="10" />
        </i>
      </span>
      <PipelineStageDurations v-if="row.stage" :stages="[row.stage]" :show-name="false" :compact="compact" :locale="locale" />
      <span v-else class="trigger-caption" :title="row.caption">{{ row.caption }}</span>
    </li>
  </ol>
  <p v-else class="pipeline-stages-empty">{{ t('pipelineRunGraph.noStages') }}</p>
</template>

<style scoped>
.pipeline-run-stages { display:flex; flex-wrap:wrap; min-width:0; gap:12px 0; padding:0; margin:0; list-style:none }
.pipeline-run-stages > li {
  --stage-color: var(--edo-muted);
  --arrival: calc(var(--step-index) * 160ms);
  display:grid; grid-template-columns:minmax(0,1fr); flex:1 1 90px; min-width:0; align-content:start;
  justify-items:center; gap:4px; font-size:12px; text-align:center;
}
.pipeline-stage-name { max-width:100%; padding:0 8px; color:var(--edo-text); overflow-wrap:anywhere; line-height:1.5 }
.pipeline-stage-track { position:relative; display:flex; width:100%; height:16px; align-items:center; justify-content:center }
.stage-link { position:absolute; width:50%; height:2px; overflow:hidden; background:var(--edo-border) }
.stage-link.incoming { left:0 }
.stage-link.outgoing { right:0 }
.stage-link.is-complete { --line-color:var(--apps-success,#16845b) }
.stage-link.is-failed { --line-color:var(--apps-danger,#bf3346) }
.stage-link.is-flowing { --line-color:var(--apps-warning,#a76809) }
.stage-link:is(.is-complete,.is-failed,.is-flowing)::before {
  position:absolute; inset:0; content:''; transform-origin:left;
  background:color-mix(in srgb,var(--line-color) 45%,var(--edo-border));
}
.pipeline-stage-dot {
  position:relative; z-index:1; display:grid; width:14px; height:14px; place-items:center; border:1px solid var(--edo-surface);
  border-radius:50%; color:var(--edo-surface); background:var(--stage-color);
}
.pipeline-stage-dot svg { stroke-width:3 }
.pipeline-run-stages > li:is([data-state='succeeded'],[data-state='triggered']) { --stage-color:var(--apps-success,#16845b) }
.pipeline-run-stages > li[data-state='failed'] { --stage-color:var(--apps-danger,#bf3346) }
.pipeline-run-stages > li:is([data-state='running'],[data-state='waiting'],[data-state='queued'],[data-state='blocked'],[data-state='awaiting_approval']) { --stage-color:var(--apps-warning,#a76809) }
.pipeline-stages-empty, .trigger-caption { margin:0; color:var(--edo-muted); font-size:12px; line-height:1.6 }
.pipeline-run-stages :deep(.stage-duration) { justify-content:center; padding:0 6px }
.pipeline-run-stages :deep(.stage-duration-value) { color:var(--edo-muted); font-size:12px }
.pipeline-run-stages.is-compact { row-gap:6px }
.is-compact > li { flex-basis:54px; gap:0 }
.is-compact .pipeline-stage-name, .is-compact .trigger-caption {
  max-width:100%; padding:0 2px; overflow:hidden; white-space:nowrap; text-overflow:ellipsis; line-height:16px;
}
.is-compact .pipeline-stage-track { height:14px }
.is-compact :deep(.stage-duration) { padding:0 2px; line-height:16px }
@media (prefers-reduced-motion: no-preference) {
  /* 每条连线由相邻两个节点各画一半，换行时留在各自的行内。 */
  .stage-link::before { animation:stage-fill 80ms linear var(--arrival) backwards }
  .stage-link.incoming::before { animation-delay:calc(var(--arrival) - 80ms) }
  .pipeline-run-stages > li:is([data-state='triggered'],[data-state='succeeded'],[data-state='failed']) .pipeline-stage-dot {
    animation:stage-arrive 260ms ease-out var(--arrival) backwards;
  }
  .stage-check { stroke-dasharray:30; animation:stage-check 210ms ease-out calc(var(--arrival) + 60ms) backwards }
  .is-flowing::after {
    position:absolute; inset:0 auto 0 0; width:200%; content:'';
    background:linear-gradient(90deg,transparent 20%,var(--line-color) 50%,transparent 65%);
    animation:stage-flow 1.6s linear infinite;
  }
  .incoming.is-flowing::after { left:-100% }
  .pipeline-stage-dot.is-live::after {
    position:absolute; inset:0; content:''; border-radius:inherit; background:var(--stage-color);
    animation:stage-pulse 1.6s ease-out infinite;
  }
}
@keyframes stage-fill { from { transform:scaleX(0) } }
@keyframes stage-arrive { from { transform:scale(.62); opacity:.4 } 62% { transform:scale(1.12) } }
@keyframes stage-check { from { stroke-dashoffset:30 } to { stroke-dashoffset:0 } }
@keyframes stage-flow { from { transform:translateX(-65%) } to { transform:translateX(80%) } }
@keyframes stage-pulse { from { transform:scale(1); opacity:.42 } 75%,100% { transform:scale(1.8); opacity:0 } }
</style>
