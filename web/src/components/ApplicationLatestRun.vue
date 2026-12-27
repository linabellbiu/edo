<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { GitBranch, GitCommitHorizontal, MessageSquareText, Package, Tag, UserRound } from 'lucide-vue-next'
import { vCopyFullText } from '@/directives/copyFullText'
import type { ApplicationWorkflowRunRecord } from '@/types/pipeline'
import { parseGitReference } from '@/utils/gitReference'

type Artifact = { name: string }
const props = defineProps<{
  run: ApplicationWorkflowRunRecord & { selected_artifact?: Artifact; selected_artifacts?: Artifact[] }
}>()
const { t, locale } = useI18n()
const author = computed(() => props.run.commit_author?.trim())
const message = computed(() => props.run.commit_message_full?.trim() || props.run.commit_message?.trim())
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
    <span v-if="message || author" class="run-commit">
      <span v-if="author" class="run-author">
        <UserRound :size="12" aria-hidden="true" /><span v-copy-full-text tabindex="-1">{{ author }}</span>
      </span>
      <span v-if="message" class="run-message">
        <MessageSquareText :size="13" role="img" :aria-label="t('applicationCard.commitMessage')" />
        <span v-copy-full-text tabindex="-1">{{ message }}</span>
      </span>
    </span>
    <span class="run-meta">
      <span v-if="version.name" class="run-version"><component :is="version.icon" :size="12" aria-hidden="true" /><span v-copy-full-text tabindex="-1">{{ version.name }}</span></span>
      <span v-if="run.commit_sha" class="run-sha"><GitCommitHorizontal :size="13" aria-hidden="true" />{{ run.commit_sha.slice(0, 8) }}</span>
      <time :datetime="run.created_at">{{ timestamp }}</time>
    </span>
  </span>
</template>

<style scoped>
.latest-run { display:grid; gap:2px; grid-template-columns:minmax(0,1fr); container-type:inline-size; min-width:0; max-width:100% }
.run-commit, .run-author, .run-message, .run-meta, .run-version, .run-sha { display:flex; min-width:0; align-items:center; gap:4px }
.run-commit { gap:9px; font-size:12px; line-height:17px }
.run-author { flex:none; max-width:35%; color:var(--edo-muted) }
.run-author:only-child { max-width:100% }
.run-meta { gap:12px; color:var(--edo-muted); font-size:12px; line-height:16px; font-variant-numeric:tabular-nums; white-space:nowrap }
.run-message svg { color:var(--edo-muted) }
.run-commit svg, .run-meta svg, .run-meta time, .run-sha { flex:none }
.run-author span, .run-message span, .run-version span { overflow:hidden; white-space:nowrap; text-overflow:ellipsis }
.run-sha { font-family:var(--edo-font-mono,monospace) }
@container (max-width: 250px) { .run-meta { gap:6px } }
@container (max-width: 219px) { .run-sha { display:none } }
</style>
