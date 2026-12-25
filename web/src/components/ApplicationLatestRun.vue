<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { GitBranch, GitCommitHorizontal, Package, Tag } from 'lucide-vue-next'
import { vCopyFullText } from '@/directives/copyFullText'
import type { ApplicationWorkflowRunRecord } from '@/types/pipeline'
import { parseGitReference } from '@/utils/gitReference'
import PipelineRunStages from './PipelineRunStages.vue'

type Artifact = { name: string }
const props = defineProps<{
  run: ApplicationWorkflowRunRecord & { selected_artifact?: Artifact; selected_artifacts?: Artifact[] }
  workflow: string
  reference: string
  time: string
}>()
const { t, locale } = useI18n()
const version = computed(() => {
  const run = props.run
  const artifact = run.selected_artifacts?.[0] || run.selected_artifact
  if (artifact) return { icon: Package, name: artifact.name }
  const ref = parseGitReference(run)
  return { icon: ref.kind === 'tag' ? Tag : GitBranch, name: ref.name }
})
const timestamp = computed(() => {
  const date = new Date(props.run.created_at)
  if (!Number.isFinite(date.getTime())) return t('applicationCard.noTime')
  return date.toLocaleString(locale.value, { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
})
</script>

<template>
  <div class="latest-run">
    <PipelineRunStages :run="run" compact />
    <a-tooltip :trigger="['hover', 'focus']" :mouse-enter-delay="0.15">
      <template #title>
        <div v-if="workflow">{{ workflow }}</div>
        <div>{{ reference }}</div>
        <div>{{ run.commit_message?.trim() || t('applicationCard.noCommitMessage') }}</div>
        <time :datetime="run.created_at">{{ time }}</time>
      </template>
      <div class="run-meta" tabindex="0">
        <span v-if="version.name" class="run-version"><component :is="version.icon" :size="12" aria-hidden="true" /><span v-copy-full-text>{{ version.name }}</span></span>
        <span v-if="run.commit_sha" class="run-sha"><GitCommitHorizontal :size="13" aria-hidden="true" />{{ run.commit_sha.slice(0, 8) }}</span>
        <time :datetime="run.created_at">{{ timestamp }}</time>
      </div>
    </a-tooltip>
  </div>
</template>

<style scoped>
.latest-run { container-type:inline-size; min-width:0; max-width:100% }
.run-meta, .run-version, .run-sha { display:flex; min-width:0; align-items:center; gap:4px }
.run-meta { justify-content:space-between; gap:8px; margin-top:4px; color:var(--edo-muted); font-size:12px; line-height:16px; font-variant-numeric:tabular-nums; white-space:nowrap }
.run-meta:focus-visible { outline:2px solid var(--edo-primary); outline-offset:2px; border-radius:4px }
.run-meta svg, .run-meta time, .run-sha { flex:none }
.run-version span { overflow:hidden; white-space:nowrap; text-overflow:ellipsis }
.run-sha { font-family:var(--edo-font-mono,monospace) }
@container (max-width: 233px) { .run-version + .run-sha { display:none } }
</style>
