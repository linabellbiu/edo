<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { GitBranch, GitCommitHorizontal, Package, Tag } from 'lucide-vue-next'
import { vCopyFullText } from '@/directives/copyFullText'
import type { ApplicationWorkflowRunRecord } from '@/types/pipeline'
import { parseGitReference } from '@/utils/gitReference'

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
  <span class="latest-run">
    <a-tooltip :trigger="['hover', 'focus']" :mouse-enter-delay="0.15">
      <template #title>
        <div v-if="workflow">{{ workflow }}</div>
        <div>{{ reference }}</div>
        <div>{{ run.commit_message?.trim() || t('applicationCard.noCommitMessage') }}</div>
        <time :datetime="run.created_at">{{ time }}</time>
      </template>
      <span class="run-meta">
        <span v-if="version.name" class="run-version"><component :is="version.icon" :size="12" aria-hidden="true" /><span v-copy-full-text tabindex="-1">{{ version.name }}</span></span>
        <span v-if="run.commit_sha" class="run-sha"><GitCommitHorizontal :size="13" aria-hidden="true" />{{ run.commit_sha.slice(0, 8) }}</span>
        <time :datetime="run.created_at">{{ timestamp }}</time>
      </span>
    </a-tooltip>
  </span>
</template>

<style scoped>
.latest-run { display:block; container-type:inline-size; min-width:0; max-width:100% }
.run-meta, .run-version, .run-sha { display:flex; min-width:0; align-items:center; gap:4px }
.run-meta { gap:12px; color:var(--edo-muted); font-size:12px; line-height:16px; font-variant-numeric:tabular-nums; white-space:nowrap }
.run-meta svg, .run-meta time, .run-sha { flex:none }
.run-version span { overflow:hidden; white-space:nowrap; text-overflow:ellipsis }
.run-sha { font-family:var(--edo-font-mono,monospace) }
@container (max-width: 250px) { .run-meta { gap:6px } }
@container (max-width: 219px) { .run-sha { display:none } }
</style>
